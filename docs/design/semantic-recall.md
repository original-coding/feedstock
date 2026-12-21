# 语义召回设计：描述符多向量、加权 RRF 与中文词法

> 状态：已实现 · 2026-12-18
> 决策记录：[ADR-0009 描述符多向量与加权 RRF](../adr/0009-descriptor-multivector-rrf-recall.md) · [ADR-0012 混合检索词法与融合质量](../adr/0012-hybrid-retrieval-quality.md)
> 业务规则：[docs/current.md](../current.md) · 实现说明：[docs/catalog-search.md](../catalog-search.md) · 召回评测：[docs/semantic-recall.md](../semantic-recall.md)
> 接口事实源：[spec/openapi/center-v1.yaml](../../spec/openapi/center-v1.yaml)（`POST /api/v1/search`）

本文说明语义召回的设计：为什么把描述符拆成摘要向量与元数据向量、8 个召回通道如何加权融合、中文词法归一化与摘要关键词如何工作、查询参数与阈值语义、重嵌入与数据生命周期，以及评测结论与限制。实现以 `src/core/search/{search,retrieval,lexical,summary_keyword}.go`、`src/core/ingest`、`src/core/catalog` 与迁移 `src/core/migrations/0001_init.sql` 为准。

## 1. 目标与范围

- **检索单元 = 描述符（chunk）**：项目描述符（名称、标签、摘要）与文件描述符（路径、摘要）。不切正文、不索引原文内容；原文仍留在数据源域。
- **两向量 + 词法信号**：摘要只进摘要向量；名称、标签、路径作为独立身份元数据信号（元数据向量 + 词法），不再拼接进摘要向量；摘要关键词使用字段隔离的 CJK 二元 n-gram 覆盖 + BM25。
- **召回优先、身份优先**：相关描述符必须能被匹配；名称/标签/路径等身份元数据通道权重高于摘要语义；通用摘要关键词权重低于摘要语义（按公开集校准）。
- **项目级命中即可**：查询命中项目描述符即返回项目卡片，不要求同时命中项目下的文件；`matched_files` 仅在文件自身通道命中时返回，可以为空；文件级召回不作为门禁。
- **响应字段保持不变是当前设计**：响应为项目卡片 + `matched_files`；`matched_by` 沿用 `keyword`/`semantic`/`both`，不新增匹配原因字段；可见性、权限、过滤、分页、访问状态与审计边界不变。查询参数全部可选，缺省使用系统默认值。
- **确定性中文词法**：查询与文本统一 NFKC/空白/标点归一化与 token 切分；名称/标签/路径要求多 token 覆盖并限制反向包含；摘要关键词使用 CJK 二元 n-gram 覆盖 + BM25。不引入词典/统计中文分词、外部搜索服务或新模型；词法规则不落库，在查询时基于可见描述符实时计算。
- **产品决定**：当前**仅中文语义**（默认模型 `BAAI/bge-small-zh-v1.5`），不考虑英文语义、不承诺英文语义召回；查询时可传相关参数，缺省使用系统默认；文件元数据只用文件自身信息（路径）；不保留旧版本/旧数据兼容，切换向量方案或模型时重置数据卷并重新接入。
- **MVP 不引入**：rerank/LLM 重排、LLM 查询改写/多查询扩展、正文 chunk、词典/统计中文分词。

## 2. 索引模型

### 2.1 四类向量与词法信号

| 描述符 | 摘要向量 S（文本 → 表） | 元数据向量 M（文本 → 表） | 身份词法信号 | 摘要关键词信号 |
| --- | --- | --- | --- | --- |
| 项目 | `project.Summary` → `project_embeddings` | `model.ProjectMetadataText(name, tags)`：名称 + 排序后的标签（空格分隔），按行连接 → `project_meta_embeddings` | 项目名称、项目标签 | 项目名称、各标签、项目摘要（按字段隔离） |
| 文件 | `file.Summary` → `file_embeddings` | `model.FileMetadataText(path)`：文件路径本身 → `file_meta_embeddings` | 完整路径、文件名、去扩展名文件名、目录分段 | 文件摘要 |

要点：

- 摘要向量**只由摘要原文**生成，不把名称/标签/摘要拼成单一向量；名称/标签作为项目元数据向量与身份词法信号，路径作为文件元数据向量与路径词法信号。文件元数据只用文件自身路径，不拼项目名/标签。
- **摘要关键词信号不参与向量生成**：项目侧读取名称、各标签与摘要，文件侧只读取文件摘要；字段分别归一化并用分隔符隔离（见 3.2），避免跨字段拼出子串或二元组。
- 向量模型身份为 `model_id + model_version + dimension`；查询和索引只比较同模型同版本的向量，维度不符或无法解析的行被跳过，不混用（见 `search.loadEmbeddings`）。
- 迁移 `0001_init.sql` 定义四张向量表：`project_embeddings`、`file_embeddings`、`project_meta_embeddings`、`file_meta_embeddings`；元数据向量表主键分别为 `(project_id, model_id, model_version)` / `(file_id, model_id, model_version)`，含 `dimension`、`embedding vector`、`updated_at`，随项目/文件级联删除；摘要向量存放于 `project_embeddings` / `file_embeddings`。
- 写入语义（接入、patch）均为“每个项目/文件在当前模型下各表一条”：先删除该实体在对应表的非当前模型版本行再插入当前模型行；移除文件（`present=false`）保留其向量行、不参与检索、不阻塞后续重接入。

