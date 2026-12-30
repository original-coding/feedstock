# `tests/center` — 中心后端集成测试与可复用 harness

本目录是 Go 集成测试包（`package center`），使用**真实 PostgreSQL + pgvector**、
**TLS httptest** 与**真实 HTTP** 验证中心端点。`harness_test.go` 提供测试 harness，供各测试复用：其他测试只需在本目录新增自己的 `*_test.go`（同 `package center`），**不要修改
`harness_test.go`**，也无需修改本 harness。需要扩展时优先用已有 helper 或在各自测试文件
里加局部 helper。

## 1. 运行

```bash
# 推荐：自动起临时 pgvector 容器（默认端口 55432），跑 go test ./...，结束自动清理
tests/center/run.sh

# 只跑某个/某些测试（参数原样传给 go test）
tests/center/run.sh ./tests/center/ -run TestOAuth -v
tests/center/run.sh ./tests/center/ -run TestPolicyMatrix -v

# 保留临时容器以便排查（容器名与连接串会打印）
tests/center/run.sh --keep-db ./tests/center/

# 使用已有测试库（例如 / 并行时各自一个库/端口）
PG_PORT=55433 tests/center/run.sh ./tests/center/
TEST_DATABASE_URL='postgres://feedstock:feedstock@127.0.0.1:55433/feedstock_test?sslmode=disable' \
  tests/center/run.sh ./tests/center/
```

- `run.sh` 自动 source 当前仓库的 `tmp/.toolchain/env.sh`（Go 1.23.6、GOPROXY、
  GOMODCACHE），并设置 `GOTOOLCHAIN=local`。
- 临时容器以 `fsync=off`、`synchronous_commit=off`、`full_page_writes=off` 启动（库数据一次性使用），
  避免慢盘上每个用例的 `TRUNCATE` 等待落盘；`TEST_DATABASE_URL` 指向的外部库不使用这些设置。
- 未设置 `TEST_DATABASE_URL` 时，`run.sh` 启动唯一命名的临时容器
  `feedstock-pg-<PG_PORT>-<pid>`（默认 `PG_PORT=55432`，镜像 `pgvector/pgvector:pg16`），
  无论测试成败都会删除；`--keep-db` 保留。`--no-db` 强制不启动容器（必须已有
  `TEST_DATABASE_URL`）。
- **并行测试**：请各自使用不同 `PG_PORT`（如分别用 55433、55434）或不同
  数据库（`TEST_DATABASE_URL`）。**不要共用同一个数据库同时跑两套测试**——每个
  `NewHarness` 会清空全部业务表。
- 直接 `go test ./tests/center/` 时若未设置 `TEST_DATABASE_URL`，测试会 **skip** 并提示。
- 需要真实数据库的测试每个约 0.3–1.5s；全量 `./...` 约 30s。

## 2. `NewHarness`

> Web 静态服务：`WEB_DIST_DIR` 指向的磁盘目录存在时优先；不存在时回退构建期嵌入资源（`src/webdist`，`embedweb` tag）；都没有返回 404 problem。默认测试未带 `embedweb`，嵌入分支由 `src/surfaces/http/web_assets_test.go` 用 `fstest.MapFS` 覆盖。

```go
h := center.NewHarness(t)                          // 标准配置
h := center.NewHarnessWithConfig(t, func(cfg *app.Config) {
    cfg.WebDistDir = distDir                       // 测试 SPA（磁盘覆盖；目录不存在时回退嵌入资源）
    cfg.ClockOffset = 2 * time.Minute              // 时钟偏移（E2E 场景）
    cfg.OAuthCodeTTL = time.Second                 // 如确需缩短 TTL（一般用 h.Advance 即可）
})
```

每次调用会：

1. 连接 `TEST_DATABASE_URL`，执行迁移（幂等），**TRUNCATE 全部业务表**；
2. 启动带可注入 `FakeClock` 的真实 `*centerhttp.Server` + `httptest.NewTLSServer`；
3. 用 `HarnessAdminInitialPassword` 执行 `auth.BootstrapAdmin`（写 0600 密码文件）；
4. 注册 `t.Cleanup` 关闭 TLS server 与连接池。

因此 **不要对使用 harness 的测试调用 `t.Parallel()`**（会互相清库）。

### Harness 字段

