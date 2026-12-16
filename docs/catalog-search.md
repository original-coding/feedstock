# 中心目录、接入、嵌入索引与检索（T05 实现说明，含 T22 语义召回重构）

本文说明 `src/core/{canonical,ingest,catalog,search}` 与 `src/surfaces/http/{catalog,ingest}_routes.go`、`*_handlers.go` 的实现边界、与契约的对应关系及实现期取舍。业务规则以上游 `docs/current.md` 为准；T22 语义召回的设计与校准依据见 [design/semantic-recall.md](design/semantic-recall.md) 与 [ADR-0009](adr/0009-descriptor-multivector-rrf-recall.md)；接口以 `spec/openapi/center-v1.yaml` 与 `spec/schemas/*.json` 为准。

## 1. 端点与入口

| 端点 / 命令 | 认证 / 依赖 | core 实现 |
| --- | --- | --- |
| `POST /api/v1/projects/detail?project_id=` | 用户 JWT/PAT/session | `catalog.Service.ProjectDetail` |
| `POST /api/v1/projects/update?project_id=` | 用户 | `catalog.Service.UpdateProject` |
| `POST /api/v1/files/update?file_id=` | 用户 | `catalog.Service.UpdateFile` |
| `POST /api/v1/search` | 用户 | `search.Service.Search` |
| `POST /api/v1/connector/ingest` | 连接器凭据 + 用户 JWT/PAT | `ingest.Service.Ingest` |

错误统一为 `application/problem+json`（`apperr`/`s.writeError`）；审计用 `audit.Writer`（`Deps.Audit`/`s.writeAudit`）；可见性、访问状态、更新权限全部调用 `src/core/policy`；嵌入通过 `app.Embedder`（`embedclient.EmbedBatched`，每批 ≤64，失败映射 503 `service.unavailable`）。T06 的 grants/tickets 端点由对应实现与验收记录覆盖，本文件不展开。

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
11. **嵌入（T22）**：一次 `EmbedBatched` 覆盖四类文本，固定顺序为 `[项目摘要, 项目元数据（名称+排序标签）, 各文件摘要（按 path 排序）…, 各文件路径（同顺序）…]`（`manifest.Canonical.Files` 已按 path 排序；总条数 `2 + 2×文件数`）；每批 ≤64；失败 → `503 service.unavailable`，快照与向量均不落库。
12. 同一事务写入：项目（新建 owner=调用者、`project_max_classification`=本次最高密级、默认 public；更新摘要/排序后的 tags/snapshot hash/updated_at，不改 owner/max/discoverability）、文件（新文件 public+present；已有路径更新 hash/summary/present 与按需 updated_at；不在快照的旧文件置 `present=false`，保留密级/discoverability/授权/版本/向量行）、`file_versions`、四类向量（`project_embeddings`、`project_meta_embeddings`、`file_embeddings`、`file_meta_embeddings`；项目与当前快照每个文件各一条当前模型向量）、`ingest.submit` allow 审计。

实现说明/取舍：

- **`file_versions`**：新文件、`content_hash` 变化或 `summary` 变化时追加一行；仅移除后原样恢复（内容与摘要不变）不追加。移除不更新 `updated_at`；恢复会更新 `updated_at`。
- **嵌入存储（T22）**：四类向量均用 pgvector 文本字面量（`$n::vector`）写入，未新增 Go 依赖；向量文本构造见 `model.ProjectMetadataText`（名称 + 排序标签，按行连接）、`model.FileMetadataText`（路径）、摘要原文。写入前删除该项目/文件在对应表的非当前模型版本行，保持“当前模型一条”；**移除文件保留其向量行（摘要与元数据均保留）**；检索只比较与查询向量相同的 `model_id + model_version`。摘要向量不包含名称/标签。
- **批量**：`EmbedBatched` 每批 ≤64；如 70 个文件时 142 条文本分 64+64+14 三批；映射按固定顺序下标取值，不依赖文件提交顺序。
- **审计资源**：成功时 resource 为 project（`resource_id`/`project_id` 为项目 UUID，`connector_id` 必填），reason 为 `created`/`updated`/`unchanged`；失败写 deny，reason 为错误码（如 `ingest.hash_mismatch`、`access.denied`、`connector.conflict`、`service.unavailable`），项目存在时填项目 UUID，否则 `resource_id` 用提交的项目名（去 NUL、≤200 码点），decode 失败无项目名时仅填 `connector_id`。用户/连接器认证失败发生在进入接入处理前，不写 `ingest.submit` 审计。
- **审计写入时机**：allow 审计与业务写入同事务（失败则整体回滚）；deny 审计在回滚后尽力写入并重试（`WriteBestEffort`）。

