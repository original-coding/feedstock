# feedstock MVP 实现约定（任务图共享事实源）

> 状态：实现期约定 · 2026-12-15
> 上游事实源：`docs/current.md`（业务规则）、`spec/`（接口契约）、`docs/design/` 与 `docs/adr/`（技术决策）。
> 本文只补充“实现如何落地”的约定与契约未写明的边界解释；与 `docs/current.md` / ADR 冲突时以上游为准，并在 ticket Comments 里指出。

## 0. 工作方式

- 集成分支：`integration/mvp-v1`（从 `main` 创建）。所有 ticket 分支从集成分支当前 tip 创建，完成后合入集成分支，不互相合并。
- 每个 ticket 一个 worktree：`.worktrees/<NN>-<slug>`，分支 `t<NN>-<slug>`。实现者在自己的分支提交，提交信息用中文，代码标识符/协议字段用英文。
- ticket 文件：`.scratch/mvp-v1/tickets/<NN>-<slug>.md`。开工写 `Status: in-progress`，完成写 `Status: done` 并在 `## Comments` 追加：分支、提交、测试命令与结果、遗留/偏差。**不要修改其他 ticket 文件。**
- 先读 ticket 文件，再读本文相关章节，再读 `spec/` 与 `docs/design/systems/*.md`。不要重复实现已有约定。
- 实现每个 ticket 时调用 `tdd` skill；先写失败测试再实现。单元测试保持聚焦，重行为与集成。
- 不可修改其他 ticket 的写入范围。跨范围改动先在 Comments 记录，由 lead 协调；紧急共享修复由 lead 做。
- 环境：每次 bash 调用先 `source /home/lightning/work/feedstock/tmp/toolchain/env.sh`。工作区可写；`$HOME`、`/tmp` 不可依赖（`/tmp` 每次调用会被清理）。所有持久化产物放在仓库内 `tmp/`（已 gitignore）或 `.worktrees/`。
- 工具链：Go 1.23.6（`tmp/toolchain/go`）、Node 22、npm/pnpm、Python 3.12（`uv`）、Docker 29 + Compose v5、openssl、系统 Chrome 155（Playwright 全局包在 `/opt/dsh-e2e/node_modules`）。
- 网络：npm/pypi、`goproxy.cn`、`golang.google.cn`、`hf-mirror.com` 可达；`proxy.golang.org`、`huggingface.co`、`registry-1.docker.io` 直连不可达。Docker 镜像用本机已有 `pgvector/pgvector:pg16`、`node:20-slim`、`python:3.12-slim`、`debian:bookworm-slim`；Dockerfile 中需要 Go 时从 `https://golang.google.cn/dl/go1.23.6.linux-amd64.tar.gz` 下载，Python 包用 pypi，模型用 `HF_ENDPOINT=https://hf-mirror.com`。npm 在容器内优先 `https://registry.npmjs.org`，如失败可换 `https://registry.npmmirror.com`（实现时实测）。
- 不提交秘密、真实原文、凭据；测试夹具用合成数据。日志只输出元数据。
- 文档与提交用中文。

## 1. 目录与写入范围

```
spec/                       契约（T01）
src/sdk/                    生成物（T01）
tests/contract/             契约测试（T01）
src/core/                   Go 中心核心（T04 基础；T05 目录/接入/检索；T06 授权/ticket/审计查询）
src/surfaces/http/          Go HTTP 协议适配（按文件拆分：T04 基础/路由/认证/用户/组/连接器/审计/静态；T05 catalog；T06 grants/tickets）
src/cmd/center/             中心可执行入口（T04）
src/embedding/              Python embedding 服务 + Dockerfile（T02）
src/connector/              TypeScript 连接器 + 本机接入 CLI + 打包脚本（T03）
web/                        React+TS+Vite SPA（T08）
tests/web/                  Web Playwright 规格（T08）
docker/                     Compose、Dockerfile、入口脚本（T09；center/embedding 的 Dockerfile 也由 T09 写）
scripts/                    CA/启动/验收脚本（T09）
tests/e2e/                  后端 E2E（T09）
docs/                       实现文档/部署/验收记录（各 owner 写各自主题；T09 部署文档；lead 最终验收记录与 README）
```

Go module 在仓库根：`go.mod`（module `github.com/original-coding/feedstock`）与 `go.sum` 由 T04 拥有；T01/T05/T06 需要新依赖时在 Comments 说明，避免并行改 `go.mod`——T05/T06 尽量只用 T04 已引入依赖（`pgx/v5`、`golang.org/x/crypto`、`github.com/go-oauth2/oauth2/v4`、`github.com/golang-jwt/jwt/v5`、`github.com/google/uuid`）。如确需新增，先联系 lead 或直接添加并在 Comments 记录（合并时由 merger 处理冲突）。

## 2. 契约补充（T01 统一修改，其他 ticket 按此实现）

`spec/` 已是 v1 草案；以下为已确认的实现期补充，T01 必须同步更新 OpenAPI/JSON Schema/说明/契约测试：

1. **`User` 增加 `is_admin: boolean`（必填）**。`/auth/me`、登录响应、用户列表、用户详情、组 owner/创建者相关引用中的 `User` 均返回。`UserRef` 不变。用于 Web 判断管理入口；角色仍由服务端裁决。
2. **`FileDetail` 增加 `access_status`（必填，枚举 `owner/direct/granted/pending/requestable`）**，不新增其他字段。用于项目详情/管理页展示访问状态；计算规则见第 3.3 节。
3. **审计动作增加 `project.update`、`file.update`**：更新 `spec/audit-actions.md`、`spec/schemas/audit-event.json` 的 action 枚举、`center-v1.yaml` `/audit/query` 的 action 枚举。触发：修改项目/文件摘要、标签、discoverability 成功或失败时分别记录 allow/deny。
4. **中心健康检查**：`GET /api/v1/health`（无认证）→ `200 {"status":"ok"}`（DB 不可用返回 `503 service.unavailable`）。加入 `center-v1.yaml` 与契约测试。
5. **Embedding 内部契约**：新增 `spec/openapi/embedding-v1.yaml` 与 `spec/schemas/embedding-request.json`、`embedding-response.json`、`embedding-health.json`，并更新 `spec/README.md`。接口（无认证，仅内部网络）：
   - `GET /healthz` → `200 {"status":"ok","model_id":"<str>","model_version":"<str>","dimension":<int>}`；模型未就绪 `503 service.unavailable`。
   - `POST /v1/embed`，请求 `{"schema_version":"1","texts":["..."]}`：`texts` 1..64 项，每项 1..4096 字符。响应 `{"schema_version":"1","model_id":"...","model_version":"...","dimension":N,"vectors":[[float...],...]}`；`vectors` 与 `texts` 等长且每个长度 = `dimension`，向量 L2 归一化。错误用 `application/problem+json`（`validation.failed` 422、`service.unavailable` 503、`internal.error` 500）。
   - `POST /v1/embed` 不记录请求文本；错误 detail 不回显文本。
6. **`X-Request-Id`**：中心与连接器接受可选 `X-Request-Id`（`^[A-Za-z0-9_.-]{1,128}$`），否则生成；响应回显并在 problem 的 `request_id`/`instance` 中使用。写入 `spec/README.md` 基本约定。
7. 生成物：TS 类型/客户端用 `openapi-typescript` 生成到 `src/sdk/ts/`；Go 类型用 `oapi-codegen` 生成到 `src/sdk/go/`（若工具对 3.1/外部 `$ref` 不兼容，可用最小生成脚本，但必须可重复生成并提交，且带无漂移检查）。`scripts/contract-check.sh` 提供：schema/OpenAPI 校验、生成物无漂移、跨语言向量（`go test` 中心向量测试 + 连接器向量测试）入口。
8. 不新增业务错误码。既有码的映射见第 3.6 节（尤其“高于项目最高密级”归入 `ingest.unsupported_classification`）。
9. 不新增其他接口/字段。若实现中发现契约缺口，先记录在 ticket Comments 并通知 lead，不擅自扩接口。

