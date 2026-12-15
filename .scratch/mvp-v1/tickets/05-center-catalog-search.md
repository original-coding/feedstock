# T05 中心目录、接入处理、嵌入索引与检索

> Status: done
> Blocked by: 04
> Branch: `t05-center-catalog`（worktree `.worktrees/05-center-catalog`，从**集成分支当前 tip**（已含 T04）创建）
> 写入范围：`src/core/canonical/`、`src/core/catalog/`、`src/core/ingest/`、`src/core/search/`（如需可小幅扩展 `src/core/embedclient/`）、`src/surfaces/http/catalog_routes.go`、`ingest_routes.go` 及同包新文件（如 `catalog_handlers.go`、`ingest_handlers.go`、`search_handlers.go`）、`tests/center/` 下新增测试文件（不改 T04 harness）、`docs/` 中目录/检索/接入实现说明（可选，简短）。**不要修改** `src/core/{app,store,model,apperr,audit,auth,users,groups,connectors,policy}/`、T04 的 HTTP 基础文件、T06 的 grants/tickets 文件、`src/cmd/center/main.go`（除非 T04 注释允许；本 ticket 不需要）。

## 背景与指针

- 必读：`notes/implementation.md` 第 0、2、3.1、3.2、3.3、3.4、3.7、3.9 节；`docs/current.md` 第 4、5、7 节；`spec/openapi/center-v1.yaml`（`/projects/detail`、`/projects/update`、`/files/update`、`/search`、`/connector/ingest` 及相关 schema）；`spec/canonicalization.md`、`spec/fixtures/snapshot-hash-v1.json`、`spec/errors.md`；`docs/adr/0002`、`0006`；`docs/design/systems/center.md` 2.2/2.3/3.4。
- 先读 T04 合并后的代码与 `src/core/policy/README.md`、`tests/center/harness_test.go`、`tests/center/run.sh`。可见性/访问状态必须复用 `src/core/policy`；审计写 `src/core/audit`；错误用 `src/core/apperr`；嵌入用 `src/core/embedclient`（Deps.Embedder）；响应辅助用 T04 HTTP 辅助。

## 交付物

1. `src/core/canonical`：快照规范化与 hash（JCS/UTF-8/键排序/字符串转义与 RFC 8785 一致；tags 与 files 按 UTF-8 字节序排序；不 trim/不改大小写/不去重）；`CanonicalSnapshotHash(project, files) (canonicalJSON []byte, hash string, err error)`（或等价 API）；`canonical_test.go` 读取 `spec/fixtures/snapshot-hash-v1.json` 校验两个向量（这是 Go 侧跨语言向量入口：`go test ./src/core/canonical/`）。
2. `src/core/ingest`：
   - 快照校验（JSON 解码在 HTTP 层或此处；注意校验顺序与错误码按 notes 3.4；L3/L4 与高于项目最高密级 → `ingest.unsupported_classification`；空列表 → `ingest.empty_files`；字段约束 → `ingest.invalid_snapshot` 带 `errors`；版本/算法 → `version.unsupported`；hash → `ingest.hash_mismatch`；密级变更 → `ingest.classification_change`）。
   - 权限（owner/admin/项目级 manage_grants 且非 hidden；新项目任意启用用户）、advisory lock 并发冲突、幂等 unchanged、分类/移除/恢复/版本、嵌入（项目摘要 + 本次快照文件摘要，批量；失败回滚 503）、事务原子写（项目、files、file_versions、embeddings、审计 allow）、审计 deny 在失败时可靠写入。
   - 处理接口（`UpdateProjectSummary`、`UpdateFileSummary` 需要的嵌入与事务？可放 `src/core/catalog`；ingest 只做快照）。
3. `src/core/catalog`：
   - 项目详情（可见性、文件列表含 `access_status`、owner/admin 含 hidden 文件、移除文件不返回、审计 `project.view` + 每可见文件 `file.view`；不可见但存在 → 404 + `project.view` deny 审计；不存在 → 404）。
   - 项目/文件 patch（`projects/update`、`files/update`）：权限边界（owner/admin vs manage_grants 不能改 discoverability）、摘要变更重嵌入（失败 503 不落库）、标签校验（≤128、每项 ≤64、非空、保留重复）、discoverability 变更、`updated_at`、审计 `project.update`/`file.update`（成功 allow、失败 deny；不可见 404、可见无权 403）。返回 `ProjectDetail`/`FileDetail`。
