// Package center 是中心后端的集成测试包（真实 PostgreSQL + TLS httptest + 真实 HTTP）。
//
// 本文件（harness_test.go）是 T04 提供给 T05/T06 复用的测试 harness；T05/T06 只新增
// 自己的 *_test.go 文件（同 package center），不要修改本文件，也无需改动 harness。
// 用法与可用辅助见 tests/center/README.md。需要真实数据库：设置 TEST_DATABASE_URL，
// 或直接运行 tests/center/run.sh（自动启动临时 pgvector 容器）。
package center

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/auth"
	"github.com/original-coding/feedstock/src/core/model"
	"github.com/original-coding/feedstock/src/core/policy"
	"github.com/original-coding/feedstock/src/core/store"
	centerhttp "github.com/original-coding/feedstock/src/surfaces/http"
)

// Harness 中预置账号的固定凭据与配置（仅测试用；不要用于生产）。
const (
	// HarnessAdminUsername 是 bootstrap 创建的预置管理员用户名（与默认配置一致）。
	HarnessAdminUsername = "admin"
	// HarnessAdminInitialPassword 是 harness bootstrap 使用的初始密码（首次登录必须修改）。
	HarnessAdminInitialPassword = "InitAdmin123"
	// HarnessAdminPassword 是 harness 完成首次改密后 admin 的密码。
	HarnessAdminPassword = "AdminPass123"
	// HarnessUserPassword 是 SeedUser 创建用户的密码（无需改密，可直接登录）。
	HarnessUserPassword = "UserPass123"
	// HarnessJWTSecret 是 harness 使用的 JWT HS256 密钥（≥32 字符）。
	HarnessJWTSecret = "harness-jwt-secret-0123456789abcdef0123456789"
)

// Harness 封装一次测试所需的真实 PostgreSQL、TLS HTTP 服务、bootstrap admin、
// fake Embedder 与常用 seed/HTTP 辅助。每个测试调用 NewHarness(t) 会清空全部业务表
// 并重新 bootstrap，因此测试之间相互隔离；不要与 t.Parallel() 同用。
type Harness struct {
	T *testing.T

	Cfg      *app.Config
	Pool     *pgxpool.Pool
	Clock    *app.FakeClock
	Audit    *audit.Writer
	Policy   *policy.Engine
	Embedder *FakeEmbedder
	Deps     *app.Deps
	Server   *centerhttp.Server
	HTTP     *httptest.Server
	BaseURL  string

	// AdminUser 是 bootstrap 创建的预置 admin（初始状态 password_change_required=true）。
	AdminUser model.User
	// AdminInitialPassword / AdminPassword / AdminPasswordFile 与 Cfg 对应，便于测试。
	AdminInitialPassword string
	AdminPassword        string
	AdminPasswordFile    string
}

// NewHarness 使用标准测试配置创建 harness。
func NewHarness(t *testing.T) *Harness {
	return NewHarnessWithConfig(t, nil)
}

// NewHarnessWithConfig 允许在启动前调整 *app.Config（例如缩短 TTL 以测试过期、
// 设置 ClockOffset、设置 WebDistDir 以测试 SPA、或设置 ClockOffset 测试时钟偏移）。
// WebOrigin 会在 TLS 服务启动后被覆盖为 httptest 的 URL（用于 Origin 校验与 OAuth
// redirect_uri）；如需自定义 Origin 不可覆盖。
func NewHarnessWithConfig(t *testing.T, mutate func(cfg *app.Config)) *Harness {
	t.Helper()
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if strings.TrimSpace(dbURL) == "" {
		t.Skip("TEST_DATABASE_URL is not set; run tests/center/run.sh or set TEST_DATABASE_URL to a disposable PostgreSQL+pgvector database")
	}

	cfg := app.DefaultConfig()
	cfg.DatabaseURL = dbURL
	cfg.JWTSecret = HarnessJWTSecret
	cfg.WebOrigin = "https://127.0.0.1:1" // 占位；TLS 服务启动后改为实际 URL
	cfg.WebDistDir = filepath.Join(t.TempDir(), "dist")
	cfg.AdminUsername = HarnessAdminUsername
	cfg.AdminInitialPassword = HarnessAdminInitialPassword
	cfg.AdminPasswordFile = filepath.Join(t.TempDir(), "admin-initial-password")
	cfg.CookieSecure = true
	cfg.LogLevel = "error"
	if mutate != nil {
		mutate(cfg)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	pool, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		t.Fatalf("harness: connect database: %v", err)
	}
	if _, err := store.Migrate(ctx, pool); err != nil {
		pool.Close()
		t.Fatalf("harness: migrate: %v", err)
	}
	if err := store.ResetForTests(ctx, pool); err != nil {
		pool.Close()
		t.Fatalf("harness: reset database: %v", err)
	}

	clock := app.NewFakeClock(time.Now().UTC().Truncate(time.Second).Add(cfg.ClockOffset))
	var logOut io.Writer = io.Discard
	if os.Getenv("CENTER_TEST_DEBUG") != "" {
		logOut = os.Stderr
	}
	logger := slog.New(slog.NewTextHandler(logOut, &slog.HandlerOptions{Level: slog.LevelDebug}))
	auditWriter := audit.NewWriter(pool, clock, logger)
	embedder := NewFakeEmbedder()
	deps := &app.Deps{
		Config:   cfg,
		Pool:     pool,
		Clock:    clock,
		Audit:    auditWriter,
		Policy:   policy.NewEngine(),
		Embedder: embedder,
		Logger:   logger,
	}
	server := centerhttp.New(deps)
	ts := httptest.NewTLSServer(server.Handler())
	cfg.WebOrigin = ts.URL

	h := &Harness{
		T:                    t,
		Cfg:                  cfg,
		Pool:                 pool,
		Clock:                clock,
		Audit:                auditWriter,
		Policy:               deps.Policy,
		Embedder:             embedder,
		Deps:                 deps,
		Server:               server,
		HTTP:                 ts,
		BaseURL:              ts.URL,
		AdminInitialPassword: HarnessAdminInitialPassword,
		AdminPassword:        HarnessAdminPassword,
		AdminPasswordFile:    cfg.AdminPasswordFile,
	}

	// 首次部署 bootstrap（创建 admin，写初始密码文件）。
	if _, err := auth.BootstrapAdmin(ctx, pool, clock, cfg, logger); err != nil {
		ts.Close()
		pool.Close()
		t.Fatalf("harness: bootstrap admin: %v", err)
	}
	h.AdminUser = h.UserByUsername(HarnessAdminUsername)

	t.Cleanup(func() {
		ts.Close()
		pool.Close()
	})
	return h
}