## 3. 业务规则解释（实现与验收共同遵守）

### 3.1 主体、发现性与可见性

- 用户请求先认证（JWT/PAT/session），再加载当前用户；停用 → `403 auth.account_disabled`；`password_change_required` → 除 `/auth/me`、`/auth/password`、`/auth/logout` 外一律 `403 auth.password_change_required`。每次请求都查库，不只验签名。
- `owner` = 项目所有者；`admin` = `is_admin=true`。
- 有效授权（effective grant）：`state='active'` 且 `now < expires_at`，且主体命中当前用户（`subject_type='user' and subject_id=user` 或 `subject_type='group'` 且用户当前在组内）。资源命中：项目级授权命中项目及其所有文件；文件级授权只命中该文件。动作：`manage_grants` 在 restricted 可见性上视同 `view`（hidden 仍只允许 owner/admin）；便于管理者管理资源。
- 文件必须 `present=true`（在当前快照中）。被移出快照的文件对所有 API 不可见（owner/admin 也不再列出），但记录、授权、历史版本保留；重新出现时恢复同一 `file_id` 和原授权。
- **文件可见性**（`fileVisible`）：
  1. 文件 `present=true`；否则 false。
  2. owner/admin → true。
  3. 项目或文件 `discoverability='hidden'` → false。
  4. 项目与文件都为 `public` → true。
  5. 否则（项目或文件为 `restricted`）→ 存在命中该文件的有效授权（动作 `view`/`fetch_raw`/`manage_grants`，文件级或项目级）→ true；否则 false。
- **项目可见性**（`projectVisible`）：
  1. owner/admin → true。
  2. 项目 `hidden` → false。
  3. 项目 `public` → true。
  4. 项目 `restricted` → 存在命中该项目的有效授权（动作任意，项目级）或存在命中该项目任一 `present` 文件的有效授权（动作任意）→ true；否则 false。
- **检索/管理页可见**：owner/admin 可见其可见项目；其他用户仅当 `projectVisible && 至少一个 fileVisible` 时项目才出现。`/projects/detail`：项目不可见 → `404 resource.not_found`；返回可见文件（owner/admin 含 hidden 文件；其他用户仅 `fileVisible` 文件）。
- 资源不可见一律 `404 resource.not_found`（不泄露存在性）；可见但动作不允许 `403 access.denied`。

### 3.2 原文访问与访问状态

- **hidden 阻断（T07 A1，以 `docs/current.md:60` 为准）**：项目或文件为 `hidden` 时，非所有者一律不能取原文（含 admin 与持有有效 `fetch_raw` 授权者）；owner 仍可取自己的 hidden 文件；admin 仍可查看 hidden 描述符（检索/详情）。旧授权保留，恢复可见后重新生效。
- L1：通过可见性检查且非 hidden 后即可 `fetch_raw`（owner 直接取；admin 非 owner 可取可见的非 hidden L1；非 owner 需要 public 或 restricted+有效授权，见可见性）。
- L2：owner（项目所有者）或存在命中该文件的有效 `fetch_raw` 授权（文件级或项目级），且非 hidden；admin 不因管理员身份获得 L2 原文。
- **文件 `access_status`**（对调用者）：
  1. `owner`：调用者是项目所有者。
  2. 非 owner 且项目/文件为 `hidden` → `requestable`（原文被 hidden 阻断，不得给出 `direct`/`granted`；含 admin 可见的 hidden L1 与持有效授权的非 owner）。
  3. `direct`：非 owner、非 hidden、`classification='L1'` 且文件对调用者可见。
  4. `granted`：非 hidden，存在命中该文件的有效 `fetch_raw` 授权。
  5. `pending`：不存在上述，但非 hidden，且存在命中该文件、状态 `pending` 且未超过 7 天待审批期的 `fetch_raw` 授权（主体命中调用者）。
  6. `requestable`：其他。
  - 顺序即优先级（owner > hidden 阻断 > direct > granted > pending > requestable）。
- **access_summary**（项目卡片）：对“考虑中的文件集合”计算；有 `q` 且 `matched_files` 非空时用 `matched_files`，否则用调用者可见的 `present` 文件。全部状态 ∈ {owner,direct,granted} → `direct`；至少一个 ∈ {owner,direct,granted} → `partial`；否则 `requestable`。集合为空（如 owner 的已清空项目）→ `requestable`。

### 3.3 检索语义

- 无 `q`（未提供或 trim 后为空）：忽略 `search_mode`；按 `updated_at` 倒序、`project_id` 次序；`matched_files=[]`，不返回 `matched_by`。
- 有 `q`：`q = strings.TrimSpace(q)`，长度 1..2048；`search_mode` 默认 `hybrid`。
  - `keyword`：按空白切分 token（全小写）；文本命中当且仅当每个 token 都是文本的大小写不敏感子串。项目检索文本（名称+标签+摘要，`model.ProjectSearchText`）与可见文件摘要分别匹配。
  - `semantic`：调用 embedding 得查询向量，余弦相似度 ≥ `SEMANTIC_MIN_SCORE`（默认 0.50，可配置；召回优先，短词/标签型查询建议 hybrid/keyword；见 docs/semantic-recall.md）视为命中；只比较与当前模型 `model_id+model_version` 相同的向量；不混用不同模型向量。
  - `hybrid`：keyword 命中或 semantic 命中即命中；`matched_by` 取 `keyword`/`semantic`/`both`。
  - 项目相关度 = 项目摘要匹配分与命中文件匹配分的最大值：keyword 命中记 1.0；semantic 命中记余弦值；both 记 1.0+余弦值+0.5。排序：相关度降序 → `updated_at` 降序 → `project_id`。
  - `matched_files`：可见且命中 `q` 的文件（按相关度降序、`path` 升序）；`snippet` = 文件摘要前 200 个 rune（超出加 `…`，schema 上限 2048）。仅项目摘要命中时 `matched_files` 可为空。
  - embedding 调用失败或模型不可用 → `503 service.unavailable`（不静默降级）。`keyword` 模式不调用 embedding。
- 过滤（全部 AND，在可见性过滤之后）：
  - `connector_id` 精确；`tag` 数组要求项目 tags 全部包含（允许重复，按值计数至少具备）；`project_name` 精确；`classification` 要求存在一个可见（owner/admin 为全部 present）文件该密级；`path` 为可见文件路径的子串（大小写敏感）；`updated_from`/`updated_to` 闭区间作用于项目 `updated_at`；`access_status` 要求“考虑中的文件集合”中至少一个文件具有该状态（有 q 时考虑 matched_files，无 q 时考虑可见文件）。
  - 非法 UUID/时间/枚举/分页 → `422 validation.failed`（带 `errors`）。
- 嵌入索引：项目检索文本（名称+标签+摘要）和每个 `present` 文件摘要各一条向量；重新接入或 patch 项目摘要/标签、文件摘要时更新；移出快照保留旧向量但检索按 `present`/可见性过滤。模型版本随索引记录；不同模型不比较。

### 3.4 接入

