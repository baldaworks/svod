package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// Candidate identifies a page and its matching passage.
type Candidate struct {
	Path    string
	Title   string
	Snippet string
}

// Candidates returns independently ranked lists from the same snapshot.
type Candidates struct {
	Revision string
	Lexical  []Candidate
	Semantic []Candidate
}

// Search reads the two search channels within one transactional snapshot.
func (s Store) Search(ctx context.Context, sourceKey, model, query string, vectors [][]float32, limit int) (Candidates, error) {
	if limit < 1 || model == "" || len(vectors) == 0 {
		return Candidates{}, errors.New("invalid index search")
	}
	db, tx, v, err := s.read(ctx, sourceKey, model)
	if err != nil {
		return Candidates{}, err
	}
	defer db.Close()
	defer tx.Rollback()
	rankLexical := knowlLexicalSearch
	if v.Format == 0 {
		rankLexical = legacyLexicalSearch
	}
	lexical, err := rankLexical(ctx, tx, query, limit)
	if err != nil {
		return Candidates{}, fmt.Errorf("lexical search: %w", err)
	}
	semantic, err := semanticSearch(ctx, tx, vectors, limit, v.Format == 0)
	if err != nil {
		return Candidates{}, fmt.Errorf("semantic search: %w", err)
	}
	return Candidates{Revision: v.Revision, Lexical: lexical, Semantic: semantic}, nil
}

func legacyLexicalSearch(ctx context.Context, tx *sql.Tx, query string, limit int) ([]Candidate, error) {
	terms := strings.FieldsFunc(query, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) })
	if len(terms) == 0 {
		return nil, nil
	}
	terms = terms[:min(len(terms), 64)]
	for i, term := range terms {
		terms[i] = "\"" + term + "\""
	}
	const stmt = `SELECT path, title, snippet(lexical, 4, '', '', '…', 24) FROM lexical
		WHERE lexical MATCH ? ORDER BY bm25(lexical), path LIMIT ?`
	rows, err := tx.QueryContext(ctx, stmt, strings.Join(terms, " OR "), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var matches []Candidate
	for rows.Next() {
		var c Candidate
		if err := rows.Scan(&c.Path, &c.Title, &c.Snippet); err != nil {
			return nil, err
		}
		c.Snippet = runePrefix(c.Snippet, 600)
		matches = append(matches, c)
	}
	return matches, rows.Err()
}

// semanticSearch adapts Knowl's native SQLite rankDensePagesTx to a single
// source per database. The scalar validity check runs before selecting winners.
func semanticSearch(ctx context.Context, tx *sql.Tx, queries [][]float32, limit int, legacy bool) ([]Candidate, error) {
	if len(queries) == 0 || len(queries) > 4 {
		return nil, errors.New("invalid number of query vectors")
	}
	values := make([]string, len(queries))
	args := make([]any, 0, len(queries)+2)
	for i, vector := range queries {
		if len(vector) != len(queries[0]) {
			return nil, errors.New("query embedding dimensions differ")
		}
		blob, err := encodeVector(vector)
		if err != nil {
			return nil, err
		}
		values[i] = "(?)"
		args = append(args, blob)
	}
	args = append(args, legacy, limit)
	rows, err := tx.QueryContext(ctx, `WITH queries(vector) AS (VALUES `+strings.Join(values, ",")+`),
		scored AS MATERIALIZED (
			SELECT v.path, v.ordinal, 1-vec_distance_cosine(v.embedding,q.vector) AS score
			FROM vectors v CROSS JOIN queries q
		), invalid AS (
			SELECT EXISTS(SELECT 1 FROM scored WHERE score IS NULL OR abs(score)>1.7976931348623157e308) AS bad
		), chunk_best AS (
			SELECT path,ordinal,MAX(score) AS score FROM scored GROUP BY path,ordinal
		), page_ordered AS (
			SELECT path,ordinal,score,ROW_NUMBER() OVER (PARTITION BY path ORDER BY score DESC,ordinal ASC) AS winner
			FROM chunk_best
		), winners AS (
			SELECT path,ordinal,score FROM page_ordered WHERE winner=1 AND (NOT ? OR score>0)
			ORDER BY score DESC,path COLLATE BINARY ASC LIMIT ?
		)
		SELECT w.path,p.title,v.passage,i.bad FROM invalid i
		LEFT JOIN winners w ON i.bad=0
		LEFT JOIN vectors v ON v.path=w.path AND v.ordinal=w.ordinal
		LEFT JOIN pages p ON p.path=w.path
		ORDER BY w.score DESC,w.path COLLATE BINARY ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var matches []Candidate
	for rows.Next() {
		var path, title, snippet sql.NullString
		var invalid bool
		if err := rows.Scan(&path, &title, &snippet, &invalid); err != nil {
			return nil, err
		}
		if invalid {
			return nil, errors.New("invalid search similarity")
		}
		if !path.Valid {
			continue
		}
		if !title.Valid || !snippet.Valid {
			return nil, errors.New("missing indexed passage")
		}
		matches = append(matches, Candidate{Path: path.String, Title: title.String, Snippet: runePrefix(snippet.String, 600)})
	}
	return matches, rows.Err()
}
