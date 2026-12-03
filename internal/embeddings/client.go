// Package embeddings implements the embedding API used for indexing and search.
package embeddings

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"time"
)

const (
	maxDimensions = 8192
	maxResponse   = 16 << 20
)

// Config identifies a compatible embedding endpoint and model space.
type Config struct {
	PassageRunes  int    `yaml:"passage_runes"`
	Endpoint      string `yaml:"endpoint"`
	Model         string `yaml:"model"`
	Revision      string `yaml:"revision"`
	Dimensions    int    `yaml:"dimensions"`
	APIKeyEnv     string `yaml:"api_key_env"`
	QueryPrefix   string `yaml:"query_prefix"`
	PassagePrefix string `yaml:"passage_prefix"`
}

// Client requests query and passage embeddings from an OpenAI-compatible API.
type Client struct {
	cfg   Config
	http  *http.Client
	token string
	space string
}

// New validates the required configuration without contacting the endpoint.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("embeddings require an HTTP(S) endpoint without credentials, query, or fragment")
	}
	if cfg.Model == "" || cfg.Dimensions < 1 || cfg.Dimensions > maxDimensions {
		return nil, fmt.Errorf("embeddings require a model and dimensions between 1 and %d", maxDimensions)
	}
	if cfg.PassageRunes == 0 {
		cfg.PassageRunes = 1200
	}
	if cfg.PassageRunes < 1 || cfg.PassageRunes > 1200 {
		return nil, errors.New("passage_runes must be between 1 and 1200")
	}
	var token string
	if cfg.APIKeyEnv != "" {
		token = os.Getenv(cfg.APIKeyEnv)
		if token == "" {
			return nil, errors.New("the embedding API key environment variable is empty")
		}
	}
	settings := []any{cfg.Endpoint, cfg.Model, cfg.Revision, cfg.Dimensions, cfg.QueryPrefix, cfg.PassagePrefix}
	if cfg.PassageRunes != 1200 {
		settings = append(settings, cfg.PassageRunes)
	}
	identity, err := json.Marshal(settings)
	if err != nil {
		return nil, err
	}
	return &Client{
		cfg: cfg, token: token, space: fmt.Sprintf("%x", sha256.Sum256(identity)),
		http: &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}, nil
}

// PassageRunes bounds the body of each indexed passage.
func (c *Client) PassageRunes() int { return c.cfg.PassageRunes }

// Space identifies the endpoint, model and preprocessing of the vectors.
func (c *Client) Space() string { return c.space }

// Passages returns normalized vectors for the given index passages.
func (c *Client) Passages(ctx context.Context, passages []string) ([][]float32, error) {
	return c.embed(ctx, passages, c.cfg.PassagePrefix)
}

// Query returns a normalized vector for one search query.
func (c *Client) Query(ctx context.Context, query string) ([]float32, error) {
	vectors, err := c.embed(ctx, []string{query}, c.cfg.QueryPrefix)
	if err != nil {
		return nil, err
	}
	return vectors[0], nil
}

func (c *Client) embed(ctx context.Context, texts []string, prefix string) ([][]float32, error) {
	input := make([]string, len(texts))
	for i, text := range texts {
		input[i] = prefix + text
	}
	payload, err := json.Marshal(struct {
		Model string   `json:"model"`
		Input []string `json:"input"`
	}{Model: c.cfg.Model, Input: input})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.Endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, errors.New("create embedding request")
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("embedding endpoint is unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("embedding endpoint returned HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(raw) > maxResponse {
		return nil, errors.New("could not read bounded embedding response")
	}
	var body struct {
		Data []struct {
			Index     *int      `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || len(body.Data) != len(texts) {
		return nil, errors.New("invalid embedding response")
	}
	vectors := make([][]float32, len(texts))
	for _, row := range body.Data {
		if row.Index == nil || *row.Index < 0 || *row.Index >= len(vectors) ||
			vectors[*row.Index] != nil || len(row.Embedding) != c.cfg.Dimensions ||
			!normalize(row.Embedding) {
			return nil, errors.New("invalid embedding vector")
		}
		vectors[*row.Index] = row.Embedding
	}
	return vectors, nil
}

func normalize(vector []float32) bool {
	var norm float64
	for _, x := range vector {
		v := float64(x)
		norm += v * v
	}
	if norm == 0 || math.IsNaN(norm) || math.IsInf(norm, 0) {
		return false
	}
	norm = math.Sqrt(norm)
	for i, x := range vector {
		vector[i] = float32(float64(x) / norm)
	}
	return true
}
