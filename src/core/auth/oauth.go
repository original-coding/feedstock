package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	oauth2 "github.com/go-oauth2/oauth2/v4"
	oautherrors "github.com/go-oauth2/oauth2/v4/errors"
	"github.com/go-oauth2/oauth2/v4/manage"
	"github.com/go-oauth2/oauth2/v4/models"
	"github.com/go-oauth2/oauth2/v4/server"
	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/model"
)

// OAuth2 客户端与回调约定（spec/auth.md、docs/current.md）。
const (
	// OAuthClientID 是唯一的内嵌 Web 公共客户端。
	OAuthClientID = "feedstock-web"
	// OAuthCallbackPath 是 SPA 回调路径；redirect_uri 固定为 WEB_ORIGIN + 该路径。
	OAuthCallbackPath = "/oauth/callback"
	// PKCE verifier 长度范围（RFC 7636）。
	minCodeVerifierLen = 43
	maxCodeVerifierLen = 128
)

// OAuthRedirectURI 返回配置对应的唯一合法 redirect_uri。
func OAuthRedirectURI(webOrigin string) string {
	return strings.TrimRight(webOrigin, "/") + OAuthCallbackPath
}

// RedirectURI 返回主 Web origin 对应的 redirect_uri（兼容单 origin 调用方）。
func (s *Service) RedirectURI() string { return OAuthRedirectURI(s.cfg.WebOrigin) }

func (s *Service) isAllowedRedirectURI(uri string) bool {
	for _, origin := range s.cfg.AllowedWebOrigins() {
		if uri == OAuthRedirectURI(origin) {
			return true
		}
	}
	return false
}

// oauthServer 封装 go-oauth2 的 Server/Manager。
type oauthServer struct {
	srv *server.Server
	mgr *manage.Manager
}

// clientStore 只认识唯一的公共客户端 feedstock-web。
type clientStore struct {
	cfg *app.Config
}

func (c *clientStore) GetByID(ctx context.Context, id string) (oauth2.ClientInfo, error) {
	if id != OAuthClientID {
		return nil, oautherrors.ErrInvalidClient
	}
	return &models.Client{
		ID:     OAuthClientID,
		Secret: "",
		Domain: c.cfg.WebOrigin,
		Public: true,
	}, nil
}

// accessGenerate 自定义 go-oauth2 的 AccessGenerate：access 为 HS256 JWT（不落库），
// refresh 为不透明随机令牌（由 tokenStore 落库为哈希）。
type accessGenerate struct {
	svc *Service
}

func (g *accessGenerate) Token(ctx context.Context, data *oauth2.GenerateBasic, isGenRefresh bool) (string, string, error) {
	userID, err := uuid.Parse(data.UserID)
	if err != nil {
		return "", "", fmt.Errorf("invalid user id: %w", err)
	}
	access, _, err := g.svc.IssueAccessToken(userID)
	if err != nil {
		return "", "", err
	}
	refresh := ""
	if isGenRefresh {
		refresh, err = GenerateToken(RefreshPrefix)
		if err != nil {
			return "", "", err
		}
	}
	return access, refresh, nil
}

