package center

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/model"
	"github.com/original-coding/feedstock/src/core/policy"
)

// 本文件覆盖 授权状态机：approve/reject/revoke 权限矩阵、7/90 天与自定义有效期、
// 惰性过期与 grant.expire 审计、受益人放弃、管理者不能撤销 manage_grants、组动态。

// grantCreatePending 以 owner/管理者身份创建一笔 pending 授权并返回响应。
func (w *grantWorld) grantCreatePending(t *testing.T, c *Client, res map[string]string, subject map[string]string, action, purpose string, days *int) grantResp {
	t.Helper()
	r := w.h.grantCreateGrant(c, []map[string]string{res}, subject, action, purpose, days)
	r.ExpectStatus(t, http.StatusCreated)
	g := grantDecodeGrant(t, r)
	if g.State != "pending" {
		t.Fatalf("expected pending grant, got %q (%s)", g.State, r.Text())
	}
	return g
}

// grantApproveGrant 由 owner 批准并返回响应。
func (h *Harness) grantApproveOK(t *testing.T, c *Client, grantID string) grantResp {
	t.Helper()
	r := h.grantApprove(c, uuid.MustParse(grantID), nil)
	r.ExpectStatus(t, http.StatusOK)
	g := grantDecodeGrant(t, r)
	return g
}

