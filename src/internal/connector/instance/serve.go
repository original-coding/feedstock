package instance

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/original-coding/feedstock/src/internal/connector/app"
	"github.com/original-coding/feedstock/src/internal/connector/config"
	"github.com/original-coding/feedstock/src/internal/connector/mcp"
)

const serveUsage = `用法: feedstock-connector serve --config <path>

前台运行连接器服务：读取配置并打开 HTTPS 与本地 MCP HTTP 回环监听。
  --config <path>   连接器配置文件（connector.json）
  --help, -h        显示本帮助
  --version, -V     显示版本

示例:
  feedstock-connector serve --config /opt/feedstock-connector/data/connector.json

说明:
  - 正常运维请使用 feedstock-connector start/stop/status/logs；serve 用于容器入口、Windows 托盘或手工排障。
  - 启动失败退出 1（JSON 日志，不含凭据）；配置/参数错误退出 2。
`

// appVersionFor derives the application version from the release version when
// the caller did not pass one explicitly.
func appVersionFor(opts Options) string {
	if strings.TrimSpace(opts.AppVersion) != "" {
		return strings.TrimSpace(opts.AppVersion)
	}
	version := strings.TrimSpace(opts.Version)
	if version == "" {
		return "0.2.0"
	}
	if idx := strings.LastIndex(version, "-"); idx > 0 {
		suffix := version[idx+1:]
		if len(suffix) == 9 && isHexOrUnknown(suffix) {
			return version[:idx]
		}
	}
	return version
}

func isHexOrUnknown(value string) bool {
	if value == "unknown" {
		return true
	}
	for _, r := range value {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f', r >= 'A' && r <= 'F':
		default:
			return false
		}
	}
	return len(value) == 9
}

func serveHelpText() string { return serveUsage }

// runServeDefault implements the foreground serve command, wiring the local
// MCP handler into the shared app runtime (mirroring the connector main).
func (c *runContext) runServeDefault(ctx context.Context, configPath string) int {
	cfg, cfgErr := config.Load(configPath)
	if cfgErr != nil {
		fmt.Fprintf(c.opts.Stderr, "错误：连接器配置无效：%s\n下一步：请检查 --config 路径与配置内容。\n", cfgErr.Error())
		return 2
	}
	logger := slog.New(slog.NewJSONHandler(c.opts.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	absoluteConfigPath, err := filepath.Abs(configPath)
	if err != nil {
		fmt.Fprintln(c.opts.Stderr, "错误：无法解析配置文件路径。\n下一步：请检查 --config 路径。")
		return 2
	}
	mcpHandler, err := mcp.NewHandler(cfg, filepath.Dir(absoluteConfigPath), logger, mcp.WithVersion(appVersionFor(c.opts)))
	if err != nil {
		logger.Error("failed to initialize local MCP", "error", err.Error())
		return 1
	}
	// Combine the caller context with SIGINT/SIGTERM handling.
	sigCtx, stopSignals := shutdownContext()
	defer stopSignals()
	serveCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-sigCtx.Done():
			cancel()
		case <-serveCtx.Done():
		}
	}()

	handle, err := app.Start(serveCtx, cfg, app.Options{Logger: logger, MCPHandler: mcpHandler})
	if err != nil {
		logger.Error("failed to start connector", "error", err.Error())
		return 1
	}
	logger.Info("connector started")
	<-serveCtx.Done()
	logger.Info("connector stopping", "reason", "signal")
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer shutdownCancel()
	if err := handle.Close(shutdownCtx); err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("connector shutdown failed", "error", err.Error())
		return 1
	}
	logger.Info("connector stopped")
	return 0
}

func (c *runContext) serveVersionString() string {
	if strings.TrimSpace(c.opts.Version) != "" {
		return strings.TrimSpace(c.opts.Version)
	}
	if inst, err := ResolveInstance("", false); err == nil && inst.SourceVersion != "" {
		return inst.SourceVersion
	}
	return "unknown"
}

var _ = os.Getenv
