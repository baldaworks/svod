package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/baldaworks/svod/internal/embeddings"
	"github.com/baldaworks/svod/internal/index"
	"github.com/baldaworks/svod/internal/source"
	"github.com/gofrs/flock"
)

const maxConcurrentSyncs = 4

// ErrUnknownScope indicates that no configured source matches the supplied ID.
var ErrUnknownScope = errors.New("unknown source or scope")

// Service owns configured scopes and their shared synchronization behavior.
type Service struct {
	scopes   map[string]scope
	embed    *embeddings.Client
	interval time.Duration
	timeout  time.Duration
}

type scope struct {
	cfg   source.Config
	dir   string
	key   string
	store index.Store
}

// New validates configuration for both server and one-shot sync use.
func New(cfg Config) (*Service, error) {
	if cfg.SyncInterval == 0 {
		cfg.SyncInterval = 5 * time.Minute
	}
	if cfg.SyncTimeout == 0 {
		cfg.SyncTimeout = 10 * time.Minute
	}
	if cfg.SyncInterval < 0 || cfg.SyncTimeout < 0 {
		return nil, errors.New("sync durations must be positive")
	}
	if cfg.StateDir == "" || len(cfg.Sources) == 0 {
		return nil, errors.New("configure a state directory and at least one Git source")
	}
	dir, err := filepath.Abs(cfg.StateDir)
	if err != nil {
		return nil, err
	}
	embed, err := embeddings.New(cfg.Embeddings)
	if err != nil {
		return nil, err
	}
	s := &Service{
		scopes: make(map[string]scope, len(cfg.Sources)), embed: embed,
		interval: cfg.SyncInterval, timeout: cfg.SyncTimeout,
	}
	for _, cfg := range cfg.Sources {
		if err := cfg.Validate(); err != nil {
			return nil, fmt.Errorf("source %q: %w", cfg.ID, err)
		}
		if _, exists := s.scopes[cfg.ID]; exists {
			return nil, fmt.Errorf("duplicate source ID %q", cfg.ID)
		}
		scopeDir := filepath.Join(dir, fmt.Sprintf("%x", sha256.Sum256([]byte(cfg.ID))))
		identity, err := json.Marshal([]string{cfg.Remote, cfg.Ref, cfg.Root})
		if err != nil {
			return nil, err
		}
		s.scopes[cfg.ID] = scope{
			cfg: cfg, dir: scopeDir, key: fmt.Sprintf("%x", sha256.Sum256(identity)), store: index.New(scopeDir),
		}
	}
	return s, nil
}

// SyncResult describes the snapshot available after a successful sync.
type SyncResult struct {
	Source   string `json:"source"`
	Revision string `json:"revision"`
	Changed  bool   `json:"changed"`
}

// Migrate prepares every configured index before the server starts.
func (s *Service) Migrate(ctx context.Context) error {
	for _, id := range slices.Sorted(maps.Keys(s.scopes)) {
		if err := s.migrateScope(ctx, s.scopes[id]); err != nil {
			return fmt.Errorf("migrate source %q: %w", id, err)
		}
	}
	return nil
}

func (s *Service) migrateScope(ctx context.Context, sc scope) error {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	lock, err := sc.lock(ctx)
	if err != nil {
		return err
	}
	defer lock.Close()
	return sc.store.Migrate(ctx)
}

func (sc scope) lock(ctx context.Context) (*flock.Flock, error) {
	if err := os.MkdirAll(sc.dir, 0o700); err != nil {
		return nil, err
	}
	lock := flock.New(filepath.Join(sc.dir, "sync.lock"))
	locked, err := lock.TryLockContext(ctx, 100*time.Millisecond)
	if err != nil {
		lock.Close()
		return nil, fmt.Errorf("wait for source lock: %w", err)
	}
	if !locked {
		lock.Close()
		return nil, errors.New("could not acquire source lock")
	}
	return lock, nil
}

// Sync updates the search snapshot of one configured source.
func (s *Service) Sync(ctx context.Context, id string) (SyncResult, error) {
	sc, ok := s.scopes[id]
	if !ok {
		return SyncResult{}, ErrUnknownScope
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	lock, err := sc.lock(ctx)
	if err != nil {
		return SyncResult{}, err
	}
	defer lock.Close()
	if err := sc.store.Migrate(ctx); err != nil {
		return SyncResult{}, fmt.Errorf("migrate source %q: %w", id, err)
	}
	snap, err := source.Fetch(ctx, sc.cfg, filepath.Join(sc.dir, "git-"+sc.key))
	if err != nil {
		return SyncResult{}, err
	}
	v := index.Version{Source: sc.key, Revision: snap.Revision(), Model: s.embed.Space(), Format: index.CurrentProjectionFormat}
	current, err := sc.store.Current(ctx)
	if err != nil && !errors.Is(err, index.ErrNotReady) {
		return SyncResult{}, err
	}
	result := SyncResult{Source: id, Revision: v.Revision, Changed: current != v}
	if !result.Changed {
		return result, nil
	}
	pages, err := snap.Pages(ctx)
	if err != nil {
		return SyncResult{}, err
	}
	if err := sc.store.Rebuild(ctx, v, pages, s.embed); err != nil {
		return SyncResult{}, err
	}
	return result, nil
}

// Schedule starts each source immediately and retries on the configured interval.
// It returns after cancellation and completion of active synchronizations.
func (s *Service) Schedule(ctx context.Context) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, maxConcurrentSyncs)
	for id := range s.scopes {
		wg.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case slots <- struct{}{}:
				}
				result, err := s.Sync(ctx, id)
				<-slots
				if ctx.Err() != nil {
					return
				}
				switch {
				case err != nil:
					slog.Warn("source sync failed", "source", id, "error", err)
				case result.Changed:
					slog.Info("source snapshot published", "source", id, "revision", result.Revision)
				}
				timer := time.NewTimer(s.interval)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
		})
	}
	wg.Wait()
}
