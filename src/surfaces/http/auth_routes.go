package http

import (
	"mime"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/auth"
	"github.com/original-coding/feedstock/src/core/model"
)

func registerAuthRoutes(mux *http.ServeMux, s *Server) {
	mux.HandleFunc("POST "+APIPrefix+"/auth/login", s.handleLogin)
	mux.HandleFunc("POST "+APIPrefix+"/auth/password", s.handleChangePassword)
	mux.HandleFunc("POST "+APIPrefix+"/auth/logout", s.handleLogout)
	mux.HandleFunc("POST "+APIPrefix+"/auth/me", s.handleMe)
	mux.HandleFunc("GET "+APIPrefix+"/oauth/authorize", s.handleOAuthAuthorize)
	mux.HandleFunc("POST "+APIPrefix+"/oauth/token", s.handleOAuthToken)
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type loginResponse struct {
	PasswordChangeRequired bool        `json:"password_change_required"`
	User                   *model.User `json:"user"`
}

// handleLogin 实现 POST /auth/login：校验 Origin、账号密码，建立 session cookie，
// 成功/失败均写 auth.login 审计（不含密码）。失败顺序：用户名不存在/密码错 →
// 401 auth.invalid_credentials；密码正确但停用 → 403 auth.account_disabled。
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if aerr := s.checkOrigin(r); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	var req loginRequest
	if aerr := s.decodeJSON(r, &req); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	var fields []apperr.FieldError
	if strings.TrimSpace(req.Username) == "" {
		fields = append(fields, apperr.FieldError{Field: "username", Message: "is required"})
	} else if len(req.Username) > 64 {
		fields = append(fields, apperr.FieldError{Field: "username", Message: "must be at most 64 characters"})
	}
	if req.Password == "" {
		fields = append(fields, apperr.FieldError{Field: "password", Message: "is required"})
	}
	if len(fields) > 0 {
		s.writeProblem(w, r, apperr.Validation(fields...))
		return
	}

	user, aerr := s.auth.AuthenticateCredentials(r.Context(), req.Username, req.Password)
	if aerr != nil {
		actor := actorUser(nil)
		if user != nil {
			actor = actorUser(user)
		}
		reason := "invalid_credentials"
		if aerr.Code == apperr.CodeAuthAccountDisabled {
			reason = "account_disabled"
		}
		s.writeAudit(r, audit.Event{
			Actor:    actor,
			Action:   audit.ActionAuthLogin,
			Resource: audit.Resource{Type: "session"},
			Decision: model.DecisionDeny,
			Reason:   reason,
		})
		s.writeProblem(w, r, aerr)
		return
	}

	sess, token, err := s.auth.CreateSession(r.Context(), user.UserID)
	if err != nil {
		s.logger.Error("create session failed", "request_id", requestID(r), "error", err.Error())
		s.writeProblem(w, r, apperr.FromCode(apperr.CodeInternalError))
		return
	}
	s.setSessionCookie(w, token, sess.ExpiresAt)
	s.writeAudit(r, audit.Event{
		Actor:    actorUser(user),
		Action:   audit.ActionAuthLogin,
		Resource: audit.Resource{Type: "session", ID: sess.SessionID.String()},
		Decision: model.DecisionAllow,
		Reason:   "ok",
	})
	s.writeJSON(w, http.StatusOK, loginResponse{PasswordChangeRequired: user.PasswordChangeRequired, User: user})
}

// handleMe 实现 POST /auth/me：session 或 Bearer（JWT/PAT）均可；允许需改密用户调用。
func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	user := s.requireUserAllowPasswordChange(r)
	if user == nil {
		return
	}
	s.writeJSON(w, http.StatusOK, user)
}

type passwordChangeRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

