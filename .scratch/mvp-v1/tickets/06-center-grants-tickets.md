# T06 授权、审批、取数 ticket 与后台过期

> Status: done
> Blocked by: 04
> Branch: `t06-center-grants`（worktree `.worktrees/06-center-grants`，从**集成分支当前 tip**（已含 T04；若 T05 已合并则也包含）创建）
> 写入范围：`src/core/grants/`、`src/core/tickets/`、`src/surfaces/http/grants_routes.go`、`tickets_routes.go` 及同包新文件（如 `grants_handlers.go`、`tickets_handlers.go`）、`src/cmd/center/main.go`（仅启动后台过期扫描的 hook，若 T04 留有）、`tests/center/` 下新增测试文件（不改 T04 harness）、`docs/` 中授权/取数实现说明（可选，简短）。**不要修改** T04 的 policy/audit/auth 等核心与 HTTP 基础文件、T05 的 catalog/ingest/search 文件。

## 背景与指针

- 必读：`notes/implementation.md` 第 0、2、3.1、3.2、3.5、3.6、3.7、3.9 节；`docs/current.md` 第 8、9、11 节；`spec/openapi/center-v1.yaml`（`/grants/*`、`/files/fetch-ticket`、`/connector/tickets/redeem` 及相关 schema）；`spec/auth.md`、`spec/errors.md`、`spec/audit-actions.md`、`spec/schemas/{ticket,ticket-redemption-request,ticket-redemption,grant 相关}.json`；`docs/adr/0005`；`docs/design/systems/center.md` 2.3/2.4/3.2/3.3。
- 先读 T04 合并后的 `src/core/policy/README.md`、`src/core/audit`、`src/core/apperr`、`tests/center/harness_test.go`、`tests/center/run.sh`。可见性/原文权限/访问状态复用 `src/core/policy`；审计写 `src/core/audit`；错误用 `src/core/apperr`。
- **并行提示**：T05 可能同时开发。你的测试不要依赖 T05 的 `/projects/*`、`/search`、`/connector/ingest` 端点；在 `tests/center/` 新增自己的 SQL 种子辅助（插入 project/file/connector/user）来构造资源。合并后 lead 会做集成。

## 交付物

1. `src/core/grants`：
   - 授权创建（`Create`）：资源解析/存在性/可见性；owner 一致；批量同密级（view/fetch_raw）；fetch_raw 仅 L2；创建者身份（owner/admin/有效 manage_grants/普通用户自申请）与受益人限制（禁止给自己/自己所在组授权、普通用户只能为自己申请 view/fetch_raw、管理者不能转授 manage_grants、owner 为自己申请拒绝）；manage_grants 的 L1 自动生效例外；普通授权一律 pending；`pending_expires_at = now + 7d`；`expires_at` 计算；group 成员资格判定；事务写 `grants` + `grant_resources`；审计 `grant.request`/`grant.create`。
   - 状态机与过期：`Approve`、`Reject`、`Revoke`、`List`、`ExpireDue`；惰性过期 + 后台每 10 秒扫描（启动于 `main` 或 `background.go`；用 `Clock`）；`grant.expire` 审计（actor system，每次过期记录）；批准仅 owner 且 approver 非受益人；拒绝/撤销/审批权限按 notes；列表范围与过滤；按 `created_at` 倒序；`Grant` 响应字段（`decided_at/by` 仅在存在时返回，`expires_at` 按状态；`resources` 保持顺序）；错误码。
   - 供 T05 复用的判断必须走 `policy`（若 policy 缺函数，在 T06 内组合实现并在 Comments 说明）。
