-- +goose Up
-- Earlier releases created these tables on first publication.
CREATE TABLE IF NOT EXISTS publication (
	singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
	source TEXT NOT NULL,
	revision TEXT NOT NULL,
	model TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS pages (
	path TEXT PRIMARY KEY, title TEXT NOT NULL, markdown TEXT NOT NULL
);
CREATE VIRTUAL TABLE IF NOT EXISTS lexical USING fts5(
	path UNINDEXED, title, description, tags, body
);
CREATE TABLE IF NOT EXISTS vectors (
	path TEXT NOT NULL, ordinal INTEGER NOT NULL, passage TEXT NOT NULL, embedding BLOB NOT NULL,
	PRIMARY KEY (path, ordinal)
);