// handleChangePassword 实现 POST /auth/password：撤销全部登录会话（含当前）与全部 refresh
// token，并清除 feedstock_session / feedstock_refresh cookie（spec/auth.md 2.2、T07 A4）；
// 用户需用新密码重新登录。成功/失败均写 auth.password_change 审计（reason 不含密码）。
// 新密码策略违反 → 422；当前密码错误 → 401 auth.invalid_credentials。
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	if aerr := s.checkOrigin(r); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	user, _, aerr := s.authenticate(r)
	if aerr != nil {
		s.writeAudit(r, audit.Event{
			Actor:    actorUser(nil),
			Action:   audit.ActionAuthPasswordChange,
			Resource: audit.Resource{Type: "user"},
			Decision: model.DecisionDeny,
			Reason:   aerr.Code,
		})
		s.writeProblem(w, r, aerr)
		return
	}
	var req passwordChangeRequest
	if aerr := s.decodeJSON(r, &req); aerr != nil {
		s.writeAudit(r, audit.Event{
			Actor: actorUser(user), Action: audit.ActionAuthPasswordChange,
			Resource: audit.Resource{Type: "user", ID: user.UserID.String()},
			Decision: model.DecisionDeny, Reason: "invalid_request",
		})
		s.writeProblem(w, r, aerr)
		return
	}
	var fields []apperr.FieldError
	if req.CurrentPassword == "" {
		fields = append(fields, apperr.FieldError{Field: "current_password", Message: "is required"})
	}
	if req.NewPassword == "" {
		fields = append(fields, apperr.FieldError{Field: "new_password", Message: "is required"})
	}
	if len(fields) > 0 {
		s.writeAudit(r, audit.Event{
			Actor: actorUser(user), Action: audit.ActionAuthPasswordChange,
			Resource: audit.Resource{Type: "user", ID: user.UserID.String()},
			Decision: model.DecisionDeny, Reason: "invalid_request",
		})
		s.writeProblem(w, r, apperr.Validation(fields...))
		return
	}
	if aerr := s.auth.ChangePassword(r.Context(), user, req.CurrentPassword, req.NewPassword); aerr != nil {
		reason := "invalid_current_password"
		if aerr.Code == apperr.CodeValidationFailed {
			reason = "weak_password"
		} else if aerr.Code != apperr.CodeAuthInvalidCredentials {
			reason = aerr.Code
		}
		s.writeAudit(r, audit.Event{
			Actor: actorUser(user), Action: audit.ActionAuthPasswordChange,
			Resource: audit.Resource{Type: "user", ID: user.UserID.String()},
			Decision: model.DecisionDeny, Reason: reason,
		})
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeAudit(r, audit.Event{
		Actor: actorUser(user), Action: audit.ActionAuthPasswordChange,
		Resource: audit.Resource{Type: "user", ID: user.UserID.String()},
		Decision: model.DecisionAllow, Reason: "ok",
	})
	// 改密结束当前登录会话：显式让浏览器过期两个 cookie（即使本次用 Bearer 认证也清理）。
	s.clearSessionCookie(w)
	s.clearRefreshCookie(w)
	s.writeNoContent(w)
}

// handleLogout 实现 POST /auth/logout：清除登录会话并撤销当前 refresh token（均取自
// cookie）；清除两个 cookie。无 cookie → 401 auth.login_required；带 cookie 但已失效时
// 幂等返回 204（不写审计）。成功写 auth.logout recorded 审计。
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if aerr := s.checkOrigin(r); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	sessionCookie, _ := r.Cookie(sessionCookieName)
	refreshCookie, _ := r.Cookie(refreshCookieName)
	hasSessionCookie := sessionCookie != nil && sessionCookie.Value != ""
	hasRefreshCookie := refreshCookie != nil && refreshCookie.Value != ""

	if !hasSessionCookie && !hasRefreshCookie {
		s.writeProblem(w, r, apperr.FromCode(apperr.CodeAuthLoginRequired))
		return
	}

	var userID uuid.UUID
	identified := false
	var sessionID *uuid.UUID
	if hasSessionCookie {
		sess, err := s.auth.RevokeSessionByToken(r.Context(), sessionCookie.Value)
		if err != nil {
			s.logger.Error("logout revoke session failed", "request_id", requestID(r), "error", err.Error())
		}
		if sess != nil {
			userID = sess.UserID
			identified = true
			id := sess.SessionID
			sessionID = &id
		}
	}
	if hasRefreshCookie {
		uid, ok, err := s.auth.RevokeRefreshByToken(r.Context(), refreshCookie.Value)
		if err != nil {
			s.logger.Error("logout revoke refresh failed", "request_id", requestID(r), "error", err.Error())
		}
		if ok {
			if !identified {
				userID = uid
				identified = true
			}
		}
	}

	s.clearSessionCookie(w)
	s.clearRefreshCookie(w)

	if identified {
		res := audit.Resource{Type: "session"}
		if sessionID != nil {
			res.ID = sessionID.String()
		}
		s.writeAudit(r, audit.Event{
			Actor:    audit.Actor{Type: model.ActorTypeUser, ID: userID.String()},
			Action:   audit.ActionAuthLogout,
			Resource: res,
			Decision: model.DecisionRecorded,
			Reason:   "ok",
		})
	}
	s.writeNoContent(w)
}

// handleOAuthAuthorize 实现 GET /oauth/authorize：要求有效登录会话（cookie）且已完成
// 强制改密；成功 302 到 redirect_uri?code=&state=；失败为 problem+json（不重定向）。
func (s *Server) handleOAuthAuthorize(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		s.writeProblem(w, r, apperr.FromCode(apperr.CodeAuthLoginRequired))
		return
	}
	_, user, aerr := s.auth.AuthenticateSession(r.Context(), c.Value)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	if user.PasswordChangeRequired {
		s.writeProblem(w, r, apperr.FromCode(apperr.CodeAuthPasswordChangeRequired))
		return
	}
	location, aerr := s.auth.Authorize(r.Context(), user, r)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	w.Header().Set("Location", location)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusFound)
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
}