### 2.2 摘要与标签写作规范

摘要、标签、项目/文件命名与路径的完整写作与治理规范见 [数据治理规范](../data-governance.md)，本节不再重复。与召回直接相关的技术事实：

- 项目摘要原文只进入项目摘要向量；项目名称与排序后的标签进入项目元数据向量与名称/标签词法；文件摘要与文件路径分别进入摘要/元数据向量与对应词法通道（见 2.1、3.1）。
- 摘要关键词通道在项目侧读取名称、各标签与摘要（按字段隔离），在文件侧读取文件摘要；字段的覆盖度（主题、对象、别名/同义说法、典型查询意图）直接影响召回。
- 未命中时先按规范核对名称、标签、摘要与路径是否覆盖查询意图，再按 [召回评测](../semantic-recall.md) 的评测口径判断是否需要调整检索参数；不要靠堆砌关键词或改默认参数掩盖描述符覆盖问题。

## 3. 召回与融合

### 3.1 通道、权重与模式

8 个通道经加权 RRF 融合，默认权重按公开集与演示集校准（`src/core/search/retrieval.go` 的 `channelSpecs`）：

| # | 通道 | 分组 | 信号 / 命中条件 | 默认权重 w | semantic | keyword | hybrid（默认） |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 1 | 名称词法 | 词法 | 查询与项目名称归一化/compact 全等（tier 2）；全部查询 token 出现在名称中（tier 1）；不做反向包含 | 2.5 | ✅ | ✅ | ✅ |
| 2 | 标签词法 | 词法 | 标签全等（tier 2）；查询是标签子串、全部查询 token 被标签集合覆盖（可跨标签），或短关键词查询包含标签（tier 1） | 2.0 | ✅ | ✅ | ✅ |
| 3 | 路径词法 | 词法 | 完整路径/文件名/去扩展名/目录分段全等（tier 2）；查询子串（忽略空白/标点/全半角/大小写）或全部 token 出现在路径中（tier 1）；不做反向包含 | 1.5 | ✅ | ✅ | ✅ |
| 4 | 摘要关键词 | 词法 | 项目侧=名称+各标签+摘要、文件侧=文件摘要（按字段隔离）；查询 token 全部被覆盖：精确覆盖 tier 1 / CJK 模糊 n-gram 覆盖 tier 0；BM25 排序 | 0.5 | ❌ | ✅ | ✅ |
| 5 | 项目元数据向量 | 元数据向量 | 项目 `名称+标签` 向量 cosine ≥ 元数据准入下限 | 1.5 | ✅ | ❌ | ✅ |
| 6 | 文件元数据向量 | 元数据向量 | 文件 `路径` 向量 cosine ≥ 元数据准入下限 | 1.2 | ✅ | ❌ | ✅ |
| 7 | 项目摘要向量 | 摘要向量 | 项目摘要向量 cosine ≥ 语义准入下限 | 1.0 | ✅ | ❌ | ✅ |
| 8 | 文件摘要向量 | 摘要向量 | 文件摘要向量 cosine ≥ 语义准入下限 | 0.8 | ✅ | ❌ | ✅ |

权重关系（经公开集校准，见第 5 节）：

- **描述符身份元数据**（名称 2.5、标签 2.0、路径 1.5、项目元数据向量 1.5、文件元数据向量 1.2）均高于**摘要语义**（项目 1.0、文件 0.8），满足“元数据/词法排序权重高于语义本身”。
- **通用摘要关键词**默认 0.5，低于摘要语义：EcomRetrieval 上通用 BM25 权重高于语义（0.7/0.3、2.0/1.0）会降低 R@5/R@10/nDCG；最佳区间为 BM25 0.4–0.6 × 语义。RAGFlow 默认 keyword 0.7/vector 0.3 是其自有评分尺度下的选择，不具跨数据集普适性。
- 若业务上坚持“所有词法都高于语义”，可通过查询参数调高 `lexical_weight`；默认值按公开数据校准为 0.5。
- 查询参数按**组**缩放（词法 / 元数据向量 / 摘要向量），内部通道比例不变；组权重为 0 时该组不贡献分数、不能单独使结果命中（可用于消融验证）。
- 名称/标签/路径的精确档位（2/1）与摘要关键词的档位（1/0）不改通道权重，只影响通道内排序与最终并列层次（见 3.2、3.3）。