## 4. 目录（`src/core/catalog`）

- **项目详情**：`CanSeeProject` 且（owner/admin 或至少一个 `CanSeeFile` 的当前快照文件）→ 200；否则 404（不存在不写审计，不可见但存在写 `project.view` deny，reason `hidden`/`not_visible`/`no_visible_files`）。返回文件仅 `present=true` 且 `fileVisible`（owner/admin 含 hidden），按 path 升序，`access_status` 由 `policy.FileAccessStatus` 计算；`connector_online` 用 `connectors.Online` 与注入时钟。成功写 `project.view` allow + 每个可见文件 `file.view` allow。
  - **hidden 与原文（T07 A1）**：hidden 对任何密级都阻断非 owner 取数（含 admin 与持有效授权者）；owner 仍可取自己的 hidden 文件；admin 仍可在详情/检索看到 hidden 描述符。`FileAccessStatus` 对 hidden 非 owner（含 admin 可见的 hidden L1、持 `fetch_raw` 授权的非 owner）一律返回 `requestable`，不会给出 `direct`/`granted`；hidden 文件不参与 `access_summary` 的可获取计数（admin 的 hidden 项目汇总为 `requestable`）。
- **项目/文件 patch**：
  - 权限：owner/admin 可改 summary/tags/discoverability；有效项目级 `manage_grants` 可改项目 summary/tags；**文件 summary 仅 owner/admin 或有效项目级 `manage_grants` 可改，文件级 `manage_grants` 只能管理该文件授权、不能修改文件摘要（T07 A2）**；`CanChange*Discoverability` 仅 owner/admin。管理权同时提交 discoverability 与其他字段时整次 403、不部分生效。
  - 不可见/已移除/不存在 → 404；可见但无权 → 403；均写 `project.update`/`file.update` deny 审计。字段校验失败也写 deny（`validation.failed`）。
  - **按字段重嵌入（T22）**：项目摘要变化只嵌入新摘要并只替换 `project_embeddings`；标签变化只嵌入 `model.ProjectMetadataText(名称, 新排序标签)` 并只替换 `project_meta_embeddings`；摘要与标签同时变化时用一次 `EmbedBatched`（摘要在前、元数据在后），按位置分别替换两张表；文件摘要变化只嵌入新摘要并只替换 `file_embeddings`（路径不变，`file_meta_embeddings` 不动）；仅 discoverability 变化不重嵌入。重嵌入失败 → `503 service.unavailable`，字段与向量均不落库、写 deny 审计。被替换的表先删除该实体非当前模型版本行再插入当前模型一行；未被触碰的表保持原行。
  - `updated_at` 仅在有效变化时更新；无实际变化返回 200 并写 allow 审计。
  - patch 的 tags 排序后保存（保留重复）；`project_summary`/`summary` 1..4096 码点且不含 NUL；tags ≤128、每项 1..64 码点非空；discoverability 枚举校验；未知字段/null/类型错误/空对象 → `422 validation.failed`。
- 响应字段严格按 `ProjectDetail`/`FileDetail`（无额外字段；`access_status` 必填）。

## 5. 检索（`src/core/search`）

### 5.1 可见性与无 q

- 可见性：先 `CanSeeProject`；owner/admin 可见其可见项目（含 hidden 文件）；其他用户还要求至少一个 `CanSeeFile` 的当前快照文件，否则不返回。移除文件不参与。`access_status`/`access_summary` 全部调用 `policy`；hidden 对非 owner（含 admin）的 `access_status` 为 `requestable`、`access_summary` 为 `requestable`（T07 A1）。
- 无 q（未提供或 `TrimSpace` 后为空）：忽略 `search_mode` 与全部检索参数（语法/范围仍校验）；`matched_files=[]`，不返回 `matched_by`/`snippet`；按 `updated_at` 倒序、`project_id` 升序。

