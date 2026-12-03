package index

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	"github.com/pressly/goose/v3"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrate applies embedded schema migrations. Callers must serialize it with
// other migrations and index writes for the same scope.
func (s Store) Migrate(ctx context.Context) error {
	db, err := s.open(true)
	if err != nil {
		return err
	}
	defer db.Close()

	directory, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, directory, goose.WithDisableGlobalRegistry(true))
	if err != nil {
		return err
	}
	if err := validateMigrationHistory(ctx, db, provider.ListSources()); err != nil {
		return fmt.Errorf("validate migration history: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("apply index migrations: %w", err)
	}
	return nil
}

// Adapted from Knowl's SQLite migrator. Existing history must be a prefix of
// the ordered embedded migrations, starting with Goose's version zero.
func validateMigrationHistory(ctx context.Context, db *sql.DB, sources []*goose.Source) error {
	var kind string
	err := db.QueryRowContext(ctx, `SELECT type FROM sqlite_schema WHERE name = 'goose_db_version'`).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if kind != "table" {
		return errors.New("invalid migration history object")
	}
	rows, err := db.QueryContext(ctx, `SELECT id, version_id, is_applied, tstamp FROM goose_db_version ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()

	i := 0
	var lastID int64
	for rows.Next() {
		var id, version, applied int64
		var stamp any
		if err := rows.Scan(&id, &version, &applied, &stamp); err != nil {
			return err
		}
		if id <= lastID || applied != 1 || i > len(sources) {
			return errors.New("invalid migration history record")
		}
		var want int64
		if i > 0 {
			want = sources[i-1].Version
		}
		if version != want {
			return fmt.Errorf("unexpected migration history version %d, want %d", version, want)
		}
		lastID = id
		i++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if i == 0 {
		return errors.New("empty migration history")
	}
	return nil
}