模式：

| 模式 | 启用通道 | 是否调用 embedding |
| --- | --- | --- |
| `semantic` | 名称/标签/路径词法 + 4 个向量通道（不含摘要关键词） | 是 |
| `keyword` | 名称/标签/路径词法 + 摘要关键词 | 否 |
| `hybrid`（默认） | 全部 8 个通道 | 是（无 `q` 时不调用） |

无 `q`（缺失或 `TrimSpace` 后为空）时忽略 `search_mode` 与全部检索参数，按 `updated_at` 降序、`project_id` 升序返回；`search_mode` 与查询参数的语法/范围仍会被校验。

### 3.2 词法归一化与匹配规则

实现位于 `src/core/search/lexical.go`（归一化、切分、名称/标签/路径匹配）与 `src/core/search/summary_keyword.go`（摘要关键词 n-gram 覆盖、BM25 与分档）。查询与文本使用同一套归一化与 token 切分；不做词典/统计中文分词。

**归一化与切分**

- 统一流程：NFKC 全半角归一 → 小写 → Unicode 空白折叠为单个空格并去首尾（`normalizeText`）；空白、标点、连字符等作为分隔符。
- `compact` 文本去掉空白与标点、保留 CJK、字母、数字与下划线（`compactText`），用于忽略空格/标点/全半角差异的匹配；`token` 切分把 CJK 连续片段与拉丁/数字/下划线词分开（`tokenizeText`），token 首尾下划线裁剪。示例：`2024年Q4收入周报` → `2024`、`年`、`q4`、`收入周报`；`ＦＡＱ` 与 `faq` 归一后一致。
- CJK token 在 `compact` 文本中匹配；拉丁/数字/下划线 token 在归一化文本中匹配（不跨分隔符拼接）。
- 纯标点查询（无 token）在名称/标签/路径词法只允许全等匹配，摘要关键词不命中。

**名称 / 标签 / 路径**

- **名称词法**：归一化或 compact 与项目名称全等为 tier 2；全部查询 token 均出现在名称中为 tier 1；不做“名称包含于长查询”的反向匹配，避免自然语言长查询因包含短名称误召回。
- **标签词法**：任一标签归一化或 compact 全等为 tier 2；查询是标签子串、全部查询 token 被标签集合覆盖（可跨标签），或短关键词查询包含标签为 tier 1。反向包含仅限**无空白/标点分隔且 ≤8 rune** 的查询，且标签长度 ≥2 rune；多词/含标点/长查询不做反向包含，避免长查询因包含短标签误召回（交给向量/摘要关键词通道）。
- **路径词法**（文件级）：完整路径、文件名、去扩展名文件名或任一路径分段归一化/compact 全等为 tier 2；查询子串（归一化或 compact，忽略空格/标点/全半角/大小写）或全部查询 token 出现在路径中为 tier 1；不做路径反向包含。示例：`收入周报` → `收入/周报.md`；`编码 规范` / `规范 编码` → `规范/编码规范.md`；`客户/案例` / `客户 案例` → `客户/案例复盘.md`。
- 名称/标签/路径通道无独立打分，按档位、`updated_at` 与标识排序；精确档位仍为 2/1，通道权重固定为 2.5/2.0/1.5。
- 路径词法与查询参数 `path` 的精确过滤不同：后者仍是大小写敏感的可见文件路径子串过滤（见 [catalog-search.md](../catalog-search.md)）。

**摘要关键词（仅 `keyword`/`hybrid`）**

- **文本与字段隔离**：项目侧按字段读取名称、每个标签、摘要；文件侧只读取文件摘要。各字段分别归一化/compact 后用换行/NUL 分隔（`newSummaryDoc`），避免跨字段拼出子串或二元组。名称/标签命中也会进入该低权重通道。
- **覆盖语义**：查询全部 token 必须被文本覆盖；空 token 集不命中。拉丁/数字/下划线 token 与 1–3 字 CJK token 要求精确子串；≥4 字 CJK token 在精确子串不成立时允许 CJK 二元 n-gram 覆盖，需同时满足：
  - 至少 `summaryFuzzyMinMatchedBigrams=2` 个不同二元组命中；
  - 去重二元组覆盖率 ≥ `summaryFuzzyMinCoverage=0.40`；
  - 命中同时落在查询前半/后半，且首或尾二元组命中；
  - token 长度 ≤ `summaryFuzzyMaxRunes=128`；超过 128 rune 的 CJK token 只允许精确匹配。
  该约束用于抑制只共享常见后缀/中间片段的误召回（如 `客服常见问题` 不因 `常见问题` 命中 `财务报销指南`）。
