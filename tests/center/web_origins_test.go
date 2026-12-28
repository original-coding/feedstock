package center

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/auth"
)

// 中心证书 SAN 中的其他地址（域名或 IP）也是允许的浏览器 Origin：登录、OAuth 授权与换票
// 均按 Origin/redirect_uri 独立校验；每个 Origin 使用各自 host-only 的会话与刷新 cookie。
func TestMultipleWebOriginsAllowBrowserLoginAndOAuth(t *testing.T) {
	h := NewHarness(t)
	h.SeedUser("alice", "Alice")

	altOrigin := "https://center.feedstock.internal:9043"
	h.Cfg.WebOrigins = []string{h.Cfg.WebOrigin, altOrigin}

	// 主 origin 之外，证书 SAN 推导出的 origin 也能登录。
	c := h.NewClient()
	login := c.PostJSONHeaders("/api/v1/auth/login", map[string]string{
		"username": "alice", "password": HarnessUserPassword,
	}, map[string]string{"Origin": altOrigin})
	login.ExpectStatus(t, http.StatusOK)

	// 错误 origin 仍然被拒绝。
	bad := h.NewClient().PostJSONHeaders("/api/v1/auth/login", map[string]string{
		"username": "alice", "password": HarnessUserPassword,
	}, map[string]string{"Origin": "https://evil.example"})
	bad.ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthForbidden)

	// OAuth 授权与换票接受同一备用 origin 的 redirect_uri。
	altRedirect := altOrigin + "/oauth/callback"
	verifier, challenge, state := h.PKCE()
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", auth.OAuthClientID)
	q.Set("redirect_uri", altRedirect)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("state", state)
	authRes := c.Get("/api/v1/oauth/authorize?" + q.Encode())
	authRes.ExpectStatus(t, http.StatusFound)
	loc := authRes.Header.Get("Location")
	if !strings.HasPrefix(loc, altRedirect+"?") {
		t.Fatalf("authorize Location=%q want prefix %q", loc, altRedirect+"?")
	}
	locURL, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("parse authorize Location: %v", err)
	}
	if got := locURL.Query().Get("state"); got != state {
		t.Fatalf("state=%q want %q", got, state)
	}
	code := locURL.Query().Get("code")
	if code == "" {
		t.Fatal("missing authorization code")
	}

	tokenRes := c.PostFormHeadersForTest("/api/v1/oauth/token", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {auth.OAuthClientID},
		"redirect_uri":  {altRedirect},
		"code_verifier": {verifier},
	}, map[string]string{"Origin": altOrigin})
	tokenRes.ExpectStatus(t, http.StatusOK)
}