// ResetDatabase 清空全部业务表（不重新 bootstrap）。可用于测试 bootstrap/首次启动等
// 需要从“空库”开始的场景；之后可再次调用 auth.BootstrapAdmin 或自行 seed。
func (h *Harness) ResetDatabase() {
	h.T.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := store.ResetForTests(ctx, h.Pool); err != nil {
		h.T.Fatalf("harness: reset database: %v", err)
	}
}

// ---------------- 时间与 URL ----------------

// Now 返回 harness 时钟当前时间。
func (h *Harness) Now() time.Time { return h.Clock.Now() }

// Advance 推进 harness 时钟（用于 token/心跳/授权/ticket 过期测试）。
func (h *Harness) Advance(d time.Duration) { h.Clock.Advance(d) }

// URL 返回绝对 URL：path 为 / 开头时拼在 BaseURL 后。
func (h *Harness) URL(path string) string {
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return path
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return h.BaseURL + path
}

// API 返回 /api/v1 下的绝对 URL。
func (h *Harness) API(path string) string {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return h.BaseURL + "/api/v1" + path
}

// RedirectURI 返回 OAuth redirect_uri（WEB_ORIGIN + /oauth/callback）。
func (h *Harness) RedirectURI() string { return h.Cfg.WebOrigin + "/oauth/callback" }

// ---------------- FakeEmbedder ----------------

// FakeEmbedder 是 app.Embedder 的可控测试替身。默认返回维数 Dimension 的确定性
// 单位向量（按文本 SHA-256 生成）；T05 可通过 EmbedFunc 注入自定义向量或错误。
type FakeEmbedder struct {
	mu           sync.Mutex
	ModelID      string
	ModelVersion string
	Dimension    int
	// EmbedFunc 非 nil 时优先使用；可返回 app.ErrEmbeddingUnavailable 模拟 503。
	EmbedFunc func(ctx context.Context, texts []string) (app.EmbedResult, error)
	Calls     int
	LastTexts []string
}

// NewFakeEmbedder 构造默认 fake embedder（model_id=fake-model, model_version=v1, dimension=8）。
func NewFakeEmbedder() *FakeEmbedder {
	return &FakeEmbedder{ModelID: "fake-model", ModelVersion: "v1", Dimension: 8}
}

// Embed 实现 app.Embedder。
func (f *FakeEmbedder) Embed(ctx context.Context, texts []string) (app.EmbedResult, error) {
	f.mu.Lock()
	f.Calls++
	f.LastTexts = append([]string(nil), texts...)
	fn := f.EmbedFunc
	dim := f.Dimension
	mid, mver := f.ModelID, f.ModelVersion
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, texts)
	}
	if dim <= 0 {
		dim = 8
	}
	vecs := make([][]float32, len(texts))
	for i, text := range texts {
		sum := sha256.Sum256([]byte(text))
		vec := make([]float32, dim)
		var norm float64
		for j := range vec {
			v := float64(sum[j%len(sum)]) / 255.0
			vec[j] = float32(v)
			norm += v * v
		}
		if norm > 0 {
			n := math.Sqrt(norm)
			for j := range vec {
				vec[j] = float32(float64(vec[j]) / n)
			}
		}
		vecs[i] = vec
	}
	return app.EmbedResult{ModelID: mid, ModelVersion: mver, Dimension: dim, Vectors: vecs}, nil
}

// SetEmbedFunc 设置自定义 embedding 行为（并发安全）。
func (f *FakeEmbedder) SetEmbedFunc(fn func(ctx context.Context, texts []string) (app.EmbedResult, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.EmbedFunc = fn
}

// CallCount 返回 Embed 被调用次数。
func (f *FakeEmbedder) CallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Calls
}

// ---------------- HTTP Client / Result ----------------

// Client 是带独立 cookie jar 的测试 HTTP 客户端。Token 非空时自动加
// Authorization: Bearer。默认不跟随重定向（便于断言 302 Location）。
type Client struct {
	H     *Harness
	HTTP  *http.Client
	Token string
}

