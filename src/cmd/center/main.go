// Command center 是 feedstock 中心的可执行入口：
//
//	center serve    启动 HTTP(S) 服务（自动执行迁移与 admin bootstrap；优雅退出）
//	center migrate  执行数据库迁移后退出
//	center health   请求 /api/v1/health 健康检查（--url、--ca）
//	center reindex  重建全部项目/文件的摘要向量与元数据向量（向量方案或模型变化时一次性运行）
//
// 日志为 JSON lines 到 stdout；绝不打印密码、令牌、凭据、请求体或原文。
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/auth"
	"github.com/original-coding/feedstock/src/core/embedclient"
	"github.com/original-coding/feedstock/src/core/policy"
	"github.com/original-coding/feedstock/src/core/reindex"
	"github.com/original-coding/feedstock/src/core/store"
	centerhttp "github.com/original-coding/feedstock/src/surfaces/http"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		usage(os.Stderr)
		return 2
	}
	switch args[0] {
	case "serve":
		return runServe(args[1:])
	case "migrate":
		return runMigrate(args[1:])
	case "health":
		return runHealth(args[1:])
	case "reindex":
		return runReindex(args[1:])
	case "-h", "--help", "help":
		usage(os.Stdout)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand %q\n", args[0])
		usage(os.Stderr)
		return 2
	}
}

func usage(w io.Writer) {
	fmt.Fprintln(w, `feedstock center

Usage:
  center serve    [--config-check]   start the center HTTP(S) server (runs migrations and admin bootstrap)
  center migrate                     apply embedded database migrations and exit
  center health   --url <health-url> [--ca <ca-file>] [--timeout 10s]
                                     GET the center health endpoint; exit 0 on 2xx, non-zero otherwise
  center reindex                     rebuild all project/file summary + metadata embeddings
                                     (one-off migration when the vector scheme or model changes; idempotent)

Configuration is read from environment variables (DATABASE_URL, HTTP_ADDR, TLS_CERT_FILE,
TLS_KEY_FILE, WEB_ORIGIN, WEB_DIST_DIR, JWT_SECRET, ADMIN_*, EMBEDDING_URL, ...).`)
}

func newLogger(level string) *slog.Logger {
	var lvl slog.Level
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn", "warning":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl}))
}

// ---------------- migrate ----------------

func runMigrate(args []string) int {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, err := app.LoadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "config error:", err)
		return 1
	}
	if err := cfg.ValidateForMigrate(); err != nil {
		fmt.Fprintln(os.Stderr, "config error:", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		fmt.Fprintln(os.Stderr, "database error:", err)
		return 1
	}
	defer pool.Close()
	applied, err := store.Migrate(ctx, pool)
	if err != nil {
		fmt.Fprintln(os.Stderr, "migration error:", err)
		return 1
	}
	logger := newLogger(cfg.LogLevel)
	logger.Info("migrations complete", "applied", len(applied))
	return 0
}

// ---------------- serve ----------------

func runServe(args []string) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	checkOnly := fs.Bool("config-check", false, "validate configuration and exit without starting the server")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, err := app.LoadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "config error:", err)
		return 1
	}
	if err := cfg.ValidateForServe(); err != nil {
		fmt.Fprintln(os.Stderr, "config error:", err)
		return 1
	}
	if err := cfg.ValidateAdminInitialPassword(); err != nil {
		fmt.Fprintln(os.Stderr, "config error:", err)
		return 1
	}
	if *checkOnly {
		fmt.Fprintln(os.Stderr, "configuration is valid")
		return 0
	}

	logger := newLogger(cfg.LogLevel)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	startupCtx, cancelStartup := context.WithTimeout(ctx, 60*time.Second)
	defer cancelStartup()
	pool, err := store.Open(startupCtx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("database connection failed", "error", err.Error())
		return 1
	}
	defer pool.Close()

	if applied, err := store.Migrate(startupCtx, pool); err != nil {
		logger.Error("migration failed", "error", err.Error())
		return 1
	} else if len(applied) > 0 {
		logger.Info("migrations applied", "versions", applied)
	}

	clock := app.NewClock(cfg.ClockOffset)
	if _, err := auth.BootstrapAdmin(startupCtx, pool, clock, cfg, logger); err != nil {
		logger.Error("admin bootstrap failed", "error", err.Error())
		return 1
	}

	auditWriter := audit.NewWriter(pool, clock, logger)
	deps := &app.Deps{
		Config:   cfg,
		Pool:     pool,
		Clock:    clock,
		Audit:    auditWriter,
		Policy:   policy.NewEngine(),
		Embedder: embedclient.NewFromConfig(cfg, logger),
		Logger:   logger,
	}
	handler := centerhttp.New(deps)
	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           handler.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	// 后台任务（T06 过期扫描等）；ctx 取消时退出。
	bgDone := make(chan struct{})
	go func() {
		defer close(bgDone)
		centerhttp.StartBackground(ctx, handler)
	}()

	errCh := make(chan error, 1)
	tlsEnabled := cfg.TLSCertFile != "" && cfg.TLSKeyFile != ""
	go func() {
		if tlsEnabled {
			srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
			errCh <- srv.ListenAndServeTLS(cfg.TLSCertFile, cfg.TLSKeyFile)
		} else {
			errCh <- srv.ListenAndServe()
		}
	}()
	logger.Info("center listening",
		"addr", cfg.HTTPAddr,
		"tls", tlsEnabled,
		"web_origin", cfg.WebOrigin,
		"web_dist_dir", cfg.WebDistDir,
		"embedding_url", cfg.EmbeddingURL,
		"clock_offset", cfg.ClockOffset.String(),
	)

	var serveErr error
	select {
	case serveErr = <-errCh:
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			logger.Error("server error", "error", serveErr.Error())
		}
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	}

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancelShutdown()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", "error", err.Error())
		_ = srv.Close()
	}
	// 等待后台任务在 ctx 取消后退出（最多 5 秒）。
	select {
	case <-bgDone:
	case <-time.After(5 * time.Second):
		logger.Warn("background tasks did not stop within 5s")
	}
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return 1
	}
	logger.Info("center stopped")
	return 0
}

