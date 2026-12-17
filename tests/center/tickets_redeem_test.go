package center

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/model"
)

// 本文件覆盖 ticket 核销：绑定/一次性/过期/二次检查/并发仅一次成功/不消费 deny/审计。

func grantDecodeRedemption(t *testing.T, r *Result) grantRedemptionResp {
	t.Helper()
	var out grantRedemptionResp
	r.Decode(t, &out)
	return out
}

// TestTicketRedeem 覆盖核销成功、一次性、绑定、过期、请求校验与认证。
func TestTicketRedeem(t *testing.T) {
	w := grantNewWorld(t)
	h := w.h
	alice, bob, _, _, _ := w.clients()
	conn2, cred2 := h.grantOnlineConnector(w.bob.UserID)

	// ---- 1) 成功核销：响应字段、ticket 消费、审计（含 request_id 关联）。
	issueRes := h.grantRequestTicket(alice, w.fL2.FileID)
	issueRes.ExpectStatus(t, http.StatusOK)
	grantAssertTicketJSON(t, issueRes)
	tr := grantDecodeTicket(t, issueRes)
	redeemAt := h.Now()
	reqID := "grant-redeem-req-1"
	c := h.NewClient()
	r := c.PostJSONHeaders("/api/v1/connector/tickets/redeem", map[string]any{
		"schema_version": "1", "ticket": tr.Ticket, "file_id": w.fL2.FileID.String(),
	}, map[string]string{"X-Feedstock-Connector-Token": w.cred, "X-Request-Id": reqID})
	r.ExpectStatus(t, http.StatusOK)
	grantAssertRedemptionJSON(t, r)
	red := grantDecodeRedemption(t, r)
	if red.SchemaVersion != "1" || red.UserID != w.alice.UserID.String() || red.Action != "fetch_raw" {
		t.Errorf("redemption=%+v", red)
	}
	if red.File.FileID != w.fL2.FileID.String() || red.File.ProjectID != w.alpha.ProjectID.String() ||
		red.File.ProjectName != "alpha" || red.File.Path != "reports/q.md" || red.File.ContentHash != w.fL2.ContentHash {
		t.Errorf("redemption file=%+v", red.File)
	}
	usedAt, usedBy := h.grantTicketUsedAt(tr.Ticket)
	if usedAt == nil || !usedAt.Equal(redeemAt) {
		t.Errorf("used_at=%v want %v", usedAt, redeemAt)
	}
	if usedBy == nil || *usedBy != w.conn.ConnectorID {
		t.Errorf("used_by_connector_id=%v want %v", usedBy, w.conn.ConnectorID)
	}
	ev := grantRequireAudit(t, h, audit.ActionTicketRedeem, model.DecisionAllow, "ok", w.conn.ConnectorID.String(), w.fL2.FileID.String())
	if ev.Actor.Type != "connector" || ev.Resource.Type != "file" || ev.Resource.ProjectID != w.alpha.ProjectID.String() ||
		ev.Resource.ConnectorID != w.conn.ConnectorID.String() || ev.Resource.Path != "reports/q.md" {
		t.Errorf("ticket.redeem allow audit=%+v", ev)
	}
	if ev.RequestID != reqID {
		t.Errorf("ticket.redeem audit request_id=%q want %q", ev.RequestID, reqID)
	}

	// ---- 2) 重放 → 409 ticket.used；不再产生 allow。
	r = h.grantRedeem(w.cred, tr.Ticket, w.fL2.FileID)
	r.ExpectProblem(t, http.StatusConflict, "ticket.used")
	grantRequireAudit(t, h, audit.ActionTicketRedeem, model.DecisionDeny, "ticket_used", w.conn.ConnectorID.String(), w.fL2.FileID.String())
	if got := grantCountAudits(h, audit.ActionTicketRedeem, model.DecisionAllow, "ok", w.conn.ConnectorID.String(), w.fL2.FileID.String()); got != 1 {
		t.Errorf("ticket.redeem allow count=%d want 1", got)
	}
	usedAt2, _ := h.grantTicketUsedAt(tr.Ticket)
	if usedAt2 == nil || !usedAt2.Equal(redeemAt) {
		t.Errorf("replay must not change used_at: %v", usedAt2)
	}

	// ---- 3) 错误连接器 → 401 ticket.invalid（不消费）；之后正确连接器仍可核销。
	tr2 := h.grantIssueTicket(t, alice, w.fL1.FileID)
	r = h.grantRedeem(cred2, tr2.Ticket, w.fL1.FileID)
	r.ExpectProblem(t, http.StatusUnauthorized, "ticket.invalid")
	grantRequireAudit(t, h, audit.ActionTicketRedeem, model.DecisionDeny, "connector_mismatch", conn2.ConnectorID.String(), w.fL1.FileID.String())
	if u, _ := h.grantTicketUsedAt(tr2.Ticket); u != nil {
		t.Errorf("connector mismatch must not consume ticket")
	}
	r = h.grantRedeem(w.cred, tr2.Ticket, w.fL1.FileID)
	r.ExpectStatus(t, http.StatusOK)

	// ---- 4) 请求 file_id 与绑定不符 → 401 ticket.invalid（不消费）；正确 file_id 仍可核销。
	tr3 := h.grantIssueTicket(t, alice, w.fL1.FileID)
	r = h.grantRedeem(w.cred, tr3.Ticket, w.fL2.FileID)
	r.ExpectProblem(t, http.StatusUnauthorized, "ticket.invalid")
	grantRequireAudit(t, h, audit.ActionTicketRedeem, model.DecisionDeny, "file_mismatch", w.conn.ConnectorID.String(), w.fL1.FileID.String())
	if u, _ := h.grantTicketUsedAt(tr3.Ticket); u != nil {
		t.Errorf("file mismatch must not consume ticket")
	}
	r = h.grantRedeem(w.cred, tr3.Ticket, w.fL1.FileID)
	r.ExpectStatus(t, http.StatusOK)

	// ---- 5) 不存在/伪造 ticket → 401 ticket.invalid + deny 审计（不消费任何行）。
	rowsBefore := h.grantTicketCount()
	fake := grantRandomTicket()
	r = h.grantRedeem(w.cred, fake, w.fL2.FileID)
	r.ExpectProblem(t, http.StatusUnauthorized, "ticket.invalid")
	grantRequireAudit(t, h, audit.ActionTicketRedeem, model.DecisionDeny, "ticket_not_found", w.conn.ConnectorID.String(), w.fL2.FileID.String())
	if h.grantTicketCount() != rowsBefore {
		t.Errorf("invalid redeem must not create ticket rows")
	}

	// ---- 6) 过期（Clock 注入）：恰好 5 分钟 → 401 ticket.expired（不消费）；4m59s 仍可核销。
	tr4 := h.grantIssueTicket(t, alice, w.fL1.FileID)
	h.Advance(5 * time.Minute)
	r = h.grantRedeem(w.cred, tr4.Ticket, w.fL1.FileID)
	r.ExpectProblem(t, http.StatusUnauthorized, "ticket.expired")
	grantRequireAudit(t, h, audit.ActionTicketRedeem, model.DecisionDeny, "ticket_expired", w.conn.ConnectorID.String(), w.fL1.FileID.String())
	if u, _ := h.grantTicketUsedAt(tr4.Ticket); u != nil {
		t.Errorf("expired ticket must not be consumed")
	}
	h.grantTouchOnline(w.conn.ConnectorID) // 重新心跳，使连接器在线以签发下一张 ticket
	tr5 := h.grantIssueTicket(t, alice, w.fL1.FileID)
	h.Advance(4*time.Minute + 59*time.Second)
	r = h.grantRedeem(w.cred, tr5.Ticket, w.fL1.FileID)
	r.ExpectStatus(t, http.StatusOK)

	// ---- 7) used 先于 expired：已核销 ticket 即使过期也返回 409 ticket.used。
	h.grantTouchOnline(w.conn.ConnectorID)
	tr6 := h.grantIssueTicket(t, alice, w.fL1.FileID)
	r = h.grantRedeem(w.cred, tr6.Ticket, w.fL1.FileID)
	r.ExpectStatus(t, http.StatusOK)
	h.Advance(5 * time.Minute)
	r = h.grantRedeem(w.cred, tr6.Ticket, w.fL1.FileID)
	r.ExpectProblem(t, http.StatusConflict, "ticket.used")
	grantRequireAudit(t, h, audit.ActionTicketRedeem, model.DecisionDeny, "ticket_used", w.conn.ConnectorID.String(), w.fL1.FileID.String())

	// ---- 8) 请求校验与认证（不消费 ticket；ticket 行数不变）。
	rowsBefore = h.grantTicketCount()
	validBody := func() map[string]any {
		return map[string]any{"schema_version": "1", "ticket": grantRandomTicket(), "file_id": w.fL1.FileID.String()}
	}
	// 缺少/无效 schema_version → 422 version.unsupported。
	body := validBody()
	delete(body, "schema_version")
	h.grantRedeemBody(w.cred, body).ExpectProblem(t, http.StatusUnprocessableEntity, "version.unsupported")
	body = validBody()
	body["schema_version"] = "2"
	h.grantRedeemBody(w.cred, body).ExpectProblem(t, http.StatusUnprocessableEntity, "version.unsupported")
	// 字段缺失/非法 → 422 validation.failed。
	for _, mutate := range []func(map[string]any){
		func(b map[string]any) { delete(b, "ticket") },
		func(b map[string]any) { b["ticket"] = "short" },
		func(b map[string]any) { b["ticket"] = strings.Repeat("x", 513) },
		func(b map[string]any) { delete(b, "file_id") },
		func(b map[string]any) { b["file_id"] = "not-a-uuid" },
		func(b map[string]any) { b["file_id"] = uuid.Nil.String() },
		func(b map[string]any) { b["extra"] = true },
		func(b map[string]any) { b["ticket"] = 12345 },
	} {
		b := validBody()
		mutate(b)
		h.grantRedeemBody(w.cred, b).ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	}
	// 畸形 JSON → 422。
	malformed := h.NewClient().Do(http.MethodPost, "/api/v1/connector/tickets/redeem", strings.NewReader("{not json"),
		map[string]string{"Content-Type": "application/json", "X-Feedstock-Connector-Token": w.cred})
	malformed.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	// 认证：无连接器凭据 / 无效凭据 / 仅用户 Bearer → 401 connector.credential_invalid。
	h.NewClient().PostJSON("/api/v1/connector/tickets/redeem", validBody()).ExpectProblem(t, http.StatusUnauthorized, "connector.credential_invalid")
	h.NewClient().PostJSONHeaders("/api/v1/connector/tickets/redeem", validBody(), map[string]string{"X-Feedstock-Connector-Token": "fsc_invalid"}).ExpectProblem(t, http.StatusUnauthorized, "connector.credential_invalid")
	alice.PostJSON("/api/v1/connector/tickets/redeem", validBody()).ExpectProblem(t, http.StatusUnauthorized, "connector.credential_invalid")
	if h.grantTicketCount() != rowsBefore {
		t.Errorf("invalid redeem requests must not create ticket rows")
	}
	_ = bob
}

