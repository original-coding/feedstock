package http

import "context"

// StartBackground 是后台任务注入点（T06 可在此启动每 10 秒的授权/ticket 过期扫描，
// 在 ctx 取消时退出）。T04 保持空实现；main.go 在启动 serve 时以 goroutine 调用，
// 并在优雅退出时取消 ctx。
func StartBackground(ctx context.Context, s *Server) {
	_ = ctx
	_ = s
}