### 5.2 有 q：8 通道加权 RRF

T22 实现位于 `src/core/search/retrieval.go`（通道定义、词法/向量候选、名次与聚合）与 `search.go`（参数解析、可见性/过滤、文件与项目融合、分页、审计）。设计与校准依据见 [design/semantic-recall.md](design/semantic-recall.md)；下面是实现口径。

| 通道（代码 id） | 分组 | 命中条件 | 默认权重 | semantic | keyword | hybrid |
| --- | --- | --- | --- | --- | --- | --- |
| 名称词法（`chNameLexical`） | 词法 | 查询与项目名全等 / 查询是项目名子串 | 2.5 | ✅ | ✅ | ✅ |
| 标签词法（`chTagLexical`） | 词法 | 标签与查询全等 / 查询是标签子串 / 短关键词查询含标签（≤8 rune、无空白） | 2.0 | ✅ | ✅ | ✅ |
| 路径词法（`chPathLexical`） | 词法 | 文件路径/文件名/去扩展名/分段全等或子串 | 1.5 | ✅ | ✅ | ✅ |
| 摘要关键词（`chSummaryKeyword`） | 词法 | 空白 token 全包含子串（项目文本=名称+标签+摘要；文件文本=摘要） | 0.5 | ❌ | ✅ | ✅ |
| 项目元数据向量（`chProjectMetaVector`） | 元数据向量 | 项目 `名称+标签` cosine ≥ `metadata_min_score` | 1.5 | ✅ | ❌ | ✅ |
| 文件元数据向量（`chFileMetaVector`） | 元数据向量 | 文件 `路径` cosine ≥ `metadata_min_score` | 1.2 | ✅ | ❌ | ✅ |
| 项目摘要向量（`chProjectSummaryVector`） | 摘要向量 | 项目摘要 cosine ≥ `semantic_min_score` | 1.0 | ✅ | ❌ | ✅ |
| 文件摘要向量（`chFileSummaryVector`） | 摘要向量 | 文件摘要 cosine ≥ `semantic_min_score` | 0.8 | ✅ | ❌ | ✅ |

- **词法规则**：`normalizeQuery` = `TrimSpace` + 小写。
  - 名称：全等 tier 2；查询是名称子串 tier 1（不做“名称包含于长查询”的反向匹配）。
  - 标签：任一标签全等 tier 2；查询是标签子串 tier 1；短关键词查询（≤8 rune 且不含空白）包含标签也按 tier 1（取最高档），长查询不做反向包含。
  - 路径：与完整路径、文件名、去扩展名文件名或任一路径分段全等 tier 2；查询是上述任一文本/分段的子串 tier 1。
  - 摘要关键词：`keywordTokens` 按空白切分并小写，所有 token 都必须是文本的小写子串才命中（空 token 不命中）；无 BM25、无覆盖率阈值。项目文本用 `model.ProjectSearchText(name, summary, tags)`，文件文本为文件摘要；名称/标签命中也会进入该低权重通道。
  - 词法通道内排序：tier 降序 → `updated_at` 降序 → 项目 `project_id` 升序（文件：`project_id` 升序、`path` 升序）。
