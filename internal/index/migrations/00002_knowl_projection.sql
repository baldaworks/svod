-- +goose Up
ALTER TABLE publication ADD COLUMN projection_format INTEGER NOT NULL DEFAULT 0;

CREATE VIRTUAL TABLE lexical_knowl USING fts5(
	path UNINDEXED, title, description, tags, body
);
CREATE TABLE page_signals (
	path TEXT PRIMARY KEY, tags TEXT NOT NULL, description TEXT NOT NULL, body TEXT NOT NULL
);