4. `src/core/search`：
   - 按 notes 3.3 实现全部：无 q 排序分页；keyword/semantic/hybrid；嵌入查询（同模型过滤、阈值 `Config.SemanticMinScore`）；相关度与排序；`matched_files`/`snippet`/`matched_by`；AND 过滤（connector_id、tag、classification、project_name、path、updated_from/to、access_status）；分页；`access_summary`；可见性（hidden 不泄露、无可见文件项目对非 owner/admin 不返回）；owner/admin 含 hidden；embedding 不可用 → 503；参数校验 → 422。
   - 审计 `search.execute` allow（不记录 q）。
   - 返回 `SearchPage`（schema_version "1"）。
5. HTTP 路由与 handler（填入 T04 的 `catalog_routes.go`/`ingest_routes.go` 或新增同包文件）：
   - `POST /api/v1/projects/detail?project_id=`、`POST /api/v1/projects/update?project_id=`、`POST /api/v1/files/update?file_id=`、`POST /api/v1/search`、`POST /api/v1/connector/ingest`。
   - 用户端点需用户认证（JWT/PAT）；`/connector/ingest` 需连接器凭据 + 用户 PAT（两者都验证；连接器凭据确定 connector_id）；错误 problem+json；request_id；body 上限/严格解码；`/connector/ingest` 对额外字段按 `additionalProperties:false` 拒绝。
6. 测试（新增 `tests/center/` 文件，复用 T04 harness；真实 PG + fake Embedder；用 SQL helper 或 T06 合并后的端点都行，但**不能依赖 T06 的 grants/tickets 端点**——用 SQL 种子授权）：
   - canonical 向量测试（Go）。
   - ingest：创建/更新/unchanged、版本、移除/恢复、权限（owner/admin/manager/普通/跨连接器/不同 owner）、空列表、L3/L4、密级变更、高于项目最高密级、hash 不匹配、错误 schema_version/算法、字段校验、并发冲突、嵌入失败回滚（上一版项目/文件/授权不变）、审计 allow/deny。
   - catalog：详情可见性（hidden/restricted/public、owner/admin/普通/授权）、access_status、patch 权限矩阵与嵌入更新/失败、审计。
   - search：无 q/keword/semantic/hybrid（fake 向量可控）；过滤组合；分页；排序；matched_by/snippet；access_summary；hidden 不出现；无可见文件项目不返回（owner/admin 例外）；非法参数；embedding 不可用 503；审计。
   - 用 `tests/center/run.sh`（可指定端口/DB，避免与 T06 并行测试冲突）跑 `go test ./...` 与 `go test ./src/core/canonical/`；`gofmt`/`go vet`。
7. Comments 记录：分支/提交、测试结果、与 notes/契约的偏差、遗留；若需 `policy` 新辅助函数，说明如何在不改 T04 文件的前提下解决，或通知 lead。

## 验收

- `go test ./src/core/canonical/` 两个向量通过；`go test ./...`（含新集成测试）全绿；`go vet ./...`。
- 所有本 ticket 端点经真实 HTTP 走通，可见性/访问状态/审计符合 notes；越权与 hidden 不泄露；错误码/状态码符合契约。
- 不依赖/不实现 T06 端点；不改其他 ticket 写入范围。
- 完成后尽快合并，供 T06 变基/合并与集成使用。

## 完成后

- 更新 ticket `Status: done`，Comments 写清分支/提交/测试结果/遗留。

## Comments

### 交付状态

- 分支：`t05-center-catalog`（worktree `.worktrees/05-center-catalog`，基于集成分支 `75e90ac`（已含 T04））。
- 实现提交：`fe61b28`（`feat(center): 实现 T05 目录、接入、嵌入索引与检索`）；本 ticket 状态/Comments 更新在其后单独提交。
- 写入范围：新增 `src/core/{canonical,catalog,ingest,search}/`、`src/core/embedclient/{batched.go,batched_test.go}`（小幅扩展，允许范围）、`src/surfaces/http/{catalog_handlers,ingest_handlers,search_handlers}.go`、填充 `catalog_routes.go`/`ingest_routes.go`、新增 `tests/center/{ingest_helpers,ingest,catalog,search,search_modes,search_validation}_test.go`、`docs/catalog-search.md`。
- 未修改 T04 的 `policy`/`audit`/`apperr`/`auth`/`users`/`groups`/`connectors`/`server` 等基础文件、`go.mod`/`go.sum`、迁移、`src/cmd/center/main.go`、`tests/center/harness_test.go` 与其他 ticket 文件；未实现 T06 grants/tickets 端点；未提交 `tmp/`、`node_modules`、二进制或测试库数据。策略包已够用，未新增 policy 辅助函数；未新增运行时依赖/表（复用 `project_embeddings`/`file_embeddings`/`file_versions`）。

