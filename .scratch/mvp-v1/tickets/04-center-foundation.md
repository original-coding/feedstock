# T04 中心基础：账户、鉴权、组、连接器、审计、策略与 HTTP 框架

> Status: done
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

## Comments

### 交付状态

- 分支：`t04-center-foundation`（worktree `.worktrees/04-center-foundation`）
- 实现提交：`3a7ef68`（feat(center): 实现 T04 中心基础…）；本 ticket 状态/Comments 随后单独提交。
- 写入范围：仅 `go.mod`/`go.sum`、`src/cmd/center/`、`src/core/{app,store,model,apperr,audit,auth,users,groups,connectors,policy,embedclient,migrations}/`、`src/surfaces/http/`、`tests/center/`；未改 `spec/`、`web/`、`src/connector/`、`src/embedding/`、`docker/`、`scripts/`。T05/T06 端点未实现（4 个 route stub 与 `background.go` 保持空实现且可编译）。未提交 `tmp/`、二进制、测试数据或秘密。
- 依赖（go.mod）：`github.com/go-oauth2/oauth2/v4 v4.6.0`（OAuth2 协议状态机/PKCE）、`github.com/golang-jwt/jwt/v5 v5.3.0`（oauth2 v4.6.0 要求）、`github.com/google/uuid v1.6.0`、`github.com/jackc/pgx/v5 v5.7.2`、`golang.org/x/crypto v0.31.0`（bcrypt）。均为 ticket 允许的最小集合；无其他运行时依赖。

### 测试命令与结果

- `tests/center/run.sh -count=1 ./...`（自动起临时 pgvector 容器，端口 55432，结束自动清理）：**全绿**。
  - `src/core/apperr`、`src/core/auth`（22 个单测，含密码策略/哈希/JWT/RS256 拒绝/PKCE RFC 向量）0.12s；`src/core/embedclient`（分批 64/64/2、超时、非 2xx、非法响应/维度/NaN、错误不回声文本）0.51s；`src/core/policy`（可见性/访问状态/管理权纯函数矩阵）0.002s；`tests/center`（26 个集成测试，真实 PG+TLS HTTP）16.0s。
  - 覆盖：health（含 DB 断开 503）、admin bootstrap/初始密码文件 0600/生成密码/幂等不重置/首次改密/密码策略/重置；登录失败与停用联锁（JWT/session/PAT/refresh）；PKCE 授权码一次性/JWT claims/refresh 轮换与旧值失效/重放/登出/改密撤销/重置撤销/过期（code 2m、refresh 8h、access 30m、session 8h，均用注入时钟）；PAT 创建/列表/撤销/过期/停用/重置交互/归属；Origin 校验；错误模型/严格 JSON/request id/未知版本/404/SPA 静态；用户/组/连接器端点权限、admin 保护、组 owner 与成员管理、心跳字段/在线离线（59s/61s 边界）、凭据重置/撤销与审计；审计写入自动填充、范围（admin/owner/actor/connector/grant 创建者·审批人·受益人·组成员·管理者）、过滤/排序/分页/字段/无敏感/只读；policy+SQL 可见性矩阵（L1/L2 × public/restricted/hidden × owner/admin/普通/组成员/授权/隐藏/移除/过期/待审批/动态组/并集）。
- `gofmt -l src tests` 无输出；`go vet ./...` 无问题；`go build ./...` 通过。
- 手工验证 `center` 子命令（临时 TLS 自签证书，端口 8543，独立库）：`migrate` 幂等；`serve` 新库自动 bootstrap（生成密码文件 0600，不打印密码），初始密码登录 200 且 `password_change_required=true`；`health --url https://127.0.0.1:8543 --ca server.crt` 退出 0（基址自动补 `/api/v1/health`），不带 `--ca` 校验失败退出非 0；SIGTERM 后日志出现 `shutdown signal received` / `center stopped`，退出码 0。

### 给 T05/T06 的稳定 API 要点

