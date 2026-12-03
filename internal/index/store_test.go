package index

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/baldaworks/svod/internal/source"
)

type testEmbedder struct{ err error }

func (testEmbedder) PassagePrefix() string { return "" }

func (e testEmbedder) Passages(_ context.Context, input []string) ([][]float32, error) {
	if e.err != nil {
		return nil, e.err
	}
	vectors := make([][]float32, len(input))
	for i, text := range input {
		vectors[i] = []float32{0, 1}
		if strings.Contains(text, "vehicle") {
			vectors[i] = []float32{1, 0}
		}
	}
	return vectors, nil
}

func TestSnapshotPublication(t *testing.T) {
	ctx := context.Background()
	store := New(t.TempDir())
	if _, err := store.Current(ctx); !errors.Is(err, ErrNotReady) {
		t.Fatalf("Current on new scope: %v", err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Current(ctx); !errors.Is(err, ErrNotReady) {
		t.Fatalf("Current on newly migrated scope: %v", err)
	}
	first := Version{Source: "one", Revision: "old", Model: "model"}
	pages := []source.Page{
		{Path: "one.md", Title: "One", Body: "transport", Markdown: "old page"},
		{Path: "two.md", Title: "Two", Body: "vehicle", Markdown: "second page"},
	}
	if err := store.Rebuild(ctx, first, pages, testEmbedder{}); err != nil {
		t.Fatal(err)
	}
	got, err := store.Search(ctx, "one", "model", "transport \" OR (", [][]float32{{1, 0}}, 5)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != "old" || len(got.Lexical) != 1 || got.Lexical[0].Path != "one.md" ||
		len(got.Semantic) != 2 || got.Semantic[0].Path != "two.md" {
		t.Fatalf("unexpected search: %+v", got)
	}
	if _, err := store.Search(ctx, "another", "model", "transport", [][]float32{{1, 0}}, 5); !errors.Is(err, ErrNotReady) {
		t.Fatalf("cross-source search error: %v", err)
	}
	if _, err := store.Search(ctx, "one", "new-model", "transport", [][]float32{{1, 0}}, 5); !errors.Is(err, ErrNotReady) {
		t.Fatalf("cross-model search error: %v", err)
	}

	next := Version{Source: "one", Revision: "new", Model: "model"}
	changed := source.Page{Path: "one.md", Title: "Changed", Body: "vehicle", Markdown: "updated page"}
	providerErr := errors.New("offline")
	if err := store.Rebuild(ctx, next, []source.Page{changed}, testEmbedder{err: providerErr}); !errors.Is(err, providerErr) {
		t.Fatalf("invalid build error: %v", err)
	}
	if err := store.Rebuild(ctx, next, []source.Page{changed, changed}, testEmbedder{}); err == nil {
		t.Fatal("publication unexpectedly accepted duplicate paths")
	}
	markdown, rev, err := store.Page(ctx, "one", "one.md")
	if err != nil || rev != "old" || markdown != "old page" {
		t.Fatalf("previous publication was changed: %q %q %v", markdown, rev, err)
	}
	got, err = store.Search(ctx, "one", "model", "transport", [][]float32{{1, 0}}, 5)
	if err != nil || got.Revision != "old" || len(got.Lexical) != 1 || len(got.Semantic) != 2 {
		t.Fatalf("failed to retain both old indexes: %+v %v", got, err)
	}
	if err := store.Rebuild(ctx, next, []source.Page{changed}, testEmbedder{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Page(ctx, "one", "two.md"); !errors.Is(err, ErrPageNotFound) {
		t.Fatalf("deleted page is still present or returned the wrong error: %v", err)
	}
	got, err = store.Search(ctx, "one", "model", "vehicle", [][]float32{{1, 0}}, 5)
	if err != nil || got.Revision != "new" || len(got.Lexical) != 1 || len(got.Semantic) != 1 ||
		got.Lexical[0].Path != "one.md" || got.Semantic[0].Path != "one.md" {
		t.Fatalf("failed to publish both new indexes: %+v %v", got, err)
	}
}
