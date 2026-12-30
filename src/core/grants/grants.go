// Package grants 实现授权（view/fetch_raw/manage_grants）的创建、审批、拒绝、撤销、
// 列表与过期状态机（docs/current.md 第 8 节）。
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
	"github.com/original-coding/feedstock/src/core/policy"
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

// SubjectRef 是授权受益人引用（spec SubjectRef；仅用于创建请求）。
type SubjectRef struct {
	Type string    `json:"type"`
	ID   uuid.UUID `json:"id"`
}

// GrantResource 是授权响应中的资源视图（spec GrantResource）：type/id 必填；
// project_id/project_name/file_path/classification/owner 仅在调用方按当前策略可查看
// 该资源时返回，不可见/hidden/已删除/已移出快照的资源只保留 type/id。
type GrantResource struct {
	Type           string         `json:"type"`
	ID             uuid.UUID      `json:"id"`
	ProjectID      *uuid.UUID     `json:"project_id,omitempty"`
	ProjectName    *string        `json:"project_name,omitempty"`
	FilePath       *string        `json:"file_path,omitempty"`
	Classification *string        `json:"classification,omitempty"`
	Owner          *model.UserRef `json:"owner,omitempty"`
}

// GrantSubject 是授权响应中的受益人视图（spec GrantSubject）：display_name/username
// 查询时按当前记录解析（user.display_name 或 group.name；username 仅 user）。
type GrantSubject struct {
	Type        string    `json:"type"`
	ID          uuid.UUID `json:"id"`
	DisplayName *string   `json:"display_name,omitempty"`
	Username    *string   `json:"username,omitempty"`
}

// Grant 是 API 响应中的授权视图（spec Grant；decided_at/decided_by/created_by 仅存在时返回）。
// 资源顺序保持创建时的 ordinal 顺序；名称按当前记录解析，不存快照、不用于授权裁决。
type Grant struct {
	GrantID       uuid.UUID       `json:"grant_id"`
	Resources     []GrantResource `json:"resources"`
	Subject       GrantSubject    `json:"subject"`
	Action        string          `json:"action"`
	State         string          `json:"state"`
	Purpose       string          `json:"purpose"`
	CreatedAt     time.Time       `json:"created_at"`
	ExpiresAt     *time.Time      `json:"expires_at,omitempty"`
	DecidedAt     *time.Time      `json:"decided_at,omitempty"`
	DecidedBy     *model.UserRef  `json:"decided_by,omitempty"`
	CreatedBy     *model.UserRef  `json:"created_by,omitempty"`
	RequestedDays *int            `json:"requested_days,omitempty"`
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
	Ref              ResourceRef
	Project          *model.Project
	File             *model.File // 仅文件级资源非 nil
	Classification   string
	OwnerDisplayName string // 项目所有者当前显示名（响应视图 owner 用）
	// ProjectMixedClassification 仅项目级资源使用：项目当前 present 文件集合含多种密级
	// （或与 project_max_classification 不一致），普通批量 view/fetch_raw 不得一笔覆盖。
	ProjectMixedClassification bool
}

// grantRecord 是服务内部加载的完整授权记录（含资源、受益人/创建者/审批人显示名与 owner 信息）。
type grantRecord struct {
	GrantID            uuid.UUID
	SubjectType        string
	SubjectID          uuid.UUID
	Action             string
	State              string
	Purpose            string
	CreatedBy          uuid.UUID
	RequestedDays      int
	PendingExpiresAt   *time.Time
	ExpiresAt          *time.Time
	DecidedAt          *time.Time
	DecidedBy          *uuid.UUID
	DecidedByName      *string
	CreatedByName      *string
	SubjectDisplayName *string
	SubjectUsername    *string
	CreatedAt          time.Time
	UpdatedAt          time.Time
	Resources          []resolvedResource
}

