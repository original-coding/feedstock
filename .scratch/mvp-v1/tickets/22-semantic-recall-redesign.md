# T22 语义召回重构设计：描述符摘要多向量 + 元数据优先 RRF（讨论稿 v2）

> Status: proposed（设计已按 2026-12-16 确认定稿：方案 C、默认参数、查询参数、公开集范围、中文范围；待进入实现）
> Blocked by: 21
> 写入范围（设计阶段）：`notes/kb-semantic-recall-research.md`、`notes/semantic-recall-design.md`、`notes/public-ecom-benchmark.md`、`notes/public-ecom-results.json`、`scripts/public-recall-eval.py`、本 ticket。

## 背景与已确认决策

- 产品明确：描述符 = 知识库 chunk；摘要 = 向量化原始内容（不切正文）；召回优先、能匹配到即可。
- 已确认：
  1. 方案 C：摘要向量 + 元数据向量（项目 name+tags；文件 path）。
  2. 词法/元数据参与召回与排序，权重高于语义；不新增匹配原因字段。
  3. 文件同样方式；文件元数据只用自身路径，不继承项目名/标签；**不要求匹配项目内文件**（项目级命中即可，`matched_files` 可空，文件级 Recall 不作门禁）。
  4. 参考开源知识库设计；用**公开数据集**测试并参考同类项目召回。
  5. **查询时允许传相关参数，未传用系统默认值**。
  6. 摘要/标签写作规范纳入约定；semantic 词法仅限元数据；升级仅在向量方案/模型/索引字段变化时重建（不无条件重建）；docs/design/ADR 等前序完成后再落。

## 调研与公开评测产出

- 调研：`notes/kb-semantic-recall-research.md`（RAGFlow/Dify/FastGPT/Onyx/Haystack/LlamaIndex + Qdrant/Weaviate/Milvus；2026-12-15 源码/文档）。
- 公开集：`notes/public-ecom-benchmark.md`、`notes/public-ecom-results.json`、脚本 `scripts/public-recall-eval.py`。
  - C-MTEB/EcomRetrieval：100,902 商品标题 / 1,000 查询 / 1 qrel 每查询；embedding `bge-small-zh-v1.5`。
  - 公开基线对齐：dense+BGE 指令 nDCG@10 **55.72** vs C-MTEB 公开 **55.71**。
  - 校准 RRF（BM25 0.5 / dense 1.0，k=5）：R@5 66.8%、R@10 76.7%、R@100 91.6%、nDCG 58.19；优于 dense（65.0/73.2/89.2/56.86）与 BM25（51.1/58.3/80.7/44.02）。
  - FastGPT 默认 equal RRF k=60：R@100 91.2%、nDCG 53.41；RAGFlow 权重比 0.7/0.3：nDCG 51.01（线性近似 47.39）→ 默认参数依赖数据，需查询时覆盖。
  - 通用 BM25 权重高于语义在 Ecom 上降低 R@5/R@10/nDCG（最佳 0.4–0.6×语义）；k=2–5 优于 60；floor 0.50 在混合下基本无损。
- 补充公开集 NFCorpus（title+body，3,633 docs / 323 queries / 12,334 qrels，约 1–2 分钟）：`notes/public-nfcorpus-benchmark.md`、脚本 `scripts/public-title-recall-eval.py`；BM25 title+body nDCG@10 0.3102（BEIR 公开约 0.325）；中文模型 dense 仅 0.0806，元数据优先 RRF 0.198 低于 BM25/RAGFlow 比例 0.282 → 英文/弱语义场景需调高词法、调低语义；不构成元数据设计公平验证。MIRACL-zh（~733MB 压缩/10 分片/15–30+ 分钟）与 T2Retrieval（118k 长文/无 title）不建议现在跑。
- 设计 v2：`notes/semantic-recall-design.md`：
  - 8 通道加权 RRF：名称 2.5 / 标签 2.0 / 路径 1.5 / 项目元数据向量 1.5 / 文件元数据向量 1.2 / 项目摘要向量 1.0 / 文件摘要向量 0.8 / 摘要关键词 0.5；**身份元数据 > 语义，通用摘要关键词按公开集校准为 0.5**。
  - k=5（扫 2/5/10/20/60）；候选 100/路、融合池 100；META_FLOOR=0.58、SEMANTIC_FLOOR=0.50（仅向量通道准入）；词法/元数据命中无条件；无词法且无向量候选才空。
  - 项目级命中即可；best-per-channel 聚合；`matched_by` 不变。
  - 查询参数：`search_mode`、`top_k`、`candidate_k`、`rrf_k`、`semantic_min_score`、`metadata_min_score`、`lexical_weight`、`metadata_weight`、`semantic_weight`（缺省用系统默认；契约/SDK/审计同批更新）。
  - 评测：演示 56+4 回归 + EcomRetrieval 公开集 + 真实语料 150–300 条 dev/holdout + bootstrap CI；项目 Recall@k 主门禁、候选 Recall@100、MRR/nDCG、反例、分类别、消融。

## 待拍板

1. 是否接受“描述符身份元数据 > 语义；通用摘要关键词默认 0.5 < 语义”（基于公开集）？
2. 默认参数初值（权重/k=5/候选 100/池 100/floors 0.58/0.50）是否接受？
3. 查询参数 `top_k` 与 `page/page_size` 的互斥规则；组权重缩放是否够用；是否占位 `rerank`（默认 off，不实现）？
4. 文件级 expected_files 是否仅作可选统计（不作门禁）？
5. 真实语料门禁值；公开集是否仅 Ecom 或需再加带 title+body 的公开集验证元数据通道？
6. 前序完成后：落 `docs/design/semantic-recall.md` + ADR + 实施子 ticket。

## Comments

- 2026-12-16：完成开源调研、EcomRetrieval 公开评测与设计 v2；未改运行时代码/未重部署演示。
- 2026-12-16：完成 NFCorpus 快速补充验证与体量/耗时评估；公开集验收建议 Ecom 为主，NFCorpus 仅基线/权重敏感性，MIRACL/T2 暂不跑。
- 2026-12-16：产品确认**当前不考虑英文** → 不引入英文/多语言模型、不做英文语义承诺/门禁；语义以中文 `bge-small-zh-v1.5` 为准，英文仅词法/精确匹配附带能力；NFCorpus 保留为背景证据。