- **policy**（`src/core/policy/README.md` 为完整规范）：
  - `LoadUserGrants(ctx, q store.DBTX, userID, now)` → `*UserGrants{Active, Pending}`（已按个人+当前组、有效性过滤并展开资源；**文件级资源要求 `files.present=true`**，移除文件的授权不出现在集合中，恢复后自动回来；pending 过期用 `COALESCE(pending_expires_at, expires_at)`）。**T06 写 pending 授权务必设置 `pending_expires_at`**（与 `expires_at` 同值也可）。
  - 裁决：`CanSeeProject`、`CanSeeFile`、`CanFetchRaw`、`FileAccessStatus`、`AccessSummary`、`CanManageProjectGrants`、`CanManageFileGrants`、`CanUpdateProject`、`CanUpdateFile`、`CanChangeProjectDiscoverability`、`CanChangeFileDiscoverability`、`IsOwner`、`IsAdmin`；辅助 `HasActiveGrant(grants, projectID, fileID, actions...)`、`HasPendingGrant(...)`（`fileID=nil` 只匹配项目级；传 `&file.FileID` 时项目级授权也覆盖文件；`actions` 为空=任意动作）。常量 `AccessOwner/Direct/Granted/Pending/Requestable`、`SummaryDirect/Partial/Requestable`。
  - 语义要点：hidden 项目/文件仅 owner/admin 可见；owner/admin 可读 hidden L1（admin 无 L2 默认原文）；`manage_grants` 在 restricted 上视同 view，hidden 仍只允许 owner/admin；`CanUpdateProject/File` 只判摘要/标签，discoverability 用 `CanChange*`；`CanSeeProject` 的“任一 present 文件”由 `LoadUserGrants` 过滤保证；`FileAccessStatus` 对不可见文件仍按字面优先级计算（调用方只展示可见文件）。
