package service

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/baldaworks/svod/internal/index"
	"github.com/baldaworks/svod/internal/source"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxResults = 50

type searchInput struct {
	Scope string `json:"scope" jsonschema:"ID of the Git source to search"`
	Query string `json:"query" jsonschema:"Natural language or keyword query"`
	Limit *int   `json:"limit,omitempty" jsonschema:"Number of results, 1 to 50 (default 10)"`
}

type searchHit struct {
	Path    string `json:"path"`
	Title   string `json:"title"`
	Snippet string `json:"snippet"`
}

type searchOutput struct {
	Scope    string      `json:"scope"`
	Revision string      `json:"revision"`
	Results  []searchHit `json:"results"`
}

type readInput struct {
	Scope string `json:"scope" jsonschema:"ID of the Git source that contains the page"`
	Path  string `json:"path" jsonschema:"Relative page path returned by search"`
}

type readOutput struct {
	Scope    string `json:"scope"`
	Path     string `json:"path"`
	Revision string `json:"revision"`
	Markdown string `json:"markdown"`
}

// MCPServer exposes search and page reading over a caller-selected MCP transport.
func (s *Service) MCPServer() *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "svod", Version: "0.1.0"}, nil)
	mcp.AddTool(server, &mcp.Tool{
		Name: "search", Description: "Search OKF pages in a Git source using lexical and semantic ranking.",
	}, s.search)
	mcp.AddTool(server, &mcp.Tool{
		Name: "read_page", Description: "Read an OKF page from the published snapshot of a Git source.",
	}, s.readPage)
	return server
}

func (s *Service) search(ctx context.Context, _ *mcp.CallToolRequest, input searchInput) (*mcp.CallToolResult, searchOutput, error) {
	var out searchOutput
	sc, ok := s.scopes[input.Scope]
	if !ok {
		return nil, out, ErrUnknownScope
	}
	query := strings.TrimSpace(input.Query)
	if query == "" || utf8.RuneCountInString(query) > 1000 {
		return nil, out, errors.New("query must contain 1 to 1000 characters")
	}
	limit := 10
	if input.Limit != nil {
		limit = *input.Limit
		if limit < 1 || limit > maxResults {
			return nil, out, errors.New("limit must be between 1 and 50")
		}
	}
	vector, err := s.embed.Query(ctx, query)
	if err != nil {
		return nil, out, err
	}
	candidates, err := sc.store.Search(ctx, sc.key, s.embed.Space(), query, vector, 4*limit)
	if err != nil {
		return nil, out, toolIndexError(ctx, err)
	}
	return nil, searchOutput{Scope: input.Scope, Revision: candidates.Revision, Results: fuse(candidates, limit)}, nil
}

func (s *Service) readPage(ctx context.Context, _ *mcp.CallToolRequest, input readInput) (*mcp.CallToolResult, readOutput, error) {
	var out readOutput
	sc, ok := s.scopes[input.Scope]
	if !ok {
		return nil, out, ErrUnknownScope
	}
	if !source.ValidPagePath(input.Path) {
		return nil, out, errors.New("path must be a relative OKF page path")
	}
	markdown, revision, err := sc.store.Page(ctx, sc.key, input.Path)
	if err != nil {
		return nil, out, toolIndexError(ctx, err)
	}
	return nil, readOutput{Scope: input.Scope, Path: input.Path, Revision: revision, Markdown: markdown}, nil
}

func toolIndexError(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, index.ErrNotReady), errors.Is(err, index.ErrPageNotFound):
		return err
	default:
		slog.Error("could not read scope index", "error", err)
		return errors.New("could not read scope index")
	}
}

func fuse(c index.Candidates, limit int) []searchHit {
	type ranked struct {
		index.Candidate
		score float64
	}
	byPath := make(map[string]ranked)
	// Reciprocal rank fusion gives comparable weight to ranks from unrelated
	// scoring scales. Prefer the semantic passage when both channels find a page.
	for _, matches := range [][]index.Candidate{c.Lexical, c.Semantic} {
		for i, match := range matches {
			r := byPath[match.Path]
			if r.Path == "" || match.Snippet != "" {
				r.Candidate = match
			}
			r.score += 1 / float64(61+i)
			byPath[match.Path] = r
		}
	}
	ordered := make([]ranked, 0, len(byPath))
	for _, r := range byPath {
		ordered = append(ordered, r)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].score != ordered[j].score {
			return ordered[i].score > ordered[j].score
		}
		return ordered[i].Path < ordered[j].Path
	})
	output := make([]searchHit, 0, min(limit, len(ordered)))
	for _, r := range ordered[:min(limit, len(ordered))] {
		output = append(output, searchHit{Path: r.Path, Title: r.Title, Snippet: r.Snippet})
	}
	return output
}
