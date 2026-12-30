// Package app wires the connector's HTTPS listener, local MCP listener, storage and heartbeat.
package app

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/original-coding/feedstock/src/internal/connector/center"
	"github.com/original-coding/feedstock/src/internal/connector/config"
	"github.com/original-coding/feedstock/src/internal/connector/fetch"
	"github.com/original-coding/feedstock/src/internal/connector/heartbeat"
	"github.com/original-coding/feedstock/src/internal/connector/ingest"
	"github.com/original-coding/feedstock/src/internal/connector/server"
	"github.com/original-coding/feedstock/src/internal/connector/storage"
)

// Options allows the caller to inject the local MCP handler and test hooks.
type Options struct {
	// MCPHandler serves the local MCP HTTP loopback port. It is required for serve.
	MCPHandler http.Handler
	Logger     *slog.Logger
	Hooks      ingest.Hooks
}

// Handle is a running connector.
type Handle struct {
	Config    *config.Config
	Storage   *storage.Storage
	Server    *http.Server
	MCPServer *http.Server
	Port      int
	MCPPort   int

	closeOnce sync.Once
	stopHB    func()
	httpsLn   net.Listener
	mcpLn     net.Listener
}

// Start validates CA/TLS material, initializes storage, opens both listeners and starts heartbeats.
func Start(ctx context.Context, cfg *config.Config, options Options) (*Handle, error) {
	logger := options.Logger
	if logger == nil {
		logger = slog.Default()
	}
	if cfg.MCPListenPort == cfg.ListenPort {
		return nil, fmt.Errorf("invalid configuration: mcp_listen_port must not equal listen_port (%d)", cfg.ListenPort)
	}
	if cfg.MCPListenPort < 1 || cfg.MCPListenPort > 65535 {
		return nil, fmt.Errorf("invalid configuration: mcp_listen_port must be between 1 and 65535")
	}
	tlsCert, err := tls.LoadX509KeyPair(cfg.TLSCertFile, cfg.TLSKeyFile)
	if err != nil {
		return nil, errors.New("unable to read tls_cert_file or tls_key_file")
	}
	centerClient, err := center.New(cfg.CenterURL, cfg.CACertFile, cfg.Credential)
	if err != nil {
		return nil, errors.New("unable to initialize the center client (check ca_cert_file and center_url)")
	}
	store := storage.New(cfg.StorageDir)
	report, err := store.Init()
	if err != nil {
		return nil, fmt.Errorf("unable to initialize local storage: %w", err)
	}
	if report.TmpEntriesRemoved > 0 || len(report.Recovered) > 0 || len(report.Discarded) > 0 {
		logger.Info("storage recovery completed",
			"tmp_entries_removed", report.TmpEntriesRemoved,
			"recovered_projects", len(report.Recovered),
			"discarded_pending", len(report.Discarded))
	}

	ingestService := ingest.NewService(store, centerClient, logger, options.Hooks)
	fetchService := fetch.NewService(store, centerClient, logger)
	handler := server.NewHandler(cfg, ingestService, fetchService, logger)

	httpsListener, err := net.Listen("tcp", net.JoinHostPort(cfg.ListenHost, strconv.Itoa(cfg.ListenPort)))
	if err != nil {
		return nil, fmt.Errorf("failed to listen on HTTPS %s:%d: %w", cfg.ListenHost, cfg.ListenPort, err)
	}
	tlsListener := tls.NewListener(httpsListener, &tls.Config{
		Certificates: []tls.Certificate{tlsCert},
		MinVersion:   tls.VersionTLS12,
	})
	httpServer := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       120 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		if serveErr := httpServer.Serve(tlsListener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			logger.Error("HTTPS server stopped unexpectedly", "error", serveErr.Error())
		}
	}()

	mcpListener, mcpServer, mcpErr := startMCP(cfg, options.MCPHandler, logger)
	if mcpErr != nil {
		_ = httpServer.Close()
		_ = tlsListener.Close()
		return nil, mcpErr
	}

	heartbeatScheduler := heartbeat.NewScheduler(centerClient, cfg, logger)
	stopHeartbeat := heartbeatScheduler.Start(ctx)

	port := httpsListener.Addr().(*net.TCPAddr).Port
	mcpPort := cfg.MCPListenPort
	if mcpListener != nil {
		mcpPort = mcpListener.Addr().(*net.TCPAddr).Port
	}
	logger.Info("connector listening",
		"listen_host", cfg.ListenHost, "listen_port", port,
		"mcp_listen_host", "127.0.0.1", "mcp_listen_port", mcpPort,
		"connector_id", cfg.ConnectorID, "software_version", cfg.SoftwareVersion)
	return &Handle{
		Config: cfg, Storage: store, Server: httpServer, MCPServer: mcpServer,
		Port: port, MCPPort: mcpPort, stopHB: stopHeartbeat,
		httpsLn: httpsListener, mcpLn: mcpListener,
	}, nil
}

func startMCP(cfg *config.Config, handler http.Handler, logger *slog.Logger) (net.Listener, *http.Server, error) {
	if handler == nil {
		return nil, nil, nil
	}
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.MCPListenPort)))
	if err != nil {
		return nil, nil, fmt.Errorf("failed to start local MCP HTTP listener on 127.0.0.1:%d: %w; free the port or configure another mcp_listen_port (no automatic fallback)", cfg.MCPListenPort, err)
	}
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		if serveErr := server.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			logger.Error("local MCP HTTP server stopped unexpectedly", "error", serveErr.Error())
		}
	}()
	return listener, server, nil
}

// Close gracefully stops heartbeats and both HTTP servers.
func (h *Handle) Close(ctx context.Context) error {
	var result error
	h.closeOnce.Do(func() {
		if h.stopHB != nil {
			h.stopHB()
		}
		if h.Server != nil {
			if err := h.Server.Shutdown(ctx); err != nil {
				_ = h.Server.Close()
				result = err
			}
		}
		if h.MCPServer != nil {
			if err := h.MCPServer.Shutdown(ctx); err != nil {
				_ = h.MCPServer.Close()
				if result == nil {
					result = err
				}
			}
		}
	})
	return result
}
