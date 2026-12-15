# T04 中心基础：账户、鉴权、组、连接器、审计、策略与 HTTP 框架

> Status: ready-for-agent
> Blocked by: 无
> Branch: `t04-center-foundation`（worktree `.worktrees/04-center-foundation`，从 `integration/mvp-v1` 创建）
> 写入范围：根 `go.mod`/`go.sum`、`src/cmd/center/`、`src/core/{app,store,model,apperr,audit,auth,users,groups,connectors,policy,embedclient}/`、`src/core/migrations/0001_init.sql`、`src/surfaces/http/`（基础文件 + 4 个空 stub + `background.go`）、`tests/center/`（harness + 基础测试）、`tests/center/run.sh`、`tests/center/README.md`、`docs/design/` 中仅与实现接口相关的说明（如需要）。**不要实现** `/projects/*`、`/files/update`、`/search`、`/connector/ingest`、`/grants/*`、`/files/fetch-ticket`、`/connector/tickets/redeem`（由 T05/T06 填入各自的 route 文件）。

## 背景与指针

- 必读：`notes/implementation.md` 第 0、1、2、3（3.1/3.7/3.8/3.9）、4（仅接口）、7 节；`docs/current.md` 第 2、3、6、8.2、11 节；`spec/openapi/center-v1.yaml`（全部）；`spec/auth.md`、`spec/errors.md`、`spec/audit-actions.md`、`spec/schemas/*`；`docs/adr/0002`、`0003`、`0005`；`docs/design/systems/center.md`。
- 环境：`source tmp/toolchain/env.sh`；Go 1.23.6 可用，`GOPROXY=https://goproxy.cn,direct`。Docker 本机有 `pgvector/pgvector:pg16`；用 `docker run -d --name feedstock-pg-t04 -e POSTGRES_USER=feedstock -e POSTGRES_PASSWORD=feedstock -e POSTGRES_DB=feedstock_test -p 127.0.0.1:55432:5432 pgvector/pgvector:pg16` 起测试库（不要占用 5432/8443）。
- `spec/` 的补充由 T01 同批完成；本 ticket 按 `notes/implementation.md` 第 2 节实现（`User.is_admin`、`FileDetail.access_status` 类型等；若 T01 尚未合并，按 notes 字段实现，合并时一致即可）。

## 交付物

### 1. 工程骨架与配置

- 根 `go.mod`（module `github.com/original-coding/feedstock`，Go 1.23）与 `go.sum`；依赖尽量少：`github.com/jackc/pgx/v5`、`golang.org/x/crypto`（bcrypt）、`github.com/golang-jwt/jwt/v5`、`github.com/google/uuid`、`github.com/go-oauth2/oauth2/v4`（OAuth2 协议库，PKCE 支持已确认；若集成受阻，记录原因并用等价实现）。
- `src/cmd/center/main.go`：子命令 `serve`、`migrate`、`health`（`health --url <health-url> --ca <ca-file>` 请求 `/api/v1/health`，2xx 退出 0，否则非 0；可加 `--insecure` 仅本地测试用或不需要——用 `--ca`）。`serve` 支持优雅退出。
- `src/core/app`：`Config`（从环境变量读取，字段与默认值按 notes 第 5 节/本 ticket；含 `DatabaseURL`、`HTTPAddr`、`TLSCertFile`、`TLSKeyFile`、`WebOrigin`、`WebDistDir`、`JWTSecret`、`JWTAccessTTL`、`RefreshTTL`、`SessionTTL`、`GrantPendingTTL`、`GrantDefaultDays`、`TicketTTL`、`ConnectorOfflineAfter`、`AdminUsername`、`AdminInitialPassword`、`AdminPasswordFile`、`EmbeddingURL`、`EmbeddingTimeout`、`SemanticMinScore`、`ClockOffset`、`LogLevel` 等；必要的校验在启动时报清晰错误且不泄露秘密）。`Clock` 接口 + `Now()`（`realNow + ClockOffset`）；测试可注入。`Deps` 结构（含 Config、Pool、Clock、Audit、Policy、Embedder 等，供 T05/T06 使用）。`Embedder` 接口：`Embed(ctx, texts []string) (EmbedResult, error)`；`EmbedResult{ModelID, ModelVersion string; Dimension int; Vectors [][]float32}`；`ErrEmbeddingUnavailable` 类错误区分 503。
- `src/core/store`：pgxpool 初始化；内嵌 `migrations/*.sql`（`embed`），`Migrate(ctx)` 按序执行并记录 `schema_migrations`，可重复执行；提供 `DBTX` 接口（`*pgxpool.Pool` 与 `pgx.Tx` 共用）。
- `src/core/model`：`User`、`Group`、`Connector`、`Project`、`File`、`Grant`、`GrantResource`、`Ticket`、`AuditEvent` 等结构（字段与 DB 对齐，含 `IsAdmin` 等）；JSON 映射由 HTTP 层负责或带 json tag。
- `src/core/apperr`：`Error{Code, Detail, Fields, Status}`、`FieldError{Field, Message, Code}`；`New(code, detail)`、`Validation(fields)`、`FromCode`；`HTTPStatus(code)` 完整映射 notes 第 3.9 节；`Title(code)`；problem JSON 写出辅助（`type = urn:feedstock:error:<code>`、`instance = request_id`、`schema` 约束一致）。未知错误统一 `internal.error`，不泄露内部细节。

