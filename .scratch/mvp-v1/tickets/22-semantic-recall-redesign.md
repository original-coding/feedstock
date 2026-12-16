# T22 语义召回重构：描述符摘要多向量 + 元数据优先加权 RRF（已实现）

> Status: done（2026-12-16 实现、验证并部署演示；设计/公开集/验收证据见下）
> Blocked by: 21
> 交付：迁移/索引/检索/查询参数/评测/文档/演示（实现提交 `9ba374a`；清理历史兼容/无回填工具提交 `76c15f5`；演示部署 `main@76c15f50`）。当前版本不保留历史版本/旧数据兼容，不提供回填或重建工具；四张向量表在 `0001_init.sql` 中定义。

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

## 设计确认（2026-12-16 已拍板）

1. 接受“描述符身份元数据 > 语义；通用摘要关键词默认 0.5 < 语义”（基于公开集）。
2. 接受默认参数：权重 2.5/2.0/1.5/0.5/1.5/1.2/1.0/0.8、k=5、候选 100/路、融合池 100、floors 0.58/0.50。
3. 接受查询参数：`top_k`（与 `page_size` 互斥、不与 `page>1` 同用）、`candidate_k`、`rrf_k`、floors、三组权重；组权重缩放；不实现 rerank。
4. 文件级 `expected_files` 仅可选统计，不作门禁；`matched_files` 可空。
5. 公开集以 EcomRetrieval 为主，NFCorpus 仅背景；真实语料门禁待 L5 标注后确定（建议项目 Recall@5 ≥95% + 候选 Recall@100 参考）。
6. `docs/design/semantic-recall.md`、ADR-0009、文档与实现同批完成；后续实施子 ticket 视需要拆分。

## 实现与验证（2026-12-16）

- **代码**：`src/core/migrations/0001_init.sql`（含四张向量表）、`src/core/model/model.go`（`ProjectMetadataText`/`FileMetadataText`）、`src/core/ingest/service.go`、`src/core/catalog/patch.go`、`src/core/search/{search,retrieval}.go`、`src/surfaces/http/{search_handlers,server}.go`、`spec/openapi/center-v1.yaml` + SDK 生成物、`src/core/app/config.go`、`docker/compose.yaml`、`scripts/dev-up.sh`。
- **测试**：`go test ./...` 全绿；`tests/center` 全绿（新增 `search_t22_test.go` 元数据词法/向量、权重/查询参数/校验、模式、文件通道；ingest/catalog 按字段重嵌入测试）；`bash scripts/e2e.sh --with-gates` 全绿（后端 60/60、Web、日志 0、Go/契约/embedding/Web 门禁）；演示 UI 冒烟 **32/32**。
- **演示部署**：`/home/lightning/work/feedstock-demo`，`main@76c15f50`（无历史兼容清理后；检索行为与 `main@9ba374a40` 一致）；演示集 semantic/hybrid Recall@5 100%、Recall@1 98.2%、候选 Recall@100 100%、反例 1/4；`招聘数据` 首位招聘面试题库、`FAQ` 命中客服常见问题。
- **兼容性**：按要求不保留历史版本/旧数据兼容；不提供回填、迁移或原地重建工具/命令；换模型或向量方案变化时重置数据卷并重新接入。
- **文档**：`docs/design/semantic-recall.md`、`docs/adr/0009-descriptor-multivector-rrf-recall.md`、`docs/semantic-recall.md`、`docs/catalog-search.md`、`docs/current.md`、`docs/deployment.md`、`docs/embedding-eval.md`、`docs/demo.md`、`README.md`、`docs/README.md` 等。
- **已知取舍**：仅中文语义；无 rerank/正文 chunk/BM25（摘要关键词仍为空白 token 子串）；审计 reason 仍为 mode/ok（不记录 q/参数）；名称/标签反向匹配仅限短关键词标签，长自然语言查询不做反向包含；`candidate_k` 同时限制每通道与融合池（`total` ≤ candidate_k）；不保留历史兼容/无回填/reindex。

## Comments

- 2026-12-16：完成开源调研、EcomRetrieval 公开评测与设计 v2；未改运行时代码/未重部署演示。
- 2026-12-16：完成 NFCorpus 快速补充验证与体量/耗时评估；公开集验收建议 Ecom 为主，NFCorpus 仅基线/权重敏感性，MIRACL/T2 暂不跑。
- 2026-12-16：产品确认**当前不考虑英文** → 不引入英文/多语言模型、不做英文语义承诺/门禁；语义以中文 `bge-small-zh-v1.5` 为准，英文仅词法/精确匹配附带能力；NFCorpus 保留为背景证据。
- 2026-12-16：实现合入 `main@9ba374a`；E2E/Go/契约/冒烟全绿；演示重部署并完成召回基线实测（见 docs/semantic-recall.md §5）；文档/ADR/验收补记完成。
- 2026-12-16：按要求清理历史版本兼容：删除 reindex/回填、`0003` 迁移（四表并入 0001）、评测旧参数别名与旧设计对照；重新跑 Go/E2E/冒烟并重部署（`main@76c15f5`）。