- 请求先校验连接器凭据 + 用户 PAT（两者都必须有效）；`connector_id` 由连接器凭据确定。项目身份 `(connector_id, project_name)`。
- 校验顺序与错误码：
  1. JSON 非法/结构非法 → `422 ingest.invalid_snapshot`（带 `errors`；缺 `schema_version` 也算）。
  2. `schema_version != "1"` 或 `snapshot_hash_algorithm != "sha256-jcs-v1"` → `422 version.unsupported`。
  3. `files` 为空 → `422 ingest.empty_files`。
  4. 文件 `classification` 出现 L1/L2 之外的值（含 L3/L4、未知）→ `422 ingest.unsupported_classification`（不得降级）。
  5. 字段约束（项目名、摘要、tags ≤128、路径规则、hash 格式、`files` ≥1 等）不合法 → `422 ingest.invalid_snapshot`（`errors` 指明 `project.name`、`files[0].path` 等）。
  6. 中心按规范化规则重算快照 hash，与 `snapshot_hash` 不一致 → `422 ingest.hash_mismatch`。
  7. 权限：新项目任意启用用户可建；已有项目要求调用者是 owner、admin，或持有有效项目级 `manage_grants` 且项目非 `hidden`；否则 `403 access.denied`。管理员/管理者代为接入不改变 owner。
  8. 并发：事务内对 `(connector_id, project_name)` 取 advisory xact lock（`pg_try_advisory_xact_lock`）；占用中 → `409 connector.conflict`。取不到锁立即返回，不排队。
  9. 幂等：已有项目且 `current_snapshot_hash == snapshot_hash` → 200 `unchanged`，不更新、不重新嵌入、不产生新版本（仍需通过权限检查）。
  10. 密级规则：已有文件（含曾被移出快照的文件，按 `(project_id, path)` 匹配）提交的密级与已记录不同 → `422 ingest.classification_change`（整次失败）；新文件密级 > `project_max_classification` → `422 ingest.unsupported_classification`（整次失败）；L3/L4 已在第 4 步拒绝。
  11. 嵌入：对项目检索文本（名称+标签+摘要）+ 本次快照全部文件摘要（批量 ≤64/次）调用 embedding；失败 → `503 service.unavailable`，快照不切换。嵌入成功后才写入。
- 成功写入（同一事务）：项目新建（owner=调用者，`project_max_classification` = 当次文件最高密级，默认 discoverability `public`）或更新（`project_summary`、`tags`（排序后保存，保留重复）、`current_snapshot_hash`、`updated_at`；owner、max classification、discoverability 不变）；文件：新文件 `public`、`present=true`；已有路径更新 `content_hash`/`summary`/`present=true`，`updated_at` 仅在版本或摘要变化或从移除恢复时更新；本地快照中不存在的旧文件置 `present=false`（不改 discoverability/密级/授权）；写入 `file_versions`（`file_id, content_hash, summary`）。项目 `updated_at` 更新为本次时间。
- 审计 `ingest.submit`：成功 allow（reason `created/updated/unchanged`）；失败 deny（reason 为错误码或简短原因）。actor 为提交用户，resource 为 project（`project_id` 存在时填 UUID，否则 `id` 用项目名，`connector_id` 必填）。
- 连接器本地也做同样的输入/密级/空列表/hash 校验（见第 4 节），但中心必须独立校验。

### 3.5 授权与审批

- 状态机：`pending` → `active`/`rejected`/`revoked`/`expired`；`active` → `revoked`/`expired`；其余终态。`pending` 默认 7 天过期（`created_at + 7d`）；`active` 的 `expires_at = 批准时间 + requested expires_in_days`（默认 90，1..3650）。`Grant.expires_at`：pending 返回待审批到期时间；active 返回授权到期；终态返回最后到期时间。`decided_at`/`decided_by` 仅在审批/自动生效后出现。
- 惰性过期：读写与策略评估把超期记录视为过期；`Grant` 列表/审批/撤销前把到期记录持久化更新为 `expired`，并写 `grant.expire` 审计（actor `system`/`scheduler`，decision `expired`，resource grant，project_id 取首个资源项目）。后台每 10 秒扫一次到期记录。策略评估本身可只按时间判断，不强制写库。
- 创建（`POST /grants/create`）：
  - 资源全部存在且 `present`（文件）；不允许项目/文件混合跨 owner：所有资源必须属于同一 owner，否则 `422 validation.failed`。batch `view`/`fetch_raw` 的所有资源分类（项目取 `project_max_classification`，文件取 `classification`）必须相同，否则 `422 validation.failed`；`manage_grants` 不做同密级限制。
  - **混合密级项目（T07 A3，`docs/current.md:159-160`）**：`view`/`fetch_raw` 的资源含项目时，若该项目文件记录集合（含已移出快照但保留的文件记录）存在多种 `classification`（或与 `project_max_classification` 不一致），整笔 `422 validation.failed`（field `resources`，审计 reason `mixed_classification`）；混合密级项目需按密级拆成多笔文件级授权。项目文件全同密级时允许（`fetch_raw` 仍需 L2；`view` 任意统一密级）。`manage_grants` 不受限，按 `project_max_classification` 走审批。
  - `fetch_raw` 授权只接受 L2 资源（项目 `project_max_classification=L2` 或文件 `classification=L2`）；L1 资源申请 `fetch_raw` → `422 validation.failed`（L1 不需要）。`view` 可用于任意资源。
  - 创建者身份判定：
    - `owner/admin` 或对该批资源都有有效 `manage_grants`（项目级或对应文件级）→ 主动发起；但**受益人不能是创建者本人或其所在组**（admin/owner/管理者给自己或自己所在组授权）→ `403 access.denied`。
    - 普通用户（对资源无管理权）只能为**自己**（`subject.type='user'` 且 `subject.id=创建者`）申请 `view`/`fetch_raw`，且每个资源必须对创建者可见（不可见 → `404 resource.not_found`）；动作记 `grant.request`。普通用户申请 `manage_grants`、为他人/组申请 → `403 access.denied`。owner 为自己申请 → `422 validation.failed`（所有者不需要授权）。
    - `manage_grants` 只能由 owner 或 admin 发起（管理者不能转授）→ 否则 `403 access.denied`。
    - 创建时 `pending`；**例外**：`manage_grants` 且全部资源分类为 L1（按当前密级审批规则无需审批）→ 直接 `active`（`decided_at=now`、`decided_by=创建者`、`expires_at=now+days`），审计 decision `allow`；其余 `manage_grants` 仍 `pending`，由 owner 批准。
  - 普通授权（view/fetch_raw）即使创建者是 owner/manager 也先 `pending`，需 owner 批准后生效。
- 批准/拒绝（`/grants/approve`、`/grants/reject`）：仅 `pending`；仅资源 owner 可操作；approver 不得是受益人（user 本人或组内成员）→ `403 access.denied`；非 owner → `403 access.denied`。pending 已过期 → 持久化 `expired` + `grant.expire` 审计，返回 `409 grant.expired`。非 pending → `409 grant.invalid_state`。批准后 `active`，`expires_at=now+requested_days`，写 `decided_at/by`；拒绝 → `rejected`，写 `decided_at/by`；审计 `grant.approve` allow / `grant.reject` deny。请求中的可选 `reason`（trim 后 ≤1024 rune）只写入 `grants.decision_reason`（空则为 NULL），**不进入审计**；审计 `reason` 固定机器码：approve 为 `ok`，reject 为 `rejected`（T07 A5）。
- 撤销（`/grants/revoke`）：仅 `pending`/`active`；过期先持久化并返回 `409 grant.expired`（或已终态 → `409 grant.invalid_state`）。允许的操作者：
  - admin（任意）；
  - owner（全部资源）；
  - 普通授权（view/fetch_raw）的当前有效 `manage_grants` 持有者；
  - 创建者（待审批时撤回自己的申请，普通用户可撤回自己的 `grant.request`）；
  - 受益人本人（`subject.type='user'` 且 `subject.id=调用者`；`manage_grants` 也可由受益人本人放弃）。
  - 其他人 → `403 access.denied`。`manage_grants` 授权：只有 admin、owner、受益人本人可撤销（管理者不能撤销他人的管理权）；创建者若为 owner/admin 已覆盖。审计 `grant.revoke` decision `recorded`。
