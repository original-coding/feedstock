// Command feedstock-connector is the connector operator binary.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/original-coding/feedstock/src/internal/connector/app"
	"github.com/original-coding/feedstock/src/internal/connector/config"
	"github.com/original-coding/feedstock/src/internal/connector/mcp"
	"github.com/original-coding/feedstock/src/internal/connector/setup"
)

const usage = `feedstock-connector

Usage:
  feedstock-connector serve --config <path>   start the connector HTTPS and local MCP listeners
  feedstock-connector health --config <path>  check the configured HTTPS and local MCP listeners
  feedstock-connector --version              show the release version
  feedstock-connector --help                 show this help

The serve command reads connector.json and listens on the configured HTTPS port; the
local MCP listener binds 127.0.0.1:<mcp_listen_port> and serves only POST /mcp.
`

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return 2
	}
	switch args[0] {
	case "serve":
		return runServe(args[1:])
	case "setup":
		return setup.Run(args[1:], setup.WithReleaseVersion(releaseVersion()))
	case "ca":
		return setup.RunCA(args[1:], setup.WithReleaseVersion(releaseVersion()))
	case "health":
		return runHealthCommand(args[1:])
	case "--version", "-V", "version":
		fmt.Fprintf(os.Stdout, "feedstock-connector %s\n", releaseVersion())
		return 0
	case "--help", "-h", "help":
		fmt.Fprint(os.Stdout, usage)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n%s", args[0], usage)
		return 2
	}
}

func runHealthCommand(args []string) int {
	configPath := ""
	jsonOutput := false
	timeout := 3 * time.Second
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--help" || arg == "-h":
			fmt.Fprintln(os.Stdout, "Usage: feedstock-connector health --config <path> [--json] [--timeout 3s]")
			return 0
		case arg == "--json":
			jsonOutput = true
		case arg == "--config":
			if i+1 >= len(args) || args[i+1] == "" || strings.HasPrefix(args[i+1], "--") {
				fmt.Fprintln(os.Stderr, "error: --config requires a path")
				return 2
			}
			configPath = args[i+1]
			i++
		case strings.HasPrefix(arg, "--config="):
			configPath = strings.TrimPrefix(arg, "--config=")
		case arg == "--timeout":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "error: --timeout requires a duration")
				return 2
			}
			parsed, err := time.ParseDuration(args[i+1])
			if err != nil || parsed <= 0 {
				fmt.Fprintln(os.Stderr, "error: invalid --timeout")
				return 2
			}
			timeout = parsed
			i++
		case strings.HasPrefix(arg, "--timeout="):
			parsed, err := time.ParseDuration(strings.TrimPrefix(arg, "--timeout="))
			if err != nil || parsed <= 0 {
				fmt.Fprintln(os.Stderr, "error: invalid --timeout")
				return 2
			}
			timeout = parsed
		default:
			fmt.Fprintf(os.Stderr, "error: unknown argument: %s\n", arg)
			return 2
		}
	}
	if configPath == "" {
		fmt.Fprintln(os.Stderr, "error: --config <path> is required")
		return 2
	}
	cfg, configErr := config.Load(configPath)
	if configErr != nil {
		fmt.Fprintf(os.Stderr, "error: %s\n", configErr.Error())
		return 2
	}
	host := cfg.ListenHost
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	checks := []struct {
		name string
		addr string
	}{
		{"https", net.JoinHostPort(host, fmt.Sprintf("%d", cfg.ListenPort))},
		{"mcp", net.JoinHostPort("127.0.0.1", fmt.Sprintf("%d", cfg.MCPListenPort))},
	}
	for _, check := range checks {
		conn, err := net.DialTimeout("tcp", check.addr, timeout)
		if err != nil {
			if jsonOutput {
				fmt.Fprintf(os.Stdout, "{\"status\":\"unavailable\",\"check\":\"%s\"}\n", check.name)
			} else {
				fmt.Fprintf(os.Stderr, "unavailable: %s listener %s is not reachable\n", check.name, check.addr)
			}
			return 1
		}
		_ = conn.Close()
	}
	if jsonOutput {
		fmt.Fprintf(os.Stdout, "{\"status\":\"ok\",\"listen_port\":%d,\"mcp_listen_port\":%d}\n", cfg.ListenPort, cfg.MCPListenPort)
	} else {
		fmt.Fprintf(os.Stdout, "ok: HTTPS %s and local MCP 127.0.0.1:%d are reachable\n", net.JoinHostPort(host, fmt.Sprintf("%d", cfg.ListenPort)), cfg.MCPListenPort)
	}
	return 0
}

func runServe(args []string) int {
	configPath := ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--help" || arg == "-h":
			fmt.Fprint(os.Stdout, "Usage: feedstock-connector serve --config <path>\n")
			return 0
		case arg == "--version" || arg == "-V":
			fmt.Fprintf(os.Stdout, "feedstock-connector %s\n", releaseVersion())
			return 0
		case arg == "--config":
			if i+1 >= len(args) || args[i+1] == "" || strings.HasPrefix(args[i+1], "--") {
				fmt.Fprintln(os.Stderr, "error: --config requires a path")
				return 2
			}
			configPath = args[i+1]
			i++
		case strings.HasPrefix(arg, "--config="):
			configPath = strings.TrimPrefix(arg, "--config=")
			if configPath == "" {
				fmt.Fprintln(os.Stderr, "error: --config requires a path")
				return 2
			}
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(os.Stderr, "error: unknown argument: %s\n", arg)
			return 2
		default:
			fmt.Fprintf(os.Stderr, "error: unexpected argument: %s\n", arg)
			return 2
		}
	}
	if configPath == "" {
		fmt.Fprintln(os.Stderr, "error: --config <path> is required")
		return 2
	}
	cfg, configErr := config.Load(configPath)
	if configErr != nil {
		fmt.Fprintf(os.Stderr, "error: %s\n", configErr.Error())
		return 2
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	absoluteConfigPath, err := filepath.Abs(configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error: unable to resolve config path")
		return 2
	}
	mcpHandler, err := mcp.NewHandler(cfg, filepath.Dir(absoluteConfigPath), logger, mcp.WithVersion(appVersion))
	if err != nil {
		logger.Error("failed to initialize local MCP", "error", err.Error())
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	handle, err := app.Start(ctx, cfg, app.Options{Logger: logger, MCPHandler: mcpHandler})
	if err != nil {
		logger.Error("failed to start connector", "error", err.Error())
		return 1
	}
	logger.Info("connector started")
	<-ctx.Done()
	logger.Info("connector stopping", "reason", "signal")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := handle.Close(shutdownCtx); err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("connector shutdown failed", "error", err.Error())
		return 1
	}
	logger.Info("connector stopped")
	return 0
}