- **audit**（`src/core/audit`）：`*audit.Writer`（`Deps.Audit`）提供 `Write(ctx, Event) error`（连接池）、`WriteWith(ctx, db store.DBTX, Event) error`（事务内，可与业务写入同事务）、`WriteBestEffort`/`WriteBestEffortWith`（失败重试一次并记错误日志，适合拒绝审计）、`Query(ctx, user, QueryFilter)`。`Event{Actor{Type,ID}, Action, Resource{Type,ID,ConnectorID,ProjectID,Path}, Decision, Reason, RequestID}`；自动补 `event_id`/`occurred_at`/`reason="ok"`/`request_id`（`audit.WithRequestID(ctx, id)` 或显式传；HTTP 中间件已注入 context，服务/handler 也可直接 `s.writeAudit(r, ev)`）。`audit.KnownActions` 含全部 v1 动作 + `project.update`/`file.update`；`audit.KnownDecisions`/`KnownResourceTypes` 供校验。审计只追加；`Query` 由服务端按调用方范围过滤（admin 全部；其他：自己 actor、自己项目、自己连接器（resource/actor connector）、自己作为创建者/审批人/受益人（含当前组）/资源 owner/有效 `manage_grants` 持有者参与的 grant）。T05/T06 可参考 `tests/center/audit_test.go` 的范围矩阵。
- **apperr**：`Error{Code, Detail, Fields, Status}`、`New(code, detail)`、`FromCode`、`Validation(fields...)`、`HTTPStatus(code)`/`Title(code)`（notes 3.9 全表 + 未知→500）、`As(err)`/`AsCode`、`Problem{...}`/`TypeURI`。`Server.writeError` 自动把 `*apperr.Error` 写出、`app.ErrEmbeddingUnavailable` → 503 `service.unavailable`、其他 → 500 `internal.error`（不泄露细节）。
- **HTTP 辅助**（`src/surfaces/http/server.go`，同包直接调用；详见 `tests/center/README.md` 第 5 节）：`s.requireUser(r)`（失败已写 problem 并返回 nil；拒绝停用/需改密）、`s.requireUserAllowPasswordChange(r)`、`s.requireAdmin(r)`、`s.requireConnector(r)`、`s.optionalUser(r)`、`s.authenticate(r)`；`s.loadGrants(ctx, user)`；`s.writeJSON`/`s.writeNoContent`/`s.writeProblem`/`s.writeError`/`s.writeAudit`；`s.decodeJSON(r, &dst)`（严格解码，错误映射 422；T05 ingest 可用其底层字段错误改码为 `ingest.invalid_snapshot`）；`queryUUID/queryString/queryTime/queryInt/queryEnum/parsePage/requestID`。路由在 `catalog_routes.go`/`ingest_routes.go`/`grants_routes.go`/`tickets_routes.go` 的 `register*Routes(mux, s)` 中注册；`background.go` 的 `StartBackground(ctx, s)` 已在 `main` 中以 goroutine 启动，ctx 取消即退出（T06 填每 10s 过期扫描）。`/connector/ingest` 应 `requireConnector` + `requireUser`（用户 PAT）；`/connector/tickets/redeem` 只需 `requireConnector`。
- **harness / run.sh**：`tests/center/README.md` 为完整用法。`NewHarness(t)`/`NewHarnessWithConfig` 每次清库+bootstrap+TLS httptest+`FakeClock`（`h.Advance` 测过期，勿 sleep）+`FakeEmbedder`（`SetEmbedFunc` 注入向量/失败）；`h.Pool`/`h.Clock`/`h.Audit`/`h.Deps`/`h.Cfg`；`AdminClient()`/`UserClient(name)`/`LoginAs`/`LoginSession`/`PKCE`/`AuthorizeURL`/`OAuthCode`/`OAuthExchange`/`OAuthExchangeFull`；`SeedUser/SeedAdmin/SeedConnector/TouchConnector/SeedProject/SeedFile/SeedGroup/AddGroupMember/RemoveGroupMember/SeedGrant`、`AuditEvents(action)`、`ResetDatabase()`；`Client`/`Result`（`ExpectStatus`/`ExpectProblem`/`Decode`/`Cookie`）。**不要改 `harness_test.go`、不要 `t.Parallel()`**；并行 T05/T06 用不同 `PG_PORT`（如 55433/55434）或不同 `TEST_DATABASE_URL`。`run.sh [--keep-db|--no-db] [go test 参数...]` 默认起唯一命名临时容器并清理。
- **DB schema 备注（T05/T06 直接写 SQL 时）**：`projects.summary` 对应 API `project_summary`；`files.present` 标记当前快照；`file_versions` 只追加；`project_embeddings`/`file_embeddings` 主键 `(project_id|file_id, model_id, model_version)`，`embedding` 为无维度约束的 pgvector `vector`（可用字符串 `"[x,y,...]"` 传参并显式 `::vector`，或自行添加 pgvector-go 依赖并在 Comments 记录）；`grants.pending_expires_at`/`expires_at` 均 nullable，`requested_days` 默认 90；`grant_resources.project_id` 对所有资源（含文件级）必填、`file_id` 仅文件级填写、`ordinal` 保持顺序；`tickets` 含 `ticket_hash UNIQUE`、`used_at`、`used_by_connector_id`；`audit_events.resource_id` 为 text（项目/文件/授权等 UUID 转字符串，ingest 失败时可为项目名），`connector_id`/`project_id` 为可空 uuid。连接器在线判断可复用 `connectors.Online(c, now, offlineAfter)` 或 `s.connectors.IsOnline(c)`。
- **T06 说明**：`grant_resources` 的 `project_id` 必填是 `policy.LoadUserGrants` 与审计范围 SQL 的前提；`grants` 的 `subject_type/subject_id/action/state` 有 CHECK 约束；`grant_resources` 主键 `(grant_id, resource_type, resource_id)`（同一授权不能重复同一资源）；`ordinal` 用于保持 `resources` 顺序。

### 与 notes/契约的偏差与取舍