- **分档**：全部 token 精确覆盖为 tier 1（沿用既有摘要关键词档位）；出现 n-gram 覆盖为 tier 0（通道内排在精确档之后，不参与最终精确层次并列；命中仍计入 `keyword` 词法信号，`matched_by` 仍为 `keyword`）。
- **打分**：BM25 词频饱和 + 通道语料内 IDF；`bm25K1=1.2`，**长度归一化 `b=0`**（不做文档长度惩罚），使相同词频的精确命中保持按 `updated_at` 并列。查询词项为 CJK 去重二元组（单字取单字）+ 拉丁/数字整词，按排序后的词项顺序累加，结果可复现。通道语料为当前请求中通过可见性与项目级精确过滤的项目（项目侧），以及这些项目的可见文件（文件侧）。
- **通道内排序（所有通道统一）**：档位降序 → 通道分降序（摘要关键词为 BM25 分；名称/标签/路径无独立分；向量为 cosine）→ `updated_at` 降序 → 项目 `project_id`（再 `name`）或文件 `project_id`、`path` 升序。每通道只保留前 `candidate_k` 名。

### 3.3 融合公式、候选深度与下限

```text
score(project) = Σ_c  w_c / (k + rank_c(project))
```

- `k` = `RRF_K`，默认 **5**（范围 1..1000，可由 `rrf_k` 覆盖）。Qdrant/FastGPT 等多用 60，但 EcomRetrieval 与演示集显示：每条查询相关文档少时 k=2–5 更优，k=60 明显降低 R@5/R@10；k 需按数据调。`rank` 从 1 开始。
- **候选深度**：每个通道最多保留前 `candidate_k` 名（默认 **100**，范围 1..500）；融合后的候选列表也截断到 `candidate_k` 条；最终返回条数由 `page`/`page_size` 或 `top_k` 决定（上限 200）。因此响应 `total` 为融合池截断后的候选数。
- **向量准入下限**只作用于对应向量通道的候选（`cosine >= 下限`），**绝不把 cosine 阈值套到 RRF 分上**：
  - `METADATA_MIN_SCORE=0.58`（`metadata_min_score`）：元数据向量通道（项目 `名称+标签`、文件 `路径`）。默认值用于抑制元数据向量噪声（如演示语料中查询 `回款` 的元数据最高 cosine 约 0.458）。
  - `SEMANTIC_MIN_SCORE=0.50`（`semantic_min_score`）：摘要向量通道（项目摘要、文件摘要）。演示集校准值；Ecom 相关文档 6.8% cosine <0.50，dense-only 加 floor 0.50 时 R@100 -0.7pp、R@10 不变，混合 RRF 下基本无损；可下调，真实语料需重标定。
- **名称/标签/路径词法与摘要关键词命中不受下限影响**（含摘要关键词精确与模糊命中），但同样受每通道候选深度 `candidate_k` 限制（按名次取前 `candidate_k`）。
- **无结果**仅当在启用且权重 >0 的通道中，没有任何名称/标签/路径词法命中、也没有摘要关键词命中（`keyword`/`hybrid`，含精确与模糊），且没有达到下限的向量候选时出现；不设 RRF 绝对分阈值，也不做默认相对截断。
- **最终项目排序**：RRF 分降序 → 精确层次（`exactTier`：项目自身或任一文件在词法通道命中的最高档位，2 > 1；摘要关键词模糊档 0 不抬升）→ 项目 `updated_at` 降序 → `project_id` 升序，保证确定性。

### 3.4 项目聚合与文件命中

- **项目卡片分数**：每个通道取“项目自身或任一文件”的最佳名次，即 `rank_c(project) = min(rank_c(project), min_files rank_c(file))`，再代入 RRF；避免同一项目的多个文件命中被重复叠加放大。仅有项目自身候选的通道（名称/标签/项目元数据向量/项目摘要向量）只用项目自身名次。
- **文件级通道**：路径词法、摘要关键词（文件摘要）、文件元数据向量、文件摘要向量。文件只参与这四类通道；文件命中会以其名次参与项目聚合，使项目进入候选。
- **`matched_files`**：只包含自身通道有命中的可见文件；仅项目侧通道（名称/标签/项目元数据向量/项目摘要向量）命中不会列出文件（文件摘要关键词命中属于文件自身通道）。文件按自身 RRF 分降序 → 精确层次（`exactTier`，2 > 1；摘要关键词模糊档 0 不抬升）→ `updated_at` 降序 → `path` 升序；`snippet` 为摘要前 200 个 rune（超出加 `…`）。
- **项目级命中即可**：名称/标签命中只命中项目本身，项目卡片出现且 `matched_files` 可为空；不要求匹配项目内文件。
- **`matched_by`**（仅 `matched_files` 上的字段）：词法命中（含摘要关键词精确/模糊）→ `keyword`；向量命中 → `semantic`；两者都有 → `both`。不新增匹配原因/通道明细字段。
- 项目候选判定：任一启用通道（权重 >0）中项目自身或文件获得名次，或存在有命中文件，即进入融合；否则不返回。

