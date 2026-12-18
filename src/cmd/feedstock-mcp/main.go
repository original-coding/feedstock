// Command feedstock-mcp 是 feedstock 的独立 agent 侧 MCP 进程入口：
//
//	feedstock-mcp [--transport stdio|http] [options]
//	feedstock-mcp --help
//	feedstock-mcp --version
//
// 协议与安全边界见 spec/mcp/README.md。stdout 只写 MCP 协议消息（或 --help/--version），
// 日志写 stderr；不记录 PAT、ticket、请求体、原文或路径。
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/original-coding/feedstock/src/mcp"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	os.Exit(mcp.Run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}
