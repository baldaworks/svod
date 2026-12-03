package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/baldaworks/svod/internal/embeddings"
	"github.com/baldaworks/svod/internal/source"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCPReadsThePublishedScope(t *testing.T) {
	first, commitFirst := fixture(t)
	revision := commitFirst("cars")
	second, commitSecond := fixture(t)
	commitSecond("other scope")
	var offline atomic.Bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if offline.Load() {
			http.Error(w, "offline", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte(`{"data":[{"index":0,"embedding":[1,0]}]}`))
	}))
	defer provider.Close()
	s, err := New(Config{
		StateDir:   t.TempDir(),
		Embeddings: embeddings.Config{Endpoint: provider.URL, Model: "fixture", Dimensions: 2},
		Sources:    []source.Config{{ID: "first", Remote: first}, {ID: "second", Remote: second}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, id := range []string{"first", "second"} {
		if _, err := s.Sync(ctx, id); err != nil {
			t.Fatal(err)
		}
	}

	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	if _, err := s.MCPServer().Connect(ctx, serverTransport, nil); err != nil {
		t.Fatal(err)
	}
	client, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	tools, err := client.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 2 || tools.Tools[0].Name != "read_page" || tools.Tools[1].Name != "search" {
		t.Fatalf("tools: %+v, %v", tools, err)
	}
	search := func() *mcp.CallToolResult {
		t.Helper()
		result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "search", Arguments: searchInput{Scope: "first", Query: "vehicles"}})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	got := search()
	var hits searchOutput
	bytes, err := json.Marshal(got.StructuredContent)
	if err != nil || json.Unmarshal(bytes, &hits) != nil || got.IsError ||
		hits.Revision != revision || len(hits.Results) != 1 || hits.Results[0].Snippet != "a.md\n\ncars" {
		t.Fatalf("semantic search failed: %+v, %v", got, err)
	}
	offline.Store(true)
	if got := search(); !got.IsError {
		t.Fatalf("search succeeded without embeddings: %+v", got)
	}
	page, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "read_page", Arguments: readInput{Scope: "second", Path: "a.md"}})
	var content readOutput
	if err != nil || page.IsError {
		t.Fatalf("reading an indexed page failed: %+v %v", page, err)
	}
	bytes, err = json.Marshal(page.StructuredContent)
	if err != nil || json.Unmarshal(bytes, &content) != nil || content.Scope != "second" ||
		content.Markdown != "---\ntype: Guide\n---\nother scope\n" {
		t.Fatalf("unexpected page: %+v %v", page, err)
	}
}