### 3.5 过滤、可见性与访问状态

保持既有语义不变（详见 [catalog-search.md](../catalog-search.md)）：

- 先做可见性（`hidden`/`restricted`、无可见文件项目规则、owner/admin 例外）与精确条件 AND 过滤（连接器、标签、密级、项目名、路径、更新时间），再计算启用的通道；隐藏或不可见项目/文件不参与任何通道。
- `access_status` 过滤在匹配后判定：有 `q` 时只考虑 `matched_files`，项目级命中且 `matched_files` 为空时带 `access_status` 过滤会被排除；无 `q` 时考虑可见文件。有 `q` 且不带该过滤、`matched_files` 为空时，`access_summary` 回退到调用者可见的 present 文件。`classification`/`path` 过滤始终基于可见 present 文件集合。
- 可见性与过滤是硬边界：查询参数只影响召回/排序，不影响可见性、权限与条数上限；`candidate_k` 上限 500、`top_k` 上限 200。

### 3.6 查询参数

`POST /api/v1/search` 提供以下可选查询参数（全部可缺省；缺省读系统默认/env；仅影响本次请求；不新增响应字段）。参数定义与生成物以 `spec/openapi/center-v1.yaml` 为准：

| 参数 | 类型 / 范围 | 默认（env） | 说明 |
| --- | --- | --- | --- |
| `top_k` | int，1..200 | 无（走 `page_size`；默认页大小 20） | 最终返回项目数（单页）；设置后 `page=1`、`page_size=top_k`。与 `page_size` 互斥，且不能与 `page > 1` 同用（`page=1` 可同用）；`total` 仍为融合候选数。未传时沿用 `page`/`page_size` 分页 |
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

- 成功写 `search.execute` allow，resource `{type:"catalog"}`；`reason` 为检索模式（`keyword`/`semantic`/`hybrid`）或 `ok`（无 `q`）；**不记录 `q`、查询参数或响应内容**（与 [docs/current.md](../current.md) 及既有安全边界一致）。
- 嵌入失败写 `search.execute` deny（reason `service.unavailable`）并返回 `503 service.unavailable`，不静默降级为关键词、不返回空结果；`keyword` 模式与无 `q` 不调用 embedding。
- 每次语义检索只嵌入一次查询文本（单条），再加载同模型四类向量；模型/版本/维度不一致的向量不参与比较。

## 4. 重嵌入与数据生命周期

### 4.1 何时重嵌入

原则：**不无条件重新嵌入**；数据未更新且向量方案/模型未变时继续使用已有向量。词法匹配、摘要关键词与 BM25 在查询时基于当前可见描述符实时计算，不写入向量表；调整词法规则、BM25 常量或默认排序参数不需要重嵌入或重建索引，重新部署即可生效。

| 触发 | 重算内容 | 落表 / 行为 |
| --- | --- | --- |
| 接入（ingest）新快照 | 一次批量嵌入：`[项目摘要, 项目元数据(名称+排序标签), 各文件摘要（按 path 排序）…, 各文件路径（同顺序）…]`；≤64 条/批 | 四类表分别写入；与快照切换同事务；失败 503 且不落库；快照 hash 未变直接 `unchanged`，不重嵌入；移除文件保留其向量行；当前模型行先删后插 |
| 项目 patch：仅摘要变化 | 只嵌入新摘要 | 只替换 `project_embeddings`（摘要向量）；元数据向量不动 |
| 项目 patch：仅标签变化 | 只嵌入 `名称 + 排序标签` | 只替换 `project_meta_embeddings`；摘要向量不动 |
| 项目 patch：摘要与标签都变化 | 一次 `EmbedBatched`（摘要在前、元数据在后） | 按位置分别替换 `project_embeddings` 与 `project_meta_embeddings` |
| 文件 patch：仅摘要变化 | 只嵌入新摘要 | 只替换 `file_embeddings`；路径不变，`file_meta_embeddings` 不动 |
| 仅 discoverability 变化 | 不重嵌入 | 只更新发现性字段 |
| 首次接入/新部署/演示重部署 | ingest 自然生成四类向量 | 新部署直接使用当前 schema（四张向量表均在 `0001_init.sql`），无需额外工具 |
| 向量方案/模型/版本/索引字段变化 | 不提供原地重建工具 | 重置数据卷并重新接入（见 4.2） |

