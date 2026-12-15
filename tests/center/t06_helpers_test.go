package center

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/model"
	"github.com/original-coding/feedstock/src/core/policy"
)

// 本文件是 T06 测试的局部辅助（不修改 harness_test.go），统一以 t06 前缀命名，
// 避免与 T05 新增测试文件中的 helper 冲突。

const t06FetchURL = "https://connector.example:9443/fetch"

// ---------------- 请求/响应 JSON 结构 ----------------

type t06ResourceRef struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

type t06SubjectRef struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

type t06UserRef struct {
	UserID      string `json:"user_id"`
	DisplayName string `json:"display_name"`
}

type t06GrantResp struct {
	GrantID   string           `json:"grant_id"`
	Resources []t06ResourceRef `json:"resources"`
	Subject   t06SubjectRef    `json:"subject"`
	Action    string           `json:"action"`
	State     string           `json:"state"`
	Purpose   string           `json:"purpose"`
	CreatedAt string           `json:"created_at"`
	ExpiresAt *string          `json:"expires_at"`
	DecidedAt *string          `json:"decided_at"`
	DecidedBy *t06UserRef      `json:"decided_by"`
}

type t06TicketResp struct {
	SchemaVersion string `json:"schema_version"`
	Ticket        string `json:"ticket"`
	ConnectorURL  string `json:"connector_url"`
	ExpiresAt     string `json:"expires_at"`
	FileID        string `json:"file_id"`
	FileHash      string `json:"file_hash"`
}

type t06RedemptionResp struct {
	SchemaVersion string `json:"schema_version"`
	UserID        string `json:"user_id"`
	Action        string `json:"action"`
	File          struct {
		FileID      string `json:"file_id"`
		ProjectID   string `json:"project_id"`
		ProjectName string `json:"project_name"`
		Path        string `json:"path"`
		ContentHash string `json:"content_hash"`
	} `json:"file"`
}

// ---------------- 通用辅助 ----------------

func t06Res(typ string, id uuid.UUID) map[string]string {
	return map[string]string{"type": typ, "id": id.String()}
}

func t06UserSubject(id uuid.UUID) map[string]string {
	return map[string]string{"type": "user", "id": id.String()}
}

func t06GroupSubject(id uuid.UUID) map[string]string {
	return map[string]string{"type": "group", "id": id.String()}
}

// t06CreateBody 构造 /grants/create 请求体；days 为 nil 时不下发 expires_in_days。
func t06CreateBody(resources []map[string]string, subject map[string]string, action, purpose string, days *int) map[string]any {
	body := map[string]any{
		"resources": resources,
		"subject":   subject,
		"action":    action,
		"purpose":   purpose,
	}
	if days != nil {
		body["expires_in_days"] = *days
	}
	return body
}

func (h *Harness) t06CreateGrant(c *Client, resources []map[string]string, subject map[string]string, action, purpose string, days *int) *Result {
	h.T.Helper()
	return c.PostJSON("/api/v1/grants/create", t06CreateBody(resources, subject, action, purpose, days))
}

func (h *Harness) t06Approve(c *Client, grantID uuid.UUID, body any) *Result {
	h.T.Helper()
	return c.PostJSON("/api/v1/grants/approve?grant_id="+grantID.String(), body)
}

func (h *Harness) t06Reject(c *Client, grantID uuid.UUID, body any) *Result {
	h.T.Helper()
	return c.PostJSON("/api/v1/grants/reject?grant_id="+grantID.String(), body)
}

func (h *Harness) t06Revoke(c *Client, grantID uuid.UUID) *Result {
	h.T.Helper()
	return c.Post("/api/v1/grants/revoke?grant_id=" + grantID.String())
}

func (h *Harness) t06ListGrants(c *Client, query string) *Result {
	h.T.Helper()
	return c.Post("/api/v1/grants/list" + query)
}

func t06DecodeGrant(t *testing.T, res *Result) t06GrantResp {
	t.Helper()
	var g t06GrantResp
	res.Decode(t, &g)
	return g
}

func t06DecodeGrants(t *testing.T, res *Result) []t06GrantResp {
	t.Helper()
	var out []t06GrantResp
	res.Decode(t, &out)
	return out
}

func t06ParseTime(t *testing.T, s string) time.Time {
	t.Helper()
	tm, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatalf("parse time %q: %v", s, err)
	}
	return tm.UTC()
}

func t06PtrTime(t *testing.T, p *string) time.Time {
	t.Helper()
	if p == nil {
		t.Fatalf("expected non-nil time")
	}
	return t06ParseTime(t, *p)
}