1. **OAuth 协议库集成**：按 ADR-0003 使用 `go-oauth2/oauth2/v4` 承担授权请求校验、授权码签发/一次性消费、PKCE S256 校验与 refresh 轮换状态机；自定义 `TokenStore` 落 PostgreSQL（授权码/refresh 只存 SHA-256 哈希；`GetByCode/GetByRefresh` 按哈希命中后用请求明文填充 TokenInfo 供库比较；access token 为无状态 HS256 JWT，不落库），自定义 `AccessGenerate` 签 JWT + 生成 `fsr_` 随机 refresh。refresh 轮换的撤销/轮换链（`family_id`/`parent_hash`/`replaced_by_hash`）在 `auth.Refresh` 事务内完成（并发刷新只有一个成功，其余 401）。库内部使用真实时钟，因此所有权威有效期判断（code/refresh/JWT/session/PAT）由我们基于可注入 `Clock` 先行完成，库的校验仅作二道防线；`FEEDSTOCK_CLOCK_OFFSET` 下仍以注入时钟为准。错误响应统一为 `application/problem+json`（而非 OAuth 标准 error JSON），因为 OpenAPI 的 `/oauth/token` default 响应为 Problem。refresh token 只从 `feedstock_refresh` cookie 读取；表单中出现 `refresh_token` 或其它字段按请求 schema 拒绝（422）。
2. **授权码 verifier 错误会消费授权码**：go-oauth2 在 PKCE 校验前即 `RemoveByCode`；输错 verifier 返回 401 `auth.token_invalid`，同一 code 不能再用（安全上可接受，符合 RFC 7636 建议；测试固定该行为）。
3. **登录请求密码长度**：`username` 为空或 `password` 为空 → 422；密码非空但错误/过短 → 401 `auth.invalid_credentials`（未按 OpenAPI `minLength: 8` 返回 422，避免登录失败语义分叉与账号探测；用户名/密码错误统一 401）。停用用户 + 正确密码 → 403 `auth.account_disabled`；停用 + 错误密码仍 401。
4. **停用/撤销的错误优先级**：session/PAT/refresh/code 对**停用用户**优先返回 403 `auth.account_disabled`（即使停用联锁已撤销其凭据）；对启用用户的已撤销凭据返回 401（`login_required`/`token_invalid`），过期返回 `token_expired`。JWT 停用即时 403、重新启用后未过期 JWT 可继续使用（无状态；PAT/session/refresh 已撤销不复活）。`/auth/me` 允许需改密用户；其他业务端点 403 `auth.password_change_required`。
5. **登出/改密/重置范围**：登出撤销当前 session + 当前 refresh cookie（不清其他设备）；改密保留当前 session（若以 session 认证；Bearer 改密则撤销全部 session）、撤销其他 session 与全部 refresh（PAT 保留）；重置密码撤销全部 session+refresh、保留 PAT 并置 `password_change_required=true`（改密前 PAT 调业务端点 403，改密后恢复）；停用撤销 session+refresh+PAT（保留授权）。
6. **`FileAccessStatus` 对不可见文件**：按 notes 3.2 顺序字面计算（hidden 文件有有效 `fetch_raw` 时返回 `granted`）；调用方只对可见文件展示，`AccessSummary` 的输入集合由调用方先过滤可见性。
7. **hidden L1 原文**：按 notes 3.1 + 3.2 实现为 owner/admin 可读（admin 无 L2 默认原文）；`docs/current.md` 3.4 的措辞张力在 `src/core/policy/README.md` 第 5 节记录并以 notes 3.2 显式 L1 规则为准。
8. **错误模型细节**：未知 API 路径、错误方法、未知 `/api/v1/*` 统一 404 `resource.not_found`（problem+json；不返回 405 纯文本）；`/api/v2/*`、`/api/<其他>` → 422 `version.unsupported`；`/api`、`/api/v1` 精确路径 → 404；HEAD `/health` 未定义（404）；非 `/api/` 的 GET/HEAD 走 SPA（`WEB_DIST_DIR` 不存在 → 404 problem）。`Request-Id` 仅接受 `^[A-Za-z0-9_.-]{1,128}$`，否则生成 `req_<24hex>`。
9. **其他校验取舍**：`users/create` 的 `display_name` 额外限制 ≤256 字符；`groups/create|update` 名称 1..128；`PAT.name` 1..64；重复用户名 → 422 `validation.failed`（无 `user.conflict` 错误码）；`groups/members/add` 不存在用户 → 422；`remove` 非成员/重复撤销 PAT/重复撤销连接器凭据/重复移除成员均幂等 204 且不重复写审计；`/connectors/create` 无请求体（忽略 body）；`/users/update` 空对象 → 422。心跳未知字段 → 422 `validation.failed`；`schema_version` 缺失或 ≠ `"1"` → 422 `version.unsupported`（heartbeat schema 为 const；与 ingest 的空列表/快照码不同）。
10. **审计**：T04 动作按 notes 3.7 写入；`user.update` 在提供 `display_name` 时记录、`user.disable/enable` 仅状态实际变化时记录；禁止停用预置 admin 写 `user.disable` deny（reason `admin_protected`）并返回 403 `access.denied`；登录失败 actor 在用户存在时记为该用户，否则 `system/auth`；`auth.login` 成功 reason `ok`；`pat.revoke` 重复调用不再写审计。非管理员查询 `resource_type` 按 audit-event schema 枚举校验（未知 → 422）。审计写入器不强制 action 在 `KnownActions` 内（允许 T05/T06 新增动作如 `project.update`/`file.update`；查询过滤按 `KnownActions`）。
11. **未新增** `docs/design/` 文档：接口说明放在 `src/core/policy/README.md` 与 `tests/center/README.md`，避免与 T05/T06/T10 的文档范围重叠。
12. **未实现**：T05/T06 端点与后台过期扫描（stub 空）；登录失败锁定（按规则不做）；OAuth 独立授权页 UI（SPA 直接 GET authorize）；`/auth/logout` 的 Bearer-only 登出（按契约仅 cookie）。

