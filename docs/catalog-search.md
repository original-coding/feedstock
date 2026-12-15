# 中心目录、接入、嵌入索引与检索（T05 实现说明）

本文说明 `src/core/{canonical,ingest,catalog,search}` 与 `src/surfaces/http/{catalog,ingest}_routes.go`、`*_handlers.go` 的实现边界、与契约的对应关系及实现期取舍。业务规则以上游 `docs/current.md` 为准，实现约定见 `.scratch/mvp-v1/notes/implementation.md` 第 3.1–3.4、3.7、3.9 节，接口以 `spec/openapi/center-v1.yaml` 与 `spec/schemas/*.json` 为准。

## 1. 端点

| 端点 | 认证 | core 实现 |
| --- | --- | --- |
| `POST /api/v1/projects/detail?project_id=` | 用户 JWT/PAT/session | `catalog.Service.ProjectDetail` |
| `POST /api/v1/projects/update?project_id=` | 用户 | `catalog.Service.UpdateProject` |
| `POST /api/v1/files/update?file_id=` | 用户 | `catalog.Service.UpdateFile` |
| `POST /api/v1/search` | 用户 | `search.Service.Search` |
| `POST /api/v1/connector/ingest` | 连接器凭据 + 用户 JWT/PAT | `ingest.Service.Ingest` |

错误统一为 `application/problem+json`（`apperr`/`s.writeError`）；审计用 `audit.Writer`（`Deps.Audit`/`s.writeAudit`）；可见性、访问状态、更新权限全部调用 `src/core/policy`；嵌入通过 `app.Embedder`（`embedclient.EmbedBatched`，每批 ≤64，失败映射 503 `service.unavailable`）。未实现 T06 的 grants/tickets 端点。

## 2. 快照规范化与 hash（`src/core/canonical`）

- `CanonicalSnapshotHash(project, files) (canonicalJSON, hash, err)`：tags 按 UTF-8 字节序排序（保留重复），files 按 path 的 UTF-8 字节序排序；文本不 trim、不改大小写、不归一化。
- JCS 序列化：对象键按 UTF-16 code unit 排序；字符串按 ECMAScript `JSON.stringify` 语义最少转义（非 ASCII 原样 UTF-8，不转义 `<`、`>`、`&`、U+2028/U+2029）；无空白；SHA-256 小写十六进制。
- `go test ./src/core/canonical/` 读取 `spec/fixtures/snapshot-hash-v1.json` 两个固定向量（跨语言门禁）；同一 fixture 也由连接器与 Python 契约测试校验。
- 输入非法 UTF-8 返回错误；快照结构不含数字，`MarshalJCS` 不支持数字。

## 3. 接入（`src/core/ingest`）

校验顺序与错误码严格按 notes 3.4：

1. 严格 JSON 解码（未知字段/类型错误/畸形/空 body/超限）与顶层必填缺失（含缺 `schema_version`）→ `422 ingest.invalid_snapshot`（`errors` 字段定位）。
2. `schema_version != "1"` 或 `snapshot_hash_algorithm != "sha256-jcs-v1"` → `422 version.unsupported`。
3. `files` 为空数组 → `422 ingest.empty_files`（缺 `files` 字段按结构非法处理）。
4. 文件 `classification` 出现 L1/L2 之外的值（L3/L4/未知/空串）→ `422 ingest.unsupported_classification`（先于字段约束）。
5. 字段约束（项目名、摘要 1..4096 码点且不含 NUL、tags ≤128/每项 ≤64、路径规则、重复 path、hash 格式、`files[i].classification` 必填等）→ `422 ingest.invalid_snapshot`，路径形如 `project.name`、`files[0].path`。
6. 重算快照 hash 不一致 → `422 ingest.hash_mismatch`。
7. 权限：新项目任意启用用户可建；已有项目要求 owner、admin，或有效项目级 `manage_grants` 且项目非 hidden（`policy.CanManageProjectGrants`）；否则 `403 access.denied`。管理员/管理者代为接入不改变 owner。
8. 同 `(connector_id, project_name)` 在事务内 `pg_try_advisory_xact_lock`；占用中立即 `409 connector.conflict`。锁键由 `ingest.AdvisoryLockKey` 导出（测试用）。
9. 已有项目且 `current_snapshot_hash == snapshot_hash` → `200 unchanged`（仍校验权限；不更新、不重嵌入、不产生版本）。
10. 密级：已有路径（含历史移除文件）密级不同 → `422 ingest.classification_change`；新文件密级高于项目最高密级 → `422 ingest.unsupported_classification`；整次失败。
11. 嵌入：项目检索文本（`名称 + 标签 + 摘要`，`model.ProjectSearchText`）+ 本次快照全部文件摘要（按 path 排序），每批 ≤64；失败 → `503 service.unavailable`，快照不切换。
12. 同一事务写入：项目（新建 owner=调用者、`project_max_classification`=本次最高密级、默认 public；更新摘要/排序后的 tags/snapshot hash/updated_at，不改 owner/max/discoverability）、文件（新文件 public+present；已有路径更新 hash/summary/present 与按需 updated_at；不在快照的旧文件置 `present=false`，保留密级/discoverability/授权/版本/旧向量）、`file_versions`、项目与活动文件各一条当前模型向量（`project_embeddings`/`file_embeddings`）、`ingest.submit` allow 审计。