- 列表（`/grants/list`）：admin 全部；否则包含：创建者、资源 owner、资源有效 `manage_grants` 持有者、受益人（user 本人或组成员）、审批人（`decided_by` 本人）。按过滤条件 AND；按 `created_at` 倒序、`grant_id`。
- 组授权动态生效：每次策略评估按当前组成员判断；离组立即失效；成员不因组授权获得管理权转授能力（组授权 `manage_grants` 的成员可管理普通授权，但不能创建 `manage_grants`）。
- 审计：`grant.request`/`grant.create`（pending→`pending`，自动生效→`allow`）、`grant.approve`、`grant.reject`、`grant.revoke`、`grant.expire`；resource 为 grant（`id=grant_id`），`project_id` 取首个资源项目；decision 见 `spec/audit-actions.md`；失败操作也写 deny 审计。

### 3.6 取数

- 签发（`POST /files/fetch-ticket?file_id=`）：
  1. 文件不存在/不在当前快照/对调用者不可见 → `404 resource.not_found`（文件存在时写 `ticket.issue` deny 审计）。
  2. 原文权限：L1 通过；L2 需 owner 或有效 `fetch_raw` 授权；否则 `403 access.denied` + deny 审计。
  3. 连接器离线（凭据未撤销且 `last_seen_at >= now-60s` 才在线）→ `409 connector.offline` + deny 审计。
  4. 生成 ≥32 字节随机不透明 ticket（如 `fst_` + base64url(32B)），只存 SHA-256 哈希；有效期 5 分钟；绑定 user、connector、file_id、`file.content_hash`、`fetch_raw`。返回 `connector_url`（心跳上报的 `fetch_url`）、`expires_at`、`file_id`、`file_hash`、`ticket`、`schema_version`。写 `ticket.issue` allow 审计。
- 核销（`POST /connector/tickets/redeem`，仅连接器凭据）：
  - 按 ticket 哈希查；不存在/绑定 connector 不符/请求 `file_id` 与绑定不符 → `401 ticket.invalid` + deny 审计。
  - 已使用 → `409 ticket.used` + deny 审计；已过期 → `401 ticket.expired` + deny 审计（先查 used 再查 expired）。
  - 锁 ticket 行 `FOR UPDATE`；重新检查：用户存在且启用且不要求改密；文件仍存在、`present`、可见；原文权限仍满足（L2 需 owner 或有效 `fetch_raw`）；`file.content_hash == ticket.file_hash`；任一不满足 → `401 ticket.invalid` + deny 审计，ticket 不消费。
  - 通过：置 `used_at=now`，审计 `ticket.redeem` allow（actor=connector，resource=file，project_id、path、connector_id），返回核销响应（`user_id`、`action='fetch_raw'`、`file{file_id, project_id, project_name, path, content_hash}`）。并发时只有一个成功，其余 `409 ticket.used`。
- 连接器离线/中心不可用时不得开始取数；连接器不回传下载结果。

### 3.7 审计与查询

- 动作严格使用 `spec/audit-actions.md` + 新增 `project.update`/`file.update`。触发点：
  - `auth.login`（成功 allow/失败 deny；actor 用户或未知时 system/`auth`；resource session）；`auth.logout`；`auth.password_change`（成功 allow/失败 deny）。
  - `user.create/update/disable/enable/password_reset`；`group.create/update/member_add/member_remove`；`pat.create/revoke`；`connector.create/credential_reset/credential_revoke`。
  - `ingest.submit`；`search.execute`（allow，reason 记 mode/ok，不记 q）；`project.view`/`file.view`（detail 成功 allow；不可见但存在时 deny；每个可见文件另记一条 `file.view` allow）；`project.update`/`file.update`（成功 allow、失败 deny）。
  - `ticket.issue`、`ticket.redeem`；`grant.request/create/approve/reject/revoke/expire`。
  - 心跳、审计查询本身不记审计。全量动作见 `spec/audit-actions.md`。
- 字段：`event_id` UUID、`occurred_at` UTC RFC3339（秒精度即可）、`actor{type,id}`、`action`、`resource{type,id?,connector_id?,project_id?,path?}`、`decision`、`reason`（简短机器可读/代码，不含个人信息/原文/凭据，如 `ok`、`invalid_credentials`、`l2_requires_grant`、`hidden`、`revoked_grant`、`hash_changed`）、`request_id`。映射为 API 响应时 `schema_version="1"`，省略空字段。
- 查询范围：admin 全部；否则 `actor_type='user' AND actor_id=self` OR `project_id IN (自己拥有的项目)` OR `(resource_type='connector' AND resource_id IN 自己的连接器)` OR `(actor_type='connector' AND actor_id IN 自己的连接器)` OR `(resource_type='grant' AND resource_id IN 自己作为 owner/manager/受益人/审批人参与的 grant)`。实现时 grant 事件的 `project_id` 已覆盖 owner；对普通用户自身的申请，actor 即本人已覆盖；对组受益人（非 actor）可额外按 grant 主体匹配。审计只读，无更新/删除接口。
- 审计查询过滤：action/actor_id/resource_type/resource_id/decision/from/to/page/page_size；倒序 `occurred_at, event_id`；`total` 为过滤后总数。

### 3.8 账户、组、连接器、PAT 的细节

