package index

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"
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
func (s Store) Search(ctx context.Context, sourceKey, model, query string, vector []float32, limit int) (Candidates, error) {
	if limit < 1 || model == "" || len(vector) == 0 {
		return Candidates{}, errors.New("invalid index search")
	}
	db, tx, v, err := s.read(ctx, sourceKey, model)
	if err != nil {
		return Candidates{}, err
	}
	defer db.Close()
	defer tx.Rollback()
	lexical, err := lexicalSearch(ctx, tx, query, limit)
	if err != nil {
		return Candidates{}, fmt.Errorf("lexical search: %w", err)
	}
	semantic, err := semanticSearch(ctx, tx, vector, limit)
	if err != nil {
		return Candidates{}, fmt.Errorf("semantic search: %w", err)
	}
	return Candidates{Revision: v.Revision, Lexical: lexical, Semantic: semantic}, nil
}

func lexicalSearch(ctx context.Context, tx *sql.Tx, query string, limit int) ([]Candidate, error) {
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

type scored struct {
	c     Candidate
	score float64
}

func semanticSearch(ctx context.Context, tx *sql.Tx, query []float32, limit int) ([]Candidate, error) {
	const stmt = `SELECT page.path, page.title, v.passage, v.embedding FROM vectors v
		JOIN pages page ON page.path = v.path ORDER BY v.path, v.ordinal`
	rows, err := tx.QueryContext(ctx, stmt)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	best := make(map[string]scored)
	for rows.Next() {
		var c Candidate
		var blob []byte
		if err := rows.Scan(&c.Path, &c.Title, &c.Snippet, &blob); err != nil {
			return nil, err
		}
		if len(blob) != 4*len(query) {
			return nil, errors.New("stored and query embedding dimensions differ")
		}
		var score float64
		for i, x := range query {
			y := math.Float32frombits(binary.LittleEndian.Uint32(blob[4*i:]))
			score += float64(x) * float64(y)
		}
		if math.IsNaN(score) || math.IsInf(score, 0) {
			return nil, errors.New("invalid search similarity")
		}
		if old, exists := best[c.Path]; score > 0 && (!exists || score > old.score) {
			c.Snippet = runePrefix(c.Snippet, 600)
			best[c.Path] = scored{c: c, score: score}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ranked := make([]scored, 0, len(best))
	for _, match := range best {
		ranked = append(ranked, match)
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].c.Path < ranked[j].c.Path
	})
	matches := make([]Candidate, 0, min(limit, len(ranked)))
	for _, match := range ranked[:min(limit, len(ranked))] {
		matches = append(matches, match.c)
	}
	return matches, nil
}