- **向量通道**：查询只嵌入一次（单条），从 `project_embeddings`/`project_meta_embeddings`/`file_embeddings`/`file_meta_embeddings` 加载同 `(model_id, model_version)` 且维度一致的向量；缺失/维度不符/零向量不参与。候选按 cosine 降序 → `updated_at` 降序 → 稳定次序；只保留 `cosine >= 对应 floor` 的候选。`semantic`/`hybrid` 的查询 embedding 失败 → `503 service.unavailable`（不静默降级为 keyword）；`keyword` 与无 q 不调用 embedding。
- **模式**：`semantic` = 名称/标签/路径词法 + 4 个向量通道；`keyword` = 名称/标签/路径词法 + 摘要关键词；`hybrid`（默认）= 全部 8 通道。`search_mode` 非法 → `422`（无 q 时也校验）。
- **候选深度**：每通道最多取前 `candidate_k` 名（默认 100）；向量候选先过对应 floor 再排序截断；词法命中不受 floor 影响但仍受 `candidate_k` 截断。
- **融合与聚合**：`score(project) = Σ_c w_c/(k + rank_c(project))`，`k` 默认 5；`rank_c(project) = min(项目自身名次, 该项目任一文件在该通道的最佳名次)`（仅项目自身候选的通道只用项目名次）。文件自身只参与路径词法、摘要关键词、文件元数据向量、文件摘要向量；文件名次同时用于项目聚合与该文件的 `matched_files` 分数。
- **文件命中**：对每个可见文件累加其自身通道的 RRF 分；只把有自身通道命中的文件放入 `matched_files`；文件按自身 RRF 分降序 → 精确层次 → `updated_at` 降序 → `path` 升序；`matched_by`：词法命中 `keyword`、向量命中 `semantic`、两者 `both`；`snippet` 为摘要前 200 rune（超出加 `…`）。仅项目侧通道（名称/标签/项目元数据向量/项目摘要向量）命中不会把文件加入 `matched_files`（可为空）。
- **项目候选与空结果**：任一启用通道（权重 >0）中项目自身或文件获得名次（或存在命中文件）即进入结果；否则不返回。无名称/标签/路径词法命中、无摘要关键词命中（`keyword`/`hybrid`）且无过 floor 的向量候选 → 空结果；不设 RRF 绝对分阈值、不做相对截断。
- **排序**：项目按 RRF 分降序 → 精确层次（项目自身或文件命中的词法最高 tier）→ `updated_at` 降序 → `project_id` 升序；融合结果先截断到 `candidate_k`，再按分页/`top_k` 切片。响应 `total` 为截断后的候选数。
- **过滤（AND，可见性之后）**：`connector_id` 精确；`tag` 按值计数全部包含（允许重复）；`project_name` 精确；`classification` 存在可见文件该密级；`path` 为可见文件路径子串（大小写敏感）；`updated_from`/`updated_to` 闭区间作用于项目 `updated_at`；`access_status` 至少一个“考虑中的文件”为该状态（有 q 时为 `matched_files`，为空则排除；无 q 时为可见文件）。`classification`/`path` 过滤不因 q 命中集合而改变。
- **`access_summary`**：有 q 且 `matched_files` 非空时用 `matched_files`，否则回退到调用者可见的 present 文件；无 q 时用可见文件。

### 5.3 查询参数与校验

`spec/openapi/center-v1.yaml` 与 `search_handlers.go` 新增全部可选参数；缺省读 `Config`（env），仅影响本次请求；响应字段保持不变是当前设计（`SearchPage`/项目卡片/`matched_files`）。

| 参数 | 范围 | 默认 | 行为与校验 |
| --- | --- | --- | --- |
| `top_k` | int 1..200 | 无（走 `page_size`） | 单页返回条数；设置 `page=1`、`page_size=top_k`；与 `page_size` 互斥；不能与 `page>1` 同用（`page=1` 可同用）；否则 `422` |
| `candidate_k` | int 1..500 | 100 | 每通道候选深度、融合池与 `total` 上限 |
| `rrf_k` | int 1..1000 | 5 | RRF 平滑常数 |
| `semantic_min_score` | number 0..1 | 0.50 | 摘要向量通道准入下限 |
| `metadata_min_score` | number 0..1 | 0.58 | 元数据向量通道准入下限 |
| `lexical_weight` | number 0..5 | 1.0 | 词法组缩放（名称 2.5/标签 2.0/路径 1.5/摘要关键词 0.5 按内部比例） |
| `metadata_weight` | number 0..5 | 1.0 | 元数据向量组缩放（项目 1.5/文件 1.2） |
| `semantic_weight` | number 0..5 | 1.0 | 摘要向量组缩放（项目 1.0/文件 0.8） |