// NewClient 返回新的未认证客户端（独立 cookie jar）。
func (h *Harness) NewClient() *Client {
	jar, _ := cookiejar.New(nil)
	tr := h.HTTP.Client().Transport.(*http.Transport).Clone()
	return &Client{
		H: h,
		HTTP: &http.Client{
			Transport: tr,
			Jar:       jar,
			Timeout:   30 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// Result 是一次 HTTP 调用的结果。
type Result struct {
	Status  int
	Header  http.Header
	Body    []byte
	Cookies []*http.Cookie
}

// Text 返回响应体字符串。
func (r *Result) Text() string { return string(r.Body) }

// Decode 将 JSON 响应体解码到 dst；失败则测试失败。
func (r *Result) Decode(t *testing.T, dst any) {
	t.Helper()
	if err := json.Unmarshal(r.Body, dst); err != nil {
		t.Fatalf("decode response JSON: %v\nstatus=%d body=%s", err, r.Status, r.Text())
	}
}

// ExpectStatus 断言状态码。
func (r *Result) ExpectStatus(t *testing.T, want int) *Result {
	t.Helper()
	if r.Status != want {
		t.Fatalf("unexpected status: got %d want %d\nbody=%s", r.Status, want, r.Text())
	}
	return r
}

// Problem 解析 problem+json 响应体。
func (r *Result) Problem(t *testing.T) apperr.Problem {
	t.Helper()
	var p apperr.Problem
	if err := json.Unmarshal(r.Body, &p); err != nil {
		t.Fatalf("decode problem JSON: %v\nstatus=%d body=%s", err, r.Status, r.Text())
	}
	return p
}

// ExpectProblem 断言响应是符合 spec/errors.md 的 problem+json：状态码、code、type、
// request_id 非空且 instance == request_id、Content-Type 为 application/problem+json。
func (r *Result) ExpectProblem(t *testing.T, wantStatus int, wantCode string) apperr.Problem {
	t.Helper()
	if r.Status != wantStatus {
		t.Fatalf("unexpected problem status: got %d want %d\nbody=%s", r.Status, wantStatus, r.Text())
	}
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
		t.Fatalf("unexpected Content-Type %q for error response", ct)
	}
	p := r.Problem(t)
	if p.Code != wantCode {
		t.Fatalf("unexpected error code: got %q want %q (title=%q detail=%q)", p.Code, wantCode, p.Title, p.Detail)
	}
	if p.Type != "urn:feedstock:error:"+wantCode {
		t.Errorf("problem type=%q want urn:feedstock:error:%s", p.Type, wantCode)
	}
	if p.Status != wantStatus {
		t.Errorf("problem body status=%d want %d", p.Status, wantStatus)
	}
	if p.Title == "" {
		t.Errorf("problem title is empty")
	}
	if p.RequestID == "" {
		t.Errorf("problem request_id is empty")
	}
	if p.Instance != p.RequestID {
		t.Errorf("problem instance=%q must equal request_id=%q", p.Instance, p.RequestID)
	}
	if rid := r.Header.Get("X-Request-Id"); rid == "" || rid != p.RequestID {
		t.Errorf("X-Request-Id header=%q must equal problem request_id=%q", rid, p.RequestID)
	}
	return p
}

// Cookie 返回指定名称的 Set-Cookie（未设置返回 nil）。
func (r *Result) Cookie(name string) *http.Cookie {
	for _, c := range r.Cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// Do 发送任意请求。path 可为相对路径（自动拼 BaseURL）或绝对 URL；headers 可覆盖
// 默认头（如 Origin、X-Request-Id、X-Feedstock-Connector-Token、Authorization）。
func (c *Client) Do(method, path string, body io.Reader, headers map[string]string) *Result {
	c.H.T.Helper()
	u := path
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		u = c.H.URL(path)
	}
	req, err := http.NewRequest(method, u, body)
	if err != nil {
		c.H.T.Fatalf("build request %s %s: %v", method, path, err)
	}
	authSet := false
	for k, v := range headers {
		req.Header.Set(k, v)
		if strings.EqualFold(k, "Authorization") {
			authSet = true
		}
	}
	if c.Token != "" && !authSet {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		c.H.T.Fatalf("request %s %s failed: %v", method, path, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		c.H.T.Fatalf("read response %s %s: %v", method, path, err)
	}
	return &Result{Status: resp.StatusCode, Header: resp.Header.Clone(), Body: b, Cookies: resp.Cookies()}
}

// Post 发送空 body 的 POST。
func (c *Client) Post(path string) *Result {
	return c.Do(http.MethodPost, path, nil, nil)
}

// PostHeaders 发送空 body 的 POST 并附加请求头。
func (c *Client) PostHeaders(path string, headers map[string]string) *Result {
	return c.Do(http.MethodPost, path, nil, headers)
}

// Get 发送 GET。
func (c *Client) Get(path string) *Result {
	return c.Do(http.MethodGet, path, nil, nil)
}

// GetHeaders 发送带附加头的 GET。
func (c *Client) GetHeaders(path string, headers map[string]string) *Result {
	return c.Do(http.MethodGet, path, nil, headers)
}

// PostJSON 发送 JSON body 的 POST。body 为 nil 时发送空 body。
func (c *Client) PostJSON(path string, body any) *Result {
	return c.PostJSONHeaders(path, body, nil)
}

// PostJSONHeaders 发送 JSON body 的 POST 并附加请求头。
func (c *Client) PostJSONHeaders(path string, body any, headers map[string]string) *Result {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			c.H.T.Fatalf("marshal request body: %v", err)
		}
		rdr = bytes.NewReader(b)
	}
	h := map[string]string{}
	for k, v := range headers {
		h[k] = v
	}
	if _, ok := h["Content-Type"]; !ok && body != nil {
		h["Content-Type"] = "application/json"
	}
	return c.Do(http.MethodPost, path, rdr, h)
}

// PostForm 发送 application/x-www-form-urlencoded 的 POST。
func (c *Client) PostForm(path string, values url.Values) *Result {
	return c.Do(http.MethodPost, path, strings.NewReader(values.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
	})
}

// Login 调用 POST /auth/login。
func (c *Client) Login(username, password string) *Result {
	return c.PostJSON("/api/v1/auth/login", map[string]string{"username": username, "password": password})
}

// Logout 调用 POST /auth/logout。
func (c *Client) Logout() *Result {
	return c.Post("/api/v1/auth/logout")
}

// Me 调用 POST /auth/me。
func (c *Client) Me() *Result {
	return c.Post("/api/v1/auth/me")
}

// ---------------- OAuth / 登录辅助 ----------------

// PKCE 生成一组 code_verifier / S256 code_challenge / state。
func (h *Harness) PKCE() (verifier, challenge, state string) {
	h.T.Helper()
	v, err := auth.GeneratePKCEVerifier()
	if err != nil {
		h.T.Fatalf("generate PKCE verifier: %v", err)
	}
	return v, auth.PKCEChallengeS256(v), "state-" + uuid.NewString()
}

// AuthorizeURL 构造 /oauth/authorize URL。
func (h *Harness) AuthorizeURL(verifier, state string) string {
	challenge := auth.PKCEChallengeS256(verifier)
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", auth.OAuthClientID)
	q.Set("redirect_uri", h.RedirectURI())
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("state", state)
	return "/api/v1/oauth/authorize?" + q.Encode()
}

// LoginSession 使用用户名/密码登录并返回带 session cookie 的客户端（不换 OAuth token）。
func (h *Harness) LoginSession(username, password string) *Client {
	h.T.Helper()
	c := h.NewClient()
	c.Login(username, password).ExpectStatus(h.T, http.StatusOK)
	return c
}

// OAuthCode 在已登录的 session 客户端上执行 PKCE /oauth/authorize，返回授权码、
// verifier 与 state。断言 302 且 Location 带 code/state 且 state 一致。
func (h *Harness) OAuthCode(c *Client) (code, verifier, state string) {
	h.T.Helper()
	verifier, _, state = h.PKCE()
	res := c.Get(h.AuthorizeURL(verifier, state))
	if res.Status != http.StatusFound {
		h.T.Fatalf("oauth authorize: got status %d want 302\nbody=%s", res.Status, res.Text())
	}
	loc := res.Header.Get("Location")
	u, err := url.Parse(loc)
	if err != nil {
		h.T.Fatalf("oauth authorize: invalid Location %q: %v", loc, err)
	}
	if got := u.Query().Get("state"); got != state {
		h.T.Fatalf("oauth authorize: state=%q want %q", got, state)
	}
	code = u.Query().Get("code")
	if code == "" {
		h.T.Fatalf("oauth authorize: missing code in Location %q", loc)
	}
	return code, verifier, state
}

// OAuthExchangeFull 用授权码 + verifier 换取 access token，设置 c.Token，并返回原始
// Result（含 Set-Cookie feedstock_refresh）与 refresh 明文（仅测试断言用）。
func (h *Harness) OAuthExchangeFull(c *Client, code, verifier string) (*Result, string) {
	h.T.Helper()
	res := c.PostForm("/api/v1/oauth/token", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {auth.OAuthClientID},
		"redirect_uri":  {h.RedirectURI()},
		"code_verifier": {verifier},
	})
	res.ExpectStatus(h.T, http.StatusOK)
	var body struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int    `json:"expires_in"`
	}
	res.Decode(h.T, &body)
	if body.AccessToken == "" || body.TokenType != "Bearer" || body.ExpiresIn <= 0 {
		h.T.Fatalf("unexpected token response: %s", res.Text())
	}
	c.Token = body.AccessToken
	refresh := ""
	if ck := res.Cookie("feedstock_refresh"); ck != nil {
		refresh = ck.Value
	}
	return res, refresh
}

