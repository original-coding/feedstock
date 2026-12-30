// Package audit 提供审计事件写入（事务内/外）与按调用方权限范围查询。
//
// 审计事件只追加：本包不提供更新/删除；HTTP 层也不暴露删除/更新接口。
// 字段与 spec/schemas/audit-event.json 对齐；写入时自动补 event_id / occurred_at /
// reason（默认 "ok"）/ request_id（来自 context 或 "unknown"）。
package audit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/model"
	"github.com/original-coding/feedstock/src/core/policy"
	"github.com/original-coding/feedstock/src/core/store"
)

// 审计动作常量（spec/audit-actions.md，含 project.update/file.update）。
const (
	ActionAuthLogin                 = "auth.login"
	ActionAuthLogout                = "auth.logout"
	ActionAuthPasswordChange        = "auth.password_change"
	ActionUserCreate                = "user.create"
	ActionUserUpdate                = "user.update"
	ActionUserDisable               = "user.disable"
	ActionUserEnable                = "user.enable"
	ActionUserPasswordReset         = "user.password_reset"
	ActionGroupCreate               = "group.create"
	ActionGroupUpdate               = "group.update"
	ActionGroupMemberAdd            = "group.member_add"
	ActionGroupMemberRemove         = "group.member_remove"
	ActionPatCreate                 = "pat.create"
	ActionPatExtend                 = "pat.extend"
	ActionPatRevoke                 = "pat.revoke"
	ActionConnectorCreate           = "connector.create"
	ActionConnectorCredReset        = "connector.credential_reset"
	ActionConnectorCredRevoke       = "connector.credential_revoke"
	ActionConnectorCertificateIssue = "connector.certificate_issue"
	ActionIngestSubmit              = "ingest.submit"
	ActionSearchExecute             = "search.execute"
	ActionProjectView               = "project.view"
	ActionFileView                  = "file.view"
	ActionProjectUpdate             = "project.update"
	ActionProjectDelete             = "project.delete"
	ActionFileUpdate                = "file.update"
	ActionTicketIssue               = "ticket.issue"
	ActionTicketRedeem              = "ticket.redeem"
	ActionGrantRequest              = "grant.request"
	ActionGrantCreate               = "grant.create"
	ActionGrantApprove              = "grant.approve"
	ActionGrantReject               = "grant.reject"
	ActionGrantRevoke               = "grant.revoke"
	ActionGrantExpire               = "grant.expire"
)

// KnownActions 是 v1 允许的审计动作集合（含 的 project.update/file.update）。
var KnownActions = map[string]bool{
	ActionAuthLogin: true, ActionAuthLogout: true, ActionAuthPasswordChange: true,
	ActionUserCreate: true, ActionUserUpdate: true, ActionUserDisable: true, ActionUserEnable: true, ActionUserPasswordReset: true,
	ActionGroupCreate: true, ActionGroupUpdate: true, ActionGroupMemberAdd: true, ActionGroupMemberRemove: true,
	ActionPatCreate: true, ActionPatExtend: true, ActionPatRevoke: true,
	ActionConnectorCreate: true, ActionConnectorCredReset: true, ActionConnectorCredRevoke: true, ActionConnectorCertificateIssue: true,
	ActionIngestSubmit: true, ActionSearchExecute: true, ActionProjectView: true, ActionFileView: true,
	ActionProjectUpdate: true, ActionProjectDelete: true, ActionFileUpdate: true,
	ActionTicketIssue: true, ActionTicketRedeem: true,
	ActionGrantRequest: true, ActionGrantCreate: true, ActionGrantApprove: true, ActionGrantReject: true, ActionGrantRevoke: true, ActionGrantExpire: true,
}

// KnownDecisions 是 v1 允许的 decision 取值。
var KnownDecisions = map[string]bool{
	model.DecisionAllow: true, model.DecisionDeny: true, model.DecisionPending: true,
	model.DecisionRecorded: true, model.DecisionExpired: true,
}

// KnownActorTypes 是 v1 允许的 actor.type 取值。
var KnownActorTypes = map[string]bool{
	model.ActorTypeUser: true, model.ActorTypeConnector: true, model.ActorTypeSystem: true,
}

// KnownResourceTypes 是 v1 允许的 resource.type 取值。
var KnownResourceTypes = map[string]bool{
	"user": true, "group": true, "pat": true, "connector": true, "project": true,
	"file": true, "grant": true, "ticket": true, "session": true, "catalog": true, "system": true,
}