| 字段 | 说明 |
| --- | --- |
| `h.T` | `*testing.T` |
| `h.Cfg` | `*app.Config`；`WebOrigin` 已设为 httptest TLS URL（`h.BaseURL`），`OAuth redirect_uri = WebOrigin + "/oauth/callback"` |
| `h.Pool` | `*pgxpool.Pool`（可直接 SQL seed/断言） |
| `h.Clock` | `*app.FakeClock`；`h.Now()`、`h.Advance(d)` |
| `h.Audit` | `*audit.Writer`（`h.Audit.Write(ctx, ev)` 等） |
| `h.Embedder` | `*FakeEmbedder`（`h.Deps.Embedder`），见下 |
| `h.Deps` | `*app.Deps`（Config/Pool/Clock/Audit/Policy/Embedder/Logger） |
| `h.Server` / `h.HTTP` / `h.BaseURL` | `*centerhttp.Server` / `*httptest.Server` / TLS URL |
| `h.AdminUser` | bootstrap 的预置 admin（初始状态 `PasswordChangeRequired=true`） |
| `h.AdminInitialPassword` / `h.AdminPassword` / `h.AdminPasswordFile` | 初始密码（`InitAdmin123`）/ 激活后密码（`AdminPass123`）/ 密码文件路径 |

常量：`HarnessAdminUsername="admin"`、`HarnessAdminInitialPassword="InitAdmin123"`、
`HarnessAdminPassword="AdminPass123"`、`HarnessUserPassword="UserPass123"`、
`HarnessJWTSecret`（HS256 测试密钥）。

时间：**测试过期请用 `h.Advance(d)` 推进 FakeClock，不要 sleep**。JWT/session/PAT/
授权/心跳在线/refresh/code 过期都按 `h.Clock` 判断（OAuth 库内部真实时钟仅作二道防线）。

### 客户端与 OAuth/登录辅助

```go
c := h.NewClient()                    // 未认证；独立 cookie jar；不跟随重定向
admin := h.AdminClient()              // 激活 admin（必要时先改密）并完成 OAuth，返回 Bearer 客户端
aliceClient := h.UserClient("alice")  // SeedUser 创建的用户（密码 HarnessUserPassword）登录 + OAuth
sess := h.LoginSession("alice", HarnessUserPassword) // 只登录，拿 session cookie（不换 token）
c := h.LoginAs("alice", HarnessUserPassword)          // 登录 + PKCE OAuth，c.Token 已设置
```

- `h.AdminClient()` 幂等：admin 仍需改密时用 `AdminInitialPassword` 登录、改为
  `AdminPassword`、再 OAuth；否则用 `AdminPassword` 登录。需要“首次登录原始状态”的
  测试请直接用 `h.NewClient().Login(...)` 或 `h.LoginSession(...)`，不要先调用 `AdminClient`。
- 手动 OAuth 流程：
  ```go
  verifier, _, state := h.PKCE()
  res := sess.Get(h.AuthorizeURL(verifier, state))   // 302；Location 含 code/state
  code, verifier, state := h.OAuthCode(sess)         // 一步完成 authorize 并解析 code
  tokenRes, refresh := h.OAuthExchangeFull(sess, code, verifier) // 设置 sess.Token；返回原始 Result 与 refresh 明文
  token := h.OAuthExchange(sess, code, verifier)     // 同上，仅返回 access token
  ```
  `OAuthExchangeFull` 的 `Result` 可断言 `Set-Cookie`（`feedstock_refresh`）属性；
  `refresh` 明文用于重放/轮换测试。要单独携带旧 refresh：用 `h.NewClient().Do(POST,
  "/api/v1/oauth/token", strings.NewReader(form), map[string]string{"Content-Type":
  "application/x-www-form-urlencoded", "Cookie": "feedstock_refresh="+refresh})`。
- 刷新：`sess.PostForm("/api/v1/oauth/token", url.Values{"grant_type":{"refresh_token"},
  "client_id":{"feedstock-web"}})`（从 cookie jar 取 refresh）。
- `Client` 方法：`Do(method, path, body, headers)`、`Get`、`GetHeaders`、`Post`、
  `PostHeaders`、`PostJSON`、`PostJSONHeaders`、`PostForm`、`Login`、`Me`、`Logout`。
  `Token` 非空时自动加 `Authorization: Bearer`（显式 `Authorization` 头优先）。
  `HTTP` 是底层 `*http.Client`（可操作 `HTTP.Jar`）。
- `Result`：`Status`、`Header`、`Body`、`Cookies`；辅助 `Text()`、`Decode(t,&v)`、
  `Problem(t)`、`ExpectStatus(t, want)`、`ExpectProblem(t, wantStatus, wantCode)`（同时断言
  `application/problem+json`、`type`、`request_id`、`instance` 与 `X-Request-Id`）、
  `Cookie(name)`。

示例（可直接套用）：