实现说明/取舍：

- **`file_versions`**：新文件、`content_hash` 变化或 `summary` 变化时追加一行；仅移除后原样恢复（内容与摘要不变）不追加。移除不更新 `updated_at`；恢复会更新 `updated_at`。
- **嵌入存储**：向量用 pgvector 文本字面量（`$n::vector`）写入，未新增 Go 依赖；写入前删除该项目/文件旧模型行，保持“当前模型一条”，移除文件保留旧向量；检索只比较与查询向量相同的 `model_id + model_version`。
- **审计资源**：成功时 resource 为 project（`resource_id`/`project_id` 为项目 UUID，`connector_id` 必填），reason 为 `created`/`updated`/`unchanged`；失败写 deny，reason 为错误码（如 `ingest.hash_mismatch`、`access.denied`、`connector.conflict`、`service.unavailable`），项目存在时填项目 UUID，否则 `resource_id` 用提交的项目名（去 NUL、≤200 码点），decode 失败无项目名时仅填 `connector_id`。用户/连接器认证失败发生在进入接入处理前，不写 `ingest.submit` 审计。
- **审计写入时机**：allow 审计与业务写入同事务（失败则整体回滚）；deny 审计在回滚后尽力写入并重试（`WriteBestEffort`）。

## 4. 目录（`src/core/catalog`）

- **项目详情**：`CanSeeProject` 且（owner/admin 或至少一个 `CanSeeFile` 的当前快照文件）→ 200；否则 404（不存在不写审计，不可见但存在写 `project.view` deny，reason `hidden`/`not_visible`/`no_visible_files`）。返回文件仅 `present=true` 且 `fileVisible`（owner/admin 含 hidden），按 path 升序，`access_status` 由 `policy.FileAccessStatus` 计算；`connector_online` 用 `connectors.Online` 与注入时钟。成功写 `project.view` allow + 每个可见文件 `file.view` allow。
  - **hidden 与原文（T07 A1）**：hidden 对任何密级都阻断非 owner 取数（含 admin 与持有效授权者）；owner 仍可取自己的 hidden 文件；admin 仍可在详情/检索看到 hidden 描述符。`FileAccessStatus` 对 hidden 非 owner（含 admin 可见的 hidden L1、持 `fetch_raw` 授权的非 owner）一律返回 `requestable`，不会给出 `direct`/`granted`；hidden 文件不参与 `access_summary` 的可获取计数（admin 的 hidden 项目汇总为 `requestable`）。