// TestTicketRedeemSecondChecks 覆盖核销二次检查：撤权、hidden、停用/需改密、hash 变化、
// present=false 均返回 401 ticket.invalid 且不消费；条件恢复后同一 ticket 仍可核销。
func TestTicketRedeemSecondChecks(t *testing.T) {
	w := grantNewWorld(t)
	h := w.h
	alice, _, _, _, _ := w.clients()
	bobC := h.UserClient("bob")

	// seedActiveFetch 为 bob 在指定文件上 seed 一条有效文件级 fetch_raw 授权。
	seedActiveFetch := func(fileID uuid.UUID, projectID uuid.UUID) {
		t.Helper()
		h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.bob.UserID, Action: "fetch_raw", State: "active",
			Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: projectID, FileID: &fileID}}})
	}
	denyCheck := func(fileID uuid.UUID, reason string) {
		t.Helper()
		grantRequireAudit(t, h, audit.ActionTicketRedeem, model.DecisionDeny, reason, w.conn.ConnectorID.String(), fileID.String())
	}

	// ---- a) 撤销 fetch_raw 授权：visible 也变为不可见 → revoked_grant；不消费；恢复授权后可核销。
	g := w.grantCreatePending(t, alice, grantRes("file", w.fRest.FileID), grantUserSubject(w.bob.UserID), "fetch_raw", "for redeem", nil)
	grantID := uuid.MustParse(g.GrantID)
	r := h.grantApprove(alice, grantID, nil)
	r.ExpectStatus(t, http.StatusOK)
	trA := h.grantIssueTicket(t, h.UserClient("bob"), w.fRest.FileID)
	r = h.grantRevoke(alice, grantID)
	r.ExpectStatus(t, http.StatusOK)
	r = h.grantRedeem(w.cred, trA.Ticket, w.fRest.FileID)
	r.ExpectProblem(t, http.StatusUnauthorized, "ticket.invalid")
	denyCheck(w.fRest.FileID, "revoked_grant")
	if u, _ := h.grantTicketUsedAt(trA.Ticket); u != nil {
		t.Errorf("revoked grant must not consume ticket")
	}
	// 恢复授权（未过期的新授权）→ 同一 ticket 仍可核销（证明失败未消费）。
	seedActiveFetch(w.fRest.FileID, w.alpha.ProjectID)
	r = h.grantRedeem(w.cred, trA.Ticket, w.fRest.FileID)
	r.ExpectStatus(t, http.StatusOK)

	// ---- b) hidden：项目变为 hidden → hidden（非 owner 的普通用户 ticket）；不消费；恢复 public 后可核销。
	trB := h.grantIssueTicket(t, bobC, w.fL1.FileID)
	h.grantExec(`UPDATE projects SET discoverability = 'hidden' WHERE project_id = $1`, w.alpha.ProjectID)
	r = h.grantRedeem(w.cred, trB.Ticket, w.fL1.FileID)
	r.ExpectProblem(t, http.StatusUnauthorized, "ticket.invalid")
	denyCheck(w.fL1.FileID, "hidden")
	if u, _ := h.grantTicketUsedAt(trB.Ticket); u != nil {
		t.Errorf("hidden must not consume ticket")
	}
	h.grantExec(`UPDATE projects SET discoverability = 'public' WHERE project_id = $1`, w.alpha.ProjectID)
	r = h.grantRedeem(w.cred, trB.Ticket, w.fL1.FileID)
	r.ExpectStatus(t, http.StatusOK)

	// ---- c) 用户停用 / 要求改密 → user_disabled / user_must_change_password；不消费；恢复后可核销。
	trC := h.grantIssueTicket(t, alice, w.fL1.FileID)
	h.grantExec(`UPDATE users SET enabled = false WHERE user_id = $1`, w.alice.UserID)
	r = h.grantRedeem(w.cred, trC.Ticket, w.fL1.FileID)
	r.ExpectProblem(t, http.StatusUnauthorized, "ticket.invalid")
	denyCheck(w.fL1.FileID, "user_disabled")
	if u, _ := h.grantTicketUsedAt(trC.Ticket); u != nil {
		t.Errorf("disabled user must not consume ticket")
	}
	h.grantExec(`UPDATE users SET enabled = true WHERE user_id = $1`, w.alice.UserID)
	r = h.grantRedeem(w.cred, trC.Ticket, w.fL1.FileID)
	r.ExpectStatus(t, http.StatusOK)

	trC2 := h.grantIssueTicket(t, alice, w.fL1.FileID)
	h.grantExec(`UPDATE users SET password_change_required = true WHERE user_id = $1`, w.alice.UserID)
	r = h.grantRedeem(w.cred, trC2.Ticket, w.fL1.FileID)
	r.ExpectProblem(t, http.StatusUnauthorized, "ticket.invalid")
	denyCheck(w.fL1.FileID, "user_must_change_password")
	if u, _ := h.grantTicketUsedAt(trC2.Ticket); u != nil {
		t.Errorf("password_change_required user must not consume ticket")
	}
	h.grantExec(`UPDATE users SET password_change_required = false WHERE user_id = $1`, w.alice.UserID)
	r = h.grantRedeem(w.cred, trC2.Ticket, w.fL1.FileID)
	r.ExpectStatus(t, http.StatusOK)

	// ---- d) 文件 hash 变化 → hash_changed；不消费；恢复 hash 后可核销。
	trD := h.grantIssueTicket(t, alice, w.fL1.FileID)
	newHash := strings.Repeat("ab", 32)
	h.grantExec(`UPDATE files SET content_hash = $2 WHERE file_id = $1`, w.fL1.FileID, newHash)
	r = h.grantRedeem(w.cred, trD.Ticket, w.fL1.FileID)
	r.ExpectProblem(t, http.StatusUnauthorized, "ticket.invalid")
	denyCheck(w.fL1.FileID, "hash_changed")
	if u, _ := h.grantTicketUsedAt(trD.Ticket); u != nil {
		t.Errorf("hash change must not consume ticket")
	}
	h.grantExec(`UPDATE files SET content_hash = $2 WHERE file_id = $1`, w.fL1.FileID, w.fL1.ContentHash)
	r = h.grantRedeem(w.cred, trD.Ticket, w.fL1.FileID)
	r.ExpectStatus(t, http.StatusOK)

	// ---- e) 文件移出快照 present=false → file_not_present；不消费；恢复后可核销。
	trE := h.grantIssueTicket(t, alice, w.fL1.FileID)
	h.grantExec(`UPDATE files SET present = false WHERE file_id = $1`, w.fL1.FileID)
	r = h.grantRedeem(w.cred, trE.Ticket, w.fL1.FileID)
	r.ExpectProblem(t, http.StatusUnauthorized, "ticket.invalid")
	denyCheck(w.fL1.FileID, "file_not_present")
	if u, _ := h.grantTicketUsedAt(trE.Ticket); u != nil {
		t.Errorf("removed file must not consume ticket")
	}
	h.grantExec(`UPDATE files SET present = true WHERE file_id = $1`, w.fL1.FileID)
	r = h.grantRedeem(w.cred, trE.Ticket, w.fL1.FileID)
	r.ExpectStatus(t, http.StatusOK)

	// 以上每个成功核销都应恰好一条 allow 审计；失败均未写 allow。
	if got := grantCountAudits(h, audit.ActionTicketRedeem, model.DecisionAllow, "ok", w.conn.ConnectorID.String(), ""); got != 6 {
		t.Errorf("ticket.redeem allow count=%d want 6", got)
	}
}