// TestGrantApproveReject 覆盖审批/拒绝权限、状态迁移、7/90 天与自定义有效期、
// 过期持久化与审计，以及审批人不得为受益人。
func TestGrantApproveReject(t *testing.T) {
	w := grantNewWorld(t)
	h := w.h
	alice, bob, carol, dave, eve := w.clients()
	t0 := h.Now()

	// ---- 1) 批准：仅 owner；approver 不得为受益人；成功后 active + 自定义 30 天。
	days30 := 30
	g1 := w.grantCreatePending(t, alice, grantRes("file", w.fL2.FileID), grantUserSubject(w.bob.UserID), "fetch_raw", "need report", &days30)
	g1ID := uuid.MustParse(g1.GrantID)

	// 受益人本人（非 owner）不能审批。
	r := h.grantApprove(bob, g1ID, nil)
	r.ExpectProblem(t, http.StatusForbidden, "access.denied")
	grantRequireAudit(t, h, audit.ActionGrantApprove, model.DecisionDeny, "not_owner", w.bob.UserID.String(), g1.GrantID)

	// 管理者、管理员、无关用户均不能审批（仅资源 owner 可审批）。
	for _, tc := range []struct {
		name string
		c    *Client
		uid  uuid.UUID
	}{
		{"manager", carol, w.carol.UserID},
		{"admin non-owner", dave, w.dave.UserID},
		{"stranger", eve, w.eve.UserID},
	} {
		r = h.grantApprove(tc.c, g1ID, nil)
		r.ExpectProblem(t, http.StatusForbidden, "access.denied")
		grantRequireAudit(t, h, audit.ActionGrantApprove, model.DecisionDeny, "not_owner", tc.uid.String(), g1.GrantID)
		_ = tc.name
	}

	// owner 批准（空 body 允许）。
	r = h.grantApprove(alice, g1ID, nil)
	r.ExpectStatus(t, http.StatusOK)
	grantAssertGrantJSON(t, r)
	g := grantDecodeGrant(t, r)
	if g.State != "active" || g.Action != "fetch_raw" {
		t.Fatalf("approved grant=%+v", g)
	}
	decidedAt := grantPtrTime(t, g.DecidedAt)
	if !decidedAt.Equal(t0) {
		t.Errorf("decided_at=%v want %v", decidedAt, t0)
	}
	if g.DecidedBy == nil || g.DecidedBy.UserID != w.alice.UserID.String() || g.DecidedBy.DisplayName != "Alice" {
		t.Errorf("decided_by=%+v", g.DecidedBy)
	}
	if exp := grantPtrTime(t, g.ExpiresAt); !exp.Equal(t0.Add(30 * 24 * time.Hour)) {
		t.Errorf("active expires_at=%v want %v", exp, t0.Add(30*24*time.Hour))
	}
	row := h.grantRow(g1ID)
	if row.State != "active" || row.DecidedBy == nil || *row.DecidedBy != w.alice.UserID || row.DecidedAt == nil {
		t.Errorf("approved row=%+v", row)
	}
	if row.DecisionReason != nil {
		t.Errorf("approve without reason must keep decision_reason NULL, got %q", *row.DecisionReason)
	}
	if row.PendingExpiresAt == nil || !row.PendingExpiresAt.Equal(t0.Add(7*24*time.Hour)) {
		t.Errorf("pending_expires_at should stay at creation+7d, got %v", row.PendingExpiresAt)
	}
	if !h.grantHasActiveGrant(w.bob.UserID, w.alpha.ProjectID, &w.fL2.FileID, model.ActionFetchRaw) {
		t.Errorf("approved grant should be effective for bob")
	}
	grantRequireAudit(t, h, audit.ActionGrantApprove, model.DecisionAllow, "ok", w.alice.UserID.String(), g1.GrantID)

	// 重复批准 / 已 active 后拒绝 → 409 grant.invalid_state + deny 审计。
	r = h.grantApprove(alice, g1ID, nil)
	r.ExpectProblem(t, http.StatusConflict, "grant.invalid_state")
	grantRequireAudit(t, h, audit.ActionGrantApprove, model.DecisionDeny, "grant.invalid_state", w.alice.UserID.String(), g1.GrantID)
	r = h.grantReject(alice, g1ID, nil)
	r.ExpectProblem(t, http.StatusConflict, "grant.invalid_state")
	grantRequireAudit(t, h, audit.ActionGrantReject, model.DecisionDeny, "grant.invalid_state", w.alice.UserID.String(), g1.GrantID)

	// ---- 2) 拒绝：非 owner 403；owner 拒绝后 rejected，请求 reason 落 decision_reason，审计 reason 固定 rejected；终态不可再操作。
	g2 := w.grantCreatePending(t, alice, grantRes("file", w.fL2.FileID), grantUserSubject(w.bob.UserID), "view", "browse", nil)
	g2ID := uuid.MustParse(g2.GrantID)
	r = h.grantReject(bob, g2ID, nil)
	r.ExpectProblem(t, http.StatusForbidden, "access.denied")
	r = h.grantReject(alice, g2ID, map[string]any{"reason": "not needed"})
	r.ExpectStatus(t, http.StatusOK)
	g = grantDecodeGrant(t, r)
	if g.State != "rejected" {
		t.Fatalf("rejected state=%q", g.State)
	}
	if g.DecidedAt == nil || g.DecidedBy == nil || g.DecidedBy.UserID != w.alice.UserID.String() {
		t.Errorf("rejected decided=%v/%+v", g.DecidedAt, g.DecidedBy)
	}
	if exp := grantPtrTime(t, g.ExpiresAt); !exp.Equal(t0.Add(7 * 24 * time.Hour)) {
		t.Errorf("rejected expires_at=%v want pending expiry %v", exp, t0.Add(7*24*time.Hour))
	}
	if h.grantHasPendingGrant(w.bob.UserID, w.alpha.ProjectID, &w.fL2.FileID, model.ActionView) {
		t.Errorf("rejected grant must not appear as pending")
	}
	rejRow := h.grantRow(g2ID)
	if rejRow.DecisionReason == nil || *rejRow.DecisionReason != "not needed" {
		t.Errorf("reject request reason must be stored in decision_reason, got %+v", rejRow.DecisionReason)
	}
	// 审计 reason 固定机器码 rejected，绝不写入用户自由文本。
	rejAudit := grantRequireAudit(t, h, audit.ActionGrantReject, model.DecisionDeny, "rejected", w.alice.UserID.String(), g2.GrantID)
	if strings.Contains(rejAudit.Reason, "not needed") {
		t.Errorf("grant.reject audit reason leaked free text: %q", rejAudit.Reason)
	}
	r = h.grantReject(alice, g2ID, nil)
	r.ExpectProblem(t, http.StatusConflict, "grant.invalid_state")
	r = h.grantApprove(alice, g2ID, nil)
	r.ExpectProblem(t, http.StatusConflict, "grant.invalid_state")

	// ---- 3) 审批人不得是受益人（owner 同时为 user 受益人 / 组成员）。
	ownGroup := h.SeedGroup("owners", w.alice.UserID)
	h.AddGroupMember(ownGroup.GroupID, w.alice.UserID)
	grpGrant := h.SeedGrant(SeedGrantSpec{
		SubjectType: "group", SubjectID: ownGroup.GroupID, Action: "fetch_raw", State: "pending", CreatedBy: w.bob.UserID,
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: w.alpha.ProjectID, FileID: &w.fL2.FileID}},
	})
	r = h.grantApprove(alice, grpGrant.GrantID, nil)
	r.ExpectProblem(t, http.StatusForbidden, "access.denied")
	grantRequireAudit(t, h, audit.ActionGrantApprove, model.DecisionDeny, "approver_is_beneficiary", w.alice.UserID.String(), grpGrant.GrantID.String())
	r = h.grantReject(alice, grpGrant.GrantID, nil)
	r.ExpectProblem(t, http.StatusForbidden, "access.denied")
	grantRequireAudit(t, h, audit.ActionGrantReject, model.DecisionDeny, "approver_is_beneficiary", w.alice.UserID.String(), grpGrant.GrantID.String())

	userBeneficiary := h.SeedGrant(SeedGrantSpec{
		SubjectType: "user", SubjectID: w.alice.UserID, Action: "view", State: "pending", CreatedBy: w.bob.UserID,
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: w.alpha.ProjectID, FileID: &w.fL2.FileID}},
	})
	r = h.grantApprove(alice, userBeneficiary.GrantID, nil)
	r.ExpectProblem(t, http.StatusForbidden, "access.denied")
	grantRequireAudit(t, h, audit.ActionGrantApprove, model.DecisionDeny, "approver_is_beneficiary", w.alice.UserID.String(), userBeneficiary.GrantID.String())

	// ---- 4) pending 7 天过期（Clock 注入）：7d-1s 仍可批准；恰好 7d 过期并写 grant.expire。
	h.Advance(7*24*time.Hour - time.Second)
	g3 := w.grantCreatePending(t, alice, grantRes("project", w.uniform.ProjectID), grantUserSubject(w.bob.UserID), "fetch_raw", "edge", nil)
	h.Advance(7*24*time.Hour - time.Second)
	r = h.grantApprove(alice, uuid.MustParse(g3.GrantID), nil)
	r.ExpectStatus(t, http.StatusOK)
	g = grantDecodeGrant(t, r)
	if g.State != "active" {
		t.Fatalf("7d-1s should still approve, got %q", g.State)
	}

	// 新 pending 恰好 7 天到期 → 409 grant.expired + 持久化 expired + grant.expire 审计。
	beforeExp := grantCountAudits(h, audit.ActionGrantExpire, model.DecisionExpired, "expired", "scheduler", "")
	g4 := w.grantCreatePending(t, alice, grantRes("file", w.fL2.FileID), grantUserSubject(w.bob.UserID), "view", "expires", nil)
	g4ID := uuid.MustParse(g4.GrantID)
	h.Advance(7 * 24 * time.Hour)
	r = h.grantApprove(alice, g4ID, nil)
	r.ExpectProblem(t, http.StatusConflict, "grant.expired")
	if row := h.grantRow(g4ID); row.State != "expired" {
		t.Errorf("expired row state=%q", row.State)
	}
	expEv := grantRequireAudit(t, h, audit.ActionGrantExpire, model.DecisionExpired, "expired", "scheduler", g4.GrantID)
	if expEv.Actor.Type != "system" {
		t.Errorf("grant.expire actor=%+v", expEv.Actor)
	}
	if expEv.Resource.Type != "grant" || expEv.Resource.ProjectID != w.alpha.ProjectID.String() {
		t.Errorf("grant.expire resource=%+v", expEv.Resource)
	}
	if expEv.RequestID == "" || expEv.RequestID == "unknown" {
		t.Errorf("grant.expire request_id=%q", expEv.RequestID)
	}
	if got := grantCountAudits(h, audit.ActionGrantExpire, model.DecisionExpired, "expired", "scheduler", ""); got != beforeExp+1 {
		t.Errorf("grant.expire count=%d want %d", got, beforeExp+1)
	}
	grantRequireAudit(t, h, audit.ActionGrantApprove, model.DecisionDeny, "grant.expired", w.alice.UserID.String(), g4.GrantID)

	// 过期 pending 的 reject 也返回 409 grant.expired 并持久化。
	g5 := w.grantCreatePending(t, alice, grantRes("file", w.fL2.FileID), grantUserSubject(w.bob.UserID), "view", "expires reject", nil)
	g5ID := uuid.MustParse(g5.GrantID)
	h.Advance(8 * 24 * time.Hour)
	r = h.grantReject(alice, g5ID, nil)
	r.ExpectProblem(t, http.StatusConflict, "grant.expired")
	if row := h.grantRow(g5ID); row.State != "expired" {
		t.Errorf("expired (reject) row state=%q", row.State)
	}
	grantRequireAudit(t, h, audit.ActionGrantExpire, model.DecisionExpired, "expired", "scheduler", g5.GrantID)

	// ---- 5) active 90 天到期（默认有效期）：到期前 1s 仍有效；到期后 revoke → 409 grant.expired。
	beforeExp = grantCountAudits(h, audit.ActionGrantExpire, model.DecisionExpired, "expired", "scheduler", "")
	g6 := w.grantCreatePending(t, alice, grantRes("file", w.fL2.FileID), grantUserSubject(w.bob.UserID), "fetch_raw", "90d", nil)
	g6ID := uuid.MustParse(g6.GrantID)
	approvedAt := h.Now()
	r = h.grantApprove(alice, g6ID, nil)
	r.ExpectStatus(t, http.StatusOK)
	g = grantDecodeGrant(t, r)
	if exp := grantPtrTime(t, g.ExpiresAt); !exp.Equal(approvedAt.Add(90 * 24 * time.Hour)) {
		t.Errorf("default 90d expires_at=%v want %v", exp, approvedAt.Add(90*24*time.Hour))
	}
	h.Advance(90*24*time.Hour - time.Second)
	if !h.grantHasActiveGrant(w.bob.UserID, w.alpha.ProjectID, &w.fL2.FileID, model.ActionFetchRaw) {
		t.Errorf("grant should still be effective 1s before expiry")
	}
	h.Advance(time.Second)
	if h.grantHasActiveGrant(w.bob.UserID, w.alpha.ProjectID, &w.fL2.FileID, model.ActionFetchRaw) {
		t.Errorf("grant must not be effective at expiry")
	}
	r = h.grantRevoke(alice, g6ID)
	r.ExpectProblem(t, http.StatusConflict, "grant.expired")
	if row := h.grantRow(g6ID); row.State != "expired" {
		t.Errorf("active expired row state=%q", row.State)
	}
	if row := h.grantRow(g6ID); row.ExpiresAt == nil || !row.ExpiresAt.Equal(approvedAt.Add(90*24*time.Hour)) {
		t.Errorf("expired active expires_at=%v", row.ExpiresAt)
	}
	grantRequireAudit(t, h, audit.ActionGrantExpire, model.DecisionExpired, "expired", "scheduler", g6.GrantID)
	grantRequireAudit(t, h, audit.ActionGrantRevoke, model.DecisionDeny, "grant.expired", w.alice.UserID.String(), g6.GrantID)
	if got := grantCountAudits(h, audit.ActionGrantExpire, model.DecisionExpired, "expired", "scheduler", ""); got != beforeExp+1 {
		t.Errorf("grant.expire count=%d want %d", got, beforeExp+1)
	}

	// 已终态（expired）再次批准 → 409 grant.invalid_state（不重复写 grant.expire）。
	r = h.grantApprove(alice, g6ID, nil)
	r.ExpectProblem(t, http.StatusConflict, "grant.invalid_state")
	if got := grantCountAudits(h, audit.ActionGrantExpire, model.DecisionExpired, "expired", "scheduler", g6.GrantID); got != 1 {
		t.Errorf("expired grant must not be expired twice, count=%d", got)
	}

	// ---- 6) 参数/请求校验与未知授权。
	r = alice.Post("/api/v1/grants/approve")
	r.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	r = alice.Post("/api/v1/grants/approve?grant_id=not-a-uuid")
	r.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	r = h.grantApprove(alice, uuid.New(), nil)
	r.ExpectProblem(t, http.StatusNotFound, "resource.not_found")
	grantRequireAudit(t, h, audit.ActionGrantApprove, model.DecisionDeny, "not_found", w.alice.UserID.String(), "")
	// 未知字段 / 超长 reason / 非对象 body → 422。
	pending := w.grantCreatePending(t, alice, grantRes("file", w.fL2.FileID), grantUserSubject(w.bob.UserID), "view", "validation", nil)
	pendingID := uuid.MustParse(pending.GrantID)
	r = h.grantApprove(alice, pendingID, map[string]any{"reason": "x", "extra": 1})
	r.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	long := make([]byte, 1025)
	for i := range long {
		long[i] = 'a'
	}
	r = h.grantApprove(alice, pendingID, map[string]any{"reason": string(long)})
	r.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	r = alice.PostJSON("/api/v1/grants/approve?grant_id="+pendingID.String(), []string{"x"})
	r.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	// 上述失败均未改变 pending 状态；owner 仍可正常批准。
	if row := h.grantRow(pendingID); row.State != "pending" {
		t.Errorf("failed approve attempts must not change state, got %q", row.State)
	}
	r = h.grantApprove(alice, pendingID, map[string]any{"reason": "  approved by owner  "})
	r.ExpectStatus(t, http.StatusOK)
	appRow := h.grantRow(pendingID)
	if appRow.DecisionReason == nil || *appRow.DecisionReason != "approved by owner" {
		t.Errorf("approve request reason must be trimmed and stored in decision_reason, got %+v", appRow.DecisionReason)
	}
	// 审计 reason 固定为机器码 ok，不写请求自由文本。
	appAudit := grantRequireAudit(t, h, audit.ActionGrantApprove, model.DecisionAllow, "ok", w.alice.UserID.String(), pending.GrantID)
	if strings.Contains(appAudit.Reason, "approved by owner") {
		t.Errorf("grant.approve audit reason leaked free text: %q", appAudit.Reason)
	}
}