// OAuthExchange 用授权码 + verifier 换取 access token，设置 c.Token 并返回 token。
func (h *Harness) OAuthExchange(c *Client, code, verifier string) string {
	h.T.Helper()
	h.OAuthExchangeFull(c, code, verifier)
	return c.Token
}

// LoginAs 完成“密码登录 → OAuth PKCE 换 access token”，返回带 Bearer 的客户端
// （cookie jar 中同时保留 session 与 refresh cookie）。
func (h *Harness) LoginAs(username, password string) *Client {
	h.T.Helper()
	c := h.LoginSession(username, password)
	code, verifier, _ := h.OAuthCode(c)
	h.OAuthExchange(c, code, verifier)
	return c
}

// AdminClient 返回已激活的 admin 客户端（Bearer）：若 admin 仍需首次改密，则用初始
// 密码登录、改为 HarnessAdminPassword，再走 OAuth；否则直接用 HarnessAdminPassword。
func (h *Harness) AdminClient() *Client {
	h.T.Helper()
	var required bool
	if err := h.Pool.QueryRow(context.Background(), `SELECT password_change_required FROM users WHERE username = $1`, HarnessAdminUsername).Scan(&required); err != nil {
		h.T.Fatalf("query admin state: %v", err)
	}
	if required {
		c := h.LoginSession(HarnessAdminUsername, h.AdminInitialPassword)
		res := c.PostJSON("/api/v1/auth/password", map[string]string{
			"current_password": h.AdminInitialPassword,
			"new_password":     h.AdminPassword,
		})
		res.ExpectStatus(h.T, http.StatusNoContent)
		// 改密结束全部登录会话（T07 A4）：必须用新密码重新登录后才能走 OAuth。
		c = h.LoginSession(HarnessAdminUsername, h.AdminPassword)
		code, verifier, _ := h.OAuthCode(c)
		h.OAuthExchange(c, code, verifier)
		return c
	}
	return h.LoginAs(HarnessAdminUsername, h.AdminPassword)
}

