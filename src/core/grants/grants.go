// Package grants 实现授权（view/fetch_raw/manage_grants）的创建、审批、拒绝、撤销、
// 列表与过期状态机（docs/current.md 第 8 节、docs/current.md 第 8 节）。
//
// 可见性、原文访问与资源管理权限一律复用 src/core/policy；本包只组合这些裁决实现
// 授权业务规则（受益人限制、批量同密级、fetch_raw 仅 L2、manage_grants 委派限制、
// 状态迁移与审计）。状态机与审计写入在同一事务内完成；拒绝类审计走 best-effort
// （失败重试并记录日志），不吞掉响应。
package grants

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/model"
	"github.com/original-coding/feedstock/src/core/store"
)

const (
	// schedulerActorID 是过期扫描（后台/惰性）写 grant.expire 审计时的 actor id。
	schedulerActorID = "scheduler"

	// maxPurposeRunes / maxReasonRunes 对应 OpenAPI purpose/reason 的 maxLength 1024。
	maxPurposeRunes = 1024
	maxReasonRunes  = 1024
)

// ResourceRef 是授权资源引用（API Grant.resources 项，spec ResourceRef）。
type ResourceRef struct {
	Type string    `json:"type"`
	ID   uuid.UUID `json:"id"`
}

// SubjectRef 是授权受益人引用（spec SubjectRef）。
type SubjectRef struct {
	Type string    `json:"type"`
	ID   uuid.UUID `json:"id"`
}

// Grant 是 API 响应中的授权视图（spec Grant；decided_at/decided_by 仅存在时返回）。
// 资源顺序保持创建时的 ordinal 顺序；resources 仅暴露 type/id（additionalProperties: false）。
type Grant struct {
	GrantID   uuid.UUID      `json:"grant_id"`
	Resources []ResourceRef  `json:"resources"`
	Subject   SubjectRef     `json:"subject"`
	Action    string         `json:"action"`
	State     string         `json:"state"`
	Purpose   string         `json:"purpose"`
	CreatedAt time.Time      `json:"created_at"`
	ExpiresAt *time.Time     `json:"expires_at,omitempty"`
	DecidedAt *time.Time     `json:"decided_at,omitempty"`
	DecidedBy *model.UserRef `json:"decided_by,omitempty"`
}

// CreateRequest 是创建授权/提交申请的输入（JSON 字段与 GrantCreateRequest 对齐）。
type CreateRequest struct {
	Resources     []ResourceRef `json:"resources"`
	Subject       SubjectRef    `json:"subject"`
	Action        string        `json:"action"`
	Purpose       string        `json:"purpose"`
	ExpiresInDays *int          `json:"expires_in_days"`
}

// ListFilter 是授权列表过滤条件（全部 AND；空值表示不过滤）。
type ListFilter struct {
	State        string
	ResourceType string
	ResourceID   *uuid.UUID
	SubjectType  string
	SubjectID    *uuid.UUID
	Action       string
}

// Service 提供授权业务操作。并发安全（底层为连接池）。
type Service struct {
	pool   *pgxpool.Pool
	clock  app.Clock
	cfg    *app.Config
	audit  *audit.Writer
	logger *slog.Logger
}

// NewService 构造授权服务；clock/cfg/audit/logger 为空时使用安全默认值。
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

func (s *Service) pendingTTL() time.Duration {
	if s.cfg != nil && s.cfg.GrantPendingTTL > 0 {
		return s.cfg.GrantPendingTTL
	}
	return app.DefaultGrantPendingTTL
}

func (s *Service) defaultDays() int {
	if s.cfg != nil && s.cfg.GrantDefaultDays >= 1 && s.cfg.GrantDefaultDays <= 3650 {
		return s.cfg.GrantDefaultDays
	}
	return app.DefaultGrantDefaultDays
}

// resolvedResource 是创建/审批/撤销时解析出的资源（带项目与文件上下文，供 policy 复用）。
type resolvedResource struct {
	Ref            ResourceRef
	Project        *model.Project
	File           *model.File // 仅文件级资源非 nil
	Classification string
	// ProjectMixedClassification 仅项目级资源使用：项目当前 present 文件集合含多种密级
	// （或与 project_max_classification 不一致），普通批量 view/fetch_raw 不得一笔覆盖。
	ProjectMixedClassification bool
}

// grantRecord 是服务内部加载的完整授权记录（含资源、审批人显示名与 owner 信息）。
type grantRecord struct {
	GrantID          uuid.UUID
	SubjectType      string
	SubjectID        uuid.UUID
	Action           string
	State            string
	Purpose          string
	CreatedBy        uuid.UUID
	RequestedDays    int
	PendingExpiresAt *time.Time
	ExpiresAt        *time.Time
	DecidedAt        *time.Time
	DecidedBy        *uuid.UUID
	DecidedByName    *string
	CreatedAt        time.Time
	UpdatedAt        time.Time
	Resources        []resolvedResource
}

