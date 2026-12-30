// Package connectors 实现连接器管理、凭据生命周期与心跳/在线状态（docs/current.md）。
//
// 凭据格式 fsc_ + 32B base64url，只存 SHA-256 哈希；明文仅在创建/重置响应中返回一次。
// online = 凭据未撤销（credential_hash 非空）且 last_seen_at 在 ConnectorOfflineAfter 内。
package connectors

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/auth"
	"github.com/original-coding/feedstock/src/core/model"
)

// Service 提供连接器管理操作；创建/重置/撤销凭据写审计；心跳不审计。
type Service struct {
	pool   *pgxpool.Pool
	clock  app.Clock
	cfg    *app.Config
	audit  *audit.Writer
	logger *slog.Logger
	certs  *certificateManager
}

// NewService 构造连接器服务。
func NewService(pool *pgxpool.Pool, clock app.Clock, cfg *app.Config, auditWriter *audit.Writer, logger *slog.Logger) *Service {
	if clock == nil {
		clock = app.NewClock(0)
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(discard{}, &slog.HandlerOptions{Level: slog.LevelError}))
	}
	return &Service{pool: pool, clock: clock, cfg: cfg, audit: auditWriter, logger: logger, certs: newCertificateManager(cfg, logger)}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

func actorRef(actor *model.User) audit.Actor {
	if actor == nil {
		return audit.Actor{Type: model.ActorTypeSystem, ID: "system"}
	}
	return audit.Actor{Type: model.ActorTypeUser, ID: actor.UserID.String()}
}

// online 判断连接器是否在线：凭据活跃（credential_hash 非空）且
// last_seen_at >= now - offlineAfter（含边界）。
func online(c *model.Connector, now time.Time, offlineAfter time.Duration) bool {
	if c == nil || c.CredentialHash == nil || *c.CredentialHash == "" || c.LastSeenAt == nil || c.LastSeenAt.IsZero() {
		return false
	}
	return !c.LastSeenAt.Add(offlineAfter).Before(now)
}

// Online 判断连接器在给定时刻是否在线（供目录、检索、接入、授权与取数复用；now 用 s.deps.Clock.Now()）。
func Online(c *model.Connector, now time.Time, offlineAfter time.Duration) bool {
	return online(c, now, offlineAfter)
}

const connectorSelect = `
SELECT c.connector_id, c.owner_id, u.display_name, c.name, c.credential_hash, c.credential_created_at,
       c.last_seen_at, c.fetch_url, c.software_version, c.disk_capacity_bytes, c.disk_used_bytes,
       c.created_at, c.updated_at
FROM connectors c JOIN users u ON u.user_id = c.owner_id`

func scanConnector(row pgx.Row, now time.Time, offlineAfter time.Duration) (*model.Connector, error) {
	var c model.Connector
	if err := row.Scan(&c.ConnectorID, &c.OwnerID, &c.Owner.DisplayName, &c.Name, &c.CredentialHash, &c.CredentialCreatedAt,
		&c.LastSeenAt, &c.FetchURL, &c.SoftwareVersion, &c.DiskCapacityBytes, &c.DiskUsedBytes, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return nil, err
	}
	c.Owner.UserID = c.OwnerID
	c.CreatedAt = c.CreatedAt.UTC()
	c.UpdatedAt = c.UpdatedAt.UTC()
	if c.LastSeenAt != nil {
		t := c.LastSeenAt.UTC()
		c.LastSeenAt = &t
	}
	if c.CredentialCreatedAt != nil {
		t := c.CredentialCreatedAt.UTC()
		c.CredentialCreatedAt = &t
	}
	c.Online = online(&c, now, offlineAfter)
	return &c, nil
}

func (s *Service) offlineAfter() time.Duration {
	if s.cfg != nil && s.cfg.ConnectorOfflineAfter > 0 {
		return s.cfg.ConnectorOfflineAfter
	}
	return app.DefaultConnectorOfflineAfter
}

// scan 用当前时钟计算 online。
func (s *Service) scan(row pgx.Row) (*model.Connector, error) {
	return scanConnector(row, s.clock.Now(), s.offlineAfter())
}

