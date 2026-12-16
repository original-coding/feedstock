# 语义召回设计：描述符多向量与加权 RRF（T22）

> 状态：已实现（T22）· 2026-12-16
> 决策记录：[ADR-0009](../adr/0009-descriptor-multivector-rrf-recall.md)
> 业务规则：[docs/current.md](../current.md) · 实现说明：[docs/catalog-search.md](../catalog-search.md) · 召回评测：[docs/semantic-recall.md](../semantic-recall.md)
> 设计输入：[语义召回设计草案](../../.scratch/mvp-v1/notes/semantic-recall-design.md) · [EcomRetrieval 公开集评测](../../.scratch/mvp-v1/notes/public-ecom-benchmark.md) · [NFCorpus 补充验证](../../.scratch/mvp-v1/notes/public-nfcorpus-benchmark.md) · [开源知识库检索调研](../../.scratch/mvp-v1/notes/kb-semantic-recall-research.md)
> 接口事实源：[spec/openapi/center-v1.yaml](../../spec/openapi/center-v1.yaml)（`POST /api/v1/search`）

本文说明 T22 语义召回重构的设计：为什么把描述符拆成摘要向量与元数据向量、8 个召回通道如何加权融合、查询参数与阈值语义、何时需要重嵌入或重建索引，以及评测结论与限制。实现以 `src/core/search/{search,retrieval}.go`、`src/core/ingest`、`src/core/catalog`、`src/core/reindex` 与迁移 `src/core/migrations/0003_metadata_embeddings.sql` 为准。

## 1. 目标与范围

- **检索单元 = 描述符（chunk）**：项目描述符（名称、标签、摘要）与文件描述符（路径、摘要）。不切正文、不索引原文内容；原文仍留在数据源域。
- **两向量 + 词法元数据**：摘要只进摘要向量；名称、标签、路径作为独立元数据信号（元数据向量 + 词法），不再拼接进摘要向量。
- **召回优先、身份优先**：相关描述符必须能被匹配；名称/标签/路径等身份元数据通道权重高于摘要语义；通用摘要关键词权重低于摘要语义（按公开集校准）。
- **项目级命中即可**：查询命中项目描述符即返回项目卡片，不要求同时命中项目下的文件；`matched_files` 仅在文件自身通道命中时返回，可以为空；文件级召回不作为门禁。
- **契约保持不变**：响应仍为项目卡片 + `matched_files`；`matched_by` 沿用 `keyword`/`semantic`/`both`，不新增匹配原因字段；可见性、权限、过滤、分页、访问状态与审计边界不变。新增查询参数全部可选、向后兼容。
- **产品决定**：当前**仅中文语义**（默认模型 `BAAI/bge-small-zh-v1.5`），不考虑英文语义、不承诺英文语义召回；查询时可传相关参数，缺省使用系统默认；文件元数据只用文件自身信息（路径）；升级只在向量方案/模型/索引字段变化时重建。
- **MVP 不引入**：rerank/LLM 重排、LLM 查询改写/多查询扩展、正文 chunk、中文分词。

## 2. 索引模型

### 2.1 四类向量与词法元数据

| 描述符 | 摘要向量 S（文本 → 表） | 元数据向量 M（文本 → 表） | 词法元数据 |
| --- | --- | --- | --- |
| 项目 | `project.Summary` → `project_embeddings` | `model.ProjectMetadataText(name, tags)`：名称 + 排序后的标签（空格分隔），按行连接 → `project_meta_embeddings` | 项目名称、项目标签 |
| 文件 | `file.Summary` → `file_embeddings` | `model.FileMetadataText(path)`：文件路径本身 → `file_meta_embeddings` | 完整路径、文件名、去扩展名文件名、目录分段 |

要点：

- 撤销 T20/T21“项目向量 = 名称 + 标签 + 摘要”的单向量：摘要向量**只由摘要原文**生成；名称/标签作为项目元数据向量与词法信号，路径作为文件元数据向量与词法信号。文件元数据只用文件自身路径，不拼项目名/标签。
- 向量模型身份为 `model_id + model_version + dimension`；查询和索引只比较同模型同版本的向量，维度不符或无法解析的旧行被跳过，不混用（见 `search.loadEmbeddings`）。
- 迁移 `0003_metadata_embeddings.sql` 新增 `project_meta_embeddings`、`file_meta_embeddings`，主键分别为 `(project_id, model_id, model_version)` / `(file_id, model_id, model_version)`，含 `dimension`、`embedding vector`、`updated_at`，随项目/文件级联删除；摘要向量仍存放于 `project_embeddings` / `file_embeddings`。
- 写入语义（接入、patch、reindex）均为“每个项目/文件在当前模型下各表一条”：先删除该实体在对应表的旧模型行再插入当前模型行；移除文件（`present=false`）保留旧向量、不参与检索、不阻塞后续重接入。

### 2.2 摘要与标签写作规范

召回质量高度依赖摘要与标签的写法，接入与编辑时遵循：