- patch 重嵌入失败 → `503 service.unavailable`，业务字段与向量均不落库、写 deny 审计（与既有事务语义一致）。
- **无历史兼容/无回填工具**：当前版本按全新数据/全新 schema 设计，不保留旧版本/旧数据兼容，不提供旧数据迁移、回填或兼容读取；`center` 不提供重建或回填子命令。
- **模型/版本隔离**：检索只加载当前 `(model_id, model_version)` 且维度一致的向量；其他模型/版本的向量不参与比较、不混用。
- **换模型或向量方案**：更新 embedding 服务配置并重建/重启后，重置数据卷并重新接入（或清空索引后重新接入）；不提供原地重建、在线双版本并行或无缝切换。步骤见 [deployment.md](../deployment.md) 第 6.4 节。

### 4.2 重置与重新接入

- 当前版本不提供重建、回填或旧数据兼容读取；四张向量表在当前 `0001_init.sql` 中一次建好，新部署直接使用当前 schema。
- 向量方案、embedding 模型/版本或索引字段变化时：更新 embedding 服务配置并重建/重启，重置数据卷（或清空索引），再按接入流程重新接入全部项目。重接入时由 ingest 按当前模型生成四类向量。
- 重置期间旧数据不再保留；不提供跨模型并行保留、在线双版本或无缝切换。`scripts/demo.sh` / `scripts/demo-up.sh` 会重置演示数据并重新接入。
- 仅调整词法规则、摘要关键词算法、BM25 常量或默认排序参数时，无需重置数据卷或重嵌入；重新部署新版本即可。若同时变更向量方案/模型，仍按上条处理。

## 5. 评测与结论

> 查询集、指标定义、运行命令、逐项数据与冻结门禁以 [召回评测](../semantic-recall.md) 为准；查询集构造与使用纪律见 [tests/semantic-recall/README.md](../../tests/semantic-recall/README.md)。本节只保留与设计决策相关的结论与边界。

### 5.1 评测体系与查询集

- **三套合成演示语料查询集**（`scripts/seed-demo.py` 的 12 个项目 / 29 个文件）：`queries-demo.json`（56 正例 + 4 反例，回归）、`queries-challenge.json`（58 正例 + 10 反例，开发反馈）、`queries-holdout.json`（39 正例 + 10 反例，仅最终判定、不参与调参）；三集查询文本不重复，详见 [tests/semantic-recall/README.md](../../tests/semantic-recall/README.md)。
- **指标**：项目级 Recall@1/3/5/10、strict Recall@5、MRR、nDCG@10（二值相关性，BEIR 口径）、候选 Recall@100、零结果率、平均返回数、反例命中、分类别指标；文件级 Recall 可选参考、不作门禁。
- **工具**：`scripts/semantic-recall-eval.py`（纯 live API，可经 `./demo.sh eval` 调用）支持 `--search-mode semantic|hybrid|keyword`、`--queries`、`--param`、`--sweep`、`--no-sweep`、`--bootstrap`、`--json-out` 与门禁阈值；指标口径、扫描开关与实测基线以 [docs/semantic-recall.md](../semantic-recall.md) 为准。
- **公开集**：EcomRetrieval（中文标题）用于权重/k/floor 校准与默认参数对照；NFCorpus（英文 + 中文模型）仅作背景与权重敏感性；真实业务语料（L5）未完成。

### 5.2 当前结果与默认值结论

- **当前有效基线**（不传检索参数，`candidate_k=100&page_size=100`；完整表格见评测文档 §5.1）：
  - demo semantic/hybrid：Recall@5 100%、MRR 0.9881/0.9911、nDCG@10 0.9876/0.9891、反例 1/4（1）；
  - challenge semantic/hybrid：Recall@5 100%、MRR 0.8411/0.8540、nDCG@10 0.8769/0.8843、反例 8/10（36）；
  - holdout 两模式：Recall@5 100%、MRR 0.9274、nDCG@10 0.9452、反例 7/10（19）；bootstrap 95% CI：MRR 0.8547–0.9829、nDCG@10 0.8903–0.9872。
