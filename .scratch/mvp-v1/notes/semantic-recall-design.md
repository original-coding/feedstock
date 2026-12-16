# 语义召回设计草案：描述符即 chunk（摘要向量 + 元数据多路召回）

> 状态：讨论稿 v2（2026-12-16）；**未实现、未提交代码**。
> 产品已确认：
> ① 方案 C（摘要向量 + 元数据向量）；
> ② 词法/元数据参与召回，且排序权重高于语义本身；不新增匹配原因字段；
> ③ 文件走同样方式，元数据只用文件自身信息（路径）；**不要求匹配到项目中的文件**（项目命中即可，`matched_files` 可为空）；
> ④ 参考开源知识库项目设计；用**公开数据集**测试并参考同类项目召回；**查询时允许传相关参数，未传时用系统默认值**；
> ⑤ 摘要写作规范纳入约定；semantic 的词法仅限描述符元数据，摘要关键词归 keyword/hybrid；升级仅影响“向量方案/模型/数据字段变化”，不无条件重建；docs/design+ADR 等前序完成后再落。
> 参考：`.scratch/mvp-v1/notes/kb-semantic-recall-research.md`（开源调研）、`.scratch/mvp-v1/notes/public-ecom-benchmark.md`（公开数据集评测）、`docs/semantic-recall.md`（当前 56+4 回归）。
> **语言范围（2026-12-16 确认）**：当前**不考虑英文**。语义检索以中文 + `bge-small-zh-v1.5` 为准；不引入英文/多语言模型、不承诺英文语义召回；英文仅保留词法/精确匹配的附带能力。NFCorpus 结果只作为“中文模型在英文上语义弱、默认权重依赖模型/语言”的背景证据，不纳入验收门禁。

## 1. 目标与边界

- **检索单元（chunk）= 描述符**：项目描述符（名称、标签、摘要）与文件描述符（路径、摘要）。
- **向量化的原始内容 = 摘要**：项目摘要、文件摘要；不切正文、不做内容 chunk；原始数据留在数据源域。
- **召回优先**：相关描述符必须能被匹配；允许弱相关候选；不靠高阈值做精度开关；排序上名称/标签/路径与元数据身份信号优先于纯摘要语义。
- **项目级命中足够**：查询命中项目描述符即返回项目卡片；不要求同时命中项目下的文件；`matched_files` 仅在文件自身路径/摘要命中时返回，可为空；文件级 Recall 不作为门禁（文件型查询可选统计）。
- **契约**：项目卡片 + `matched_files`；`matched_by` 沿用 `keyword`/`semantic`/`both`，不新增匹配原因；权限/密级/hidden/restricted/审计不变；新增查询参数为可选、向后兼容，需先改 `spec/`。
- **MVP 不引入**：rerank/LLM 重排、LLM 查询改写/多查询扩展、正文 chunk；先验证多路召回 + 加权 RRF；排序不足再评估 rerank。

## 2. 描述符索引模型（方案 C）

| 描述符 | 摘要向量 S | 元数据向量 M | 词法元数据 L |
| --- | --- | --- | --- |
| 项目 | 项目摘要原文 | `名称 + "\n" + 标签（排序后，空格分隔）` | 项目名称、标签 |
| 文件 | 文件摘要原文 | **文件路径（仅自身路径，不拼项目名/标签）** | 文件路径、路径分段、文件名（去扩展名） |

- 撤销 T20“名称+标签+摘要”单向量：摘要向量只由摘要生成；名称/标签/路径作为独立元数据信号。
- 模型/版本：`model_id + model_version + dimension`，只比较同模型同版本。

### 2.1 存储与重嵌入（何时需要重建）

- 新增元数据向量存储（独立表 `project_meta_embeddings`/`file_meta_embeddings` 或统一 `descriptor_embeddings(... kind)`）；现有 `project_embeddings`/`file_embeddings` 保持摘要向量。
- **按字段重嵌入**：项目摘要变→项目摘要向量；项目标签变→项目元数据向量；文件摘要变→文件摘要向量；名称/路径不可变（接入键/当前不支持改名）。
- **不无条件重建**：
  - 数据未更新且向量生成方案/模型未变 → **无需重建**，继续使用已有向量；
  - 仅当**向量化方案/模型/版本变化**（如本次从“名称+标签+摘要”单向量改为摘要-only + 新增元数据向量）→ 需一次性回填/重建；模型/版本升级需批量 reindex（版本隔离，不混用）；
  - 仅当**索引字段更新** → 按字段重嵌入即可；
  - 首次引入元数据向量：对存量描述符做一次性回填（或新部署/重接入自然生成）；演示重部署自动重建；生产提供 reindex/回填命令或说明。
