package index

import (
	"context"
	"slices"
	"testing"

	"github.com/baldaworks/svod/internal/source"
)

func TestKnowlRankers(t *testing.T) {
	ctx := t.Context()
	store := New(t.TempDir())
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	pages := []source.Page{
		{Path: "a.md", Title: "other", Body: "vehicle transport", Markdown: "original A"},
		{Path: "b.md", Title: "vehicle", Body: "vehicle", Markdown: "original B"},
		{Path: "c.md", Title: "other", Body: "transport", Markdown: "original C"},
	}
	var vectors []vectorPassage
	for _, row := range []struct {
		path, passage string
		ordinal       int
		values        []float32
	}{
		{"a.md", "first window", 0, []float32{0, 1}},
		{"a.md", "second window", 1, []float32{1, 0}},
		{"b.md", "negative window", 0, []float32{-1, 0}},
		{"c.md", "equal window", 0, []float32{1, 0}},
	} {
		b, err := encodeVector(row.values)
		if err != nil {
			t.Fatal(err)
		}
		vectors = append(vectors, vectorPassage{path: row.path, ordinal: row.ordinal, text: row.passage, data: b})
	}
	if err := store.publish(ctx, Version{Source: "one", Revision: "rev", Model: "model"}, pages, vectors); err != nil {
		t.Fatal(err)
	}
	db, err := store.open(true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()

	lex, err := knowlLexicalSearch(ctx, tx, "vehicle transport", 3)
	if err != nil || !slices.Equal(candidatePaths(lex), []string{"a.md", "b.md", "c.md"}) {
		t.Fatalf("lexical strict then relaxed = %+v, %v", lex, err)
	}
	dense, err := semanticSearch(ctx, tx, [][]float32{{1, 0}, {0, 1}}, 3, false)
	if err != nil || !slices.Equal(candidatePaths(dense), []string{"a.md", "c.md", "b.md"}) || dense[0].Snippet != "first window" {
		t.Fatalf("semantic maxima across query windows = %+v, %v", dense, err)
	}
	fused := Fuse(Candidates{Lexical: lex, Semantic: dense}, 3)
	if !slices.Equal(candidatePaths(fused), []string{"a.md", "b.md", "c.md"}) || fused[0].Snippet != "first window" {
		t.Fatalf("fusion = %+v", fused)
	}
}

func candidatePaths(candidates []Candidate) []string {
	paths := make([]string, 0, len(candidates))
	for _, c := range candidates {
		paths = append(paths, c.Path)
	}
	return paths
}

func TestNativeRankingCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	store := New(t.TempDir())
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	db, err := store.open(true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	cancel()
	if _, err := semanticSearch(ctx, tx, [][]float32{{1, 0}}, 1, false); err == nil {
		t.Fatal("canceled rank unexpectedly succeeded")
	}
}