// IsOnline 使用服务时钟判断在线状态。
func (s *Service) IsOnline(c *model.Connector) bool {
	return online(c, s.clock.Now(), s.offlineAfter())
}

// getInternal 读取连接器（不做权限判断）；未命中返回 nil。
func (s *Service) getInternal(ctx context.Context, id uuid.UUID) (*model.Connector, error) {
	c, err := s.scan(s.pool.QueryRow(ctx, connectorSelect+` WHERE c.connector_id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

// List 返回连接器列表：普通用户仅自己的；admin 返回全部。
func (s *Service) List(ctx context.Context, actor *model.User) ([]model.Connector, error) {
	now := s.clock.Now()
	offlineAfter := s.offlineAfter()
	var (
		rows pgx.Rows
		err  error
	)
	if actor != nil && actor.IsAdmin {
		rows, err = s.pool.Query(ctx, connectorSelect+` ORDER BY c.created_at ASC, c.connector_id ASC`)
	} else {
		uid := uuid.Nil
		if actor != nil {
			uid = actor.UserID
		}
		rows, err = s.pool.Query(ctx, connectorSelect+` WHERE c.owner_id = $1 ORDER BY c.created_at ASC, c.connector_id ASC`, uid)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Connector{}
	for rows.Next() {
		c, err := scanConnector(rows, now, offlineAfter)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// Get 返回连接器详情：仅 owner 或 admin；其他人按不可见处理 → 404 resource.not_found。
func (s *Service) Get(ctx context.Context, actor *model.User, id uuid.UUID) (*model.Connector, *apperr.Error) {
	c, err := s.getInternal(ctx, id)
	if err != nil {
		s.logger.Error("get connector failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if c == nil || actor == nil || (!actor.IsAdmin && c.OwnerID != actor.UserID) {
		return nil, apperr.FromCode(apperr.CodeResourceNotFound)
	}
	return c, nil
}

// ValidateConnectorName 校验并规整可选连接器名称：去首尾空白后 1..128 个字符，
// 且不得包含控制字符。返回规整后的名称；非法输入返回 422 validation.failed（field=name）。
func ValidateConnectorName(name string) (string, *apperr.Error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || utf8.RuneCountInString(trimmed) > 128 {
		return "", apperr.Validation(apperr.FieldError{Field: "name", Message: "must be 1..128 characters and must not contain control characters"})
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) {
			return "", apperr.Validation(apperr.FieldError{Field: "name", Message: "must be 1..128 characters and must not contain control characters"})
		}
	}
	return trimmed, nil
}

// Create 为当前用户创建连接器并签发凭据（只返回一次）。name 可选：nil 表示未命名；
// 提供时按 ValidateConnectorName 校验并规整后保存。写 connector.create 审计。
func (s *Service) Create(ctx context.Context, actor *model.User, name *string) (*model.Connector, string, *apperr.Error) {
	var normalizedName *string
	if name != nil {
		trimmed, aerr := ValidateConnectorName(*name)
		if aerr != nil {
			return nil, "", aerr
		}
		normalizedName = &trimmed
	}
	credential, err := auth.GenerateToken(auth.ConnectorPrefix)
	if err != nil {
		s.logger.Error("generate connector credential failed", "error", err.Error())
		return nil, "", apperr.FromCode(apperr.CodeInternalError)
	}
	hash := auth.HashToken(credential)
	now := app.NowUTC(s.clock)
	id := uuid.New()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.logger.Error("begin create connector tx failed", "error", err.Error())
		return nil, "", apperr.FromCode(apperr.CodeInternalError)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
INSERT INTO connectors (connector_id, owner_id, name, credential_hash, credential_created_at, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $5, $5)`, id, actor.UserID, normalizedName, hash, now); err != nil {
		s.logger.Error("insert connector failed", "error", err.Error())
		return nil, "", apperr.FromCode(apperr.CodeInternalError)
	}
	if err := s.audit.WriteWith(ctx, tx, audit.Event{
		Actor:    actorRef(actor),
		Action:   audit.ActionConnectorCreate,
		Resource: audit.Resource{Type: "connector", ID: id.String()},
		Decision: model.DecisionRecorded,
	}); err != nil {
		return nil, "", apperr.FromCode(apperr.CodeInternalError)
	}
	if err := tx.Commit(ctx); err != nil {
		s.logger.Error("commit create connector failed", "error", err.Error())
		return nil, "", apperr.FromCode(apperr.CodeInternalError)
	}
	c, aerr := s.Get(ctx, actor, id)
	if aerr != nil {
		return nil, "", aerr
	}
	return c, credential, nil
}

// ResetCredential 重置连接器凭据（owner 或 admin）；旧凭据立即失效；返回新凭据一次。
// last_seen_at 保留，因此最近有心跳的连接器仍显示 online 直到超时（docs/current.md）。
// 写 connector.credential_reset 审计。
func (s *Service) ResetCredential(ctx context.Context, actor *model.User, id uuid.UUID) (string, *apperr.Error) {
	c, aerr := s.Get(ctx, actor, id)
	if aerr != nil {
		return "", aerr
	}
	credential, err := auth.GenerateToken(auth.ConnectorPrefix)
	if err != nil {
		s.logger.Error("generate connector credential failed", "error", err.Error())
		return "", apperr.FromCode(apperr.CodeInternalError)
	}
	now := app.NowUTC(s.clock)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.logger.Error("begin reset credential tx failed", "error", err.Error())
		return "", apperr.FromCode(apperr.CodeInternalError)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
UPDATE connectors SET credential_hash = $2, credential_created_at = $3, updated_at = $3 WHERE connector_id = $1`,
		c.ConnectorID, auth.HashToken(credential), now); err != nil {
		s.logger.Error("reset connector credential failed", "error", err.Error())
		return "", apperr.FromCode(apperr.CodeInternalError)
	}
	if err := s.audit.WriteWith(ctx, tx, audit.Event{
		Actor:    actorRef(actor),
		Action:   audit.ActionConnectorCredReset,
		Resource: audit.Resource{Type: "connector", ID: c.ConnectorID.String()},
		Decision: model.DecisionRecorded,
	}); err != nil {
		return "", apperr.FromCode(apperr.CodeInternalError)
	}
	if err := tx.Commit(ctx); err != nil {
		s.logger.Error("commit reset credential failed", "error", err.Error())
		return "", apperr.FromCode(apperr.CodeInternalError)
	}
	return credential, nil
}

// RevokeCredential 撤销连接器凭据（owner 或 admin）；撤销后 online=false，心跳/接入/核销
// 均失败。已撤销时幂等成功（不重复写审计）。写 connector.credential_revoke 审计。
func (s *Service) RevokeCredential(ctx context.Context, actor *model.User, id uuid.UUID) *apperr.Error {
	c, aerr := s.Get(ctx, actor, id)
	if aerr != nil {
		return aerr
	}
	if c.CredentialHash == nil || *c.CredentialHash == "" {
		return nil
	}
	now := app.NowUTC(s.clock)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.logger.Error("begin revoke credential tx failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `
UPDATE connectors SET credential_hash = NULL, credential_created_at = NULL, updated_at = $2
WHERE connector_id = $1 AND credential_hash IS NOT NULL`, c.ConnectorID, now)
	if err != nil {
		s.logger.Error("revoke connector credential failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	if tag.RowsAffected() > 0 {
		if err := s.audit.WriteWith(ctx, tx, audit.Event{
			Actor:    actorRef(actor),
			Action:   audit.ActionConnectorCredRevoke,
			Resource: audit.Resource{Type: "connector", ID: c.ConnectorID.String()},
			Decision: model.DecisionRecorded,
		}); err != nil {
			return apperr.FromCode(apperr.CodeInternalError)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		s.logger.Error("commit revoke credential failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	return nil
}

// AuthenticateCredential 校验 X-Feedstock-Connector-Token 凭据；无效/缺失/已撤销 →
// 401 connector.credential_invalid。仅用于连接器协议端点，不能用于用户 API。
func (s *Service) AuthenticateCredential(ctx context.Context, raw string) (*model.Connector, *apperr.Error) {
	if raw == "" {
		return nil, apperr.FromCode(apperr.CodeConnectorCredentialInvalid)
	}
	c, err := s.getInternalByCredentialHash(ctx, auth.HashToken(raw))
	if err != nil {
		s.logger.Error("connector credential lookup failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if c == nil {
		return nil, apperr.FromCode(apperr.CodeConnectorCredentialInvalid)
	}
	return c, nil
}

func (s *Service) getInternalByCredentialHash(ctx context.Context, hash string) (*model.Connector, error) {
	// 注意：不能复用 getInternal 的 select（按 connector_id）；这里按 credential_hash 查。
	row := s.pool.QueryRow(ctx, connectorSelect+` WHERE c.credential_hash = $1`, hash)
	c, err := s.scan(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

// HeartbeatInput 是心跳请求的语义字段（schema_version 由 HTTP 层校验）。
type HeartbeatInput struct {
	FetchURL          string
	SoftwareVersion   string
	DiskCapacityBytes *int64
	DiskUsedBytes     *int64
}

// ValidateHeartbeat 校验心跳字段（docs/current.md / spec heartbeat.json）：
// fetch_url 必须 https 且 ≤2048；software_version 1..128；磁盘值非负且必填。
func ValidateHeartbeat(in HeartbeatInput) *apperr.Error {
	var fields []apperr.FieldError
	u := strings.TrimSpace(in.FetchURL)
	if u == "" {
		fields = append(fields, apperr.FieldError{Field: "fetch_url", Message: "is required"})
	} else if len(in.FetchURL) > 2048 {
		fields = append(fields, apperr.FieldError{Field: "fetch_url", Message: "must be at most 2048 characters"})
	} else if parsed, err := url.Parse(in.FetchURL); err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		fields = append(fields, apperr.FieldError{Field: "fetch_url", Message: "must be an https URL"})
	}
	sv := in.SoftwareVersion
	if sv == "" {
		fields = append(fields, apperr.FieldError{Field: "software_version", Message: "is required"})
	} else if utf8.RuneCountInString(sv) > 128 {
		fields = append(fields, apperr.FieldError{Field: "software_version", Message: "must be at most 128 characters"})
	}
	if in.DiskCapacityBytes == nil {
		fields = append(fields, apperr.FieldError{Field: "disk_capacity_bytes", Message: "is required"})
	} else if *in.DiskCapacityBytes < 0 {
		fields = append(fields, apperr.FieldError{Field: "disk_capacity_bytes", Message: "must be at least 0"})
	}
	if in.DiskUsedBytes == nil {
		fields = append(fields, apperr.FieldError{Field: "disk_used_bytes", Message: "is required"})
	} else if *in.DiskUsedBytes < 0 {
		fields = append(fields, apperr.FieldError{Field: "disk_used_bytes", Message: "must be at least 0"})
	}
	if len(fields) > 0 {
		return apperr.Validation(fields...)
	}
	return nil
}

// Heartbeat 记录连接器心跳：更新 last_seen_at、fetch_url、software_version、disk_*。
// 不写审计；调用方必须已通过 AuthenticateCredential 确定连接器身份。
func (s *Service) Heartbeat(ctx context.Context, connectorID uuid.UUID, in HeartbeatInput) *apperr.Error {
	if aerr := ValidateHeartbeat(in); aerr != nil {
		return aerr
	}
	now := app.NowUTC(s.clock)
	_, err := s.pool.Exec(ctx, `
UPDATE connectors
SET last_seen_at = $2, fetch_url = $3, software_version = $4,
    disk_capacity_bytes = $5, disk_used_bytes = $6, updated_at = $2
WHERE connector_id = $1`, connectorID, now, in.FetchURL, in.SoftwareVersion, *in.DiskCapacityBytes, *in.DiskUsedBytes)
	if err != nil {
		s.logger.Error("heartbeat update failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	return nil
}
