# T06 授权、审批、取数 ticket 与后台过期

> Status: ready-for-agent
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