// t06AssertKeys 断言 JSON 对象仅包含 allowed 中的键（契约 additionalProperties: false）。
func t06AssertKeys(t *testing.T, raw []byte, allowed ...string) {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("decode JSON object: %v; body=%s", err, string(raw))
	}
	allow := map[string]bool{}
	for _, k := range allowed {
		allow[k] = true
	}
	for k := range m {
		if !allow[k] {
			t.Errorf("unexpected JSON field %q in %s", k, string(raw))
		}
	}
}

// t06AssertGrantJSON 校验 Grant 响应原始 JSON 的字段集合（additionalProperties: false）。
func t06AssertGrantJSON(t *testing.T, res *Result) {
	t.Helper()
	t06AssertKeys(t, res.Body, "grant_id", "resources", "subject", "action", "state", "purpose",
		"created_at", "expires_at", "decided_at", "decided_by")
	var m map[string]json.RawMessage
	if err := json.Unmarshal(res.Body, &m); err != nil {
		t.Fatalf("decode grant JSON: %v", err)
	}
	var resources []json.RawMessage
	if err := json.Unmarshal(m["resources"], &resources); err != nil {
		t.Fatalf("decode grant resources: %v", err)
	}
	for i, raw := range resources {
		if err := json.Unmarshal(raw, &struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		}{}); err != nil {
			t.Fatalf("resource[%d] invalid: %v", i, err)
		}
		var rm map[string]json.RawMessage
		if err := json.Unmarshal(raw, &rm); err != nil {
			t.Fatalf("decode resource[%d]: %v", i, err)
		}
		for k := range rm {
			if k != "type" && k != "id" {
				t.Errorf("unexpected resource field %q in %s", k, string(raw))
			}
		}
	}
	if subj, ok := m["subject"]; ok {
		t06AssertKeys(t, subj, "type", "id")
	}
	if db, ok := m["decided_by"]; ok {
		t06AssertKeys(t, db, "user_id", "display_name")
	}
}

// t06AssertGrantShape 校验 Grant 响应顶层与 resources 项字段符合 OpenAPI additionalProperties: false。
func t06AssertGrantShape(t *testing.T, g t06GrantResp) {
	t.Helper()
	if g.GrantID == "" || g.Action == "" || g.State == "" || g.Purpose == "" || g.CreatedAt == "" {
		t.Errorf("grant response missing required fields: %+v", g)
	}
	if len(g.Resources) == 0 {
		t.Errorf("grant resources must not be empty")
	}
	for i, r := range g.Resources {
		if r.Type == "" || r.ID == "" {
			t.Errorf("resource[%d] missing type/id: %+v", i, r)
		}
	}
	if g.Subject.Type == "" || g.Subject.ID == "" {
		t.Errorf("subject missing type/id: %+v", g.Subject)
	}
}

// ---------------- 连接器/资源 seed 辅助 ----------------

// t06OnlineConnector 创建连接器并置为在线（last_seen=now、fetch_url=https）。
func (h *Harness) t06OnlineConnector(ownerID uuid.UUID) (model.Connector, string) {
	h.T.Helper()
	conn, cred := h.SeedConnector(ownerID)
	h.t06TouchOnline(conn.ConnectorID)
	return conn, cred
}

// t06TouchOnline 更新连接器心跳字段，使其在线且具备 https 取数地址。
func (h *Harness) t06TouchOnline(connID uuid.UUID) {
	h.T.Helper()
	if _, err := h.Pool.Exec(context.Background(),
		`UPDATE connectors SET last_seen_at = $2, fetch_url = $3 WHERE connector_id = $1`,
		connID, h.Now().UTC().Truncate(time.Second), t06FetchURL); err != nil {
		h.T.Fatalf("touch connector online: %v", err)
	}
}

// t06Exec 直接执行 SQL（测试中修改状态用）。
func (h *Harness) t06Exec(sql string, args ...any) {
	h.T.Helper()
	if _, err := h.Pool.Exec(context.Background(), sql, args...); err != nil {
		h.T.Fatalf("exec %q: %v", sql, err)
	}
}