```go
func TestSomething(t *testing.T) {
    h := NewHarness(t)
    alice := h.SeedUser("alice", "Alice")
    conn, _ := h.SeedConnector(alice.UserID)
    proj := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "demo"})
    f := h.SeedFile(SeedFileSpec{ProjectID: proj.ProjectID, Path: "a.md", Classification: "L2"})
    h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: alice.UserID, Action: "manage_grants",
        Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: proj.ProjectID}}})

    client := h.UserClient("alice")
    res := client.PostJSON("/api/v1/projects/detail?project_id="+proj.ProjectID.String(), nil)
    res.ExpectStatus(t, 200)
}
```

## 3. Seed 辅助（直接 SQL，不写审计/嵌入）

| 方法 | 说明 |
| --- | --- |
| `h.SeedUser(username, displayName) model.User` | 普通用户，已启用、无需改密，密码 `HarnessUserPassword` |
| `h.SeedAdmin(username, displayName) model.User` | 额外管理员（`is_admin=true`），同一密码 |
| `h.SeedConnector(ownerID) (model.Connector, credential string)` | 连接器 + `fsc_...` 凭据明文（库中只存哈希）；`last_seen_at` 初始为 NULL（离线） |
| `h.TouchConnector(connectorID, at)` | 设置 `last_seen_at` |
| `h.SeedProject(SeedProjectSpec) model.Project` | 必填 `ConnectorID`/`OwnerID`/`Name`；默认摘要、tags、`L2`、`public`、随机 snapshot hash、`updated_at=now` |
| `h.SeedFile(SeedFileSpec) model.File` | 必填 `ProjectID`/`Path`；默认摘要、`L2`、`public`、按 path 生成的 hash、`present=true`、`updated_at=now` |
| `h.SeedGroup(name, ownerID) model.Group` | 用户组（owner 不会自动成为成员）；`owner` 字段已填充 `UserRef` |
| `h.AddGroupMember(groupID, userID)` / `h.RemoveGroupMember(groupID, userID)` | 加/移出组成员 |
| `h.SeedGrant(SeedGrantSpec) model.Grant` | 授权与资源（不写审计、不做业务校验）；默认规则见下 |
| `h.AuditEvents(action string) []model.AuditEvent` | 直接查 `audit_events`（action 为空=全部），按 occurred_at、event_id 升序；用于断言审计写入 |
| `h.UserByUsername(username) model.User` | 读用户（含 `PasswordChangeRequired`/`PasswordHash` 等 DB 字段） |
| `h.ResetDatabase()` | 清空全部业务表（不 bootstrap），用于测试首次启动/bootstrap |

`SeedGrantSpec` 默认：`SubjectType=user`、`Action=view`、`State=active`、`Purpose="test purpose"`、
`CreatedBy=SubjectID`（group 主体取首个资源项目 owner）、`RequestedDays=90`；
`active` 的 `ExpiresAt=now+90d`；`pending` 的 `PendingExpiresAt=now+7d` 且 `ExpiresAt` 同值；
其他状态 `ExpiresAt=now`。可显式覆盖 `ExpiresAt`/`PendingExpiresAt`/`DecidedAt`/`DecidedBy`。
资源项 `{Type: "project"|"file", ProjectID, FileID, Classification}`：`project` 的
`ResourceID=ProjectID`；`file` 必须给 `FileID` 且 `ResourceID=*FileID`；分类默认取项目/文件
当前密级。需要“过期授权”时传 `ExpiresAt: &past`（或 `PendingExpiresAt: &past`）。
`SeedGrant` 直接写表，**不会**经过授权状态机/校验；用于构造可见性与审计范围场景。

## 4. `FakeEmbedder`

```go
h.Embedder = h.Deps.Embedder.(*FakeEmbedder)
h.Embedder.SetEmbedFunc(func(ctx context.Context, texts []string) (app.EmbedResult, error) {
    if fail { return app.EmbedResult{}, fmt.Errorf("%w: down", app.ErrEmbeddingUnavailable) }
    return app.EmbedResult{ModelID: "fake-model", ModelVersion: "v1", Dimension: 4, Vectors: vecs}, nil
})
h.Embedder.CallCount()  // 调用次数
h.Embedder.LastTexts    // 最近一次输入（测试可控）
```

默认实现：`model_id=fake-model`、`model_version=v1`、`dimension=8`，按文本 SHA-256 生成
确定性单位向量（适合“同文本相似、异文本不同”的基本断言）。需要精确余弦相似度/阈值/
失败回滚时用 `SetEmbedFunc` 注入向量或 `app.ErrEmbeddingUnavailable`（`Server.writeError`
会自动映射 503 `service.unavailable`）。

## 5. 在 HTTP 层可复用的 Server 辅助

见 `src/surfaces/http/server.go` / `helpers`（同包直接调用）：