### 2. 数据库迁移 `src/core/migrations/0001_init.sql`

按 notes 第 3 节与设计，至少包含（字段类型/约束/索引合理）：

- `users`（`is_admin`, `enabled`, `password_change_required`, `created_at`, `updated_at`；username unique）
- `login_sessions`（token_hash unique, expires_at, revoked_at）
- OAuth 相关表：授权码（哈希、user_id、client_id、redirect_uri、code_challenge、expires_at、used_at）与 refresh token（哈希、user_id、expires_at、revoked_at、轮换链）；若用 go-oauth2 内置 store，可建等价表并可持久化，刷新令牌必须可撤销/轮换/重启后仍有效（或明确记录取舍并测试）。
- `pats`（token_hash unique, expires_at, revoked_at, last_used_at）
- `groups`、`group_members`
- `connectors`（owner, credential_hash nullable, credential_created_at, last_seen_at, fetch_url, software_version, disk_capacity_bytes, disk_used_bytes）
- `projects`（connector_id+project_name unique, owner, summary, tags text[], project_max_classification, discoverability, current_snapshot_hash, created_at, updated_at）
- `files`（project_id+path unique, file_id uuid, summary, classification, discoverability, content_hash, present, created_at, updated_at）
- `file_versions`（file_id, content_hash, summary, created_at；不删除历史）
- `project_embeddings` / `file_embeddings`（model_id, model_version, dimension, embedding vector, updated_at；`CREATE EXTENSION IF NOT EXISTS vector`）
- `grants`、`grant_resources`（含 `project_id`, `file_id`, `classification`；索引 `(resource_type, resource_id)`、`project_id`、subject/state）
- `tickets`（ticket_hash unique, user_id, connector_id, file_id, file_hash, action, created_at, expires_at, used_at, used_by_connector_id）
- `audit_events`（actor_type, actor_id, action, resource_type, resource_id, connector_id, project_id, path, decision, reason, request_id, occurred_at；索引 occurred_at、actor、project、action；不提供删除/更新）
- 迁移必须可重复执行（`IF NOT EXISTS` 或 schema_migrations 控制）。

### 3. 核心服务与策略

