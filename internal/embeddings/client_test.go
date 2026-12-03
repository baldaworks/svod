package embeddings

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestEmbeddingProtocol(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
			Model string   `json:"model"`
		}
		if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "model" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		switch {
		case len(req.Input) == 2 && req.Input[0] == "p:a" && req.Input[1] == "p:b":
			fmt.Fprint(w, `{"data":[{"index":1,"embedding":[0,4]},{"index":0,"embedding":[3,0]}]}`)
		case len(req.Input) == 1 && req.Input[0] == "q:a":
			fmt.Fprint(w, `{"data":[{"index":0,"embedding":[0,1]}]}`)
		case len(req.Input) == 1 && req.Input[0] == "q:invalid":
			fmt.Fprint(w, `{"data":[{"index":0,"embedding":[0,0]}]}`)
		default:
			http.Error(w, "provider error", http.StatusServiceUnavailable)
		}
	}))
	defer s.Close()
	ctx := context.Background()
	client, err := New(Config{Endpoint: s.URL, Model: "model", Dimensions: 2, PassagePrefix: "p:", QueryPrefix: "q:"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := client.Passages(ctx, []string{"a", "b"})
	if err != nil || len(got) != 2 || got[0][0] != 1 || got[1][1] != 1 {
		t.Fatalf("Passages() = %v, %v", got, err)
	}
	query, err := client.Query(ctx, "a")
	if err != nil || len(query) != 1 || len(query[0]) != 2 || query[0][1] != 1 {
		t.Fatalf("Query() = %v, %v", query, err)
	}
	for _, text := range []string{"invalid", "offline"} {
		if _, err := client.Query(ctx, text); err == nil {
			t.Errorf("Query(%q) unexpectedly succeeded", text)
		}
	}
	if _, err := New(Config{}); err == nil {
		t.Fatal("missing configuration accepted")
	}
}
