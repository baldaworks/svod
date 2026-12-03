package index

import (
	"context"
	"database/sql"
	"strings"

	"github.com/baldaworks/svod/internal/index/lexical"
)

// knowlLexicalSearch adapts Knowl's strict-then-relaxed FTS search to one scope.
func knowlLexicalSearch(ctx context.Context, tx *sql.Tx, query string, limit int) ([]Candidate, error) {
	normalized, err := lexical.Normalize(query)
	if err != nil {
		return nil, err
	}
	terms := normalized.IndexTerms()
	strict, err := searchPhase(ctx, tx, strings.Join(terms, " AND "), normalized.Terms, limit)
	if err != nil || len(strict) == limit || len(terms) == 1 {
		return strict, err
	}
	relaxed, err := searchPhase(ctx, tx, strings.Join(terms, " OR "), normalized.Terms, limit)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(strict))
	for _, match := range strict {
		seen[match.Path] = true
	}
	for _, match := range relaxed {
		if !seen[match.Path] {
			strict = append(strict, match)
			if len(strict) == limit {
				break
			}
		}
	}
	return strict, nil
}

func searchPhase(ctx context.Context, tx *sql.Tx, match string, terms []string, limit int) ([]Candidate, error) {
	const stmt = `SELECT p.path, p.title, s.tags, s.description, s.body
		FROM lexical_knowl JOIN pages p ON p.path=lexical_knowl.path
		JOIN page_signals s ON s.path=p.path WHERE lexical_knowl MATCH ?
		ORDER BY bm25(lexical_knowl, 0, 10, 4, 7, 1) ASC, p.path COLLATE BINARY ASC LIMIT ?`
	rows, err := tx.QueryContext(ctx, stmt, match, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var candidates []Candidate
	for rows.Next() {
		var c Candidate
		var fields lexical.DocumentFields
		if err := rows.Scan(&c.Path, &fields.Title, &fields.Tags, &fields.Description, &fields.Body); err != nil {
			return nil, err
		}
		c.Title = fields.Title
		c.Snippet = lexical.ExcerptFields("", fields, terms, 600)
		candidates = append(candidates, c)
	}
	return candidates, rows.Err()
}
