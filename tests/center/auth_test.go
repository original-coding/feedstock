package center

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/auth"
)

// 本文件覆盖 账户与认证：admin bootstrap/首次改密/密码策略/重置、登录失败与停用、
// PKCE/OAuth/JWT/refresh 轮换/登出/改密撤销、PAT 生命周期、Origin 校验、错误模型与
// request id、健康检查。

func decodeUser(t *testing.T, res *Result) userJSON {
	t.Helper()
	var u userJSON
	res.Decode(t, &u)
	return u
}

// userJSON 是 User API 响应（含 is_admin；不含 password_change_required/hash）。
type userJSON struct {
	UserID      string `json:"user_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Enabled     bool   `json:"enabled"`
	IsAdmin     bool   `json:"is_admin"`
	CreatedAt   string `json:"created_at"`
}

func assertSessionCookie(t *testing.T, ck *http.Cookie) {
	t.Helper()
	if ck == nil {
		t.Fatal("feedstock_session cookie not set")
	}
	if ck.Name != "feedstock_session" || ck.Value == "" {
		t.Fatalf("unexpected session cookie name/value: %+v", ck)
	}
	if ck.Path != "/api/v1" {
		t.Errorf("session cookie Path=%q want /api/v1", ck.Path)
	}
	if !ck.HttpOnly {
		t.Error("session cookie must be HttpOnly")
	}
	if !ck.Secure {
		t.Error("session cookie must be Secure")
	}
	if ck.SameSite != http.SameSiteStrictMode {
		t.Errorf("session cookie SameSite=%v want Strict", ck.SameSite)
	}
	if ck.MaxAge <= 0 || ck.MaxAge > int((8*time.Hour).Seconds()) {
		t.Errorf("session cookie MaxAge=%d want ~8h", ck.MaxAge)
	}
}

func assertCookieCleared(t *testing.T, ck *http.Cookie, name string) {
	t.Helper()
	if ck == nil {
		t.Fatalf("%s cookie not set on clear", name)
	}
	if ck.Name != name || ck.Value != "" || ck.MaxAge >= 0 {
		t.Errorf("%s cookie not cleared properly: %+v", name, ck)
	}
}

// ---------------- 健康检查与 bootstrap ----------------

func TestHealthEndpoint(t *testing.T) {
	h := NewHarness(t)
	c := h.NewClient()
	res := c.GetHeaders("/api/v1/health", map[string]string{"X-Request-Id": "health-req-1"})
	res.ExpectStatus(t, http.StatusOK)
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("health Content-Type=%q want application/json", ct)
	}
	if res.Header.Get("X-Request-Id") != "health-req-1" {
		t.Errorf("X-Request-Id=%q want health-req-1", res.Header.Get("X-Request-Id"))
	}
	var body map[string]string
	res.Decode(t, &body)
	if body["status"] != "ok" {
		t.Errorf("health body=%v want status=ok", body)
	}
	if cc := res.Header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("health Cache-Control=%q want no-store", cc)
	}
}

func TestHealthUnavailableWhenDBDown(t *testing.T) {
	h := NewHarness(t)
	h.Pool.Close()
	res := h.NewClient().Get("/api/v1/health")
	res.ExpectProblem(t, http.StatusServiceUnavailable, apperr.CodeServiceUnavailable)
}

func TestAdminBootstrapFileAndFirstLogin(t *testing.T) {
	h := NewHarness(t)

	// 初始密码文件：0600、内容为初始密码；不打印密码。
	st, err := os.Stat(h.Cfg.AdminPasswordFile)
	if err != nil {
		t.Fatalf("admin password file missing: %v", err)
	}
	if perm := st.Mode().Perm(); perm != 0o600 {
		t.Errorf("admin password file perm=%o want 600", perm)
	}
	raw, err := os.ReadFile(h.Cfg.AdminPasswordFile)
	if err != nil {
		t.Fatalf("read admin password file: %v", err)
	}
	if strings.TrimRight(string(raw), "\n") != HarnessAdminInitialPassword {
		t.Error("admin password file content does not match ADMIN_INITIAL_PASSWORD")
	}

	// 预置 admin：is_admin=true, enabled=true, 必须改密。
	admin := h.AdminUser
	if !admin.IsAdmin || !admin.Enabled || !admin.PasswordChangeRequired {
		t.Fatalf("unexpected bootstrap admin flags: %+v", admin)
	}

	c := h.NewClient()
	login := c.Login(HarnessAdminUsername, HarnessAdminInitialPassword)
	login.ExpectStatus(t, http.StatusOK)
	assertSessionCookie(t, login.Cookie("feedstock_session"))
	var lr struct {
		PasswordChangeRequired bool     `json:"password_change_required"`
		User                   userJSON `json:"user"`
	}
	login.Decode(t, &lr)
	if !lr.PasswordChangeRequired {
		t.Error("first login must report password_change_required=true")
	}
	if lr.User.UserID != admin.UserID.String() || !lr.User.IsAdmin || lr.User.Username != "admin" {
		t.Errorf("unexpected login user: %+v", lr.User)
	}

	// /auth/me 允许在需改密时调用，返回 is_admin。
	me := c.Me().ExpectStatus(t, http.StatusOK)
	u := decodeUser(t, me)
	if u.UserID != admin.UserID.String() || !u.IsAdmin || !u.Enabled {
		t.Errorf("unexpected /auth/me: %+v", u)
	}
	if raw := me.Text(); strings.Contains(raw, "password") || strings.Contains(raw, "hash") {
		t.Errorf("/auth/me must not expose password fields: %s", raw)
	}

	// 需改密时：其他业务端点 403 auth.password_change_required；OAuth 授权同样被拒。
	c.Post("/api/v1/pats/list").ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthPasswordChangeRequired)
	c.Post("/api/v1/groups/list").ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthPasswordChangeRequired)
	verifier, _, state := h.PKCE()
	c.Get(h.AuthorizeURL(verifier, state)).ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthPasswordChangeRequired)

	// 弱密码：422，带字段错误，审计 deny weak_password。
	weak := c.PostJSON("/api/v1/auth/password", map[string]string{
		"current_password": HarnessAdminInitialPassword,
		"new_password":     "short1",
	})
	p := weak.ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	if len(p.Errors) == 0 || p.Errors[0].Field != "new_password" {
		t.Errorf("weak password errors=%+v want field new_password", p.Errors)
	}
	// 只有字母 / 只有数字 / 非 ASCII 也拒绝。
	for _, bad := range []string{"abcdefghij", "1234567890", "pässw0rd1"} {
		r := c.PostJSON("/api/v1/auth/password", map[string]string{
			"current_password": HarnessAdminInitialPassword,
			"new_password":     bad,
		})
		r.ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	}

	// 当前密码错误：401 invalid_credentials，审计 deny。
	wrongCur := c.PostJSON("/api/v1/auth/password", map[string]string{
		"current_password": "WrongPass123",
		"new_password":     HarnessAdminPassword,
	})
	wrongCur.ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthInvalidCredentials)

	// 正确改密：204；全部登录会话结束并清除两个 cookie（spec/auth.md 2.2）。
	ok := c.PostJSON("/api/v1/auth/password", map[string]string{
		"current_password": HarnessAdminInitialPassword,
		"new_password":     HarnessAdminPassword,
	})
	ok.ExpectStatus(t, http.StatusNoContent)
	assertCookieCleared(t, ok.Cookie("feedstock_session"), "feedstock_session")
	assertCookieCleared(t, ok.Cookie("feedstock_refresh"), "feedstock_refresh")

	// 旧会话（当前会话）不能继续访问 /auth/me、/oauth/authorize 与取数。
	c.Me().ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)
	verifier2, _, state2 := h.PKCE()
	c.Get(h.AuthorizeURL(verifier2, state2)).ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)
	c.Post("/api/v1/files/fetch-ticket?file_id=00000000-0000-4000-8000-000000000001").ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)

	// 旧密码失效、新密码可登录；新会话可继续 OAuth。
	if _, err := os.Stat(h.Cfg.AdminPasswordFile); err != nil {
		t.Errorf("admin password file should remain for delivery: %v", err)
	}
	h.NewClient().Login(HarnessAdminUsername, HarnessAdminInitialPassword).ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthInvalidCredentials)
	newClient := h.NewClient()
	newLogin := newClient.Login(HarnessAdminUsername, HarnessAdminPassword)
	newLogin.ExpectStatus(t, http.StatusOK)
	var lr2 struct {
		PasswordChangeRequired bool `json:"password_change_required"`
	}
	newLogin.Decode(t, &lr2)
	if lr2.PasswordChangeRequired {
		t.Error("after changing password, password_change_required must be false")
	}
	code, v, _ := h.OAuthCode(newClient)
	h.OAuthExchange(newClient, code, v)

	// 审计：auth.login allow/deny、auth.password_change allow/deny。
	logins := h.AuditEvents(audit.ActionAuthLogin)
	var allowLogin, denyLogin int
	for _, ev := range logins {
		if ev.Actor.Type == "user" && ev.Actor.ID == admin.UserID.String() {
			if ev.Decision == "allow" {
				allowLogin++
			}
			if ev.Decision == "deny" {
				denyLogin++
			}
		}
	}
	if allowLogin < 2 || denyLogin < 1 {
		t.Errorf("auth.login audits: allow=%d deny=%d", allowLogin, denyLogin)
	}
	pwChanges := h.AuditEvents(audit.ActionAuthPasswordChange)
	var allowPW, denyWeak, denyCur int
	for _, ev := range pwChanges {
		switch {
		case ev.Decision == "allow":
			allowPW++
		case ev.Decision == "deny" && ev.Reason == "weak_password":
			denyWeak++
		case ev.Decision == "deny" && ev.Reason == "invalid_current_password":
			denyCur++
		}
	}
	if allowPW != 1 || denyWeak < 1 || denyCur != 1 {
		t.Errorf("auth.password_change audits: allow=%d denyWeak=%d denyCur=%d", allowPW, denyWeak, denyCur)
	}
}

func TestAdminBootstrapGeneratedPasswordAndIdempotent(t *testing.T) {
	h := NewHarness(t)
	h.ResetDatabase()

	cfg := *h.Cfg
	cfg.AdminInitialPassword = ""
	cfg.AdminPasswordFile = t.TempDir() + "/generated-admin-password"
	created, err := auth.BootstrapAdmin(context.Background(), h.Pool, h.Clock, &cfg, nil)
	if err != nil {
		t.Fatalf("BootstrapAdmin (generated): %v", err)
	}
	if !created {
		t.Fatal("expected admin to be created")
	}
	st, err := os.Stat(cfg.AdminPasswordFile)
	if err != nil {
		t.Fatalf("generated password file missing: %v", err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("generated password file perm=%o want 600", st.Mode().Perm())
	}
	raw, _ := os.ReadFile(cfg.AdminPasswordFile)
	generated := strings.TrimSpace(string(raw))
	if err := appValidate(generated); err != nil {
		t.Fatalf("generated password %q violates policy: %v", generated, err)
	}
	// 生成的密码可登录（服务端读取数据库哈希，不依赖配置）。
	h.NewClient().Login(HarnessAdminUsername, generated).ExpectStatus(t, http.StatusOK)

	// 再次 bootstrap：不重建、不重置密码、不覆盖密码文件。
	before := h.UserByUsername(HarnessAdminUsername)
	if err := os.WriteFile(cfg.AdminPasswordFile, []byte("keep-me\n"), 0o600); err != nil {
		t.Fatalf("write marker: %v", err)
	}
	created2, err := auth.BootstrapAdmin(context.Background(), h.Pool, h.Clock, &cfg, nil)
	if err != nil {
		t.Fatalf("BootstrapAdmin (second): %v", err)
	}
	if created2 {
		t.Error("second bootstrap must not create a new admin")
	}
	after := h.UserByUsername(HarnessAdminUsername)
	if before.UserID != after.UserID || before.PasswordHash != after.PasswordHash {
		t.Error("existing admin must not be recreated or reset")
	}
	raw2, _ := os.ReadFile(cfg.AdminPasswordFile)
	if string(raw2) != "keep-me\n" {
		t.Error("existing admin bootstrap must not overwrite password file")
	}

	// 使用默认密码文件时同样写入。
	h2 := NewHarness(t) // 重新清空并 bootstrap
	if _, err := os.Stat(h2.Cfg.AdminPasswordFile); err != nil {
		t.Errorf("harness bootstrap password file missing: %v", err)
	}
}

// appValidate 复用密码策略校验（避免在测试里重复实现）。
func appValidate(pw string) error {
	fields := auth.ValidatePasswordPolicy(pw)
	if len(fields) == 0 {
		return nil
	}
	return &policyErr{msg: fields[0].Message}
}

type policyErr struct{ msg string }

func (e *policyErr) Error() string { return e.msg }

// ---------------- 登录失败与停用 ----------------

func TestLoginFailures(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	// 停用用户：先建好再停用（走服务/端点，顺便验证停用联锁）。
	admin := h.AdminClient()
	bob := h.SeedUser("bob", "Bob")
	res := admin.PostJSON("/api/v1/users/update?user_id="+bob.UserID.String(), map[string]any{"enabled": false})
	res.ExpectStatus(t, http.StatusOK)

	c := h.NewClient()
	// 密码错误：401 invalid_credentials。
	c.Login("alice", "WrongPass123").ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthInvalidCredentials)
	// 用户不存在：401 invalid_credentials（不泄露用户是否存在）。
	r := c.Login("nobody", "WrongPass123")
	r.ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthInvalidCredentials)
	p := r.Problem(t)
	if p.Detail == "" || strings.Contains(p.Detail, "nobody") {
		t.Errorf("detail must be generic: %q", p.Detail)
	}
	// 停用用户 + 正确密码：403 account_disabled。
	c.Login("bob", HarnessUserPassword).ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthAccountDisabled)
	// 停用用户 + 错误密码：仍按 invalid_credentials（不泄露停用状态）。
	c.Login("bob", "WrongPass123").ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthInvalidCredentials)

	// 缺字段 → 422。
	c.PostJSON("/api/v1/auth/login", map[string]string{"username": "alice"}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	c.PostJSON("/api/v1/auth/login", map[string]string{"username": "", "password": "x"}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)

	// 审计：失败登录均 deny；密码错误但用户存在时 actor 指向该用户；未知用户 actor=system/auth。
	var sawAliceActor, sawSystemActor bool
	for _, ev := range h.AuditEvents(audit.ActionAuthLogin) {
		if ev.Decision != "deny" {
			continue
		}
		if ev.Actor.Type == "user" && ev.Actor.ID == alice.UserID.String() && ev.Reason == "invalid_credentials" {
			sawAliceActor = true
		}
		if ev.Actor.Type == "system" && ev.Actor.ID == "auth" && ev.Reason == "invalid_credentials" {
			sawSystemActor = true
		}
	}
	if !sawAliceActor {
		t.Error("missing auth.login deny audit with actor=alice")
	}
	if !sawSystemActor {
		t.Error("missing auth.login deny audit with actor=system/auth for unknown user")
	}

	// 登录响应头不包含密码等敏感字段；审计/日志不含密码。
	if strings.Contains(c.Login("alice", "WrongPass123").Text(), "WrongPass123") {
		t.Error("login error response must not echo password")
	}
}

func TestDisabledUserCredentialsInvalidated(t *testing.T) {
	h := NewHarness(t)
	bob := h.SeedUser("bob", "Bob")
	admin := h.AdminClient()

	// bob 的 session + refresh + access token。
	sess := h.NewClient()
	sess.Login("bob", HarnessUserPassword).ExpectStatus(t, http.StatusOK)
	code, verifier, _ := h.OAuthCode(sess)
	_, refreshToken := h.OAuthExchangeFull(sess, code, verifier)
	if refreshToken == "" {
		t.Fatal("missing refresh token")
	}
	// bob 的 PAT。
	patRes := sess.PostJSON("/api/v1/pats/create", map[string]any{"name": "cli"})
	patRes.ExpectStatus(t, http.StatusCreated)
	var patBody struct {
		Token string `json:"token"`
	}
	patRes.Decode(t, &patBody)
	patClient := h.NewClient()
	patClient.Token = patBody.Token
	patClient.Me().ExpectStatus(t, http.StatusOK)

	// 停用 bob。
	admin.PostJSON("/api/v1/users/update?user_id="+bob.UserID.String(), map[string]any{"enabled": false}).ExpectStatus(t, http.StatusOK)

	// access token（JWT）立即失效：403 account_disabled。
	sess.Me().ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthAccountDisabled)
	// PAT 被撤销，但对停用用户返回 403 account_disabled。
	patClient.Me().ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthAccountDisabled)
	// session 被撤销，但对停用用户返回 403 account_disabled。
	sess.Token = ""
	sess.Me().ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthAccountDisabled)
	// refresh 被撤销，返回 403 account_disabled 且清除 cookie。
	rawRefreshClient := h.NewClient()
	refRes := rawRefreshClient.Do(http.MethodPost, "/api/v1/oauth/token", strings.NewReader(url.Values{
		"grant_type": {"refresh_token"}, "client_id": {auth.OAuthClientID},
	}.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
		"Cookie":       "feedstock_refresh=" + refreshToken,
	})
	refRes.ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthAccountDisabled)
	assertCookieCleared(t, refRes.Cookie("feedstock_refresh"), "feedstock_refresh")

	// 数据库层面：会话、refresh、PAT 均已撤销；授权（这里无）保留由 验证。
	var activeSessions, activeRefresh, activePATs int
	if err := h.Pool.QueryRow(context.Background(), `SELECT count(*) FROM login_sessions WHERE user_id=$1 AND revoked_at IS NULL`, bob.UserID).Scan(&activeSessions); err != nil {
		t.Fatal(err)
	}
	if err := h.Pool.QueryRow(context.Background(), `SELECT count(*) FROM oauth_refresh_tokens WHERE user_id=$1 AND revoked_at IS NULL`, bob.UserID).Scan(&activeRefresh); err != nil {
		t.Fatal(err)
	}
	if err := h.Pool.QueryRow(context.Background(), `SELECT count(*) FROM pats WHERE user_id=$1 AND revoked_at IS NULL`, bob.UserID).Scan(&activePATs); err != nil {
		t.Fatal(err)
	}
	if activeSessions != 0 || activeRefresh != 0 || activePATs != 0 {
		t.Errorf("credentials not revoked on disable: sessions=%d refresh=%d pats=%d", activeSessions, activeRefresh, activePATs)
	}
	// 登出/刷新/旧 session 均不可用；重新启用后旧凭据不复活（新登录可用）。
	if _, err := h.Pool.Exec(context.Background(), `UPDATE users SET enabled = true WHERE user_id=$1`, bob.UserID); err != nil {
		t.Fatal(err)
	}
	// 直接改 enabled 不写审计，只用于验证旧凭据不会复活。
	sess.Token = ""
	sess.Me().ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)
	patClient.Me().ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthTokenInvalid)
	refRes2 := h.NewClient().Do(http.MethodPost, "/api/v1/oauth/token", strings.NewReader(url.Values{
		"grant_type": {"refresh_token"}, "client_id": {auth.OAuthClientID},
	}.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
		"Cookie":       "feedstock_refresh=" + refreshToken,
	})
	refRes2.ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthTokenInvalid)
}

// ---------------- OAuth2 / PKCE / JWT / refresh ----------------

func TestOAuthPKCEFlowAndTokenLifecycle(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")

	c := h.NewClient()
	loginRes := c.Login("alice", HarnessUserPassword)
	loginRes.ExpectStatus(t, http.StatusOK)
	assertSessionCookie(t, loginRes.Cookie("feedstock_session"))

	verifier, _, state := h.PKCE()
	authRes := c.Get(h.AuthorizeURL(verifier, state))
	authRes.ExpectStatus(t, http.StatusFound)
	loc := authRes.Header.Get("Location")
	locURL, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("parse Location: %v", err)
	}
	if len(authRes.Header.Values("Set-Cookie")) != 0 {
		t.Logf("authorize Set-Cookie: %v", authRes.Header.Values("Set-Cookie"))
	}
	if locURL.Path != "/oauth/callback" {
		t.Errorf("redirect path=%q want /oauth/callback", locURL.Path)
	}
	if got := locURL.Query().Get("state"); got != state {
		t.Errorf("state=%q want %q", got, state)
	}
	code := locURL.Query().Get("code")
	if code == "" {
		t.Fatal("missing code in redirect")
	}
	// 授权码只存哈希：数据库中不存在明文 code。
	var codeHash string
	if err := h.Pool.QueryRow(context.Background(), `SELECT code_hash FROM oauth_codes`).Scan(&codeHash); err != nil {
		t.Fatalf("query oauth_codes: %v", err)
	}
	if codeHash != auth.HashToken(code) || codeHash == code {
		t.Error("authorization code must be stored hashed, not in plaintext")
	}
	if n := countRows(t, h, `SELECT count(*) FROM oauth_codes WHERE code_hash = $1`, code); n != 0 {
		t.Error("plaintext code found in database")
	}

	// 错误 verifier：401 token_invalid（不签发 token）。
	wrongVerifier := h.NewClient()
	badCode, _, _ := h.OAuthCode(c)
	badRes := wrongVerifier.PostForm("/api/v1/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {badCode}, "client_id": {auth.OAuthClientID},
		"redirect_uri": {h.RedirectURI()}, "code_verifier": {strings.Repeat("x", 43)},
	})
	badRes.ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthTokenInvalid)

	// 用正确 code + verifier 换 token。
	tokenRes, refresh := h.OAuthExchangeFull(c, code, verifier)
	if refresh == "" {
		t.Fatal("refresh token cookie not set")
	}
	refreshCookie := tokenRes.Cookie("feedstock_refresh")
	if refreshCookie == nil || refreshCookie.Path != "/api/v1" || !refreshCookie.HttpOnly || !refreshCookie.Secure || refreshCookie.SameSite != http.SameSiteStrictMode {
		t.Errorf("unexpected refresh cookie attributes: %+v", refreshCookie)
	}
	if refreshCookie.MaxAge <= 0 || refreshCookie.MaxAge > int((8*time.Hour).Seconds()) {
		t.Errorf("refresh cookie MaxAge=%d want ~8h", refreshCookie.MaxAge)
	}
	// 响应体只含 access_token/token_type/expires_in，不含 refresh_token。
	var tokenBody map[string]any
	tokenRes.Decode(t, &tokenBody)
	for k := range tokenBody {
		if k != "access_token" && k != "token_type" && k != "expires_in" {
			t.Errorf("unexpected token response field %q", k)
		}
	}
	if _, ok := tokenBody["refresh_token"]; ok {
		t.Error("refresh token must not appear in response body")
	}
	if tokenBody["token_type"] != "Bearer" || tokenBody["expires_in"].(float64) != 1800 {
		t.Errorf("unexpected token response: %v", tokenBody)
	}
	accessToken := c.Token

	// refresh token 只存哈希。
	var refreshHash string
	if err := h.Pool.QueryRow(context.Background(), `SELECT token_hash FROM oauth_refresh_tokens`).Scan(&refreshHash); err != nil {
		t.Fatalf("query oauth_refresh_tokens: %v", err)
	}
	if refreshHash != auth.HashToken(refresh) || refreshHash == refresh {
		t.Error("refresh token must be stored hashed, not in plaintext")
	}

	// JWT claims：iss/sub/aud/iat/exp/jti；不含角色/权限/密级声明。
	parsed, err := jwt.Parse(accessToken, func(jt *jwt.Token) (any, error) {
		if jt.Method.Alg() != "HS256" {
			t.Errorf("unexpected alg %q", jt.Method.Alg())
		}
		return []byte(HarnessJWTSecret), nil
	})
	if err != nil || !parsed.Valid {
		t.Fatalf("parse access token: %v", err)
	}
	claims := parsed.Claims.(jwt.MapClaims)
	if claims["iss"] != "feedstock-center" {
		t.Errorf("iss=%v", claims["iss"])
	}
	if claims["sub"] != alice.UserID.String() {
		t.Errorf("sub=%v want %s", claims["sub"], alice.UserID)
	}
	switch aud := claims["aud"].(type) {
	case string:
		if aud != "feedstock-api" {
			t.Errorf("aud=%q", aud)
		}
	case []any:
		if len(aud) != 1 || aud[0] != "feedstock-api" {
			t.Errorf("aud=%v", aud)
		}
	default:
		t.Errorf("unexpected aud %v", claims["aud"])
	}
	if claims["jti"] == "" || claims["iat"] == nil || claims["exp"] == nil {
		t.Errorf("missing jti/iat/exp: %v", claims)
	}
	if diff := int64(claims["exp"].(float64) - claims["iat"].(float64)); diff != 1800 {
		t.Errorf("access token ttl=%ds want 1800", diff)
	}
	for _, forbidden := range []string{"role", "roles", "is_admin", "admin", "scope", "permissions", "classification"} {
		if _, ok := claims[forbidden]; ok {
			t.Errorf("access token must not contain %q", forbidden)
		}
	}

	// access token 可用；/auth/me 返回 alice。
	c.Me().ExpectStatus(t, http.StatusOK)

	// 错误 redirect_uri / client_id / 未知字段 → 422。
	badRedirect := c.PostForm("/api/v1/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {"x"}, "client_id": {auth.OAuthClientID},
		"redirect_uri": {"https://evil.example/oauth/callback"}, "code_verifier": {strings.Repeat("v", 43)},
	})
	badRedirect.ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)

	// 刷新：轮换 access + refresh；旧 refresh 立即失效。
	refreshRes := c.PostForm("/api/v1/oauth/token", url.Values{
		"grant_type": {"refresh_token"}, "client_id": {auth.OAuthClientID},
	})
	refreshRes.ExpectStatus(t, http.StatusOK)
	var refreshBody struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int    `json:"expires_in"`
	}
	refreshRes.Decode(t, &refreshBody)
	if refreshBody.AccessToken == "" || refreshBody.AccessToken == accessToken {
		t.Error("refresh must issue a new access token")
	}
	newRefreshCookie := refreshRes.Cookie("feedstock_refresh")
	if newRefreshCookie == nil || newRefreshCookie.Value == "" || newRefreshCookie.Value == refresh {
		t.Error("refresh must rotate the refresh cookie")
	}
	newRefresh := newRefreshCookie.Value
	// 轮换链：旧行 revoked + replaced_by_hash；新行 parent_hash + 相同 family_id。
	var newParent, oldFamily, newFamily *string
	var oldRevokedAt *time.Time
	if err := h.Pool.QueryRow(context.Background(), `SELECT revoked_at, replaced_by_hash FROM oauth_refresh_tokens WHERE token_hash=$1`, auth.HashToken(refresh)).Scan(&oldRevokedAt, &newParent); err != nil {
		t.Fatalf("query old refresh row: %v", err)
	}
	if oldRevokedAt == nil {
		t.Error("old refresh token must be revoked after rotation")
	}
	if newParent == nil || *newParent != auth.HashToken(newRefresh) {
		t.Error("old refresh row missing replaced_by_hash")
	}
	if err := h.Pool.QueryRow(context.Background(), `SELECT parent_hash, family_id::text FROM oauth_refresh_tokens WHERE token_hash=$1`, auth.HashToken(newRefresh)).Scan(&newParent, &newFamily); err != nil {
		t.Fatalf("query new refresh row: %v", err)
	}
	if newParent == nil || *newParent != auth.HashToken(refresh) {
		t.Error("new refresh row missing parent_hash")
	}
	if err := h.Pool.QueryRow(context.Background(), `SELECT family_id::text FROM oauth_refresh_tokens WHERE token_hash=$1`, auth.HashToken(refresh)).Scan(&oldFamily); err != nil {
		t.Fatalf("query old family: %v", err)
	}
	if oldFamily == nil || newFamily == nil || *oldFamily != *newFamily {
		t.Error("rotation chain must share family_id")
	}

	// 重放旧 refresh → 401 token_invalid，且清除 cookie。
	replay := h.NewClient()
	replayRes := replay.Do(http.MethodPost, "/api/v1/oauth/token", strings.NewReader(url.Values{
		"grant_type": {"refresh_token"}, "client_id": {auth.OAuthClientID},
	}.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
		"Cookie":       "feedstock_refresh=" + refresh,
	})
	replayRes.ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthTokenInvalid)
	assertCookieCleared(t, replayRes.Cookie("feedstock_refresh"), "feedstock_refresh")

	// 重放旧 code → 401 token_invalid。
	replayCode := h.NewClient().PostForm("/api/v1/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "client_id": {auth.OAuthClientID},
		"redirect_uri": {h.RedirectURI()}, "code_verifier": {verifier},
	})
	replayCode.ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthTokenInvalid)

	// 新 refresh 可用一次（用独立客户端发送 cookie，证明服务端只认哈希且旧值失效）。
	newRefreshClient := h.NewClient()
	rotRes := newRefreshClient.Do(http.MethodPost, "/api/v1/oauth/token", strings.NewReader(url.Values{
		"grant_type": {"refresh_token"}, "client_id": {auth.OAuthClientID},
	}.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
		"Cookie":       "feedstock_refresh=" + newRefresh,
	})
	rotRes.ExpectStatus(t, http.StatusOK)
	refresh3 := rotRes.Cookie("feedstock_refresh").Value

	// 登出：撤销当前会话与当前 refresh；清除两个 cookie。
	c.Token = ""
	c.HTTP.Jar.SetCookies(mustParseURL(h.BaseURL), []*http.Cookie{{Name: "feedstock_refresh", Value: refresh3, Path: "/api/v1"}})
	logoutRes := c.Logout()
	logoutRes.ExpectStatus(t, http.StatusNoContent)
	assertCookieCleared(t, logoutRes.Cookie("feedstock_session"), "feedstock_session")
	assertCookieCleared(t, logoutRes.Cookie("feedstock_refresh"), "feedstock_refresh")
	c.Me().ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)
	// 当前 refresh 已撤销。
	afterLogout := h.NewClient()
	afterLogout.Do(http.MethodPost, "/api/v1/oauth/token", strings.NewReader(url.Values{
		"grant_type": {"refresh_token"}, "client_id": {auth.OAuthClientID},
	}.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
		"Cookie":       "feedstock_refresh=" + refresh3,
	}).ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthTokenInvalid)

	logoutAudits := h.AuditEvents(audit.ActionAuthLogout)
	if len(logoutAudits) != 1 || logoutAudits[0].Actor.Type != "user" || logoutAudits[0].Actor.ID != alice.UserID.String() || logoutAudits[0].Decision != "recorded" {
		t.Errorf("unexpected auth.logout audit: %+v", logoutAudits)
	}
}

func mustParseURL(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil {
		panic(err)
	}
	return u
}

func countRows(t *testing.T, h *Harness, query string, args ...any) int {
	t.Helper()
	var n int
	if err := h.Pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count query failed: %v", err)
	}
	return n
}

func TestOAuthAuthorizeValidation(t *testing.T) {
	h := NewHarness(t)
	h.SeedUser("alice", "Alice")

	base := func() url.Values {
		v, _, _ := h.PKCE()
		return url.Values{
			"response_type":         {"code"},
			"client_id":             {auth.OAuthClientID},
			"redirect_uri":          {h.RedirectURI()},
			"code_challenge":        {auth.PKCEChallengeS256(v)},
			"code_challenge_method": {"S256"},
			"state":                 {"st-1"},
		}
	}

	// 无 session → 401 login_required。
	noSession := h.NewClient().Get("/api/v1/oauth/authorize?" + base().Encode())
	noSession.ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)

	// 需改密的 admin session → 403 password_change_required。
	adminSess := h.NewClient()
	adminSess.Login(HarnessAdminUsername, HarnessAdminInitialPassword).ExpectStatus(t, http.StatusOK)
	adminSess.Get("/api/v1/oauth/authorize?"+base().Encode()).ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthPasswordChangeRequired)

	sess := h.LoginSession("alice", HarnessUserPassword)

	// 错误参数一律 422 validation.failed（不重定向，避免开放重定向）。
	cases := []struct {
		name    string
		mutate  func(v url.Values)
		wantFld string
	}{
		{"response_type", func(v url.Values) { v.Set("response_type", "token") }, "response_type"},
		{"client_id", func(v url.Values) { v.Set("client_id", "other-client") }, "client_id"},
		{"redirect_uri", func(v url.Values) { v.Set("redirect_uri", "https://evil.example/oauth/callback") }, "redirect_uri"},
		{"redirect_uri path", func(v url.Values) { v.Set("redirect_uri", h.BaseURL+"/other") }, "redirect_uri"},
		{"missing state", func(v url.Values) { v.Del("state") }, "state"},
		{"missing challenge", func(v url.Values) { v.Del("code_challenge") }, "code_challenge"},
		{"empty challenge", func(v url.Values) { v.Set("code_challenge", "") }, "code_challenge"},
		{"short challenge", func(v url.Values) { v.Set("code_challenge", "abc") }, "code_challenge"},
		{"plain method", func(v url.Values) {
			ver, _, _ := h.PKCE()
			v.Set("code_challenge", ver)
			v.Set("code_challenge_method", "plain")
		}, "code_challenge_method"},
		{"missing method", func(v url.Values) { v.Del("code_challenge_method") }, "code_challenge_method"},
		{"wrong method", func(v url.Values) { v.Set("code_challenge_method", "S512") }, "code_challenge_method"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := base()
			tc.mutate(v)
			res := sess.Get("/api/v1/oauth/authorize?" + v.Encode())
			p := res.ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
			if tc.wantFld != "" {
				found := false
				for _, fe := range p.Errors {
					if fe.Field == tc.wantFld {
						found = true
					}
				}
				if !found {
					t.Errorf("expected field error for %q, got %+v", tc.wantFld, p.Errors)
				}
			}
		})
	}
}

func TestOAuthTokenRequestValidation(t *testing.T) {
	h := NewHarness(t)
	h.SeedUser("alice", "Alice")
	c := h.NewClient()

	// 非 form content type。
	r := c.Do(http.MethodPost, "/api/v1/oauth/token", strings.NewReader(`{"grant_type":"refresh_token"}`), map[string]string{"Content-Type": "application/json"})
	r.ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)

	// 缺少 grant_type。
	c.PostForm("/api/v1/oauth/token", url.Values{}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	// 不支持的 grant_type。
	c.PostForm("/api/v1/oauth/token", url.Values{"grant_type": {"password"}}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	// authorization_code 缺字段。
	c.PostForm("/api/v1/oauth/token", url.Values{"grant_type": {"authorization_code"}}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	// 未知字段。
	c.PostForm("/api/v1/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {"x"}, "client_id": {auth.OAuthClientID},
		"redirect_uri": {h.RedirectURI()}, "code_verifier": {strings.Repeat("v", 43)}, "scope": {"x"},
	}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	// refresh_token 缺 cookie。
	c.PostForm("/api/v1/oauth/token", url.Values{"grant_type": {"refresh_token"}, "client_id": {auth.OAuthClientID}}).
		ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthTokenInvalid)
	// refresh_token body 中带 refresh_token 字段（契约要求只从 cookie 读取）→ 未知字段。
	c.PostForm("/api/v1/oauth/token", url.Values{"grant_type": {"refresh_token"}, "client_id": {auth.OAuthClientID}, "refresh_token": {"x"}}).
		ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	// 错误 client_id。
	c.PostForm("/api/v1/oauth/token", url.Values{"grant_type": {"refresh_token"}, "client_id": {"other"}}).
		ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
}

func TestOAuthCodeExpiryAndRefreshExpiry(t *testing.T) {
	h := NewHarness(t)
	h.SeedUser("alice", "Alice")
	h.SeedUser("bob", "Bob")

	// 授权码 2 分钟过期：401 auth.token_expired。
	sess := h.LoginSession("alice", HarnessUserPassword)
	code, verifier, _ := h.OAuthCode(sess)
	h.Advance(2*time.Minute + time.Second)
	sess.PostForm("/api/v1/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "client_id": {auth.OAuthClientID},
		"redirect_uri": {h.RedirectURI()}, "code_verifier": {verifier},
	}).ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthTokenExpired)

	// refresh 8 小时过期：401 auth.token_expired。
	bobSess := h.NewClient()
	bobSess.Login("bob", HarnessUserPassword).ExpectStatus(t, http.StatusOK)
	code2, verifier2, _ := h.OAuthCode(bobSess)
	_, refresh := h.OAuthExchangeFull(bobSess, code2, verifier2)
	h.Advance(8*time.Hour + time.Minute)
	res := h.NewClient().Do(http.MethodPost, "/api/v1/oauth/token", strings.NewReader(url.Values{
		"grant_type": {"refresh_token"}, "client_id": {auth.OAuthClientID},
	}.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
		"Cookie":       "feedstock_refresh=" + refresh,
	})
	res.ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthTokenExpired)
	assertCookieCleared(t, res.Cookie("feedstock_refresh"), "feedstock_refresh")
}

func TestAccessTokenAndSessionExpiry(t *testing.T) {
	h := NewHarness(t)
	h.SeedUser("alice", "Alice")

	c := h.LoginAs("alice", HarnessUserPassword)
	// access token 30 分钟过期（服务端按当前时钟校验）。
	h.Advance(30*time.Minute + time.Second)
	c.Me().ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthTokenExpired)

	// 同一客户端的 session 仍有效（8h）；清掉 Bearer 后走 cookie。
	c.Token = ""
	c.Me().ExpectStatus(t, http.StatusOK)

	// session 8 小时过期 → 401 login_required。
	h.Advance(8 * time.Hour)
	c.Me().ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)
}

func TestRefreshRequiresNotPasswordChangeAndReissuesAfterReset(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	admin := h.AdminClient()

	// alice 获取 refresh。
	sess := h.NewClient()
	sess.Login("alice", HarnessUserPassword).ExpectStatus(t, http.StatusOK)
	code, verifier, _ := h.OAuthCode(sess)
	_, refresh := h.OAuthExchangeFull(sess, code, verifier)

	// admin 重置 alice 密码：refresh/session 撤销、PAT 保留（由 PAT 测试覆盖）。
	resetRes := admin.Post("/api/v1/users/password-reset?user_id=" + alice.UserID.String())
	resetRes.ExpectStatus(t, http.StatusOK)
	var resetBody struct {
		NewPassword string `json:"new_password"`
	}
	resetRes.Decode(t, &resetBody)
	if err := appValidate(resetBody.NewPassword); err != nil {
		t.Fatalf("reset password violates policy: %v", err)
	}

	// 旧 session 已被重置撤销；用户仍需改密（会话无效 → 401 login_required）。
	sess.Token = ""
	sess.Me().ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)

	// 旧 refresh：用户需改密 → 403 auth.password_change_required（并清除 cookie）。
	refRes := h.NewClient().Do(http.MethodPost, "/api/v1/oauth/token", strings.NewReader(url.Values{
		"grant_type": {"refresh_token"}, "client_id": {auth.OAuthClientID},
	}.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
		"Cookie":       "feedstock_refresh=" + refresh,
	})
	refRes.ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthPasswordChangeRequired)
	assertCookieCleared(t, refRes.Cookie("feedstock_refresh"), "feedstock_refresh")

	// 旧密码失效；新初始密码登录后必须改密；改密后可重新 OAuth。
	h.NewClient().Login("alice", HarnessUserPassword).ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthInvalidCredentials)
	c2 := h.NewClient()
	login := c2.Login("alice", resetBody.NewPassword)
	login.ExpectStatus(t, http.StatusOK)
	var lr struct {
		PasswordChangeRequired bool `json:"password_change_required"`
	}
	login.Decode(t, &lr)
	if !lr.PasswordChangeRequired {
		t.Error("login after admin reset must require password change")
	}
	changeRes := c2.PostJSON("/api/v1/auth/password", map[string]string{
		"current_password": resetBody.NewPassword, "new_password": "AliceNewPass1",
	})
	changeRes.ExpectStatus(t, http.StatusNoContent)
	assertCookieCleared(t, changeRes.Cookie("feedstock_session"), "feedstock_session")
	// 改密结束当前会话：旧会话 401，必须用新密码重新登录后再 OAuth。
	c2.Me().ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)
	c3 := h.NewClient()
	c3.Login("alice", "AliceNewPass1").ExpectStatus(t, http.StatusOK)
	code2, verifier2, _ := h.OAuthCode(c3)
	h.OAuthExchange(c3, code2, verifier2)
	c3.Me().ExpectStatus(t, http.StatusOK)
}

// ---------------- 改密撤销全部会话/refresh ----------------

func TestChangePasswordRevokesAllSessionsAndRefresh(t *testing.T) {
	h := NewHarness(t)
	h.SeedUser("alice", "Alice")

	s1 := h.NewClient()
	s1.Login("alice", HarnessUserPassword).ExpectStatus(t, http.StatusOK)
	code1, verifier1, _ := h.OAuthCode(s1)
	_, r1 := h.OAuthExchangeFull(s1, code1, verifier1)
	if r1 == "" {
		t.Fatal("missing refresh r1")
	}

	s2 := h.NewClient()
	s2.Login("alice", HarnessUserPassword).ExpectStatus(t, http.StatusOK)
	code2, verifier2, _ := h.OAuthCode(s2)
	_, r2 := h.OAuthExchangeFull(s2, code2, verifier2)
	if r2 == "" {
		t.Fatal("missing refresh r2")
	}

	// 用 s1 的 session 改密（清掉 Bearer，走 cookie）。
	s1.Token = ""
	changeRes := s1.PostJSON("/api/v1/auth/password", map[string]string{
		"current_password": HarnessUserPassword,
		"new_password":     "AliceNewPass1",
	})
	changeRes.ExpectStatus(t, http.StatusNoContent)
	assertCookieCleared(t, changeRes.Cookie("feedstock_session"), "feedstock_session")
	assertCookieCleared(t, changeRes.Cookie("feedstock_refresh"), "feedstock_refresh")

	// 当前 session 与其他 session 全部撤销；不能 /auth/me、/oauth/authorize、取数。
	s1.Me().ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)
	s2.Token = ""
	s2.Me().ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)
	verifier3, _, state3 := h.PKCE()
	s1.Get(h.AuthorizeURL(verifier3, state3)).ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)
	s2.Get(h.AuthorizeURL(verifier3, state3)).ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)
	s1.Post("/api/v1/files/fetch-ticket?file_id=00000000-0000-4000-8000-000000000001").ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)

	// 全部 refresh 撤销。
	for _, rt := range []string{r1, r2} {
		res := h.NewClient().Do(http.MethodPost, "/api/v1/oauth/token", strings.NewReader(url.Values{
			"grant_type": {"refresh_token"}, "client_id": {auth.OAuthClientID},
		}.Encode()), map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
			"Cookie":       "feedstock_refresh=" + rt,
		})
		res.ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthTokenInvalid)
	}
	// 旧密码失效，新密码可登录；新会话可重新 OAuth。
	h.NewClient().Login("alice", HarnessUserPassword).ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthInvalidCredentials)
	newClient := h.NewClient()
	newClient.Login("alice", "AliceNewPass1").ExpectStatus(t, http.StatusOK)
	code4, verifier4, _ := h.OAuthCode(newClient)
	h.OAuthExchange(newClient, code4, verifier4)
	newClient.Me().ExpectStatus(t, http.StatusOK)
}

// ---------------- PAT ----------------

func TestPATLifecycle(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	c := h.UserClient("alice")

	// 创建：只返回一次明文；响应字段符合契约。
	createRes := c.PostJSON("/api/v1/pats/create", map[string]any{"name": "cli", "expires_in_days": 5})
	createRes.ExpectStatus(t, http.StatusCreated)
	var created struct {
		Pat struct {
			PatID      string  `json:"pat_id"`
			Name       string  `json:"name"`
			CreatedAt  string  `json:"created_at"`
			ExpiresAt  string  `json:"expires_at"`
			LastUsedAt *string `json:"last_used_at"`
		} `json:"pat"`
		Token string `json:"token"`
	}
	createRes.Decode(t, &created)
	if !strings.HasPrefix(created.Token, "fspat_") || len(created.Token) < 40 {
		t.Errorf("unexpected PAT token format: %q", created.Token)
	}
	if created.Pat.PatID == "" || created.Pat.Name != "cli" || created.Pat.CreatedAt == "" || created.Pat.ExpiresAt == "" {
		t.Errorf("unexpected PAT fields: %+v", created.Pat)
	}
	if created.Pat.LastUsedAt != nil {
		t.Errorf("new PAT must not have last_used_at: %v", *created.Pat.LastUsedAt)
	}
	// 只存哈希：数据库中无明文。
	var storedHash string
	if err := h.Pool.QueryRow(context.Background(), `SELECT token_hash FROM pats WHERE pat_id=$1`, created.Pat.PatID).Scan(&storedHash); err != nil {
		t.Fatalf("query pat: %v", err)
	}
	if storedHash != auth.HashToken(created.Token) || storedHash == created.Token {
		t.Error("PAT must be stored hashed, not in plaintext")
	}

	// 列表：只返回未撤销；不含明文 token。
	listRes := c.Post("/api/v1/pats/list")
	listRes.ExpectStatus(t, http.StatusOK)
	if strings.Contains(listRes.Text(), created.Token) {
		t.Error("PAT list must not contain plaintext token")
	}
	var list []map[string]any
	listRes.Decode(t, &list)
	if len(list) != 1 {
		t.Fatalf("pat list len=%d want 1", len(list))
	}
	if _, ok := list[0]["token"]; ok {
		t.Error("PAT list item must not include token")
	}

	// PAT 作为 Bearer 使用；last_used_at 更新。
	patClient := h.NewClient()
	patClient.Token = created.Token
	me := patClient.Me()
	me.ExpectStatus(t, http.StatusOK)
	if u := decodeUser(t, me); u.UserID != alice.UserID.String() {
		t.Errorf("PAT authenticated as %s want alice", u.UserID)
	}
	listRes2 := c.Post("/api/v1/pats/list")
	var list2 []struct {
		PatID      string  `json:"pat_id"`
		LastUsedAt *string `json:"last_used_at"`
	}
	listRes2.Decode(t, &list2)
	if len(list2) != 1 || list2[0].LastUsedAt == nil || *list2[0].LastUsedAt == "" {
		t.Errorf("last_used_at not updated: %+v", list2)
	}

	// 撤销：204；随后 PAT 失效；列表为空。
	c.Post("/api/v1/pats/revoke?pat_id="+created.Pat.PatID).ExpectStatus(t, http.StatusNoContent)
	patClient.Me().ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthTokenInvalid)
	var list3 []map[string]any
	c.Post("/api/v1/pats/list").Decode(t, &list3)
	if len(list3) != 0 {
		t.Errorf("revoked PAT still listed: %v", list3)
	}
	// 重复撤销幂等。
	c.Post("/api/v1/pats/revoke?pat_id="+created.Pat.PatID).ExpectStatus(t, http.StatusNoContent)

	// 过期：仍可列出但不可用（401 auth.token_expired）；可撤销。
	expRes := c.PostJSON("/api/v1/pats/create", map[string]any{"name": "short", "expires_in_days": 1})
	expRes.ExpectStatus(t, http.StatusCreated)
	var expBody struct {
		Pat struct {
			PatID string `json:"pat_id"`
		} `json:"pat"`
		Token string `json:"token"`
	}
	expRes.Decode(t, &expBody)
	expClient := h.NewClient()
	expClient.Token = expBody.Token
	h.Advance(25 * time.Hour)
	expClient.Me().ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthTokenExpired)
	// 25h 后原 access token/session 已过期，重新登录后再查询/撤销。
	c2 := h.LoginAs("alice", HarnessUserPassword)
	var expiredList []map[string]any
	c2.Post("/api/v1/pats/list").Decode(t, &expiredList)
	if len(expiredList) != 1 || expiredList[0]["pat_id"] != expBody.Pat.PatID {
		t.Errorf("expired (non-revoked) PAT should still be listed: %v", expiredList)
	}
	c2.Post("/api/v1/pats/revoke?pat_id="+expBody.Pat.PatID).ExpectStatus(t, http.StatusNoContent)
	expClient.Me().ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthTokenInvalid)

	// 审计：pat.create ×2、pat.revoke ×2（重复撤销不重复审计）。
	creates := h.AuditEvents(audit.ActionPatCreate)
	revokes := h.AuditEvents(audit.ActionPatRevoke)
	if len(creates) != 2 {
		t.Errorf("pat.create audits=%d want 2", len(creates))
	}
	for _, ev := range creates {
		if ev.Actor.Type != "user" || ev.Actor.ID != alice.UserID.String() || ev.Decision != "recorded" || ev.Resource.Type != "pat" {
			t.Errorf("unexpected pat.create audit: %+v", ev)
		}
	}
	if len(revokes) != 2 {
		t.Errorf("pat.revoke audits=%d want 2", len(revokes))
	}
}

func TestPATExtend(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	h.SeedUser("bob", "Bob")
	c := h.UserClient("alice")
	bobClient := h.UserClient("bob")
	adminClient := h.AdminClient()

	createRes := c.PostJSON("/api/v1/pats/create", map[string]any{"name": "extend", "expires_in_days": 5})
	createRes.ExpectStatus(t, http.StatusCreated)
	var created struct {
		Pat struct {
			PatID     string    `json:"pat_id"`
			Name      string    `json:"name"`
			CreatedAt time.Time `json:"created_at"`
			ExpiresAt time.Time `json:"expires_at"`
		} `json:"pat"`
		Token string `json:"token"`
	}
	createRes.Decode(t, &created)

	// 校验：非法天数、未知字段、非法 pat_id。
	c.PostJSON("/api/v1/pats/extend?pat_id="+created.Pat.PatID, map[string]any{"extend_days": 0}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	c.PostJSON("/api/v1/pats/extend?pat_id="+created.Pat.PatID, map[string]any{"extend_days": 3651}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	c.PostJSON("/api/v1/pats/extend?pat_id="+created.Pat.PatID, map[string]any{"extend_days": 1, "extra": true}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	c.PostJSON("/api/v1/pats/extend?pat_id=not-a-uuid", map[string]any{"extend_days": 1}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)

	// 只能延期自己的 PAT；管理员也不能通过该接口延期他人的 PAT。
	bobClient.PostJSON("/api/v1/pats/extend?pat_id="+created.Pat.PatID, map[string]any{"extend_days": 1}).ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)
	adminClient.PostJSON("/api/v1/pats/extend?pat_id="+created.Pat.PatID, map[string]any{"extend_days": 1}).ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)

	// 原地延长：token 不变，到期时间按原到期时间增加。
	extendRes := c.PostJSON("/api/v1/pats/extend?pat_id="+created.Pat.PatID, map[string]any{"extend_days": 10})
	extendRes.ExpectStatus(t, http.StatusOK)
	if strings.Contains(extendRes.Text(), created.Token) {
		t.Error("PAT extend response must not contain plaintext token")
	}
	var extended struct {
		PatID     string    `json:"pat_id"`
		Name      string    `json:"name"`
		CreatedAt time.Time `json:"created_at"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	extendRes.Decode(t, &extended)
	if extended.PatID != created.Pat.PatID || extended.Name != created.Pat.Name {
		t.Errorf("extend changed PAT identity: %+v", extended)
	}
	if !extended.CreatedAt.Equal(created.Pat.CreatedAt) {
		t.Errorf("extend changed created_at: %v -> %v", created.Pat.CreatedAt, extended.CreatedAt)
	}
	if got := extended.ExpiresAt.Sub(created.Pat.ExpiresAt); got != 10*24*time.Hour {
		t.Errorf("extend delta=%v want 10d", got)
	}
	// 明文 token 保持不变且仍可使用。
	patClient := h.NewClient()
	patClient.Token = created.Token
	patClient.Me().ExpectStatus(t, http.StatusOK)

	// 审计：pat.extend ×1。
	extends := h.AuditEvents(audit.ActionPatExtend)
	if len(extends) != 1 {
		t.Errorf("pat.extend audits=%d want 1", len(extends))
	}
	for _, ev := range extends {
		if ev.Actor.Type != "user" || ev.Actor.ID != alice.UserID.String() || ev.Decision != "recorded" || ev.Resource.Type != "pat" || ev.Resource.ID != created.Pat.PatID {
			t.Errorf("unexpected pat.extend audit: %+v", ev)
		}
	}

	// 撤销后的 PAT 不再可见，不能延期。
	c.Post("/api/v1/pats/revoke?pat_id="+created.Pat.PatID).ExpectStatus(t, http.StatusNoContent)
	c.PostJSON("/api/v1/pats/extend?pat_id="+created.Pat.PatID, map[string]any{"extend_days": 1}).ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)

	// 已过期 PAT 不能延期（409 pat.expired），也不会被恢复。
	expRes := c.PostJSON("/api/v1/pats/create", map[string]any{"name": "expired", "expires_in_days": 1})
	expRes.ExpectStatus(t, http.StatusCreated)
	var expBody struct {
		Pat struct {
			PatID string `json:"pat_id"`
		} `json:"pat"`
		Token string `json:"token"`
	}
	expRes.Decode(t, &expBody)
	h.Advance(25 * time.Hour)
	c2 := h.LoginAs("alice", HarnessUserPassword)
	c2.PostJSON("/api/v1/pats/extend?pat_id="+expBody.Pat.PatID, map[string]any{"extend_days": 1}).ExpectProblem(t, http.StatusConflict, apperr.CodePatExpired)
	expClient := h.NewClient()
	expClient.Token = expBody.Token
	expClient.Me().ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthTokenExpired)
	if got := len(h.AuditEvents(audit.ActionPatExtend)); got != 1 {
		t.Errorf("failed extend should not write audit; pat.extend audits=%d want 1", got)
	}
}

