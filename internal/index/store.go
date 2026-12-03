// Package index publishes and reads complete search snapshots for one scope.
package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/baldaworks/svod/internal/index/lexical"
	"github.com/baldaworks/svod/internal/source"
	_ "modernc.org/sqlite"     // register the SQLite driver
	_ "modernc.org/sqlite/vec" // register sqlite-vec on every connection
)

// ErrNotReady indicates that the scope has no compatible published snapshot.
var ErrNotReady = errors.New("scope index is not ready")

// ErrPageNotFound indicates that a path is not published in the scope.
var ErrPageNotFound = errors.New("page not found")

// Version identifies the source, Git commit and embedding space of a snapshot.
type Version struct {
	Source   string
	Revision string
	Model    string
	Format   int
}

// CurrentProjectionFormat identifies the Knowl search projection.
const CurrentProjectionFormat = 1

// Store manages one scope's local search database.
type Store struct {
	file string
}

// New locates a scope index under dir. It does not create the database.
func New(dir string) Store { return Store{file: filepath.Join(dir, "index.db")} }

// Current reports the identity of the published snapshot.
func (s Store) Current(ctx context.Context) (Version, error) {
	db, tx, v, err := s.read(ctx, "", "")
	if err != nil {
		return Version{}, err
	}
	defer db.Close()
	defer tx.Rollback()
	return v, nil
}

func version(row *sql.Row) (Version, error) {
	var v Version
	if err := row.Scan(&v.Source, &v.Revision, &v.Model, &v.Format); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Version{}, ErrNotReady
		}
		return Version{}, fmt.Errorf("read index publication: %w", err)
	}
	if v.Format != 0 && v.Format != CurrentProjectionFormat {
		return Version{}, fmt.Errorf("unsupported index projection format %d", v.Format)
	}
	return v, nil
}

func (s Store) open(write bool) (*sql.DB, error) {
	u := url.URL{Scheme: "file", Path: s.file}
	q := u.Query()
	q.Add("_pragma", "busy_timeout(5000)")
	if write {
		if err := os.MkdirAll(filepath.Dir(s.file), 0o700); err != nil {
			return nil, err
		}
		q.Set("mode", "rwc")
		q.Add("_pragma", "journal_mode(WAL)")
	} else {
		if _, err := os.Stat(s.file); errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotReady
		} else if err != nil {
			return nil, err
		}
		q.Set("mode", "ro")
	}
	u.RawQuery = q.Encode()
	return sql.Open("sqlite", u.String())
}

func (s Store) read(ctx context.Context, sourceKey, model string) (*sql.DB, *sql.Tx, Version, error) {
	db, err := s.open(false)
	if err != nil {
		return nil, nil, Version{}, err
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		db.Close()
		return nil, nil, Version{}, err
	}
	v, err := readVersion(ctx, tx)
	if err == nil && ((sourceKey != "" && v.Source != sourceKey) || (model != "" && v.Model != model)) {
		err = ErrNotReady
	}
	if err != nil {
		tx.Rollback()
		db.Close()
		return nil, nil, Version{}, err
	}
	return db, tx, v, nil
}

func readVersion(ctx context.Context, tx *sql.Tx) (Version, error) {
	var exists bool
	const query = "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name = 'publication' AND type = 'table')"
	if err := tx.QueryRowContext(ctx, query).Scan(&exists); err != nil {
		return Version{}, fmt.Errorf("read index schema: %w", err)
	}
	if !exists {
		return Version{}, ErrNotReady
	}
	return version(tx.QueryRowContext(ctx, "SELECT source, revision, model, projection_format FROM publication WHERE singleton = 1"))
}

// Page reads original OKF Markdown and the corresponding Git revision.
func (s Store) Page(ctx context.Context, sourceKey, path string) (markdown, revision string, err error) {
	db, tx, v, err := s.read(ctx, sourceKey, "")
	if err != nil {
		return "", "", err
	}
	defer db.Close()
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, "SELECT markdown FROM pages WHERE path = ?", path).Scan(&markdown)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrPageNotFound
	}
	if err != nil {
		return "", "", fmt.Errorf("read page: %w", err)
	}
	return markdown, v.Revision, nil
}

func (s Store) publish(ctx context.Context, v Version, pages []source.Page, passages []vectorPassage) error {
	indexed := make([]lexical.DocumentFields, len(pages))
	for i, page := range pages {
		fields, err := lexical.EncodeFields(ctx, lexical.DocumentFields{
			Title: page.Title, Tags: strings.Join(page.Tags, "\n"), Description: page.Description, Body: page.Body,
		})
		if err != nil {
			return fmt.Errorf("prepare lexical projection for %q: %w", page.Path, err)
		}
		indexed[i] = fields
	}
	db, err := s.open(true)
	if err != nil {
		return err
	}
	defer db.Close()

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM pages; DELETE FROM lexical; DELETE FROM lexical_knowl; DELETE FROM page_signals; DELETE FROM vectors;"); err != nil {
		return fmt.Errorf("clear previous snapshot: %w", err)
	}
	pageStmt, err := tx.PrepareContext(ctx, "INSERT INTO pages(path,title,markdown) VALUES(?,?,?)")
	if err != nil {
		return err
	}
	defer pageStmt.Close()
	ftsStmt, err := tx.PrepareContext(ctx, "INSERT INTO lexical_knowl(path,title,description,tags,body) VALUES(?,?,?,?,?)")
	if err != nil {
		return err
	}
	defer ftsStmt.Close()
	signalsStmt, err := tx.PrepareContext(ctx, "INSERT INTO page_signals(path,tags,description,body) VALUES(?,?,?,?)")
	if err != nil {
		return err
	}
	defer signalsStmt.Close()
	vectorStmt, err := tx.PrepareContext(ctx, "INSERT INTO vectors(path,ordinal,passage,embedding) VALUES(?,?,?,?)")
	if err != nil {
		return err
	}
	defer vectorStmt.Close()

	for i, p := range pages {
		if _, err := pageStmt.ExecContext(ctx, p.Path, p.Title, p.Markdown); err != nil {
			return fmt.Errorf("store page %q: %w", p.Path, err)
		}
		fields := indexed[i]
		if _, err := ftsStmt.ExecContext(ctx, p.Path, fields.Title, fields.Description, fields.Tags, fields.Body); err != nil {
			return fmt.Errorf("index page %q: %w", p.Path, err)
		}
		if _, err := signalsStmt.ExecContext(ctx, p.Path, strings.Join(p.Tags, "\n"), p.Description, p.Body); err != nil {
			return fmt.Errorf("store search signals for page %q: %w", p.Path, err)
		}
	}
	for _, p := range passages {
		if _, err := vectorStmt.ExecContext(ctx, p.path, p.ordinal, p.text, p.data); err != nil {
			return fmt.Errorf("store vector for page %q: %w", p.path, err)
		}
	}
	const upsert = `INSERT INTO publication(singleton,source,revision,model,projection_format) VALUES(1,?,?,?,?)
		ON CONFLICT(singleton) DO UPDATE SET source=excluded.source,revision=excluded.revision,
		model=excluded.model,projection_format=excluded.projection_format`
	if _, err := tx.ExecContext(ctx, upsert, v.Source, v.Revision, v.Model, CurrentProjectionFormat); err != nil {
		return fmt.Errorf("set index publication: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("publish index transaction: %w", err)
	}
	return nil
}
