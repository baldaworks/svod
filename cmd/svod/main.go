// Command svod synchronizes Git documentation and serves an MCP endpoint.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/baldaworks/svod/internal/service"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "svod:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	defaultConfig := os.Getenv("SVOD_CONFIG")
	if defaultConfig == "" {
		defaultConfig = "svod.yaml"
	}
	flags := flag.NewFlagSet("svod", flag.ContinueOnError)
	flags.SetOutput(stderr)
	configFile := flags.String("config", defaultConfig, "YAML configuration file")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "Usage: svod [-config file] serve [http|stdio] | sync <source>")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	command := flags.Args()
	var transport string
	switch {
	case len(command) == 1 && command[0] == "serve":
		transport = "stdio"
	case len(command) == 2 && command[0] == "serve" && (command[1] == "http" || command[1] == "stdio"):
		transport = command[1]
	case len(command) == 2 && command[0] == "sync":
	default:
		flags.Usage()
		return errors.New("invalid command")
	}
	cfg, err := service.LoadConfig(*configFile)
	if err != nil {
		return err
	}
	svc, err := service.New(cfg)
	if err != nil {
		return err
	}
	if command[0] == "sync" {
		result, err := svc.Sync(ctx, command[1])
		if err != nil {
			return err
		}
		return json.NewEncoder(stdout).Encode(result)
	}
	if err := svc.Migrate(ctx); err != nil {
		return err
	}
	server := svc.MCPServer()
	if transport == "stdio" {
		return serve(ctx, svc, func(ctx context.Context) error {
			return server.Run(ctx, &mcp.StdioTransport{})
		})
	}
	addr := cfg.MCP.ListenAddr
	if addr == "" {
		addr = "127.0.0.1:8090"
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("listen for MCP: %w", err)
	}
	defer listener.Close()
	return serve(ctx, svc, func(ctx context.Context) error {
		fmt.Fprintf(stderr, "MCP listening at http://%s/mcp\n", listener.Addr())
		return serveHTTP(ctx, listener, server)
	})
}

func serve(ctx context.Context, svc *service.Service, runTransport func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.Schedule(ctx)
	}()
	err := runTransport(ctx)
	cancel()
	<-done
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func serveHTTP(ctx context.Context, listener net.Listener, server *mcp.Server) error {
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
			http.Error(w, "invalid Origin", http.StatusForbidden)
			return
		}
		handler.ServeHTTP(w, r)
	})
	httpServer := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	defer httpServer.Close()
	done := make(chan error, 1)
	go func() { done <- httpServer.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := httpServer.Shutdown(shutdownCtx)
		if serveErr := <-done; !errors.Is(serveErr, http.ErrServerClosed) {
			return serveErr
		}
		return err
	}
}