func TestPATOwnershipValidationAndResetInteraction(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	h.SeedUser("bob", "Bob")
	aliceClient := h.UserClient("alice")
	bobClient := h.UserClient("bob")
	admin := h.AdminClient()

	// 校验：name 空/过长、expires_in_days 越界、未知字段。
	aliceClient.PostJSON("/api/v1/pats/create", map[string]any{"name": ""}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	aliceClient.PostJSON("/api/v1/pats/create", map[string]any{"name": strings.Repeat("x", 65)}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	aliceClient.PostJSON("/api/v1/pats/create", map[string]any{"name": "a", "expires_in_days": 0}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	aliceClient.PostJSON("/api/v1/pats/create", map[string]any{"name": "a", "expires_in_days": 3651}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	aliceClient.PostJSON("/api/v1/pats/create", map[string]any{"name": "a", "extra": true}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	// 默认 30 天。
	defRes := aliceClient.PostJSON("/api/v1/pats/create", map[string]any{"name": "default"})
	defRes.ExpectStatus(t, http.StatusCreated)
	var defBody struct {
		Pat struct {
			PatID     string    `json:"pat_id"`
			CreatedAt time.Time `json:"created_at"`
			ExpiresAt time.Time `json:"expires_at"`
		} `json:"pat"`
		Token string `json:"token"`
	}
	defRes.Decode(t, &defBody)
	if got := defBody.Pat.ExpiresAt.Sub(defBody.Pat.CreatedAt); got != 30*24*time.Hour {
		t.Errorf("default PAT ttl=%v want 30d", got)
	}

	// 只能撤销自己的 PAT：bob 撤销 alice 的 → 404；alice 的仍可用。
	bobClient.Post("/api/v1/pats/revoke?pat_id="+defBody.Pat.PatID).ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)
	patClient := h.NewClient()
	patClient.Token = defBody.Token
	patClient.Me().ExpectStatus(t, http.StatusOK)
	// 不存在的 pat_id → 404；非法 UUID → 422。
	bobClient.Post("/api/v1/pats/revoke?pat_id="+"00000000-0000-0000-0000-000000000001").ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)
	bobClient.Post("/api/v1/pats/revoke?pat_id=not-a-uuid").ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)

	// admin 重置 alice 密码：PAT 不撤销，但在用户完成改密前被 password_change_required 阻断。
	resetRes := admin.Post("/api/v1/users/password-reset?user_id=" + alice.UserID.String())
	resetRes.ExpectStatus(t, http.StatusOK)
	var resetBody struct {
		NewPassword string `json:"new_password"`
	}
	resetRes.Decode(t, &resetBody)
	// /auth/me 允许需改密用户调用；其他业务端点被 403 auth.password_change_required 阻断。
	patClient.Me().ExpectStatus(t, http.StatusOK)
	patClient.Post("/api/v1/pats/list").ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthPasswordChangeRequired)

	// alice 用新初始密码登录并改密后，原 PAT 恢复可用。
	newSess := h.NewClient()
	newSess.Login("alice", resetBody.NewPassword).ExpectStatus(t, http.StatusOK)
	newSess.PostJSON("/api/v1/auth/password", map[string]string{
		"current_password": resetBody.NewPassword, "new_password": "AliceNewPass1",
	}).ExpectStatus(t, http.StatusNoContent)
	patClient.Me().ExpectStatus(t, http.StatusOK)
	patClient.Post("/api/v1/pats/list").ExpectStatus(t, http.StatusOK)
}

// ---------------- Origin / CSRF ----------------

func TestOriginChecks(t *testing.T) {
	h := NewHarness(t)
	h.SeedUser("alice", "Alice")

	// login：错误 Origin → 403 auth.forbidden；正确 Origin → 200。
	bad := h.NewClient().PostJSONHeaders("/api/v1/auth/login", map[string]string{
		"username": "alice", "password": HarnessUserPassword,
	}, map[string]string{"Origin": "https://evil.example"})
	bad.ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthForbidden)
	good := h.NewClient().PostJSONHeaders("/api/v1/auth/login", map[string]string{
		"username": "alice", "password": HarnessUserPassword,
	}, map[string]string{"Origin": h.Cfg.WebOrigin})
	good.ExpectStatus(t, http.StatusOK)

	// password：错误 Origin → 403。
	sess := h.LoginSession("alice", HarnessUserPassword)
	originBad := sess.PostJSONHeaders("/api/v1/auth/password", map[string]string{
		"current_password": HarnessUserPassword, "new_password": "AliceNewPass1",
	}, map[string]string{"Origin": "https://evil.example"})
	originBad.ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthForbidden)

	// logout：错误 Origin → 403（cookie 未被清除）。
	lb := sess.PostHeaders("/api/v1/auth/logout", map[string]string{"Origin": "https://evil.example"})
	lb.ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthForbidden)
	sess.Me().ExpectStatus(t, http.StatusOK)

	// oauth token：错误 Origin → 403。
	code, verifier, _ := h.OAuthCode(sess)
	ot := sess.PostFormHeadersForTest("/api/v1/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "client_id": {auth.OAuthClientID},
		"redirect_uri": {h.RedirectURI()}, "code_verifier": {verifier},
	}, map[string]string{"Origin": "https://evil.example"})
	ot.ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthForbidden)
}

