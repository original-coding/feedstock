package auth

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
	"github.com/original-coding/feedstock/src/core/model"
	"github.com/original-coding/feedstock/src/core/store"
)

// Service 实现账户凭证、会话、JWT、PAT 与 OAuth2 令牌逻辑。
type Service struct {
	pool   *pgxpool.Pool
	clock  app.Clock
	cfg    *app.Config
	logger *slog.Logger

	store       *tokenStore
	oauthServer *oauthServer
}

// NewService 构造认证服务（含 OAuth2 管理器与 PostgreSQL TokenStore）。
func NewService(pool *pgxpool.Pool, clock app.Clock, cfg *app.Config, logger *slog.Logger) *Service {
	if clock == nil {
		clock = app.NewClock(0)
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(discardWriter{}, &slog.HandlerOptions{Level: slog.LevelError}))
	}
	s := &Service{
		pool:   pool,
		clock:  clock,
		cfg:    cfg,
		logger: logger,
		store:  &tokenStore{pool: pool, clock: clock},
	}
	s.oauthServer = newOAuthServer(s)
	return s
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }

// Config 返回服务持有的配置（只读用途）。
func (s *Service) Config() *app.Config { return s.cfg }

// 用户列与扫描辅助。
const userColumns = `user_id, username, display_name, password_hash, is_admin, enabled, password_change_required, created_at, updated_at`

func scanUser(row pgx.Row) (*model.User, error) {
	var u model.User
	err := row.Scan(&u.UserID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.IsAdmin, &u.Enabled, &u.PasswordChangeRequired, &u.CreatedAt, &u.UpdatedAt)
	if err != nil {
		return nil, err
	}
	u.CreatedAt = u.CreatedAt.UTC()
	u.UpdatedAt = u.UpdatedAt.UTC()
	return &u, nil
}