- 用户：admin 创建（生成符合策略的初始密码，只在创建响应返回一次，`password_change_required=true`）；`users/update` 改 `display_name`/`enabled`；停用立即撤销全部 session、refresh、PAT（保留授权，重新启用后生效）；禁止停用系统预置 `admin`。`users/password-reset` 生成新初始密码并置 `password_change_required=true`、撤销 session/refresh。`users/detail`、`users/list` 仅 admin。`is_admin` 在响应中返回。
- 密码：仅 ASCII 可打印（`\x20-\x7E`），≥8 位，至少字母+数字；哈希用 bcrypt。登录失败不锁定；失败/成功均写审计与日志（不含密码）。登录请求 `username` 不存在或密码错 → `401 auth.invalid_credentials`；密码正确但停用 → `403 auth.account_disabled`。
- Session：随机 32B token，只存哈希；约 8h；cookie `feedstock_session`，`Path=/api/v1; HttpOnly; Secure; SameSite=Strict`。**改密（T07 A4，`spec/auth.md:43`）撤销全部 session（含当前）与全部 refresh，并清除 `feedstock_session`/`feedstock_refresh` cookie（Set-Cookie 过期）；用户须用新密码重新登录建立新 session；PAT 不因改密撤销**；登出撤销当前 session 与 refresh。
- OAuth：Authorization Code + PKCE S256，client `feedstock-web`，redirect_uri 固定为 `WEB_ORIGIN + "/oauth/callback"`，code 一次性、约 2 分钟；access JWT HS256 `iss/aud/sub/iat/exp/jti`（约 30 分钟），不包含角色/密级；refresh 不透明随机 token 约 8h、只存哈希、每次刷新轮换，旧 refresh 立即失效；refresh 存 cookie `feedstock_refresh`（`Path=/api/v1; HttpOnly; Secure; SameSite=Strict`），响应体只返回 access token。`/oauth/authorize` 需要有效 session 且 `password_change_required=false`，否则 `401 auth.login_required` / `403 auth.password_change_required`。`/oauth/token` 支持 `authorization_code` 与 `refresh_token`（form-urlencoded）；code/verifier/refresh 无效/过期分别用 `auth.token_invalid`/`auth.token_expired`；用户停用 `403 auth.account_disabled` 并撤销；要求改密 `403 auth.password_change_required`。建议用 `github.com/go-oauth2/oauth2/v4` 实现协议状态机（PKCE 已支持），自定义 AccessGenerate 签发 JWT、自定义 TokenStore 落 PostgreSQL（refresh 哈希、按用户撤销）；若该库集成成本过高，记录原因后可采用等价实现，但必须覆盖全部协议与安全用例。
- cookie 认证的写接口（login/logout/password/oauth token）如果带 `Origin` 头，必须等于 `WEB_ORIGIN`，否则 `403 auth.forbidden`。
- PAT：`fspat_` + 32B base64url；只返回一次；默认 30 天（1..3650）；`list` 只返回未撤销 token（含过期？过期仍可列出但不可用；含 `last_used_at` 可选）；`revoke` 仅本人且仅自己的 PAT（否则 404）；用 PAT 调用时更新 `last_used_at`；过期/撤销/停用 → `401 auth.token_expired` / `auth.token_invalid` / `403 auth.account_disabled`。
- 组：admin 只能通过 `/groups/create` 创建并指定 owner；owner 可管理成员（加/删）；admin 也可管理成员、改名称/owner；`groups/list` 任意登录用户可见（返回 id/name/owner/created_at）；`groups/detail` 任意登录用户？——为便于选择，任意登录用户可读；`groups/members/list` 仅 admin 或该组 owner；`members/add`/`remove` 仅 admin 或 owner。组 owner 不自动成为成员；组 owner 不自动获得资源访问权。
- 连接器：任何启用用户可创建多个；仅 owner/admin 可 detail/reset/revoke；普通用户 list 只返回自己的，admin 返回全部；`online` = 凭据未撤销且 `last_seen_at` 在 60 秒内；`fetch_url` 来自最近心跳；重置凭据使旧凭据立即失效（并保留在线状态直到下一次心跳？重置后旧连接器已无法证明身份，`online` 仅由 credential 活跃 + last_seen 判断，凭据活跃且 last_seen 未超时则仍显示 online，直到超时；E2E 不依赖此细节）；撤销凭据使 `online=false`；管理员不能查看凭据明文；凭据格式 `fsc_` + 32B base64url，只存哈希。
- 心跳：仅连接器凭据；校验 schema 与字段（`fetch_url` 必须 https）；更新 last_seen/fetch_url/software_version/disk_*；204。无审计。
- 项目/文件 patch：`projects/update`：owner/admin 可改 `project_summary`、`tags`、`discoverability`；有效项目级 `manage_grants` 可改 `project_summary`、`tags`，不可改 `discoverability`；其他 → 403/404。`files/update`（T07 A2，`docs/current.md:101,163`）：owner/admin 可改 `summary`、`discoverability`；**仅有效项目级 `manage_grants` 可改 `summary`，不可改 `discoverability`；文件级 `manage_grants` 只能管理该文件授权，不能修改文件摘要（也不出现在可编辑 UI）**。改摘要（或项目标签）需先成功重算 embedding，失败 `503` 且不落库。不可见 → `404`；可见但无权 → `403`。摘要/标签变更后更新项目/文件 embedding 与 `updated_at`。审计 `project.update`/`file.update`。
- 资源 404/403：所有按 ID 访问的资源先做存在性 + 可见性检查；owner/admin 对 hidden 可见。

### 3.9 错误码映射速查

| 场景 | code | HTTP |
| --- | --- | --- |
| 未登录/无 session | `auth.login_required` | 401 |
| 用户名密码错 | `auth.invalid_credentials` | 401 |
| 需改密 | `auth.password_change_required` | 403 |
| token 无效/过期/停用 | `auth.token_invalid` / `auth.token_expired` / `auth.account_disabled` | 401/401/403 |
| 非管理员访问管理端点 | `auth.forbidden` | 403 |
| 资源不可见/不存在 | `resource.not_found` | 404 |
| 可见但无权 | `access.denied` | 403 |
| 字段校验 | `validation.failed` | 422 |
| 版本/schema/算法 | `version.unsupported` | 422 |
| 连接器凭据 | `connector.credential_invalid` | 401 |
| 连接器离线 | `connector.offline` | 409 |
| 同项目处理中 | `connector.conflict` | 409 |
| 空文件列表 | `ingest.empty_files` | 422 |
| 快照/字段非法 | `ingest.invalid_snapshot` | 422 |
| hash 不匹配 | `ingest.hash_mismatch` | 422 |
| 密级变更 | `ingest.classification_change` | 422 |
| L3/L4 或高于项目最高密级 | `ingest.unsupported_classification` | 422 |
| 授权状态/过期 | `grant.invalid_state` / `grant.expired` | 409 |
| ticket | `ticket.invalid` / `ticket.expired` / `ticket.used` | 401/401/409 |
| 依赖不可用 | `service.unavailable` | 503 |
| 内部错误 | `internal.error` | 500 |

## 4. 连接器（T03）约定

- 类型：TypeScript，Node 22 开发/测试，运行时仅用 Node 内置模块（零运行时 npm 依赖）；`src/connector` 下 `package.json`、`tsconfig.json`、`src/`、`test/`（或 `tests/connector`，但 `cd src/connector && npm test` 必须可运行全部连接器测试；可把测试放 `src/connector/test/` 并在 `tests/connector/README.md` 指向）。开发依赖：`typescript`、`@types/node`、`tsx`。
- 配置：`--config <path>` 指向 JSON：
  ```json
  {
    "connector_id": "uuid",
    "credential": "fsc_...",
    "center_url": "https://localhost:8443",
    "ca_cert_file": "/abs/ca.crt",
    "listen_host": "0.0.0.0",
    "listen_port": 9443,
    "tls_cert_file": "/abs/connector.crt",
    "tls_key_file": "/abs/connector.key",
    "public_fetch_url": "https://localhost:9443/v1/files/content",
    "local_api_url": "https://127.0.0.1:9443",
    "storage_dir": "/abs/storage",
    "allowed_origins": ["https://localhost:8443"],
    "software_version": "0.1.0",
    "heartbeat_interval_ms": 15000
  }
  ```
  `local_api_url` 可省略，默认 `https://127.0.0.1:<listen_port>`；`ca_cert_file` 用于校验中心与本地 API 的 TLS（组织 CA）。`center_url` 与 `public_fetch_url` 必须 `https://`。
- 启动入口：`node dist/server.js --config <path>`（或 `feedstock-connector serve --config`）。CLI：`node dist/cli.js ingest --config <path> --request <path|->`；PAT 从环境变量 `FEEDSTOCK_PAT` 读取（也可 `--pat`，文档建议环境变量）。CLI **只提供** `ingest`（以及 `--help`/`--version`）；不提供 fetch/status/远端管理。CLI 走 `local_api_url` 的本机 HTTPS 接入端点，带 `Authorization: Bearer <PAT>` 与 `X-Feedstock-Connector-Token`。
- 单端口 HTTPS（`listen_host:listen_port`）：
  - `POST /v1/projects/ingest`：必须同时带用户 PAT（`Authorization: Bearer`，转发给中心）与连接器凭据（`X-Feedstock-Connector-Token`，须与配置凭据一致，用于本地鉴权；中心也校验）。请求体符合 `ingest-request.json`。**TCP 对端必须是 `127.0.0.1` 或 `::1`**（`::ffff:127.0.0.1` 归一为回环）；不信任 `X-Forwarded-For`/`Forwarded`；否则 `403 access.denied`。同一项目串行：处理中再次提交立即 `409 connector.conflict`（可重试），不同项目并行。
  - `POST /v1/files/content?file_id=<uuid>`：`Authorization: Bearer <ticket>`；可跨设备。先调用中心 `/api/v1/connector/tickets/redeem`（连接器凭据；体 `{schema_version:"1", ticket, file_id}`）；中心不通过则原样映射错误，不返回数据；通过后按返回的 `project_id`/`path`/`content_hash` 定位当前清单与本地 blob，校验本地 blob 的 SHA-256 == `content_hash`，流式返回完整文件，`Content-Type: application/octet-stream`、`Content-Length`、`Content-Disposition: attachment; filename*=UTF-8''<encoded>`、`X-Feedstock-Content-Hash: <hash>`。不支持 Range/多文件/ZIP。本地缺失或 hash 不符 → `503 service.unavailable`（不返回数据）。
  - CORS：仅取数端点；对 `Origin` 在 `allowed_origins` 内的请求返回 `Access-Control-Allow-Origin`、`Access-Control-Expose-Headers: Content-Disposition, X-Feedstock-Content-Hash`；`OPTIONS` 预检返回 204 + `Access-Control-Allow-Methods: POST` + `Access-Control-Allow-Headers: Authorization, Content-Type`；错误响应也带 CORS 头（便于 Web 读错误）。接入端点不开放 CORS。
  - 错误用 `application/problem+json`（结构同 `spec/schemas/problem.json`），`X-Request-Id` 回显/生成。
