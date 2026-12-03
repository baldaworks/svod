// Package service coordinates Git synchronization and scope publication.
package service

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/baldaworks/svod/internal/embeddings"
	"github.com/baldaworks/svod/internal/source"
	"go.yaml.in/yaml/v3"
)

// Config configures the server and its standalone sync command.
type Config struct {
	StateDir     string            `yaml:"state_dir"`
	SyncInterval time.Duration     `yaml:"sync_interval"`
	SyncTimeout  time.Duration     `yaml:"sync_timeout"`
	MCP          MCPConfig         `yaml:"mcp"`
	Embeddings   embeddings.Config `yaml:"embeddings"`
	Sources      []source.Config   `yaml:"sources"`
}

// MCPConfig configures the Streamable HTTP listener.
type MCPConfig struct {
	ListenAddr string `yaml:"listen_addr"`
}

// LoadConfig reads a single YAML config file and resolves its local paths.
func LoadConfig(name string) (Config, error) {
	name, err := filepath.Abs(name)
	if err != nil {
		return Config{}, err
	}
	f, err := os.Open(name)
	if err != nil {
		return Config{}, fmt.Errorf("open config: %w", err)
	}
	defer f.Close()
	decoder := yaml.NewDecoder(f)
	decoder.KnownFields(true)
	var cfg Config
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("parse config: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return Config{}, errors.New("config must contain exactly one YAML document")
	}
	if cfg.StateDir == "" {
		cfg.StateDir = ".svod"
	}
	if !filepath.IsAbs(cfg.StateDir) {
		cfg.StateDir = filepath.Join(filepath.Dir(name), cfg.StateDir)
	}
	for i := range cfg.Sources {
		if err := cfg.Sources[i].ResolveLocal(filepath.Dir(name)); err != nil {
			return Config{}, fmt.Errorf("source %q: %w", cfg.Sources[i].ID, err)
		}
	}
	return cfg, nil
}
