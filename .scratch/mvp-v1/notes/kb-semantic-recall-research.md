# 开源知识库 / RAG 检索与召回设计调研

- 调研日期：2026-12-15（所有 URL 均于该日查看；源码行号随 main 变动，参数以当日 `main` 为准）
- 目的：为 feedstock「描述符当 chunk、摘要向量 + 名称/标签/路径元数据 + 多路召回 + RRF/top-K/召回下限」方案提供一手参照
- 边界：只调研与检索/召回/评测直接相关的实现与默认值；不评测模型效果，不引入正文切块

## 1. 调研范围与方法

**选取项目（6 个知识库/RAG 框架 + 3 个向量库 hybrid 原语）：**

| 项目 | 当日 main commit | 选择理由 |
| --- | --- | --- |
| RAGFlow（infiniflow/ragflow） | `82c6023`（2026-12-15） | 中文知识库代表；关键词权重高于向量；有 rerank 候选池与完整检索测试文档 |
| Dify（langgenius/dify） | `6ed2b12`（2026-12-15） | 知识库/RAG 应用代表；hybrid 的阈值语义有明确源码注释与 issue 依据 |
| FastGPT（labring/FastGPT） | `5dd235e`（2026-12-15） | 中文知识库；源码完整呈现「多路召回 → 加权 RRF → rerank → RRF 融合」与多向量映射 |
| Onyx / Danswer（onyx-dot-app/onyx） | `e1afc78`（2026-12-15） | 企业知识搜索；加权 RRF、query 权重、LLM/decision-model 重排 |
| Haystack（deepset-ai/haystack） | `37cb22d`（2026-12-15） | 可组合检索管线；RRF 实现与检索评测组件齐全 |
| LlamaIndex（run-llama/llama_index） | `5004755`（2026-12-14） | 融合检索器与检索指标库；有「摘要索引」先例（DocumentSummaryIndex） |
| Qdrant / Weaviate / Milvus | 官方文档（2026-12-15） | hybrid 融合原语的默认参数与阈值语义参照 |

**方法：** 以 GitHub `main` 源码文件 + 官方文档/官方 OpenAPI 为一手来源；优先读默认值、参数校验、融合公式与注释。文中明确区分「项目实现/默认值」「官方文档说明/建议」与「未确认」；不引用二手博客。RAGFlow 当前 `main` 已迁移到 Go 实现（`internal/`），旧 Python 参数（如 `top_n=8`）不再作为当前默认值引用。

## 2. 项目对照表