func getUserByID(ctx context.Context, q store.DBTX, id uuid.UUID) (*model.User, error) {
	u, err := scanUser(q.QueryRow(ctx, `SELECT `+userColumns+` FROM users WHERE user_id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return u, err
}

func getUserByUsername(ctx context.Context, q store.DBTX, username string) (*model.User, error) {
	u, err := scanUser(q.QueryRow(ctx, `SELECT `+userColumns+` FROM users WHERE username = $1`, username))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return u, err
}

// dummyBcryptHash 用于用户不存在时仍执行一次 bcrypt 比较，降低用户名枚举的时序差异。
// 对应明文不参与任何登录判断。
const dummyBcryptHash = "$2a$10$7EqJtq98hPqEX7fNZaFWoOaQ6Qh1rYh1h1h1h1h1h1h1h1h1h1h1h"

// AuthenticateCredentials 校验用户名/密码。顺序：用户不存在/密码错 → auth.invalid_credentials；
// 密码正确但用户停用 → auth.account_disabled。不写审计（由 HTTP 层记录成功/失败）。
func (s *Service) AuthenticateCredentials(ctx context.Context, username, password string) (*model.User, *apperr.Error) {
	user, err := getUserByUsername(ctx, s.pool, username)
	if err != nil {
		s.logger.Error("login lookup failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if user == nil {
		// 固定成本比较，避免“用户不存在”明显更快。
		_ = VerifyPassword(dummyBcryptHash, password)
		return nil, apperr.FromCode(apperr.CodeAuthInvalidCredentials)
	}
	if !VerifyPassword(user.PasswordHash, password) {
		// 返回已存在的 user 仅供调用方写审计 actor；响应仍是 401，不泄露账号是否存在。
		return user, apperr.FromCode(apperr.CodeAuthInvalidCredentials)
	}
	if !user.Enabled {
		return user, apperr.FromCode(apperr.CodeAuthAccountDisabled)
	}
	return user, nil
}

// ---------------- 登录会话 ----------------

// CreateSession 为用户创建登录会话；返回会话记录与明文 token（仅此一次）。
func (s *Service) CreateSession(ctx context.Context, userID uuid.UUID) (*model.LoginSession, string, error) {
	token, err := GenerateToken(SessionPrefix)
	if err != nil {
		return nil, "", err
	}
	now := app.NowUTC(s.clock)
	sess := &model.LoginSession{
		SessionID: uuid.New(),
		TokenHash: HashToken(token),
		UserID:    userID,
		CreatedAt: now,
		ExpiresAt: now.Add(s.cfg.SessionTTL),
	}
	if _, err := s.pool.Exec(ctx, `
INSERT INTO login_sessions (session_id, token_hash, user_id, created_at, expires_at)
VALUES ($1, $2, $3, $4, $5)`, sess.SessionID, sess.TokenHash, sess.UserID, sess.CreatedAt, sess.ExpiresAt); err != nil {
		return nil, "", err
	}
	return sess, token, nil
}

// AuthenticateSession 校验会话 cookie 中的 token。
// 无/无效/已撤销/过期 → auth.login_required；用户停用 → auth.account_disabled。
func (s *Service) AuthenticateSession(ctx context.Context, rawToken string) (*model.LoginSession, *model.User, *apperr.Error) {
	if rawToken == "" {
		return nil, nil, apperr.FromCode(apperr.CodeAuthLoginRequired)
	}
	var sess model.LoginSession
	err := s.pool.QueryRow(ctx, `
SELECT session_id, token_hash, user_id, created_at, expires_at, revoked_at
FROM login_sessions WHERE token_hash = $1`, HashToken(rawToken)).
		Scan(&sess.SessionID, &sess.TokenHash, &sess.UserID, &sess.CreatedAt, &sess.ExpiresAt, &sess.RevokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, apperr.FromCode(apperr.CodeAuthLoginRequired)
	}
	if err != nil {
		s.logger.Error("session lookup failed", "error", err.Error())
		return nil, nil, apperr.FromCode(apperr.CodeInternalError)
	}
	user, err := getUserByID(ctx, s.pool, sess.UserID)
	if err != nil {
		s.logger.Error("session user lookup failed", "error", err.Error())
		return nil, nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if user == nil {
		return nil, nil, apperr.FromCode(apperr.CodeAuthLoginRequired)
	}
	// 停用优先于 session 撤销：停用联锁会撤销会话，此时返回 403 auth.account_disabled
	// （与 docs/current.md 第 3 节 “停用 → 403 auth.account_disabled” 一致）；普通撤销/过期仍 401。
	if !user.Enabled {
		return nil, nil, apperr.FromCode(apperr.CodeAuthAccountDisabled)
	}
	now := s.clock.Now()
	if sess.RevokedAt != nil || !now.Before(sess.ExpiresAt) {
		return nil, nil, apperr.FromCode(apperr.CodeAuthLoginRequired)
	}
	return &sess, user, nil
}

// RevokeSessionByToken 按明文 token 撤销会话（登出）。未命中返回 nil, nil。
func (s *Service) RevokeSessionByToken(ctx context.Context, rawToken string) (*model.LoginSession, error) {
	if rawToken == "" {
		return nil, nil
	}
	var sess model.LoginSession
	err := s.pool.QueryRow(ctx, `
SELECT session_id, token_hash, user_id, created_at, expires_at, revoked_at
FROM login_sessions WHERE token_hash = $1`, HashToken(rawToken)).
		Scan(&sess.SessionID, &sess.TokenHash, &sess.UserID, &sess.CreatedAt, &sess.ExpiresAt, &sess.RevokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if sess.RevokedAt == nil {
		if _, err := s.pool.Exec(ctx, `UPDATE login_sessions SET revoked_at = $2 WHERE session_id = $1 AND revoked_at IS NULL`,
			sess.SessionID, app.NowUTC(s.clock)); err != nil {
			return nil, err
		}
	}
	return &sess, nil
}

// revokeAllSessions 撤销用户全部未撤销登录会话（改密、停用、重置等场景）。
func revokeAllSessions(ctx context.Context, q store.DBTX, userID uuid.UUID, now time.Time) error {
	_, err := q.Exec(ctx, `
UPDATE login_sessions SET revoked_at = $2
WHERE user_id = $1 AND revoked_at IS NULL`, userID, now)
	return err
}

// revokeAllRefresh 撤销用户全部 refresh token。
func revokeAllRefresh(ctx context.Context, q store.DBTX, userID uuid.UUID, now time.Time) error {
	_, err := q.Exec(ctx, `UPDATE oauth_refresh_tokens SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL`, userID, now)
	return err
}

// revokeAllPATs 撤销用户全部 PAT。
func revokeAllPATs(ctx context.Context, q store.DBTX, userID uuid.UUID, now time.Time) error {
	_, err := q.Exec(ctx, `UPDATE pats SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL`, userID, now)
	return err
}

// ---------------- PAT ----------------

// PAT 默认有效期与范围（docs/current.md）。
const (
	DefaultPATDays = 30
	MinPATDays     = 1
	MaxPATDays     = 3650
)

// CreatePAT 创建 PAT。name 长度 1..64（rune）；expiresInDays 为 nil 时默认 30 天，范围 1..3650。
// 返回 PAT 记录与明文令牌（仅此一次；数据库只存哈希）。
func (s *Service) CreatePAT(ctx context.Context, userID uuid.UUID, name string, expiresInDays *int) (*model.PAT, string, *apperr.Error) {
	var fields []apperr.FieldError
	nameLen := utf8.RuneCountInString(name)
	if nameLen < 1 || nameLen > 64 {
		fields = append(fields, apperr.FieldError{Field: "name", Message: "must be 1 to 64 characters"})
	}
	days := DefaultPATDays
	if expiresInDays != nil {
		days = *expiresInDays
		if days < MinPATDays || days > MaxPATDays {
			fields = append(fields, apperr.FieldError{Field: "expires_in_days", Message: "must be between 1 and 3650"})
		}
	}
	if len(fields) > 0 {
		return nil, "", apperr.Validation(fields...)
	}
	token, err := GenerateToken(PATPrefix)
	if err != nil {
		s.logger.Error("generate pat token failed", "error", err.Error())
		return nil, "", apperr.FromCode(apperr.CodeInternalError)
	}
	now := app.NowUTC(s.clock)
	pat := &model.PAT{
		PatID:     uuid.New(),
		UserID:    userID,
		Name:      name,
		TokenHash: HashToken(token),
		CreatedAt: now,
		ExpiresAt: now.Add(time.Duration(days) * 24 * time.Hour),
	}
	if _, err := s.pool.Exec(ctx, `
INSERT INTO pats (pat_id, user_id, name, token_hash, created_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6)`, pat.PatID, pat.UserID, pat.Name, pat.TokenHash, pat.CreatedAt, pat.ExpiresAt); err != nil {
		s.logger.Error("insert pat failed", "error", err.Error())
		return nil, "", apperr.FromCode(apperr.CodeInternalError)
	}
	return pat, token, nil
}

// ExtendPAT 延长当前用户未撤销且未过期 PAT 的有效期；token 明文不变。
// 只能在原 expires_at 上增加 extendDays；已过期 PAT 返回 409 pat.expired。
func (s *Service) ExtendPAT(ctx context.Context, userID, patID uuid.UUID, extendDays int) (*model.PAT, *apperr.Error) {
	if extendDays < MinPATDays || extendDays > MaxPATDays {
		return nil, apperr.Validation(apperr.FieldError{Field: "extend_days", Message: "must be between 1 and 3650"})
	}
	now := app.NowUTC(s.clock)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.logger.Error("begin extend pat failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var pat model.PAT
	err = tx.QueryRow(ctx, `
SELECT user_id, pat_id, name, token_hash, created_at, expires_at, revoked_at, last_used_at
FROM pats WHERE pat_id = $1 FOR UPDATE`, patID).Scan(
		&pat.UserID, &pat.PatID, &pat.Name, &pat.TokenHash, &pat.CreatedAt, &pat.ExpiresAt, &pat.RevokedAt, &pat.LastUsedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && pat.UserID != userID) || (err == nil && pat.RevokedAt != nil) {
		return nil, apperr.FromCode(apperr.CodeResourceNotFound)
	}
	if err != nil {
		s.logger.Error("extend pat lookup failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if !now.Before(pat.ExpiresAt) {
		return nil, apperr.FromCode(apperr.CodePatExpired)
	}
	pat.ExpiresAt = pat.ExpiresAt.Add(time.Duration(extendDays) * 24 * time.Hour)
	if _, err := tx.Exec(ctx, `UPDATE pats SET expires_at = $2 WHERE pat_id = $1`, patID, pat.ExpiresAt); err != nil {
		s.logger.Error("extend pat update failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if err := tx.Commit(ctx); err != nil {
		s.logger.Error("extend pat commit failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	pat.CreatedAt = pat.CreatedAt.UTC()
	pat.ExpiresAt = pat.ExpiresAt.UTC()
	if pat.LastUsedAt != nil {
		t := pat.LastUsedAt.UTC()
		pat.LastUsedAt = &t
	}
	return &pat, nil
}

// ListPATs 返回用户未撤销的 PAT（含已过期但未撤销的，按创建时间倒序）。
func (s *Service) ListPATs(ctx context.Context, userID uuid.UUID) ([]model.PAT, error) {
	rows, err := s.pool.Query(ctx, `
SELECT pat_id, user_id, name, token_hash, created_at, expires_at, revoked_at, last_used_at
FROM pats WHERE user_id = $1 AND revoked_at IS NULL
ORDER BY created_at DESC, pat_id DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.PAT{}
	for rows.Next() {
		var p model.PAT
		if err := rows.Scan(&p.PatID, &p.UserID, &p.Name, &p.TokenHash, &p.CreatedAt, &p.ExpiresAt, &p.RevokedAt, &p.LastUsedAt); err != nil {
			return nil, err
		}
		p.CreatedAt = p.CreatedAt.UTC()
		p.ExpiresAt = p.ExpiresAt.UTC()
		if p.LastUsedAt != nil {
			t := p.LastUsedAt.UTC()
			p.LastUsedAt = &t
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// RevokePAT 撤销用户的 PAT。仅本人可撤销；不存在或属于他人 → 404 resource.not_found。
// 返回是否实际发生变化（已撤销的重复调用为 false，幂等成功）。
func (s *Service) RevokePAT(ctx context.Context, userID, patID uuid.UUID) (bool, *apperr.Error) {
	var owner uuid.UUID
	var revokedAt *time.Time
	err := s.pool.QueryRow(ctx, `SELECT user_id, revoked_at FROM pats WHERE pat_id = $1`, patID).Scan(&owner, &revokedAt)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && owner != userID) {
		return false, apperr.FromCode(apperr.CodeResourceNotFound)
	}
	if err != nil {
		s.logger.Error("pat lookup failed", "error", err.Error())
		return false, apperr.FromCode(apperr.CodeInternalError)
	}
	if revokedAt != nil {
		return false, nil
	}
	tag, err := s.pool.Exec(ctx, `UPDATE pats SET revoked_at = $2 WHERE pat_id = $1 AND revoked_at IS NULL`, patID, app.NowUTC(s.clock))
	if err != nil {
		s.logger.Error("revoke pat failed", "error", err.Error())
		return false, apperr.FromCode(apperr.CodeInternalError)
	}
	return tag.RowsAffected() > 0, nil
}

// authenticatePAT 校验 PAT：撤销/不存在 → token_invalid；过期 → token_expired；
// 用户停用 → account_disabled；成功时更新 last_used_at。
func (s *Service) authenticatePAT(ctx context.Context, raw string) (*model.User, *apperr.Error) {
	var (
		userID    uuid.UUID
		expiresAt time.Time
		revokedAt *time.Time
	)
	err := s.pool.QueryRow(ctx, `SELECT user_id, expires_at, revoked_at FROM pats WHERE token_hash = $1`, HashToken(raw)).
		Scan(&userID, &expiresAt, &revokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.FromCode(apperr.CodeAuthTokenInvalid)
	}
	if err != nil {
		s.logger.Error("pat lookup failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	user, err := getUserByID(ctx, s.pool, userID)
	if err != nil {
		s.logger.Error("pat user lookup failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if user == nil {
		return nil, apperr.FromCode(apperr.CodeAuthTokenInvalid)
	}
	// 停用联锁会撤销 PAT；对停用用户返回 403 auth.account_disabled（优先于 revoked）。
	if !user.Enabled {
		return nil, apperr.FromCode(apperr.CodeAuthAccountDisabled)
	}
	if revokedAt != nil {
		return nil, apperr.FromCode(apperr.CodeAuthTokenInvalid)
	}
	now := s.clock.Now()
	if !now.Before(expiresAt) {
		return nil, apperr.FromCode(apperr.CodeAuthTokenExpired)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE pats SET last_used_at = $2 WHERE token_hash = $1`, HashToken(raw), app.NowUTC(s.clock)); err != nil {
		// last_used_at 更新失败不影响鉴权结果，仅记录日志。
		s.logger.Warn("update pat last_used_at failed", "error", err.Error())
	}
	return user, nil
}

// AuthenticateBearer 校验 Authorization: Bearer 令牌（PAT 或 JWT access token）。
// 每次请求都回查用户当前状态（停用立即生效）。
func (s *Service) AuthenticateBearer(ctx context.Context, raw string) (*model.User, *apperr.Error) {
	if raw == "" {
		return nil, apperr.FromCode(apperr.CodeAuthTokenInvalid)
	}
	if strings.HasPrefix(raw, PATPrefix) {
		return s.authenticatePAT(ctx, raw)
	}
	userID, aerr := s.ParseAccessToken(raw)
	if aerr != nil {
		return nil, aerr
	}
	user, err := getUserByID(ctx, s.pool, userID)
	if err != nil {
		s.logger.Error("bearer user lookup failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if user == nil {
		return nil, apperr.FromCode(apperr.CodeAuthTokenInvalid)
	}
	if !user.Enabled {
		return nil, apperr.FromCode(apperr.CodeAuthAccountDisabled)
	}
	return user, nil
}

// ---------------- 修改密码 ----------------

// ChangePassword 校验当前密码并修改为新密码：
//   - 新密码必须满足策略（否则 422 validation.failed，field=new_password）；
//   - 当前密码错误 → 401 auth.invalid_credentials；
//   - 成功后清除 password_change_required，撤销**全部**登录会话（含当前）与全部 refresh
//     token（spec/auth.md 2.2：登录会话在改密时结束）；PAT 维持现状不撤销。
//     调用方（HTTP 层）负责清除 feedstock_session / feedstock_refresh cookie；用户需用新密码
//     重新登录后建立新会话。
func (s *Service) ChangePassword(ctx context.Context, user *model.User, currentPassword, newPassword string) *apperr.Error {
	if fields := ValidatePasswordPolicy(newPassword); len(fields) > 0 {
		return apperr.Validation(fields...)
	}
	if !VerifyPassword(user.PasswordHash, currentPassword) {
		return apperr.FromCode(apperr.CodeAuthInvalidCredentials)
	}
	hash, err := HashPassword(newPassword)
	if err != nil {
		s.logger.Error("hash password failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	now := app.NowUTC(s.clock)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.logger.Error("begin password change tx failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
UPDATE users SET password_hash = $2, password_change_required = false, updated_at = $3 WHERE user_id = $1`,
		user.UserID, hash, now); err != nil {
		s.logger.Error("update password failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	if err := revokeAllSessions(ctx, tx, user.UserID, now); err != nil {
		s.logger.Error("revoke sessions failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	if err := revokeAllRefresh(ctx, tx, user.UserID, now); err != nil {
		s.logger.Error("revoke refresh tokens failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	if err := tx.Commit(ctx); err != nil {
		s.logger.Error("commit password change failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	return nil
}