- **摘要** 1–3 句，覆盖名称、核心对象/主题、业务别名/同义说法与典型查询意图；不写测试元信息；中文为主，保留关键英文缩写。例：
  - `招聘面试题库`：“招聘面试数据与题库：各岗位招聘面试题库、候选人评估表与录用建议模板，供面试官统一评估标准。”
  - `数据治理规范`：“数据治理规范：核心经营指标口径、数据质量检查规则与问题上报流程。”
- **文件摘要** 写清主题、关键实体与典型问题；路径与文件名尽量语义化（文件元数据向量直接取自路径）。
- **标签** 作为可检索别名（简称、同义词、缩写、业务场景），2–8 个为宜；参与标签词法与项目元数据向量。

## 3. 召回与融合

### 3.1 通道、权重与模式

8 个通道经加权 RRF 融合，默认权重按公开集与演示集校准（`src/core/search/retrieval.go` 的 `channelSpecs`）：

| # | 通道 | 分组 | 信号 / 命中条件 | 默认权重 w | semantic | keyword | hybrid（默认） |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 1 | 名称词法 | 词法 | 查询与项目名称全等（精确）或查询是名称子串（子串） | 2.5 | ✅ | ✅ | ✅ |
| 2 | 标签词法 | 词法 | 查询命中任一项目标签（全等；查询是标签子串；短关键词查询包含标签） | 2.0 | ✅ | ✅ | ✅ |
| 3 | 路径词法 | 词法 | 查询与文件路径/文件名/去扩展名/目录分段全等或子串 | 1.5 | ✅ | ✅ | ✅ |
| 4 | 摘要关键词 | 词法 | 空白 token 全包含（项目侧检索文本见 3.2；文件侧为文件摘要） | 0.5 | ❌ | ✅ | ✅ |
| 5 | 项目元数据向量 | 元数据向量 | 项目 `名称+标签` 向量 cosine ≥ 元数据准入下限 | 1.5 | ✅ | ❌ | ✅ |
| 6 | 文件元数据向量 | 元数据向量 | 文件 `路径` 向量 cosine ≥ 元数据准入下限 | 1.2 | ✅ | ❌ | ✅ |
| 7 | 项目摘要向量 | 摘要向量 | 项目摘要向量 cosine ≥ 语义准入下限 | 1.0 | ✅ | ❌ | ✅ |
| 8 | 文件摘要向量 | 摘要向量 | 文件摘要向量 cosine ≥ 语义准入下限 | 0.8 | ✅ | ❌ | ✅ |

权重关系（经公开集校准，见第 5 节）：

- **描述符身份元数据**（名称 2.5、标签 2.0、路径 1.5、项目元数据向量 1.5、文件元数据向量 1.2）均高于**摘要语义**（项目 1.0、文件 0.8），满足“元数据/词法排序权重高于语义本身”。
- **通用摘要关键词**默认 0.5，低于摘要语义：EcomRetrieval 上通用 BM25 权重高于语义（0.7/0.3、2.0/1.0）会降低 R@5/R@10/nDCG；最佳区间为 BM25 0.4–0.6 × 语义。RAGFlow 默认 keyword 0.7/vector 0.3 是其自有评分尺度下的选择，不具跨数据集普适性。
- 若业务上坚持“所有词法都高于语义”，可通过查询参数调高 `lexical_weight`；默认值按公开数据校准为 0.5。
- 查询参数按**组**缩放（词法 / 元数据向量 / 摘要向量）；组权重为 0 时该组不产生有效分数与命中（可用于消融验证）。

模式：

| 模式 | 启用通道 | 是否调用 embedding |
| --- | --- | --- |
| `semantic` | 名称/标签/路径词法 + 4 个向量通道（不含摘要关键词） | 是 |
| `keyword` | 名称/标签/路径词法 + 摘要关键词 | 否 |
| `hybrid`（默认） | 全部 8 个通道 | 是（无 `q` 时不调用） |

无 `q`（缺失或 `TrimSpace` 后为空）时忽略 `search_mode` 与全部检索参数，按 `updated_at` 降序、`project_id` 升序返回；`search_mode` 与查询参数的语法/范围仍会被校验。

### 3.2 词法规则

统一先做小写化与 `TrimSpace`（`normalizeQuery`）；不做中文分词。

- **名称词法**：整查询与项目名称全等为精确档（2）；查询是项目名称的子串为子串档（1）。不做“名称包含于长查询”的反向匹配，避免自然语言长查询因包含短名称误召回；通道权重统一为 2.5，精确/子串通过通道内排序与最终并列层次体现，不改通道权重。
- **标签词法**：任一标签与查询全等为精确档（2）；查询是标签子串为子串档（1）；对**短关键词查询**（≤8 rune 且不含空白）额外允许“查询包含标签”（如 `招聘数据` 含标签 `招聘`）为子串档（1）。长自然语言查询不做反向包含，避免长查询因包含短标签误召回（交给向量/摘要关键词通道）。
- **路径词法**（文件级）：查询与完整路径、文件名、去扩展名文件名、任一路径分段全等为精确档（2）；查询是上述任一文本或分段的子串为子串档（1）。路径词法大小写不敏感；查询参数 `path` 的精确过滤仍是大小写敏感子串，二者不同（见 `catalog-search.md`）。
- **摘要关键词**（仅 `keyword`/`hybrid`）：查询按空白切分并小写为 token，所有 token 都必须是文本的小写子串才命中；空 token 集不命中；无 BM25、无覆盖率阈值。项目侧文本沿用 `model.ProjectSearchText(name, summary, tags)`（名称 + 标签 + 摘要），文件侧文本为文件摘要。因此名称/标签命中也会进入低权重的摘要关键词通道，但不会改变精确/子串档位。
- 通道内排序：词法通道按精确档位降序 → `updated_at` 降序 → 项目 `project_id` 升序（文件按 `project_id` 升序、再 `path` 升序）；向量通道按 cosine 降序 → `updated_at` 降序 → 同样稳定次序。每通道只保留前 `candidate_k` 名。