// apiGrant 转换为 API 响应：pending 返回待审批到期时间；active 返回授权到期；
// 终态返回最后到期时间（expires_at 优先，回退 pending_expires_at）。
func (g *grantRecord) apiGrant() *Grant {
	out := &Grant{
		GrantID:   g.GrantID,
		Resources: make([]ResourceRef, 0, len(g.Resources)),
		Subject:   SubjectRef{Type: g.SubjectType, ID: g.SubjectID},
		Action:    g.Action,
		State:     g.State,
		Purpose:   g.Purpose,
		CreatedAt: g.CreatedAt.UTC(),
	}
	for _, r := range g.Resources {
		out.Resources = append(out.Resources, r.Ref)
	}
	var expires *time.Time
	switch g.State {
	case model.GrantStatePending:
		if g.PendingExpiresAt != nil {
			expires = g.PendingExpiresAt
		} else {
			expires = g.ExpiresAt
		}
	default:
		if g.ExpiresAt != nil {
			expires = g.ExpiresAt
		} else {
			expires = g.PendingExpiresAt
		}
	}
	if expires != nil {
		t := expires.UTC()
		out.ExpiresAt = &t
	}
	if g.DecidedAt != nil {
		t := g.DecidedAt.UTC()
		out.DecidedAt = &t
	}
	if g.DecidedBy != nil {
		ref := model.UserRef{UserID: *g.DecidedBy}
		if g.DecidedByName != nil {
			ref.DisplayName = *g.DecidedByName
		}
		out.DecidedBy = &ref
	}
	return out
}

// firstProjectID 返回首个资源所属项目（审计 project_id 用）。
func (g *grantRecord) firstProjectID() uuid.UUID {
	if len(g.Resources) == 0 {
		return uuid.Nil
	}
	return g.Resources[0].Project.ProjectID
}

// auditResource 构造授权审计资源定位。
func (g *grantRecord) auditResource() audit.Resource {
	res := audit.Resource{Type: "grant", ID: g.GrantID.String()}
	if pid := g.firstProjectID(); pid != uuid.Nil {
		res.ProjectID = pid.String()
	}
	return res
}

// actorOwnsAll 判断 actor 是否拥有授权全部资源所在项目。
func (g *grantRecord) actorOwnsAll(actor *model.User) bool {
	if actor == nil || len(g.Resources) == 0 {
		return false
	}
	for _, r := range g.Resources {
		if r.Project == nil || r.Project.OwnerID != actor.UserID {
			return false
		}
	}
	return true
}

// ---------------- 小工具 ----------------

func userActor(u *model.User) audit.Actor {
	if u == nil {
		return audit.Actor{Type: model.ActorTypeSystem, ID: "system"}
	}
	return audit.Actor{Type: model.ActorTypeUser, ID: u.UserID.String()}
}

func systemActor() audit.Actor {
	return audit.Actor{Type: model.ActorTypeSystem, ID: schedulerActorID}
}

// deny 写入 best-effort 拒绝审计（失败重试一次并记录日志，不改变响应）。
func (s *Service) deny(ctx context.Context, actor *model.User, action string, res audit.Resource, reason string) {
	if s.audit == nil {
		return
	}
	s.audit.WriteBestEffort(ctx, audit.Event{
		Actor:    userActor(actor),
		Action:   action,
		Resource: res,
		Decision: model.DecisionDeny,
		Reason:   reason,
	})
}

func (s *Service) logError(msg string, err error) {
	if s.logger != nil {
		s.logger.Error(msg, "error", err.Error())
	}
}

// ---------------- SQL 加载辅助 ----------------

const projectSelect = `
SELECT project_id, connector_id, project_name, owner_id, summary, tags,
       project_max_classification, discoverability, current_snapshot_hash, created_at, updated_at
FROM projects WHERE project_id = $1`