// t06GrantRow 读取 grants 表原始行（状态机/时间戳断言用）。
type t06GrantRow struct {
	State            string
	CreatedBy        uuid.UUID
	RequestedDays    int
	PendingExpiresAt *time.Time
	ExpiresAt        *time.Time
	DecidedAt        *time.Time
	DecidedBy        *uuid.UUID
	DecisionReason   *string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

func (h *Harness) t06GrantRow(grantID uuid.UUID) t06GrantRow {
	h.T.Helper()
	var r t06GrantRow
	err := h.Pool.QueryRow(context.Background(), `
SELECT state, created_by, requested_days, pending_expires_at, expires_at, decided_at, decided_by, decision_reason, created_at, updated_at
FROM grants WHERE grant_id = $1`, grantID).
		Scan(&r.State, &r.CreatedBy, &r.RequestedDays, &r.PendingExpiresAt, &r.ExpiresAt, &r.DecidedAt, &r.DecidedBy, &r.DecisionReason, &r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		h.T.Fatalf("load grant row %s: %v", grantID, err)
	}
	return r
}

// ---------------- 策略/授权状态断言辅助 ----------------

// t06LoadGrants 以 harness 时钟调用 policy.LoadUserGrants（直接 SQL + policy 公开接口）。
func (h *Harness) t06LoadGrants(userID uuid.UUID) *policy.UserGrants {
	h.T.Helper()
	ug, err := policy.LoadUserGrants(context.Background(), h.Pool, userID, h.Now())
	if err != nil {
		h.T.Fatalf("LoadUserGrants(%s): %v", userID, err)
	}
	return ug
}

// t06HasActiveGrant 判断用户当前是否存在命中资源与动作的有效授权。
func (h *Harness) t06HasActiveGrant(userID, projectID uuid.UUID, fileID *uuid.UUID, actions ...string) bool {
	h.T.Helper()
	return policy.HasActiveGrant(h.t06LoadGrants(userID).Active, projectID, fileID, actions...)
}

// t06HasPendingGrant 判断用户当前是否存在命中资源与动作的待审批授权。
func (h *Harness) t06HasPendingGrant(userID, projectID uuid.UUID, fileID *uuid.UUID, actions ...string) bool {
	h.T.Helper()
	return policy.HasPendingGrant(h.t06LoadGrants(userID).Pending, projectID, fileID, actions...)
}

// ---------------- 审计断言辅助 ----------------

// t06AuditMatch 判断审计事件是否匹配给定条件；空字符串表示该维度不限制。
func t06AuditMatch(ev model.AuditEvent, action, decision, reason, actorID, resourceID string) bool {
	if action != "" && ev.Action != action {
		return false
	}
	if decision != "" && ev.Decision != decision {
		return false
	}
	if reason != "" && ev.Reason != reason {
		return false
	}
	if actorID != "" && ev.Actor.ID != actorID {
		return false
	}
	if resourceID != "" && ev.Resource.ID != resourceID {
		return false
	}
	return true
}

// t06CountAudits 统计满足条件的审计事件数（空字符串为通配）。
// 注意：audit_events.occurred_at 为秒精度，同一秒内多条事件顺序不稳定，因此测试按
// 动作/决策/原因/操作者/资源 ID 匹配，而不依赖“最后一条”。
func t06CountAudits(h *Harness, action, decision, reason, actorID, resourceID string) int {
	n := 0
	for _, ev := range h.AuditEvents("") {
		if t06AuditMatch(ev, action, decision, reason, actorID, resourceID) {
			n++
		}
	}
	return n
}

// t06RequireAudit 断言存在满足条件的审计事件并返回第一条。
func t06RequireAudit(t *testing.T, h *Harness, action, decision, reason, actorID, resourceID string) model.AuditEvent {
	t.Helper()
	for _, ev := range h.AuditEvents("") {
		if t06AuditMatch(ev, action, decision, reason, actorID, resourceID) {
			return ev
		}
	}
	t.Fatalf("missing audit event: action=%q decision=%q reason=%q actor=%q resource=%q; all=%+v",
		action, decision, reason, actorID, resourceID, h.AuditEvents(""))
	return model.AuditEvent{}
}

// ---------------- ticket 辅助 ----------------

func (h *Harness) t06RequestTicket(c *Client, fileID uuid.UUID) *Result {
	h.T.Helper()
	return c.Post("/api/v1/files/fetch-ticket?file_id=" + fileID.String())
}

func (h *Harness) t06Redeem(credential, ticket string, fileID uuid.UUID) *Result {
	h.T.Helper()
	c := h.NewClient()
	return c.PostJSONHeaders("/api/v1/connector/tickets/redeem", map[string]any{
		"schema_version": "1",
		"ticket":         ticket,
		"file_id":        fileID.String(),
	}, map[string]string{"X-Feedstock-Connector-Token": credential})
}

func (h *Harness) t06RedeemBody(credential string, body any) *Result {
	h.T.Helper()
	c := h.NewClient()
	return c.PostJSONHeaders("/api/v1/connector/tickets/redeem", body, map[string]string{"X-Feedstock-Connector-Token": credential})
}

// t06IssueTicket 走 HTTP 签发 ticket 并返回 ticket 响应与明文 ticket。
func (h *Harness) t06IssueTicket(t *testing.T, c *Client, fileID uuid.UUID) t06TicketResp {
	t.Helper()
	res := h.t06RequestTicket(c, fileID)
	res.ExpectStatus(t, http.StatusOK)
	var tr t06TicketResp
	res.Decode(t, &tr)
	return tr
}

// t06DecodeTicket 解码 ticket 响应。
func t06DecodeTicket(t *testing.T, res *Result) t06TicketResp {
	t.Helper()
	var tr t06TicketResp
	res.Decode(t, &tr)
	return tr
}

// t06TicketUsedAt 读取 tickets 表 used_at / used_by_connector_id。
func (h *Harness) t06TicketUsedAt(ticket string) (*time.Time, *uuid.UUID) {
	h.T.Helper()
	var usedAt *time.Time
	var usedBy *uuid.UUID
	err := h.Pool.QueryRow(context.Background(),
		`SELECT used_at, used_by_connector_id FROM tickets WHERE ticket_hash = $1`, t06HashTicket(ticket)).
		Scan(&usedAt, &usedBy)
	if err != nil {
		h.T.Fatalf("load ticket used_at: %v", err)
	}
	return usedAt, usedBy
}

// t06HashTicket 独立实现 SHA-256 十六进制哈希（不复用被测代码的 auth.HashToken，避免同源）。
func t06HashTicket(ticket string) string {
	sum := sha256.Sum256([]byte(ticket))
	return hex.EncodeToString(sum[:])
}

// t06TicketCount 返回 tickets 行数。
func (h *Harness) t06TicketCount() int {
	h.T.Helper()
	var n int
	if err := h.Pool.QueryRow(context.Background(), `SELECT count(*) FROM tickets`).Scan(&n); err != nil {
		h.T.Fatalf("count tickets: %v", err)
	}
	return n
}

// t06RawPost 用底层 HTTP client 发请求（可在 goroutine 中安全使用，不调用 t.Fatalf）。
func t06RawPost(h *Harness, path string, body any, headers map[string]string) (int, []byte, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rdr = bytes.NewReader(b)
	}
	// path 为 /api/v1/... 完整路径（与 Client.Do 一致），直接拼 BaseURL。
	req, err := http.NewRequest(http.MethodPost, h.URL(path), rdr)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := h.HTTP.Client().Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, b, nil
}