2. `src/core/tickets`：
   - 签发（`Issue`）：文件存在/present/可见 → 原文权限 → 连接器在线（凭据活跃 + last_seen ≥ now-60s）→ 随机 ticket（≥32B，`fst_` 前缀 base64url）、只存哈希、5 分钟、绑定字段；返回 `Ticket`；审计 `ticket.issue`（allow/deny；404 时文件存在记 deny）。
   - 核销（`Redeem`）：连接器凭据确定 connector；按哈希查 ticket；绑定 connector/file 检查；used/expired 检查顺序；`FOR UPDATE` 锁行；二次检查（用户启用/不要求改密、文件 present/可见、原文权限、hash 一致）；通过原子置 used 并返回 `TicketRedemptionResponse`，审计 `ticket.redeem` allow；失败 deny 且不消费 ticket；并发只有一个成功（其余 409 ticket.used）。actor=connector；resource=file。
   - 连接器在线判断可复用 T04 connectors 辅助；不要向连接器回传下载结果/不提供回执接口。
3. HTTP 路由与 handler（填入 T04 的 `grants_routes.go`、`tickets_routes.go` 或新增同包文件）：
   - `POST /api/v1/grants/list`（用户认证；query 过滤 state/resource_type/resource_id/subject_type/subject_id/action）
   - `POST /api/v1/grants/create`（用户认证；201）
   - `POST /api/v1/grants/approve?grant_id=`、`/grants/reject?grant_id=`（用户认证；可选 body `{reason}`；200）
   - `POST /api/v1/grants/revoke?grant_id=`（用户认证；200）
   - `POST /api/v1/files/fetch-ticket?file_id=`（用户认证；200）
   - `POST /api/v1/connector/tickets/redeem`（仅连接器凭据；200）
   - 参数/JSON 严格校验（422）；problem+json；request_id；审计。
4. 后台：启动过期扫描（每 10 秒）并在收到取消信号时退出；测试用 Clock 注入。若 T04 的 `background.go` 可填则用；否则在 `main.go` 中启动（最小改动）。
5. 测试（新增 `tests/center/` 文件，复用 T04 harness；真实 PG；SQL 种子 project/file/connector/user；避免与 T05 并行测试冲突的 DB/端口）：
   - 授权创建：申请/主动、普通用户只能自申、普通用户不能申请 manage_grants/为他人、owner 自申拒绝、admin/owner/manager 给自己或自己组授权拒绝、manager 不能授予 manage_grants、批量同密级、混合密级拒绝、fetch_raw 对 L1 拒绝、跨 owner 拒绝、隐藏资源申请 404、不可见资源 404。
   - 状态机：pending→active/rejected/revoked/expired；7 天 pending 过期（Clock 注入）+ `grant.expire` 审计；90 天/自定义有效期；approve/reject/revoke 权限矩阵；approver 为受益人拒绝；重复/终态操作 409；组授权动态（加/离组）；撤销权限（owner/manager/受益人/创建者撤销 pending/admin；管理者不能撤销 manage_grants；受益人放弃 manage_grants）；列表范围与过滤。
   - ticket：签发成功字段/有效期/绑定；L1 直接；L2 无授权 403 + 审计 deny；L2 owner/有效授权成功；admin 非 owner 不能取 L2；hidden/不可见 404；离线 409；核销成功；错误连接器/错误 file_id/不存在 → ticket.invalid；used → ticket.used；expired（Clock）→ ticket.expired；二次检查：撤权、hidden、停用、hash 变化 → ticket.invalid 且不消费；并发核销只有一次成功（goroutine）；无下载回执端点。
   - 审计：grant.* 与 ticket.* 事件字段/decision/reason/project_id/actor；查询范围（普通/owner/admin）在 T04 已测基础上补充 grant/ticket 事件可见性。
   - 用 `tests/center/run.sh` 或自己端口；`gofmt`/`go vet`；全绿。
6. Comments：分支/提交、测试结果、与 notes/契约偏差、遗留、后台启动方式说明。

## 验收

- 本 ticket 端点经真实 HTTP 走通；状态机/权限/过期/并发/审计符合 notes；错误码符合契约。
- `go test ./...`（含新测试）全绿；`go vet ./...`。
- 不实现/不破坏 T05 端点；不修改其他 ticket 写入范围（除 main.go 最小 hook 与自有 route 文件）。
- 完成后尽快合并；lead 做 T05+T06 集成与 E2E。