### 3.3 融合公式、候选深度与下限

```text
score(project) = Σ_c  w_c / (k + rank_c(project))
```

- `k` = `RRF_K`，默认 **5**（范围 1..1000，可由 `rrf_k` 覆盖）。Qdrant/FastGPT 等多用 60，但 EcomRetrieval 与演示集显示：每条查询相关文档少时 k=2–5 更优，k=60 明显降低 R@5/R@10；k 需按数据调。`rank` 从 1 开始。
- **候选深度**：每个通道最多保留前 `candidate_k` 名（默认 **100**，范围 1..500）；融合后的候选列表也截断到 `candidate_k` 条；最终返回条数由 `page`/`page_size` 或 `top_k` 决定（上限 200）。因此响应 `total` 为融合池截断后的候选数。
- **向量准入下限**只作用于对应向量通道的候选（`cosine >= 下限`），**绝不把 cosine 阈值套到 RRF 分上**：
  - `METADATA_MIN_SCORE=0.58`（`metadata_min_score`）：元数据向量通道（项目 `名称+标签`、文件 `路径`）。默认值用于抑制元数据向量噪声（如演示语料中查询 `回款` 的元数据最高 cosine 约 0.458）。
  - `SEMANTIC_MIN_SCORE=0.50`（`semantic_min_score`）：摘要向量通道（项目摘要、文件摘要）。演示集校准值；Ecom 相关文档 6.8% cosine <0.50，dense-only 加 floor 0.50 时 R@100 -0.7pp、R@10 不变，混合 RRF 下基本无损；可降到 0.45，真实语料需重标定。
- **名称/标签/路径词法与摘要关键词命中不受下限影响**，但同样受每通道候选深度 `candidate_k` 限制（按名次取前 `candidate_k`）。
- **无结果**仅当没有任何名称/标签/路径词法命中、也没有摘要关键词命中（`keyword`/`hybrid`），且所有向量候选为空（低于下限或没有向量）时出现；不设 RRF 绝对分阈值，也不做默认相对截断。
- 最终项目排序：RRF 分降序 → 精确层次（命中的词法通道最高档位，2 > 1）→ 项目 `updated_at` 降序 → `project_id` 升序，保证确定性。

### 3.4 项目聚合与文件命中

- **项目卡片分数**：每个通道取“项目自身或任一文件”的最佳名次，即 `rank_c(project) = min(rank_c(project), min_files rank_c(file))`，再代入 RRF；避免同一项目的多个文件命中被重复叠加放大。仅有项目自身候选的通道（名称/标签/项目元数据向量/项目摘要向量）只用项目自身名次。
- **文件级通道**：路径词法、摘要关键词（文件摘要）、文件元数据向量、文件摘要向量。文件只参与这四类通道；文件命中会以其名次参与项目聚合，使项目进入候选。
- **`matched_files`**：只包含自身通道有命中的可见文件；仅项目侧通道（名称/标签/项目元数据向量/项目摘要向量）命中不会列出文件（文件摘要关键词命中属于文件自身通道）。文件按自身 RRF 分降序 → 精确层次 → `updated_at` 降序 → `path` 升序；`snippet` 为摘要前 200 个 rune（超出加 `…`）。
- **项目级命中即可**：名称/标签命中只命中项目本身，项目卡片出现且 `matched_files` 可为空；不要求匹配项目内文件。
- **`matched_by`**（仅 `matched_files` 上的字段）：词法命中 → `keyword`；向量命中 → `semantic`；两者都有 → `both`。不新增匹配原因/通道明细字段。
- 项目候选判定：任一启用通道（权重 >0）中项目自身或文件获得名次，或存在有命中文件，即进入融合；否则不返回。

### 3.5 过滤、可见性与访问状态

保持既有语义不变（详见 [catalog-search.md](../catalog-search.md)）：

- 先做可见性（`hidden`/`restricted`、无可见文件项目规则、owner/admin 例外）与精确条件 AND 过滤（连接器、标签、密级、项目名、路径、更新时间、`access_status`），再计算 8 个通道；隐藏或不可见项目/文件不参与任何通道。
- 有 `q` 时 `access_status` 过滤只考虑 `matched_files`：项目级命中且 `matched_files` 为空时，带 `access_status` 过滤会被排除；不带该过滤时 `access_summary` 回退到调用者可见的 present 文件。`classification`/`path` 过滤始终基于可见 present 文件集合。
- 可见性与过滤是硬边界：查询参数只影响召回/排序，不影响可见性、权限与条数上限；`candidate_k` 上限 500、`top_k` 上限 200。