- 本地存储（`storage_dir`）：
  - `blobs/sha256/<hash>`：内容寻址原文；写入 `tmp/<hash>.<ts>.tmp` → fsync → 校验 hash → rename；已存在则先校验现有 blob，损坏时重写。
  - `manifests/<projectKey>/<snapshot_hash>.json`：不可变快照清单（project、files 含 path/content_hash/summary/classification、snapshot_hash、snapshot_hash_algorithm、schema_version）。
  - `current/<projectKey>.json`：`{"snapshot_hash":"..."}` 原子重置；`projectKey = sha256(project_name)` 十六进制。
  - `pending/<projectKey>.json`：`{"snapshot_hash":"...","phase":"prepared"|"submitted"}`；在提交中心前写 prepared，中心成功后写 submitted，切换 current 后删除。启动恢复：清理 `tmp/`；`pending` 为 submitted 则把 current 切到该 manifest 后删除；prepared 直接删除（中心未确认）。这样“中心提交成功但本地切换前崩溃”可在重启后恢复清单，“提交前崩溃”不产生半成品/额外版本。
  - 不自动清理历史 blob/manifest；不提供删除入口。
- 接入流程（单项目锁内）：
  1. 校验本地请求（结构、空列表 `ingest.empty_files`、L3/L4 `ingest.unsupported_classification`、字段 `validation.failed`、路径/标签上限 10 等；重复 path → validation.failed）。
  2. 读取当前清单（若有）：已有 path 缺省密级沿用旧密级；新 path 缺省 L2；已有 path 密级不同 → `ingest.classification_change`；新 path 密级 > 项目最高密级 → `ingest.unsupported_classification`；L3/L4 → `ingest.unsupported_classification`。
  3. 读取每个 `local_disk_path`（不存在/不可读 → `validation.failed` 带 errors），流式计算 SHA-256，与请求 `content_hash` 不一致 → `ingest.hash_mismatch`；复制/写入 blob（先查已有 blob 且 hash 正确则复用）。
  4. 规范化快照（tags 按 UTF-8 字节排序、files 按 path UTF-8 字节排序、分类解析后）→ JCS → SHA-256；与中心 `snapshot_manifest` 一致。收到中心响应前不切 current。
  5. 提交中心 `POST {center_url}/api/v1/connector/ingest`，头 `Authorization: Bearer <user PAT>`、`X-Feedstock-Connector-Token: <credential>`；成功（created/updated/unchanged）后写 manifest、切 current、返回中心结果。
  6. 错误映射：中心 problem 原样返回（保留 code/status；`request_id` 用连接器自己的，detail 透传）；网络错误/中心不可用 → `503 service.unavailable`（当前快照不变，可重试）；本地校验错误按上表；中心 `ingest.hash_mismatch` 等直接透传。任何失败不得留下 current 指向不完整快照。
- 心跳：启动监听后立即并向中心 `POST /api/v1/connector/heartbeat`（连接器凭据；体符合 `heartbeat.json`：`fetch_url=public_fetch_url`、`software_version`、磁盘容量/占用来自 `statfs`）每 `heartbeat_interval_ms`（默认 15000）一次；失败只记日志并下个周期重试，不影响服务；日志不含凭据/原文。
- 取数核销：连接器不缓存/不签发 ticket；只做本地鉴权（配置凭据与请求头一致）+ 调中心核销 + 本地校验与流式返回。不向中心回传下载结果。
- 跨语言向量：连接器测试必须读取 `spec/fixtures/snapshot-hash-v1.json`，用与运行时相同的规范化实现校验两个向量（含顺序打乱输入）。Go 中心侧由 T05 同样校验。
- 打包：`npm run build` 产出 `dist/`；`npm run package`（或脚本）把 `dist/`、当前 Node 运行时（`process.execPath`）、启动 wrapper、示例配置、README 打成一个可解压目录并 tar.gz（放 `src/connector/dist-package/`，不提交）；文档说明 Linux 验证、Windows/macOS 未验证。不要求单文件可执行。
- 日志：JSON lines 到 stdout；含时间、level、msg、request_id、method、path、status、duration_ms；绝不记录 Authorization/cookie/请求体/文件内容/凭据/ticket 明文。

## 5. Embedding 服务（T02）约定

- Python 3.12 + FastAPI + uvicorn + `fastembed`；默认模型 `BAAI/bge-small-zh-v1.5`（fastembed 实际拉取 `Qdrant/bge-small-zh-v1.5`，512 维，L2 归一化；已实测 `hf-mirror.com` 可用）。`model_id` 返回配置的模型名（默认 `BAAI/bge-small-zh-v1.5`），`model_version` 默认 `bge-small-zh-v1.5-1`（环境变量可覆盖）。环境变量：`EMBEDDING_MODEL`、`EMBEDDING_MODEL_ID`、`EMBEDDING_MODEL_VERSION`、`EMBEDDING_PORT`（默认 8080）、`EMBEDDING_MAX_BATCH`（默认 64）、`EMBEDDING_MAX_TEXT_LEN`（默认 4096）、`EMBEDDING_CACHE_DIR`（默认 `${HF_HOME:-/models}/fastembed`）、`EMBEDDING_BACKEND`（`fastembed` 默认；`deterministic` 仅测试用，固定维度 64 的确定性归一化向量）、`HF_ENDPOINT`。
- 实现 `GET /healthz` 与 `POST /v1/embed`（见第 2 节）；同时提供 `GET /` 或 `/docs` 可不暴露（关闭 docs 或按需，避免信息面）。错误用 problem+json（`validation.failed`、`service.unavailable`、`internal.error`），不记录/回显输入文本。向量 L2 归一化后返回（float 列表）。启动时加载模型；`/healthz` 加载完成前返回 503。
- 测试：pytest（`tests/embedding/`）覆盖请求校验、批量/维度/归一化、错误模型、健康检查、确定性后端；真实模型用例至少覆盖中文相似度排序（如“收入”更接近“收入周报”而非“项目计划”）并做一次真实推理。`src/embedding/Dockerfile`（T02 写；T09 compose 引用）：基于 `python:3.12-slim`，安装依赖并在构建期预下载模型（`HF_ENDPOINT` 可覆盖），`HF_HOME=/models`，非 root 运行；`docker build -f src/embedding/Dockerfile .` 可构建。
- 模型对比与评测：用固定小型中文回归集比较 `BAAI/bge-small-zh-v1.5` 与 `sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2`（fastembed 均支持，384 维）的召回/延迟/体积，结果写入 `docs/embedding-eval.md`；结论默认为 bge-small-zh（MVP 默认），并写明真实业务语料验收未完成。脚本放 `src/embedding/eval/`，可重复运行。
- 日志：不输出文本、原文、凭据；只输出启动/请求元数据（数量、耗时、维度、错误码）。

## 6. Web（T08）约定

