// Package source reads OKF documents from immutable Git revisions.
package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/go-git/go-git/v5"
	gitconfig "github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/transport"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
)

const (
	fetchedRef   = "refs/svod/source"
	maxPageBytes = 2 << 20
)

// Config identifies a Git source and its search scope.
type Config struct {
	ID       string `yaml:"id"`
	Remote   string `yaml:"remote"`
	Ref      string `yaml:"ref"`
	Root     string `yaml:"root"`
	TokenEnv string `yaml:"token_env"`
}

// Validate checks the source config and fills in the default ref.
func (c *Config) Validate() error {
	if c.ID == "" || strings.TrimSpace(c.ID) != c.ID {
		return errors.New("source ID must be nonempty and have no surrounding whitespace")
	}
	if c.Remote == "" {
		return errors.New("missing Git remote")
	}
	endpoint, err := transport.NewEndpoint(c.Remote)
	if err != nil {
		return errors.New("invalid Git remote")
	}
	switch endpoint.Protocol {
	case "file", "https", "http", "ssh":
	default:
		return errors.New("Git remote must be a local path, HTTP(S) or SSH")
	}
	if endpoint.Protocol == "file" && endpoint.Host != "" && endpoint.Host != "localhost" {
		return errors.New("file Git remotes must be local")
	}
	if endpoint.Password != "" || (endpoint.User != "" && endpoint.Protocol != "ssh") {
		return errors.New("Git credentials must be configured separately from the remote")
	}
	if (endpoint.Protocol == "https" || endpoint.Protocol == "http") && strings.ContainsAny(c.Remote, "?#") {
		return errors.New("Git remote URL must have no query or fragment")
	}
	if c.TokenEnv != "" && endpoint.Protocol != "https" {
		return errors.New("Git token authentication requires HTTPS")
	}
	if c.Ref == "" {
		c.Ref = "refs/heads/main"
	}
	if (!strings.HasPrefix(c.Ref, "refs/heads/") && !strings.HasPrefix(c.Ref, "refs/tags/")) ||
		plumbing.ReferenceName(c.Ref).Validate() != nil {
		return errors.New("Git ref must be a full branch or tag ref")
	}
	if c.Root != "" && !validPath(c.Root) {
		return errors.New("OKF root must be a clean relative Git path")
	}
	return nil
}

// ValidPagePath reports whether p can identify a page in a scope.
func ValidPagePath(p string) bool {
	return validPath(p) && path.Ext(p) == ".md" && path.Base(p) != "index.md" && path.Base(p) != "log.md"
}

func validPath(p string) bool {
	return p != "" && p != "." && p != ".." && p == path.Clean(p) &&
		!strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "../") && !strings.ContainsAny(p, "\\\x00")
}

// Snapshot pins an immutable Git commit for document extraction.
type Snapshot struct {
	commit *object.Commit
	root   string
}

// Revision returns the commit SHA of the snapshot.
func (s *Snapshot) Revision() string {
	return s.commit.Hash.String()
}

// Fetch resolves the configured source to an immutable commit. Callers serialize
// remote fetches that share the same cache directory.
func Fetch(ctx context.Context, cfg Config, cacheDir string) (*Snapshot, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	endpoint, err := transport.NewEndpoint(cfg.Remote)
	if err != nil {
		return nil, errors.New("invalid Git remote")
	}
	if endpoint.Protocol == "file" {
		repo, err := git.PlainOpen(filepath.FromSlash(endpoint.Path))
		if err != nil {
			return nil, fmt.Errorf("open local Git source: %w", err)
		}
		return snapshot(repo, cfg.Ref, cfg.Root)
	}

	var auth transport.AuthMethod
	if cfg.TokenEnv != "" {
		token := os.Getenv(cfg.TokenEnv)
		if token == "" {
			return nil, errors.New("the Git token environment variable is empty")
		}
		auth = &githttp.BasicAuth{Username: "x-access-token", Password: token}
	}
	repo, err := git.PlainOpen(cacheDir)
	if errors.Is(err, git.ErrRepositoryNotExists) {
		repo, err = git.PlainInit(cacheDir, true)
	}
	if err != nil {
		return nil, fmt.Errorf("open Git cache: %w", err)
	}
	remote := git.NewRemote(repo.Storer, &gitconfig.RemoteConfig{Name: "origin", URLs: []string{cfg.Remote}})
	refspec := gitconfig.RefSpec("+" + cfg.Ref + ":" + fetchedRef)
	err = remote.FetchContext(ctx, &git.FetchOptions{
		Auth: auth, Tags: git.NoTags, RefSpecs: []gitconfig.RefSpec{refspec},
	})
	if err != nil && !errors.Is(err, git.NoErrAlreadyUpToDate) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Transport errors can contain URLs, credentials or response bodies.
		return nil, errors.New("fetch configured Git ref failed")
	}
	return snapshot(repo, fetchedRef, cfg.Root)
}