| 项目 | 索引单元与字段 | 召回通道 | 融合方式与默认参数 | rerank | 阈值 / topK | 评测 |
| --- | --- | --- | --- | --- | --- | --- |
| RAGFlow | 文档解析后的 chunk（DeepDoc/分块）；元数据可过滤 | 关键词/全文 + 稠密向量 | **加权线性分**：keyword 相似度 × 0.7 + 向量 cosine（或 rerank 分）× 0.3；**无 RRF** | 可选；选中后 rerank 分替换向量分参与加权 | 相似度阈值默认 **0.2**（综合分，非 cosine）；rerank 候选默认 **64**（64–256）；Top N 控制最终返回数 | 检索测试 UI + 调参指引；未见内置 Recall@k 脚本 |
| Dify | 文本 chunk（知识库索引）；元数据可过滤 | 语义 / 全文 / 混合 / 关键词 | hybrid：**加权分**（vector_weight×cosine + keyword_weight×BM25）或 rerank 模型；**无 RRF** | 默认关；可选 rerank 模型，参与 hybrid 时作用于候选 | 默认 `top_k=4`、`reranking_enable=false`、`score_threshold_enabled=false`；开启后文档默认阈值 **0.5**；hybrid 向量路阈值置 0，融合后再过滤 | 召回测试 UI；未见内置 Recall@k 指标 |
| FastGPT | `dataset_datas` chunk；`indexes` 支持一对多向量（默认文本、扩展问题、图片描述/图片向量） | 向量 + 全文/BM25；`mixedRecall` 两路 | **加权 RRF**：`w/(60+rank)`（rank 从 1 起）；`embeddingWeight` 默认 **0.5**；rerank 后再与原 RRF 列表做加权 RRF（`rerankWeight` 默认 **0.5**） | 默认关；候选 `rerank.candidateNum` 默认 **100**（10–100） | 搜索 API：`topk` 默认 **20**、`similarity` 默认 **0**、`searchMode` 默认 embedding；相似度仅在语义或启用重排时生效 | 搜索测试/调优文档；未见内置 Recall@k 脚本 |
| Onyx | 文档 section/chunk；元数据过滤与访问控制 | 向量 + 关键词（hybrid） | **加权 RRF**，`RRF_K_VALUE=50`；查询权重 1.3/1.0/0.7/0.5；Search API `hybrid_alpha` 默认 **0.5**（0=keyword，1=vector）；内部搜索另设 keyword-first alpha=0.2 | 当前内部搜索用 decision model/LLM 排序与上下文扩展；`RERANK_POOL_SIZE=100`、`MAX_SELECTED_SECTIONS=10` | API 未暴露统一 score threshold；LLM 选择前用 RRF 排序 | 未见公开 Recall@k 基准/脚本 |
| Haystack | `Document`（由 Splitter 切块），`meta` 参与过滤 | 任意 Retriever 组合（BM25/embedding/…） | `DocumentJoiner`：默认 **concatenate**；RRF 需显式 `join_mode="reciprocal_rank_fusion"`，`k=61`，权重归一化，`top_k` 默认 None | 可选 Ranker 组件，默认不启用 | 阈值由各 Retriever/组件自设；Retriever 默认 `top_k=10` | 内置 `DocumentRecallEvaluator` / `DocumentMRREvaluator` / `DocumentNDCGEvaluator` / `DocumentMAPEvaluator` 等 |
| LlamaIndex | `Node`（chunk）；另有 `DocumentSummaryIndex`（摘要节点） | 多 Retriever（向量/BM25/…） | `QueryFusionRetriever`：默认 **SIMPLE**（非 RRF）；RRF 需选 `reciprocal_rank` 模式，**k=60**；另有 relative_score / dist_based_score；`num_queries=4`，`retriever_weights` 默认均分 | 可选；默认无 | 默认 `similarity_top_k=2`；阈值由 Retriever 自设 | 内置 `RetrieverEvaluator`；指标 hit_rate、MRR、precision、recall、AP、NDCG |
| Qdrant | point + dense/sparse/BM25 字段 | 多 prefetch（dense、sparse、BM25） | `rrf` 或 `dbsf`；**RRF k 默认 2**、权重默认 1；官方调优文章：k=2 是默认，若要复现论文 `1/(rank+60)` 用 **k=61**；权重是绝对权重 | 无内置 rerank（可接 FastEmbed/外部） | `limit` 控制返回；prefetch 示例 20、最终 10；阈值由子查询/客户端处理 | 调优指南：nDCG@10、k 扫描、权重扫描、held-out 验证 |
| Weaviate | object + 多属性（BM25F 按属性加权） | BM25 + 向量 | hybrid：`alpha` 默认 **0.75**（向量权重）；`relativeScoreFusion` 自 v1.24 默认（min-max 归一化后加权和）；旧 `rankedFusion` 为 `1/(rank+60)` | 独立 reranker 模块（可接） | 仅支持 `max vector distance`（只作用于向量分量）；BM25 与融合分无统一阈值 | 无内置 Recall@k；调优需自建 |
| Milvus | collection 多向量字段 | 多个 `AnnSearchRequest` | `RRFRanker` 默认 **k=60**；`WeightedRanker` 权重 [0,1]，用 arctan 归一化后加权平均 | 无内置 rerank（API 的 "rerank" 指融合） | 各 AnnSearchRequest 的 `limit` 与顶层 `limit` | 无内置 Recall@k |

> 注：表中的「默认值」来自当日 `main` 源码或官方文档；RAGFlow 当前文档未给出 Top N 默认值（旧 Python API 曾为 8，当前**未确认**）。Dify 「权重」默认数值源码未固化（由请求/UI 传入，**未确认**）；表中不给数值。

## 3. 分项目要点

### 3.1 RAGFlow