// newOAuthServer 组装 go-oauth2 的 Manager 与 Server：
//   - Authorization Code + PKCE S256（强制 PKCE），公开客户端 feedstock-web；
//   - redirect_uri 精确匹配 WEB_ORIGIN + /oauth/callback；
//   - 授权码 2 分钟、refresh 8 小时（可配），refresh 每次轮换；
//   - TokenStore 落 PostgreSQL（只存哈希）。
func newOAuthServer(s *Service) *oauthServer {
	mgr := manage.NewDefaultManager()
	mgr.MapTokenStorage(s.store)
	mgr.MapClientStorage(&clientStore{cfg: s.cfg})
	mgr.MapAccessGenerate(&accessGenerate{svc: s})
	mgr.SetAuthorizeCodeExp(s.cfg.OAuthCodeTTL)
	mgr.SetAuthorizeCodeTokenCfg(&manage.Config{
		AccessTokenExp:    s.cfg.JWTAccessTTL,
		RefreshTokenExp:   s.cfg.RefreshTTL,
		IsGenerateRefresh: true,
	})
	mgr.SetRefreshTokenCfg(&manage.RefreshingConfig{
		AccessTokenExp:     s.cfg.JWTAccessTTL,
		RefreshTokenExp:    s.cfg.RefreshTTL,
		IsGenerateRefresh:  true,
		IsResetRefreshTime: true,
		// 旧 refresh 由 Service.Refresh 在轮换事务中标记 revoked 并记录轮换链；
		// 不交给库物理删除，也不移除 access（JWT 无状态，过期即失效）。
		IsRemoveAccess:     false,
		IsRemoveRefreshing: false,
	})
	mgr.SetValidateURIHandler(func(baseURI, redirectURI string) error {
		if s.isAllowedRedirectURI(redirectURI) {
			return nil
		}
		return oautherrors.ErrInvalidRedirectURI
	})
	sc := server.NewConfig()
	sc.TokenType = "Bearer"
	sc.AllowedResponseTypes = []oauth2.ResponseType{oauth2.Code}
	sc.AllowedGrantTypes = []oauth2.GrantType{oauth2.AuthorizationCode, oauth2.Refreshing}
	sc.AllowedCodeChallengeMethods = []oauth2.CodeChallengeMethod{oauth2.CodeChallengeS256}
	sc.ForcePKCE = true
	srv := server.NewServer(sc, mgr)
	srv.ClientInfoHandler = func(r *http.Request) (string, string, error) {
		id := r.FormValue("client_id")
		if id == "" {
			return "", "", oautherrors.ErrInvalidClient
		}
		return id, r.FormValue("client_secret"), nil
	}
	return &oauthServer{srv: srv, mgr: mgr}
}