- 非法类型/范围/互斥组合 → `422 validation.failed`，`errors` 列字段；`top_k` 与 `page_size` 同用或与 `page>1` 同用时报 `top_k`。参数在 HTTP 层与 core `resolveRetrieval` 双层校验；`q` 缺失/为空时参数与 `search_mode` 仍校验，但不影响结果（忽略）。
- 组权重为 0 时该组不产生有效分数与命中（例如 `lexical_weight=0` 关闭名称/标签/路径/摘要关键词组；`semantic_weight=0` 关闭摘要向量组），可用于消融与测试。
- 既有参数校验保留：UUID、RFC3339 时间、`updated_from <= updated_to`、枚举、分页（`page>=1`、`1<=page_size<=200`，默认 20）、长度（按码点：q≤2048、project_name≤200、path≤4096、tag 1..64）、`project_name`/`path`/`tag` 空值拒绝。
- 参数不改变权限/可见性/条数上限（`top_k`/`page_size` 仍 ≤200，`candidate_k` ≤500）；不写入审计或日志。

### 5.4 审计与错误

- 成功写 `search.execute` allow，resource `{type:"catalog"}`，reason 为模式（`keyword`/`semantic`/`hybrid`）或 `ok`（无 q）；**不记录 `q`、查询参数或响应内容**；`request_id` 回显并写入审计；嵌入失败写 deny（reason `service.unavailable`）；内部错误写 deny（reason `internal.error`）。
- 嵌入不可用/调用失败：有 q 且模式需要语义（`semantic`/`hybrid`）→ `503 service.unavailable`（不静默降级）；`keyword` 模式与无 q 不调用 embedding。

### 5.5 实现期取舍（与设计文档并列）

1. **`access_summary` 与 `access_status` 过滤的“考虑中的文件集合”**：有 q 且 `matched_files` 非空时用 `matched_files`，否则回退到调用者可见的 present 文件；`access_status` 过滤有 q 时只看 `matched_files`（为空则排除）。因此“仅项目名称/标签/摘要命中”（`matched_files=[]`）的项目无 `access_status` 过滤时会返回并使用可见文件的 `access_summary`，但带 `access_status` 过滤时会被排除。
2. **`classification`/`path` 过滤**：始终基于调用者可见的 present 文件集合（与 q 的 `matched_files` 无关）；owner/admin 的可见集合为全部 present 文件。
3. **`total` 语义**：`total` 是融合池经 `candidate_k` 截断后的候选数，不是全库命中数；`candidate_k` 小于实际命中时不可通过翻页取回。
4. **摘要关键词的项目侧文本**：沿用 `model.ProjectSearchText(name, summary, tags)`（名称+标签+摘要），因此名称/标签命中会额外进入低权重摘要关键词通道；`docs/design/semantic-recall.md` §8 已记录与草案“摘要关键词”表述的差异。
5. **`top_k`**：与 `page=1` 可同用；生效后响应 `page=1`、`page_size=top_k`；与 `page>1` 或 `page_size` 同用返回 422。
6. **查询参数不写审计**：保持既有 `search.execute` 语义与安全边界（不记 `q`/参数）；草案 §3.4 的“审计记录生效参数”未采用。
7. **`ProjectDetail`/`FileDetail` 字段顺序、tags 顺序**：tags 以数据库存储顺序返回（接入与 patch 均保存为 UTF-8 排序；SQL seed 的既有顺序原样返回）；files 按 path 升序。
8. **空 `files`/`items`/`matched_files`**：始终序列化为 `[]` 而非 `null`。

## 6. 测试与验证