// Clock 是审计写入使用的最小可注入时钟；app.Clock 天然满足。
type Clock interface {
	Now() time.Time
}

// Actor 是操作者。
type Actor = model.AuditActor

// Resource 是资源定位。
type Resource = model.AuditResource

// Network 是操作请求的 TCP 对端网络信息（IP 必填、端口可选）。
type Network = model.AuditNetwork

// Event 是一条待写入的审计事件。EventID/OccurredAt/Reason/RequestID 可留空，
// 由 Writer 自动补齐。ConnectorID/ProjectID 若非空必须是合法 UUID。
// Network 留空时由 Writer 从 context（HTTP 中间件注入）自动补全；后台事件保持 nil。
type Event struct {
	EventID    uuid.UUID
	OccurredAt time.Time
	Actor      Actor
	Action     string
	Resource   Resource
	Decision   string
	Reason     string
	RequestID  string
	Network    *Network
}

// 请求 ID 上下文：HTTP 中间件用 WithRequestID 注入；Write 自动读取。
type requestIDKey struct{}

// WithRequestID 将请求 ID 写入 context。
func WithRequestID(ctx context.Context, requestID string) context.Context {
	if requestID == "" {
		return ctx
	}
	return context.WithValue(ctx, requestIDKey{}, requestID)
}

// RequestID 从 context 读取请求 ID；没有时返回空串。
func RequestID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(requestIDKey{}).(string); ok {
		return v
	}
	return ""
}

// 来源网络上下文：HTTP 中间件用 WithNetwork 注入 TCP 对端信息；Write 自动读取。
type networkKey struct{}

// WithNetwork 将来源网络信息写入 context。校验在写入时进行（见 Writer.normalize），
// 非法值不会被静默丢弃，而是在写入时报错。
func WithNetwork(ctx context.Context, network model.AuditNetwork) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, networkKey{}, network)
}

// NetworkFromContext 从 context 读取来源网络信息；没有时返回零值与 false。
func NetworkFromContext(ctx context.Context) (model.AuditNetwork, bool) {
	if ctx == nil {
		return model.AuditNetwork{}, false
	}
	if v, ok := ctx.Value(networkKey{}).(model.AuditNetwork); ok {
		return v, true
	}
	return model.AuditNetwork{}, false
}

// validateNetwork 校验并规范化来源 IP：必须是合法 IP 且不超过 45 字符
// （IPv4-mapped IPv6 归一为 IPv4）；按最小披露原则不记录端口。
func validateNetwork(n model.AuditNetwork) (model.AuditNetwork, error) {
	if len(n.IP) > 45 {
		return n, fmt.Errorf("audit: network ip exceeds 45 characters")
	}
	ip := net.ParseIP(n.IP)
	if ip == nil {
		return n, fmt.Errorf("audit: invalid network ip %q", n.IP)
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	n.IP = ip.String()
	return n, nil
}

// Writer 写入与查询审计事件。并发安全（底层为连接池）。
type Writer struct {
	pool   *pgxpool.Pool
	clock  Clock
	logger *slog.Logger
}

// NewWriter 构造审计写入器。clock 可为 nil（退化为 time.Now）；logger 可为 nil。
func NewWriter(pool *pgxpool.Pool, clock Clock, logger *slog.Logger) *Writer {
	if clock == nil {
		clock = wallClock{}
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(discard{}, &slog.HandlerOptions{Level: slog.LevelError}))
	}
	return &Writer{pool: pool, clock: clock, logger: logger}
}