### 3.6 查询参数

`POST /api/v1/search` 新增以下可选查询参数（全部可缺省；缺省读系统默认/env；仅影响本次请求；不新增响应字段）。参数定义与生成物以 `spec/openapi/center-v1.yaml` 为准：

| 参数 | 类型 / 范围 | 默认（env） | 说明 |
| --- | --- | --- | --- |
| `top_k` | int，1..200 | 无（走 `page_size`；`T22` 默认页大小 20） | 最终返回项目数（单页）；设置后 `page=1`、`page_size=top_k`。与 `page_size` 互斥，且不能与 `page > 1` 同用（`page=1` 可同用）；`total` 仍为融合候选数。未传时沿用 `page`/`page_size` 分页 |
| `candidate_k` | int，1..500 | 100（`CANDIDATE_K`） | 每通道候选深度，同时是融合池与 `total` 的上限 |
| `rrf_k` | int，1..1000 | 5（`RRF_K`） | 加权 RRF 平滑常数 `k` |
| `semantic_min_score` | number，0..1 | 0.50（`SEMANTIC_MIN_SCORE`） | 摘要向量通道准入下限（只作用于摘要向量候选，不作用于 RRF 分） |
| `metadata_min_score` | number，0..1 | 0.58（`METADATA_MIN_SCORE`） | 元数据向量通道准入下限（只作用于元数据向量候选，不作用于 RRF 分） |
| `lexical_weight` | number，0..5 | 1.0（`LEXICAL_WEIGHT`） | 词法组（名称/标签/路径/摘要关键词）整体缩放，内部比例不变 |
| `metadata_weight` | number，0..5 | 1.0（`METADATA_WEIGHT`） | 元数据向量组（项目/文件）整体缩放 |
| `semantic_weight` | number，0..5 | 1.0（`SEMANTIC_WEIGHT`） | 摘要向量组（项目/文件）整体缩放 |

- 既有 `search_mode`、过滤条件、`page`/`page_size` 全部保留；参数校验失败返回 `422 validation.failed`（`errors` 列字段）；类型/范围/互斥规则在 HTTP 层与 core 双层校验。无 `q` 时检索参数不影响结果，但语法与范围仍校验。
- 只暴露 3 个组权重，不暴露 8 个单通道权重，避免参数膨胀；如需逐通道覆盖可后续扩展。
- 参数语义对照（参考同类项目）：`top_k` ≈ Dify/FastGPT `topK`/RAGFlow `top_n`；`semantic_min_score` ≈ RAGFlow `similarity_threshold`/Dify `score_threshold`；`lexical_weight`/`semantic_weight` ≈ RAGFlow `vector_similarity_weight`/FastGPT `embeddingWeight`（本系统权重语义是按 RRF 的通道权重）；`rrf_k`/`candidate_k` ≈ Qdrant RRF k/prefetch limit。
- 查询参数不写入审计、不写入日志；需要对比参数效果时通过离线/评测脚本显式重放，或在评测中记录参数组合（见 §5）。

### 3.7 审计与错误

- 成功写 `search.execute` allow，resource `{type:"catalog"}`；`reason` 为检索模式（`keyword`/`semantic`/`hybrid`）或 `ok`（无 `q`）；**不记录 `q`、查询参数或响应内容**（保持既有安全与测试语义；设计草案 §3.4 曾提议记录生效参数，实现未采用，见 §8）。
- 嵌入失败写 `search.execute` deny（reason `service.unavailable`）并返回 `503 service.unavailable`，不静默降级为关键词、不返回空结果；`keyword` 模式与无 `q` 不调用 embedding。
- 每次语义检索只嵌入一次查询文本（单条），再加载同模型四类向量；模型/版本/维度不一致的旧向量不参与比较。

## 4. 重嵌入、升级与 reindex

### 4.1 何时重嵌入/重建

原则：**不无条件重建**；数据未更新且向量方案/模型未变时继续使用已有向量。

| 触发 | 重算内容 | 落表 / 行为 |
| --- | --- | --- |
| 接入（ingest）新快照 | 一次批量嵌入：`[项目摘要, 项目元数据(名称+排序标签), 各文件摘要（按 path 排序）…, 各文件路径（同顺序）…]`；≤64 条/批 | 四类表分别写入；与快照切换同事务；失败 503 且不落库；快照 hash 未变直接 `unchanged`，不重嵌入；移除文件保留旧向量；当前模型行先删后插 |
| 项目 patch：仅摘要变化 | 只嵌入新摘要 | 只替换 `project_embeddings`（摘要向量）；元数据向量不动 |
| 项目 patch：仅标签变化 | 只嵌入 `名称 + 排序标签` | 只替换 `project_meta_embeddings`；摘要向量不动 |
| 项目 patch：摘要与标签都变化 | 一次 `EmbedBatched`（摘要在前、元数据在后） | 按位置分别替换 `project_embeddings` 与 `project_meta_embeddings` |
| 文件 patch：仅摘要变化 | 只嵌入新摘要 | 只替换 `file_embeddings`；路径不变，`file_meta_embeddings` 不动 |
| 仅 discoverability 变化 | 不重嵌入 | 只更新发现性字段 |
| 向量方案/模型/索引字段变化 | `center reindex` 全量重建四类向量 | 一次性运行；T22 方案切换需一次性回填 |
| 首次接入/新部署/演示重部署 | ingest 自然生成四类向量 | 无需额外 reindex |

