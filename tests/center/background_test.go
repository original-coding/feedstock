package center

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/model"
	centerhttp "github.com/original-coding/feedstock/src/surfaces/http"
)

// 本文件验证后台授权过期扫描（StartBackground）：启动即扫描、每 10s 周期、ctx 取消即退出，
// 使用注入的 FakeClock 判定过期，逐条写 grant.expire 审计（actor system/scheduler）。

func grantWaitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestGrantExpiryBackground(t *testing.T) {
	w := grantNewWorld(t)
	h := w.h
	alice, _, _, _, _ := w.clients()

	// 已取消的 ctx：StartBackground 应立即返回（收到取消信号即退出）。
	cancelledCtx, cancelCancelled := context.WithCancel(context.Background())
	cancelCancelled()
	done := make(chan struct{})
	go func() {
		defer close(done)
		centerhttp.StartBackground(cancelledCtx, h.Server)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("StartBackground did not exit on already-cancelled context")
	}

	// pending（7 天）与 active（90 天）各一笔。
	pending := w.grantCreatePending(t, alice, grantRes("file", w.fL2.FileID), grantUserSubject(w.bob.UserID), "view", "bg pending", nil)
	pendingID := uuid.MustParse(pending.GrantID)
	active := w.grantCreatePending(t, alice, grantRes("file", w.fL2.FileID), grantUserSubject(w.bob.UserID), "fetch_raw", "bg active", nil)
	activeID := uuid.MustParse(active.GrantID)
	h.grantApprove(alice, activeID, nil).ExpectStatus(t, 200)

	// 推进 8 天：pending 到期，active 未到期。
	h.Advance(8 * 24 * time.Hour)

	ctx, cancel := context.WithCancel(context.Background())
	done = make(chan struct{})
	go func() {
		defer close(done)
		centerhttp.StartBackground(ctx, h.Server)
	}()
	// 启动即扫描：pending 应很快被持久化为 expired。
	grantWaitFor(t, 3*time.Second, "pending grant expired by background", func() bool {
		return h.grantRow(pendingID).State == "expired"
	})
	if got := h.grantRow(activeID).State; got != "active" {
		t.Errorf("active grant state during first scan=%q want active", got)
	}
	ev := grantRequireAudit(t, h, audit.ActionGrantExpire, model.DecisionExpired, "expired", "scheduler", pending.GrantID)
	if ev.Actor.Type != "system" || ev.Actor.ID != "scheduler" {
		t.Errorf("background expiry actor=%+v", ev.Actor)
	}
	if ev.Resource.Type != "grant" || ev.Resource.ProjectID != w.alpha.ProjectID.String() {
		t.Errorf("background expiry resource=%+v", ev.Resource)
	}
	if ev.RequestID != "scheduler" {
		t.Errorf("background expiry request_id=%q want scheduler", ev.RequestID)
	}
	if got := grantCountAudits(h, audit.ActionGrantExpire, model.DecisionExpired, "expired", "scheduler", pending.GrantID); got != 1 {
		t.Errorf("pending expiry audit count=%d want 1", got)
	}
	// 取消后退出。
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("StartBackground did not exit after context cancellation")
	}

	// 推进到 90 天：active 到期；再次启动后台扫描（启动即扫描）。
	h.Advance(82 * 24 * time.Hour)
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	done2 := make(chan struct{})
	go func() {
		defer close(done2)
		centerhttp.StartBackground(ctx2, h.Server)
	}()
	grantWaitFor(t, 3*time.Second, "active grant expired by background", func() bool {
		return h.grantRow(activeID).State == "expired"
	})
	ev = grantRequireAudit(t, h, audit.ActionGrantExpire, model.DecisionExpired, "expired", "scheduler", active.GrantID)
	if ev.Resource.ProjectID != w.alpha.ProjectID.String() {
		t.Errorf("active expiry resource=%+v", ev.Resource)
	}
	// pending 不应被重复过期。
	if got := grantCountAudits(h, audit.ActionGrantExpire, model.DecisionExpired, "expired", "scheduler", pending.GrantID); got != 1 {
		t.Errorf("pending must expire once, count=%d", got)
	}
	// active 的 expires_at 保留为授权到期时间（最后到期时间）。
	exp := h.Now()
	if row := h.grantRow(activeID); row.ExpiresAt == nil || !row.ExpiresAt.Equal(exp) {
		t.Errorf("expired active expires_at=%v want %v", row.ExpiresAt, exp)
	}
	cancel2()
	select {
	case <-done2:
	case <-time.After(2 * time.Second):
		t.Fatal("second StartBackground did not exit after context cancellation")
	}
}