type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// normalize 填充默认值并校验枚举；返回可写入的事件副本。
func (w *Writer) normalize(ctx context.Context, ev Event) (Event, error) {
	if ev.EventID == uuid.Nil {
		ev.EventID = uuid.New()
	}
	if ev.OccurredAt.IsZero() {
		ev.OccurredAt = w.clock.Now().UTC().Truncate(time.Second)
	} else {
		ev.OccurredAt = ev.OccurredAt.UTC().Truncate(time.Second)
	}
	if ev.RequestID == "" {
		ev.RequestID = RequestID(ctx)
	}
	if ev.RequestID == "" {
		ev.RequestID = "unknown"
	}
	// 来源网络：事件显式指定优先；否则从请求 context 自动补全（后台事件无则保持 nil）。
	if ev.Network == nil {
		if n, ok := NetworkFromContext(ctx); ok {
			ev.Network = &n
		}
	}
	if ev.Network != nil {
		n, err := validateNetwork(*ev.Network)
		if err != nil {
			return ev, err
		}
		ev.Network = &n
	}
	if ev.Reason == "" {
		ev.Reason = "ok"
	}
	if !KnownActorTypes[ev.Actor.Type] {
		return ev, fmt.Errorf("audit: invalid actor type %q", ev.Actor.Type)
	}
	if ev.Actor.ID == "" {
		return ev, errors.New("audit: actor id is required")
	}
	if ev.Action == "" {
		return ev, errors.New("audit: action is required")
	}
	if !KnownDecisions[ev.Decision] {
		return ev, fmt.Errorf("audit: invalid decision %q", ev.Decision)
	}
	if ev.Resource.Type == "" {
		return ev, errors.New("audit: resource type is required")
	}
	if _, err := uuid.Parse(ev.Actor.ID); err != nil && ev.Actor.Type == model.ActorTypeUser {
		return ev, fmt.Errorf("audit: actor id for user must be a UUID")
	}
	if ev.Resource.ConnectorID != "" {
		if _, err := uuid.Parse(ev.Resource.ConnectorID); err != nil {
			return ev, fmt.Errorf("audit: invalid connector_id")
		}
	}
	if ev.Resource.ProjectID != "" {
		if _, err := uuid.Parse(ev.Resource.ProjectID); err != nil {
			return ev, fmt.Errorf("audit: invalid project_id")
		}
	}
	return ev, nil
}

const insertSQL = `
INSERT INTO audit_events (
    event_id, occurred_at, actor_type, actor_id, action, resource_type, resource_id,
    connector_id, project_id, path, decision, reason, request_id, network_ip
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`

// Write 使用连接池单独写入一条审计事件（事务外）。返回写入错误。
func (w *Writer) Write(ctx context.Context, ev Event) error {
	return w.WriteWith(ctx, w.pool, ev)
}

// WriteWith 使用传入的 DBTX（连接池或 pgx.Tx）写入审计事件，便于与业务写入同事务。
func (w *Writer) WriteWith(ctx context.Context, db store.DBTX, ev Event) error {
	ev, err := w.normalize(ctx, ev)
	if err != nil {
		w.logger.Error("audit event rejected", "error", err.Error())
		return err
	}
	var connectorID, projectID, resourceID, path *string
	if ev.Resource.ConnectorID != "" {
		v := ev.Resource.ConnectorID
		connectorID = &v
	}
	if ev.Resource.ProjectID != "" {
		v := ev.Resource.ProjectID
		projectID = &v
	}
	if ev.Resource.ID != "" {
		v := ev.Resource.ID
		resourceID = &v
	}
	if ev.Resource.Path != "" {
		v := ev.Resource.Path
		path = &v
	}
	var networkIP *string
	if ev.Network != nil {
		v := ev.Network.IP
		networkIP = &v
	}
	_, err = db.Exec(ctx, insertSQL,
		ev.EventID, ev.OccurredAt, ev.Actor.Type, ev.Actor.ID, ev.Action, ev.Resource.Type, resourceID,
		connectorID, projectID, path, ev.Decision, ev.Reason, ev.RequestID, networkIP,
	)
	if err != nil {
		w.logger.Error("audit write failed", "action", ev.Action, "decision", ev.Decision, "request_id", ev.RequestID, "error", err.Error())
		return fmt.Errorf("write audit event: %w", err)
	}
	return nil
}

// WriteBestEffort 尽力写入审计：失败只记录错误日志，不向调用方返回错误。
// 用于“拒绝审计不能阻止响应返回”的场景；关键拒绝仍必须调用本函数（而不是忽略）。
func (w *Writer) WriteBestEffort(ctx context.Context, ev Event) {
	_ = w.WriteBestEffortWith(ctx, w.pool, ev)
}

// WriteBestEffortWith 在给定 DBTX 上尽力写入审计并记录错误。
func (w *Writer) WriteBestEffortWith(ctx context.Context, db store.DBTX, ev Event) error {
	// 单次重试，避免瞬时连接抖动丢失关键拒绝审计。
	err := w.WriteWith(ctx, db, ev)
	if err == nil {
		return nil
	}
	retryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err2 := w.WriteWith(retryCtx, db, ev); err2 != nil {
		w.logger.Error("audit best-effort write failed after retry",
			"action", ev.Action, "decision", ev.Decision, "request_id", ev.RequestID, "error", err2.Error())
	}
	return nil
}