### 遗留/后续

- T05：`/connector/ingest` 需连接器凭据 + 用户 PAT；`project.update`/`file.update` 审计动作已加入 `audit.KnownActions`；嵌入向量落库方式见上（pgvector 字符串参数或新增依赖需记录）。`/projects/detail`、`/search` 的可见性与 `access_status`/`access_summary` 必须走 `policy`，项目“至少一个可见文件”用 `CanSeeProject && 任一 CanSeeFile` 组合。
- T06：`grants.pending_expires_at`、`grant_resources.project_id`、`ordinal` 约定见上；审计/列表范围可复用 `tests/center/audit_test.go` 的矩阵；`background.go` 的 `StartBackground` 已由 `main` 启动；ticket 过期/二次检查可复用 `policy` 与 `connectors.Online`。
- T09：`serve` 环境变量已实现（`DATABASE_URL`、`HTTP_ADDR`、`TLS_CERT_FILE`/`TLS_KEY_FILE`、`WEB_ORIGIN`、`WEB_DIST_DIR`、`JWT_SECRET`、`ADMIN_USERNAME`、`ADMIN_INITIAL_PASSWORD`、`ADMIN_PASSWORD_FILE`、`EMBEDDING_URL`、`EMBEDDING_TIMEOUT`、`SEMANTIC_MIN_SCORE`、`FEEDSTOCK_CLOCK_OFFSET`/`CLOCK_OFFSET`、`LOG_LEVEL`、`COOKIE_SECURE` 及各 TTL）；`ADMIN_PASSWORD_FILE` 默认 `tmp/admin-initial-password`，容器内请设 `/data/admin-initial-password`；`health` 支持 `--url`（基址自动补 `/api/v1/health`）与 `--ca`。
- 测试覆盖缺口（可接受）：panic recover 未通过 HTTP 触发（无注入点）；>16MB body 上限未实测；审计写入失败重试仅单测逻辑路径未做故障注入；TLS 证书轮换/热更新不在范围。
- 合并提示：`go.mod` 新增依赖仅上述 5 个；若 T05/T06 添加依赖/表，需在合并时更新 `store.ResetForTests` 与迁移并按 notes 记录。
