package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestReleaseWithGitAndMCP(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the release binary")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	dir := t.TempDir()
	binary := filepath.Join(dir, "svod")
	build := exec.CommandContext(ctx, "go", "build", "-o", binary, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}

	north := makeRepository(t, filepath.Join(dir, "north"))
	south := makeRepository(t, filepath.Join(dir, "south"))
	start := north("north initial", map[string]string{
		"shared.md":   okf("vehicle"),
		"related.md":  okf("car transport"),
		"ordinary.md": "vehicle outside OKF",
	})
	south("south initial", map[string]string{"shared.md": okf("south content")})

	var offline atomic.Bool
	embedding := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if offline.Load() {
			http.Error(w, "offline", http.StatusServiceUnavailable)
			return
		}
		var request struct{ Input []string }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		data := make([]map[string]any, 0, len(request.Input))
		for i, text := range request.Input {
			vector := []int{0, 1}
			if strings.Contains(text, "car transport") || strings.HasPrefix(text, "q:") {
				vector = []int{1, 0}
			}
			data = append(data, map[string]any{"index": i, "embedding": vector})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer embedding.Close()

	config := filepath.Join(dir, "svod.yaml")
	body := fmt.Sprintf(`
sync_interval: 200ms
mcp:
  listen_addr: "127.0.0.1:0"
embeddings:
  endpoint: %s
  model: fixture
  dimensions: 2
  query_prefix: "q:"
sources:
  - id: north
    remote: north
  - id: south
    remote: south
`, embedding.URL)
	if err := os.WriteFile(config, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "PATH="+t.TempDir(), "SVOD_CONFIG="+config)
	command := func(args ...string) *exec.Cmd {
		c := exec.CommandContext(ctx, binary, args...)
		c.Env = env
		return c
	}
	connect := func(args ...string) *mcp.ClientSession {
		t.Helper()
		cmd := command(args...)
		cmd.Stderr = os.Stderr
		client := mcp.NewClient(&mcp.Implementation{Name: "release-test"}, nil)
		session, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
		if err != nil {
			t.Fatalf("MCP connect: %v", err)
		}
		t.Cleanup(func() { session.Close() })
		return session
	}
	read := func(s *mcp.ClientSession, scope, path string) map[string]any {
		t.Helper()
		r, err := s.CallTool(ctx, &mcp.CallToolParams{
			Name: "read_page", Arguments: map[string]string{"scope": scope, "path": path},
		})
		if err != nil {
			t.Fatal(err)
		}
		if r.IsError {
			return nil
		}
		return r.StructuredContent.(map[string]any)
	}
	waitRevision := func(s *mcp.ClientSession, scope, want string) map[string]any {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if page := read(s, scope, "shared.md"); page != nil && page["revision"] == want {
				return page
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("scope %q did not publish %s", scope, want)
		return nil
	}

	session := connect("serve", "stdio")
	waitRevision(session, "north", start)
	tools, err := session.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 2 {
		t.Fatalf("ListTools() = %+v, %v", tools, err)
	}
	search := func(s *mcp.ClientSession) *mcp.CallToolResult {
		t.Helper()
		r, err := s.CallTool(ctx, &mcp.CallToolParams{
			Name: "search", Arguments: map[string]string{"scope": "north", "query": "vehicle"},
		})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	result := search(session)
	if result.IsError {
		t.Fatalf("search failed: %+v", result)
	}
	matches := result.StructuredContent.(map[string]any)["results"].([]any)
	paths := make(map[string]bool)
	for _, match := range matches {
		paths[match.(map[string]any)["path"].(string)] = true
	}
	if len(paths) != 2 || !paths["shared.md"] || !paths["related.md"] {
		t.Fatalf("hybrid search returned %v", paths)
	}
	if page := read(session, "north", "ordinary.md"); page != nil {
		t.Fatalf("non-OKF document visible: %v", page)
	}

	offline.Store(true)
	northNext := north("north edit", map[string]string{"shared.md": okf("north update"), "related.md": ""})
	if result := search(session); !result.IsError {
		t.Fatal("search succeeded with offline embeddings")
	}
	if out, err := command("sync", "north").CombinedOutput(); err == nil {
		t.Fatalf("sync succeeded with offline embeddings: %s", out)
	}
	if page := read(session, "north", "shared.md"); page == nil || page["revision"] != start {
		t.Fatalf("failed update changed publication: %v", page)
	}
	offline.Store(false)
	if out, err := command("sync", "north").CombinedOutput(); err != nil || !bytes.Contains(out, []byte(northNext)) {
		t.Fatalf("manual sync: %v %s", err, out)
	}
	waitRevision(session, "north", northNext)
	if page := read(session, "north", "related.md"); page != nil {
		t.Fatalf("deleted page is still visible: %v", page)
	}
	southNext := south("south edit", map[string]string{"shared.md": okf("updated south content")})
	page := waitRevision(session, "south", southNext)
	if page["markdown"] != okf("updated south content") {
		t.Fatalf("south returned wrong content: %v", page)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := connect("serve")
	waitRevision(restarted, "north", northNext)
	waitRevision(restarted, "south", southNext)
	if out, err := command("sync", "missing").CombinedOutput(); err == nil {
		t.Fatalf("unknown source succeeded: %s", out)
	}

	cmd := command("serve", "http")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
	}()
	lines := bufio.NewScanner(stderr)
	var endpoint string
	for lines.Scan() {
		if addr, ok := strings.CutPrefix(lines.Text(), "MCP listening at "); ok {
			endpoint = addr
			break
		}
	}
	if endpoint == "" {
		t.Fatalf("HTTP MCP did not start: %v", lines.Err())
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "release-test-http"}, nil)
	httpSession, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint}, nil)
	if err != nil {
		t.Fatalf("HTTP MCP connect: %v", err)
	}
	defer httpSession.Close()
	waitRevision(httpSession, "north", northNext)
	if result := search(httpSession); result.IsError {
		t.Fatalf("HTTP MCP search failed: %+v", result)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", "https://example.com")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign Origin returned %d, want %d", resp.StatusCode, http.StatusForbidden)
	}
}

func okf(body string) string { return "---\ntype: Guide\n---\n" + body + "\n" }

func makeRepository(t *testing.T, dir string) func(string, map[string]string) string {
	t.Helper()
	repo, err := git.PlainInitWithOptions(dir, &git.PlainInitOptions{
		InitOptions: git.InitOptions{DefaultBranch: plumbing.NewBranchReferenceName("main")},
	})
	if err != nil {
		t.Fatal(err)
	}
	work, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	return func(message string, files map[string]string) string {
		t.Helper()
		for path, content := range files {
			if content == "" {
				if _, err := work.Remove(path); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if err := os.WriteFile(filepath.Join(dir, path), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := work.Add(path); err != nil {
				t.Fatal(err)
			}
		}
		hash, err := work.Commit(message, &git.CommitOptions{Author: &object.Signature{Name: "Test", Email: "test@example.com"}})
		if err != nil {
			t.Fatal(err)
		}
		return hash.String()
	}
}
