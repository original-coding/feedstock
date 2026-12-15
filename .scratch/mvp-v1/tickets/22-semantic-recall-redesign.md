# T22 语义召回重构设计：描述符摘要多向量 + 元数据优先 RRF（讨论稿）

> Status: proposed（等待设计讨论通过后实施；本轮不改代码）
> Blocked by: 21
> 写入范围（设计阶段）：`.scratch/mvp-v1/notes/kb-semantic-recall-research.md`、`.scratch/mvp-v1/notes/semantic-recall-design.md`、本 ticket、`.scratch/mvp-v1/README.md`。

## 背景与目标

- 产品明确：描述符就是知识库场景的 chunk；摘要就是向量化的原始内容，不切正文；只要能匹配到即可。
- 现有 T20/T21 实现仍为“名称+标签+摘要”单向量 + 文件摘要向量 + 绝对阈值 0.50：纯 semantic Recall@5 98.2%（漏标签型 FAQ）；用户要求提高召回并参考开源知识库项目。
- 产品已确认（1–5）：
  1. 方案 C：摘要向量为主 + 轻量元数据向量（项目 name+tags；文件 path）；
  2. 允许词法/元数据参与召回与排序，且排序权重高于语义本身；**不新增匹配原因字段**；
  3. 文件走同样方式；文件元数据只用文件自身信息（路径），不继承项目名称/标签；
  4. 阈值/返回量参考开源知识库项目的多路召回/top-K 设计；semantic 的词法只限元数据（名称/标签/路径），摘要关键词归 keyword/hybrid；
  5. 摘要写作规范纳入约定。

## 设计产出

- 调研：`.scratch/mvp-v1/notes/kb-semantic-recall-research.md`（RAGFlow、Dify、FastGPT、Onyx、Haystack、LlamaIndex、Qdrant/Weaviate/Milvus；2026-12-15 官方文档/源码）。
- 设计草案：`.scratch/mvp-v1/notes/semantic-recall-design.md`：
  - 索引：项目摘要向量 + 项目元数据向量（name+tags）；文件摘要向量 + 文件元数据向量（path）；名称/标签/路径词法；独立重嵌入触发；
  - 检索：8 信号通道加权 RRF（name 2.5 / tag 2.0 / path 1.5 / summary-keyword 1.2 / project-meta-vec 1.5 / file-meta-vec 1.2 / project-summary 1.0 / file-summary 0.8），k=60（扫 20/60/61）；META_FLOOR=0.58、SEMANTIC_FLOOR=0.50 仅作各向量通道准入，不套 RRF 分；词法/元数据命中无条件保留；best-per-channel 项目聚合；文件级 matched_files；契约不变、无新匹配原因字段；
  - 评测：项目+文件双级标注、Recall@1/3/5/10、MRR、nDCG@10、候选 Recall@100、分类别、反例、dev/holdout、bootstrap CI；扩展至 150–300 条真实查询；
  - 离线原型（演示 56+4）：semantic Recall@1 98.2% / @3,@5 100%；hybrid @1,@3,@5 100%；MRR 0.988/1.000；反例 1/4。
- 待确认：文件级标注范围、门禁值、参数初值、升级重建向量、固化 docs/design+ADR。

## 下一步（待拍板）

1. 确认设计稿与参数初值；
2. 落 `docs/design/semantic-recall.md` + ADR；
3. 实施迁移/索引/检索/评测（拆子 ticket），影子对比后切默认并更新文档/演示。