- 不采用“每次升级都重建”的 blanket 规则。

### 2.2 摘要与标签写作规范（纳入约定）

- 摘要 1–3 句，覆盖名称、核心对象/主题、业务别名/同义说法、典型查询意图；不写测试元信息；中文为主，保留关键英文缩写。
  - 例：`招聘面试题库` → “招聘面试数据与题库：各岗位招聘面试题库、候选人评估表与录用建议模板，供面试官统一评估标准。”
  - 例：`数据治理规范` → “数据治理规范：核心经营指标口径、数据质量检查规则与问题上报流程。”
- 文件摘要写清主题、关键实体、典型问题；路径/文件名语义化（文件元数据直接来自路径）。
- 标签作可检索别名（简称/同义词/缩写/业务场景，2–8 个为宜）；写入接入/编辑文档与演示数据；评测覆盖名称/标签/路径类查询。

## 3. 召回与融合（加权 RRF；元数据身份信号 > 语义）

### 3.1 通道、权重与模式（经公开数据集校准）

| 通道 | 信号/命中条件 | 权重 w | semantic | keyword | hybrid（默认） |
| --- | --- | --- | --- | --- | --- |
| 名称词法 | 查询与项目名称全等 / 子串 | 2.5（精确）；子串按 2.0 档 | ✅ | ✅ | ✅ |
| 标签词法 | 查询命中任一标签（全等/子串） | 2.0 | ✅ | ✅ | ✅ |
| 路径词法 | 查询命中文件路径/分段/文件名 | 1.5 | ✅ | ✅ | ✅ |
| 项目元数据向量 M | 项目 `名称+标签` 向量 cosine ≥ META_FLOOR | 1.5 | ✅ | ❌ | ✅ |
| 文件元数据向量 M | 文件 `路径` 向量 cosine ≥ META_FLOOR | 1.2 | ✅ | ❌ | ✅ |
| 项目摘要向量 S | 项目摘要向量 cosine ≥ SEMANTIC_FLOOR | 1.0 | ✅ | ❌ | ✅ |
| 文件摘要向量 S | 文件摘要向量 cosine ≥ SEMANTIC_FLOOR | 0.8 | ✅ | ❌ | ✅ |
| 摘要关键词 | 项目/文件摘要精确关键词（BM25/现有关键词逻辑） | **0.5** | ❌ | ✅ | ✅ |

- **权重含义（重要，公开评测校准）**：
  - **描述符身份信号**（名称 2.5、标签 2.0、路径 1.5、项目元数据向量 1.5、文件元数据向量 1.2）权重均**高于**摘要语义（项目 1.0/文件 0.8），满足“元数据/词法排序权重高于语义本身”。
  - **通用摘要关键词/BM25** 权重默认 **0.5**，低于语义：公开数据集（EcomRetrieval）显示通用 BM25 权重高于语义会降低 R@5/R@10/nDCG；其最佳区间为 0.4–0.6×语义。RAGFlow 默认 keyword 0.7/vector 0.3 是其自有评分尺度下的选择，不具跨数据集普适性。查询时可覆盖权重（见 3.4）。
  - 若产品坚持“所有词法都高于语义”，可将摘要关键词权重调高；但默认按公开数据校准为 0.5，并保留查询参数/配置覆盖。
- `semantic`：元数据词法（名称/标签/路径）+ 元数据向量 + 摘要向量；不含摘要关键词。
- `keyword`：名称/标签/路径词法 + 摘要关键词；不调 embedding。
- `hybrid`（默认）：全部通道。
- 词法规则：trim + 小写；名称/标签/路径全等 > 子串/分段；文件名去扩展名；多 token 查询按全包含/覆盖率；CJK 短查询按子串；同通道内精确/等级 → 匹配长度 → 稳定排序。

### 3.2 融合公式、候选与下限

```text
score(p) = Σ_c  w_c / (k + rank_c(p))
```