### 测试命令与结果（全部通过）

- `PG_PORT=55433 bash tests/center/run.sh -count=1 ./...`：**全绿**（~28s；临时 pgvector 容器，结束自动清理）。
  - `tests/center`：45 个测试全部通过（T04 原有 26 个 + T05 新增 19 个），含新集成测试覆盖：
    - `ingest_test.go`（8）：创建/更新/幂等 unchanged/版本/移除恢复；L1 项目最高密级与密级变更/高于最高密级/历史移除文件密级；权限矩阵（owner/admin/项目管理者/文件管理者/普通/跨连接器/hidden/幂等仍鉴权）；校验顺序与错误码（畸形/未知字段/缺字段/版本算法/空列表/L3·L4·未知/字段/重复路径/hash 格式/hash 不匹配/分类优先/字段优先）；嵌入批量 64+7 与失败回滚（项目/文件/版本/授权/向量不变、新项目不创建、错误映射 503）；advisory lock 409 与释放后可建；同快照并发（一个 created，其余 unchanged/conflict，无重复版本/向量，重试 unchanged）；认证组合（缺/错连接器凭据、缺/坏用户凭据、停用用户、其他用户凭据+连接器、X-Request-Id、审计 allow/deny）。
    - `catalog_test.go`（5）：项目详情可见性/access_status 矩阵（public/restricted/hidden/移除/无可见文件/owner/admin/文件级 view/有效 fetch_raw/pending/hidden 文件授权不泄露）、审计 project.view+file.view 与 deny；连接器在线/离线（61s/60s 边界/凭据撤销）；项目 patch 权限矩阵与重嵌入/失败回滚/无变化/标签排序/审计；文件 patch 权限矩阵（owner/admin/项目管理者/文件管理者/普通/隐藏/已移除/不存在）与重嵌入/失败/审计；项目与文件 patch 校验（未知字段/null/类型/空摘要/超长/标签/枚举/NUL）。
    - `search_test.go`（1）：无 q 排序（updated_at 倒序、project_id 升序）、分页（含越界空页）、全部 AND 过滤（connector_id/tag 计数/classification/project_name/path/updated_from·to 闭区间/access_status 及组合）、可见性（hidden/restricted/无可见文件/已清空/owner-admin 例外）、access_summary、连接器离线。
    - `search_modes_test.go`（4）：keyword（token AND、大小写、顺序无关、仅文件/仅项目命中、多命中排序、snippet 200 rune+…、过滤组合、access_status 按 matched_files、空白 q、不调用 embedding）；semantic/hybrid（固定向量、阈值、模型/版本/维度隔离、相关度排序、matched_by both/keyword/semantic、matched_files 排序、access_summary 回退、阈值 0.5 的 `>=` 边界、embedding 不可用 503 与 keyword 不降级）；接入→patch 重嵌入→检索端到端；search 审计（模式/ok、不记录 q、request_id、deny、审计范围）。
    - `search_validation_test.go`（2）：全部查询参数非法值与合法边界（含按码点计长、超大 page 防溢出）、空结果 `items:[]`。
  - `src/core/canonical`：9 个测试通过（含 `spec/fixtures/snapshot-hash-v1.json` 两向量、乱序、UTF-8 字节序 tags、UTF-16 键序、字符串转义、空集合、非法 UTF-8）；`go test ./src/core/canonical/ -count=1` 单独通过。
  - `src/core/embedclient`：7 个测试通过（新增 `EmbedBatched` 分批 64/3、空输入、错误包装、元数据不一致、维度/非有限值校验）。
  - `src/core/auth`/`apperr`/`policy` 原有测试通过。
- `go vet ./...` 无输出；`gofmt -l src tests` 无输出；`go build ./...` 通过。
- `bash scripts/contract-check.sh`：**全部通过**（Python 契约测试、SDK 生成物无漂移/TS 类型检查/Go 编译、`go test ./src/core/canonical/` 跨语言向量、连接器 97 tests 全过）。注意：该脚本会在仓库根生成 `tmp/sdk-gen/`，会干扰后续 `go test ./...`；本次已删除（`tmp/` 已 gitignore）。**集成/测试时建议先跑 Go 测试再跑契约检查，或跑完删掉 `tmp/sdk-gen`。**

