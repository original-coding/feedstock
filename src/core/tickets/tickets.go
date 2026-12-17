// Package tickets 实现取数 ticket 的签发与核销（docs/current.md 第 9 节、docs/current.md 第 9 节、
// ADR-0005）。
//
// 安全属性：
//   - ticket 为 fst_ + 32 字节随机数的 base64url，明文只在签发响应中出现一次；
//     数据库只保存 SHA-256 哈希。
//   - ticket 绑定 user、connector、file_id、file.content_hash 与 fetch_raw 动作；
//     有效期 5 分钟（可配）。
//   - 核销时对 ticket 行加 FOR UPDATE 锁，先校验绑定/已用/过期，再二次检查用户状态、
//     文件 present/可见性、原文权限与 hash 一致；任一失败返回 ticket.invalid 且不消费；
//     并发核销只有一个成功，其余 409 ticket.used。
//   - 原文访问/可见性一律复用 src/core/policy；连接器在线判断复用 src/core/connectors。
//   - 中心只审计 ticket.issue 与 ticket.redeem；不记录下载结果，连接器不回传回执。
package tickets

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/auth"
	"github.com/original-coding/feedstock/src/core/connectors"
	"github.com/original-coding/feedstock/src/core/model"
	"github.com/original-coding/feedstock/src/core/policy"
	"github.com/original-coding/feedstock/src/core/store"
)

const (
	ticketAction = "fetch_raw"

	// reason 机器可读代码（写入审计，不含个人信息/原文/ticket 明文）。
	reasonOK                = "ok"
	reasonNotFound          = "not_found"
	reasonFileNotPresent    = "file_not_present"
	reasonHidden            = "hidden"
	reasonNotVisible        = "not_visible"
	reasonL2RequiresGrant   = "l2_requires_grant"
	reasonConnectorOffline  = "connector_offline"
	reasonTicketNotFound    = "ticket_not_found"
	reasonConnectorMismatch = "connector_mismatch"
	reasonFileMismatch      = "file_mismatch"
	reasonTicketUsed        = "ticket_used"
	reasonTicketExpired     = "ticket_expired"
	reasonUserNotFound      = "user_not_found"
	reasonUserDisabled      = "user_disabled"
	reasonUserMustChangePW  = "user_must_change_password"
	reasonRevokedGrant      = "revoked_grant"
	reasonHashChanged       = "hash_changed"
)

// IssueResponse 是 POST /files/fetch-ticket 的成功响应（spec Ticket；字段严格一致）。
type IssueResponse struct {
	SchemaVersion string    `json:"schema_version"`
	Ticket        string    `json:"ticket"`
	ConnectorURL  string    `json:"connector_url"`
	ExpiresAt     time.Time `json:"expires_at"`
	FileID        uuid.UUID `json:"file_id"`
	FileHash      string    `json:"file_hash"`
}

// RedeemRequest 是核销服务输入（HTTP 层已完成字段形态校验）。
type RedeemRequest struct {
	Ticket string
	FileID uuid.UUID
}

// RedemptionFile 是核销响应中的文件定位与校验信息。
type RedemptionFile struct {
	FileID      uuid.UUID `json:"file_id"`
	ProjectID   uuid.UUID `json:"project_id"`
	ProjectName string    `json:"project_name"`
	Path        string    `json:"path"`
	ContentHash string    `json:"content_hash"`
}

// RedemptionResponse 是 POST /connector/tickets/redeem 的成功响应
// （spec TicketRedemptionResponse；字段严格一致）。
type RedemptionResponse struct {
	SchemaVersion string         `json:"schema_version"`
	UserID        uuid.UUID      `json:"user_id"`
	Action        string         `json:"action"`
	File          RedemptionFile `json:"file"`
}

// Service 提供 ticket 签发与核销。并发安全（底层为连接池）。
type Service struct {
	pool   *pgxpool.Pool
	clock  app.Clock
	cfg    *app.Config
	audit  *audit.Writer
	logger *slog.Logger
}

// NewService 构造 ticket 服务；clock/cfg/audit/logger 为空时使用安全默认值。
func NewService(pool *pgxpool.Pool, clock app.Clock, cfg *app.Config, auditWriter *audit.Writer, logger *slog.Logger) *Service {
	if clock == nil {
		clock = app.NewClock(0)
	}
	if cfg == nil {
		cfg = app.DefaultConfig()
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(discard{}, &slog.HandlerOptions{Level: slog.LevelError}))
	}
	return &Service{pool: pool, clock: clock, cfg: cfg, audit: auditWriter, logger: logger}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

func (s *Service) ticketTTL() time.Duration {
	if s.cfg != nil && s.cfg.TicketTTL > 0 {
		return s.cfg.TicketTTL
	}
	return app.DefaultTicketTTL
}

func (s *Service) offlineAfter() time.Duration {
	if s.cfg != nil && s.cfg.ConnectorOfflineAfter > 0 {
		return s.cfg.ConnectorOfflineAfter
	}
	return app.DefaultConnectorOfflineAfter
}