- `src/core/auth`：密码策略/哈希/生成（bcrypt），初始密码生成；JWT 签发/解析（HS256，claims `iss/sub/aud/iat/exp/jti`，issuer/audience 可配）；session 创建/校验/撤销；PAT 创建/校验/撤销/列表/`last_used_at`；OAuth2 Authorization Code + PKCE S256、refresh 轮换（用 `go-oauth2/oauth2/v4` 或等价实现；自定义 AccessGenerate 签 JWT、TokenStore 落库；refresh 只存哈希；撤销/停用/改密/登出行为按 notes 3.8）；`/auth/me`、改密、登出。
- `src/core/users`、`src/core/groups`、`src/core/connectors`：按 notes 3.8 实现全部业务规则（admin 保护、停用联锁撤销、组 owner 权限、连接器凭据重置/撤销、心跳更新与在线计算、普通用户连接器可见性）。
- `src/core/audit`：`Write(ctx, ev)`（自动填 event_id/occurred_at；允许在事务外单独写或使用传入 DBTX 写入）、`Query(ctx, user, filters)`（范围与过滤按 notes 3.7，返回 items/page/page_size/total）。审计写入失败不能静默吞掉关键拒绝（记录错误并尽量保持响应）；实现一个可靠的写入辅助。
- `src/core/policy`（**T05/T06 依赖；需在 Comments 给出稳定 API 说明，并提供 `src/core/policy/README.md`**）：
  - 数据结构：`Grant`/`GrantResource`、`UserGrants`（`Active`：有效授权的 `view`/`fetch_raw`/`manage_grants` 列表；`Pending`：未过期待审批的 `fetch_raw`/`view`/`manage_grants` 列表，带资源定位）。
  - `LoadUserGrants(ctx, q, userID, now)`：查询用户个人 + 当前所在组的有效/待审批授权，展开 `grant_resources`；排除过期。
  - 可见性与动作：`CanSeeProject(user, project, grants)`、`CanSeeFile(user, project, file, grants)`、`CanFetchRaw(user, project, file, grants)`、`FileAccessStatus(user, project, file, grants)`、`AccessSummary(user, project, files, grants)`、`CanManageProjectGrants(...)`、`CanManageFileGrants(...)`、`CanUpdateProject(user, project, grants)`、`CanUpdateFile(user, project, file, grants)`、`IsOwner(user, project)`、`IsAdmin(user)`。语义严格按 notes 3.1–3.2。
  - 辅助：`HasActiveGrant(grantList, projectID, fileID, actions...)`、`HasPendingGrant(...)`。T05/T06 不得另写一套可见性规则；如 API 不够用，在各自文件内组合调用，必要时通知 lead 由 T04 补。
  - 单元/集成测试覆盖可见性矩阵（L1/L2 × public/restricted/hidden × owner/admin/普通/组成员/授权/隐藏/移除/过期）。
- `src/core/embedclient`：按 notes 第 2 节 embedding 契约实现 HTTP 客户端（`/v1/embed`、批量切分 ≤64、超时、错误映射）；`Embed` 返回 `EmbedResult`；embedding 不可用/非 2xx/响应不合法返回可识别错误（HTTP 层映射 `503 service.unavailable`）；日志不含文本。

### 4. HTTP 面 `src/surfaces/http`

- `server.go`：`Server` 结构（持有 `*app.Deps`）、`New(deps) *Server`、`Handler()`；中间件：request ID（`X-Request-Id` 接受/生成/回显）、panic recover → `500 internal.error`、访问日志（JSON，含 request_id/method/path/status/duration_ms；不含 query 中的 q？可记 path 不记 query，避免用户输入入日志）、安全响应头（`X-Content-Type-Options: nosniff` 等）；请求体大小上限（如 16MB）；JSON 严格解码（拒绝未知字段、尾随数据，映射 `422 validation.failed`）。
- 路由：`/api/v1/` 前缀；非 `/api/` 的 GET 走 SPA 静态（`WEB_DIST_DIR`，存在则服务文件/`index.html` fallback；不存在返回 404）。`/api/v2/*` 等未知主版本 → `422 version.unsupported`。`/api/v1/health` 无认证（Ping DB，失败 503）。
- 路由文件拆分（T05/T06 会填 stub，**不要删这些函数**）：
  - `auth_routes.go`、`users_routes.go`、`groups_routes.go`、`connectors_routes.go`、`audit_routes.go`（T04 实现）
  - `catalog_routes.go`：`func registerCatalogRoutes(mux *http.ServeMux, s *Server)` 空转（T05 填）
  - `ingest_routes.go`：`func registerIngestRoutes(mux *http.ServeMux, s *Server)` 空转（T05 填）
  - `grants_routes.go`：`func registerGrantRoutes(mux *http.ServeMux, s *Server)` 空转（T06 填）
  - `tickets_routes.go`：`func registerTicketRoutes(mux *http.ServeMux, s *Server)` 空转（T06 填）
  - `background.go`：`func StartBackground(ctx context.Context, s *Server)` 空转（T06 可填后台过期扫描）。