### 实现要点与取舍（与 notes/契约的偏差解释）

1. **详情可见性**：`/projects/detail` 对非 owner/admin 同样要求 `CanSeeProject && 至少一个 CanSeeFile`（按 notes 3.1“检索/管理页可见”与 T04 注释）；项目可见但无可见文件 → `404` + `project.view` deny（reason `no_visible_files`）；owner/admin 例外（全 hidden/已清空仍 200，返回 hidden 文件或空 `files`）。不存在不写审计；不可见但存在写 deny（`hidden`/`not_visible`/`no_visible_files`）。
2. **`access_summary` 与 `access_status` 过滤的“考虑中的文件集合”**：`access_summary` 按 notes 3.2——有 q 且 `matched_files` 非空用 `matched_files`，否则回退到可见 present 文件；`access_status` 过滤按 notes 3.3 括号内字面规则——有 q 时只看 `matched_files`（即使为空），无 q 时看可见文件。故“仅项目摘要命中”的项目不带 `access_status` 过滤时返回且 summary 用可见文件，带 `access_status` 过滤时会被排除。`classification`/`path` 过滤始终基于可见 present 文件。
3. **`file_versions` 语义**：新文件、`content_hash` 变化或 `summary` 变化时追加一行；仅移除后原样恢复（内容/摘要不变）不追加；移除不更新 `updated_at`，恢复更新为本次时间；patch 不写 `file_versions`。
4. **标签**：ingest 与 patch 均按 UTF-8 字节序排序后保存、保留重复；patch 排序后与现有比较，仅顺序变化不视为有效变更；详情/检索按存储顺序返回。
5. **`updated_at`**：项目 patch 仅在有效变化（summary/tags/discoverability）时更新；无实际变化返回 200 并写 allow 审计；文件 patch 仅更新文件 `updated_at`，不改项目 `updated_at`。摘要实际变化才重嵌入；失败 503 且不落库。
6. **嵌入**：新增 `embedclient.EmbedBatched`（≥64 分批、模型元数据/向量数/维度/有限值校验，任何失败统一包装 `ErrEmbeddingUnavailable` → 503；错误不含文本/向量）；向量以 pgvector 文本字面量 `$n::vector` 写入（未新增依赖）。写入时对活动项目/文件“删旧模型行 + 插当前模型一条”，移除文件保留旧向量；检索只比较与查询向量相同 `model_id+model_version` 且维度一致的向量（其他行忽略）。ingest 嵌入文本顺序为“项目摘要 + 按 path 排序的快照文件摘要”。
7. **审计**：ingest allow 与业务写入同事务（失败回滚）；deny 在回滚/失败后 `WriteBestEffort`（reason=错误码：`ingest.invalid_snapshot`/`version.unsupported`/`ingest.empty_files`/`ingest.unsupported_classification`/`ingest.classification_change`/`ingest.hash_mismatch`/`access.denied`/`connector.conflict`/`service.unavailable`/`internal.error`）；resource 为 project（存在填 UUID，否则 `resource_id`=提交的项目名，去 NUL、≤200 码点；decode 失败仅 `connector_id`）。用户/连接器认证失败在进入接入处理前，未写 `ingest.submit`（actor 无法确定）；正文解码失败（用户已认证）写 deny。`project.update`/`file.update` 解码/类型错误由 handler 写 deny（`validation.failed`），取值校验失败与权限/不存在/嵌入失败由 service 写 deny；allow 在事务内（无变化时尽力写）。detail 成功写 `project.view` + 每个可见文件 `file.view` allow；不存在的项目不写。`search.execute` 成功 allow（reason=mode 或 `ok`，resource `{type:"catalog"}`，不记 q），嵌入/DB 失败写 deny。
8. **NUL 与存储约束**：snapshot schema 未限制 `summary` 的 NUL，但 PostgreSQL text 不接受 NUL；中心对 ingest/patch 的 summary 显式拒绝 NUL（`ingest.invalid_snapshot`/`validation.failed`），避免写入阶段 500（已在 `docs/catalog-search.md` 说明）。
9. **校验细节**：缺少顶层必填（含 `files`/`project`/`snapshot_hash`）按结构非法 `ingest.invalid_snapshot`；`files: []` 才是 `ingest.empty_files`；缺失 `classification` 按字段必填（`ingest.invalid_snapshot`），显式出现非 L1/L2（含空串/未知/L3/L4）按 `ingest.unsupported_classification`。重复 path 按 `ingest.invalid_snapshot`（`files[i].path`）拒绝（schema 未列，但会破坏文件身份）。`snapshot_hash` 格式错误在字段约束阶段报 `ingest.invalid_snapshot`，格式合法但不匹配才报 `ingest.hash_mismatch`。
10. **检索参数**：长度（q≤2048、project_name≤200、path≤4096、tag≤64、summary≤4096、项目名≤200）按 Unicode 码点计（与连接器/JSON Schema 一致）；`q` 原始值≤2048 码点（trim 后为空视为无 q）；`project_name`/`path`/`tag` 空值拒绝；`tag` 重复参数按值计数；`updated_from > updated_to` → 422；`page_size` 默认 20、上限 200；超大合法 `page` 返回空页（已避免 `(page-1)*page_size` 溢出），超 int 范围 → 422。`search_mode` 即使无 q 也校验枚举。
11. **检索实现**：MVP 数据规模下在 Go 内加载可见项目/文件与同模型向量计算余弦（不使用 SQL `<=>` 下推，避免 NaN/维度/模型隔离复杂度）；排序/分页/过滤均在应用层完成，语义与契约一致；真实 embedding 质量验收仍按 T02/验收文档单独进行。
12. **`project.update`/`file.update` 校验失败也写 deny 审计**（含不存在目标的 404 `resource.not_found`）；详情不存在不写审计（按 notes 3.7）。
13. **`ProjectDetail`/`FileDetail` 响应字段严格匹配 schema**：无额外字段；`files`/`items`/`matched_files` 空时序列化为 `[]`；`matched_files` 在无 q 时为空且不返回 `matched_by`/`snippet`。

