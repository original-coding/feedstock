// Package users 实现用户管理业务规则（docs/current.md）：创建/列表/详情/修改显示名与启用
// 状态/密码重置，预置 admin 保护，停用联锁撤销会话、refresh 与 PAT，以及对应审计。
package users

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/auth"
	"github.com/original-coding/feedstock/src/core/model"
)

// Service 提供用户管理操作；所有写操作自行写审计（与业务写入同事务）。
type Service struct {
	pool          *pgxpool.Pool
	clock         app.Clock
	adminUsername string
	audit         *audit.Writer
	logger        *slog.Logger
}

// NewService 构造用户服务。
func NewService(pool *pgxpool.Pool, clock app.Clock, adminUsername string, auditWriter *audit.Writer, logger *slog.Logger) *Service {
	if clock == nil {
		clock = app.NewClock(0)
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(discard{}, &slog.HandlerOptions{Level: slog.LevelError}))
	}
	return &Service{pool: pool, clock: clock, adminUsername: adminUsername, audit: auditWriter, logger: logger}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

var usernameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

const userColumns = `user_id, username, display_name, password_hash, is_admin, enabled, password_change_required, created_at, updated_at`

func scanUser(row pgx.Row) (*model.User, error) {
	var u model.User
	if err := row.Scan(&u.UserID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.IsAdmin, &u.Enabled, &u.PasswordChangeRequired, &u.CreatedAt, &u.UpdatedAt); err != nil {
		return nil, err
	}
	u.CreatedAt = u.CreatedAt.UTC()
	u.UpdatedAt = u.UpdatedAt.UTC()
	return &u, nil
}

func actorRef(actor *model.User) audit.Actor {
	if actor == nil {
		return audit.Actor{Type: model.ActorTypeSystem, ID: "system"}
	}
	return audit.Actor{Type: model.ActorTypeUser, ID: actor.UserID.String()}
}

func validateDisplayName(name string) []apperr.FieldError {
	if strings.TrimSpace(name) == "" {
		return []apperr.FieldError{{Field: "display_name", Message: "must not be empty"}}
	}
	if utf8.RuneCountInString(name) > 256 {
		return []apperr.FieldError{{Field: "display_name", Message: "must be at most 256 characters"}}
	}
	return nil
}

// List 返回全部用户（按创建时间、用户名排序）。
func (s *Service) List(ctx context.Context) ([]model.User, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+userColumns+` FROM users ORDER BY created_at ASC, username ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

// Get 返回单个用户；不存在 → 404 resource.not_found。
func (s *Service) Get(ctx context.Context, id uuid.UUID) (*model.User, *apperr.Error) {
	u, err := scanUser(s.pool.QueryRow(ctx, `SELECT `+userColumns+` FROM users WHERE user_id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.FromCode(apperr.CodeResourceNotFound)
	}
	if err != nil {
		s.logger.Error("get user failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	return u, nil
}

// Create 创建普通用户：服务端生成初始密码并只在返回值中给出一次；
// password_change_required=true；写 user.create 审计。返回用户与初始密码。
func (s *Service) Create(ctx context.Context, actor *model.User, username, displayName string) (*model.User, string, *apperr.Error) {
	var fields []apperr.FieldError
	if !usernameRe.MatchString(username) {
		fields = append(fields, apperr.FieldError{Field: "username", Message: "must be 1 to 64 characters of A-Z, a-z, 0-9, underscore, dot or hyphen"})
	}
	fields = append(fields, validateDisplayName(displayName)...)
	if len(fields) > 0 {
		return nil, "", apperr.Validation(fields...)
	}
	password, err := auth.GeneratePassword()
	if err != nil {
		s.logger.Error("generate initial password failed", "error", err.Error())
		return nil, "", apperr.FromCode(apperr.CodeInternalError)
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		s.logger.Error("hash initial password failed", "error", err.Error())
		return nil, "", apperr.FromCode(apperr.CodeInternalError)
	}
	now := app.NowUTC(s.clock)
	u := &model.User{
		UserID:                 uuid.New(),
		Username:               username,
		DisplayName:            displayName,
		PasswordHash:           hash,
		IsAdmin:                false,
		Enabled:                true,
		PasswordChangeRequired: true,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.logger.Error("begin create user tx failed", "error", err.Error())
		return nil, "", apperr.FromCode(apperr.CodeInternalError)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `
INSERT INTO users (user_id, username, display_name, password_hash, is_admin, enabled, password_change_required, created_at, updated_at)
VALUES ($1, $2, $3, $4, false, true, true, $5, $5)`,
		u.UserID, u.Username, u.DisplayName, u.PasswordHash, now)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, "", apperr.Validation(apperr.FieldError{Field: "username", Message: "already exists", Code: "duplicate"})
		}
		s.logger.Error("insert user failed", "error", err.Error())
		return nil, "", apperr.FromCode(apperr.CodeInternalError)
	}
	if err := s.audit.WriteWith(ctx, tx, audit.Event{
		Actor:    actorRef(actor),
		Action:   audit.ActionUserCreate,
		Resource: audit.Resource{Type: "user", ID: u.UserID.String()},
		Decision: model.DecisionRecorded,
	}); err != nil {
		return nil, "", apperr.FromCode(apperr.CodeInternalError)
	}
	if err := tx.Commit(ctx); err != nil {
		s.logger.Error("commit create user failed", "error", err.Error())
		return nil, "", apperr.FromCode(apperr.CodeInternalError)
	}
	return u, password, nil
}