// QueryFilter 是审计查询过滤条件（HTTP 层已做语法校验；这里再做范围校验）。
// ActorUsername 按当前用户记录精确匹配 user actor 的 username（区分大小写，与登录匹配一致），
// 不匹配连接器/系统 actor；不改变可见范围，仅排除不匹配的可见事件。
type QueryFilter struct {
	Action        string
	ActorID       string
	ActorUsername string
	ResourceType  string
	ResourceID    string
	Decision      string
	From          *time.Time
	To            *time.Time
	Page          int
	PageSize      int
}

// 默认/最大分页。
const (
	DefaultPageSize = 50
	MaxPageSize     = 200
)

// Validate 校验过滤条件并补全分页默认值。
func (f *QueryFilter) Validate() *apperr.Error {
	var fields []apperr.FieldError
	if f.Action != "" && !KnownActions[f.Action] {
		fields = append(fields, apperr.FieldError{Field: "action", Message: "unknown audit action"})
	}
	if f.Decision != "" && !KnownDecisions[f.Decision] {
		fields = append(fields, apperr.FieldError{Field: "decision", Message: "must be one of allow, deny, pending, recorded, expired"})
	}
	if f.ResourceType != "" && !KnownResourceTypes[f.ResourceType] {
		fields = append(fields, apperr.FieldError{Field: "resource_type", Message: "unknown resource type"})
	}
	// actor_username：去首尾空白后按当前用户记录精确匹配（区分大小写）；空白/超长/NUL 非法。
	f.ActorUsername = strings.TrimSpace(f.ActorUsername)
	if f.ActorUsername != "" {
		if utf8.RuneCountInString(f.ActorUsername) > 64 || strings.ContainsRune(f.ActorUsername, 0) {
			fields = append(fields, apperr.FieldError{Field: "actor_username", Message: "must be 1..64 characters"})
		}
	}
	if f.From != nil && f.To != nil && f.From.After(*f.To) {
		fields = append(fields, apperr.FieldError{Field: "from", Message: "must not be after to"})
	}
	if f.Page == 0 {
		f.Page = 1
	}
	if f.Page < 1 {
		fields = append(fields, apperr.FieldError{Field: "page", Message: "must be at least 1"})
	}
	if f.PageSize == 0 {
		f.PageSize = DefaultPageSize
	}
	if f.PageSize < 1 || f.PageSize > MaxPageSize {
		fields = append(fields, apperr.FieldError{Field: "page_size", Message: "must be between 1 and 200"})
	}
	if len(fields) > 0 {
		return apperr.Validation(fields...)
	}
	return nil
}