// TestGrantRevokePermissions 覆盖撤销权限矩阵：admin/owner/manager/创建者/受益人，
// manage_grants 的特殊限制、组授权、hidden 与终态。
func TestGrantRevokePermissions(t *testing.T) {
	w := grantNewWorld(t)
	h := w.h
	alice, bob, carol, dave, eve := w.clients()
	t0 := h.Now()

	// 辅助：由 carol（manager）创建的 pending 普通授权。
	viewFile := grantRes("file", w.fL2.FileID)

	// ---- 1) pending 普通授权：受益人/创建者（bob 自申请）、owner、manager、admin 均可撤销。
	self := w.grantCreatePending(t, bob, viewFile, grantUserSubject(w.bob.UserID), "view", "self apply", nil)
	r := h.grantRevoke(bob, uuid.MustParse(self.GrantID))
	r.ExpectStatus(t, http.StatusOK)
	g := grantDecodeGrant(t, r)
	if g.State != "revoked" || g.DecidedAt != nil || g.DecidedBy != nil {
		t.Errorf("revoked pending grant=%+v", g)
	}
	if exp := grantPtrTime(t, g.ExpiresAt); !exp.Equal(t0.Add(7 * 24 * time.Hour)) {
		t.Errorf("revoked pending expires_at=%v want %v", exp, t0.Add(7*24*time.Hour))
	}
	grantRequireAudit(t, h, audit.ActionGrantRevoke, model.DecisionRecorded, "ok", w.bob.UserID.String(), self.GrantID)
	if h.grantHasPendingGrant(w.bob.UserID, w.alpha.ProjectID, &w.fL2.FileID, model.ActionView) {
		t.Errorf("revoked pending grant must not be effective")
	}

	// 无关用户/被撤销者再次撤销 → 403 / 409。
	other := w.grantCreatePending(t, alice, viewFile, grantUserSubject(w.bob.UserID), "view", "for bob", nil)
	otherID := uuid.MustParse(other.GrantID)
	r = h.grantRevoke(eve, otherID)
	r.ExpectProblem(t, http.StatusForbidden, "access.denied")
	grantRequireAudit(t, h, audit.ActionGrantRevoke, model.DecisionDeny, "access.denied", w.eve.UserID.String(), other.GrantID)
	// manager 可撤销普通授权。
	r = h.grantRevoke(carol, otherID)
	r.ExpectStatus(t, http.StatusOK)
	if g := grantDecodeGrant(t, r); g.State != "revoked" {
		t.Errorf("manager revoke state=%q", g.State)
	}
	// 已撤销再次撤销 → 409 grant.invalid_state（owner 仍被允许进入状态检查）。
	r = h.grantRevoke(alice, otherID)
	r.ExpectProblem(t, http.StatusConflict, "grant.invalid_state")
	grantRequireAudit(t, h, audit.ActionGrantRevoke, model.DecisionDeny, "grant.invalid_state", w.alice.UserID.String(), other.GrantID)

	// owner / admin 撤销 pending。
	p2 := w.grantCreatePending(t, alice, viewFile, grantUserSubject(w.bob.UserID), "view", "owner revoke", nil)
	r = h.grantRevoke(alice, uuid.MustParse(p2.GrantID))
	r.ExpectStatus(t, http.StatusOK)
	p3 := w.grantCreatePending(t, alice, viewFile, grantUserSubject(w.bob.UserID), "view", "admin revoke", nil)
	r = h.grantRevoke(dave, uuid.MustParse(p3.GrantID))
	r.ExpectStatus(t, http.StatusOK)
	grantRequireAudit(t, h, audit.ActionGrantRevoke, model.DecisionRecorded, "ok", w.dave.UserID.String(), p3.GrantID)

	// ---- 2) active 普通授权撤销：受益人、manager、admin、owner 均可；过期后 409 grant.expired。
	active1 := w.grantCreatePending(t, alice, viewFile, grantUserSubject(w.bob.UserID), "fetch_raw", "active beneficiary revoke", nil)
	a1ID := uuid.MustParse(active1.GrantID)
	r = h.grantApprove(alice, a1ID, nil)
	r.ExpectStatus(t, http.StatusOK)
	approvedAt := h.Now()
	r = h.grantRevoke(bob, a1ID)
	r.ExpectStatus(t, http.StatusOK)
	g = grantDecodeGrant(t, r)
	if g.State != "revoked" {
		t.Fatalf("active revoke state=%q", g.State)
	}
	if g.DecidedAt == nil || g.DecidedBy == nil || g.DecidedBy.UserID != w.alice.UserID.String() {
		t.Errorf("active revoke must keep decided_at/by: %v/%+v", g.DecidedAt, g.DecidedBy)
	}
	if exp := grantPtrTime(t, g.ExpiresAt); !exp.Equal(approvedAt.Add(90 * 24 * time.Hour)) {
		t.Errorf("revoked active expires_at=%v want approval expiry %v", exp, approvedAt.Add(90*24*time.Hour))
	}
	if h.grantHasActiveGrant(w.bob.UserID, w.alpha.ProjectID, &w.fL2.FileID, model.ActionFetchRaw) {
		t.Errorf("revoked active grant must not remain effective")
	}
	grantRequireAudit(t, h, audit.ActionGrantRevoke, model.DecisionRecorded, "ok", w.bob.UserID.String(), active1.GrantID)

	active2 := w.grantCreatePending(t, alice, viewFile, grantUserSubject(w.bob.UserID), "view", "manager revoke active", nil)
	a2ID := uuid.MustParse(active2.GrantID)
	r = h.grantApprove(alice, a2ID, nil)
	r.ExpectStatus(t, http.StatusOK)
	r = h.grantRevoke(carol, a2ID)
	r.ExpectStatus(t, http.StatusOK)

	active3 := w.grantCreatePending(t, alice, viewFile, grantUserSubject(w.bob.UserID), "view", "stranger revoke active", nil)
	a3ID := uuid.MustParse(active3.GrantID)
	r = h.grantApprove(alice, a3ID, nil)
	r.ExpectStatus(t, http.StatusOK)
	r = h.grantRevoke(eve, a3ID)
	r.ExpectProblem(t, http.StatusForbidden, "access.denied")
	r = h.grantRevoke(dave, a3ID)
	r.ExpectStatus(t, http.StatusOK)

	// 过期 active 授权：先持久化 expired 并返回 409 grant.expired。
	expiredActive := w.grantCreatePending(t, alice, viewFile, grantUserSubject(w.bob.UserID), "view", "will expire", nil)
	eaID := uuid.MustParse(expiredActive.GrantID)
	r = h.grantApprove(alice, eaID, nil)
	r.ExpectStatus(t, http.StatusOK)
	h.Advance(90 * 24 * time.Hour)
	r = h.grantRevoke(alice, eaID)
	r.ExpectProblem(t, http.StatusConflict, "grant.expired")
	if row := h.grantRow(eaID); row.State != "expired" {
		t.Errorf("expired active revoke row state=%q", row.State)
	}
	grantRequireAudit(t, h, audit.ActionGrantExpire, model.DecisionExpired, "expired", "scheduler", expiredActive.GrantID)
	grantRequireAudit(t, h, audit.ActionGrantRevoke, model.DecisionDeny, "grant.expired", w.alice.UserID.String(), expiredActive.GrantID)

	// ---- 3) 创建者：待审批时可撤回自己的申请；active 后仅创建者身份不足。
	// 过期测试推进了 90 天，先刷新 carol 的 manage_grants，再让 carol 创建 pending，随后撤销其
	// manage_grants，验证 creator-pending。
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.carol.UserID, Action: "manage_grants", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: w.alpha.ProjectID}}})
	creatorPending := w.grantCreatePending(t, carol, viewFile, grantUserSubject(w.bob.UserID), "view", "carol created", nil)
	cpID := uuid.MustParse(creatorPending.GrantID)
	// 撤销 carol 的 manage_grants（alice 作为 owner）——所有 alpha 上的 manage_grants 置 revoked。
	h.grantExec(`UPDATE grants SET state = 'revoked', updated_at = $1 WHERE action = 'manage_grants' AND subject_type = 'user' AND subject_id = $2`, h.Now(), w.carol.UserID)
	if h.grantHasActiveGrant(w.carol.UserID, w.alpha.ProjectID, nil, model.ActionManageGrants) {
		t.Fatalf("carol manage_grants should be revoked")
	}
	r = h.grantRevoke(carol, cpID)
	r.ExpectStatus(t, http.StatusOK) // 创建者待审批撤回
	if g := grantDecodeGrant(t, r); g.State != "revoked" {
		t.Errorf("creator pending revoke state=%q", g.State)
	}

	// 恢复 carol 的 manage_grants，创建 active 授权，再撤销管理权：创建者不能撤销 active。
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.carol.UserID, Action: "manage_grants", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: w.alpha.ProjectID}}})
	creatorActive := w.grantCreatePending(t, carol, viewFile, grantUserSubject(w.bob.UserID), "view", "carol active", nil)
	caID := uuid.MustParse(creatorActive.GrantID)
	r = h.grantApprove(alice, caID, nil)
	r.ExpectStatus(t, http.StatusOK)
	h.grantExec(`UPDATE grants SET state = 'revoked', updated_at = $1 WHERE action = 'manage_grants' AND subject_type = 'user' AND subject_id = $2`, h.Now(), w.carol.UserID)
	r = h.grantRevoke(carol, caID)
	r.ExpectProblem(t, http.StatusForbidden, "access.denied")
	// 恢复 carol 管理权供后续测试使用。
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.carol.UserID, Action: "manage_grants", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: w.alpha.ProjectID}}})

	// ---- 4) manage_grants：只有 admin、owner、受益人本人可撤销；管理者不能撤销他人的管理权。
	mg1 := w.grantCreatePending(t, alice, grantRes("project", w.alpha.ProjectID), grantUserSubject(w.bob.UserID), "manage_grants", "manage for bob", nil)
	mg1ID := uuid.MustParse(mg1.GrantID)
	r = h.grantRevoke(carol, mg1ID)
	r.ExpectProblem(t, http.StatusForbidden, "access.denied")
	grantRequireAudit(t, h, audit.ActionGrantRevoke, model.DecisionDeny, "access.denied", w.carol.UserID.String(), mg1.GrantID)
	r = h.grantRevoke(eve, mg1ID)
	r.ExpectProblem(t, http.StatusForbidden, "access.denied")
	// 受益人本人（user）可放弃 pending manage_grants。
	r = h.grantRevoke(bob, mg1ID)
	r.ExpectStatus(t, http.StatusOK)
	if g := grantDecodeGrant(t, r); g.State != "revoked" {
		t.Errorf("beneficiary abandon pending manage_grants state=%q", g.State)
	}

	// 待审批 manage_grants：owner / admin 可撤销。
	mg2 := w.grantCreatePending(t, alice, grantRes("project", w.alpha.ProjectID), grantUserSubject(w.bob.UserID), "manage_grants", "owner revoke mg", nil)
	r = h.grantRevoke(alice, uuid.MustParse(mg2.GrantID))
	r.ExpectStatus(t, http.StatusOK)
	mg3 := w.grantCreatePending(t, alice, grantRes("project", w.alpha.ProjectID), grantUserSubject(w.bob.UserID), "manage_grants", "admin revoke mg", nil)
	r = h.grantRevoke(dave, uuid.MustParse(mg3.GrantID))
	r.ExpectStatus(t, http.StatusOK)

	// active manage_grants：受益人可放弃；manager 不能撤销；admin 可强制撤销。
	mg4 := w.grantCreatePending(t, alice, grantRes("project", w.alpha.ProjectID), grantUserSubject(w.bob.UserID), "manage_grants", "active mg", nil)
	mg4ID := uuid.MustParse(mg4.GrantID)
	r = h.grantApprove(alice, mg4ID, nil)
	r.ExpectStatus(t, http.StatusOK)
	if !h.grantHasActiveGrant(w.bob.UserID, w.alpha.ProjectID, nil, model.ActionManageGrants) {
		t.Fatalf("bob should hold active manage_grants")
	}
	r = h.grantRevoke(carol, mg4ID)
	r.ExpectProblem(t, http.StatusForbidden, "access.denied")
	r = h.grantRevoke(bob, mg4ID)
	r.ExpectStatus(t, http.StatusOK)
	if h.grantHasActiveGrant(w.bob.UserID, w.alpha.ProjectID, nil, model.ActionManageGrants) {
		t.Errorf("bob should have abandoned manage_grants")
	}

	mg5 := w.grantCreatePending(t, alice, grantRes("project", w.alpha.ProjectID), grantUserSubject(w.bob.UserID), "manage_grants", "admin force revoke mg", nil)
	mg5ID := uuid.MustParse(mg5.GrantID)
	r = h.grantApprove(alice, mg5ID, nil)
	r.ExpectStatus(t, http.StatusOK)
	r = h.grantRevoke(carol, mg5ID)
	r.ExpectProblem(t, http.StatusForbidden, "access.denied")
	r = h.grantRevoke(dave, mg5ID)
	r.ExpectStatus(t, http.StatusOK)

	// ---- 5) 组授权：成员本人（非 user 受益人）不能撤销；owner/manager/admin 可以；组 manager 成员可撤销普通授权。
	grpGrant := w.grantCreatePending(t, alice, viewFile, grantGroupSubject(w.team.GroupID), "view", "group view", nil)
	grpID := uuid.MustParse(grpGrant.GrantID)
	r = h.grantRevoke(bob, grpID) // bob 是组成员，但 notes 中“受益人本人”仅指 subject user 本人
	r.ExpectProblem(t, http.StatusForbidden, "access.denied")
	r = h.grantRevoke(carol, grpID) // carol 是 manager
	r.ExpectStatus(t, http.StatusOK)

	// 组 manage_grants 成员可管理普通授权（但不能撤销 manage_grants / 转授）。
	teamMgr := h.SeedGrant(SeedGrantSpec{SubjectType: "group", SubjectID: w.team.GroupID, Action: "manage_grants", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: w.alpha.ProjectID}}})
	eveGrant := w.grantCreatePending(t, alice, viewFile, grantUserSubject(w.eve.UserID), "view", "for eve", nil)
	r = h.grantRevoke(bob, uuid.MustParse(eveGrant.GrantID)) // bob 通过组 manage_grants 管理普通授权
	r.ExpectStatus(t, http.StatusOK)
	mgByEve := w.grantCreatePending(t, alice, grantRes("project", w.alpha.ProjectID), grantUserSubject(w.eve.UserID), "manage_grants", "mg for eve", nil)
	r = h.grantRevoke(bob, uuid.MustParse(mgByEve.GrantID))
	r.ExpectProblem(t, http.StatusForbidden, "access.denied")
	// 离组后立即失去组管理权。
	newEveGrant := w.grantCreatePending(t, alice, viewFile, grantUserSubject(w.eve.UserID), "view", "for eve 2", nil)
	h.RemoveGroupMember(w.team.GroupID, w.bob.UserID)
	r = h.grantRevoke(bob, uuid.MustParse(newEveGrant.GrantID))
	r.ExpectProblem(t, http.StatusForbidden, "access.denied")
	h.AddGroupMember(w.team.GroupID, w.bob.UserID)
	r = h.grantRevoke(bob, uuid.MustParse(newEveGrant.GrantID))
	r.ExpectStatus(t, http.StatusOK)
	_ = teamMgr

	// ---- 6) hidden 阻断管理者撤销；owner 仍可撤销。
	hiddenPending := w.grantCreatePending(t, alice, viewFile, grantUserSubject(w.eve.UserID), "view", "hidden test", nil)
	h.grantExec(`UPDATE projects SET discoverability = 'hidden' WHERE project_id = $1`, w.alpha.ProjectID)
	r = h.grantRevoke(carol, uuid.MustParse(hiddenPending.GrantID))
	r.ExpectProblem(t, http.StatusForbidden, "access.denied")
	r = h.grantRevoke(alice, uuid.MustParse(hiddenPending.GrantID))
	r.ExpectStatus(t, http.StatusOK)
	h.grantExec(`UPDATE projects SET discoverability = 'public' WHERE project_id = $1`, w.alpha.ProjectID)

	// ---- 7) 参数校验与未知授权。
	r = alice.Post("/api/v1/grants/revoke")
	r.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	r = alice.Post("/api/v1/grants/revoke?grant_id=bad")
	r.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	r = h.grantRevoke(alice, uuid.New())
	r.ExpectProblem(t, http.StatusNotFound, "resource.not_found")
	grantRequireAudit(t, h, audit.ActionGrantRevoke, model.DecisionDeny, "not_found", w.alice.UserID.String(), "")
}

