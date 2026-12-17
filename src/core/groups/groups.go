// Package groups 实现用户组业务规则（docs/current.md）：admin 创建/修改组与 owner；
// admin 或组 owner 管理成员；组 owner 不自动成为成员、不自动获得资源访问权；
// 组授权按当前成员关系动态生效（由 policy 包评估）。
package groups

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/model"
)

// Service 提供用户组管理操作；写操作自行写审计（与业务写入同事务）。
type Service struct {
	pool   *pgxpool.Pool
	clock  app.Clock
	audit  *audit.Writer
	logger *slog.Logger
}

// NewService 构造用户组服务。
func NewService(pool *pgxpool.Pool, clock app.Clock, auditWriter *audit.Writer, logger *slog.Logger) *Service {
	if clock == nil {
		clock = app.NewClock(0)
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(discard{}, &slog.HandlerOptions{Level: slog.LevelError}))
	}
	return &Service{pool: pool, clock: clock, audit: auditWriter, logger: logger}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

func actorRef(actor *model.User) audit.Actor {
	if actor == nil {
		return audit.Actor{Type: model.ActorTypeSystem, ID: "system"}
	}
	return audit.Actor{Type: model.ActorTypeUser, ID: actor.UserID.String()}
}

const groupSelect = `
SELECT g.group_id, g.name, g.owner_id, u.display_name, g.created_at
FROM groups g JOIN users u ON u.user_id = g.owner_id`

func scanGroup(row pgx.Row) (*model.Group, error) {
	var g model.Group
	if err := row.Scan(&g.GroupID, &g.Name, &g.OwnerID, &g.Owner.DisplayName, &g.CreatedAt); err != nil {
		return nil, err
	}
	g.Owner.UserID = g.OwnerID
	g.CreatedAt = g.CreatedAt.UTC()
	return &g, nil
}

func validateName(name string) []apperr.FieldError {
	if strings.TrimSpace(name) == "" {
		return []apperr.FieldError{{Field: "name", Message: "must not be empty"}}
	}
	if utf8.RuneCountInString(name) > 128 {
		return []apperr.FieldError{{Field: "name", Message: "must be at most 128 characters"}}
	}
	return nil
}

