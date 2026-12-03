package index

import (
	"context"
	"strings"
	"testing"
)

func TestMigrateLegacyIndex(t *testing.T) {
	ctx := context.Background()
	store := New(t.TempDir())
	db, err := store.open(true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Schema used by releases before Goose.
	_, err = db.ExecContext(ctx, `
CREATE TABLE publication (
	singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
	source TEXT NOT NULL, revision TEXT NOT NULL, model TEXT NOT NULL
);
CREATE TABLE pages (path TEXT PRIMARY KEY, title TEXT NOT NULL, markdown TEXT NOT NULL);
CREATE VIRTUAL TABLE lexical USING fts5(path UNINDEXED, title, description, tags, body);
CREATE TABLE vectors (
	path TEXT NOT NULL, ordinal INTEGER NOT NULL, passage TEXT NOT NULL, embedding BLOB NOT NULL,
	PRIMARY KEY (path, ordinal)
);
`)
	if err != nil {
		t.Fatal(err)
	}
	v := Version{Source: "handbook", Revision: "existing", Model: "model"}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO publication VALUES (1, 'handbook', 'existing', 'model');
		INSERT INTO pages VALUES ('guide.md', 'Guide', 'original');
		INSERT INTO lexical VALUES ('guide.md', 'Guide', '', '', 'vehicle');
		INSERT INTO vectors VALUES ('guide.md', 0, 'vehicle', X'0000803f00000000');
	`); err != nil {
		t.Fatal(err)
	}

	for range 2 {
		if err := store.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	err = db.QueryRowContext(ctx, `SELECT count(*) FROM goose_db_version WHERE version_id = 1 AND is_applied = 1`).Scan(&count)
	if err != nil || count != 1 {
		t.Fatalf("version 1 records = %d, error = %v", count, err)
	}
	markdown, rev, err := store.Page(ctx, v.Source, "guide.md")
	if err != nil || markdown != "original" || rev != v.Revision {
		t.Fatalf("page after migration = %q, %q, %v", markdown, rev, err)
	}
	got, err := store.Search(ctx, v.Source, v.Model, "vehicle", [][]float32{{1, 0}}, 5)
	if err != nil || len(got.Lexical) != 1 || len(got.Semantic) != 1 {
		t.Fatalf("search after migration = %+v, %v", got, err)
	}

	if _, err := db.ExecContext(ctx, `INSERT INTO goose_db_version (version_id, is_applied) VALUES (3, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "migration history") {
		t.Fatalf("migration with history from a newer binary = %v", err)
	}
}