// handleOAuthToken 实现 POST /oauth/token：支持 authorization_code 与 refresh_token
// （application/x-www-form-urlencoded）。refresh token 只从 HttpOnly cookie
// feedstock_refresh 读取并在刷新时轮换；响应体只返回 access token。
func (s *Server) handleOAuthToken(w http.ResponseWriter, r *http.Request) {
	if aerr := s.checkOrigin(r); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	ct := r.Header.Get("Content-Type")
	mediaType := ""
	if ct != "" {
		mediaType, _, _ = mime.ParseMediaType(ct)
	}
	if mediaType != "application/x-www-form-urlencoded" {
		s.writeProblem(w, r, apperr.Validation(apperr.FieldError{Field: "body", Message: "Content-Type must be application/x-www-form-urlencoded"}))
		return
	}
	if err := r.ParseForm(); err != nil {
		s.writeProblem(w, r, apperr.Validation(apperr.FieldError{Field: "body", Message: "malformed form body"}))
		return
	}
	form := r.PostForm
	grantType := form.Get("grant_type")
	if grantType == "" {
		s.writeProblem(w, r, apperr.Validation(apperr.FieldError{Field: "grant_type", Message: "is required"}))
		return
	}
	switch grantType {
	case "authorization_code":
		if aerr := rejectUnknownFormFields(form, "grant_type", "code", "client_id", "redirect_uri", "code_verifier"); aerr != nil {
			s.writeProblem(w, r, aerr)
			return
		}
		var fields []apperr.FieldError
		for _, name := range []string{"code", "client_id", "redirect_uri", "code_verifier"} {
			if form.Get(name) == "" {
				fields = append(fields, apperr.FieldError{Field: name, Message: "is required"})
			}
		}
		if len(fields) > 0 {
			s.writeProblem(w, r, apperr.Validation(fields...))
			return
		}
		res, aerr := s.auth.ExchangeCode(r.Context(), form.Get("code"), form.Get("code_verifier"), form.Get("client_id"), form.Get("redirect_uri"))
		if aerr != nil {
			s.writeProblem(w, r, aerr)
			return
		}
		if res.RefreshToken != "" {
			s.setRefreshCookie(w, res.RefreshToken, s.deps.Clock.Now().Add(s.cfg.RefreshTTL))
		}
		w.Header().Set("Pragma", "no-cache")
		s.writeJSON(w, http.StatusOK, tokenResponse{AccessToken: res.AccessToken, TokenType: "Bearer", ExpiresIn: res.ExpiresIn})
	case "refresh_token":
		if aerr := rejectUnknownFormFields(form, "grant_type", "client_id"); aerr != nil {
			s.writeProblem(w, r, aerr)
			return
		}
		clientID := form.Get("client_id")
		if clientID == "" {
			s.writeProblem(w, r, apperr.Validation(apperr.FieldError{Field: "client_id", Message: "is required"}))
			return
		}
		if clientID != auth.OAuthClientID {
			s.writeProblem(w, r, apperr.Validation(apperr.FieldError{Field: "client_id", Message: "must be " + auth.OAuthClientID}))
			return
		}
		c, err := r.Cookie(refreshCookieName)
		rawRefresh := ""
		if err == nil {
			rawRefresh = c.Value
		}
		if rawRefresh == "" {
			s.clearRefreshCookie(w)
			s.writeProblem(w, r, apperr.FromCode(apperr.CodeAuthTokenInvalid))
			return
		}
		res, aerr := s.auth.Refresh(r.Context(), rawRefresh)
		if aerr != nil {
			// 失效/过期/停用/需改密：清除浏览器中的 refresh cookie，避免反复重试。
			s.clearRefreshCookie(w)
			s.writeProblem(w, r, aerr)
			return
		}
		s.setRefreshCookie(w, res.RefreshToken, s.deps.Clock.Now().Add(s.cfg.RefreshTTL))
		w.Header().Set("Pragma", "no-cache")
		s.writeJSON(w, http.StatusOK, tokenResponse{AccessToken: res.AccessToken, TokenType: "Bearer", ExpiresIn: res.ExpiresIn})
	default:
		s.writeProblem(w, r, apperr.Validation(apperr.FieldError{Field: "grant_type", Message: "must be authorization_code or refresh_token"}))
	}
}

// rejectUnknownFormFields 拒绝请求 schema（additionalProperties: false）之外的字段。
func rejectUnknownFormFields(form map[string][]string, allowed ...string) *apperr.Error {
	allowedSet := make(map[string]bool, len(allowed))
	for _, a := range allowed {
		allowedSet[a] = true
	}
	for k := range form {
		if !allowedSet[k] {
			return apperr.Validation(apperr.FieldError{Field: k, Message: "unknown field", Code: "unknown_field"})
		}
	}
	return nil
}