- patch 重嵌入失败 → `503 service.unavailable`，业务字段与向量均不落库、写 deny 审计（与既有事务语义一致）。
- **T22 需一次性回填**：迁移只新增元数据向量表；存量摘要向量仍为旧方案（“名称+标签+摘要”单向量），且模型 `model_id/model_version` 未变，因此升级后若不做重建，旧摘要向量仍会被加载。升级步骤：部署新版本 → 迁移 `0003` → 运行一次 `center reindex`（或重新接入全部项目/重置演示数据）→ 再验证检索。
- **模型/版本升级**：更新 embedding 服务的 `EMBEDDING_MODEL`/`EMBEDDING_MODEL_ID`/`EMBEDDING_MODEL_VERSION` 并重建/重启 embedding 服务后运行 `center reindex`（center 从 embedding 响应读取模型身份）。检索只加载当前 `(model_id, model_version)` 的向量：在重建完成前，向量通道看不到旧模型向量（不会混用），词法/元数据词法仍可用；重建完成后恢复四类向量召回。

### 4.2 `center reindex`

`center reindex`（`src/core/reindex`）用于向量方案或模型变化时的一次性重建：

- 读取全部项目与 `present=true` 文件，按当前摘要/标签/路径重算四类向量；每个项目一次批量嵌入并在一个事务内替换该项目及其当前文件的四类向量（先删该实体旧模型行，再插入当前模型行）。
- 幂等、可重复执行；中途失败返回非零退出码，已提交项目不回滚，重跑即可（不重复写入旧行）。
- 移除文件（`present=false`）保留旧向量，不在重建范围；重新接入时由 ingest 重新生成。
- 运行期间按项目提交：未处理的项目仍使用旧向量（T22 升级场景下即旧方案摘要向量），建议在升级窗口执行并在完成后用评测/冒烟验证，避免把重建中的结果当作最终基线。
- 需要 `DATABASE_URL` 与可达的 `EMBEDDING_URL`；命令会先执行迁移；日志只记录项目/文件计数与进度，不打印摘要/路径内容。容器内运行方式与升级步骤见 [deployment.md](../deployment.md) 第 6.4 节。

## 5. 评测

### 5.1 评测体系

- **演示集回归**：`tests/semantic-recall/queries-demo.json`（56 正例 + 4 反例，`name` 12 / `short` 22 / `natural` 21 / `tag` 1；12 条文件型查询可选标注 `expected_files`，仅文件级参考、不作门禁）。以项目级召回为主，`expected ∪ acceptable` 计命中，`strict` 只认 `expected`。
- **指标**：项目 Recall@1/3/5/10、strict Recall@5、MRR、nDCG@10（二值相关性，BEIR 口径）、候选 Recall@100、零结果率、平均返回数、反例命中、分类别指标；文件级 Recall 可选参考、不作门禁。
- **工具**：`scripts/semantic-recall-eval.py`（纯 live API，经 `./demo.sh eval` 调用）支持 `--search-mode semantic|hybrid|keyword`、`--param key=value`、`--sweep` 单因子扫描（默认扫 `rrf_k`、组权重、`semantic_min_score`、`metadata_min_score`，不扫 `top_k`/`candidate_k`）、`--bootstrap`、`--json-out` 与门禁阈值；指标口径、扫描开关与实测基线以 [docs/semantic-recall.md](../semantic-recall.md) 为准。
- **设计阶段离线原型（演示集）**：摘要-only + 元数据向量 + 路径向量 + 名称/标签/路径词法（最终权重见 §3.1；k=5、`META_FLOOR=0.58`、`SEMANTIC_FLOOR=0.50`）下，hybrid 项目级 Recall@5 100%、hit@1 98.2%、MRR 0.991；semantic Recall@5 100%、hit@1 98.2%；`k` 在 2–61 无差异。演示集很小，只用于回归与参数方向验证，不据此下强结论。
- **演示集 T22 实测基线（2026-12-16，main@9ba374a40）**：semantic 与 hybrid 均为 Recall@5/10 100%、Recall@1 98.2%、候选 Recall@100 100%、零结果 0%、反例命中 1/4；semantic MRR 0.988 / nDCG@10 0.9876，hybrid MRR 0.991 / nDCG@10 0.9891；`招聘数据` 首位招聘面试题库、`FAQ` 命中客服常见问题。详见 [docs/semantic-recall.md](../semantic-recall.md) §5。

### 5.2 公开集：C-MTEB EcomRetrieval（中文主验证）

详见 [public-ecom-benchmark.md](../../.scratch/mvp-v1/notes/public-ecom-benchmark.md) 与 `public-ecom-results.json`；脚本 `scripts/public-recall-eval.py`。