// t06CheckTicketToken 校验 ticket 明文格式：fst_ 前缀 + base64url(>=32B)。
func t06CheckTicketToken(t *testing.T, ticket string) {
	t.Helper()
	if !strings.HasPrefix(ticket, "fst_") {
		t.Errorf("ticket %q must start with fst_", ticket)
	}
	if len(ticket) < 32 || len(ticket) > 512 {
		t.Errorf("ticket length %d out of [32,512]", len(ticket))
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(ticket, "fst_"))
	if err != nil {
		t.Fatalf("ticket body is not base64url: %v", err)
	}
	if len(raw) < 32 {
		t.Errorf("ticket random part = %d bytes, want >= 32", len(raw))
	}
}

// t06RandomTicket 生成格式合法但未签发的 ticket（fst_ + 32B base64url）。
func t06RandomTicket() string {
	buf := make([]byte, 32)
	_, _ = rand.Read(buf)
	return "fst_" + base64.RawURLEncoding.EncodeToString(buf)
}

// t06AssertRedemptionJSON 校验核销响应字段集合（spec ticket-redemption.json）。
func t06AssertRedemptionJSON(t *testing.T, res *Result) {
	t.Helper()
	t06AssertKeys(t, res.Body, "schema_version", "user_id", "action", "file")
	var m map[string]json.RawMessage
	if err := json.Unmarshal(res.Body, &m); err != nil {
		t.Fatalf("decode redemption JSON: %v", err)
	}
	t06AssertKeys(t, m["file"], "file_id", "project_id", "project_name", "path", "content_hash")
}

// t06AssertTicketJSON 校验 ticket 响应字段集合（spec ticket.json）。
func t06AssertTicketJSON(t *testing.T, res *Result) {
	t.Helper()
	t06AssertKeys(t, res.Body, "schema_version", "ticket", "connector_url", "expires_at", "file_id", "file_hash")
}