func loadProject(ctx context.Context, q store.DBTX, id uuid.UUID) (*model.Project, error) {
	var p model.Project
	err := q.QueryRow(ctx, projectSelect, id).Scan(
		&p.ProjectID, &p.ConnectorID, &p.ProjectName, &p.OwnerID, &p.Summary, &p.Tags,
		&p.ProjectMaxClassification, &p.Discoverability, &p.CurrentSnapshotHash, &p.CreatedAt, &p.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p.CreatedAt = p.CreatedAt.UTC()
	p.UpdatedAt = p.UpdatedAt.UTC()
	if p.Tags == nil {
		p.Tags = []string{}
	}
	return &p, nil
}

const fileSelect = `
SELECT file_id, project_id, path, summary, classification, discoverability, content_hash, present, created_at, updated_at
FROM files WHERE file_id = $1`

func loadFile(ctx context.Context, q store.DBTX, id uuid.UUID) (*model.File, error) {
	var f model.File
	err := q.QueryRow(ctx, fileSelect, id).Scan(
		&f.FileID, &f.ProjectID, &f.Path, &f.Summary, &f.Classification, &f.Discoverability,
		&f.ContentHash, &f.Present, &f.CreatedAt, &f.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	f.CreatedAt = f.CreatedAt.UTC()
	f.UpdatedAt = f.UpdatedAt.UTC()
	return &f, nil
}

func userExists(ctx context.Context, q store.DBTX, id uuid.UUID) (bool, error) {
	var one int
	err := q.QueryRow(ctx, `SELECT 1 FROM users WHERE user_id = $1`, id).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func groupExists(ctx context.Context, q store.DBTX, id uuid.UUID) (bool, error) {
	var one int
	err := q.QueryRow(ctx, `SELECT 1 FROM groups WHERE group_id = $1`, id).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func isGroupMember(ctx context.Context, q store.DBTX, groupID, userID uuid.UUID) (bool, error) {
	var one int
	err := q.QueryRow(ctx, `SELECT 1 FROM group_members WHERE group_id = $1 AND user_id = $2`, groupID, userID).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// loadGrant 按 ID 加载授权记录（含资源、项目/文件上下文与审批人显示名）。
// forUpdate=true 时对 grants 行加 FOR UPDATE 锁，用于审批/撤销/过期的串行化。
func (s *Service) loadGrant(ctx context.Context, q store.DBTX, grantID uuid.UUID, forUpdate bool) (*grantRecord, error) {
	query := `
SELECT g.grant_id, g.subject_type, g.subject_id, g.action, g.state, g.purpose, g.created_by,
       g.requested_days, g.pending_expires_at, g.expires_at, g.decided_at, g.decided_by,
       du.display_name, g.created_at, g.updated_at
FROM grants g
LEFT JOIN users du ON du.user_id = g.decided_by
WHERE g.grant_id = $1`
	if forUpdate {
		query += ` FOR UPDATE OF g`
	}
	g := &grantRecord{}
	var decidedByName *string
	err := q.QueryRow(ctx, query, grantID).Scan(
		&g.GrantID, &g.SubjectType, &g.SubjectID, &g.Action, &g.State, &g.Purpose, &g.CreatedBy,
		&g.RequestedDays, &g.PendingExpiresAt, &g.ExpiresAt, &g.DecidedAt, &g.DecidedBy,
		&decidedByName, &g.CreatedAt, &g.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	g.DecidedByName = decidedByName
	g.CreatedAt = g.CreatedAt.UTC()
	g.UpdatedAt = g.UpdatedAt.UTC()
	g.PendingExpiresAt = utcPtr(g.PendingExpiresAt)
	g.ExpiresAt = utcPtr(g.ExpiresAt)
	g.DecidedAt = utcPtr(g.DecidedAt)

	rows, err := q.Query(ctx, `
SELECT resource_type, resource_id, project_id, file_id, classification
FROM grant_resources
WHERE grant_id = $1
ORDER BY ordinal, resource_type, resource_id`, grantID)
	if err != nil {
		return nil, err
	}
	type rawResource struct {
		rt     string
		rid    uuid.UUID
		pid    uuid.UUID
		fileID *uuid.UUID
		cls    string
	}
	var raw []rawResource
	for rows.Next() {
		var r rawResource
		if err := rows.Scan(&r.rt, &r.rid, &r.pid, &r.fileID, &r.cls); err != nil {
			rows.Close()
			return nil, err
		}
		raw = append(raw, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	for _, rr := range raw {
		proj, err := loadProject(ctx, q, rr.pid)
		if err != nil {
			return nil, err
		}
		if proj == nil {
			// grant_resources.project_id 有 FK 约束，正常不会发生；保持健壮。
			proj = &model.Project{ProjectID: rr.pid}
		}
		r := resolvedResource{Ref: ResourceRef{Type: rr.rt, ID: rr.rid}, Project: proj, Classification: rr.cls}
		if rr.rt == model.ResourceTypeFile && rr.fileID != nil {
			f, err := loadFile(ctx, q, *rr.fileID)
			if err != nil {
				return nil, err
			}
			if f == nil {
				f = &model.File{FileID: *rr.fileID, ProjectID: rr.pid}
			}
			r.File = f
		}
		g.Resources = append(g.Resources, r)
	}
	return g, nil
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// auditReason 校验并规整审批/拒绝的可选 reason：不超过 1024 rune。
func auditReason(raw string) (string, *apperr.Error) {
	trimmed := strings.TrimSpace(raw)
	if utf8.RuneCountInString(trimmed) > maxReasonRunes {
		return "", apperr.Validation(apperr.FieldError{Field: "reason", Message: "must be at most 1024 characters"})
	}
	return trimmed, nil
}