- **RRF k 默认 5**（演示集 2–61 无差异；公开 Ecom 每条查询 1 个相关文档，k=2–5 明显优于 60；扫描 2/5/10/20/60）。参考：Qdrant 默认 k=2 并建议按每条查询相关文档数选 k；RRF 论文/FastGPT/LlamaIndex 用 60；Haystack 61；Onyx 50；Milvus 60。
- **候选深度**：各通道 topK=100（向量与词法）；融合池 topK=100；最终返回由 `page_size`/`top_k` 决定（API 上限 200 不变）。
- **向量准入下限**（只作用于各向量通道候选；**绝不把 cosine 阈值套到 RRF 分上**）：
  - `META_FLOOR=0.58`（演示语料初值；抑制元数据向量噪声，如 `回款` 元数据最高 0.458）；
  - `SEMANTIC_FLOOR=0.50`（演示校准；公开 Ecom 相关文档 6.8% <0.50，dense-only R@100 -0.7pp、R@10 不变，混合 RRF 下基本无损；可降到 0.45，真实语料重标定）。
- **词法/元数据命中无条件保留**（不受语义下限影响）；**无结果**仅当无任何词法/元数据词法命中且所有向量候选为空（低于下限/为空）。
- 不设 RRF 绝对分阈值；不设默认相对截断（可选 `rrf < 0.35×top1` 仅对纯语义尾部，需实验；精确/词法命中永不截断）。
- 并列：RRF 分降序 → 精确层次 → `updated_at` 降序 → `project_id` 升序。

### 3.3 项目与文件聚合

- 文件独立走路径词法、文件元数据向量（path）、文件摘要向量、摘要关键词（hybrid）等通道；文件命中写入 `matched_files`（按文件融合分排序）。
- 项目卡片分数：每个通道取“项目自身或任一文件”的最佳名次后算 RRF（`rank_c(project)=min(rank_c(project), min_files rank_c(file))`），避免多文件叠加放大；文件命中也可把项目带入候选。
- 项目名称/标签命中只命中项目本身 → 项目卡片出现，`matched_files` 可为空（不要求匹配项目内文件，按产品确认）。
- `matched_by`：词法→`keyword`；向量→`semantic`；两者→`both`；不新增匹配原因字段。

### 3.4 查询时参数（参考同类项目，未传用系统默认）

参考：RAGFlow `similarity_threshold`/`vector_similarity_weight`/`top_k`/`page_size`/`rerank_id`；Dify `top_k`/`score_threshold`/`rerank`/权重；FastGPT `topk`/`similarity`/`searchMode`/`embeddingWeight`；Qdrant `limit`/prefetch limit/`rrf.k`/weights。

建议 `/search` 增加可选查询参数（全部可缺省；缺省读系统默认/env；仅影响本次请求）：

| 参数 | 类型/范围 | 默认 | 说明 |
| --- | --- | --- | --- |
| `top_k` | int 1..200 | 空（用 `page_size`） | 最终返回项目数；传入时按单页返回前 top_k 条（不得与 `page>1` 同用）；未传沿用 `page`/`page_size` 分页 |
| `candidate_k` | int 1..500 | 100 | 每通道候选深度（向量/词法）；融合池同为 100 |
| `rrf_k` | int 1..1000 | 5 | RRF 平滑常数（扫描 2/5/10/20/60） |
| `semantic_min_score` | float 0..1 | 0.50 | 摘要向量通道准入下限 |
| `metadata_min_score` | float 0..1 | 0.58 | 元数据向量通道准入下限 |
| `lexical_weight` | float 0..5 | 1.0 | 词法组整体缩放（名称/标签/路径/摘要关键词按内部比例） |
| `metadata_weight` | float 0..5 | 1.0 | 元数据向量组整体缩放（项目/文件按内部比例） |
| `semantic_weight` | float 0..5 | 1.0 | 摘要向量组整体缩放（项目/文件按内部比例） |

- 现有 `search_mode`（keyword/semantic/hybrid）、过滤条件、`page`/`page_size` 保留；不新增响应字段。
- 内部各通道相对权重默认值（名称 2.5、标签 2.0、路径 1.5、摘要关键词 0.5、项目元数据 1.5、文件元数据 1.2、项目摘要 1.0、文件摘要 0.8）由系统配置/env 设默认；查询参数按组缩放；如需逐通道覆盖可后续扩展（MVP 不暴露 8 个权重，避免参数膨胀）。
- 校验：类型/范围非法 → 400；参数只影响召回/排序，不影响权限/可见性/条数上限；审计 `search.execute` 记录生效参数（不含敏感数据）；OpenAPI/SDK/契约测试同批更新（契约先行）。
- 参考映射：`top_k` ≈ Dify/FastGPT `topK`/RAGFlow `top_n`；`semantic_min_score` ≈ RAGFlow `similarity_threshold`/Dify `score_threshold`；`lexical_weight`/`semantic_weight` ≈ RAGFlow `vector_similarity_weight`/FastGPT `embeddingWeight`（我们的权重语义不同，按 RRF 权重）；`rrf_k`/`candidate_k` ≈ Qdrant RRF k/prefetch limit。