- 认证：`s.requireUser(r)`（失败已写 problem，返回 nil；强制 `password_change_required`）、
  `s.requireUserAllowPasswordChange(r)`、`s.requireAdmin(r)`、`s.requireConnector(r)`、
  `s.optionalUser(r)`、`s.authenticate(r)`、`s.checkOrigin(r)`。
  连接器协议：`s.requireConnector(r)` 只校验 `X-Feedstock-Connector-Token`。
  `/connector/ingest` 需**同时**校验连接器凭据与用户 PAT：先 `s.requireConnector(r)`，再
  `s.requireUser(r)`（Bearer 为 PAT/JWT；会拒绝停用用户与 `password_change_required` 用户）。
  `/connector/tickets/redeem` 只需 `s.requireConnector(r)`。
- 授权：`s.loadGrants(ctx, user)` → `*policy.UserGrants`（内部用 `s.deps.Clock.Now()`）。
- 响应：`s.writeJSON(w, status, v)`、`s.writeNoContent(w)`、
  `s.writeProblem(w, r, *apperr.Error)`、`s.writeError(w, r, err)`（自动映射
  `app.ErrEmbeddingUnavailable` → 503；未知错误 → 500 且不泄露细节）。
- 解析：`s.decodeJSON(r, &dst)`（严格：未知字段/尾随数据/类型错误/空 body → 422，带字段）、
  `queryUUID`、`queryString`、`queryTime`、`queryInt`、`queryEnum`、`parsePage`、
  `requestID(r)`。
- 审计：`s.writeAudit(r, ev)`（补 `request_id`，失败重试并记日志）；`s.deps.Audit` 可
  `Write/WriteWith/WriteBestEffort/WriteBestEffortWith`。`audit.KnownActions` 含
  `project.update`/`file.update`。
- 请求体上限 16MB、安全响应头、request id 回显、panic recover、访问日志均由
  `Server.Handler()` 中间件统一处理；API 路由统一返回 problem+json。
- 新路由在 `catalog_routes.go` / `ingest_routes.go` / `grants_routes.go` /
  `tickets_routes.go` 的 `register*Routes(mux, s)` 里用 `mux.HandleFunc("POST /api/v1/...", s.handleX)`
  注册；后台任务在 `background.go` 的 `StartBackground(ctx, s)` 中启动（ctx 取消即退出）。
 不要改其他 HTTP 文件；可新增同包文件（如 `catalog_handlers.go`）。

## 6. 本目录测试文件

| 文件 | 覆盖 |
| --- | --- |
| `harness_test.go` | 可复用 harness（不含测试用例） |
| `auth_test.go` | health、bootstrap/首次改密/密码策略、登录失败与停用联锁、PKCE/JWT/refresh 轮换/过期/登出/改密撤销、PAT 生命周期、Origin、错误模型/request id/未知版本、SPA 静态 |
| `users_groups_test.go` | 用户/组端点权限、admin 保护、停用/启用、重置、组与成员管理、审计 |
| `connectors_test.go` | 连接器创建/列表/详情/重置/撤销、凭据只显示一次、心跳校验、在线/离线（注入时钟）、审计 |
| `audit_test.go` | 审计写入自动填充、查询范围（admin/owner/actor/connector/grant 参与者/组受益人/管理者）、过滤/排序/分页、字段完整、无敏感、只读 |
| `name_enrichment_test.go` | 人读名称增补：Grant 响应资源/主体/创建者/期限与可见性、Connector.name 与项目检索/详情连接器信息、审计显示名与 `actor_username` 过滤、按当前记录解析 |
| `policy_integration_test.go` | `policy.LoadUserGrants` + 可见性/原文/访问状态/管理权矩阵（SQL seed；含隐藏/移除/过期/待审批/动态组/并集） |

策略纯函数矩阵与文档见 `src/core/policy/README.md` 与 `src/core/policy/policy_test.go`；
embedding 客户端单测见 `src/core/embedclient/client_test.go`；认证/密码/JWT 单测见
`src/core/auth/auth_test.go`；错误码映射单测见 `src/core/apperr/apperr_test.go`。

## 7. 注意事项

- 不要 `t.Parallel()`；不要修改 `harness_test.go`。需要额外 seed/断言时，在自己的测试
  文件里写局部 helper，或直接用 `h.Pool`。
- 所有时间断言基于 `h.Clock`（FakeClock）；`h.Advance` 会同时影响 JWT/session/PAT/
  授权/心跳/refresh/code。
- 测试里出现的密码/凭据/令牌均为合成固定值，不得写入真实秘密。
- 调试失败时设置 `CENTER_TEST_DEBUG=1` 可让 harness 的 slog 输出到 stderr（含 SQL 错误、
  请求日志；不会打印密码/令牌）。
- 新增表时同步更新 `src/core/store.ResetForTests` 的 TRUNCATE 列表与 `harness_test.go`
  的说明。
