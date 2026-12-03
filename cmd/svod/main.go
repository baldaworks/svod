// Command svod synchronizes Git documentation and serves an MCP endpoint.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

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
		fmt.Fprintln(stderr, "Usage: svod [-config file] serve | sync <source>")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	command := flags.Args()
	if !(len(command) == 1 && command[0] == "serve") &&
		!(len(command) == 2 && command[0] == "sync") {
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
	return serve(ctx, svc)
}

func serve(ctx context.Context, svc *service.Service) error {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.Schedule(ctx)
	}()
	server := svc.MCPServer()
	err := server.Run(ctx, &mcp.StdioTransport{})
	cancel()
	<-done
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}