## 4. 评测设计

### 4.1 查询集与门禁

- **演示回归**：现有 `tests/semantic-recall/queries-demo.json`（56 正例 + 4 反例）继续覆盖 name/tag/short/natural；**项目级召回为主**；`expected_files` 仅对文件型查询可选标注，不作为门禁。
- **公开数据集**：见 4.3；用公开数据验证 dense/BM25/RRF/权重/k/floor 与同类项目默认参数。
- **真实业务语料（L5）**：目标 150–300 条查询，dev/holdout（如 70/30），只在 dev 调参、holdout 报告 + bootstrap 95% CI；类别：name、tag、short、natural、en_abbrev、path/file（可选）、multi_project、negative；`acceptable` 允许多项目。
- 指标：项目 Recall@1/3/5/10（主）、strict@5、MRR、nDCG@10（BEIR 口径）、候选 Recall@100（各通道/融合前）、零结果率、平均返回、反例命中、分类别；消融：单路 → RRF（权重/k 网格）→ floor → 候选深度 → 可选相对截断；对比当前 hybrid。
- 门禁建议：holdout 项目 Recall@5 不低于 baseline；分类别不退化；反例不升高；名称/标签类 top1 不降；演示回归 Recall@5 100%（当前目标）；公开集不劣于 dense/BM25 基线。

### 4.2 演示语料结果（56+4，2026-12-15/16）

- 当前实现（T20/T21：项目向量=名称+标签+摘要、文件=摘要、阈值 0.50）：semantic Recall@5 98.2%（漏标签型 `FAQ`）；hybrid 离线 100%。
- 本设计离线原型（摘要-only + 元数据向量 + 路径向量 + 名称/标签/路径词法；权重 2.5/2.0/1.5/1.2/1.5/1.2/1.0/0.8、k=60、M=0.58/S=0.50）：
  - semantic：Recall@1 98.2%、@3/@5 100%、MRR 0.988、平均返回 4.16、反例 1/4；
  - hybrid：Recall@1/3/5 100%、MRR 1.000、平均返回 4.16、反例 1/4。
- 更新后（摘要关键词 0.5、k=5）在演示集：hybrid Recall@5 100%、hit@1 98.2%、MRR 0.991；semantic Recall@5 100%、hit@1 98.2%；k 2–61 无差异。演示集小，仅作回归。

### 4.3 公开数据集评测（C-MTEB EcomRetrieval，2026-12-16）

详见 `.scratch/mvp-v1/notes/public-ecom-benchmark.md` 与 `public-ecom-results.json`；脚本 `scripts/public-recall-eval.py`。

- 数据：EcomRetrieval 100,902 商品标题 / 1,000 查询 / 1 qrel 每查询；embedding 为生产同款 `bge-small-zh-v1.5`；BM25 字符 bigram；RRF 各通道 top100；指标 Recall@1/5/10/100、MRR@10、nDCG@10。
- 公开基线对齐：`dense` + BGE 查询指令 nDCG@10 **55.72**，与 C-MTEB 排行榜 `bge-small-zh-v1.5` EcomRetrieval **55.71** 一致 → 评测协议/embedding 链路可信。
- 关键结果：

| 方案 | R@5 | R@10 | R@100 | nDCG@10 |
| --- | --- | --- | --- | --- |
| dense（无指令） | 0.650 | 0.732 | 0.892 | 0.5686 |
| dense（BGE 指令） | 0.637 | 0.723 | 0.894 | 0.5572 |
| BM25 bigram | 0.511 | 0.583 | 0.807 | 0.4402 |
| FastGPT 默认（equal RRF k=60） | 0.624 | 0.713 | 0.912 | 0.5341 |
| RAGFlow 权重比（0.7/0.3 RRF k=60） | 0.599 | 0.672 | 0.865 | 0.5101 |
| 线性近似（0.7/0.3） | 0.557 | 0.630 | 0.873 | 0.4739 |
| **校准 RRF（BM25 0.5 / dense 1.0，k=5）** | **0.668** | **0.767** | **0.916** | **0.5819** |