- **词法/摘要关键词改进结论**：纯词法 `keyword` 模式在三集 Recall@5 分别提升 3.6/8.6/5.1pp，且反例命中未增加；`semantic`/`hybrid` 在 demo 与 holdout 与基线持平，challenge hybrid 的 R@1 72.4%→74.1%、R@3 96.6%→98.3%、MRR 0.8440→0.8540、nDCG@10 0.8792→0.8843，反例命中与返回条数不变。逐项对照与 `keyword` 模式数据见评测文档 §5.1、§5.2。
- **冻结门禁**：demo `--min-recall 1.0 --max-negative-hits 2`；challenge `--min-recall 1.0 --max-negative-hits 8`（R@1/MRR/nDCG@10 不低于当前基线）；holdout `--min-recall 1.0 --max-negative-hits 7 --bootstrap 1000`（R@1/MRR/nDCG@10 不低于当前基线并报告 CI）。公开集门槛：R@5 ≥0.668、R@10 ≥0.767、R@100 ≥0.916、nDCG@10 ≥0.5819。
- **默认值保持**：`rrf_k=5`、`candidate_k=100`、`semantic_min_score=0.50`、`metadata_min_score=0.58`、三组权重 1.0；`src/core/app/config.go`、`docker/compose.yaml`、`scripts/dev-up.sh` 三处一致。参数扫描依据见评测文档 §5.5：候选改动不依赖默认变更即可在挑战集 hybrid 取得排序收益且反例未恶化；有收益的单因子变体在公开集或其他语料上有取舍（如 `rrf_k=2` 在 Ecom 的 R@10 轻微下降、`metadata_min_score` 在 0.55–0.62 非单调且 Ecom 无元数据通道可验证），避免用合成集单因子最优点替换基于公开集与演示集校准的默认值。
- **EcomRetrieval**：校准 RRF（BM25 0.5 / dense 1.0，k=5）R@5 0.668、R@10 0.767、R@100 0.916、nDCG@10 0.5819，R@5/R@10/R@100/nDCG@10 均未回退，且仍优于 dense 与 BM25 基线。Ecom 由既有离线脚本评测（自带字符 bigram BM25 与缓存向量），不经过中心新词法/摘要关键词通道，且只有商品标题、无独立名称/标签/路径字段，无法验证元数据通道与多 token 身份匹配；结果只用于确认默认参数与既有融合校准未回退，**新代码对 Ecom 的直接影响未做 live 重测**（列为剩余风险）。
- **L5 未完成**：以上为合成演示语料与 Ecom 公开标题集上的结论，不构成真实业务语料（L5）领域验收；真实语料到位后需按 §5.4 重新划分、重标定并重跑。

### 5.3 公开集 EcomRetrieval 与 NFCorpus

- **Ecom 协议与结果**：100,902 条商品标题 / 1,000 条查询；生产同款 `bge-small-zh-v1.5`；协议对齐 C-MTEB 榜单（dense + BGE 指令 nDCG@10 55.72）；BM25 字符 bigram 为通用词法近似；校准 RRF 的 R@5/R@10/R@100/nDCG@10 为 0.668/0.767/0.916/0.5819，优于 dense 与 BM25。明细见 [docs/semantic-recall.md](../semantic-recall.md) §6.1。
- **结论**：描述符身份元数据权重高于摘要语义；通用摘要关键词默认 0.5 低于摘要语义；k=5 与 floor 0.50 按 Ecom 与演示集校准；默认参数可按请求覆盖并需按语料重标定。
- **边界**：Ecom 只有标题文本，无独立名称/标签/路径，元数据通道未在公开集验证；离线脚本的 BM25（`k1=1.5, b=0.75`）与生产摘要关键词通道（CJK 二元 n-gram 覆盖 + `k1=1.2, b=0`）不等价，不用于验证新词法实现；1 个相关文档/查询、无 rerank。
- **NFCorpus**：3,633 docs / 323 queries / 12,334 qrels；BM25 title+body nDCG@10 0.3102 与 BEIR 公开 BM25 基本对齐；中文模型在英文上语义很弱（dense 0.0806），元数据优先 RRF 0.198 低于 BM25，RAGFlow 比例 0.282。仅用于验证“语义弱/语言不匹配时通用词法权重应更高、语义权重更低”的权重敏感性，不是元数据优先设计的公平验证，不纳入验收门禁。

### 5.4 真实业务语料（L5）计划

> 当前未完成；真实业务语料到位前，不能宣称领域检索验收通过。完整评测方法、命令与门禁见 [docs/semantic-recall.md](../semantic-recall.md) §7。

1. **查询集与划分**：目标 150–300 条；按项目/用户/场景分层划分 `dev`/`holdout`（约 70/30）；只在 `dev` 调参，`holdout` 只做最终报告与门禁。类别覆盖 `name`、`tag`、`short`、`natural`、`en_abbrev`、`path/file`（可选）、`multi_project`、`negative`；`acceptable` 允许多项目。
2. **指标与消融**：项目级 Recall@1/3/5/10、strict@5、MRR、nDCG@10、候选 Recall@100、零结果、平均返回、反例与分类别；消融单路 → RRF → floor → 候选深度；对比公开集 dense/BM25 基线。
3. **门禁与重标定**：holdout 项目 Recall@5 不低于基线、分类别不退化、反例不升高、名称/标签类 top1 不降；当前合成集冻结门禁只作参考，L5 需在 dev 阶段重新冻结；真实语料需重标定 `metadata_min_score`、`semantic_min_score`、权重与 `rrf_k`。
4. **落地步骤**：按 [数据治理规范](../data-governance.md) 准备/复核描述符 → 构建查询集 → 在独立部署运行 `scripts/semantic-recall-eval.py`（或 `./demo.sh eval`）并保存报告 → 按结果调整描述符/标签/摘要与参数 → 重跑回归并记录基线、模型版本与日期。

## 6. 限制与未做事项