// grantResourceView 构造资源响应视图：仅当调用方按当前策略可查看该资源时返回
// project_id/project_name/file_path/classification/owner；不可见、hidden、已删除或
// 已移出当前快照的资源只保留 type/id，避免借授权响应探测隐藏资源。
func grantResourceView(r resolvedResource, actor *model.User, ug *policy.UserGrants) GrantResource {
	out := GrantResource{Type: r.Ref.Type, ID: r.Ref.ID}
	switch r.Ref.Type {
	case model.ResourceTypeProject:
		if r.Project == nil || r.Project.ProjectName == "" || !policy.CanSeeProject(actor, r.Project, ug) {
			return out
		}
	case model.ResourceTypeFile:
		if r.Project == nil || r.File == nil || r.Project.ProjectName == "" || !policy.CanSeeFile(actor, r.Project, r.File, ug) {
			return out
		}
	default:
		return out
	}
	pid := r.Project.ProjectID
	projectName := r.Project.ProjectName
	out.ProjectID = &pid
	out.ProjectName = &projectName
	if r.Ref.Type == model.ResourceTypeFile && r.File != nil && r.File.Path != "" {
		filePath := r.File.Path
		out.FilePath = &filePath
	}
	if r.Classification != "" {
		cls := r.Classification
		out.Classification = &cls
	}
	if r.Project.OwnerID != uuid.Nil && r.OwnerDisplayName != "" {
		out.Owner = &model.UserRef{UserID: r.Project.OwnerID, DisplayName: r.OwnerDisplayName}
	}
	return out
}