- `go test ./src/core/canonical/`：两个跨语言固定向量 + 排序/转义/键序/空集合/非法 UTF-8 单测。
- `tests/center/run.sh`（`PG_PORT=55433` 避免并行冲突）：
  - `ingest_test.go`：创建/更新/幂等/版本/移除恢复、L1 项目最高密级与密级变更、权限矩阵、校验顺序与全部错误码、嵌入批量与失败回滚（项目/文件/版本/授权/向量不变、新项目不创建）、advisory lock 409、并发同快照、认证组合、审计 allow/deny 与 request_id。T22 新增：四类文本固定顺序（项目摘要 → 项目元数据 → 文件摘要 → 文件路径）与表映射、142 条文本 64+64+14 分批、重接入后每表仅当前模型一行、移除文件保留摘要与元数据向量行、失败原子性。
  - `catalog_test.go`：详情可见性与 access_status 矩阵、审计；项目与文件 patch 权限矩阵、字段校验；T22 重嵌入：仅标签变化只换项目元数据向量、仅摘要变化只换摘要向量、两者同时变化一次 batch 分别替换、仅文件摘要变化只换文件摘要向量、仅 discoverability 不重嵌入、非当前模型版本行替换、失败回滚（摘要/元数据向量均不变）。
  - `search_test.go` / `search_modes_test.go` / `search_validation_test.go`：无 q 排序/分页/全部过滤 AND/可见性/owner-admin 例外/离线标记；keyword/semantic/hybrid、摘要关键词、模式边界、`matched_by`、snippet、access_summary、阈值边界、模型/版本/维度隔离、嵌入不可用 503；参数严格校验与 `search.execute` 审计（不记录 q）。T22 调整：hybrid 中摘要语义（1.0/0.8）权重高于摘要关键词（0.5），文件 `matched_files` 按 RRF 分排序。
  - `search_t22_test.go`：名称/标签/路径元数据词法召回（含 `FAQ`、路径、隐藏项目不泄露）、项目级命中与空 `matched_files`、元数据/摘要向量与权重顺序、元数据/摘要准入下限、文件元数据/摘要通道与 `matched_by=both`、模式语义（semantic 不含摘要关键词、keyword 不调 embedding、hybrid 含全部）、查询参数行为与校验（`top_k`/`candidate_k`/`rrf_k`/floors/组权重、`top_k` 互斥、无 q 忽略参数、`candidate_k` 截断 `total`）。
- 语义召回率评测：`scripts/semantic-recall-eval.py` + `tests/semantic-recall/queries-demo.json`（56 正例 + 4 反例，项目级指标 + 可选文件级参考）；基线、指标、参数扫描与真实语料扩展方式见 [semantic-recall.md](semantic-recall.md)；公开集脚本 `scripts/public-recall-eval.py`（EcomRetrieval）与 `scripts/public-title-recall-eval.py`（NFCorpus）及结果见 [design/semantic-recall.md](design/semantic-recall.md) 第 5 节。
- `go vet ./...`、`gofmt -l src tests`；根目录 `go test ./...`（`tests/center/run.sh -count=1 ./...`）。
- 跨语言契约门禁：`bash scripts/contract-check.sh`（含 `go test ./src/core/canonical/` 与 OpenAPI/SDK 无漂移检查）。

## 7. 未实现/遗留

- **检索未下推**：MVP 数据规模下在 Go 内加载可见项目/文件与同模型向量计算余弦；数据量增大后需评估 SQL/向量索引侧下推（ADR-0002 后续评估项）。不提供检索结果缓存。
- **不做中文分词**：摘要关键词为空白 token 子串全包含，名称/标签/路径按整串/子串/分段；公开集用 BM25 bigram 近似，与生产词法通道不完全等价。
- **数据生命周期（T22）**：摘要/标签/文件摘要变化按字段增量重嵌入；仅 discoverability 变化不重嵌入。当前版本不保留旧版本/旧数据兼容，不提供回填、迁移、兼容读取或原地重建工具（`center` 不提供重建子命令）；新部署直接使用当前 schema（四张向量表 `project_embeddings`/`file_embeddings`/`project_meta_embeddings`/`file_meta_embeddings` 均在 `0001_init.sql`）。向量方案、embedding 模型/版本或索引字段变化时，重置数据卷并重新接入；检索只加载当前 `(model_id, model_version)` 的向量，不混用其他模型/版本的向量；移除文件保留向量行但不参与检索。
- **不新增匹配原因字段**：`matched_by` 仅 `keyword`/`semantic`/`both`，无通道明细/分数返回；`matched_files` 可为空；文件级召回不作门禁。
- **检索审计不记录 q/查询参数**：调试与参数对比依赖离线评测/响应排序，不能从审计回放参数。
- **语言范围**：仅中文语义；不承诺英文语义召回，英文仅词法/精确匹配附带能力；不引入英文/多语言模型、rerank/LLM 重排、查询改写、正文 chunk。
- **公开集与真实语料**：公开集以 EcomRetrieval 为主（无元数据通道），NFCorpus 仅作背景与权重敏感性；真实业务语料（L5）验收未完成，默认权重/k/floors 需按真实语料重标定；演示集过小，仅作回归。
- 不提供数据删除、版本列表接口（`file_versions` 内部保留）；patch 不写 `file_versions`。
