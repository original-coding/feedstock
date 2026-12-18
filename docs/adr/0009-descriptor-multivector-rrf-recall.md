# 描述符多向量与加权 RRF 召回

> 状态：已接受 · 2026-12-16
> 设计说明：[docs/design/semantic-recall.md](../design/semantic-recall.md) · 业务规则：[docs/current.md](../current.md) · 实现说明：[docs/catalog-search.md](../catalog-search.md) · 召回评测：[docs/semantic-recall.md](../semantic-recall.md)
> 相关决策：[ADR-0012 混合检索词法与融合质量](0012-hybrid-retrieval-quality.md)

**决策**

1. **描述符即 chunk**：检索单元仍是项目/文件描述符，不切正文、不索引原文。每个描述符拆成两类向量：摘要向量只由摘要生成（项目摘要 → `project_embeddings`；文件摘要 → `file_embeddings`）；元数据向量由身份元数据生成（项目 `名称 + 排序标签` → `project_meta_embeddings`；文件 `路径` → `file_meta_embeddings`）。名称、标签、路径同时作为词法通道参与召回。
2. **8 通道加权 RRF**：`score = Σ w_c/(k + rank_c)`，rank 从 1 开始。默认权重：名称词法 2.5、标签词法 2.0、路径词法 1.5、摘要关键词 0.5、项目元数据向量 1.5、文件元数据向量 1.2、项目摘要向量 1.0、文件摘要向量 0.8；`RRF_K=5`、`CANDIDATE_K=100`。描述符身份元数据权重高于摘要语义；通用摘要关键词按公开集校准为 0.5，低于摘要语义。
3. **模式与阈值语义**：`hybrid`（默认）启用全部 8 通道；`semantic` 启用名称/标签/路径词法 + 4 个向量通道（不含摘要关键词）；`keyword` 启用名称/标签/路径词法 + 摘要关键词且不调用 embedding。语义/元数据准入下限（`SEMANTIC_MIN_SCORE=0.50`、`METADATA_MIN_SCORE=0.58`）只作用于对应向量通道的 cosine 准入，不套在 RRF 分上；名称/标签/路径词法与摘要关键词命中不受下限影响；无结果仅当无上述词法命中且无达到下限的向量候选。
4. **项目级命中即可**：每个通道取项目自身或任一文件的最佳名次后参与项目 RRF（`min` 聚合，避免多文件叠加放大）；`matched_files` 只包含文件自身通道命中的可见文件，可为空；不要求命中项目内文件。`matched_by` 沿用 `keyword`/`semantic`/`both`，不新增匹配原因字段；文件级召回不作门禁。
5. **查询时可覆盖参数**：`/search` 新增可选 `top_k`、`candidate_k`、`rrf_k`、`semantic_min_score`、`metadata_min_score`、`lexical_weight`、`metadata_weight`、`semantic_weight`；缺省使用系统默认/env，仅影响本次请求；响应字段保持不变是当前设计；参数只影响召回/排序，不影响权限、可见性与上限。`top_k` 为单页返回条数，与 `page_size` 互斥且不能与 `page>1` 同用。审计保持 `search.execute` 只记模式/`ok`，不记录 `q` 或查询参数。
6. **按字段重嵌入与数据生命周期**：ingest 一次嵌入四类文本；patch 按字段增量重嵌入（摘要变化只换摘要向量、标签变化只换项目元数据向量、两者都变一次 batch 分别替换；文件摘要变化只换文件摘要向量）；移除文件保留其向量行、不参与检索。当前版本不保留旧版本/旧数据兼容，按全新数据/全新 schema 设计，不提供旧数据迁移、回填、兼容读取或原地重建工具；向量方案、模型/版本或索引字段变化时重置数据卷并重新接入；模型/版本隔离保留（检索只加载当前模型版本的向量）。
7. **仅中文语义**：以 `bge-small-zh-v1.5` 为准，不考虑英文、不承诺英文语义召回；英文仅保留词法/精确匹配的附带能力。默认参数按公开集 EcomRetrieval 与演示集校准，NFCorpus 只作背景与权重敏感性验证。
8. **MVP 不引入**：rerank/LLM 重排、查询改写/多查询扩展、正文 chunk、词典/统计中文分词（字符级 n-gram 覆盖见 [ADR-0012](0012-hybrid-retrieval-quality.md)）。

**后果**

- 四张向量表（`project_embeddings`、`file_embeddings`、`project_meta_embeddings`、`file_meta_embeddings`）均在当前 `0001_init.sql` 中定义；当前版本不保留旧版本/旧数据兼容，不提供回填或兼容读取；切换向量方案或模型时重置数据卷并重新接入。
- RRF 对通道分数量纲不敏感，适合混合词法、元数据向量与摘要向量；但只利用名次，k 与权重依赖语料/模型/每查询相关文档数，必须保留查询参数并持续用公开集与真实语料标定；RRF 不保证优于最佳单路，需做消融与分类别分析。
- 元数据向量可能对内容型查询产生噪声，需用 `METADATA_MIN_SCORE` 抑制；文件元数据只用路径，项目名/标签不会使文件进入 `matched_files`。
- 不新增匹配原因字段与通道明细，调试和参数对比依赖离线评测/响应排序；审计不记录查询参数，不能用审计回放参数组合。
- 查询参数增加了契约、校验与 SDK 生成物复杂度，但全部可选、缺省使用系统默认值，响应字段保持不变是当前设计；组权重只暴露 3 个缩放参数，不暴露 8 个单通道权重。
- 英文查询只能依赖词法/精确匹配；中文模型在英文语料上语义很弱（NFCorpus dense nDCG@10 仅 0.0806），若未来要支持英文需重新选型、标定权重并重置数据卷重新接入。
- 当前实现未把向量/检索下推到 SQL 或向量索引（Go 内计算余弦）；数据规模增大时需重新评估（ADR-0002 后续项）。
- 公开集只有 EcomRetrieval 覆盖了中文 dense/BM25/RRF 权重/k/floor；元数据通道与真实业务语料（L5）仍需验收，不能据此宣称领域检索通过。