- **数据与协议**：EcomRetrieval 100,902 条商品标题 / 1,000 条查询 / 每条 1 个相关文档；生产同款 `bge-small-zh-v1.5`；BM25 字符 bigram 作为通用词法近似；RRF 各通道 top100、融合 top100；指标 R@1/5/10/100、MRR@10、nDCG@10（BEIR 口径）。
- **协议对齐**：dense + BGE 查询指令 nDCG@10 **55.72**，与 C-MTEB 排行榜 `bge-small-zh-v1.5` EcomRetrieval **55.71** 一致，说明 embedding 链路与协议可信。
- **结果**：

| 方案 | R@5 | R@10 | R@100 | nDCG@10 |
| --- | --- | --- | --- | --- |
| dense（无指令） | 0.650 | 0.732 | 0.892 | 0.5686 |
| dense（BGE 指令） | 0.637 | 0.723 | 0.894 | 0.5572 |
| BM25 bigram | 0.511 | 0.583 | 0.807 | 0.4402 |
| FastGPT 默认（equal RRF k=60） | 0.624 | 0.713 | 0.912 | 0.5341 |
| RAGFlow 权重比（0.7/0.3，k=60） | 0.599 | 0.672 | 0.865 | 0.5101 |
| **校准 RRF（BM25 0.5 / dense 1.0，k=5）** | **0.668** | **0.767** | **0.916** | **0.5819** |

- **结论**：
  1. 校准 RRF 在 R@5/R@10/R@100/nDCG 上均优于 dense 与 BM25；相比 dense：R@5 +1.8pp、R@10 +3.5pp、R@100 +2.4pp、nDCG +1.3pp；候选召回 R@100 91.6% > dense 89.2% > BM25 80.7%。
  2. 通用 BM25 权重高于语义有害（2.0/1.0、0.7/0.3 均降低 R@5/R@10/nDCG）；最佳区间为 BM25 0.4–0.6 × 语义 → 默认摘要关键词 0.5，身份元数据通道才高于语义。
  3. k 需按数据调：每条查询 1 个相关文档时 k=2–5 明显优于 k=60 → 默认 k=5，可查询覆盖。
  4. floor：0.50 对 dense R@100 略损（-0.7pp），混合 RRF 下基本无损；0.45 无损但噪声略增 → 默认 0.50 + 查询覆盖。
  5. 同类项目默认参数在 Ecom 上分化（FastGPT equal RRF 候选召回高、nDCG 低；RAGFlow 关键词重在本数据差）→ 默认值必须按数据标定并可查询覆盖。
- **局限**：Ecom 只有标题文本，无独立 name/tags/path，**元数据通道未在公开集验证**（由演示集与真实语料覆盖）；BM25 为 bigram 近似，而生产摘要关键词为空白 token 子串匹配；1 个相关文档/查询；无 rerank。

### 5.3 补充公开集：BEIR/NFCorpus（背景与权重敏感性）

详见 [public-nfcorpus-benchmark.md](../../.scratch/mvp-v1/notes/public-nfcorpus-benchmark.md)；脚本 `scripts/public-title-recall-eval.py`。

- 3,633 docs / 323 test queries / 12,334 qrels，有 title + 正文，约 1–2 分钟跑完。
- BM25 title+body nDCG@10 **0.3102**（BEIR 公开 BM25 约 **0.325**，协议基本对齐）；生产中文模型 `bge-small-zh` 在英文上 dense nDCG@10 仅 **0.0806**；元数据优先 RRF 在该设置下 nDCG 0.198，低于 BM25；提高 BM25 权重的 RAGFlow 比例（0.7/0.3）为 0.282。
- 结论：**NFCorpus 是英文语料 + 中文模型，语义通道失真，不是元数据优先设计的公平验证**，只用于验证 BM25 基线与“语义弱/语言不匹配时通用词法权重应更高、语义权重更低”的权重敏感性；公开集验收以 Ecom 为主。MIRACL-zh（约 733MB、10 分片、15–30+ 分钟）与 T2Retrieval（无 title、118k 长文）暂不投入；元数据通道正式验证优先用真实中文业务语料（L5），其次再用匹配语言的 title+body 公开集/子集。

### 5.4 真实业务语料（L5）计划

> 当前未完成；真实业务语料到位前，不能宣称领域检索验收通过。

1. **查询集**：目标 150–300 条，`dev`/`holdout`（如 70/30）；只在 `dev` 调参，在 `holdout` 报告并给出 bootstrap 95% CI。类别：`name`、`tag`、`short`、`natural`、`en_abbrev`（英文缩写/标识符，主要考察词法/精确匹配，不承诺英文语义）、`path/file`（可选）、`multi_project`、`negative`；`acceptable` 允许多项目。
2. **指标**：项目级 Recall@1/3/5/10（主）、strict@5、MRR、nDCG@10、候选 Recall@100、零结果率、平均返回、反例命中、分类别指标；消融：单路 → RRF（权重/k 网格）→ floor → 候选深度 → 可选相对截断；对比旧 hybrid（T20/T21）与公开集基线。
3. **门禁建议**：holdout 项目 Recall@5 不低于 baseline；分类别不退化；反例不升高；名称/标签类 top1 不降；公开集不劣于 dense/BM25 基线；演示回归 Recall@5 目标 100%（`./demo.sh eval` 默认门禁 95%，发布前可调至 `--min-recall 1.0`，实测后确认）。
4. **落地步骤**：替换/扩充查询集 → `./demo.sh eval --queries <真实查询集> --bootstrap 1000 --json-out <报告>`（或对应部署的 eval）→ 按结果调整摘要/标签/权重/floors → 改动需同步配置并重跑回归；记录基线、模型版本与日期。