- **项目/文件 patch**：
  - 权限：owner/admin 可改 summary/tags/discoverability；有效项目级 `manage_grants` 可改项目 summary/tags；**文件 summary 仅 owner/admin 或有效项目级 `manage_grants` 可改，文件级 `manage_grants` 只能管理该文件授权、不能修改文件摘要（T07 A2）**；`CanChange*Discoverability` 仅 owner/admin。管理权同时提交 discoverability 与其他字段时整次 403、不部分生效。
  - 不可见/已移除/不存在 → 404；可见但无权 → 403；均写 `project.update`/`file.update` deny 审计。字段校验失败也写 deny（`validation.failed`）。
  - 项目摘要或标签实际变化时重算项目检索文本（名称+标签+摘要）向量；文件摘要变化时重算文件向量（轮换当前模型向量）；失败 503 且不落库。仅 discoverability 变化不重嵌入。`updated_at` 仅在有效变化时更新；无实际变化返回 200 并写 allow 审计。
  - patch 的 tags 排序后保存（保留重复）；`project_summary`/`summary` 1..4096 码点且不含 NUL；tags ≤128、每项 1..64 码点非空；discoverability 枚举校验；未知字段/null/类型错误/空对象 → `422 validation.failed`。
- 响应字段严格按 `ProjectDetail`/`FileDetail`（无额外字段；`access_status` 必填）。

## 5. 检索（`src/core/search`）

- 可见性：先 `CanSeeProject`；owner/admin 可见其可见项目（含 hidden 文件）；其他用户还要求至少一个 `CanSeeFile` 的当前快照文件，否则不返回。移除文件不参与。`access_status`/`access_summary` 全部调用 `policy`；hidden 对非 owner（含 admin）的 `access_status` 为 `requestable`、`access_summary` 为 `requestable`（T07 A1）。
- 无 q（未提供或 `TrimSpace` 后为空）：忽略 `search_mode`；`matched_files=[]`，不返回 `matched_by`/`snippet`；按 `updated_at` 倒序、`project_id` 升序。
- 有 q：`keyword` 按空白切分并小写，所有 token 都是文本（小写）子串；项目文本 = 名称+标签+摘要（`model.ProjectSearchText`），文件文本 = 文件摘要；`semantic` 取查询向量，余弦相似度 `>= Config.SemanticMinScore`（默认 **0.50**，召回优先；按相关度返回，可能含弱相关项；短词/标签型查询建议用 hybrid/keyword）视为命中，只比较同 `model_id+model_version` 且维度一致的向量；`hybrid` = keyword 或 semantic。项目相关度 = max(项目检索文本匹配分, 命中文件匹配分)；keyword 记 1.0、semantic 记余弦、both 记 `1.0+余弦+0.5`；排序相关度降序 → `updated_at` 降序 → `project_id` 升序。`matched_files` 按相关度降序、path 升序；`snippet` 为摘要前 200 个 rune（超出加 `…`）。
- 过滤（AND，可见性之后）：`connector_id` 精确；`tag` 按值计数全部包含（允许重复）；`project_name` 精确；`classification` 存在可见文件该密级；`path` 为可见文件路径子串（大小写敏感）；`updated_from`/`updated_to` 闭区间作用于项目 `updated_at`；`access_status` 至少一个“考虑中的文件”为该状态。
- 参数校验（`422 validation.failed`，`errors` 列字段）：UUID、RFC3339 时间、`updated_from <= updated_to`、枚举、分页（`page>=1`、`1<=page_size<=200`，默认 20）、长度（按码点：q≤2048、project_name≤200、path≤4096、tag 1..64）、`project_name`/`path`/`tag` 空值拒绝。`search_mode` 即使无 q 也校验枚举。
- 嵌入不可用/调用失败：`503 service.unavailable`（不静默降级为 keyword）；`keyword` 模式与无 q 不调用 embedding；无 q 时忽略 `search_mode`。
- 审计：成功写 `search.execute` allow，resource `{type:"catalog"}`，reason 为模式（`keyword`/`semantic`/`hybrid`）或 `ok`（无 q），不记录 q；嵌入失败写 deny（reason `service.unavailable`）。

实现期取舍（与 notes 并列处）：