- React 18 + TypeScript + Vite SPA；`web/` 下 `package.json`、`vite.config.ts`、`src/`；产物 `web/dist`，由中心同源提供（`base: '/'`）。不引入重型 UI 库；可用简洁手写 CSS。不持久化 token 到 localStorage/sessionStorage（仅 PKCE verifier/state 可放 sessionStorage）；access token 只在内存；refresh 只在 HttpOnly cookie。
- 认证流：`POST /api/v1/auth/login`（credentials include）→ 若 `password_change_required` 进改密页（`POST /api/v1/auth/password`，服务端撤销全部 session/refresh 并清除 cookie；**改密成功后 SPA 用 `username + new_password` 重新 `POST /auth/login` 建立新 session**，失败回 `/login`）→ 生成 PKCE verifier/challenge（S256）与 state，整页跳转 `GET /api/v1/oauth/authorize?...` → 中心 302 到 `/oauth/callback?code=&state=` → SPA 校验 state，`POST /api/v1/oauth/token`（form-urlencoded，credentials include）换 access token（仅内存）→ `POST /api/v1/auth/me`。账号页主动改密走同一“改密 → 重新登录 → PKCE 回应用”流程。启动/401 时用 `grant_type=refresh_token` 刷新；失败回登录页。登出调用 `POST /api/v1/auth/logout`。
- 页面（hash 或 history 路由均可，中心 SPA fallback 支持；用 history 路由 + 服务端 fallback）：
  - `/login`、`/change-password`、`/oauth/callback`。
  - `/discover`：搜索框、模式（hybrid/keyword/semantic）、过滤（连接器、tag、密级、project_name、path、更新时间、access_status）、分页；项目卡片展示全部约定字段、命中文件（摘要、密级、访问状态、matched_by、snippet）、离线标记；操作：申请访问、下载（owner/direct/granted）、查看详情。
  - `/manage`：按连接器 → 项目 → 文件树折叠浏览；项目/文件详情；摘要/标签/discoverability 编辑（按权限显示，服务端仍裁决）；授权/申请/撤销入口；无删除入口。
  - `/todos`：待我审批的待办（owner 的 pending grants：项目/文件摘要、申请人、用途、期限、批准/拒绝）；我发起的待处理申请也可展示。
  - `/grants`：授权列表/过滤；主动授权（owner/manager）与撤销；状态展示。
  - `/pats`：列表、创建（明文只显示一次）、撤销。
  - `/connectors`：列表（普通用户自己的/管理员全部）、创建、重置/撤销凭据（只显示一次）、在线状态、fetch_url、版本、磁盘、last_seen。
  - `/users`（admin）、`/groups`（列表/创建/owner/成员管理）、`/audit`（过滤查询，服务端范围）。
  - 错误/空状态：未登录、无权限、中心不可用、连接器离线、空结果、取数失败。
- 下载：点击下载 → `POST /api/v1/files/fetch-ticket?file_id=` → 得到 `connector_url`、`ticket`、`file_hash` → 浏览器 `fetch(connector_url + '?file_id=' + file_id, {method:'POST', headers:{Authorization:'Bearer '+ticket}})`（中心不代理；连接器需 CORS + TLS；浏览器需信任 CA，自动化测试用 ignoreHTTPSErrors）→ `arrayBuffer` → WebCrypto SHA-256 校验 == `file_hash`（失败提示且不保存）→ 触发浏览器下载（文件名取 `Content-Disposition` 或 path 末段）。若连接器离线/中心不可用/失败显示 problem detail。
- `FileDetail.access_status` 与 `is_admin` 来自契约补充；用它们决定按钮与导航，但服务端仍二次校验。
- 测试：`tests/web/` 使用全局 Playwright（`/opt/dsh-e2e/node_modules`，系统 Chrome `/opt/google/chrome/chrome`，`ignoreHTTPSErrors: true` 或 `--ignore-certificate-errors`；参考 `wsl-browser` skill，WSL 下 HOME 指向可写目录、加 `--no-sandbox --disable-dev-shm-usage`）。提供 `tests/web/run.sh`；读取 `tmp/e2e/e2e-state.json`（E2E 产物）获取账号/项目/连接器信息，自己通过 API 创建额外数据时使用唯一前缀。覆盖关键流程：首次登录改密/密码策略、PKCE 登录/刷新/登出、PAT 创建/撤销、用户/组管理、连接器管理、发现（关键词/语义/过滤/hidden 不出现/分页）、管理（树/编辑权限边界）、申请-审批-下载（含 hash 校验、越权拒绝提示）、审计范围、错误/空状态。Chrome 自动化为主。
- 文档：`docs/web.md` 简要说明页面与运行方式。不要改中心/连接器实现；发现后端问题记录并通知 lead。

## 7. 平台与 E2E（T09）约定