// Authorize 完成 /oauth/authorize 的校验与授权码签发，返回 302 目标 URL。
//
// 前置条件（由 HTTP 层保证）：调用者已通过有效登录会话认证；若需改密已在调用前拒绝。
// 校验：client_id/response_type/redirect_uri/code_challenge/method/state 与契约一致；
// 不合法一律 422 validation.failed（不重定向，避免开放重定向）。
func (s *Service) Authorize(ctx context.Context, user *model.User, r *http.Request) (string, *apperr.Error) {
	if user == nil {
		return "", apperr.FromCode(apperr.CodeAuthLoginRequired)
	}
	// 先做契约要求的字段校验（库的 ValidationAuthorizeRequest 负责响应类型/PKCE 基础校验）。
	req, err := s.oauthServer.srv.ValidationAuthorizeRequest(r)
	if err != nil {
		return "", authorizeValidationError(err)
	}
	var fields []apperr.FieldError
	if req.ResponseType != oauth2.Code {
		fields = append(fields, apperr.FieldError{Field: "response_type", Message: "must be code"})
	}
	if req.ClientID != OAuthClientID {
		fields = append(fields, apperr.FieldError{Field: "client_id", Message: "must be " + OAuthClientID})
	}
	if !s.isAllowedRedirectURI(req.RedirectURI) {
		fields = append(fields, apperr.FieldError{Field: "redirect_uri", Message: "must equal one of the configured Web origin redirect URIs"})
	}
	if req.CodeChallenge == "" {
		fields = append(fields, apperr.FieldError{Field: "code_challenge", Message: "is required"})
	}
	if req.CodeChallengeMethod != oauth2.CodeChallengeS256 {
		fields = append(fields, apperr.FieldError{Field: "code_challenge_method", Message: "must be S256"})
	}
	if req.State == "" {
		fields = append(fields, apperr.FieldError{Field: "state", Message: "is required"})
	}
	if len(fields) > 0 {
		return "", apperr.Validation(fields...)
	}
	req.UserID = user.UserID.String()
	ti, err := s.oauthServer.srv.GetAuthorizeToken(ctx, req)
	if err != nil {
		if errors.Is(err, oautherrors.ErrInvalidClient) || errors.Is(err, oautherrors.ErrInvalidRedirectURI) {
			return "", apperr.Validation(apperr.FieldError{Field: "redirect_uri", Message: "is not allowed for this client"})
		}
		s.logger.Error("oauth authorize failed", "error", err.Error())
		return "", apperr.FromCode(apperr.CodeInternalError)
	}
	u, err := url.Parse(req.RedirectURI)
	if err != nil {
		s.logger.Error("oauth redirect parse failed", "error", err.Error())
		return "", apperr.FromCode(apperr.CodeInternalError)
	}
	q := u.Query()
	q.Set("code", ti.GetCode())
	q.Set("state", req.State)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// authorizeValidationError 将 go-oauth2 的授权请求校验错误映射为字段级 422。
func authorizeValidationError(err error) *apperr.Error {
	switch {
	case errors.Is(err, oautherrors.ErrCodeChallengeRquired):
		return apperr.Validation(apperr.FieldError{Field: "code_challenge", Message: "is required"})
	case errors.Is(err, oautherrors.ErrInvalidCodeChallengeLen):
		return apperr.Validation(apperr.FieldError{Field: "code_challenge", Message: "must be 43 to 128 characters"})
	case errors.Is(err, oautherrors.ErrUnsupportedCodeChallengeMethod):
		return apperr.Validation(apperr.FieldError{Field: "code_challenge_method", Message: "must be S256"})
	case errors.Is(err, oautherrors.ErrUnsupportedResponseType), errors.Is(err, oautherrors.ErrUnauthorizedClient):
		return apperr.Validation(apperr.FieldError{Field: "response_type", Message: "must be code"})
	default:
		return apperr.Validation(apperr.FieldError{Field: "request", Message: "invalid authorization request"})
	}
}

// TokenResult 是 /oauth/token 成功响应所需的数据（refresh 只写 cookie，不进响应体）。
type TokenResult struct {
	AccessToken  string
	TokenType    string
	ExpiresIn    int
	RefreshToken string
}

// ExchangeCode 用授权码 + PKCE verifier 换取 access token（并签发 refresh token）。
//
// 错误：字段/客户端/redirect_uri/verifier 形态不合法 → 422 validation.failed；
// 授权码不存在/已使用/绑定不匹配/verifier 不匹配 → 401 auth.token_invalid；
// 授权码过期 → 401 auth.token_expired；用户停用 → 403 auth.account_disabled；
// 需改密 → 403 auth.password_change_required。
func (s *Service) ExchangeCode(ctx context.Context, code, codeVerifier, clientID, redirectURI string) (*TokenResult, *apperr.Error) {
	var fields []apperr.FieldError
	if clientID != OAuthClientID {
		fields = append(fields, apperr.FieldError{Field: "client_id", Message: "must be " + OAuthClientID})
	}
	if redirectURI == "" {
		fields = append(fields, apperr.FieldError{Field: "redirect_uri", Message: "is required"})
	} else if !s.isAllowedRedirectURI(redirectURI) {
		fields = append(fields, apperr.FieldError{Field: "redirect_uri", Message: "must equal one of the configured Web origin redirect URIs"})
	}
	if code == "" {
		fields = append(fields, apperr.FieldError{Field: "code", Message: "is required"})
	}
	if codeVerifier == "" {
		fields = append(fields, apperr.FieldError{Field: "code_verifier", Message: "is required"})
	} else if n := len(codeVerifier); n < minCodeVerifierLen || n > maxCodeVerifierLen {
		fields = append(fields, apperr.FieldError{Field: "code_verifier", Message: "must be 43 to 128 characters"})
	}
	if len(fields) > 0 {
		return nil, apperr.Validation(fields...)
	}

	row, err := s.store.getCodeRow(ctx, code)
	if err != nil {
		s.logger.Error("oauth code lookup failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if row == nil {
		return nil, apperr.FromCode(apperr.CodeAuthTokenInvalid)
	}
	user, err := getUserByID(ctx, s.pool, row.userID)
	if err != nil {
		s.logger.Error("oauth user lookup failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if user == nil {
		return nil, apperr.FromCode(apperr.CodeAuthTokenInvalid)
	}
	if !user.Enabled {
		return nil, apperr.FromCode(apperr.CodeAuthAccountDisabled)
	}
	if user.PasswordChangeRequired {
		return nil, apperr.FromCode(apperr.CodeAuthPasswordChangeRequired)
	}
	now := s.clock.Now()
	switch {
	case row.usedAt != nil:
		return nil, apperr.FromCode(apperr.CodeAuthTokenInvalid)
	case row.clientID != clientID || row.redirectURI != redirectURI:
		return nil, apperr.FromCode(apperr.CodeAuthTokenInvalid)
	case !now.Before(row.expiresAt):
		return nil, apperr.FromCode(apperr.CodeAuthTokenExpired)
	}

	ti, err := s.oauthServer.mgr.GenerateAccessToken(ctx, oauth2.AuthorizationCode, &oauth2.TokenGenerateRequest{
		ClientID:     clientID,
		RedirectURI:  redirectURI,
		Code:         code,
		CodeVerifier: codeVerifier,
		UserID:       user.UserID.String(),
	})
	if err != nil {
		switch {
		case errors.Is(err, oautherrors.ErrInvalidAuthorizeCode),
			errors.Is(err, oautherrors.ErrInvalidCodeChallenge),
			errors.Is(err, oautherrors.ErrMissingCodeVerifier),
			errors.Is(err, oautherrors.ErrMissingCodeChallenge),
			errors.Is(err, oautherrors.ErrInvalidClient):
			return nil, apperr.FromCode(apperr.CodeAuthTokenInvalid)
		default:
			s.logger.Error("oauth token exchange failed", "error", err.Error())
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
	}
	return &TokenResult{
		AccessToken:  ti.GetAccess(),
		TokenType:    "Bearer",
		ExpiresIn:    int(s.cfg.JWTAccessTTL.Seconds()),
		RefreshToken: ti.GetRefresh(),
	}, nil
}

// Refresh 用 refresh token 轮换新的 access token 与 refresh token。
//
// 旧 refresh 立即失效（revoked_at + 轮换链），重放旧 refresh → 401 auth.token_invalid；
// 过期 → 401 auth.token_expired；停用 → 403 auth.account_disabled（并撤销其 refresh）；
// 需改密 → 403 auth.password_change_required（并撤销其 refresh）。
func (s *Service) Refresh(ctx context.Context, rawRefresh string) (*TokenResult, *apperr.Error) {
	if rawRefresh == "" {
		return nil, apperr.FromCode(apperr.CodeAuthTokenInvalid)
	}
	row, err := s.store.getRefreshRow(ctx, rawRefresh)
	if err != nil {
		s.logger.Error("oauth refresh lookup failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if row == nil {
		return nil, apperr.FromCode(apperr.CodeAuthTokenInvalid)
	}
	user, err := getUserByID(ctx, s.pool, row.userID)
	if err != nil {
		s.logger.Error("oauth refresh user lookup failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if user == nil {
		return nil, apperr.FromCode(apperr.CodeAuthTokenInvalid)
	}
	// 停用/需改密优先于 revoked/expired：停用联锁与改密/重置会撤销 refresh，
	// 按 docs/current.md 对停用返回 403 auth.account_disabled、对需改密返回 403
	// auth.password_change_required，并确保其 refresh 已全部撤销。
	if !user.Enabled {
		_ = s.RevokeAllRefreshForUser(ctx, user.UserID)
		return nil, apperr.FromCode(apperr.CodeAuthAccountDisabled)
	}
	if user.PasswordChangeRequired {
		_ = s.RevokeAllRefreshForUser(ctx, user.UserID)
		return nil, apperr.FromCode(apperr.CodeAuthPasswordChangeRequired)
	}
	now := s.clock.Now()
	switch {
	case row.revokedAt != nil:
		return nil, apperr.FromCode(apperr.CodeAuthTokenInvalid)
	case !now.Before(row.expiresAt):
		return nil, apperr.FromCode(apperr.CodeAuthTokenExpired)
	case row.clientID != OAuthClientID:
		return nil, apperr.FromCode(apperr.CodeAuthTokenInvalid)
	}

	ti, err := s.oauthServer.mgr.RefreshAccessToken(ctx, &oauth2.TokenGenerateRequest{
		ClientID: row.clientID,
		Refresh:  rawRefresh,
	})
	if err != nil {
		switch {
		case errors.Is(err, oautherrors.ErrInvalidRefreshToken):
			return nil, apperr.FromCode(apperr.CodeAuthTokenInvalid)
		case errors.Is(err, oautherrors.ErrExpiredRefreshToken):
			return nil, apperr.FromCode(apperr.CodeAuthTokenExpired)
		default:
			s.logger.Error("oauth refresh failed", "error", err.Error())
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
	}
	newRefresh := ti.GetRefresh()
	if newRefresh == "" {
		s.logger.Error("oauth refresh returned empty refresh token")
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	oldHash := HashToken(rawRefresh)
	newHash := HashToken(newRefresh)

	// 轮换事务：旧 token 必须仍未被撤销（并发刷新只有一个成功）；写入轮换链。
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.logger.Error("begin refresh tx failed", "error", err.Error())
		_ = s.revokeRefreshByHash(ctx, newHash)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `
UPDATE oauth_refresh_tokens SET revoked_at = $2, replaced_by_hash = $3
WHERE token_hash = $1 AND revoked_at IS NULL`, oldHash, app.NowUTC(s.clock), newHash)
	if err != nil {
		s.logger.Error("rotate refresh token failed", "error", err.Error())
		_ = s.revokeRefreshByHash(ctx, newHash)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if tag.RowsAffected() == 0 {
		// 并发刷新/重放：旧 token 已被另一个请求消费；撤销刚签发的新 token。
		_ = tx.Rollback(ctx)
		_ = s.revokeRefreshByHash(ctx, newHash)
		return nil, apperr.FromCode(apperr.CodeAuthTokenInvalid)
	}
	if _, err := tx.Exec(ctx, `
UPDATE oauth_refresh_tokens SET parent_hash = $2, family_id = $3 WHERE token_hash = $1`,
		newHash, oldHash, row.familyID); err != nil {
		s.logger.Error("link refresh chain failed", "error", err.Error())
		_ = tx.Rollback(ctx)
		_ = s.revokeRefreshByHash(ctx, newHash)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if err := tx.Commit(ctx); err != nil {
		s.logger.Error("commit refresh rotation failed", "error", err.Error())
		_ = s.revokeRefreshByHash(ctx, newHash)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	return &TokenResult{
		AccessToken:  ti.GetAccess(),
		TokenType:    "Bearer",
		ExpiresIn:    int(s.cfg.JWTAccessTTL.Seconds()),
		RefreshToken: newRefresh,
	}, nil
}

func (s *Service) revokeRefreshByHash(ctx context.Context, hash string) error {
	_, err := s.pool.Exec(ctx, `UPDATE oauth_refresh_tokens SET revoked_at = $2 WHERE token_hash = $1 AND revoked_at IS NULL`,
		hash, app.NowUTC(s.clock))
	return err
}

// RevokeRefreshByToken 撤销指定 refresh token（登出）；返回所属用户与是否命中。
func (s *Service) RevokeRefreshByToken(ctx context.Context, rawRefresh string) (uuid.UUID, bool, error) {
	if rawRefresh == "" {
		return uuid.Nil, false, nil
	}
	row, err := s.store.getRefreshRow(ctx, rawRefresh)
	if err != nil || row == nil {
		return uuid.Nil, false, err
	}
	if row.revokedAt == nil {
		if _, err := s.pool.Exec(ctx, `UPDATE oauth_refresh_tokens SET revoked_at = $2 WHERE token_hash = $1 AND revoked_at IS NULL`,
			HashToken(rawRefresh), app.NowUTC(s.clock)); err != nil {
			return uuid.Nil, false, err
		}
	}
	return row.userID, true, nil
}

// RevokeAllRefreshForUser 撤销用户全部 refresh token（停用、改密、重置、登出兜底）。
func (s *Service) RevokeAllRefreshForUser(ctx context.Context, userID uuid.UUID) error {
	return revokeAllRefresh(ctx, s.pool, userID, app.NowUTC(s.clock))
}

// RevokeAllCredentialsForUser 在用户停用时撤销其全部会话、refresh token 与 PAT。
// 由 users 服务在停用事务内调用等价 SQL；这里作为独立事务的兜底入口保留。
func (s *Service) RevokeAllCredentialsForUser(ctx context.Context, userID uuid.UUID) error {
	now := app.NowUTC(s.clock)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := revokeAllSessions(ctx, tx, userID, now); err != nil {
		return err
	}
	if err := revokeAllRefresh(ctx, tx, userID, now); err != nil {
		return err
	}
	if err := revokeAllPATs(ctx, tx, userID, now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