- 结论：
  1. 校准 RRF 在 R@5/R@10/R@100/nDCG 均优于 dense 与 BM25；相比 dense：R@5 +1.8pp、R@10 +3.5pp、R@100 +2.4pp、nDCG +1.3pp；候选召回 R@100 91.6% > dense 89.2% > BM25 80.7%。
  2. **通用 BM25 权重高于语义有害**：2.0/1.0、0.7/0.3 均降低 R@5/R@10/nDCG；最佳 BM25 0.4–0.6 × 语义；因此摘要关键词默认 0.5，元数据身份通道才高于语义。
  3. **k 需按数据调**：1 个相关文档/查询时 k=2–5 优；k=60 明显降 R@5/R@10；默认 k=5，支持查询覆盖/扫描。
  4. **floor**：0.50 对 dense R@100 略损（-0.7pp），混合 RRF 下基本无损；0.45 无损但噪声略增；保留 0.50 默认 + 查询覆盖。
  5. 同类项目默认参数在 Ecom 上表现分化（FastGPT equal RRF 候选召回高、nDCG 低；RAGFlow 关键词重在本数据差）；说明默认值必须按数据标定并可查询时覆盖。
- 局限：Ecom 只有标题文本，无独立 name/tags/path，元数据通道未在公开集验证；BM25 为 bigram 近似；无 rerank；后续补 title+body 公开集或真实业务语料。

#### 4.3.1 补充公开集：BEIR/NFCorpus（title+body 快速验证，2026-12-16）

详见 `.scratch/mvp-v1/notes/public-nfcorpus-benchmark.md` 与 `public-nfcorpus-results.json`；脚本 `scripts/public-title-recall-eval.py`。

- 体量/耗时：3,633 docs / 323 test queries / 12,334 qrels，约 1–2 分钟跑完；有 title + 正文。
- 结果：BM25 title+body nDCG@10 **0.3102**（BEIR 公开 BM25 约 0.325，协议基本对齐）；生产中文模型 `bge-small-zh` 在英文上 dense 仅 0.0806；此时元数据优先 RRF（nDCG 0.198）低于 BM25，RAGFlow 比例 0.7 BM25/0.3 dense 为 0.282；说明**语义通道弱/语言不匹配时，通用词法权重应更高、语义权重更低**，默认权重须按模型/语料/语言标定，查询参数覆盖必要。
- 结论：NFCorpus 不是元数据优先设计的公平验证（英文 + 中文模型），仅验证 BM25 基线与权重敏感性；公开集验收以 Ecom 为主。MIRACL-zh（10 分片约 733MB 压缩、全量预计 15–30+ 分钟）与 T2Retrieval（118k 长文、无 title）不建议现在投入；元数据通道正式验证优先用真实中文业务语料（L5），其次再用匹配语言的 title+body 公开集/子集。

## 5. 风险与限制

- 通用 BM25/摘要关键词权重若高于语义会降低公开集 top-k 指标；必须与“描述符身份元数据 > 语义”区分并校准。
- 元数据向量对内容型查询可能是噪声；`META_FLOOR` 需按语料标定。
- 名称/标签/路径词法覆盖同义词/口语有限；摘要向量 + 摘要关键词仍是内容型查询主力；摘要写作规范影响召回。
- 文件元数据只用路径：项目名/标签查询不要求匹配文件，`matched_files` 可空；文件级召回不作门禁。
- 公开数据集仅 Ecom；无描述符元数据公开 benchmark；真实语料（L5）必须重标定；演示集过小，不据此下强结论。
- RRF 融合不保证优于最佳单路；必须消融与分类别分析；k/权重需 holdout 验证。
- 升级重建仅限向量方案/模型/字段变化；本次方案切换需一次性回填；需测试重嵌入触发与版本隔离。
- 不引入 rerank/LLM 改写在 MVP 内；排序不足时再评估；查询参数增加契约/校验/审计复杂度。

## 6. 开源调研对齐（摘要）

完整来源见 `.scratch/mvp-v1/notes/kb-semantic-recall-research.md`（2026-12-15；RAGFlow `82c6023`、Dify `6ed2b12`、FastGPT `5dd235e`、Onyx `e1afc78`、Haystack `37cb22d`、LlamaIndex `5004755`；Qdrant/Weaviate/Milvus 官方文档；RRF 论文/BEIR）。