func (s *Service) logError(msg string, err error) {
	if s.logger != nil {
		s.logger.Error(msg, "error", err.Error())
	}
}

func userActor(u *model.User) audit.Actor {
	if u == nil {
		return audit.Actor{Type: model.ActorTypeSystem, ID: "system"}
	}
	return audit.Actor{Type: model.ActorTypeUser, ID: u.UserID.String()}
}

func connectorActor(c *model.Connector) audit.Actor {
	if c == nil {
		return audit.Actor{Type: model.ActorTypeConnector, ID: ""}
	}
	return audit.Actor{Type: model.ActorTypeConnector, ID: c.ConnectorID.String()}
}

// deny 写入 best-effort 拒绝审计（失败重试一次并记日志，不改变响应）。
func (s *Service) deny(ctx context.Context, actor audit.Actor, action string, res audit.Resource, reason string) {
	if s.audit == nil {
		return
	}
	s.audit.WriteBestEffort(ctx, audit.Event{
		Actor:    actor,
		Action:   action,
		Resource: res,
		Decision: model.DecisionDeny,
		Reason:   reason,
	})
}

// ---------------- 资源加载辅助 ----------------

type fileProject struct {
	File    model.File
	Project model.Project
}

// loadFileProject 读取文件与其所属项目；文件不存在返回 (nil, nil)。
func loadFileProject(ctx context.Context, q store.DBTX, fileID uuid.UUID) (*fileProject, error) {
	var (
		f  model.File
		p  model.Project
		tg []string
	)
	err := q.QueryRow(ctx, `
SELECT f.file_id, f.project_id, f.path, f.summary, f.classification, f.discoverability, f.content_hash, f.present,
       f.created_at, f.updated_at,
       p.connector_id, p.project_name, p.owner_id, p.summary, p.tags, p.project_max_classification,
       p.discoverability, p.current_snapshot_hash, p.created_at, p.updated_at
FROM files f JOIN projects p ON p.project_id = f.project_id
WHERE f.file_id = $1`, fileID).Scan(
		&f.FileID, &f.ProjectID, &f.Path, &f.Summary, &f.Classification, &f.Discoverability, &f.ContentHash, &f.Present,
		&f.CreatedAt, &f.UpdatedAt,
		&p.ConnectorID, &p.ProjectName, &p.OwnerID, &p.Summary, &tg, &p.ProjectMaxClassification,
		&p.Discoverability, &p.CurrentSnapshotHash, &p.CreatedAt, &p.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p.ProjectID = f.ProjectID
	p.Tags = tg
	if p.Tags == nil {
		p.Tags = []string{}
	}
	f.CreatedAt = f.CreatedAt.UTC()
	f.UpdatedAt = f.UpdatedAt.UTC()
	p.CreatedAt = p.CreatedAt.UTC()
	p.UpdatedAt = p.UpdatedAt.UTC()
	return &fileProject{File: f, Project: p}, nil
}

// loadConnectorForFetch 读取取数所需的最小连接器字段；不存在返回 (nil, nil)。
func loadConnectorForFetch(ctx context.Context, q store.DBTX, id uuid.UUID) (*model.Connector, error) {
	var (
		c        model.Connector
		credHash *string
		lastSeen *time.Time
		fetchURL *string
	)
	err := q.QueryRow(ctx, `
SELECT connector_id, owner_id, credential_hash, last_seen_at, fetch_url
FROM connectors WHERE connector_id = $1`, id).Scan(&c.ConnectorID, &c.OwnerID, &credHash, &lastSeen, &fetchURL)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c.CredentialHash = credHash
	c.LastSeenAt = lastSeen
	c.FetchURL = fetchURL
	return &c, nil
}

// fetchURLValid 校验连接器上报的取数地址为 https 且非空（Ticket.connector_url 契约要求）。
func fetchURLValid(raw *string) bool {
	if raw == nil {
		return false
	}
	u := strings.TrimSpace(*raw)
	if u == "" || len(u) > 2048 {
		return false
	}
	parsed, err := url.Parse(u)
	if err != nil {
		return false
	}
	return parsed.Scheme == "https" && parsed.Host != ""
}

// fileAuditResource 构造 ticket 审计的 resource（type=file，含 project_id/connector_id/path）。
func fileAuditResource(fp *fileProject) audit.Resource {
	res := audit.Resource{Type: "file", ID: fp.File.FileID.String()}
	if fp.Project.ProjectID != uuid.Nil {
		res.ProjectID = fp.Project.ProjectID.String()
	}
	if fp.Project.ConnectorID != uuid.Nil {
		res.ConnectorID = fp.Project.ConnectorID.String()
	}
	if fp.File.Path != "" {
		res.Path = fp.File.Path
	}
	return res
}

// visibleReason 返回文件不可见时的审计 reason（hidden 优先，其余 not_visible）。
func visibleReason(fp *fileProject) string {
	if fp.Project.Discoverability == model.DiscoverabilityHidden || fp.File.Discoverability == model.DiscoverabilityHidden {
		return reasonHidden
	}
	return reasonNotVisible
}

// Issue 实现 POST /files/fetch-ticket：
//  1. 文件不存在/不在当前快照/不可见 → 404 resource.not_found（文件存在时写 deny 审计）；
//  2. 原文权限：L1 通过；L2 需 owner 或有效 fetch_raw 授权，否则 403 access.denied；
//  3. 连接器离线（凭据活跃且 last_seen >= now-60s 且具备 https fetch_url）→ 409 connector.offline；
//  4. 生成 ticket（fst_ + 32B base64url），只存 SHA-256 哈希，绑定 user/connector/file/hash/动作，
//     有效期 5 分钟；返回 connector_url 等；写 ticket.issue allow 审计（与 ticket 写入同事务）。
func (s *Service) Issue(ctx context.Context, actor *model.User, fileID uuid.UUID) (*IssueResponse, *apperr.Error) {
	if actor == nil {
		return nil, apperr.FromCode(apperr.CodeAuthLoginRequired)
	}
	now := app.NowUTC(s.clock)

	fp, err := loadFileProject(ctx, s.pool, fileID)
	if err != nil {
		s.logError("load file for ticket issue failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if fp == nil {
		// 文件完全不存在：不写审计（避免对未知 ID 写无意义事件）。
		return nil, apperr.FromCode(apperr.CodeResourceNotFound)
	}
	res := fileAuditResource(fp)
	denyIssue := func(aerr *apperr.Error, reason string) (*IssueResponse, *apperr.Error) {
		s.deny(ctx, userActor(actor), audit.ActionTicketIssue, res, reason)
		return nil, aerr
	}

	// 1) 文件存在但不在当前快照 → 404。
	if !fp.File.Present {
		return denyIssue(apperr.FromCode(apperr.CodeResourceNotFound), reasonFileNotPresent)
	}

	ug, err := policy.LoadUserGrants(ctx, s.pool, actor.UserID, now)
	if err != nil {
		s.logError("load user grants for ticket issue failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	// 2) 可见性与原文权限（复用 policy）。
	if !policy.CanSeeFile(actor, &fp.Project, &fp.File, ug) {
		return denyIssue(apperr.FromCode(apperr.CodeResourceNotFound), visibleReason(fp))
	}
	if !policy.CanFetchRaw(actor, &fp.Project, &fp.File, ug) {
		// 非 owner 对 hidden 文件（含 admin 可见的 hidden 描述符、持有效授权者）一律阻断取数。
		if !policy.IsOwner(actor, &fp.Project) &&
			(fp.Project.Discoverability == model.DiscoverabilityHidden || fp.File.Discoverability == model.DiscoverabilityHidden) {
			return denyIssue(apperr.FromCode(apperr.CodeAccessDenied), reasonHidden)
		}
		return denyIssue(apperr.FromCode(apperr.CodeAccessDenied), reasonL2RequiresGrant)
	}

	// 3) 连接器在线（凭据活跃 + last_seen 在 60s 内）且具备可取数的 https 地址。
	conn, err := loadConnectorForFetch(ctx, s.pool, fp.Project.ConnectorID)
	if err != nil {
		s.logError("load connector for ticket issue failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if conn == nil || !connectors.Online(conn, now, s.offlineAfter()) || !fetchURLValid(conn.FetchURL) {
		return denyIssue(apperr.FromCode(apperr.CodeConnectorOffline), reasonConnectorOffline)
	}
	connectorURL := strings.TrimSpace(*conn.FetchURL)

	// 4) 生成 ticket 并落库（只存哈希）+ 审计。
	token, err := auth.GenerateToken(auth.TicketPrefix)
	if err != nil {
		s.logError("generate ticket token failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	ticketHash := auth.HashToken(token)
	expiresAt := now.Add(s.ticketTTL())

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.logError("begin ticket issue tx failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
INSERT INTO tickets (ticket_id, ticket_hash, user_id, connector_id, file_id, file_hash, action, created_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		uuid.New(), ticketHash, actor.UserID, conn.ConnectorID, fp.File.FileID, fp.File.ContentHash, ticketAction, now, expiresAt); err != nil {
		s.logError("insert ticket failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if s.audit != nil {
		if err := s.audit.WriteWith(ctx, tx, audit.Event{
			Actor:    userActor(actor),
			Action:   audit.ActionTicketIssue,
			Resource: res,
			Decision: model.DecisionAllow,
			Reason:   reasonOK,
		}); err != nil {
			s.logError("write ticket issue audit failed", err)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		s.logError("commit ticket issue failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}

	return &IssueResponse{
		SchemaVersion: "1",
		Ticket:        token,
		ConnectorURL:  connectorURL,
		ExpiresAt:     expiresAt,
		FileID:        fp.File.FileID,
		FileHash:      fp.File.ContentHash,
	}, nil
}
