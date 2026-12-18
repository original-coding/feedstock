package mcp

import (
	"context"
	"fmt"
	"io"
)

// Run 是 feedstock-mcp 的完整入口：解析配置、按传输运行并返回进程退出码。
// cmd/feedstock-mcp 只负责注入信号上下文与标准流。
func Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	cfg, action, err := parseConfig(args, getenv)
	if err != nil {
		fmt.Fprintln(stderr, "feedstock-mcp:", err)
		return 2
	}
	switch action {
	case actionHelp:
		_, _ = io.WriteString(stdout, helpText)
		return 0
	case actionVersion:
		_, _ = fmt.Fprintln(stdout, versionLine())
		return 0
	}

	logger := newLogger(stderr)
	proc, err := newProcessor(&cfg, logger)
	if err != nil {
		// 嵌入契约/内部初始化失败属于运行期致命错误。
		logger.error("startup_failed")
		return 1
	}
	if cfg.Transport == "stdio" {
		return runStdio(ctx, &cfg, proc, stdin, stdout, logger)
	}
	return runHTTP(ctx, &cfg, proc, logger)
}