// Get 返回单个用户组；不存在 → 404 resource.not_found。任意登录用户可读。
func (s *Service) Get(ctx context.Context, id uuid.UUID) (*model.Group, *apperr.Error) {
	g, err := scanGroup(s.pool.QueryRow(ctx, groupSelect+` WHERE g.group_id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.FromCode(apperr.CodeResourceNotFound)
	}
	if err != nil {
		s.logger.Error("get group failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	return g, nil
}

// List 返回全部用户组（任意登录用户可见）。
func (s *Service) List(ctx context.Context) ([]model.Group, error) {
	rows, err := s.pool.Query(ctx, groupSelect+` ORDER BY g.created_at ASC, g.group_id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Group{}
	for rows.Next() {
		g, err := scanGroup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *g)
	}
	return out, rows.Err()
}

func (s *Service) userExists(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id uuid.UUID) (bool, error) {
	var one int
	err := q.QueryRow(ctx, `SELECT 1 FROM users WHERE user_id = $1`, id).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// Create（仅 admin）创建用户组并指定 owner；写 group.create 审计。
func (s *Service) Create(ctx context.Context, actor *model.User, name string, ownerID uuid.UUID) (*model.Group, *apperr.Error) {
	if actor == nil || !actor.IsAdmin {
		return nil, apperr.FromCode(apperr.CodeAuthForbidden)
	}
	var fields []apperr.FieldError
	fields = append(fields, validateName(name)...)
	if ownerID == uuid.Nil {
		fields = append(fields, apperr.FieldError{Field: "owner_id", Message: "is required"})
	}
	if len(fields) > 0 {
		return nil, apperr.Validation(fields...)
	}
	ok, err := s.userExists(ctx, s.pool, ownerID)
	if err != nil {
		s.logger.Error("group owner lookup failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if !ok {
		return nil, apperr.Validation(apperr.FieldError{Field: "owner_id", Message: "user not found"})
	}
	now := app.NowUTC(s.clock)
	g := &model.Group{GroupID: uuid.New(), Name: name, OwnerID: ownerID, CreatedAt: now, UpdatedAt: now}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.logger.Error("begin create group tx failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `INSERT INTO groups (group_id, name, owner_id, created_at, updated_at) VALUES ($1, $2, $3, $4, $4)`,
		g.GroupID, g.Name, g.OwnerID, now); err != nil {
		s.logger.Error("insert group failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if err := s.audit.WriteWith(ctx, tx, audit.Event{
		Actor:    actorRef(actor),
		Action:   audit.ActionGroupCreate,
		Resource: audit.Resource{Type: "group", ID: g.GroupID.String()},
		Decision: model.DecisionRecorded,
	}); err != nil {
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if err := tx.Commit(ctx); err != nil {
		s.logger.Error("commit create group failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	created, aerr := s.Get(ctx, g.GroupID)
	if aerr != nil {
		return nil, aerr
	}
	return created, nil
}

// Update（仅 admin）修改组名称和/或 owner；写 group.update 审计。
func (s *Service) Update(ctx context.Context, actor *model.User, groupID uuid.UUID, name *string, ownerID *uuid.UUID) (*model.Group, *apperr.Error) {
	if actor == nil || !actor.IsAdmin {
		return nil, apperr.FromCode(apperr.CodeAuthForbidden)
	}
	if name == nil && ownerID == nil {
		return nil, apperr.Validation(apperr.FieldError{Field: "body", Message: "at least one of name or owner_id is required"})
	}
	var fields []apperr.FieldError
	if name != nil {
		fields = append(fields, validateName(*name)...)
	}
	if len(fields) > 0 {
		return nil, apperr.Validation(fields...)
	}
	existing, aerr := s.Get(ctx, groupID)
	if aerr != nil {
		return nil, aerr
	}
	newName := existing.Name
	newOwner := existing.OwnerID
	if name != nil {
		newName = *name
	}
	if ownerID != nil {
		if *ownerID == uuid.Nil {
			return nil, apperr.Validation(apperr.FieldError{Field: "owner_id", Message: "is required"})
		}
		ok, err := s.userExists(ctx, s.pool, *ownerID)
		if err != nil {
			s.logger.Error("group owner lookup failed", "error", err.Error())
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		if !ok {
			return nil, apperr.Validation(apperr.FieldError{Field: "owner_id", Message: "user not found"})
		}
		newOwner = *ownerID
	}
	now := app.NowUTC(s.clock)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.logger.Error("begin update group tx failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE groups SET name = $2, owner_id = $3, updated_at = $4 WHERE group_id = $1`,
		groupID, newName, newOwner, now); err != nil {
		s.logger.Error("update group failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if err := s.audit.WriteWith(ctx, tx, audit.Event{
		Actor:    actorRef(actor),
		Action:   audit.ActionGroupUpdate,
		Resource: audit.Resource{Type: "group", ID: groupID.String()},
		Decision: model.DecisionRecorded,
	}); err != nil {
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if err := tx.Commit(ctx); err != nil {
		s.logger.Error("commit update group failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	updated, aerr := s.Get(ctx, groupID)
	if aerr != nil {
		return nil, aerr
	}
	return updated, nil
}

// canManageMembers 判断 actor 是否可管理该组成员：admin 或组 owner。
func canManageMembers(actor *model.User, g *model.Group) bool {
	if actor == nil || g == nil {
		return false
	}
	return actor.IsAdmin || actor.UserID == g.OwnerID
}

// ListMembers 返回组成员（admin 或组 owner 可见）；其他人 → 403 access.denied。
func (s *Service) ListMembers(ctx context.Context, actor *model.User, groupID uuid.UUID) ([]model.User, *apperr.Error) {
	g, aerr := s.Get(ctx, groupID)
	if aerr != nil {
		return nil, aerr
	}
	if !canManageMembers(actor, g) {
		return nil, apperr.FromCode(apperr.CodeAccessDenied)
	}
	rows, err := s.pool.Query(ctx, `
SELECT u.user_id, u.username, u.display_name, u.password_hash, u.is_admin, u.enabled, u.password_change_required, u.created_at, u.updated_at
FROM group_members gm JOIN users u ON u.user_id = gm.user_id
WHERE gm.group_id = $1
ORDER BY u.username ASC, u.user_id ASC`, groupID)
	if err != nil {
		s.logger.Error("list group members failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	defer rows.Close()
	out := []model.User{}
	for rows.Next() {
		var u model.User
		if err := rows.Scan(&u.UserID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.IsAdmin, &u.Enabled, &u.PasswordChangeRequired, &u.CreatedAt, &u.UpdatedAt); err != nil {
			s.logger.Error("scan group member failed", "error", err.Error())
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		u.CreatedAt = u.CreatedAt.UTC()
		u.UpdatedAt = u.UpdatedAt.UTC()
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	return out, nil
}

// MemberCandidates 返回可添加到该组的候选用户（启用、非系统管理员且尚未在组内），按 username、user_id 升序；
// 仅 admin 或该组 owner 可调用，其他人 → 403 access.denied；组不存在 → 404。
// 只读查询，不写审计。
func (s *Service) MemberCandidates(ctx context.Context, actor *model.User, groupID uuid.UUID) ([]model.User, *apperr.Error) {
	g, aerr := s.Get(ctx, groupID)
	if aerr != nil {
		return nil, aerr
	}
	if !canManageMembers(actor, g) {
		return nil, apperr.FromCode(apperr.CodeAccessDenied)
	}
	rows, err := s.pool.Query(ctx, `
SELECT u.user_id, u.username, u.display_name, u.password_hash, u.is_admin, u.enabled, u.password_change_required, u.created_at, u.updated_at
FROM users u
WHERE u.enabled = true
  AND u.is_admin = false
  AND NOT EXISTS (SELECT 1 FROM group_members gm WHERE gm.group_id = $1 AND gm.user_id = u.user_id)
ORDER BY u.username ASC, u.user_id ASC`, groupID)
	if err != nil {
		s.logger.Error("list group member candidates failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	defer rows.Close()
	out := []model.User{}
	for rows.Next() {
		var u model.User
		if err := rows.Scan(&u.UserID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.IsAdmin, &u.Enabled, &u.PasswordChangeRequired, &u.CreatedAt, &u.UpdatedAt); err != nil {
			s.logger.Error("scan group member candidate failed", "error", err.Error())
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		u.CreatedAt = u.CreatedAt.UTC()
		u.UpdatedAt = u.UpdatedAt.UTC()
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	return out, nil
}

// AddMember 添加组成员（admin 或组 owner）。目标用户不存在或是系统管理员 → 422 field=user_id；
// 已是成员时幂等成功（不重复写审计）。写 group.member_add 审计。
func (s *Service) AddMember(ctx context.Context, actor *model.User, groupID, userID uuid.UUID) *apperr.Error {
	g, aerr := s.Get(ctx, groupID)
	if aerr != nil {
		return aerr
	}
	if !canManageMembers(actor, g) {
		return apperr.FromCode(apperr.CodeAccessDenied)
	}
	if userID == uuid.Nil {
		return apperr.Validation(apperr.FieldError{Field: "user_id", Message: "is required"})
	}
	ok, err := s.userExists(ctx, s.pool, userID)
	if err != nil {
		s.logger.Error("group member user lookup failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	if !ok {
		return apperr.Validation(apperr.FieldError{Field: "user_id", Message: "user not found"})
	}
	var targetIsAdmin bool
	if err := s.pool.QueryRow(ctx, `SELECT is_admin FROM users WHERE user_id = $1`, userID).Scan(&targetIsAdmin); err != nil {
		s.logger.Error("group member admin lookup failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	if targetIsAdmin {
		return apperr.Validation(apperr.FieldError{Field: "user_id", Message: "admin user cannot be added to a group"})
	}
	now := app.NowUTC(s.clock)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.logger.Error("begin add member tx failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `INSERT INTO group_members (group_id, user_id, added_at) VALUES ($1, $2, $3) ON CONFLICT (group_id, user_id) DO NOTHING`,
		groupID, userID, now)
	if err != nil {
		s.logger.Error("insert group member failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	if tag.RowsAffected() > 0 {
		if err := s.audit.WriteWith(ctx, tx, audit.Event{
			Actor:    actorRef(actor),
			Action:   audit.ActionGroupMemberAdd,
			Resource: audit.Resource{Type: "group", ID: groupID.String()},
			Decision: model.DecisionRecorded,
		}); err != nil {
			return apperr.FromCode(apperr.CodeInternalError)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		s.logger.Error("commit add member failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	return nil
}

// RemoveMember 移除组成员（admin 或组 owner）。非成员时幂等成功（不写审计）。
// 写 group.member_remove 审计。
func (s *Service) RemoveMember(ctx context.Context, actor *model.User, groupID, userID uuid.UUID) *apperr.Error {
	g, aerr := s.Get(ctx, groupID)
	if aerr != nil {
		return aerr
	}
	if !canManageMembers(actor, g) {
		return apperr.FromCode(apperr.CodeAccessDenied)
	}
	if userID == uuid.Nil {
		return apperr.Validation(apperr.FieldError{Field: "user_id", Message: "is required"})
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.logger.Error("begin remove member tx failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `DELETE FROM group_members WHERE group_id = $1 AND user_id = $2`, groupID, userID)
	if err != nil {
		s.logger.Error("delete group member failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	if tag.RowsAffected() > 0 {
		if err := s.audit.WriteWith(ctx, tx, audit.Event{
			Actor:    actorRef(actor),
			Action:   audit.ActionGroupMemberRemove,
			Resource: audit.Resource{Type: "group", ID: groupID.String()},
			Decision: model.DecisionRecorded,
		}); err != nil {
			return apperr.FromCode(apperr.CodeInternalError)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		s.logger.Error("commit remove member failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	return nil
}