// TestTicketRedeemConcurrent 覆盖并发核销：只有一个成功，其余 409 ticket.used。
func TestTicketRedeemConcurrent(t *testing.T) {
	w := grantNewWorld(t)
	h := w.h
	alice, _, _, _, _ := w.clients()
	tr := h.grantIssueTicket(t, alice, w.fL2.FileID)

	const n = 4
	type outcome struct {
		status int
		body   []byte
		err    error
	}
	results := make(chan outcome, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	body := map[string]any{"schema_version": "1", "ticket": tr.Ticket, "file_id": w.fL2.FileID.String()}
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			status, b, err := grantRawPost(h, "/api/v1/connector/tickets/redeem", body, map[string]string{
				"X-Feedstock-Connector-Token": w.cred,
			})
			results <- outcome{status: status, body: b, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	success, used, other := 0, 0, 0
	for res := range results {
		if res.err != nil {
			t.Fatalf("concurrent redeem request failed: %v", res.err)
		}
		switch res.status {
		case http.StatusOK:
			success++
		case http.StatusConflict:
			var p struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(res.body, &p); err != nil || p.Code != "ticket.used" {
				t.Errorf("409 body=%s want code ticket.used", string(res.body))
			}
			used++
		default:
			other++
			t.Errorf("unexpected concurrent redeem status=%d body=%s", res.status, string(res.body))
		}
	}
	if success != 1 || used != n-1 || other != 0 {
		t.Fatalf("concurrent redeem: success=%d used=%d other=%d want 1/%d/0", success, used, other, n-1)
	}
	usedAt, usedBy := h.grantTicketUsedAt(tr.Ticket)
	if usedAt == nil || usedBy == nil || *usedBy != w.conn.ConnectorID {
		t.Errorf("ticket must be consumed once: used_at=%v used_by=%v", usedAt, usedBy)
	}
	if got := grantCountAudits(h, audit.ActionTicketRedeem, model.DecisionAllow, "ok", w.conn.ConnectorID.String(), w.fL2.FileID.String()); got != 1 {
		t.Errorf("ticket.redeem allow audits=%d want 1", got)
	}
	if got := grantCountAudits(h, audit.ActionTicketRedeem, model.DecisionDeny, "ticket_used", w.conn.ConnectorID.String(), w.fL2.FileID.String()); got != n-1 {
		t.Errorf("ticket.redeem ticket_used deny audits=%d want %d", got, n-1)
	}
}