// apiGrant 转换为 API 响应：pending 返回待审批到期时间；active 返回授权到期；
// 终态返回最后到期时间（expires_at 优先，回退 pending_expires_at）。资源/受益人名称
// 按当前记录解析；可见性以调用方当前授权（ug）与 policy 判定。
func (g *grantRecord) apiGrant(actor *model.User, ug *policy.UserGrants) *Grant {
	out := &Grant{
		GrantID:   g.GrantID,
		Resources: make([]GrantResource, 0, len(g.Resources)),
		Subject:   GrantSubject{Type: g.SubjectType, ID: g.SubjectID},
		Action:    g.Action,
		State:     g.State,
		Purpose:   g.Purpose,
		CreatedAt: g.CreatedAt.UTC(),
	}
	for _, r := range g.Resources {
		out.Resources = append(out.Resources, grantResourceView(r, actor, ug))
	}
	if g.SubjectDisplayName != nil && *g.SubjectDisplayName != "" {
		name := *g.SubjectDisplayName
		out.Subject.DisplayName = &name
	}
	if g.SubjectUsername != nil && *g.SubjectUsername != "" {
		username := *g.SubjectUsername
		out.Subject.Username = &username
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
	if g.CreatedByName != nil && *g.CreatedByName != "" {
		out.CreatedBy = &model.UserRef{UserID: g.CreatedBy, DisplayName: *g.CreatedByName}
	}
	if g.RequestedDays >= 1 && g.RequestedDays <= 3650 {
		days := g.RequestedDays
		out.RequestedDays = &days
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

// grantRecordSelect 加载授权主记录并补充审批人/创建者/受益人的当前显示信息
// （查询时按当前记录解析，不存快照；列表与单条加载共用）。
const grantRecordSelect = `
SELECT g.grant_id, g.subject_type, g.subject_id, g.action, g.state, g.purpose, g.created_by,
       g.requested_days, g.pending_expires_at, g.expires_at, g.decided_at, g.decided_by,
       du.display_name, g.created_at, g.updated_at,
       cu.display_name,
       su.display_name, su.username,
       sg.name
FROM grants g
LEFT JOIN users du ON du.user_id = g.decided_by
LEFT JOIN users cu ON cu.user_id = g.created_by
LEFT JOIN users su ON g.subject_type = 'user' AND su.user_id = g.subject_id
LEFT JOIN groups sg ON g.subject_type = 'group' AND sg.group_id = g.subject_id`

// scanGrantRecord 扫描 grantRecordSelect 的列并归一化时间与受益人显示名。
func scanGrantRecord(row pgx.Row) (*grantRecord, error) {
	g := &grantRecord{}
	var decidedByName, createdByName, subjectDisplayName, subjectUsername, subjectGroupName *string
	if err := row.Scan(
		&g.GrantID, &g.SubjectType, &g.SubjectID, &g.Action, &g.State, &g.Purpose, &g.CreatedBy,
		&g.RequestedDays, &g.PendingExpiresAt, &g.ExpiresAt, &g.DecidedAt, &g.DecidedBy,
		&decidedByName, &g.CreatedAt, &g.UpdatedAt,
		&createdByName,
		&subjectDisplayName, &subjectUsername,
		&subjectGroupName,
	); err != nil {
		return nil, err
	}
	g.DecidedByName = decidedByName
	g.CreatedByName = createdByName
	if g.SubjectType == model.SubjectTypeGroup {
		g.SubjectDisplayName = subjectGroupName
		g.SubjectUsername = nil
	} else {
		g.SubjectDisplayName = subjectDisplayName
		g.SubjectUsername = subjectUsername
	}
	g.CreatedAt = g.CreatedAt.UTC()
	g.UpdatedAt = g.UpdatedAt.UTC()
	g.PendingExpiresAt = utcPtr(g.PendingExpiresAt)
	g.ExpiresAt = utcPtr(g.ExpiresAt)
	g.DecidedAt = utcPtr(g.DecidedAt)
	return g, nil
}

// grantResourcesSelect 批量加载授权资源及其项目/文件上下文与项目 owner 显示名。
// LEFT JOIN 保证已删除/缺失记录仍返回资源 type/id（名称在响应视图中按可见性省略）。
const grantResourcesSelect = `
SELECT gr.grant_id, gr.resource_type, gr.resource_id, gr.project_id, gr.file_id, gr.classification,
       p.project_id, p.connector_id, p.project_name, p.owner_id, pu.display_name, p.discoverability,
       f.file_id, f.project_id, f.path, f.discoverability, f.present
FROM grant_resources gr
LEFT JOIN projects p ON p.project_id = gr.project_id
LEFT JOIN users pu ON pu.user_id = p.owner_id
LEFT JOIN files f ON f.file_id = gr.file_id
WHERE gr.grant_id = ANY($1::uuid[])
ORDER BY gr.grant_id, gr.ordinal, gr.resource_type, gr.resource_id`

// loadGrantResources 按授权 ID 批量加载资源（避免逐条 N+1）；返回按授权分组的资源列表，
// 组内保持 ordinal 顺序。
func loadGrantResources(ctx context.Context, q store.DBTX, grantIDs []uuid.UUID) (map[uuid.UUID][]resolvedResource, error) {
	out := make(map[uuid.UUID][]resolvedResource, len(grantIDs))
	if len(grantIDs) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, grantResourcesSelect, grantIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			grantID    uuid.UUID
			rt         string
			rid        uuid.UUID
			pid        uuid.UUID
			fileID     *uuid.UUID
			cls        string
			pID        *uuid.UUID
			pConn      *uuid.UUID
			pName      *string
			pOwner     *uuid.UUID
			pOwnerName *string
			pDisc      *string
			fID        *uuid.UUID
			fProject   *uuid.UUID
			fPath      *string
			fDisc      *string
			fPresent   *bool
		)
		if err := rows.Scan(&grantID, &rt, &rid, &pid, &fileID, &cls,
			&pID, &pConn, &pName, &pOwner, &pOwnerName, &pDisc,
			&fID, &fProject, &fPath, &fDisc, &fPresent); err != nil {
			return nil, err
		}
		r := resolvedResource{Ref: ResourceRef{Type: rt, ID: rid}, Classification: cls}
		if pID != nil && pConn != nil && pName != nil && pOwner != nil && pDisc != nil {
			r.Project = &model.Project{
				ProjectID: *pID, ConnectorID: *pConn, ProjectName: *pName, OwnerID: *pOwner, Discoverability: *pDisc,
			}
			if pOwnerName != nil {
				r.OwnerDisplayName = *pOwnerName
			}
		} else {
			// grant_resources.project_id 有 FK 约束，正常不会发生；保持健壮（无名称可解析）。
			r.Project = &model.Project{ProjectID: pid}
		}
		if rt == model.ResourceTypeFile && fileID != nil {
			if fID != nil && fProject != nil && fPath != nil && fDisc != nil && fPresent != nil {
				r.File = &model.File{
					FileID: *fID, ProjectID: *fProject, Path: *fPath, Discoverability: *fDisc, Present: *fPresent,
				}
			} else {
				r.File = &model.File{FileID: *fileID, ProjectID: pid}
			}
		}
		out[grantID] = append(out[grantID], r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// loadGrant 按 ID 加载授权记录（含资源、项目/文件上下文与受益人/创建者/审批人显示名）。
// forUpdate=true 时对 grants 行加 FOR UPDATE 锁，用于审批/撤销/过期的串行化。
func (s *Service) loadGrant(ctx context.Context, q store.DBTX, grantID uuid.UUID, forUpdate bool) (*grantRecord, error) {
	query := grantRecordSelect + ` WHERE g.grant_id = $1`
	if forUpdate {
		query += ` FOR UPDATE OF g`
	}
	g, err := scanGrantRecord(q.QueryRow(ctx, query, grantID))
	if err != nil {
		return nil, err
	}
	resources, err := loadGrantResources(ctx, q, []uuid.UUID{grantID})
	if err != nil {
		return nil, err
	}
	g.Resources = resources[grantID]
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