// UserClient 以 SeedUser 创建的用户（密码 HarnessUserPassword）登录并返回 Bearer 客户端。
func (h *Harness) UserClient(username string) *Client {
	h.T.Helper()
	return h.LoginAs(username, HarnessUserPassword)
}

// UserByUsername 按用户名读取用户（测试断言用）。
func (h *Harness) UserByUsername(username string) model.User {
	h.T.Helper()
	var u model.User
	err := h.Pool.QueryRow(context.Background(), `
SELECT user_id, username, display_name, password_hash, is_admin, enabled, password_change_required, created_at, updated_at
FROM users WHERE username = $1`, username).
		Scan(&u.UserID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.IsAdmin, &u.Enabled, &u.PasswordChangeRequired, &u.CreatedAt, &u.UpdatedAt)
	if err != nil {
		h.T.Fatalf("query user %q: %v", username, err)
	}
	u.CreatedAt = u.CreatedAt.UTC()
	u.UpdatedAt = u.UpdatedAt.UTC()
	return u
}

// ---------------- Seed 辅助（SQL 级） ----------------

// SeedUser 直接插入一个已启用、无需改密的普通用户，密码为 HarnessUserPassword。
func (h *Harness) SeedUser(username, displayName string) model.User {
	h.T.Helper()
	return h.seedUser(username, displayName, false)
}

// SeedAdmin 直接插入一个已启用、无需改密的额外管理员用户，密码为 HarnessUserPassword。
func (h *Harness) SeedAdmin(username, displayName string) model.User {
	h.T.Helper()
	return h.seedUser(username, displayName, true)
}

func (h *Harness) seedUser(username, displayName string, isAdmin bool) model.User {
	h.T.Helper()
	hash, err := auth.HashPassword(HarnessUserPassword)
	if err != nil {
		h.T.Fatalf("hash seed password: %v", err)
	}
	now := app.NowUTC(h.Clock)
	u := model.User{
		UserID: uuid.New(), Username: username, DisplayName: displayName, PasswordHash: hash,
		IsAdmin: isAdmin, Enabled: true, PasswordChangeRequired: false, CreatedAt: now, UpdatedAt: now,
	}
	_, err = h.Pool.Exec(context.Background(), `
INSERT INTO users (user_id, username, display_name, password_hash, is_admin, enabled, password_change_required, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, true, false, $6, $6)`,
		u.UserID, u.Username, u.DisplayName, u.PasswordHash, u.IsAdmin, now)
	if err != nil {
		h.T.Fatalf("seed user %q: %v", username, err)
	}
	return u
}

// SeedConnector 为 ownerID 插入一个连接器，返回连接器模型与凭据明文
// （fsc_ + 32B base64url；数据库只存哈希）。初始 last_seen_at 为 NULL（离线）。
func (h *Harness) SeedConnector(ownerID uuid.UUID) (model.Connector, string) {
	h.T.Helper()
	credential, err := auth.GenerateToken(auth.ConnectorPrefix)
	if err != nil {
		h.T.Fatalf("generate connector credential: %v", err)
	}
	now := app.NowUTC(h.Clock)
	id := uuid.New()
	hash := auth.HashToken(credential)
	_, err = h.Pool.Exec(context.Background(), `
INSERT INTO connectors (connector_id, owner_id, credential_hash, credential_created_at, created_at, updated_at)
VALUES ($1, $2, $3, $4, $4, $4)`, id, ownerID, hash, now)
	if err != nil {
		h.T.Fatalf("seed connector: %v", err)
	}
	var displayName string
	if err := h.Pool.QueryRow(context.Background(), `SELECT display_name FROM users WHERE user_id = $1`, ownerID).Scan(&displayName); err != nil {
		h.T.Fatalf("seed connector: load owner: %v", err)
	}
	return model.Connector{
		ConnectorID: id, OwnerID: ownerID, Owner: model.UserRef{UserID: ownerID, DisplayName: displayName},
		CredentialHash: &hash, CredentialCreatedAt: &now, Online: false, CreatedAt: now, UpdatedAt: now,
	}, credential
}