- **语言范围**：仅中文语义（`bge-small-zh-v1.5`）；**不承诺英文语义召回**，不考虑英文/多语言模型；英文仅保留词法/精确匹配的附带能力。NFCorpus 显示中文模型在英文上语义很弱，英文场景需另行选型、标定权重并重置重新接入。
- **不引入 rerank / LLM 重排 / 查询改写 / 多查询扩展**：MVP 先验证多路召回 + 加权 RRF；排序不足时再评估 rerank（Dify/FastGPT 默认关闭；RAGFlow 可选且增加延迟）。
- **不切正文、不做 chunk 级索引**：与“原文不出域、中心只索引描述符”不变量一致；摘要写作质量直接影响召回。
- **不做词典/统计中文分词**：摘要关键词用 CJK 二元 n-gram 覆盖 + BM25，名称/标签/路径用整串/子串/多 token 全包含规则；公开集 Ecom 脚本用字符 bigram BM25 近似，与生产摘要关键词通道（`k1=1.2, b=0`）不完全等价。
- **摘要模糊匹配为确定性启发式**：覆盖率（≥40%）+ 最少不同二元组（≥2）+ 首尾锚定 + 前后半覆盖用于抑制误召回，但仍可能对共享常见二元组（`数据`/`规范`/`流程`/`项目` 等）的查询产生弱命中；当前三套查询集未观察到反例或命中数恶化，真实业务语料（L5）需复核。
- **BM25 采用 `b=0`**：不做文档长度归一化，以保持同词频精确命中按 `updated_at` 并列与既有 RRF 精确档位回归预期；若启用长度惩罚需作为独立候选重跑回归。
- **无匹配原因字段**：不新增通道明细/分数原因；`matched_by` 只保留 `keyword`/`semantic`/`both`（且仅文件级），无法在响应中区分摘要关键词精确档与模糊档；调试与参数对比依赖离线评测/响应排序，不靠审计。
- **元数据向量可能带来噪声**：`METADATA_MIN_SCORE` 需按语料标定；文件元数据只用路径，项目名/标签查询不要求命中文件，`matched_files` 可为空；文件级 Recall 不作门禁。
- **公开集覆盖有限**：只有 Ecom 验证了中文 dense/BM25/RRF 权重/k/floor；Ecom 离线脚本不经过中心新词法实现，且无描述符元数据；元数据通道与真实语料需 L5 重标定；演示集与挑战/留出集为小规模合成语料，不据此下强结论。
- **RRF 不保证优于最佳单路**：需消融与分类别分析；k/权重依赖模型与语料，换模型或语言必须重标定。
- **候选与总量上限**：`candidate_k` 同时限制每通道、融合池与 `total`；`top_k`/`page_size` ≤200；超出部分无法通过分页翻到；`candidate_k` 调大会提高耗时。
- **检索实现未下推到 SQL/向量索引**：当前在 Go 内加载可见项目/文件与同模型向量计算余弦，词法/BM25 按可见描述符实时计算；数据规模增大后需评估 SQL/pgvector 索引侧下推（ADR-0002 后续评估项）。
- **无历史兼容/无回填工具**：当前版本按全新数据/全新 schema 设计，不保留旧版本/旧数据兼容，不提供回填、迁移或原地重建工具；向量方案、模型/版本或索引字段变化时重置数据卷并重新接入（见 [deployment.md](../deployment.md) 第 6.4 节）；不提供在线无缝切换/双版本并行检索。
- **审计不记录查询参数**：`search.execute` 只记模式/结果；参数复现依赖请求方/评测配置，不依赖审计回放。
- **真实语料 L5 未完成**：当前结论只覆盖三套合成演示语料查询集与 Ecom/NFCorpus；不能宣称领域检索验收通过。

## 7. 参考来源

**开源项目与官方文档**（调研日期 2026-12-15）：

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

- 实现细节：`src/core/search/{search,retrieval,lexical,summary_keyword}.go`；查询集：`tests/semantic-recall/queries-{demo,challenge,holdout}.json` 与 `tests/semantic-recall/README.md`。
- 公开集评测脚本：`scripts/public-recall-eval.py`、`scripts/public-title-recall-eval.py`。
- 评审与决策：[ADR-0002 PostgreSQL 与 pgvector](../adr/0002-postgres-and-vector-search.md)、[ADR-0008 自带 embedding 服务](../adr/0008-feedstock-own-embedding-service.md)、[ADR-0009 描述符多向量与加权 RRF](../adr/0009-descriptor-multivector-rrf-recall.md)、[ADR-0012 混合检索词法与融合质量](../adr/0012-hybrid-retrieval-quality.md)。
- 实现与评测：[catalog-search.md](../catalog-search.md)、[semantic-recall.md](../semantic-recall.md)、[embedding-eval.md](../embedding-eval.md)、[deployment.md](../deployment.md)。
