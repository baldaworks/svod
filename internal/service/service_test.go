package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/baldaworks/svod/internal/embeddings"
	"github.com/baldaworks/svod/internal/source"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

func TestSyncSerializesAcrossServices(t *testing.T) {
	dir, commit := fixture(t)
	commit("same snapshot")
	var calls atomic.Int32
	api := embedFixture(t, &calls)
	cfg := Config{
		StateDir:   t.TempDir(),
		Embeddings: embeddings.Config{Endpoint: api.URL, Model: "fixture", Dimensions: 2},
		Sources:    []source.Config{{ID: "manual", Remote: dir}},
	}
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	type outcome struct {
		result SyncResult
		err    error
	}
	results := make(chan outcome, 2)
	for _, svc := range []*Service{a, b} {
		go func() {
			result, err := svc.Sync(ctx, "manual")
			results <- outcome{result: result, err: err}
		}()
	}
	first, second := <-results, <-results
	if first.err != nil || second.err != nil || first.result.Revision != second.result.Revision ||
		first.result.Changed == second.result.Changed || calls.Load() != 1 {
		t.Fatalf("unexpected sync results %+v, %+v, embed calls: %d", first, second, calls.Load())
	}
	if _, err := a.Sync(ctx, "missing"); !errors.Is(err, ErrUnknownScope) {
		t.Fatalf("unknown source returned %v", err)
	}
}

func TestScheduleSyncsAtStartupAndAfterInterval(t *testing.T) {
	dir, commit := fixture(t)
	initial := commit("first")
	var calls atomic.Int32
	api := embedFixture(t, &calls)
	s, err := New(Config{
		StateDir: t.TempDir(), SyncInterval: 25 * time.Millisecond,
		Embeddings: embeddings.Config{Endpoint: api.URL, Model: "fixture", Dimensions: 2},
		Sources: []source.Config{
			{ID: "manual", Remote: dir},
			{ID: "missing", Remote: filepath.Join(dir, "missing")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Schedule(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()
	waitRevision := func(want string) {
		t.Helper()
		for ctx.Err() == nil {
			v, err := s.scopes["manual"].store.Current(ctx)
			if err == nil && v.Revision == want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("scope did not publish %q: %v", want, ctx.Err())
	}
	waitRevision(initial)
	waitRevision(commit("updated"))
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "svod.yaml")
	const config = `
sync_interval: 20s
sources:
  - id: guide
    remote: docs-repo
`
	if err := os.WriteFile(name, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(name)
	if err != nil || cfg.SyncInterval != 20*time.Second || cfg.StateDir != filepath.Join(dir, ".svod") ||
		cfg.Sources[0].Remote != filepath.Join(dir, "docs-repo") {
		t.Fatalf("LoadConfig() = %+v, %v", cfg, err)
	}
	if _, err := New(cfg); err == nil {
		t.Fatal("configuration without embeddings started")
	}
}

func embedFixture(t *testing.T, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"data":[{"index":0,"embedding":[1,0]}]}`)
	}))
	t.Cleanup(server.Close)
	return server
}

func fixture(t *testing.T) (string, func(string) string) {
	t.Helper()
	dir := t.TempDir()
	repo, err := git.PlainInitWithOptions(dir, &git.PlainInitOptions{
		InitOptions: git.InitOptions{DefaultBranch: plumbing.NewBranchReferenceName("main")},
	})
	if err != nil {
		t.Fatal(err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	return dir, func(content string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "a.md"), []byte("---\ntype: Guide\n---\n"+content+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := wt.Add("a.md"); err != nil {
			t.Fatal(err)
		}
		hash, err := wt.Commit(content, &git.CommitOptions{Author: &object.Signature{Name: "Test", Email: "test@example.com"}})
		if err != nil {
			t.Fatal(err)
		}
		return hash.String()
	}
}