## 完成后

- 更新 ticket `Status: done`，Comments 写清分支/提交/测试结果/遗留。

## Comments

### 交付状态

- 分支：`t06-center-grants`（worktree `.worktrees/06-center-grants`，基于含 T04 的集成分支 `75e90ac`）。
- 实现提交：`4e37f67`（feat(center): 实现 T06 授权、审批、ticket 与后台过期）；本 ticket 状态与 Comments 随后单独提交。
- 写入范围：仅 `src/core/grants/`、`src/core/tickets/`、`src/surfaces/http/{grants_routes.go,grants_handlers.go,tickets_routes.go,tickets_handlers.go,background.go}`、`tests/center/` 下新增测试文件。未修改 T04 的 policy/audit/apperr/auth/server/harness、未改 `go.mod`（无新依赖）、未改 `main.go`（T04 已在 main 中 goroutine 调用 `StartBackground`）、未改 `spec/`、未实现 T05 端点。
- 新增核心：`grants.Service`（`Create/List/Approve/Reject/Revoke/ExpireDue`，状态机与审计同事务；可见性/原文/管理权全部复用 `policy`，在线判断复用 `connectors.Online`）；`tickets.Service`（`Issue/Redeem`）。HTTP 路由：`POST /grants/{list,create,approve,reject,revoke}`、`POST /files/fetch-ticket`、`POST /connector/tickets/redeem`；`background.go` 启动授权过期扫描。

### 测试命令与结果

- `PG_PORT=55434 bash tests/center/run.sh -count=1 ./...`（临时 pgvector 容器，真实 PG + TLS HTTP）：**全绿**。
  - `tests/center`：41 个集成测试全部通过（T04 既有 26 个 + T06 新增 15 个），约 31s；`src/core/{apperr,auth,embedclient,policy}` 单测全绿；`go test ./...` 无失败。
  - T06 新增：`TestGrantCreateSelfApply`、`TestGrantCreateProactive`、`TestGrantCreateBatchRules`、`TestGrantCreateValidation`、`TestGrantApproveReject`、`TestGrantRevokePermissions`、`TestGrantGroupDynamics`、`TestGrantListScopeFilters`、`TestGrantListLazyExpiry`、`TestFetchTicketIssue`、`TestTicketRedeem`、`TestTicketRedeemSecondChecks`、`TestTicketRedeemConcurrent`、`TestGrantTicketAuditScope`、`TestGrantExpiryBackground`。
  - 覆盖：创建权限矩阵（普通用户自申/只能自申 view|fetch_raw、owner/admin/有效 manage_grants、给自己/自己所在组、管理者转授 manage_grants、owner 自申、L1 自动生效 manage_grants、批量同密级、混合密级、fetch_raw 仅 L2、跨 owner、隐藏/不可见/不在快照资源、组 manage_grants 动态、字段校验与 deny 审计）；状态机（pending→active/rejected/revoked/expired、7 天 pending 边界、90 天与自定义 30 天、approve/reject/revoke 权限矩阵、审批人=受益人、manager 不能撤销 manage_grants、受益人放弃、admin 强制撤销、创建者待审批撤回、hidden 阻断管理者、组动态）；列表（范围/AND 过滤/排序/响应字段/空数组/惰性过期 + 审计）；ticket（L1/L2/owner/授权/admin 非 owner/hidden/离线/凭据撤销/缺 fetch_url/字段与哈希存储/无回执端点；核销成功/绑定/一次性/5 分钟边界/used 先于 expired/撤权/hidden/停用/需改密/hash 变化/present=false 且不消费/4 goroutine 并发仅一次成功/审计）；审计范围（grant/ticket 事件在 admin/owner/actor/manager/beneficiary 下的可见性、过滤与无明文泄露）；后台扫描（启动即扫 + ctx 取消退出 + grant.expire 审计）。