// scopeSQL 返回非管理员可见范围条件；参数占位符为 $1=self、$2=now。
func scopeSQL() string {
	return `(
    (e.actor_type = 'user' AND e.actor_id = $1)
    OR e.project_id IN (SELECT p.project_id FROM projects p WHERE p.owner_id = $1::uuid)
    OR (e.resource_type = 'connector' AND e.resource_id IN (
        SELECT c.connector_id::text FROM connectors c WHERE c.owner_id = $1::uuid))
    OR (e.actor_type = 'connector' AND e.actor_id IN (
        SELECT c.connector_id::text FROM connectors c WHERE c.owner_id = $1::uuid))
    OR (e.resource_type = 'grant' AND e.resource_id IN (
        SELECT g.grant_id::text FROM grants g
        WHERE g.created_by = $1::uuid
           OR g.decided_by = $1::uuid
           OR (g.subject_type = 'user' AND g.subject_id = $1::uuid)
           OR (g.subject_type = 'group' AND g.subject_id IN (
                SELECT gm.group_id FROM group_members gm WHERE gm.user_id = $1::uuid))
           OR EXISTS (
                SELECT 1 FROM grant_resources gr
                JOIN projects p ON p.project_id = gr.project_id
                WHERE gr.grant_id = g.grant_id AND p.owner_id = $1::uuid)
           OR EXISTS (
                SELECT 1 FROM grant_resources gr
                WHERE gr.grant_id = g.grant_id
                  AND (
                    EXISTS (
                        SELECT 1 FROM grants mg
                        JOIN grant_resources mgr ON mgr.grant_id = mg.grant_id
                        WHERE mg.subject_type = 'user' AND mg.subject_id = $1::uuid
                          AND mg.action = 'manage_grants' AND mg.state = 'active'
                          AND mg.expires_at IS NOT NULL AND mg.expires_at > $2::timestamptz
                          AND (
                            (mgr.resource_type = 'project' AND (
                                (gr.resource_type = 'project' AND mgr.resource_id = gr.resource_id)
                                OR (gr.resource_type = 'file' AND mgr.resource_id = gr.project_id)
                            ))
                            OR (mgr.resource_type = 'file' AND gr.resource_type = 'file' AND mgr.resource_id = gr.resource_id)
                          )
                    )
                    OR EXISTS (
                        SELECT 1 FROM grants mg
                        JOIN grant_resources mgr ON mgr.grant_id = mg.grant_id
                        JOIN group_members gm ON gm.group_id = mg.subject_id AND gm.user_id = $1::uuid
                        WHERE mg.subject_type = 'group'
                          AND mg.action = 'manage_grants' AND mg.state = 'active'
                          AND mg.expires_at IS NOT NULL AND mg.expires_at > $2::timestamptz
                          AND (
                            (mgr.resource_type = 'project' AND (
                                (gr.resource_type = 'project' AND mgr.resource_id = gr.resource_id)
                                OR (gr.resource_type = 'file' AND mgr.resource_id = gr.project_id)
                            ))
                            OR (mgr.resource_type = 'file' AND gr.resource_type = 'file' AND mgr.resource_id = gr.resource_id)
                          )
                    )
                  )
           )
    ))
)`
}