- `docker/compose.yaml`：服务 `db`（`pgvector/pgvector:pg16`，named volume，不发布端口，healthcheck `pg_isready`）、`embedding`（构建 `docker/embedding.Dockerfile`，不发布端口，healthcheck 用 python 调 `/healthz`）、`center`（构建 `docker/center.Dockerfile`，发布 `${CENTER_PORT:-8443}:8443`，依赖 db/embedding healthy，健康检查用中心二进制 `health` 子命令，挂载 `tmp/certs:/certs:ro`、named volume `/data`）。`center` 入口脚本先 `feedstock-center migrate` 再 `serve`。构建上下文为仓库根。Compose 变量经 `--env-file tmp/compose.env`（脚本生成）注入：`JWT_SECRET`、`ADMIN_INITIAL_PASSWORD`（可选；未设由中心生成写入 `/data/admin-initial-password`）、`WEB_ORIGIN=https://localhost:8443`、`DATABASE_URL`、`EMBEDDING_URL`、`GOPROXY` 等。数据库/embedding 不对外暴露，数据卷/数据丢失风险写入部署文档。
- `docker/center.Dockerfile`：多阶段（node:20-slim 构建 web；Go 1.23.6 构建中心，从 `golang.google.cn` 下载或可配置；运行阶段 node:20-slim，非 root，含 `web/dist` 与二进制）；`docker/embedding.Dockerfile` 由 T02 提供，T09 在 compose 中引用。注意网络镜像/代理参数可覆盖。
- `scripts/gen-certs.sh`：用 openssl 生成 `tmp/certs/{ca.crt,ca.key,center.crt,center.key,connector.crt,connector.key}`；CA 365 天；center SAN `DNS:localhost,IP:127.0.0.1`；connector SAN 增加本机非回环 IP（用于跨设备/非回环负向测试）与 `DNS:localhost,IP:127.0.0.1`；幂等（已有则复用，`--force` 重建）。
- `scripts/dev-up.sh`：准备 env/certs → `docker compose -f docker/compose.yaml --env-file tmp/compose.env up -d --build` → 等 center 健康 → 输出地址、admin 初始密码来源（文件路径或 env）与下一步提示；不打印密码到日志（可打印文件路径）。`scripts/dev-down.sh` 停止（保留数据卷；`--volumes` 清理）。
- 后端 E2E：`scripts/e2e-backend.py`（或 `tests/e2e/backend.py`，由 `scripts/e2e-backend.sh` 调用；Python 3 标准库 + `ssl` 信任 `tmp/certs/ca.crt`）。前置：栈已起（脚本可先调 dev-up，或 `scripts/e2e.sh` 编排）。流程必须覆盖：
  1. 读取/设置 admin 初始密码，登录、强制改密、重新登录；重设/改密后旧 session 失效；密码策略拒绝弱密码。
  2. admin 创建用户（owner/alice、normal/bob、group_owner/charlie、disabled/dave）；首次登录改密；组 `运营组`（owner charlie）与成员 bob；PAT 创建（明文只显示一次、列表不含明文、撤销后失效）；连接器为 alice/bob 创建（凭据只显示一次），admin 可查看全部，普通用户只能看自己的；管理员重置/撤销凭据行为。
  3. 启动本机连接器（T03 构建产物或 `node src/connector/dist/server.js`，配置放 `tmp/e2e/connector.json`，存储 `tmp/e2e/storage`，证书 `tmp/certs`，端口 9443，`public_fetch_url=https://localhost:9443/v1/files/content`，`allowed_origins=["https://localhost:8443"]`）；等中心显示 online。
  4. 准备项目 `运营周会`（alice）：`收入/周报.md`（L2，摘要含“收入周报/回款”）、`项目/计划.md`（L1，摘要“项目计划/里程碑/人员安排”）、`人员/名单.md`（L1，可选）；用 CLI（或本机 HTTPS API）接入；校验 created；重复提交 unchanged；修改内容 updated 且版本保留；再接入可验证移除文件隐藏/恢复；负向：空列表、L3/L4、hash 不匹配、密级变更、高于项目最高密级（L1 项目加 L2 文件）、非回环来源接入（连主机 IP + 伪造 X-Forwarded-For）、缺 PAT/缺连接器凭据、错误连接器凭据、并发同项目冲突、中心不可用重试（可停 center 或指向错误地址，至少本地模拟）。上一版快照与授权保持不变。
  5. 第二个项目 `研发知识库`（alice 或 bob 的连接器，用于过滤/分页/权限对比）；可选 hidden/restricted 变体通过 patch 设置。
  6. 检索：无 q（按更新时间）；keyword `收入`；semantic `回款`/`周会`；hybrid；过滤组合（connector_id、tag、classification、project_name、path、updated_from/to、access_status）；分页；结果字段完整（source id=connector_id、locator=path、content_hash、updated_at、connector_online、classification/discoverability/access_status）；bob 对 L2 文件 access_status=requestable、L1=direct，且 hidden 项目不出现；审计 `search.execute`。
  7. 授权：bob 申请 L2 `收入/周报.md` fetch_raw（`grant.request` pending）；alice 在待办看到并批准（`grant.approve`）；bob 检索 access_status=granted；bob 下载 L1 直接成功；bob 取 L2：`fetch-ticket` → 直连连接器（POST，Authorization: Bearer ticket）→ 校验字节与 hash；ticket 重放 → `ticket.used`；过期（可用中心 `CLOCK_OFFSET` 重启或等待 5 分钟，不等待则使用时钟偏移）→ `ticket.expired`；撤销授权后旧 ticket/新 ticket 失败；hidden 资源不可见且 ticket 拒绝；组授权动态（给组 `view`/`fetch_raw`，加 bob 生效、移出失效）；`restricted` 项目 view 授权开放可见性；批量同密级校验；管理权：owner 授予 bob `manage_grants`（L2 需 owner 批准）、bob 可管理普通授权但不能转授管理权（403）、admin 不能给自己授权/审批自己为受益人的申请、管理员不能读 L2 原文、强制撤销管理权；`fetch_raw` 对 L1 拒绝。
  8. 越权与审计：bob 直接对未授权 L2 取 ticket → 403 access.denied 且审计有 deny；bob 访问 hidden 项目 → 404 且审计 deny；bob 访问他人项目不可见资源 → 404；普通用户调用管理端点 → 403；审计查询范围：bob 只看到自己的，alice 看到自己资源相关与自己的操作，admin 全部；审计字段完整、无敏感信息；无审计更新/删除接口。
  9. 连接器离线：停连接器，用中心时钟偏移（`FEEDSTOCK_CLOCK_OFFSET=2m` 重启 center）或等待 >60s，确认连接器 offline、`fetch-ticket` 返回 409 connector.offline、恢复后重新 online。重启后数据仍在。
  10. 账户安全：停用 bob → 其现有 PAT/session/access token 立即失效、已发 ticket 核销失败；重新启用后授权（未过期）恢复；管理员重置用户密码后旧密码失效且强制改密；admin 保护（不能被停用、不能给自己授权）。
  11. 日志检查：扫描 `docker compose logs` 与连接器日志，确认不含 PAT 明文、连接器凭据明文、密码（admin 初始/用户初始/新密码）、ticket 明文、原文内容样本；扫描输出只打印命中数量/类别，不打印秘密本身。
  12. 写出 `tmp/e2e/e2e-state.json`（Web 测试用）：`base_url`、`ca_cert`、admin、users、groups、connectors、projects、connector_config、storage_dir，以及 Web 需要的项目/文件 ID 与已知凭据。不要把密码/凭据打印到 stdout 日志（写入文件即可）。
- `scripts/e2e.sh`：一键 `dev-up` → 后端 E2E → Web Playwright（`tests/web/run.sh`）→ 日志检查 → 汇总输出；任一步失败非零退出。`scripts/e2e-backend.sh` 可单独跑后端。
- 敏感日志检查、连接器打包验证（`scripts/package-connector.sh` 产出 tar.gz 并用解压后的包执行一次 CLI/启动检查）、部署/验收文档：`docs/deployment.md`（含前置、干净部署、证书与信任、Compose 命令、初始密码交付、连接器安装与配置、验收脚本、数据丢失风险、不做备份/恢复、镜像源/代理说明、Windows/macOS 未验证）。README 命令区由 lead/T10 汇总，T09 可先写 `docs/deployment.md` 并在 Comments 给出建议条目。
- 平台不要修业务实现；发现缺陷记录到 ticket Comments 并通知 lead。

## 8. 验收与测试命令（目标）

- `scripts/contract-check.sh`：OpenAPI/JSON Schema 校验、生成物无漂移、跨语言快照向量。
- `go test ./...`（根模块；center 集成测试需 `TEST_DATABASE_URL`，用 `scripts/test-db.sh` 起临时 pgvector 容器，默认 `postgres://feedstock:feedstock@127.0.0.1:55432/feedstock_test?sslmode=disable`）。
- `cd src/connector && npm test`。
- `cd src/embedding && uv run pytest`（或 `pytest`；用 `uv` 管理依赖，提交 `uv.lock` 或 pinned requirements）。
- `cd web && npm run build`；`tests/web/run.sh`。
- `scripts/e2e.sh`（全量验收：Compose + 后端闭环 + Web + 日志检查）。
- 全量验收记录：`docs/acceptance-record.md`（结论、版本/提交、环境、夹具、运行范围、脱敏证据、未完成项：真实业务语料/Windows/macOS）。

## 9. 验收重点清单（对照 `docs/design/acceptance.md` 4.1）

- 契约测试全绿、生成物无漂移、快照向量在 Go/TS 一致。
- 成功 HTTP 检索（含溯源字段）、成功取数（ticket 签发/核销/流式返回/审计；无下载回执）。
- 至少一条越权请求被拒绝并留审计（L2 未授权取 ticket、hidden 访问、管理端点）。
- 账户管理：建号/停号、首次改密、管理员重置、密码策略、登录日志、PKCE、JWT/refresh/PAT 生命周期、停用即时失效、admin 保护。
- 组动态、并集、离组失效；L1/L2 与 public/restricted/hidden 矩阵；默认拒绝。
- 项目/文件身份、版本、改名=新文件、移除/恢复、密级固定、discoverability、摘要/标签修改边界。
- 接入：来源、凭据组合、串行/幂等/冲突、空列表、密级继承/变更拒绝、L3/L4、原子切换、失败回滚、所有权/管理权重接。
- 连接器：凭据边界、管理员查看/重置/撤销、心跳/离线、单端口、离线取数失败；CLI 仅本机接入；原子写。
- 检索：AND 过滤、混合检索、排序、分页、卡片字段、访问状态、hidden 不泄露。
- 授权：申请/主动、状态机、7/90 天、撤销、组动态、批量同密级、管理权、不能转授。
- 取数：ticket 绑定/一次性/过期/并发/二次检查/流式/无 Range/ZIP/无回执。
- 审计：事件覆盖、取数仅 ticket 操作、查询范围、字段完整、无敏感信息、不可删除。
- 主链路闭环 + 负向分支 + 离线场景。
- Web 独立验收（Chrome 自动化）：登录/会话、PAT、用户与组、连接器、发现、管理、授权审批、审计、下载、错误/空状态。