// Update 修改用户 display_name / enabled（admin）。停用立即撤销该用户全部登录会话、
// refresh token 与 PAT（同一事务），已有资源授权保留；预置 admin 禁止停用。
// 返回更新后的用户。审计：display_name 变更写 user.update；启用状态变化写
// user.disable / user.enable；禁止停用预置 admin 写 user.disable deny 审计并返回 403。
func (s *Service) Update(ctx context.Context, actor *model.User, id uuid.UUID, displayName *string, enabled *bool) (*model.User, *apperr.Error) {
	if displayName == nil && enabled == nil {
		return nil, apperr.Validation(apperr.FieldError{Field: "body", Message: "at least one of display_name or enabled is required"})
	}
	var fields []apperr.FieldError
	if displayName != nil {
		fields = append(fields, validateDisplayName(*displayName)...)
	}
	if len(fields) > 0 {
		return nil, apperr.Validation(fields...)
	}
	target, aerr := s.Get(ctx, id)
	if aerr != nil {
		return nil, aerr
	}
	// 预置 admin 保护：禁止停用。
	if enabled != nil && !*enabled && target.Username == s.adminUsername && target.IsAdmin {
		s.audit.WriteBestEffort(ctx, audit.Event{
			Actor:    actorRef(actor),
			Action:   audit.ActionUserDisable,
			Resource: audit.Resource{Type: "user", ID: target.UserID.String()},
			Decision: model.DecisionDeny,
			Reason:   "admin_protected",
		})
		return nil, apperr.FromCode(apperr.CodeAccessDenied)
	}

	now := app.NowUTC(s.clock)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.logger.Error("begin update user tx failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	newDisplay := target.DisplayName
	newEnabled := target.Enabled
	if displayName != nil {
		newDisplay = *displayName
	}
	if enabled != nil {
		newEnabled = *enabled
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET display_name = $2, enabled = $3, updated_at = $4 WHERE user_id = $1`,
		id, newDisplay, newEnabled, now); err != nil {
		s.logger.Error("update user failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	resource := audit.Resource{Type: "user", ID: target.UserID.String()}
	if displayName != nil {
		if err := s.audit.WriteWith(ctx, tx, audit.Event{
			Actor: actorRef(actor), Action: audit.ActionUserUpdate, Resource: resource, Decision: model.DecisionRecorded,
		}); err != nil {
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
	}
	if enabled != nil && *enabled != target.Enabled {
		if !*enabled {
			// 停用联锁：撤销全部会话、refresh token 与 PAT（保留授权）。
			if _, err := tx.Exec(ctx, `UPDATE login_sessions SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL`, id, now); err != nil {
				s.logger.Error("revoke sessions on disable failed", "error", err.Error())
				return nil, apperr.FromCode(apperr.CodeInternalError)
			}
			if _, err := tx.Exec(ctx, `UPDATE oauth_refresh_tokens SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL`, id, now); err != nil {
				s.logger.Error("revoke refresh on disable failed", "error", err.Error())
				return nil, apperr.FromCode(apperr.CodeInternalError)
			}
			if _, err := tx.Exec(ctx, `UPDATE pats SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL`, id, now); err != nil {
				s.logger.Error("revoke pats on disable failed", "error", err.Error())
				return nil, apperr.FromCode(apperr.CodeInternalError)
			}
			if err := s.audit.WriteWith(ctx, tx, audit.Event{
				Actor: actorRef(actor), Action: audit.ActionUserDisable, Resource: resource, Decision: model.DecisionRecorded,
			}); err != nil {
				return nil, apperr.FromCode(apperr.CodeInternalError)
			}
		} else {
			if err := s.audit.WriteWith(ctx, tx, audit.Event{
				Actor: actorRef(actor), Action: audit.ActionUserEnable, Resource: resource, Decision: model.DecisionRecorded,
			}); err != nil {
				return nil, apperr.FromCode(apperr.CodeInternalError)
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		s.logger.Error("commit update user failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	updated, aerr := s.Get(ctx, id)
	if aerr != nil {
		return nil, aerr
	}
	return updated, nil
}

// ResetPassword 管理员重置用户密码：生成新初始密码（只返回一次），置
// password_change_required=true，撤销全部会话与 refresh token（不撤销 PAT；
// 待用户改密后 PAT 恢复可用）。写 user.password_reset 审计。
func (s *Service) ResetPassword(ctx context.Context, actor *model.User, id uuid.UUID) (string, *apperr.Error) {
	target, aerr := s.Get(ctx, id)
	if aerr != nil {
		return "", aerr
	}
	password, err := auth.GeneratePassword()
	if err != nil {
		s.logger.Error("generate reset password failed", "error", err.Error())
		return "", apperr.FromCode(apperr.CodeInternalError)
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		s.logger.Error("hash reset password failed", "error", err.Error())
		return "", apperr.FromCode(apperr.CodeInternalError)
	}
	now := app.NowUTC(s.clock)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.logger.Error("begin reset password tx failed", "error", err.Error())
		return "", apperr.FromCode(apperr.CodeInternalError)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
UPDATE users SET password_hash = $2, password_change_required = true, updated_at = $3 WHERE user_id = $1`,
		id, hash, now); err != nil {
		s.logger.Error("reset password update failed", "error", err.Error())
		return "", apperr.FromCode(apperr.CodeInternalError)
	}
	if _, err := tx.Exec(ctx, `UPDATE login_sessions SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL`, id, now); err != nil {
		s.logger.Error("reset password revoke sessions failed", "error", err.Error())
		return "", apperr.FromCode(apperr.CodeInternalError)
	}
	if _, err := tx.Exec(ctx, `UPDATE oauth_refresh_tokens SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL`, id, now); err != nil {
		s.logger.Error("reset password revoke refresh failed", "error", err.Error())
		return "", apperr.FromCode(apperr.CodeInternalError)
	}
	if err := s.audit.WriteWith(ctx, tx, audit.Event{
		Actor:    actorRef(actor),
		Action:   audit.ActionUserPasswordReset,
		Resource: audit.Resource{Type: "user", ID: target.UserID.String()},
		Decision: model.DecisionRecorded,
	}); err != nil {
		return "", apperr.FromCode(apperr.CodeInternalError)
	}
	if err := tx.Commit(ctx); err != nil {
		s.logger.Error("commit reset password failed", "error", err.Error())
		return "", apperr.FromCode(apperr.CodeInternalError)
	}
	return password, nil
}