// ---------------- reindex ----------------

func runReindex(args []string) int {
	fs := flag.NewFlagSet("reindex", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, err := app.LoadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "config error:", err)
		return 1
	}
	if err := cfg.ValidateForMigrate(); err != nil {
		fmt.Fprintln(os.Stderr, "config error:", err)
		return 1
	}
	if strings.TrimSpace(cfg.EmbeddingURL) == "" {
		fmt.Fprintln(os.Stderr, "config error: EMBEDDING_URL is required")
		return 1
	}
	logger := newLogger(cfg.LogLevel)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	pool, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("database connection failed", "error", err.Error())
		return 1
	}
	defer pool.Close()
	if applied, err := store.Migrate(ctx, pool); err != nil {
		logger.Error("migration failed", "error", err.Error())
		return 1
	} else if len(applied) > 0 {
		logger.Info("migrations applied", "versions", applied)
	}
	embedder := embedclient.NewFromConfig(cfg, logger)
	res, err := reindex.Run(ctx, pool, embedder, logger)
	if err != nil {
		logger.Error("reindex failed", "error", err.Error(), "projects_done", res.Projects, "files_done", res.Files)
		return 1
	}
	logger.Info("reindex complete", "projects", res.Projects, "files", res.Files)
	return 0
}

// ---------------- health ----------------

func runHealth(args []string) int {
	fs := flag.NewFlagSet("health", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	rawURL := fs.String("url", "", "health endpoint URL (e.g. https://localhost:8443/api/v1/health); a base URL defaults to /api/v1/health")
	caFile := fs.String("ca", "", "CA certificate file (PEM) used to verify the center TLS certificate")
	timeout := fs.Duration("timeout", 10*time.Second, "request timeout")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*rawURL) == "" {
		fmt.Fprintln(os.Stderr, "health: --url is required")
		return 2
	}
	target, err := url.Parse(*rawURL)
	if err != nil || (target.Scheme != "https" && target.Scheme != "http") || target.Host == "" {
		fmt.Fprintln(os.Stderr, "health: --url must be an absolute http(s) URL")
		return 2
	}
	if target.Path == "" || target.Path == "/" {
		target.Path = "/api/v1/health"
	}

	transport := &http.Transport{}
	if target.Scheme == "https" && *caFile != "" {
		pem, err := os.ReadFile(*caFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, "health: read CA file:", err)
			return 2
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			fmt.Fprintln(os.Stderr, "health: CA file contains no valid PEM certificates")
			return 2
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	client := &http.Client{Timeout: *timeout, Transport: transport}
	req, err := http.NewRequest(http.MethodGet, target.String(), nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, "health: build request:", err)
		return 2
	}
	resp, err := client.Do(req)
	if err != nil {
		fmt.Fprintln(os.Stderr, "health: request failed:", err)
		return 1
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		fmt.Fprintln(os.Stdout, "ok")
		return 0
	}
	fmt.Fprintf(os.Stderr, "health: unexpected status %d\n", resp.StatusCode)
	return 1
}