// TestGrantGroupDynamics 覆盖组授权按当前成员关系动态生效（离组失效、重新入组恢复）。
func TestGrantGroupDynamics(t *testing.T) {
	w := grantNewWorld(t)
	h := w.h
	alice, _, _, _, _ := w.clients()

	// 独立组 gx（初始仅 bob 在组内）；对 restricted 文件 fRest 授予 fetch_raw。
	gx := h.SeedGroup("gx", w.alice.UserID)
	h.AddGroupMember(gx.GroupID, w.bob.UserID)
	g := w.grantCreatePending(t, alice, grantRes("file", w.fRest.FileID), grantGroupSubject(gx.GroupID), "fetch_raw", "group raw", nil)
	r := h.grantApprove(alice, uuid.MustParse(g.GrantID), nil)
	r.ExpectStatus(t, http.StatusOK)

	// 组成员在组内：可见且可 fetch_raw；离组立即失效；重新入组恢复。
	check := func(expect bool, stage string) {
		t.Helper()
		ug := h.grantLoadGrants(w.bob.UserID)
		proj := w.alpha
		file := w.fRest
		if got := h.grantHasActiveGrant(w.bob.UserID, w.alpha.ProjectID, &w.fRest.FileID, model.ActionFetchRaw); got != expect {
			t.Errorf("%s: effective fetch_raw=%v want %v", stage, got, expect)
		}
		if got := policy.CanSeeFile(&w.bob, &proj, &file, ug); got != expect {
			t.Errorf("%s: CanSeeFile=%v want %v", stage, got, expect)
		}
		if got := policy.CanFetchRaw(&w.bob, &proj, &file, ug); got != expect {
			t.Errorf("%s: CanFetchRaw=%v want %v", stage, got, expect)
		}
	}
	check(true, "member")
	h.RemoveGroupMember(gx.GroupID, w.bob.UserID)
	check(false, "after leave")
	h.AddGroupMember(gx.GroupID, w.bob.UserID)
	check(true, "rejoined")
}