// Query 按调用方权限范围查询审计事件。admin 可见全部；其他用户按 docs/current.md 第 11 节 的范围：
//   - 自己的操作（actor_type='user' AND actor_id=self）；
//   - 自己拥有的项目（project_id IN 自己拥有的项目）；
//   - 自己拥有的连接器（resource 为 connector，或操作者为 connector）；
//   - 自己作为创建者/审批人/受益人（含当前所在组）/资源 owner/有效 manage_grants 持有者
//     参与的 grant 事件。
//
// 结果按 occurred_at DESC, event_id DESC 排序；返回 items/page/page_size/total。
func (w *Writer) Query(ctx context.Context, user *model.User, f QueryFilter) (model.AuditPage, error) {
	page := model.AuditPage{Items: []model.AuditEvent{}, Page: f.Page, PageSize: f.PageSize}
	if user == nil {
		return page, apperr.FromCode(apperr.CodeAuthLoginRequired)
	}
	if verr := f.Validate(); verr != nil {
		return page, verr
	}
	page.Page = f.Page
	page.PageSize = f.PageSize

	args := []any{}
	where := []string{}
	if !user.IsAdmin {
		// $1 以 text 传入：scope 中既有 text 列比较（actor_id/resource_id），
		// 也有 uuid 列比较；uuid 列显式 ::uuid 转换，避免参数类型推断冲突。
		args = append(args, user.UserID.String(), w.clock.Now().UTC())
		where = append(where, scopeSQL())
	}
	add := func(cond string, val any) {
		args = append(args, val)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if f.Action != "" {
		add("e.action = $%d", f.Action)
	}
	if f.ActorID != "" {
		add("e.actor_id = $%d", f.ActorID)
	}
	if f.ActorUsername != "" {
		// 按当前用户记录精确匹配 username；仅 user actor 参与匹配。
		add("(e.actor_type = 'user' AND e.actor_id IN (SELECT u.user_id::text FROM users u WHERE u.username = $%d))", f.ActorUsername)
	}
	if f.ResourceType != "" {
		add("e.resource_type = $%d", f.ResourceType)
	}
	if f.ResourceID != "" {
		add("e.resource_id = $%d", f.ResourceID)
	}
	if f.Decision != "" {
		add("e.decision = $%d", f.Decision)
	}
	if f.From != nil {
		add("e.occurred_at >= $%d", f.From.UTC())
	}
	if f.To != nil {
		add("e.occurred_at <= $%d", f.To.UTC())
	}
	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}

	var total int
	if err := w.pool.QueryRow(ctx, "SELECT count(*) FROM audit_events e"+whereSQL, args...).Scan(&total); err != nil {
		return page, fmt.Errorf("count audit events: %w", err)
	}
	page.Total = total

	args = append(args, f.PageSize, (f.Page-1)*f.PageSize)
	limitIdx := len(args) - 1
	offsetIdx := len(args)
	// 查询时按当前用户/组记录补充 actor.username/actor.display_name 与 resource.group_name
	// （不存名称快照；仅对已可见事件补充，避免暴露额外目录信息）；其余显示名由
	// enrichAuditItems 在关闭结果集后按结果批量解析。
	sel := `SELECT e.event_id, e.occurred_at, e.actor_type, e.actor_id, e.action, e.resource_type,
	               COALESCE(e.resource_id, ''), COALESCE(e.connector_id::text, ''), COALESCE(e.project_id::text, ''),
	               COALESCE(e.path, ''), e.decision, e.reason, e.request_id,
	               COALESCE(au.username, ''), COALESCE(au.display_name, ''), COALESCE(rg.name, ''),
	               e.network_ip
	        FROM audit_events e
	        LEFT JOIN users au ON e.actor_type = 'user' AND au.user_id::text = e.actor_id
	        LEFT JOIN groups rg ON e.resource_type = 'group' AND rg.group_id::text = e.resource_id` + whereSQL +
		fmt.Sprintf(" ORDER BY e.occurred_at DESC, e.event_id DESC LIMIT $%d OFFSET $%d", limitIdx, offsetIdx)

	rows, err := w.pool.Query(ctx, sel, args...)
	if err != nil {
		return page, fmt.Errorf("query audit events: %w", err)
	}
	for rows.Next() {
		var ev model.AuditEvent
		var actorType, actorID, action, resType, resID, connID, projID, path, decision, reason, reqID, actorUsername, actorDisplayName, groupName string
		var networkIP *string
		if err := rows.Scan(&ev.EventID, &ev.OccurredAt, &actorType, &actorID, &action, &resType,
			&resID, &connID, &projID, &path, &decision, &reason, &reqID, &actorUsername, &actorDisplayName, &groupName,
			&networkIP); err != nil {
			rows.Close()
			return page, fmt.Errorf("scan audit event: %w", err)
		}
		ev.SchemaVersion = "1"
		ev.OccurredAt = ev.OccurredAt.UTC()
		ev.Actor = model.AuditActor{Type: actorType, ID: actorID, Username: actorUsername, DisplayName: actorDisplayName}
		ev.Action = action
		ev.Resource = model.AuditResource{Type: resType, ID: resID, ConnectorID: connID, ProjectID: projID, Path: path, GroupName: groupName}
		ev.Decision = decision
		ev.Reason = reason
		ev.RequestID = reqID
		if networkIP != nil && *networkIP != "" {
			ev.Network = &model.AuditNetwork{IP: *networkIP}
		}
		page.Items = append(page.Items, ev)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return page, fmt.Errorf("iterate audit events: %w", err)
	}
	rows.Close()

	// 关闭结果集后再批量解析名称（避免持有连接池连接时再取连接）。
	if err := w.enrichAuditItems(ctx, user, page.Items); err != nil {
		return page, err
	}
	return page, nil
}

// ---------------- 查询期名称解析（仅对可见事件与可见资源补充） ----------------

type auditConnectorInfo struct {
	ConnectorID uuid.UUID
	Name        *string
	OwnerID     uuid.UUID
}

type auditProjectInfo struct {
	Project   model.Project
	Connector auditConnectorInfo
}

type auditFileInfo struct {
	File    model.File
	Project auditProjectInfo
}

type auditPATInfo struct {
	PatID  uuid.UUID
	UserID uuid.UUID
	Name   string
}

func auditUUID(s string) (uuid.UUID, bool) {
	id, err := uuid.Parse(s)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, false
	}
	return id, true
}

func uuidSetToSlice(set map[uuid.UUID]struct{}) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	return out
}

