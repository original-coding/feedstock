package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	oauth2 "github.com/go-oauth2/oauth2/v4"
	"github.com/go-oauth2/oauth2/v4/models"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/original-coding/feedstock/src/core/app"
)

// tokenStore 是 go-oauth2 的 oauth2.TokenStore 实现：
//   - 授权码只存 SHA-256 哈希（oauth_codes），使用后置 used_at（不物理删除，保留审计/追溯）；
//   - refresh token 只存哈希（oauth_refresh_tokens），支持轮换链（family_id/parent_hash/replaced_by_hash）；
//   - access token 是 HS256 JWT，无状态，不落库（GetByAccess/RemoveByAccess 为空实现）。
//
// 由于库内部使用 time.Now() 且 TokenStore 接口需要返回与请求明文一致的令牌值用于
// 比较，GetByCode/GetByRefresh 在按哈希命中后用请求明文填充对应字段；数据库中
// 始终只有哈希。有效期判断由 Service 结合可注入 Clock 先行完成，库的校验作为二道防线。
type tokenStore struct {
	pool  *pgxpool.Pool
	clock app.Clock
}

// 编译期断言。
var _ oauth2.TokenStore = (*tokenStore)(nil)

// Create 存储新生成的授权码或 refresh token。
func (ts *tokenStore) Create(ctx context.Context, info oauth2.TokenInfo) error {
	created := app.NowUTC(ts.clock)
	if code := info.GetCode(); code != "" {
		userID, err := uuid.Parse(info.GetUserID())
		if err != nil {
			return fmt.Errorf("oauth code: invalid user id: %w", err)
		}
		expires := created.Add(info.GetCodeExpiresIn())
		_, err = ts.pool.Exec(ctx, `
INSERT INTO oauth_codes (code_id, code_hash, user_id, client_id, redirect_uri, code_challenge, code_challenge_method, created_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			uuid.New(), HashToken(code), userID, info.GetClientID(), info.GetRedirectURI(),
			info.GetCodeChallenge(), string(info.GetCodeChallengeMethod()), created, expires)
		if err != nil {
			return fmt.Errorf("insert oauth code: %w", err)
		}
		return nil
	}
	if refresh := info.GetRefresh(); refresh != "" {
		userID, err := uuid.Parse(info.GetUserID())
		if err != nil {
			return fmt.Errorf("oauth refresh: invalid user id: %w", err)
		}
		createdAt := created
		if !info.GetRefreshCreateAt().IsZero() {
			// 库传入的创建时间基于真实时钟；这里统一用可注入 Clock 记录逻辑时间。
			createdAt = created
		}
		expires := createdAt.Add(info.GetRefreshExpiresIn())
		_, err = ts.pool.Exec(ctx, `
INSERT INTO oauth_refresh_tokens (refresh_id, token_hash, user_id, client_id, family_id, created_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			uuid.New(), HashToken(refresh), userID, info.GetClientID(), uuid.New(), createdAt, expires)
		if err != nil {
			return fmt.Errorf("insert oauth refresh token: %w", err)
		}
	}
	return nil
}

// RemoveByCode 将授权码标记为已使用（一次性）。
func (ts *tokenStore) RemoveByCode(ctx context.Context, code string) error {
	_, err := ts.pool.Exec(ctx, `UPDATE oauth_codes SET used_at = $2 WHERE code_hash = $1 AND used_at IS NULL`,
		HashToken(code), app.NowUTC(ts.clock))
	if err != nil {
		return fmt.Errorf("consume oauth code: %w", err)
	}
	return nil
}

// RemoveByAccess 无状态 JWT 无法撤销，空实现。
func (ts *tokenStore) RemoveByAccess(ctx context.Context, access string) error { return nil }

// RemoveByRefresh 撤销 refresh token。
func (ts *tokenStore) RemoveByRefresh(ctx context.Context, refresh string) error {
	_, err := ts.pool.Exec(ctx, `UPDATE oauth_refresh_tokens SET revoked_at = $2 WHERE token_hash = $1 AND revoked_at IS NULL`,
		HashToken(refresh), app.NowUTC(ts.clock))
	if err != nil {
		return fmt.Errorf("revoke oauth refresh token: %w", err)
	}
	return nil
}

// GetByCode 按哈希查找未使用的授权码；返回的 TokenInfo 用请求明文填充 Code 以便库比较。
func (ts *tokenStore) GetByCode(ctx context.Context, code string) (oauth2.TokenInfo, error) {
	row, err := ts.getCodeRow(ctx, code)
	if err != nil {
		return nil, err
	}
	if row == nil || row.usedAt != nil {
		return nil, nil
	}
	ti := models.NewToken()
	ti.SetCode(code)
	ti.SetClientID(row.clientID)
	ti.SetUserID(row.userID.String())
	ti.SetRedirectURI(row.redirectURI)
	ti.SetCodeChallenge(row.codeChallenge)
	ti.SetCodeChallengeMethod(oauth2.CodeChallengeMethod(row.codeChallengeMethod))
	ti.SetCodeCreateAt(row.createdAt)
	ti.SetCodeExpiresIn(row.expiresAt.Sub(row.createdAt))
	return ti, nil
}

// GetByAccess 无状态 JWT 不落库，始终未命中。
func (ts *tokenStore) GetByAccess(ctx context.Context, access string) (oauth2.TokenInfo, error) {
	return nil, nil
}

// GetByRefresh 按哈希查找未撤销的 refresh token；返回的 TokenInfo 用请求明文填充 Refresh。
func (ts *tokenStore) GetByRefresh(ctx context.Context, refresh string) (oauth2.TokenInfo, error) {
	var (
		userID uuid.UUID
		client string
		creAt  time.Time
		expAt  time.Time
		revAt  *time.Time
	)
	err := ts.pool.QueryRow(ctx, `
SELECT user_id, client_id, created_at, expires_at, revoked_at
FROM oauth_refresh_tokens WHERE token_hash = $1`, HashToken(refresh)).
		Scan(&userID, &client, &creAt, &expAt, &revAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get oauth refresh token: %w", err)
	}
	if revAt != nil {
		return nil, nil
	}
	ti := models.NewToken()
	ti.SetRefresh(refresh)
	ti.SetUserID(userID.String())
	ti.SetClientID(client)
	ti.SetRefreshCreateAt(creAt)
	ti.SetRefreshExpiresIn(expAt.Sub(creAt))
	return ti, nil
}

// codeRow 是 oauth_codes 的一行。
type codeRow struct {
	codeID              uuid.UUID
	userID              uuid.UUID
	clientID            string
	redirectURI         string
	codeChallenge       string
	codeChallengeMethod string
	createdAt           time.Time
	expiresAt           time.Time
	usedAt              *time.Time
}

// getCodeRow 按明文授权码哈希读取行；未命中返回 (nil, nil)。
func (ts *tokenStore) getCodeRow(ctx context.Context, rawCode string) (*codeRow, error) {
	var r codeRow
	err := ts.pool.QueryRow(ctx, `
SELECT code_id, user_id, client_id, redirect_uri, code_challenge, code_challenge_method, created_at, expires_at, used_at
FROM oauth_codes WHERE code_hash = $1`, HashToken(rawCode)).
		Scan(&r.codeID, &r.userID, &r.clientID, &r.redirectURI, &r.codeChallenge, &r.codeChallengeMethod, &r.createdAt, &r.expiresAt, &r.usedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get oauth code: %w", err)
	}
	return &r, nil
}

// refreshRow 是 oauth_refresh_tokens 的一行。
type refreshRow struct {
	refreshID uuid.UUID
	userID    uuid.UUID
	clientID  string
	familyID  uuid.UUID
	createdAt time.Time
	expiresAt time.Time
	revokedAt *time.Time
}

// getRefreshRow 按明文 refresh token 哈希读取行；未命中返回 (nil, nil)。
func (ts *tokenStore) getRefreshRow(ctx context.Context, rawRefresh string) (*refreshRow, error) {
	var r refreshRow
	err := ts.pool.QueryRow(ctx, `
SELECT refresh_id, user_id, client_id, family_id, created_at, expires_at, revoked_at
FROM oauth_refresh_tokens WHERE token_hash = $1`, HashToken(rawRefresh)).
		Scan(&r.refreshID, &r.userID, &r.clientID, &r.familyID, &r.createdAt, &r.expiresAt, &r.revokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get oauth refresh token row: %w", err)
	}
	return &r, nil
}