### 给集成/T06/T08/T09 的注意点

- 测试并行：使用独立端口（本 ticket 用 `PG_PORT=55433`）；`tests/center/run.sh` 每次清库。`harness_test.go` 未改，T06 可继续复用其 seed（`SeedGrant` 等）；T05 测试全部用 SQL seed 授权，不依赖 T06 端点。
- T06：可见性/权限继续走 `policy`；本 ticket 未改 policy。若 T06 的 grants 写入需与 `current_snapshot_hash` 交互，注意 patch 摘要不会改变 `current_snapshot_hash`（同一旧快照重复接入仍幂等 unchanged，不覆盖 patch 结果）。
- T08：项目详情对非 owner/admin 需要至少一个可见文件，无可见文件返回 404；`access_summary` 与带 `access_status` 过滤的语义见上文第 2 点；检索卡片不含项目级 `discoverability`（schema 无该字段）；无 q 时 `matched_files=[]` 且无 `matched_by`/`snippet`，文件浏览走详情。
- T09 E2E：`/connector/ingest` 需同时带 `X-Feedstock-Connector-Token` 与用户 Bearer（PAT/JWT）；`connector_id` 由连接器凭据确定；`file_versions` 无查询 API（版本保留通过数据库/行为验证）；移除文件在详情/检索均不出现（owner/admin 详情也不列出），重新出现恢复同一 `file_id`；owner/admin 例外；嵌入真实服务需与 `SEMANTIC_MIN_SCORE` 配合。`scripts/contract-check.sh` 的 `tmp/sdk-gen` 注意事项见上。
- 任何后续修改 `src/core/embedclient` 时保留 `EmbedBatched` 的 ≤64 分批与错误包装语义（503 映射依赖 `errors.Is(err, app.ErrEmbeddingUnavailable)`）。

### 遗留/可接受风险

- 检索为内存过滤/排序/余弦计算（MVP 规模）；大语料性能与中文分词/索引下推留待 ADR-0002 后续评估；语义真实质量不在本 ticket 范围。
- 无检索结果缓存；无 `file_versions`/版本列表接口；无 patch 历史。
- 真实 embedding 服务的维度/模型与 `fake-model` 测试数据不互通（测试用 fake；E2E 用真实服务时由真实服务写入/查询）。
- T03 连接器本地对 summary 的 NUL 未拒绝（仅中心拒绝）；正常连接器输入不含 NUL。