## 6. 限制与未做事项

- **语言范围**：仅中文语义（`bge-small-zh-v1.5`）；**不承诺英文语义召回**，不考虑英文/多语言模型；英文仅保留词法/精确匹配的附带能力。NFCorpus 已证明中文模型在英文上语义很弱，英文场景需另行选型、标定权重并重建索引。
- **不引入 rerank / LLM 重排 / 查询改写 / 多查询扩展**：MVP 先验证多路召回 + 加权 RRF；排序不足时再评估 rerank（Dify/FastGPT 默认关闭；RAGFlow 可选且增加延迟）。
- **不切正文、不做 chunk 级索引**：与“原文不出域、中心只索引描述符”不变量一致；摘要写作质量直接影响召回。
- **不做中文分词**：摘要关键词为空白 token 子串全包含；名称/标签/路径以整串/子串/分段规则匹配。公开集用 BM25 bigram 近似，与生产词法通道不完全等价。
- **无匹配原因字段**：不新增通道明细/分数原因；`matched_by` 只保留 `keyword`/`semantic`/`both`（且仅文件级），调试与参数对比依赖离线评测/响应排序，不靠审计。
- **元数据向量可能带来噪声**：`META_FLOOR` 需按语料标定；文件元数据只用路径，项目名/标签查询不要求命中文件，`matched_files` 可为空；文件级 Recall 不作门禁。
- **公开集覆盖有限**：只有 Ecom 验证了中文 dense/BM25/RRF 权重/k/floor；无描述符元数据公开 benchmark，元数据通道与真实语料需 L5 重标定；演示集过小，不据此下强结论。
- **RRF 不保证优于最佳单路**：需消融与分类别分析（Qdrant 实测 4/5 胜出）；k/权重依赖模型与语料，换模型或语言必须重标定。
- **候选与总量上限**：`candidate_k` 同时限制每通道、融合池与 `total`；`top_k`/`page_size` ≤200；超出部分无法通过分页翻到；`candidate_k` 调大会提高耗时。
- **检索实现未下推到 SQL/向量索引**：当前在 Go 内加载可见项目/文件与同模型向量计算余弦；数据规模增大后需评估 SQL/pgvector 索引侧下推（ADR-0002 后续评估项）。
- **升级重建不自动**：T22 方案切换、模型/版本变化、索引字段变化需手动运行 `center reindex`；重建期间按项目提交可能出现短暂新旧混合；不提供在线无缝切换/双版本并行检索。
- **审计不记录查询参数**：为保持既有安全边界与测试语义，`search.execute` 只记模式/结果；参数复现依赖请求方/评测配置，不依赖审计回放。
- **真实语料 L5 未完成**：当前结论只覆盖演示集离线原型、Ecom 与 NFCorpus；不能宣称领域检索验收通过。

## 7. 参考来源

**开源项目与官方文档**（调研日期 2026-12-15；详细链接与 commit 见 [kb-semantic-recall-research.md](../../.scratch/mvp-v1/notes/kb-semantic-recall-research.md)）：

