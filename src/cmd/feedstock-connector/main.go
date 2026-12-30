// Command feedstock-connector is the connector operator binary.
package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/original-coding/feedstock/src/internal/connector/config"
	"github.com/original-coding/feedstock/src/internal/connector/instance"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	// health is a small local probe for container/installation health checks;
	// all user-facing lifecycle commands live in the instance package.
	if len(args) > 0 && args[0] == "health" {
		return runHealthCommand(args[1:])
	}
	return instance.Run(context.Background(), args, instance.Options{
		Version:    releaseVersion(),
		AppVersion: appVersion,
	})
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