- **索引单元**：面向 chunk 的解析/切分（DeepDoc 等），检索对象是 chunk，不是整篇摘要；元数据参与过滤。文档明确 `use_kg` 当前不触发图检索。
- **召回与融合**：hybrid 检索 = 加权关键词相似度 + 加权向量 cosine（无 rerank）或 + 加权 rerank 分（有 rerank）；关键词权重默认 **0.7**（向量/rerank 0.3）。文档示例：`25.17×0.7 + 36.49×0.3 ≈ 28.57`，说明**综合分不是 cosine 尺度**。
- **阈值与 topK**：相似度阈值默认 **0.2**，对「综合分」过滤；rerank 候选池默认 **64**，范围 64–256，且必须 ≥ Top N；Top N 控制最终返回条数（当前文档未写默认值）。
- **评测**：`retrieval_testing.md` 建议用多条代表性查询反复测试、按整体召回决定参数，而不是针对单条查询调参；未发现内置 Recall@k / nDCG 评测脚本或公开 benchmark。
- 来源：[notes_and_faqs.md](https://github.com/infiniflow/ragflow/blob/main/docs/guides/dataset/notes_and_faqs.md)、[retrieval_testing.md](https://github.com/infiniflow/ragflow/blob/main/docs/guides/dataset/retrieval_testing.md)。

### 3.2 Dify

- **索引单元**：知识库文本 chunk；检索阶段支持语义/全文/混合/关键词四种方法（`RetrievalMethod`）。
- **默认检索模型**（源码 `api/core/rag/datasource/retrieval_service.py`）：`search_method=semantic_search`、`reranking_enable=false`、`top_k=4`、`score_threshold_enabled=false`；`retrieve()` 的 `score_threshold` 参数默认 0.0。
- **hybrid 融合**：两条路径——`WeightedRerankRunner`（`vector_weight×cosine + keyword_weight×BM25`，权重由 `Weights` 配置传入）或 rerank 模型；**没有 RRF**。
- **关键设计（阈值时机）**：源码注释明确：hybrid 时把向量检索的 `score_threshold` 置 0，因为「embedding 相似度与 rerank/融合分不可比，提前过滤会误删高质量 chunk（#35233）」；用户阈值在融合/rerank 后应用。这是对 feedstock 最直接的一条警示。
- **rerank**：`RerankModelRunner` 对候选重排，`top_n=len(documents)`（即全部候选参与），阈值作用于 rerank 分。
- **文档默认**：开启 Score Threshold 时默认 **0.5**（官方文档）；Weighted Score 的默认权重数值未在源码/文档中确认。
- **评测**：知识库「召回测试」（Recall Test）用于看命中与分数；未发现内置 Recall@k 脚本。
- 来源：[retrieval_service.py](https://github.com/langgenius/dify/blob/main/api/core/rag/datasource/retrieval_service.py)、[weight_rerank.py](https://github.com/langgenius/dify/blob/main/api/core/rag/rerank/weight_rerank.py)、[rerank_model.py](https://github.com/langgenius/dify/blob/main/api/core/rag/rerank/rerank_model.py)、[Indexing & Retrieval Settings](https://docs.dify.ai/en/cloud/use-dify/knowledge/create-knowledge/setting-indexing-methods)。

### 3.3 FastGPT

- **索引单元与多向量**：检索单位为 chunk（`dataset_datas` 的 q/a 等文本）；`indexes` 支持**一对多向量映射**（默认文本索引、扩展问题、图片描述、图片向量），多向量命中同一 chunk 时合并取最高分——这是「同一条记录挂多个向量」的直接先例。
- **多路召回与 RRF**：`packages/global/core/dataset/search/utils.ts` 中 `datasetSearchResultConcat` 实现加权 RRF：`score = weight * 1/(60 + rank)`，rank 从 1 开始；同 id 跨列表累加。`defaultRecall/index.ts` 中文本两路权重为 `embeddingWeight` 与 `1 - embeddingWeight`（默认 0.5/0.5，源码与 OpenAPI 一致）。候选深度：混合模式向量 80 / 全文 60，单路各 100（`countRecallLimit`）。
- **rerank**：默认关闭；`rerankCandidateNum` 默认 **100**（10–100）；启用后先对 RRF 候选截断重排，再与未重排候选做加权 RRF：`{1-rerankWeight, candidates} + {rerankWeight, rerankResults}`，默认 `rerankWeight=0.5`（`defaultRecall/rerank.ts`）。即 rerank 分不是直接与召回分线性相加，而是再走一次 RRF。
- **阈值语义**：`result.similarity` 默认 0；官方文档说明「重排成功时用重排得分、纯语义检索用向量得分，其他模式可能跳过过滤」，并以 `usingReRank`/`usingSimilarityFilter` 表示实际是否生效。**不要在混合/rerank 场景假设阈值一定生效**。
- **topK**：搜索 API 默认 `topk=20`（1–100），`searchMode` 默认 embedding；支持 queryExtension（查询扩展）与 synonym。
- **评测**：搜索测试 UI + 调优指南；未发现内置 Recall@k 脚本。
- 来源：[search/utils.ts](https://github.com/labring/FastGPT/blob/main/packages/global/core/dataset/search/utils.ts)、[defaultRecall/index.ts](https://github.com/labring/FastGPT/blob/main/packages/service/core/dataset/search/defaultRecall/index.ts)、[defaultRecall/rerank.ts](https://github.com/labring/FastGPT/blob/main/packages/service/core/dataset/search/defaultRecall/rerank.ts)、[defaultRecall/utils.ts](https://github.com/labring/FastGPT/blob/main/packages/service/core/dataset/search/defaultRecall/utils.ts)、[搜索 API（官方 OpenAPI）](https://doc.fastgpt.cn/openapi/reference/dataset-search/search)、[知识库双引擎原理](https://doc.fastgpt.cn/guide/dataset/dataset_engine)。

### 3.4 Onyx（Danswer）

- **融合**：`backend/onyx/tools/tool_implementations/search/search_utils.py` 为加权 RRF：`Σ weight/(k+rank)`，`k=RRF_K_VALUE=50`（`search/constants.py`）；查询权重：LLM 语义 1.3、LLM 关键词 1.0、非定制 0.7、原始查询 0.5；一次调用最多 3 条查询（`MAX_QUERIES_PER_CALL=3`）。
- **hybrid alpha**：Search API 文档：`hybrid_alpha` 0=纯关键词、1=纯向量，未传时用部署 `HYBRID_ALPHA`，默认 **0.5**；内部搜索另设 keyword-first `KEYWORD_QUERY_HYBRID_ALPHA=0.2`。
- **重排**：当前 `main` 的内部搜索以 decision model/LLM 做候选排序与上下文扩展（`RERANK_POOL_SIZE=100`、`MAX_SELECTED_SECTIONS=10`），不是固定 cross-encoder；Search API 默认 rerank 模型**未确认**。
- **评测**：未发现公开 Recall@k 基准或脚本（**未确认**）；其工程重心在访问控制、query 改写/扩展与 LLM 选择。
- 来源：[search/constants.py](https://github.com/onyx-dot-app/onyx/blob/main/backend/onyx/tools/tool_implementations/search/constants.py)、[search_utils.py](https://github.com/onyx-dot-app/onyx/blob/main/backend/onyx/tools/tool_implementations/search/search_utils.py)、[Search API guide](https://docs.onyx.app/developers/guides/search_api_guide)。

### 3.5 Haystack

- **融合**：`DocumentJoiner` 默认 `join_mode="concatenate"`、`top_k=None`、`sort_by_score=True`；RRF 需显式选择。`haystack/utils/misc.py` 中 `_reciprocal_rank_fusion` 取 **k=61**（论文 k=60 + 1，因 Python 0 基 rank），权重先归一化，再把分数按 `weight*len(lists)/(k+rank)` 累加并缩放。
- **检索默认**：`InMemoryEmbeddingRetriever(top_k=10)` 等 Retriever 默认 `top_k=10`；阈值由 Retriever/组件配置，无统一默认阈值。
- **评测**：`haystack/components/evaluators/` 提供 `document_recall`、`document_mrr`、`document_ndcg`、`document_map`，以及 LLM 型 `context_relevance`/`faithfulness`；天然适合跑离线检索评测管线。
- **提示**：官方 hybrid 示例把 BM25 与 embedding 两路接到 `DocumentJoiner`；要 RRF 必须显式设置，否则默认 concat 不是融合排序。
- 来源：[document_joiner.py](https://github.com/deepset-ai/haystack/blob/main/haystack/components/joiners/document_joiner.py)、[misc.py](https://github.com/deepset-ai/haystack/blob/main/haystack/utils/misc.py)、[DocumentJoiner 文档](https://docs.haystack.deepset.ai/docs/documentjoiner)、[evaluators](https://github.com/deepset-ai/haystack/tree/main/haystack/components/evaluators)。

### 3.6 LlamaIndex

- **索引单元**：`Node`（chunk）；`DocumentSummaryIndex` 提供「摘要节点」索引，其 `SummaryIndexLLMRetriever` / `SummaryIndexEmbeddingRetriever` 的 `choice_top_k` / `similarity_top_k` 默认均为 **1**——说明「摘要作为检索单元」在成熟框架中主要作为**辅助/两阶段索引**，而非唯一索引。
- **融合**：`QueryFusionRetriever` 默认 `mode=FUSION_MODES.SIMPLE`（**不是 RRF**）、`similarity_top_k=DEFAULT_SIMILARITY_TOP_K=2`、`num_queries=4`；RRF 需 `mode=RECIPROCAL_RANK`，实现里 **k=60**；另有 `RELATIVE_SCORE`、`DIST_BASED_SCORE`；`retriever_weights` 默认均分并归一化。
- **评测**：`llama_index/core/evaluation/retrieval/metrics.py` 提供 `HitRate`、`MRR`、`Precision`、`Recall`、`AveragePrecision`、`NDCG`；`RetrieverEvaluator` 可对检索器批量跑指标。
- 来源：[fusion_retriever.py](https://github.com/run-llama/llama_index/blob/main/llama-index-core/llama_index/core/retrievers/fusion_retriever.py)、[constants.py](https://github.com/run-llama/llama_index/blob/main/llama-index-core/llama_index/core/constants.py)、[metrics.py](https://github.com/run-llama/llama_index/blob/main/llama-index-core/llama_index/core/evaluation/retrieval/metrics.py)、[document_summary/retrievers.py](https://github.com/run-llama/llama_index/blob/main/llama-index-core/llama_index/core/indices/document_summary/retrievers.py)。

### 3.7 向量库 hybrid 原语

- **Qdrant**：`rrf` / `dbsf` 两种融合；RRF 的 **k 默认 2**、权重默认 1，公式为 `1/((pos+1)/weight + k - 1)`（0 基 rank）；官方调优文章明确：默认 RRF(k=2) 与论文 k=60 差异很大，若要复现 `1/(rank+60)`（1 基）用 **k=61**；建议按「每条查询相关文档数」选 k（约 1 条相关时最优 k 为 2 或 5；数十/数百条时 20 或 61），先定 k 再调权重，权重是绝对权重（同时放大两路会改变分数），最后用 held-out 查询验证。五数据集上 fusion 在 4/5 优于最佳单路，DBPedia 上略逊——**混合不保证优于最佳单路**。
- **Weaviate**：`alpha` 默认 0.75；`relativeScoreFusion`（默认，v1.24+）先对两路 min-max 归一化再加权，`rankedFusion` 为 `1/(rank+60)`；阈值只有 `max vector distance`（仅向量分量），**BM25 与融合分没有统一阈值**，因为 BM25 无界。BM25 支持按属性 boost：`query_properties=["question^2", "answer"]`。
- **Milvus**：`RRFRanker(k=60)` 默认 60；`WeightedRanker` 权重 [0,1]，先 arctan 归一到 [0,1] 再加权平均（与 RRF 的秩融合语义不同）。
- 来源：[Qdrant Hybrid Queries](https://qdrant.tech/documentation/search/hybrid-queries/)、[Qdrant 调优指南](https://qdrant.tech/documentation/search-tuning/how-to-tune-hybrid-search/)、[Weaviate Hybrid Search](https://docs.weaviate.io/weaviate/concepts/search/hybrid-search)、[Weaviate BM25](https://docs.weaviate.io/weaviate/search/bm25)、[Milvus Reranking](https://milvus.io/docs/reranking.md)。

## 4. 横向对比与结论

1. **索引单元：主流仍是正文 chunk，而非摘要。** 6 个框架的默认检索对象都是 chunk/section；「摘要索引」仅作为辅助（LlamaIndex `DocumentSummaryIndex`）或「一条记录多向量」的扩展（FastGPT `indexes`）。feedstock 只索引描述符/摘要，属于更轻的「摘要 + 元数据」检索，不能直接照搬 chunk 场景的阈值与评测集，但可以借用其**多向量映射、融合与评测方法**。
2. **融合分两派，且 RRF 是主流默认。** 线性加权分：RAGFlow（keyword 0.7 × 关键词相似度 + 0.3 × cosine/rerank）、Dify Weighted Score、Weaviate relativeScoreFusion；RRF：FastGPT（k=60）、Onyx（k=50）、Haystack（k=61）、LlamaIndex（可选，k=60）、Milvus（k=60）、Qdrant（默认 k=2）。**加权 RRF** 在 FastGPT/Onyx/Qdrant 中是一等公民，正好匹配「多路召回 + 元数据/词法权重大于语义」。
3. **阈值不是召回开关，尤其不能把 cosine 阈值套在融合分上。** Dify 在 hybrid 中主动把向量阈值置 0、融合后再过滤；FastGPT 明确阈值只在语义/重排时生效；Weaviate 只对向量分量设最大距离、融合分无阈值；RAGFlow 的 0.2 是「关键词×0.7 + cosine×0.3」的综合分，不是 cosine 0.2。**feedstock 若要引入 RRF，必须重新定义「召回下限」，不能沿用 `SEMANTIC_MIN_SCORE` 直接卡 RRF 分。**
4. **词法/标题权重大于语义有先例。** RAGFlow 默认 keyword 0.7 > 向量 0.3；Weaviate BM25 对属性做 `title^2` 级 boost；FastGPT 混合模式同时保留全文路并给 0.5 权重。对「名称/标签/路径」这类高精度字段，应显式做通道或 boost，而不是只混在一段文本里做向量。
5. **默认值普遍保守：topK 小、rerank 默认关、阈值常不启用。** Dify `top_k=4`、rerank off、阈值 off；FastGPT `topk=20`、rerank off、`similarity=0`；RAGFlow 阈值 0.2 但需按综合分理解；rerank 候选池在 64–100。说明 rerank 是可选增益项，不是 MVP 必需。
6. **RRF 的 k 没有唯一正确值。** 论文/多数框架用 60（Haystack 61 是 0 基修正），Onyx 用 50，Qdrant 默认 2；Qdrant 的调优结论是 k 应与「每条查询的相关文档数」匹配，并需 held-out 验证。对 feedstock（每条查询通常 1–3 个相关项目、候选集不大），建议从 k=60 起，同时扫 20/60/61。
7. **评测工具集中在框架层，知识库产品层多为「召回测试 UI」。** Haystack/LlamaIndex 有现成 Recall/MRR/nDCG/MAP/hit-rate 组件；RAGFlow/Dify/FastGPT 只提供检索测试与调参指引，未见内置 Recall@k 脚本；未发现针对「描述符/摘要检索」的公开 benchmark。feedstock 需要自建评测集（已有 56+4 雏形）并补 nDCG@10 与候选召回指标。
8. **多路融合不保证优于最佳单路（Qdrant 实测 4/5 胜出）。** 必须做「单路 vs 融合」消融，且要按查询类别看（名称/标签/短词/自然语言/英文缩写/反例），避免总体均值掩盖类别退化。

## 5. 对 feedstock 的设计建议

### 5.1 索引单元与字段（保持「描述符即 chunk」）

- **保留现有两路向量**：项目检索文本向量（名称+标签+摘要）与文件摘要向量；不建议做正文切块。可评估把「名称/标签」从项目向量文本中拆出、单独作为词法/精确通道，避免名称信号被摘要稀释（当前 98.2% 的 baseline 已把名称/标签拼进文本，拆出后需回归验证）。
- **每个项目挂多个「逻辑向量/信号」而非多个正文 chunk**：项目向量、文件摘要向量（取 max 聚合到项目）、以及（可选）标签集合的精确匹配信号。FastGPT 的一对多向量映射与 LlamaIndex 的摘要索引支持「同记录多向量、命中合并」的先例。
- **元数据先做硬过滤（可见性/connector/tag/path/classification/updated）再做召回**，避免后过滤造成召回损失；同时把 tag/path 作为可检索信号（当前 `tag` 过滤是 AND 精确、`path` 是子串，且不参与排序）——建议在 RRF 中给 tag/path 命中加分，而不是只当过滤条件。
- **字段分层**：`name`（精确/前缀）、`tags`（精确集合）、`path`（文件路径）、`summary`（项目/文件摘要）、`connector_id`、`updated_at`、`classification`。排序信号与过滤信号分离，避免高基数元数据污染召回。

### 5.2 召回通道与融合（建议加权 RRF）

建议项目级候选通道（每个通道输出「项目列表」，列表内去重，按各自分数排序）：

| 通道 | 命中条件（示例） | 建议权重（起点） |
| --- | --- | --- |
| 名称精确/强匹配 | 规范化后 query == name，或 name 为 query 子串/query 为 name 子串 | 2.5（精确 2.5，子串 2.0） |
| 标签精确匹配 | query 命中任一 tag（全等或 token 全包含） | 2.0 |
| 路径匹配 | query 子串命中文件 path（或 path 片段） | 1.2 |
| 词法通道 | 现有关键词/BM25（名称+标签+摘要+文件摘要），token 全包含或 BM25 分数 | 1.5 |
| 项目语义通道 | 项目向量 cosine（名称+标签+摘要） | 1.0 |
| 文件语义通道 | 文件摘要向量 cosine 的最大值聚合到项目 | 0.8 |

- **融合公式**：`score(p) = Σ_c w_c / (k + rank_c(p))`，`rank` 从 1 开始，仅对命中该通道的项目计分；同一项目在多个通道命中会累加（RRF 的核心优势）。建议 **k=60** 起步（与 FastGPT/论文一致；Haystack 用 61 是 0 基换算；Onyx 用 50），并扫描 `k∈{20, 60, 61}`。
- **为什么用 RRF 而不是继续线性加权**：线性加权需要归一化（cosine 与关键词分/BM25 不同尺度，RAGFlow 的 0.7/0.3 是在其自有评分尺度上），RRF 只依赖排名，对通道分数尺度不敏感；Qdrant/Weaviate/Milvus 均提供 RRF，FastGPT/Onyx 直接采用加权 RRF。
- **保留现有 `matched_by`/`snippet` 契约**：可新增内部调试字段（命中通道、各通道 rank、RRF 分、语义 cosine），但对外响应字段以 `spec/` 为准；上线前不要破坏 `matched_by`/`access_status` 语义。
- **排序/并列**：RRF 分降序 → 精确匹配层次（name 精确 > tag 精确 > 词法）→ `updated_at` 降序 → `project_id` 升序，保证确定性；RRF 低 k 时并列更多（Qdrant 观察），必须有稳定 tie-break。

### 5.3 阈值、topK 与「无结果」判定（召回下限）

- **不要把 `SEMANTIC_MIN_SCORE=0.50` 应用到 RRF 分**；RRF 分是 `1/(k+rank)` 的量级（k=60 时 top1 约 0.0164，多路叠加可到 0.03+），与 cosine 不可比（Dify #35233、FastGPT `usingSimilarityFilter`、Weaviate 无融合阈值的共同结论）。
- **双门槛设计（推荐）**：
  1. **语义准入下限**：语义通道只把 `cosine ≥ 0.50` 的项目纳入候选（沿用已验证的 `SEMANTIC_MIN_SCORE`，扫描 0.45–0.55；0.45 不提升召回但增加噪声，0.52 起丢召回，见 `docs/semantic-recall.md`）。语义准入只在「语义是该项目唯一证据」时决定去留；若项目已有名称/标签/词法命中，不受此下限影响。
  2. **最终结果下限（召回下限/floor）**：不设绝对 RRF 分阈值；保证「只要有名称/标签/路径/词法命中，就返回」；纯语义结果按准入下限过滤。空结果仅在「无名称/标签/词法命中且无语义准入命中」时出现。
  3. **可选相对截断**：当返回数 > topK 时，仅对**纯语义尾部**可做 `rrf < 0.35 × top1` 截断；精确/词法命中永不截断。该相对阈值需实验校准，默认不启用。
- **topK**：候选深度建议语义每通道 100、词法 50、精确命中不限（通常很少）；融合后保留 50，最终返回 `page_size` 默认 20（API 上限 200 不变，避免破坏现有契约）。若用于 agent 上下文包，可再取 top 5–10。
- **空结果/低置信**：保持「无命中即空」；不要用低阈值硬凑结果。可考虑给返回项附 `low_confidence` 标记（可选），而不是降低召回下限。

### 5.4 推荐默认参数（实施起点，均需评测校准）

| 参数 | 建议值 | 依据 |
| --- | --- | --- |
| 融合 | 加权 RRF | FastGPT/Onyx/Qdrant/Milvus；避免跨尺度归一化 |
| RRF k | 60（扫描 20/60/61） | 论文/FastGPT 60；Haystack 61；Onyx 50；Qdrant 调优建议按相关文档数选 |
| 通道权重 | name 2.5 / tag 2.0 / lexical 1.5 / path 1.2 / project-vec 1.0 / file-vec 0.8 | 名称/标签/词法 > 语义（RAGFlow 0.7>0.3、Weaviate 属性 boost 的先例） |
| 候选深度 | semantic 100/路；lexical 50；融合池 50 | FastGPT 100/80/60；RAGFlow rerank 64；Qdrant 200 候选起点可再评估 |
| 最终 topK | 20（默认 page_size），最多 200 | Dify 4、FastGPT 20、Haystack 10；feedstock 契约 page_size 默认 20 |
| 语义准入 cosine | 0.50（扫描 0.45–0.55） | 现有评测：0.50 最优平衡；0.45 同召回更多噪声；0.52+ 丢召回 |
| 名称/标签/词法命中 | 无条件保留（不受语义下限约束） | 召回优先；解决 FAQ 等标签型查询 |
| rerank | 暂不启用 | Dify/FastGPT 默认关；RAGFlow 可选且增加延迟 |
| 反例/空结果 | 无精确/词法且无语义准入 → 空 | 避免为凑数降低下限 |

### 5.5 暂不建议引入

- **正文切块与 chunk 级索引**：与 feedstock「原文不出域、中心只索引描述符」不变量冲突；摘要已足够。
- **默认启用 cross-encoder/LLM rerank**：Dify/FastGPT 默认关；RAGFlow 明确标注显著增加延迟。若要引入，等 RRF 基线稳定后，在 top 30–50 上做 A/B。
- **LLM query 改写/多查询扩展**（FastGPT queryExtension、Onyx 多查询/decision model）：增加延迟、成本与不确定性；MVP 先用精确/词法/语义三路覆盖。
- **将 metadata 作为主排序信号**：元数据适合硬过滤与精确 boost；高基数/易变字段不适合作为唯一排序依据。
- **直接照搬 0.2/0.7 等参数**：RAGFlow 的 0.2 是综合分、0.7 是其私有评分尺度；feedstock 的 cosine 0.50 已在本语料校准，不能互换。

### 5.6 实验与评测计划

1. **扩充评测集**（当前 56 正例 + 4 反例过小）：目标 150–300 条，按类别分层：`name`（精确名）、`tag`、`short`（短词）、`natural`（自然语言/同义）、`en_abbrev`（英文缩写/标识符）、`path/file`、`multi_project`（acceptable 集合）、`negative`（反例）；每条维护 `expected`/`acceptable`/`category`，并保留现有 `name/short/natural/tag` 以对比基线。
2. **指标体系**：Recall@1/3/5/10（expected ∪ acceptable）、strict Recall@5、MRR、nDCG@10（二值相关性，BEIR 口径）、零结果率、反例命中率、平均返回数、分类别 Recall@5；另加「候选召回」：融合前每通道/并集的 Recall@100，用于区分「召回不够」与「排序不好」；名称类看 top1 准确率，标签类看标签命中率。
3. **消融矩阵**：现有 hybrid（keyword 1.0 / cosine / both 1.0+cosine+0.5）为 baseline；依次对比：单路（名称、tag、词法、项目向量、文件向量）→ 加权 RRF（权重网格）→ RRF k∈{20,60,61} → 语义准入 0.45/0.50/0.52/0.55 → 候选深度 50/100 → 是否启用相对截断。每项只在开发集调参。
4. **评测协议**：结构化查询按 70/30 或 2-fold 划分 dev/holdout；调参只看 dev，最终报告 holdout；报告 bootstrap 95% 置信区间（参考 Qdrant 调优指南），避免从 56 条查询得出过强结论；与现有 `./demo.sh eval` 流程兼容，保留 `--json-out` 与 `--sweep`，新增 RRF 参数扫描。
5. **门禁建议**：holdout 上 Recall@5 不低于 baseline（当前演示集 98.2%，但样本小）；分类别不出现明显退化；正例零结果率不升高；反例命中不高于 baseline（当前 1/4 条）；名称/标签类 top1 准确率不降。真实业务语料（L5）验收前，所有数字只作为回归基线。
6. **上线方式**：先离线影子对比（同一查询分别跑旧 hybrid 与新 RRF，记录 diff 与延迟），再切默认；保留 `search_mode` 兼容（keyword/semantic/hybrid），RRF 可作为 hybrid 的内部实现或通过新枚举灰度，避免破坏 `spec/` 契约。

## 6. 参考来源清单（均于 2026-12-15 查看）

**项目源码与官方文档**

- RAGFlow：[notes_and_faqs.md](https://github.com/infiniflow/ragflow/blob/main/docs/guides/dataset/notes_and_faqs.md)、[retrieval_testing.md](https://github.com/infiniflow/ragflow/blob/main/docs/guides/dataset/retrieval_testing.md)（main `82c6023`）
- Dify：[retrieval_service.py](https://github.com/langgenius/dify/blob/main/api/core/rag/datasource/retrieval_service.py)、[weight_rerank.py](https://github.com/langgenius/dify/blob/main/api/core/rag/rerank/weight_rerank.py)、[rerank_model.py](https://github.com/langgenius/dify/blob/main/api/core/rag/rerank/rerank_model.py)、[retrieval_settings.py](https://github.com/langgenius/dify/blob/main/api/services/knowledge/entities/retrieval_settings.py)、[Setting Indexing Methods](https://docs.dify.ai/en/cloud/use-dify/knowledge/create-knowledge/setting-indexing-methods)（main `6ed2b12`）
- FastGPT：[search/utils.ts](https://github.com/labring/FastGPT/blob/main/packages/global/core/dataset/search/utils.ts)、[defaultRecall/index.ts](https://github.com/labring/FastGPT/blob/main/packages/service/core/dataset/search/defaultRecall/index.ts)、[defaultRecall/result.ts](https://github.com/labring/FastGPT/blob/main/packages/service/core/dataset/search/defaultRecall/result.ts)、[defaultRecall/rerank.ts](https://github.com/labring/FastGPT/blob/main/packages/service/core/dataset/search/defaultRecall/rerank.ts)、[defaultRecall/utils.ts](https://github.com/labring/FastGPT/blob/main/packages/service/core/dataset/search/defaultRecall/utils.ts)、[search/type.ts](https://github.com/labring/FastGPT/blob/main/packages/global/core/dataset/search/type.ts)、[搜索 API](https://doc.fastgpt.cn/openapi/reference/dataset-search/search)、[知识库双引擎原理](https://doc.fastgpt.cn/guide/dataset/dataset_engine)（main `5dd235e`）
- Onyx：[search/constants.py](https://github.com/onyx-dot-app/onyx/blob/main/backend/onyx/tools/tool_implementations/search/constants.py)、[search_utils.py](https://github.com/onyx-dot-app/onyx/blob/main/backend/onyx/tools/tool_implementations/search/search_utils.py)、[Search API guide](https://docs.onyx.app/developers/guides/search_api_guide)（main `e1afc78`）
- Haystack：[document_joiner.py](https://github.com/deepset-ai/haystack/blob/main/haystack/components/joiners/document_joiner.py)、[misc.py](https://github.com/deepset-ai/haystack/blob/main/haystack/utils/misc.py)、[evaluators](https://github.com/deepset-ai/haystack/tree/main/haystack/components/evaluators)、[DocumentJoiner 文档](https://docs.haystack.deepset.ai/docs/documentjoiner)（main `37cb22d`）
- LlamaIndex：[fusion_retriever.py](https://github.com/run-llama/llama_index/blob/main/llama-index-core/llama_index/core/retrievers/fusion_retriever.py)、[constants.py](https://github.com/run-llama/llama_index/blob/main/llama-index-core/llama_index/core/constants.py)、[retrieval/metrics.py](https://github.com/run-llama/llama_index/blob/main/llama-index-core/llama_index/core/evaluation/retrieval/metrics.py)、[document_summary/retrievers.py](https://github.com/run-llama/llama_index/blob/main/llama-index-core/llama_index/core/indices/document_summary/retrievers.py)（main `5004755`）
- Qdrant：[Hybrid Queries](https://qdrant.tech/documentation/search/hybrid-queries/)、[How to Tune Hybrid Search](https://qdrant.tech/documentation/search-tuning/how-to-tune-hybrid-search/)
- Weaviate：[Hybrid Search](https://docs.weaviate.io/weaviate/concepts/search/hybrid-search)、[BM25 search](https://docs.weaviate.io/weaviate/search/bm25)
- Milvus：[Reranking](https://milvus.io/docs/reranking.md)

**论文与评测口径**

- Cormack, Clarke, Büttcher. *Reciprocal Rank Fusion outperforms Condorcet and individual Rank Learning Methods* (SIGIR 2009)：[PDF](https://plg.uwaterloo.ca/~gvcormac/cormacksigir09-rrf.pdf)
- Thakur et al. *BEIR: A Heterogeneous Benchmark for Zero-shot Evaluation of Information Retrieval Models* (NeurIPS 2021)：[arXiv:2104.08663](https://arxiv.org/abs/2104.08663)（nDCG@10、Recall@100、MRR 等口径）

**本仓库相关基线**

- [docs/semantic-recall.md](../../../docs/semantic-recall.md)：56 正例 + 4 反例；Recall@5 98.2%；`SEMANTIC_MIN_SCORE=0.50` 校准；阈值扫描 0.45–0.60。
- [docs/catalog-search.md](../../../docs/catalog-search.md)：当前 keyword/semantic/hybrid 实现、评分公式（keyword 1.0；semantic cosine；both 1.0+cosine+0.5）。

## 7. 未确认项与限制

- RAGFlow 当前 `main` 的 **Top N 默认值**、rerank 后综合分的具体截断/排序细节未在文档中确认（旧 Python 版本为 `top_n=8`，不作为当前默认引用）。
- Dify **Weighted Score 的默认权重数值**未在源码/官方文档中确认（`Weights` 由请求传入；社区常见 0.7/0.3 仅作传闻，未采用）。
- Dify 内置召回评测仅有 UI「Recall Test」；是否存在独立 Recall@k 脚本**未确认**（检索了 `api/` 相关路径未发现）。
- Onyx Search API 的默认 rerank 模型/是否默认启用 rerank **未确认**；内部搜索当前为 decision-model 排序，与 Search API 路径不同。
- RAGFlow/Dify/FastGPT 均未发现公开的「描述符/摘要检索」benchmark；本调研未运行这些项目的实际检索，只读取默认值与设计。
- 所有 RAG 项目参数均基于其自有语料/评分尺度；feedstock 的 cosine 0.50 仅对 bge-small-zh + 当前演示语料校准，迁移真实语料必须重跑评测。