- `gofmt -l src tests` 无输出；`go vet ./...` 无问题；`go build ./...` 通过。
- 测试 DB 使用独立端口 `PG_PORT=55434`（未与 T05 的 55433 冲突）；T06 测试 helper 全部以 `t06` 前缀命名，未改 `harness_test.go`；用 SQL seed project/file/connector/user/group，不依赖 T05 端点。T06 测试为验证 7/90 天授权过期，在测试配置中放宽了 JWT/refresh/session TTL（仅测试夹具，生产默认 TTL 不变）。

### 给集成/Web/E2E 的注意点

- **Grant 响应**：`resources` 严格按 OpenAPI `ResourceRef` 只返回 `{type,id}`（`additionalProperties: false`；数据库 `grant_resources` 仍保存 `project_id/file_id/classification/ordinal`，排序保持 ordinal）。`expires_at`：pending 为待审批到期、active 为授权到期、终态为最后到期；`decided_at/decided_by` 仅审批/自动生效/拒绝后出现（撤销 pending 不产生，撤销 active 保留审批人）。
- **approve/reject**：仅资源 owner 可操作（admin 非 owner 也为 403 `access.denied`）；审批人不得为受益人（user 本人或当前组成员）；`grant_id` 必填 query；可选 body `{reason}`，非空时写入审计 `reason`（trim、≤1024 rune），缺省 `ok`/`rejected`；空 body 合法。`revoke` 无 body（忽略请求体）。`/grants/create` 严格 JSON（未知字段 422），成功 201。
- **状态/过期细节**：approve/reject 对已过期 pending 先持久化 `expired` + `grant.expire` 审计再返回 409 `grant.expired`；对已过期 active 先持久化过期再按“非 pending”返回 409 `grant.invalid_state`。revoke 对过期 pending/active 返回 409 `grant.expired`；对已终态返回 409 `grant.invalid_state`。`grant.expire` 审计 actor 为 `system/scheduler`、decision `expired`、reason `expired`。
- **列表**：`/grants/list` 先执行全局 `ExpireDue`（持久化到期记录 + `grant.expire` 审计）再查询；非 admin 范围 = 创建者、审批人、受益人（user 本人/当前组成员）、资源 owner、有效 `manage_grants` 持有者；排序 `created_at DESC, grant_id DESC`；`resource_type`/`resource_id` 对 `grant_resources` 精确匹配（按项目过滤只匹配项目级授权记录，不含项目下文件级授权）；管理权可见性对 hidden 资源不展示（仅 creator/beneficiary/owner/admin 可见），比 T04 审计范围更严格。
- **ticket**：签发检查连接器在线（凭据活跃 + `last_seen >= now-60s`）且 `fetch_url` 为非空 https；缺失/非法 `fetch_url` 按离线返回 409 `connector.offline`（保证 `connector_url` 契约）。文件不存在不写审计；文件存在但 present=false/不可见/无原文权限/离线均写 `ticket.issue` deny 审计。ticket 明文只出现在签发响应，库中仅 SHA-256；有效期 5 分钟（`TICKET_TTL`）。
- **核销**：仅连接器凭据；`schema_version` 缺失或 ≠ `"1"` → 422 `version.unsupported`（与 heartbeat 一致）；字段形态错误 → 422 `validation.failed`；绑定错误/不存在 → 401 `ticket.invalid`；used → 409 `ticket.used`；expired → 401 `ticket.expired`；检查顺序为 绑定 → used → expired → 二次检查。二次检查（用户存在/启用/不要求改密、文件 present/可见、原文权限、hash 一致）失败一律 401 `ticket.invalid` 且不消费；并发只有一个成功。核销只校验连接器凭据，不重新要求在线（在线仅在签发检查）；ticket 过期在核销时判定，无 `ticket.expire` 审计动作。
- **后台**：`StartBackground` 启动即扫描一次，之后每 10 秒；ctx 取消即退出（main 已等待其退出）。后台过期审计 `request_id="scheduler"`，惰性过期使用触发请求的 request_id。可用 `CENTER_TEST_DEBUG=1` 排查。
- **与 E2E 的对应**：admin 自授权（admin 非 owner → 403；若 admin 同时是资源 owner 按 owner 自申 → 422）；admin 审批自己为受益人的申请（非 owner → 403 `not_owner`，owner 且受益人 → 403 `approver_is_beneficiary`）；bob 作为管理者转授 manage_grants → 403；admin 撤销 manage_grants → 允许；bob 取 L2 无授权 → 403 `l2_requires_grant`；撤权后旧 ticket 核销 → 401 `ticket.invalid`（`revoked_grant`），新 ticket 签发 → 403/404；停用用户已发 ticket 核销 → 401 `ticket.invalid`（`user_disabled`）。
- **T05 集成**：T05 的 `/projects/detail`、`/search` 继续复用 `policy` 即可与本 ticket 生效状态一致（本 ticket 写 pending 时设置 `pending_expires_at`、资源 `project_id` 与 `ordinal`）；ingest 移除文件后本 ticket 的签发/核销会按 present/policy 拒绝；T05 无需调用 grants/tickets 包。