func snapshot(repo *git.Repository, ref, root string) (*Snapshot, error) {
	rev, err := repo.ResolveRevision(plumbing.Revision(ref))
	if err != nil {
		return nil, errors.New("configured Git ref does not resolve to a commit")
	}
	commit, err := repo.CommitObject(*rev)
	if err != nil {
		return nil, fmt.Errorf("load Git commit: %w", err)
	}
	return &Snapshot{commit: commit, root: root}, nil
}

// Pages reads eligible documents from the pinned commit.
func (s *Snapshot) Pages(ctx context.Context) ([]Page, error) {
	tree, err := s.commit.Tree()
	if err != nil {
		return nil, fmt.Errorf("load commit tree: %w", err)
	}
	if s.root != "" {
		for _, part := range strings.Split(s.root, "/") {
			entry, err := tree.FindEntry(part)
			if errors.Is(err, object.ErrEntryNotFound) {
				// Git removes a directory from the tree when its last file is deleted.
				return nil, nil
			}
			if err != nil {
				return nil, fmt.Errorf("find configured OKF root: %w", err)
			}
			if entry.Mode != filemode.Dir {
				return nil, nil
			}
			tree, err = tree.Tree(part)
			if err != nil {
				return nil, fmt.Errorf("load configured OKF root: %w", err)
			}
		}
	}
	files := tree.Files()
	defer files.Close()
	var pages []Page
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		f, err := files.Next()
		if errors.Is(err, io.EOF) {
			return pages, nil
		}
		if err != nil {
			return nil, fmt.Errorf("walk Git tree: %w", err)
		}
		if !ValidPagePath(f.Name) || (f.Mode != filemode.Regular && f.Mode != filemode.Deprecated && f.Mode != filemode.Executable) {
			continue
		}
		if f.Size > maxPageBytes {
			slog.Warn("skipping oversized OKF page", "path", f.Name)
			continue
		}
		raw, err := readPage(f)
		if err != nil {
			return nil, fmt.Errorf("read Git blob %q: %w", f.Name, err)
		}
		page, ok := parsePage(f.Name, raw)
		if !ok {
			slog.Warn("skipping invalid OKF page", "path", f.Name)
			continue
		}
		pages = append(pages, page)
	}
}

func readPage(f *object.File) ([]byte, error) {
	r, err := f.Reader()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, maxPageBytes+1))
	if len(data) > maxPageBytes {
		return nil, errors.New("Git blob exceeds page size limit")
	}
	return data, err
}

// ResolveLocal anchors a relative local Git remote at the config directory.
func (c *Config) ResolveLocal(base string) error {
	if err := c.Validate(); err != nil {
		return err
	}
	endpoint, err := transport.NewEndpoint(c.Remote)
	if err != nil {
		return errors.New("invalid Git remote")
	}
	if endpoint.Protocol == "file" && !strings.HasPrefix(c.Remote, "file://") && !filepath.IsAbs(c.Remote) {
		c.Remote = filepath.Join(base, c.Remote)
	}
	return nil
}