func (w *Writer) loadAuditUsers(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]model.User, error) {
	out := map[uuid.UUID]model.User{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := w.pool.Query(ctx, `SELECT user_id, username, display_name FROM users WHERE user_id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var u model.User
		if err := rows.Scan(&u.UserID, &u.Username, &u.DisplayName); err != nil {
			return nil, err
		}
		out[u.UserID] = u
	}
	return out, rows.Err()
}

func (w *Writer) loadAuditConnectors(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]auditConnectorInfo, error) {
	out := map[uuid.UUID]auditConnectorInfo{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := w.pool.Query(ctx, `
SELECT connector_id, name, owner_id FROM connectors WHERE connector_id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c auditConnectorInfo
		if err := rows.Scan(&c.ConnectorID, &c.Name, &c.OwnerID); err != nil {
			return nil, err
		}
		out[c.ConnectorID] = c
	}
	return out, rows.Err()
}

func (w *Writer) loadAuditProjects(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]auditProjectInfo, error) {
	out := map[uuid.UUID]auditProjectInfo{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := w.pool.Query(ctx, `
SELECT p.project_id, p.connector_id, p.project_name, p.owner_id, p.discoverability,
       c.connector_id, c.name, c.owner_id
FROM projects p JOIN connectors c ON c.connector_id = p.connector_id
WHERE p.project_id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p auditProjectInfo
		if err := rows.Scan(&p.Project.ProjectID, &p.Project.ConnectorID, &p.Project.ProjectName, &p.Project.OwnerID,
			&p.Project.Discoverability, &p.Connector.ConnectorID, &p.Connector.Name, &p.Connector.OwnerID); err != nil {
			return nil, err
		}
		out[p.Project.ProjectID] = p
	}
	return out, rows.Err()
}

func (w *Writer) loadAuditFiles(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]auditFileInfo, error) {
	out := map[uuid.UUID]auditFileInfo{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := w.pool.Query(ctx, `
SELECT f.file_id, f.project_id, f.path, f.present, f.discoverability,
       p.project_id, p.connector_id, p.project_name, p.owner_id, p.discoverability,
       c.connector_id, c.name, c.owner_id
FROM files f
JOIN projects p ON p.project_id = f.project_id
JOIN connectors c ON c.connector_id = p.connector_id
WHERE f.file_id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var f auditFileInfo
		if err := rows.Scan(&f.File.FileID, &f.File.ProjectID, &f.File.Path, &f.File.Present, &f.File.Discoverability,
			&f.Project.Project.ProjectID, &f.Project.Project.ConnectorID, &f.Project.Project.ProjectName,
			&f.Project.Project.OwnerID, &f.Project.Project.Discoverability,
			&f.Project.Connector.ConnectorID, &f.Project.Connector.Name, &f.Project.Connector.OwnerID); err != nil {
			return nil, err
		}
		out[f.File.FileID] = f
	}
	return out, rows.Err()
}

func (w *Writer) loadAuditPats(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]auditPATInfo, error) {
	out := map[uuid.UUID]auditPATInfo{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := w.pool.Query(ctx, `SELECT pat_id, user_id, name FROM pats WHERE pat_id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p auditPATInfo
		if err := rows.Scan(&p.PatID, &p.UserID, &p.Name); err != nil {
			return nil, err
		}
		out[p.PatID] = p
	}
	return out, rows.Err()
}

// enrichAuditItems 按当前记录为已返回的可见事件补充显示名：
//   - actor.connector_name：connector actor，且连接器对调用方可见（admin 或 owner）时；
//   - resource.display_name：user 显示名、group 组名、project 项目名、file "项目名 / 路径"、
//     connector 连接器名、pat 名称；
//   - resource.project_name/connector_name：仅 project/file 可见时；connector 资源可见时
//     connector_name 同连接器名。
//
// 资源是否可见复用 src/core/policy（owner/admin/可见/有效授权）。不可见、hidden、已删除、
// 文件已移出当前快照的资源不返回任何名称；不存名称快照，不扩大事件可见范围。
func (w *Writer) enrichAuditItems(ctx context.Context, user *model.User, items []model.AuditEvent) error {
	if len(items) == 0 || user == nil {
		return nil
	}
	userIDs := map[uuid.UUID]struct{}{}
	projectIDs := map[uuid.UUID]struct{}{}
	fileIDs := map[uuid.UUID]struct{}{}
	connectorIDs := map[uuid.UUID]struct{}{}
	patIDs := map[uuid.UUID]struct{}{}
	for i := range items {
		ev := &items[i]
		if ev.Actor.Type == model.ActorTypeConnector {
			if id, ok := auditUUID(ev.Actor.ID); ok {
				connectorIDs[id] = struct{}{}
			}
		}
		switch ev.Resource.Type {
		case "user":
			if id, ok := auditUUID(ev.Resource.ID); ok {
				userIDs[id] = struct{}{}
			}
		case "project":
			if id, ok := auditUUID(ev.Resource.ID); ok {
				projectIDs[id] = struct{}{}
			}
		case "file":
			if id, ok := auditUUID(ev.Resource.ID); ok {
				fileIDs[id] = struct{}{}
			}
		case "connector":
			if id, ok := auditUUID(ev.Resource.ID); ok {
				connectorIDs[id] = struct{}{}
			}
		case "pat":
			if id, ok := auditUUID(ev.Resource.ID); ok {
				patIDs[id] = struct{}{}
			}
		}
	}
	users, err := w.loadAuditUsers(ctx, uuidSetToSlice(userIDs))
	if err != nil {
		return fmt.Errorf("load audit users: %w", err)
	}
	projects, err := w.loadAuditProjects(ctx, uuidSetToSlice(projectIDs))
	if err != nil {
		return fmt.Errorf("load audit projects: %w", err)
	}
	files, err := w.loadAuditFiles(ctx, uuidSetToSlice(fileIDs))
	if err != nil {
		return fmt.Errorf("load audit files: %w", err)
	}
	connectors, err := w.loadAuditConnectors(ctx, uuidSetToSlice(connectorIDs))
	if err != nil {
		return fmt.Errorf("load audit connectors: %w", err)
	}
	pats, err := w.loadAuditPats(ctx, uuidSetToSlice(patIDs))
	if err != nil {
		return fmt.Errorf("load audit pats: %w", err)
	}
	grants, err := policy.LoadUserGrants(ctx, w.pool, user.UserID, w.clock.Now().UTC())
	if err != nil {
		return fmt.Errorf("load audit user grants: %w", err)
	}

	for i := range items {
		ev := &items[i]
		if ev.Actor.Type == model.ActorTypeConnector {
			if id, ok := auditUUID(ev.Actor.ID); ok {
				if c, ok := connectors[id]; ok && (user.IsAdmin || c.OwnerID == user.UserID) {
					if c.Name != nil && *c.Name != "" {
						ev.Actor.ConnectorName = *c.Name
					}
				}
			}
		}
		switch ev.Resource.Type {
		case "user":
			if id, ok := auditUUID(ev.Resource.ID); ok {
				if u, ok := users[id]; ok {
					ev.Resource.DisplayName = u.DisplayName
				}
			}
		case "group":
			ev.Resource.DisplayName = ev.Resource.GroupName
		case "project":
			id, ok := auditUUID(ev.Resource.ID)
			if !ok {
				continue
			}
			p, ok := projects[id]
			if !ok || !policy.CanSeeProject(user, &p.Project, grants) {
				continue
			}
			ev.Resource.ProjectName = p.Project.ProjectName
			ev.Resource.DisplayName = p.Project.ProjectName
			if p.Connector.Name != nil && *p.Connector.Name != "" {
				ev.Resource.ConnectorName = *p.Connector.Name
			}
		case "file":
			id, ok := auditUUID(ev.Resource.ID)
			if !ok {
				continue
			}
			f, ok := files[id]
			if !ok || !policy.CanSeeFile(user, &f.Project.Project, &f.File, grants) {
				continue
			}
			ev.Resource.ProjectName = f.Project.Project.ProjectName
			switch {
			case f.Project.Project.ProjectName != "" && f.File.Path != "":
				ev.Resource.DisplayName = f.Project.Project.ProjectName + " / " + f.File.Path
			case f.File.Path != "":
				ev.Resource.DisplayName = f.File.Path
			}
			if f.Project.Connector.Name != nil && *f.Project.Connector.Name != "" {
				ev.Resource.ConnectorName = *f.Project.Connector.Name
			}
		case "connector":
			id, ok := auditUUID(ev.Resource.ID)
			if !ok {
				continue
			}
			c, ok := connectors[id]
			if !ok || (!user.IsAdmin && c.OwnerID != user.UserID) {
				continue
			}
			if c.Name != nil && *c.Name != "" {
				ev.Resource.DisplayName = *c.Name
				ev.Resource.ConnectorName = *c.Name
			}
		case "pat":
			id, ok := auditUUID(ev.Resource.ID)
			if !ok {
				continue
			}
			p, ok := pats[id]
			if !ok || (!user.IsAdmin && p.UserID != user.UserID) {
				continue
			}
			ev.Resource.DisplayName = p.Name
		}
	}
	return nil
}