- 认证辅助（供 T05/T06 使用，需清晰可复用）：`s.requireUser(r)`（返回 `*model.User`，失败已写 problem）、`s.requireAdmin(r)`、`s.requireConnector(r)`、`s.optionalUser`、`requestID(r)`、`writeJSON`/`writeNoContent`/`writeProblem`/`writeError`、查询参数解析与校验辅助（UUID、时间、分页、枚举）、JSON 解码辅助。会话/`Authorization` 的优先级与错误码按 notes 3.8/第 2 节。
- 实现 endpoints（严格按 `center-v1.yaml` 字段与状态码）：`POST /auth/login`、`/auth/password`、`/auth/logout`、`/auth/me`；`GET /oauth/authorize`；`POST /oauth/token`；`/pats/list|create|revoke`；`/users/list|create|detail|update|password-reset`；`/groups/list|create|detail|update`、`/groups/members/list|add|remove`；`/connectors/list|create|detail|credential/reset|credential/revoke`；`POST /connector/heartbeat`；`POST /audit/query`；`GET /health`。cookie 属性/Origin 校验/错误语义/审计事件按 notes。
- 审计写入点（T04 负责的）：`auth.login`、`auth.logout`、`auth.password_change`、`user.*`、`group.*`、`pat.*`、`connector.create/credential_reset/credential_revoke`（心跳不审计）；`audit/query` 不审计。
- 启动 bootstrap：首次部署创建预置 `admin`（`is_admin=true`, `username=admin` 可配，`password_change_required=true`）；初始密码来自 `ADMIN_INITIAL_PASSWORD` 或随机生成；写入 `ADMIN_PASSWORD_FILE`（0600，原子写）；日志只记路径，绝不打印密码。已有 admin 时不重建/不重置。
- 时区/时间：DB `timestamptz`，响应 UTC RFC3339（`time.RFC3339` 或毫秒？统一用带 `Z` 的 RFC3339；秒精度足够，比较时注意）。`occurred_at` 用 `Clock.Now().UTC()`。

### 5. 测试与运行脚本

- `tests/center/`：Go 集成测试 + 可复用 harness（`harness_test.go` 或 `harness.go`；启动真实 PostgreSQL（读 `TEST_DATABASE_URL`，未设置则 skip 并提示）、执行迁移、启动 `httptest`（TLS 或 `httptest.NewTLSServer`；cookie Secure 在测试中可用 TLS；若用非 TLS httptest 需能测试 cookie 属性，允许测试里设置 `Secure` 由配置决定？简单：集成测试用 `httptest.NewTLSServer` + 信任其证书的 client））、bootstrap admin、构造 `app.Deps`（fake Embedder 供 T05/T06 用）、HTTP client 辅助（登录/带 cookie/带 token）、seed 辅助（创建用户/连接器/项目/文件/授权的 SQL 辅助，供 T05/T06 复用；尽量放在 `harness_test.go`，T05/T06 只新增自己的测试文件，不改 harness；如确需扩展可在自己文件里加 helper）。**T05/T06 会复用这个 harness 与 `tests/center/run.sh`；请让它稳定、易用、在 Comments 写清用法。**
- 基础测试覆盖：admin bootstrap/首次登录改密/密码策略/重置；登录失败与停用；PKCE 授权码+token+JWT claims/refresh 轮换/旧 refresh 失效/登出/改密撤销；PAT 创建/列表/撤销/过期/停用失效；用户/组/连接器端点权限与审计；HEARTBEAT/online/离线（注入 Clock）；审计查询范围/过滤/字段完整/无敏感；错误模型/request id/未知版本；策略矩阵单元测试；embedclient（httptest fake）；health。
- `tests/center/run.sh`：可执行；可选启动临时 pgvector 容器（名称唯一、端口 55432 可覆盖），执行 `go test ./...`（或指定包），退出后清理容器（`--keep-db` 可选）；README 说明 `TEST_DATABASE_URL`、如何在并行 ticket 用不同端口/DB（T05/T06 可设 `TEST_DATABASE_URL` 与 `PG_PORT`）。
- 用 `gofmt`；`go vet ./...`；测试通过。
- Comments 记录：分支/提交、测试命令与输出摘要、`policy`/`audit`/`apperr`/HTTP 辅助 API 说明（或指向 `src/core/policy/README.md`）、与 notes 的偏差、遗留。

## 验收

- `go build ./...`、`go test ./...`（含真实 PG 集成测试，按 `tests/center/run.sh`）全绿；`go vet ./...` 无问题。
- 所有 T04 端点可经真实 HTTP 走通并写审计；策略矩阵单元测试全绿；停用/改密/登出/撤销即时生效。
- 预置 admin 保护、不能给自己授权（授权端点由 T06 实现，但 T04 policy/用户管理需支持）、审计不可删除。
- 不实现 T05/T06 的端点；stub 保持可编译。
- 不修改 `spec/`、`web/`、`src/connector/`、`src/embedding/`、`docker/`、`scripts/`（除 `tests/center/run.sh`）。

## 完成后

- 更新 ticket `Status: done`，Comments 写清分支/提交/测试结果/API 说明/遗留；尽快完成以便 T05/T06 启动。
