package center

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/model"
)

// 本文件覆盖 ticket 签发：实时可见性/原文权限、L1/L2、owner/授权/admin、
// 连接器离线、ticket 字段与存储、审计（allow/deny）与无下载回执端点。

func grantAuditByTicketIssueAllow(t *testing.T, h *Harness, actorID, fileID string) model.AuditEvent {
	t.Helper()
	return grantRequireAudit(t, h, audit.ActionTicketIssue, model.DecisionAllow, "ok", actorID, fileID)
}

func grantAuditByTicketIssueDeny(t *testing.T, h *Harness, actorID, fileID, reason string) model.AuditEvent {
	t.Helper()
	return grantRequireAudit(t, h, audit.ActionTicketIssue, model.DecisionDeny, reason, actorID, fileID)
}

// TestFetchTicketIssue 覆盖签发成功字段/存储/审计与 L1/L2 权限矩阵。
func TestFetchTicketIssue(t *testing.T) {
	w := grantNewWorld(t)
	h := w.h
	alice, bob, carol, dave, _ := w.clients()

	// 隐藏项目中的 L1 文件：owner/admin 可读，普通用户不可见。
	hiddenL1 := h.SeedProject(SeedProjectSpec{ConnectorID: w.conn.ConnectorID, OwnerID: w.alice.UserID, Name: "hiddenl1", MaxClassification: "L1", Discoverability: "hidden"})
	fHiddenL1 := h.SeedFile(SeedFileSpec{ProjectID: hiddenL1.ProjectID, Path: "h.md", Classification: "L1", Discoverability: "public"})

	// 不在当前快照的文件（文件存在但 present=false）。
	notPresent := false
	fRemoved := h.SeedFile(SeedFileSpec{ProjectID: w.alpha.ProjectID, Path: "removed.md", Classification: "L1", Discoverability: "public", Present: &notPresent})

	// ---- 1) 普通用户 L2 public 无授权 → 403 access.denied + deny 审计（l2_requires_grant），不签发。
	t0 := h.Now()
	beforeRows := h.grantTicketCount()
	res := h.grantRequestTicket(bob, w.fL2.FileID)
	res.ExpectProblem(t, http.StatusForbidden, "access.denied")
	if h.grantTicketCount() != beforeRows {
		t.Errorf("denied issue must not create ticket rows")
	}
	ev := grantAuditByTicketIssueDeny(t, h, w.bob.UserID.String(), w.fL2.FileID.String(), "l2_requires_grant")
	if ev.Resource.Type != "file" || ev.Resource.ProjectID != w.alpha.ProjectID.String() || ev.Resource.ConnectorID != w.conn.ConnectorID.String() || ev.Resource.Path != "reports/q.md" {
		t.Errorf("ticket.issue deny resource=%+v", ev.Resource)
	}

	// 管理者（manage_grants）与管理员非 owner 也不能取 L2 原文。
	res = h.grantRequestTicket(carol, w.fL2.FileID)
	res.ExpectProblem(t, http.StatusForbidden, "access.denied")
	grantAuditByTicketIssueDeny(t, h, w.carol.UserID.String(), w.fL2.FileID.String(), "l2_requires_grant")
	res = h.grantRequestTicket(dave, w.fL2.FileID)
	res.ExpectProblem(t, http.StatusForbidden, "access.denied")
	grantAuditByTicketIssueDeny(t, h, w.dave.UserID.String(), w.fL2.FileID.String(), "l2_requires_grant")

	// ---- 2) L1 public 直接签发（普通用户）；校验响应字段、ticket 格式、哈希存储与审计。
	reqID := "grant-issue-req-1"
	res = bob.PostHeaders("/api/v1/files/fetch-ticket?file_id="+w.fL1.FileID.String(), map[string]string{"X-Request-Id": reqID})
	res.ExpectStatus(t, http.StatusOK)
	grantAssertTicketJSON(t, res)
	tr := grantDecodeTicket(t, res)
	if tr.SchemaVersion != "1" {
		t.Errorf("schema_version=%q", tr.SchemaVersion)
	}
	grantCheckTicketToken(t, tr.Ticket)
	if tr.ConnectorURL != grantFetchURL {
		t.Errorf("connector_url=%q want %q", tr.ConnectorURL, grantFetchURL)
	}
	if tr.FileID != w.fL1.FileID.String() || tr.FileHash != w.fL1.ContentHash {
		t.Errorf("file binding=%s/%s", tr.FileID, tr.FileHash)
	}
	if exp := grantParseTime(t, tr.ExpiresAt); !exp.Equal(t0.Add(5 * time.Minute)) {
		t.Errorf("ticket expires_at=%v want %v", exp, t0.Add(5*time.Minute))
	}
	// 数据库只存哈希，不存明文。
	var (
		dbHash, dbAction, dbFileHash string
		dbUser, dbConn, dbFile       uuid.UUID
		dbCreated, dbExpires         time.Time
		dbUsedAt                     *time.Time
	)
	err := h.Pool.QueryRow(context.Background(),
		`SELECT ticket_hash, user_id, connector_id, file_id, file_hash, action, created_at, expires_at, used_at FROM tickets WHERE ticket_hash = $1`,
		grantHashTicket(tr.Ticket)).
		Scan(&dbHash, &dbUser, &dbConn, &dbFile, &dbFileHash, &dbAction, &dbCreated, &dbExpires, &dbUsedAt)
	if err != nil {
		t.Fatalf("load issued ticket row: %v", err)
	}
	if dbHash == tr.Ticket || dbHash != grantHashTicket(tr.Ticket) {
		t.Errorf("ticket must be stored hashed, hash=%q", dbHash)
	}
	if dbUser != w.bob.UserID || dbConn != w.conn.ConnectorID || dbFile != w.fL1.FileID || dbFileHash != w.fL1.ContentHash {
		t.Errorf("ticket binding row: user=%s conn=%s file=%s hash=%s", dbUser, dbConn, dbFile, dbFileHash)
	}
	if dbAction != "fetch_raw" || !dbCreated.Equal(t0) || !dbExpires.Equal(t0.Add(5*time.Minute)) || dbUsedAt != nil {
		t.Errorf("ticket row: action=%q created=%v expires=%v used=%v", dbAction, dbCreated, dbExpires, dbUsedAt)
	}
	ev = grantAuditByTicketIssueAllow(t, h, w.bob.UserID.String(), w.fL1.FileID.String())
	if ev.Actor.Type != "user" || ev.Resource.Type != "file" || ev.Resource.ProjectID != w.alpha.ProjectID.String() ||
		ev.Resource.ConnectorID != w.conn.ConnectorID.String() || ev.Resource.Path != "docs/readme.md" {
		t.Errorf("ticket.issue allow audit=%+v", ev)
	}
	if ev.RequestID != reqID {
		t.Errorf("ticket.issue audit request_id=%q want %q", ev.RequestID, reqID)
	}

	// ---- 3) owner 取自己的 L2（无需授权）；L1 隐藏文件 owner/admin 可读。
	res = h.grantRequestTicket(alice, w.fL2.FileID)
	res.ExpectStatus(t, http.StatusOK)
	ownerTicket := grantDecodeTicket(t, res)
	if ownerTicket.FileHash != w.fL2.ContentHash {
		t.Errorf("owner ticket file_hash=%q", ownerTicket.FileHash)
	}
	res = h.grantRequestTicket(alice, fHiddenL1.FileID)
	res.ExpectStatus(t, http.StatusOK)
	// admin 非 owner：hidden 阻断取数（含 L1 描述符可见的情况）。
	res = h.grantRequestTicket(dave, fHiddenL1.FileID)
	res.ExpectProblem(t, http.StatusForbidden, "access.denied")
	grantAuditByTicketIssueDeny(t, h, w.dave.UserID.String(), fHiddenL1.FileID.String(), "hidden")
	res = h.grantRequestTicket(bob, fHiddenL1.FileID)
	res.ExpectProblem(t, http.StatusNotFound, "resource.not_found")
	grantAuditByTicketIssueDeny(t, h, w.bob.UserID.String(), fHiddenL1.FileID.String(), "hidden")

	// ---- 4) 有效 fetch_raw 授权（项目级/文件级）可签发 L2；pending 无效。
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.bob.UserID, Action: "fetch_raw", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: w.alpha.ProjectID}}})
	res = h.grantRequestTicket(bob, w.fL2.FileID)
	res.ExpectStatus(t, http.StatusOK)
	// 移除项目级授权，改用文件级。
	h.grantExec(`UPDATE grants SET state='revoked' WHERE subject_type='user' AND subject_id=$1 AND action='fetch_raw'`, w.bob.UserID)
	res = h.grantRequestTicket(bob, w.fL2.FileID)
	res.ExpectProblem(t, http.StatusForbidden, "access.denied")
	fileGrant := h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.bob.UserID, Action: "fetch_raw", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: w.alpha.ProjectID, FileID: &w.fL2.FileID}}})
	res = h.grantRequestTicket(bob, w.fL2.FileID)
	res.ExpectStatus(t, http.StatusOK)
	// 仅 pending 的 fetch_raw 不产生原文权限。
	h.grantExec(`UPDATE grants SET state='pending', decided_at=NULL, decided_by=NULL, expires_at=$1, pending_expires_at=$1 WHERE grant_id=$2`,
		h.Now().Add(7*24*time.Hour), fileGrant.GrantID)
	res = h.grantRequestTicket(bob, w.fL2.FileID)
	res.ExpectProblem(t, http.StatusForbidden, "access.denied")
	h.grantExec(`UPDATE grants SET state='active', expires_at=$1 WHERE grant_id=$2`, h.Now().Add(90*24*time.Hour), fileGrant.GrantID)

	// restricted 项目：仅 view 授权可见但无 fetch_raw → 403；有 fetch_raw → 200。
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.bob.UserID, Action: "view", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: w.secret.ProjectID}}})
	res = h.grantRequestTicket(bob, w.fSecret.FileID)
	res.ExpectProblem(t, http.StatusForbidden, "access.denied")
	grantAuditByTicketIssueDeny(t, h, w.bob.UserID.String(), w.fSecret.FileID.String(), "l2_requires_grant")
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.bob.UserID, Action: "fetch_raw", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: w.secret.ProjectID, FileID: &w.fSecret.FileID}}})
	res = h.grantRequestTicket(bob, w.fSecret.FileID)
	res.ExpectStatus(t, http.StatusOK)

	// ---- 5) 不可见/隐藏/不在快照/不存在 → 404；文件存在时写 deny 审计。
	res = h.grantRequestTicket(bob, w.fRest.FileID) // restricted 文件，无授权
	res.ExpectProblem(t, http.StatusNotFound, "resource.not_found")
	grantAuditByTicketIssueDeny(t, h, w.bob.UserID.String(), w.fRest.FileID.String(), "not_visible")

	res = h.grantRequestTicket(bob, w.fVault.FileID) // hidden 项目
	res.ExpectProblem(t, http.StatusNotFound, "resource.not_found")
	grantAuditByTicketIssueDeny(t, h, w.bob.UserID.String(), w.fVault.FileID.String(), "hidden")

	res = h.grantRequestTicket(alice, fRemoved.FileID) // 文件存在但 present=false（owner 也不能取）
	res.ExpectProblem(t, http.StatusNotFound, "resource.not_found")
	grantAuditByTicketIssueDeny(t, h, w.alice.UserID.String(), fRemoved.FileID.String(), "file_not_present")

	beforeAudits := len(h.AuditEvents(audit.ActionTicketIssue))
	res = h.grantRequestTicket(alice, uuid.New()) // 文件完全不存在：不写审计
	res.ExpectProblem(t, http.StatusNotFound, "resource.not_found")
	if got := len(h.AuditEvents(audit.ActionTicketIssue)); got != beforeAudits {
		t.Errorf("nonexistent file must not write ticket.issue audit: before=%d after=%d", beforeAudits, got)
	}

	// ---- 6) 连接器离线（last_seen 61s 前）→ 409 connector.offline；60s 边界仍在线。
	rowsBefore := h.grantTicketCount()
	h.TouchConnector(w.conn.ConnectorID, h.Now().Add(-61*time.Second))
	res = h.grantRequestTicket(bob, w.fL1.FileID)
	res.ExpectProblem(t, http.StatusConflict, "connector.offline")
	if h.grantTicketCount() != rowsBefore {
		t.Errorf("offline connector must not create ticket rows")
	}
	ev = grantAuditByTicketIssueDeny(t, h, w.bob.UserID.String(), w.fL1.FileID.String(), "connector_offline")
	if ev.Resource.ConnectorID != w.conn.ConnectorID.String() || ev.Resource.ProjectID != w.alpha.ProjectID.String() {
		t.Errorf("offline deny audit resource=%+v", ev.Resource)
	}
	h.TouchConnector(w.conn.ConnectorID, h.Now().Add(-60*time.Second)) // 恰好 60s 仍在线
	res = h.grantRequestTicket(bob, w.fL1.FileID)
	res.ExpectStatus(t, http.StatusOK)

	// 凭据撤销 → offline（即使 last_seen 仍新）。
	h.grantExec(`UPDATE connectors SET credential_hash = NULL WHERE connector_id = $1`, w.conn.ConnectorID)
	res = h.grantRequestTicket(bob, w.fL1.FileID)
	res.ExpectProblem(t, http.StatusConflict, "connector.offline")
	// 恢复凭据。
	h.grantExec(`UPDATE connectors SET credential_hash = $2 WHERE connector_id = $1`, w.conn.ConnectorID, grantHashTicket(w.cred))
	// 缺失 fetch_url 视为不可取数（offline），避免返回违反 ticket schema 的空地址。
	h.grantExec(`UPDATE connectors SET fetch_url = NULL WHERE connector_id = $1`, w.conn.ConnectorID)
	res = h.grantRequestTicket(bob, w.fL1.FileID)
	res.ExpectProblem(t, http.StatusConflict, "connector.offline")
	h.grantTouchOnline(w.conn.ConnectorID)
	res = h.grantRequestTicket(bob, w.fL1.FileID)
	res.ExpectStatus(t, http.StatusOK)

	// ---- 7) 参数与认证：缺失/非法 file_id → 422；未认证 → 401；连接器凭据不能代替用户。
	res = bob.Post("/api/v1/files/fetch-ticket")
	res.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	res = bob.Post("/api/v1/files/fetch-ticket?file_id=not-a-uuid")
	res.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	res = h.NewClient().Post("/api/v1/files/fetch-ticket?file_id=" + w.fL1.FileID.String())
	res.ExpectProblem(t, http.StatusUnauthorized, "auth.login_required")
	connOnly := h.NewClient()
	res = connOnly.PostHeaders("/api/v1/files/fetch-ticket?file_id="+w.fL1.FileID.String(), map[string]string{"X-Feedstock-Connector-Token": w.cred})
	res.ExpectProblem(t, http.StatusUnauthorized, "auth.login_required")
	// 连接器凭据作为 Bearer → token 无效。
	res = h.NewClient().Do(http.MethodPost, "/api/v1/files/fetch-ticket?file_id="+w.fL1.FileID.String(), nil, map[string]string{"Authorization": "Bearer " + w.cred})
	res.ExpectProblem(t, http.StatusUnauthorized, "auth.token_invalid")

	// ---- 8) 无下载回执/结果回传端点（ADR-0005）。
	for _, path := range []string{
		"/api/v1/connector/tickets/complete",
		"/api/v1/connector/tickets/redeem-result",
		"/api/v1/connector/fetch-result",
		"/api/v1/files/fetch-result",
	} {
		res = connOnly.PostHeaders(path, map[string]string{"X-Feedstock-Connector-Token": w.cred})
		res.ExpectProblem(t, http.StatusNotFound, "resource.not_found")
	}
}
