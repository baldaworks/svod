package source

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

func TestFetchPinsLocalRevisionWithoutGitExecutable(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	repo, err := git.PlainInitWithOptions(dir, &git.PlainInitOptions{InitOptions: git.InitOptions{DefaultBranch: plumbing.NewBranchReferenceName("main")}})
	if err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) {
		t.Helper()
		full := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	commit := func() {
		t.Helper()
		if err := w.AddGlob("."); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Commit("fixture", &git.CommitOptions{Author: &object.Signature{Name: "Test", Email: "test@example.com"}}); err != nil {
			t.Fatal(err)
		}
	}
	const original = "---\r\ntype: Guide\r\ntitle: Install\r\ntags: [setup]\r\n---\r\nOriginal\n"
	write("docs/nested/install.md", original)
	write("docs/index.md", original)
	write("docs/log.md", original)
	write("docs/ordinary.md", "# no frontmatter\n")
	write("docs/invalid.md", "---\ntype: 14\n---\n")
	write("outside.md", original)
	if err := os.Symlink("nested/install.md", filepath.Join(dir, "docs", "link.md")); err != nil {
		t.Fatal(err)
	}
	commit()

	ctx := context.Background()
	cfg := Config{ID: "manual", Remote: dir, Root: "docs"}
	first, err := Fetch(ctx, cfg, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write("docs/nested/install.md", "---\ntype: Unknown custom type\n---\nUpdated\n")
	commit()
	second, err := Fetch(ctx, cfg, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if first.Revision() == second.Revision() {
		t.Fatal("expected a new Git revision")
	}
	assertPage := func(s *Snapshot, markdown, title string) {
		t.Helper()
		pages, err := s.Pages(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(pages) != 1 || pages[0].Path != "nested/install.md" || pages[0].Markdown != markdown || pages[0].Title != title {
			t.Fatalf("unexpected pages: %+v", pages)
		}
	}
	assertPage(first, original, "Install")
	assertPage(second, "---\ntype: Unknown custom type\n---\nUpdated\n", "nested/install.md")

	for _, name := range []string{"docs/nested/install.md", "docs/index.md", "docs/log.md", "docs/ordinary.md", "docs/invalid.md", "docs/link.md"} {
		if _, err := w.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
	commit()
	removed, err := Fetch(ctx, cfg, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if pages, err := removed.Pages(ctx); err != nil || len(pages) != 0 {
		t.Fatalf("removed OKF root returned %v, %v", pages, err)
	}

	cfg.Remote = filepath.Join(dir, "missing")
	if _, err := Fetch(ctx, cfg, t.TempDir()); err == nil {
		t.Fatal("Fetch succeeded for a missing repository")
	}
}

func TestValidPagePath(t *testing.T) {
	for _, p := range []string{"", "/a.md", "../a.md", "a/../b.md", "a\\b.md", "a/index.md", "a/log.md", "a.txt"} {
		if ValidPagePath(p) {
			t.Errorf("ValidPagePath(%q) accepted an invalid path", p)
		}
	}
	if !ValidPagePath("a/b.md") {
		t.Error("rejected a valid nested path")
	}
}