// TouchConnector 更新连接器 last_seen_at（用于测试在线/离线边界）。
func (h *Harness) TouchConnector(connectorID uuid.UUID, at time.Time) {
	h.T.Helper()
	if _, err := h.Pool.Exec(context.Background(), `UPDATE connectors SET last_seen_at = $2 WHERE connector_id = $1`, connectorID, at.UTC()); err != nil {
		h.T.Fatalf("touch connector: %v", err)
	}
}

// SeedProjectSpec 是 SeedProject 的输入；零值字段使用默认值。
type SeedProjectSpec struct {
	ConnectorID       uuid.UUID
	OwnerID           uuid.UUID
	Name              string
	Summary           string
	Tags              []string
	MaxClassification string // 默认 L2
	Discoverability   string // 默认 public
	SnapshotHash      string // 默认按名称生成的 64 位十六进制
	UpdatedAt         time.Time
}

// SeedProject 直接插入项目（不写嵌入、不写审计）。返回项目模型。
func (h *Harness) SeedProject(spec SeedProjectSpec) model.Project {
	h.T.Helper()
	if spec.ConnectorID == uuid.Nil || spec.OwnerID == uuid.Nil || spec.Name == "" {
		h.T.Fatalf("SeedProject: ConnectorID, OwnerID and Name are required")
	}
	if spec.Summary == "" {
		spec.Summary = "summary of " + spec.Name
	}
	if spec.MaxClassification == "" {
		spec.MaxClassification = model.ClassificationL2
	}
	if spec.Discoverability == "" {
		spec.Discoverability = model.DiscoverabilityPublic
	}
	if spec.SnapshotHash == "" {
		sum := sha256.Sum256([]byte("snapshot:" + spec.Name))
		spec.SnapshotHash = hex.EncodeToString(sum[:])
	}
	now := app.NowUTC(h.Clock)
	updated := spec.UpdatedAt
	if updated.IsZero() {
		updated = now
	} else {
		updated = updated.UTC().Truncate(time.Second)
	}
	tags := spec.Tags
	if tags == nil {
		tags = []string{}
	}
	p := model.Project{
		ProjectID: uuid.New(), ConnectorID: spec.ConnectorID, ProjectName: spec.Name, OwnerID: spec.OwnerID,
		Summary: spec.Summary, Tags: tags, ProjectMaxClassification: spec.MaxClassification,
		Discoverability: spec.Discoverability, CurrentSnapshotHash: &spec.SnapshotHash,
		CreatedAt: now, UpdatedAt: updated,
	}
	_, err := h.Pool.Exec(context.Background(), `
INSERT INTO projects (project_id, connector_id, project_name, owner_id, summary, tags, project_max_classification, discoverability, current_snapshot_hash, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		p.ProjectID, p.ConnectorID, p.ProjectName, p.OwnerID, p.Summary, p.Tags, p.ProjectMaxClassification,
		p.Discoverability, spec.SnapshotHash, p.CreatedAt, p.UpdatedAt)
	if err != nil {
		h.T.Fatalf("seed project %q: %v", spec.Name, err)
	}
	return p
}

// SeedFileSpec 是 SeedFile 的输入；零值字段使用默认值。
type SeedFileSpec struct {
	ProjectID       uuid.UUID
	Path            string
	Summary         string
	Classification  string // 默认 L2
	Discoverability string // 默认 public
	ContentHash     string // 默认按 path 生成的 64 位十六进制
	Present         *bool  // 默认 true
	UpdatedAt       time.Time
}

// SeedFile 直接插入文件（不写版本/嵌入/审计）。返回文件模型。
func (h *Harness) SeedFile(spec SeedFileSpec) model.File {
	h.T.Helper()
	if spec.ProjectID == uuid.Nil || spec.Path == "" {
		h.T.Fatalf("SeedFile: ProjectID and Path are required")
	}
	if spec.Summary == "" {
		spec.Summary = "summary of " + spec.Path
	}
	if spec.Classification == "" {
		spec.Classification = model.ClassificationL2
	}
	if spec.Discoverability == "" {
		spec.Discoverability = model.DiscoverabilityPublic
	}
	if spec.ContentHash == "" {
		sum := sha256.Sum256([]byte("content:" + spec.Path))
		spec.ContentHash = hex.EncodeToString(sum[:])
	}
	present := true
	if spec.Present != nil {
		present = *spec.Present
	}
	now := app.NowUTC(h.Clock)
	updated := spec.UpdatedAt
	if updated.IsZero() {
		updated = now
	} else {
		updated = updated.UTC().Truncate(time.Second)
	}
	f := model.File{
		FileID: uuid.New(), ProjectID: spec.ProjectID, Path: spec.Path, Summary: spec.Summary,
		Classification: spec.Classification, Discoverability: spec.Discoverability,
		ContentHash: spec.ContentHash, Present: present, CreatedAt: now, UpdatedAt: updated,
	}
	_, err := h.Pool.Exec(context.Background(), `
INSERT INTO files (file_id, project_id, path, summary, classification, discoverability, content_hash, present, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		f.FileID, f.ProjectID, f.Path, f.Summary, f.Classification, f.Discoverability, f.ContentHash, f.Present, f.CreatedAt, f.UpdatedAt)
	if err != nil {
		h.T.Fatalf("seed file %q: %v", spec.Path, err)
	}
	return f
}

// SeedGroup 直接插入用户组（owner 不会自动成为成员）。
func (h *Harness) SeedGroup(name string, ownerID uuid.UUID) model.Group {
	h.T.Helper()
	now := app.NowUTC(h.Clock)
	g := model.Group{GroupID: uuid.New(), Name: name, OwnerID: ownerID, CreatedAt: now, UpdatedAt: now}
	if _, err := h.Pool.Exec(context.Background(), `INSERT INTO groups (group_id, name, owner_id, created_at, updated_at) VALUES ($1, $2, $3, $4, $4)`,
		g.GroupID, g.Name, g.OwnerID, now); err != nil {
		h.T.Fatalf("seed group %q: %v", name, err)
	}
	var displayName string
	if err := h.Pool.QueryRow(context.Background(), `SELECT display_name FROM users WHERE user_id = $1`, ownerID).Scan(&displayName); err != nil {
		h.T.Fatalf("seed group: load owner: %v", err)
	}
	g.Owner = model.UserRef{UserID: ownerID, DisplayName: displayName}
	return g
}

// AddGroupMember 直接将用户加入组。
func (h *Harness) AddGroupMember(groupID, userID uuid.UUID) {
	h.T.Helper()
	if _, err := h.Pool.Exec(context.Background(), `INSERT INTO group_members (group_id, user_id, added_at) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`,
		groupID, userID, app.NowUTC(h.Clock)); err != nil {
		h.T.Fatalf("add group member: %v", err)
	}
}

// RemoveGroupMember 直接将用户移出组（用于测试组授权动态失效）。
func (h *Harness) RemoveGroupMember(groupID, userID uuid.UUID) {
	h.T.Helper()
	if _, err := h.Pool.Exec(context.Background(), `DELETE FROM group_members WHERE group_id = $1 AND user_id = $2`, groupID, userID); err != nil {
		h.T.Fatalf("remove group member: %v", err)
	}
}

// SeedGrantResourceSpec 是 SeedGrant 的资源项。
type SeedGrantResourceSpec struct {
	Type string // "project" 或 "file"
	// ProjectID 必填；Type=project 时资源即该项目。
	ProjectID uuid.UUID
	// FileID 仅 Type=file 时必填。
	FileID *uuid.UUID
	// Classification 默认取项目最高密级（project）或文件密级（file）。
	Classification string
}

// SeedGrantSpec 是 SeedGrant 的输入。
type SeedGrantSpec struct {
	SubjectType      string // 默认 user
	SubjectID        uuid.UUID
	Action           string // 默认 view
	State            string // 默认 active（active/pending/rejected/revoked/expired）
	Purpose          string
	CreatedBy        uuid.UUID  // 默认：user 主体=SubjectID；group 主体=首个资源项目 owner
	RequestedDays    int        // 默认 90
	PendingExpiresAt *time.Time // pending 默认 now+7d（同时写入 expires_at 以便 Grant.expires_at 语义）
	ExpiresAt        *time.Time // active 默认 now+90d；其他状态默认 now
	DecidedAt        *time.Time
	DecidedBy        *uuid.UUID
	Resources        []SeedGrantResourceSpec
}

// SeedGrant 直接插入授权与资源（不写审计、不做业务校验），用于构造可见性/范围场景。
// 默认：active 授权 expires_at=now+90d；pending 授权 pending_expires_at=now+7d 且
// expires_at=同值；rejected/revoked/expired 的 expires_at=now。
func (h *Harness) SeedGrant(spec SeedGrantSpec) model.Grant {
	h.T.Helper()
	if spec.SubjectID == uuid.Nil {
		h.T.Fatalf("SeedGrant: SubjectID is required")
	}
	if len(spec.Resources) == 0 {
		h.T.Fatalf("SeedGrant: at least one resource is required")
	}
	if spec.SubjectType == "" {
		spec.SubjectType = model.SubjectTypeUser
	}
	if spec.Action == "" {
		spec.Action = model.ActionView
	}
	if spec.State == "" {
		spec.State = model.GrantStateActive
	}
	if spec.Purpose == "" {
		spec.Purpose = "test purpose"
	}
	if spec.RequestedDays == 0 {
		spec.RequestedDays = 90
	}
	now := app.NowUTC(h.Clock)

	resources := make([]model.GrantResource, 0, len(spec.Resources))
	for i, rs := range spec.Resources {
		if rs.ProjectID == uuid.Nil {
			h.T.Fatalf("SeedGrant: resource %d ProjectID is required", i)
		}
		r := model.GrantResource{GrantID: uuid.Nil, ResourceType: rs.Type, ProjectID: rs.ProjectID, FileID: rs.FileID, Classification: rs.Classification, Ordinal: i}
		switch rs.Type {
		case model.ResourceTypeProject:
			r.ResourceID = rs.ProjectID
			if r.Classification == "" {
				if err := h.Pool.QueryRow(context.Background(), `SELECT project_max_classification FROM projects WHERE project_id = $1`, rs.ProjectID).Scan(&r.Classification); err != nil {
					h.T.Fatalf("SeedGrant: load project classification: %v", err)
				}
			}
		case model.ResourceTypeFile:
			if rs.FileID == nil || *rs.FileID == uuid.Nil {
				h.T.Fatalf("SeedGrant: file resource %d requires FileID", i)
			}
			r.ResourceID = *rs.FileID
			if r.Classification == "" {
				if err := h.Pool.QueryRow(context.Background(), `SELECT classification FROM files WHERE file_id = $1`, *rs.FileID).Scan(&r.Classification); err != nil {
					h.T.Fatalf("SeedGrant: load file classification: %v", err)
				}
			}
		default:
			h.T.Fatalf("SeedGrant: resource %d has invalid type %q", i, rs.Type)
		}
		resources = append(resources, r)
	}

	if spec.CreatedBy == uuid.Nil {
		if spec.SubjectType == model.SubjectTypeUser {
			spec.CreatedBy = spec.SubjectID
		} else {
			if err := h.Pool.QueryRow(context.Background(), `SELECT owner_id FROM projects WHERE project_id = $1`, spec.Resources[0].ProjectID).Scan(&spec.CreatedBy); err != nil {
				h.T.Fatalf("SeedGrant: default CreatedBy: %v", err)
			}
		}
	}

	var pendingExp, expires *time.Time
	switch spec.State {
	case model.GrantStatePending:
		pe := now.Add(h.Cfg.GrantPendingTTL)
		if spec.PendingExpiresAt != nil {
			pe = spec.PendingExpiresAt.UTC()
		}
		pendingExp = &pe
		ex := pe
		if spec.ExpiresAt != nil {
			ex = spec.ExpiresAt.UTC()
		}
		expires = &ex
	default:
		ex := now
		if spec.State == model.GrantStateActive {
			ex = now.Add(time.Duration(spec.RequestedDays) * 24 * time.Hour)
		}
		if spec.ExpiresAt != nil {
			ex = spec.ExpiresAt.UTC()
		}
		expires = &ex
	}

	grantID := uuid.New()
	tx, err := h.Pool.Begin(context.Background())
	if err != nil {
		h.T.Fatalf("SeedGrant: begin tx: %v", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(context.Background(), `
INSERT INTO grants (grant_id, subject_type, subject_id, action, state, purpose, created_by, requested_days,
                    pending_expires_at, expires_at, decided_at, decided_by, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $13)`,
		grantID, spec.SubjectType, spec.SubjectID, spec.Action, spec.State, spec.Purpose, spec.CreatedBy, spec.RequestedDays,
		pendingExp, expires, spec.DecidedAt, spec.DecidedBy, now); err != nil {
		h.T.Fatalf("SeedGrant: insert grant: %v", err)
	}
	for i := range resources {
		resources[i].GrantID = grantID
		r := resources[i]
		if _, err := tx.Exec(context.Background(), `
INSERT INTO grant_resources (grant_id, resource_type, resource_id, project_id, file_id, classification, ordinal)
VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			grantID, r.ResourceType, r.ResourceID, r.ProjectID, r.FileID, r.Classification, r.Ordinal); err != nil {
			h.T.Fatalf("SeedGrant: insert resource: %v", err)
		}
	}
	if err := tx.Commit(context.Background()); err != nil {
		h.T.Fatalf("SeedGrant: commit: %v", err)
	}
	return model.Grant{
		GrantID: grantID, SubjectType: spec.SubjectType, SubjectID: spec.SubjectID, Action: spec.Action,
		State: spec.State, Purpose: spec.Purpose, CreatedBy: spec.CreatedBy, RequestedDays: spec.RequestedDays,
		PendingExpiresAt: pendingExp, ExpiresAt: expires, DecidedAt: spec.DecidedAt, DecidedBy: spec.DecidedBy,
		CreatedAt: now, UpdatedAt: now, Resources: resources,
	}
}

// AuditEvents 按 action 查询审计表（action 为空表示全部），按 occurred_at, event_id 升序。
// 用于断言审计事件已写入；API 级审计查询见测试用例本身。
func (h *Harness) AuditEvents(action string) []model.AuditEvent {
	h.T.Helper()
	q := `SELECT event_id, occurred_at, actor_type, actor_id, action, resource_type, COALESCE(resource_id, ''),
	             COALESCE(connector_id::text, ''), COALESCE(project_id::text, ''), COALESCE(path, ''),
	             decision, reason, request_id
	      FROM audit_events`
	args := []any{}
	if action != "" {
		q += ` WHERE action = $1`
		args = append(args, action)
	}
	q += ` ORDER BY occurred_at ASC, event_id ASC`
	rows, err := h.Pool.Query(context.Background(), q, args...)
	if err != nil {
		h.T.Fatalf("query audit events: %v", err)
	}
	defer rows.Close()
	out := []model.AuditEvent{}
	for rows.Next() {
		var ev model.AuditEvent
		if err := rows.Scan(&ev.EventID, &ev.OccurredAt, &ev.Actor.Type, &ev.Actor.ID, &ev.Action, &ev.Resource.Type,
			&ev.Resource.ID, &ev.Resource.ConnectorID, &ev.Resource.ProjectID, &ev.Resource.Path,
			&ev.Decision, &ev.Reason, &ev.RequestID); err != nil {
			h.T.Fatalf("scan audit event: %v", err)
		}
		ev.SchemaVersion = "1"
		ev.OccurredAt = ev.OccurredAt.UTC()
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		h.T.Fatalf("iterate audit events: %v", err)
	}
	return out
}