- RAGFlow：[检索设置与 FAQ](https://github.com/infiniflow/ragflow/blob/main/docs/guides/dataset/notes_and_faqs.md)、[检索测试](https://github.com/infiniflow/ragflow/blob/main/docs/guides/dataset/retrieval_testing.md)；关键词 0.7/向量 0.3 线性加权、阈值 0.2 为综合分、rerank 候选 64。
- Dify：[retrieval_service.py](https://github.com/langgenius/dify/blob/main/api/core/rag/datasource/retrieval_service.py)、[weight_rerank.py](https://github.com/langgenius/dify/blob/main/api/core/rag/rerank/weight_rerank.py)；hybrid 向量阈值置 0、融合后过滤，rerank 默认关。
- FastGPT：[search/utils.ts](https://github.com/labring/FastGPT/blob/main/packages/global/core/dataset/search/utils.ts)、[defaultRecall/index.ts](https://github.com/labring/FastGPT/blob/main/packages/service/core/dataset/search/defaultRecall/index.ts)；加权 RRF（k=60）、候选 100、多向量映射。
- Onyx：[search/constants.py](https://github.com/onyx-dot-app/onyx/blob/main/backend/onyx/tools/tool_implementations/search/constants.py)、[search_utils.py](https://github.com/onyx-dot-app/onyx/blob/main/backend/onyx/tools/tool_implementations/search/search_utils.py)；加权 RRF k=50。
- Haystack：[document_joiner.py](https://github.com/deepset-ai/haystack/blob/main/haystack/components/joiners/document_joiner.py)、[misc.py](https://github.com/deepset-ai/haystack/blob/main/haystack/utils/misc.py)；RRF k=61、召回/MRR/nDCG 评测组件。
- LlamaIndex：[fusion_retriever.py](https://github.com/run-llama/llama_index/blob/main/llama-index-core/llama_index/core/retrievers/fusion_retriever.py)、[DocumentSummaryIndex retriever](https://github.com/run-llama/llama_index/blob/main/llama-index-core/llama_index/core/indices/document_summary/retrievers.py)；摘要索引与 RRF k=60。
- Qdrant：[Hybrid Queries](https://qdrant.tech/documentation/search/hybrid-queries/)、[How to Tune Hybrid Search](https://qdrant.tech/documentation/search-tuning/how-to-tune-hybrid-search/)；RRF k 默认 2、按相关文档数选 k、权重与 held-out 调参。
- Weaviate：[Hybrid Search](https://docs.weaviate.io/weaviate/concepts/search/hybrid-search)、[BM25](https://docs.weaviate.io/weaviate/search/bm25)；属性 boost、向量分量阈值、融合分无统一阈值。
- Milvus：[Reranking](https://milvus.io/docs/reranking.md)；RRFRanker k=60。
- RRF 论文：Cormack, Clarke, Büttcher, *Reciprocal Rank Fusion outperforms Condorcet and individual Rank Learning Methods* (SIGIR 2009)，[PDF](https://plg.uwaterloo.ca/~gvcormac/cormacksigir09-rrf.pdf)。
- BEIR：Thakur et al., *BEIR: A Heterogeneous Benchmark for Zero-shot Evaluation of Information Retrieval Models* (NeurIPS 2021)，[arXiv:2104.08663](https://arxiv.org/abs/2104.08663)。
- C-MTEB / C-Pack：[C-MTEB README](https://github.com/FlagOpen/FlagEmbedding/blob/master/research/C_MTEB/README.md)、[C-Pack 论文](https://arxiv.org/abs/2309.07597)（EcomRetrieval nDCG@10 榜单基线）。

**本仓库文档与证据**：

- 设计输入与公开集证据：[语义召回设计草案](../../.scratch/mvp-v1/notes/semantic-recall-design.md)、[EcomRetrieval 评测](../../.scratch/mvp-v1/notes/public-ecom-benchmark.md)（原始结果 `public-ecom-results.json`）、[NFCorpus 补充验证](../../.scratch/mvp-v1/notes/public-nfcorpus-benchmark.md)（原始结果 `public-nfcorpus-results.json`）、[开源调研](../../.scratch/mvp-v1/notes/kb-semantic-recall-research.md)。
- 评审与决策：[ADR-0002 PostgreSQL 与 pgvector](../adr/0002-postgres-and-vector-search.md)、[ADR-0008 自带 embedding 服务](../adr/0008-feedstock-own-embedding-service.md)、[ADR-0009 描述符多向量与加权 RRF](../adr/0009-descriptor-multivector-rrf-recall.md)。
- 实现与评测：[catalog-search.md](../catalog-search.md)、[semantic-recall.md](../semantic-recall.md)、[embedding-eval.md](../embedding-eval.md)、[deployment.md](../deployment.md)。

## 8. 与设计草案的差异（以代码为准）

批准草案（`.scratch/mvp-v1/notes/semantic-recall-design.md`）在实现期由代码定稿了以下细节，正式口径以本文与代码为准：

1. **审计不记录查询参数**：草案 §3.4 提议“审计 `search.execute` 记录生效参数”；实现为保持既有安全边界与测试语义，`reason` 仍只记模式/`ok`，不记录 `q` 与任何查询参数。
2. **名称通道精确/子串同权重**：草案 §3.1 写“2.5（精确）；子串按 2.0 档”；实现为名称通道统一 2.5，精确（2）/子串（1）只用于通道内排序与最终并列层次，不改权重。标签/路径同理，tier 仅作排序与并列依据。
3. **摘要关键词的文本范围与匹配方式**：草案表写“项目/文件摘要关键词（BM25/现有关键词逻辑）”“多 token 查询按全包含/覆盖率”；实现为空白 token 全包含子串匹配（无 BM25、无覆盖率阈值），且项目侧文本沿用 `ProjectSearchText(name, summary, tags)`（名称 + 标签 + 摘要），文件侧为文件摘要。该低权重通道因此也可能命中名称/标签，但不替代名称/标签通道的权重与档位。
4. **`candidate_k` 同时约束融合池与 `total`**：草案表述为“各通道 topK=100；融合池 topK=100”；实现由同一个 `candidate_k` 控制每通道候选深度、融合池与截断后的 `total`（默认 100，范围 1..500）。
5. **`top_k` 与 `page` 的组合**：实现允许 `top_k` 与 `page=1` 同用，拒绝与 `page_size` 同用及与 `page>1` 同用；`top_k` 生效时响应 `page=1`、`page_size=top_k`。
6. **`center reindex` 的替换范围**：按项目/文件清理其旧模型行后写入当前模型四类向量；移除文件（`present=false`）不重建、保留旧向量；不提供跨模型并行保留或在线切换。