// PostFormHeadersForTest 在测试里发送带额外头的 form POST（避免污染 harness API）。
func (c *Client) PostFormHeadersForTest(path string, values url.Values, headers map[string]string) *Result {
	h := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
	for k, v := range headers {
		h[k] = v
	}
	return c.Do(http.MethodPost, path, strings.NewReader(values.Encode()), h)
}

// ---------------- 错误模型 / request id / 未知版本 ----------------

func TestErrorModelAndRequestID(t *testing.T) {
	h := NewHarness(t)
	h.SeedUser("alice", "Alice")

	// 合法 X-Request-Id 被接受并回显；非法值被替换为生成值。
	c := h.NewClient()
	res := c.GetHeaders("/api/v1/health", map[string]string{"X-Request-Id": "req_abc-123.test"})
	res.ExpectStatus(t, http.StatusOK)
	if got := res.Header.Get("X-Request-Id"); got != "req_abc-123.test" {
		t.Errorf("valid request id not echoed: %q", got)
	}
	res2 := c.GetHeaders("/api/v1/health", map[string]string{"X-Request-Id": "bad id with spaces"})
	res2.ExpectStatus(t, http.StatusOK)
	rid := res2.Header.Get("X-Request-Id")
	if rid == "bad id with spaces" || !strings.HasPrefix(rid, "req_") || len(rid) < 10 {
		t.Errorf("invalid request id not replaced: %q", rid)
	}
	res3 := c.Get("/api/v1/health")
	if got := res3.Header.Get("X-Request-Id"); got == "" {
		t.Error("generated request id missing")
	}

	// 未知 API 主版本 → 422 version.unsupported。
	for _, path := range []string{"/api/v2/health", "/api/v3/foo/bar", "/api/foo"} {
		p := c.Get(path).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeVersionUnsupported)
		if !strings.HasPrefix(p.Type, "urn:feedstock:error:") || p.RequestID == "" {
			t.Errorf("bad problem for %s: %+v", path, p)
		}
	}
	// 未知路径 / 错误方法 → 404 resource.not_found（problem+json）。
	c.Get("/api/v1/does-not-exist").ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)
	c.Get("/api/v1/auth/login").ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)
	c.Post("/api/v1/health").ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)
	c.Get("/api/v1").ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)

	// 未认证：401 login_required。
	c.Post("/api/v1/auth/me").ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)
	c.Post("/api/v1/pats/list").ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)

	// 严格 JSON：未知字段、尾随数据、畸形 JSON、空 body → 422 validation.failed。
	unknown := c.PostJSON("/api/v1/auth/login", map[string]any{"username": "alice", "password": HarnessUserPassword, "role": "admin"})
	p := unknown.ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	if len(p.Errors) == 0 || p.Errors[0].Field != "role" {
		t.Errorf("unknown field errors=%+v", p.Errors)
	}
	trailing := c.Do(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"alice","password":"`+HarnessUserPassword+`"} {"x":1}`), map[string]string{"Content-Type": "application/json"})
	trailing.ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	malformed := c.Do(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":`), map[string]string{"Content-Type": "application/json"})
	malformed.ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	empty := c.Post("/api/v1/auth/login")
	empty.ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	// 类型错误。
	typeErr := c.PostJSON("/api/v1/auth/login", map[string]any{"username": "alice", "password": 12345})
	typeErr.ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)

	// request id 贯穿 problem：自定义 X-Request-Id。
	custom := c.PostJSONHeaders("/api/v1/auth/login", map[string]string{"username": "alice", "password": "WrongPass123"}, map[string]string{"X-Request-Id": "trace-42"})
	pc := custom.ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthInvalidCredentials)
	if pc.RequestID != "trace-42" || pc.Instance != "trace-42" {
		t.Errorf("problem request_id=%q instance=%q want trace-42", pc.RequestID, pc.Instance)
	}
	if got := custom.Header.Get("X-Request-Id"); got != "trace-42" {
		t.Errorf("X-Request-Id header=%q want trace-42", got)
	}

	// 安全响应头。
	if got := res.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options=%q", got)
	}
	if got := res.Header.Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("X-Frame-Options=%q", got)
	}

	// 审计查询的 request_id 与响应头一致（用 admin 查询 login 事件）。
	admin := h.AdminClient()
	q := admin.PostJSONHeaders("/api/v1/audit/query?action=auth.login", nil, map[string]string{"X-Request-Id": "audit-q-1"})
	q.ExpectStatus(t, http.StatusOK)
	if got := q.Header.Get("X-Request-Id"); got != "audit-q-1" {
		t.Errorf("audit query X-Request-Id=%q", got)
	}
	var page struct {
		Items []struct {
			RequestID string `json:"request_id"`
		} `json:"items"`
	}
	q.Decode(t, &page)
	for _, it := range page.Items {
		if it.RequestID == "audit-q-1" {
			t.Error("audit/query itself must not create audit events")
		}
	}
}

