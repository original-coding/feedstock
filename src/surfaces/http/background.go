package http

import (
	"context"
	"time"

	"github.com/original-coding/feedstock/src/core/audit"
)

// backgroundScanInterval 是授权过期扫描周期（docs/current.md 第 8 节：后台每 10 秒扫一次到期记录）。
const backgroundScanInterval = 10 * time.Second

// StartBackground 启动后台任务：每 10 秒扫描到期未持久化的 pending/active 授权，
// 将其置为 expired 并逐条写 grant.expire 审计（actor system/scheduler）。
//
// 启动时先立即扫描一次（处理服务停机期间到期的授权），之后按 ticker 周期执行；
// ctx 取消后尽快退出（main.go 在优雅退出时取消 ctx 并等待本函数返回）。
// 使用 s.deps.Clock 注入时钟，因此测试可用 FakeClock 推进过期时间。
func StartBackground(ctx context.Context, s *Server) {
	if s == nil || s.deps == nil {
		return
	}
	if ctx.Err() != nil {
		return
	}
	scan := func() {
		if ctx.Err() != nil {
			return
		}
		// 后台扫描没有 HTTP 请求上下文；以 "scheduler" 作为 request_id 便于审计关联。
		scanCtx := audit.WithRequestID(ctx, "scheduler")
		if _, err := s.grantsService().ExpireDue(scanCtx); err != nil && ctx.Err() == nil {
			if s.logger != nil {
				s.logger.Error("background grant expiry scan failed", "error", err.Error())
			}
		}
	}
	scan()
	ticker := time.NewTicker(backgroundScanInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			scan()
		}
	}
}