- 索引：主流索引正文 chunk；摘要索引辅助/多向量映射 → 我们描述符即 chunk，摘要向量 + 多信号。
- 融合：线性加权（RAGFlow keyword 0.7/vector 0.3；Dify Weighted；Weaviate relativeScoreFusion）与 RRF（FastGPT 60、Onyx 50、Haystack 61、LlamaIndex 60、Milvus 60、Qdrant 默认 2）并存 → 采用加权 RRF；k 校准为 5（扫 2/5/10/20/60）。
- 阈值：Dify hybrid 将向量阈值置 0、融合后过滤；FastGPT 相似度仅语义/重排；Weaviate 融合分无阈值；RAGFlow 0.2 是综合分 → 阈值仅作向量通道准入；不套 RRF；词法/元数据无条件；无结果规则。
- 词法/标题 boost：RAGFlow keyword 0.7、Weaviate 属性 boost、FastGPT 全文路 0.5 → 元数据身份通道高权重；通用 BM25 由公开数据校准为 0.5。
- 默认保守：Dify top_k=4、rerank off、阈值 off；FastGPT topk=20、similarity=0、rerank off、candidateNum=100；RAGFlow rerank 候选 64 → 候选 100/路、融合池 100、最终 page_size/top_k、rerank off。
- 评测：Haystack/LlamaIndex Recall/MRR/nDCG/MAP；Qdrant nDCG@10 + prefetch→权重→rerank + held-out；RAGAS 生成侧 context recall → 自建项目/文件标注 + 公开集 + 真实语料；不依赖 LLM 评估。

## 7. 实施分期（待拍板后；docs/ADR 等前序完成）

1. 设计定稿 → `docs/design/semantic-recall.md` + ADR + 子 ticket；扩展示例/公开集评测脚本；记录基线。
2. 迁移/索引：元数据向量存储；按字段重嵌入；一次性回填/reindex 工具与版本隔离；单测（触发/隔离/维度/回滚）。
3. 检索：8 通道/加权 RRF/best-per-channel/floor/candidate_k/topK；**查询参数（top_k/rrf_k/floors/组权重/candidate_k）** + 校验 + 审计；`spec/openapi` 与 SDK/契约测试同批更新；单测覆盖融合/排序/空结果/参数/权限/隔离。
4. 评测：`./demo.sh eval` 扩展（项目级主 + 可选文件级、nDCG@10、候选 Recall@100、权重/k/floor 扫描、查询参数验证）；公开集脚本纳入；消融；E2E/冒烟；影子对比后切默认；文档更新。
5. 真实语料（L5）：150–300 条查询、dev/holdout、bootstrap CI、门禁；再看是否引入 rerank。

## 8. 已确认与待确认

已确认：方案 C；元数据身份/词法权重 > 语义、不新增匹配原因；文件元数据只用自身路径；项目级命中即可、不要求命中项目内文件；参考开源知识库 + 公开数据集测试；查询时可传相关参数、默认系统值；摘要/标签规范；不无条件重建（仅方案/模型/字段变化）；设计文档/ADR 前序完成后再落。

待确认：
1. **公开数据校准结论**：默认“描述符身份元数据 > 语义、通用摘要关键词 0.5 < 语义”；是否接受这一区分？（若要求所有词法都 > 语义，默认值可改，但公开集 top-k 会下降。）
2. **默认参数**：权重（名称 2.5 / 标签 2.0 / 路径 1.5 / 项目元数据 1.5 / 文件元数据 1.2 / 项目摘要 1.0 / 文件摘要 0.8 / 摘要关键词 0.5）、k=5、候选 100/路、融合池 100、M=0.58/S=0.50 是否接受为初值（真实语料再标定）？
3. **查询参数语义**：`top_k`（最终条数）与现有 `page/page_size` 的互斥规则；组权重缩放是否够用（不暴露 8 个单通道权重）；是否需要 `rerank` 参数占位（默认 off，暂不实现）？
4. **文件级标注**：确认 `matched_files` 可空、文件级 Recall 不做门禁；是否仍需为文件型查询（如“上线检查单”）标注 expected_files 作为可选指标？
5. **真实语料门禁**：项目 Recall@5 ≥95%？候选 Recall@100 目标？反例上限？演示集是否要求 Recall@5 100%？
6. **公开集范围**：EcomRetrieval 已做（中文主验证）；NFCorpus 已快速验证（英文 + 中文模型不匹配，仅作基线/权重敏感性）；MIRACL-zh/T2Retrieval 不建议现在全量跑；元数据通道公开验证是否接受留待真实中文语料（或后续用匹配语言模型补）？