### 偏差/取舍

1. `owner 为自己申请` → 422 `validation.failed`（field `subject.id`，所有者不需要授权）；`admin`/管理者给自己或自己所在组授权 → 403 `access.denied`；`自己所在组` 按当前组成员判定（组 owner 不自动为成员）。
2. 撤销的“受益人本人”严格按 notes 3.5 定义为 `subject.type='user' AND subject.id=调用者`；组成员不视为本人（离组即失去组授权），管理权组授权成员也不能以受益人身份撤销；`manage_grants` 仅 admin、资源 owner、受益人本人（user）可撤销，管理者（含组 manage_grants 成员）不可撤销/转授。
3. 审计 `reason` 采用机器可读代码：成功/记录默认 `ok`，拒绝用 `rejected`，过期用 `expired`（除非 approve/reject body 提供 reason）；deny 用具体原因（如 `self_apply_only`、`owner_does_not_need_grant`、`manage_grants_requires_owner`、`mixed_classification`、`cross_owner`、`fetch_raw_requires_l2`、`approver_is_beneficiary`、`not_owner`、`revoked_grant`、`hash_changed`、`l2_requires_grant`、`connector_offline` 等）。
4. `grant.create` 用于 owner/admin/有效管理者的主动发起（含其失败审计）；普通用户申请及其失败审计记 `grant.request`。早期字段校验失败（尚未解析资源）对非管理员记 `grant.request`。
5. 跨 owner 批量校验先于创建者角色判定：普通用户跨 owner 自申返回 422（而不是 403），owner/管理者的跨 owner 也是 422。
6. `approve/reject` 对已过期 active 返回 `grant.invalid_state`（notes：“非 pending → invalid_state”）；`revoke` 对已过期 active 返回 `grant.expired`（notes：撤销“过期先持久化并返回 grant.expired”）。
7. 列表过滤 `resource_type`/`resource_id` 为精确匹配；`resource_id` 单独传时匹配任一类型资源。
8. 未新增 `docs/` 说明（ticket 标为可选），接口/实现说明集中在 ticket Comments 与代码注释。
9. 未改 `main.go`；T04 提供的 `StartBackground(ctx, s)` 已由 main 以 goroutine 启动并等待退出。

### 遗留/后续

- 无已知功能遗留；T05 合入后由 lead 做 T05+T06 集成与 E2E；若 E2E/Web 需要按项目过滤同时包含文件级授权，可在 `/grants/list` 的 `resource_type=project` 语义上补充（当前按契约精确匹配 `grant_resources`）。
- 未做 `-race` 全量运行（并发核销用例已用 4 goroutine 覆盖）；未做真实连接器端到端取数（T09 E2E 范围）。