1. **`access_summary` 与 `access_status` 过滤的“考虑中的文件集合”**：`access_summary` 按 notes 3.2——有 q 且 `matched_files` 非空时用 `matched_files`，否则回退到调用者可见的 present 文件；`access_status` 过滤按 notes 3.3 括号内字面规则——有 q 时只看 `matched_files`（即使为空），无 q 时看可见文件。因此“仅项目摘要命中”（`matched_files=[]`）的项目无 `access_status` 过滤时会返回并使用可见文件的 `access_summary`，但带 `access_status` 过滤时会被排除。
2. **`classification`/`path` 过滤**：始终基于调用者可见的 present 文件集合（与 q 的 `matched_files` 无关）；owner/admin 的可见集合为全部 present 文件。
3. **详情可见性**：项目详情对非 owner/admin 同样要求至少一个可见文件（`no_visible_files` → 404）；owner/admin 在项目所有文件 hidden/已移除时仍可查看项目（继续列出 hidden 文件或空 `files`）。
4. **`ProjectDetail`/`FileDetail` 字段顺序、tags 顺序**：tags 以数据库存储顺序返回（接入与 patch 均保存为 UTF-8 排序；SQL seed 的既有顺序原样返回）；files 按 path 升序。
5. **空 `files`/`items`/`matched_files`**：始终序列化为 `[]` 而非 `null`。

## 6. 测试与验证

- `go test ./src/core/canonical/`：两个跨语言固定向量 + 排序/转义/键序/空集合/非法 UTF-8 单测。
- `tests/center/run.sh`（`PG_PORT=55433` 避免与 T06 并行冲突）：
  - `ingest_test.go`：创建/更新/幂等/版本/移除恢复、L1 项目最高密级与密级变更、权限矩阵（owner/admin/项目管理者/文件管理者/普通/跨连接器/hidden）、校验顺序与全部错误码、嵌入批量 64+7 与失败回滚（项目/文件/版本/授权/向量不变、新项目不创建）、项目检索文本=名称+标签+摘要、advisory lock 409、并发同快照、认证组合、审计 allow/deny 与 request_id。
  - `catalog_test.go`：详情可见性与 access_status 矩阵（public/restricted/hidden/移除/无可见文件/owner/admin/授权/pending；hidden 非 owner 一律 requestable）、审计；项目与文件 patch 权限矩阵（文件级 manage_grants 不可改文件摘要）、项目摘要/标签变化重嵌入（名称+标签+摘要）、文件摘要重嵌入、重嵌入失败回滚、无变化、校验；连接器在线/离线。
  - `search_test.go` / `search_modes_test.go` / `search_validation_test.go`：无 q 排序/分页/全部过滤 AND/可见性/owner-admin 例外/离线标记；keyword/semantic/hybrid、项目名称/标签关键词命中、相关度排序、matched_by、snippet、access_summary、阈值边界（`>=`）、模型/版本/维度隔离、嵌入不可用 503；参数严格校验与 search.execute 审计。
- 语义召回率评测：`scripts/semantic-recall-eval.py` + `tests/semantic-recall/queries-demo.json`（56 正例 + 4 反例；实测 API + 阈值扫描）；基线、指标与真实语料扩展方式见 [semantic-recall.md](semantic-recall.md)。
- `go vet ./...`、`gofmt -l src tests`；根目录 `go test ./...`（`tests/center/run.sh -count=1 ./...`）。
- 跨语言契约门禁：`bash scripts/contract-check.sh`（含 `go test ./src/core/canonical/`）。

## 7. 未实现/遗留

- 无全文索引/向量索引表扩展：MVP 数据规模下检索在 Go 内加载可见项目/文件与同模型向量计算余弦；数据量增大后需评估 SQL/索引侧下推（ADR-0002 后续评估项）。
- 不做检索结果缓存；不做中文分词（keyword 为子串匹配；语义由 embedding 承担）。
- **升级/重索引**：项目向量文本已包含「名称+标签+摘要」；升级前已存在项目的旧向量（仅摘要）不会自动重建。对已有数据需重新接入（ingest）或触发项目 patch（摘要/标签变更）重建项目向量；新建/重新接入的演示数据自动使用新文本。
- 不提供数据删除、版本列表接口（`file_versions` 内部保留）；patch 不写 `file_versions`。
- T06 的 grants/tickets 端点未实现；本 ticket 测试用 SQL seed 授权。