// ---------------- SPA 静态服务 ----------------

func TestSPAStaticServing(t *testing.T) {
	dist := t.TempDir()
	if err := os.WriteFile(dist+"/index.html", []byte("<!doctype html><title>feedstock</title><div id=root></div>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dist+"/assets", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dist+"/assets/app.js", []byte("console.log('ok')"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := NewHarnessWithConfig(t, func(cfg *app.Config) { cfg.WebDistDir = dist })
	c := h.NewClient()

	root := c.Get("/")
	root.ExpectStatus(t, http.StatusOK)
	if !strings.Contains(root.Text(), "feedstock") {
		t.Errorf("root body=%q", root.Text())
	}
	js := c.Get("/assets/app.js")
	js.ExpectStatus(t, http.StatusOK)
	if !strings.Contains(js.Header.Get("Content-Type"), "javascript") {
		t.Errorf("js content-type=%q", js.Header.Get("Content-Type"))
	}
	// SPA history fallback。
	spa := c.Get("/discover/projects/123")
	spa.ExpectStatus(t, http.StatusOK)
	if !strings.Contains(spa.Text(), "id=root") {
		t.Errorf("SPA fallback body=%q", spa.Text())
	}
	// 目录穿越不泄露文件。
	trav := c.Get("/..%2f..%2fetc%2fpasswd")
	if trav.Status == http.StatusOK && strings.Contains(trav.Text(), "root:") {
		t.Error("path traversal must not serve arbitrary files")
	}
}
