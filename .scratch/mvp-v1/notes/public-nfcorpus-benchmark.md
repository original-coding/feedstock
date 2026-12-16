# 公开数据集补充验证：BEIR/NFCorpus（标题=元数据，正文=摘要）

> 目的：在带 title + 正文的公开语料上验证“元数据优先 + 摘要语义 + 词法”的 RRF 设计，并回答“再验证其他公开集是否值得/要多久”。日期：2026-12-16。
> 脚本：`scripts/public-title-recall-eval.py`；结果：`public-nfcorpus-results.json`。
> 结论先行：NFCorpus 体量小、跑得快，但它是**英文**语料，而生产 embedding 是中文 `bge-small-zh-v1.5`；dense 分数失真，所以它只能验证 BM25 基线与“语义弱时权重必须重新校准”，**不能**公平验证本设计的元数据向量/元数据优先排序。正式元数据通道验证仍需匹配语言的公开集或真实中文语料。MIRACL-zh 体量过大（~733MB 压缩、10 分片），T2Retrieval 无标题元数据且 118k 长文；均不建议现在投入。

## 1. 数据集体量与耗时（实测/评估）

| 数据集 | 规模 | 下载/磁盘 | 本机运行耗时 | 是否有 title 元数据 | 结论 |
| --- | --- | --- | --- | --- | --- |
| C-MTEB EcomRetrieval（已完成） | 100,902 标题 / 1,000 查询 / 1,000 qrels | ~8.7MB | 首次约 4–5 分钟（含 embedding 3.5 分钟）、缓存后约 1–2 分钟 | 仅标题文本，无独立 title/tags | 中文公开主验证（已做） |
| BEIR NFCorpus（本次） | 3,633 docs / 323 test queries / 12,334 qrels | ~3.5MB | 约 1–2 分钟（embedding 约 1 分钟） | 有 title + text | 快速跑完；英文 + 中文模型不匹配，仅验证 BM25 基线与权重敏感性 |
| MIRACL zh | 10 个语料分片，压缩约 733MB（解压后数 GB）；topics/qrels 小 | ~733MB+ | 全量 embedding/检索预计 15–30 分钟以上，占用 GB 级磁盘 | 有 title + text | 体量大，不建议现在全量跑；可后续用子集或匹配模型再评估 |
| C-MTEB T2Retrieval | 118,605 passages / 22,812 queries / 118,932 qrels | 下载 157MB（正文 266MB） | 全量 embedding/检索较久（长文、查询多） | 无独立 title 字段 | 无元数据且 Ecom 已覆盖中文，暂不需要 |

## 2. NFCorpus 结果（323 test queries / 12,334 qrels）

| 方案 | R@1 | R@5 | R@10 | R@100 | MRR@10 | nDCG@10 |
| --- | --- | --- | --- | --- | --- | --- |
| dense_body（bge-small-zh） | 0.105 | 0.198 | 0.254 | 0.542 | 0.150 | 0.0806 |
| dense_title（bge-small-zh） | 0.121 | 0.214 | 0.248 | 0.495 | 0.158 | 0.0795 |
| bm25_body | 0.430 | 0.625 | 0.684 | 0.771 | 0.511 | 0.3042 |
| **bm25_title+body** | **0.443** | **0.635** | **0.687** | **0.774** | **0.519** | **0.3102** |
| bm25_title | 0.337 | 0.511 | 0.567 | 0.709 | 0.410 | 0.2187 |
| title_lexical_coverage | 0.276 | 0.437 | 0.474 | 0.659 | 0.342 | 0.1838 |
| rrf_equal(title+body BM25, dense_body, k=60) | 0.251 | 0.449 | 0.601 | 0.777 | 0.341 | 0.1979 |
| rrf_ragflow_ratio 0.7 BM25 / 0.3 dense（k=60） | 0.378 | 0.613 | 0.684 | 0.774 | 0.473 | 0.2823 |
| rrf_fastgpt_equal（k=5） | 0.313 | 0.560 | 0.650 | 0.780 | 0.425 | 0.2405 |
| rrf_metadata_first（title_lex 2.5,title_vec 1.5,bm25_body 0.5,dense_body 1.0,k=5） | 0.297 | 0.455 | 0.502 | 0.746 | 0.366 | 0.1984 |
| rrf_metadata_first（k=60） | 0.248 | 0.464 | 0.517 | 0.684 | 0.333 | 0.1843 |
| rrf_vec_only（title 1.5, body 1.0, k=5） | 0.133 | 0.229 | 0.297 | 0.533 | 0.176 | 0.0929 |

- **协议对齐**：BEIR 公开 NFCorpus BM25 nDCG@10 约 **0.325**；我们 BM25 title+body 为 **0.3102**（正文截断 2000 字符、简单英文分词），量级一致，说明 BM25/评测协议基本可信。
- **dense 失效**：`bge-small-zh` 在英文上 nDCG@10 仅 0.08；此时：
  - 元数据优先 RRF（title 词法 2.5 + title 向量 1.5 + body BM25 0.5 + body dense 1.0）nDCG 0.198，低于 BM25 0.310；
  - 提高 BM25 权重的 RAGFlow 比例（0.7/0.3）nDCG 0.282，明显更好；
  - 说明：**当语义通道弱/语言不匹配时，通用词法权重应更高、语义权重应更低**；与 Ecom（中文、语义强）上“通用 BM25 权重 0.5”的结论不矛盾——默认权重必须按模型/语料/语言标定，查询参数覆盖是必要的。
- **元数据通道**：NFCorpus 查询为自然语言，title 精确/子串命中很少；title 覆盖词法 + title 向量在本设置下无法弥补 dense 的语言劣势；因此不能据此判断“元数据优先”设计好坏。需要匹配语言的 title+body 公开集或真实中文语料验证。

## 3. 建议

1. **公开集验收以 C-MTEB/EcomRetrieval 为主**（中文、100k 全量、与公开 bge-small-zh-v1.5 基线对齐）；NFCorpus 作为快速基线/权重敏感性验证，不作为设计验收依据。
2. **不建议现在全量跑 MIRACL-zh（~733MB、10 分片、15–30+ 分钟）或 T2Retrieval（无 title、118k 长文）**：收益低、耗时长；等真实中文业务语料（L5）或后续需要时，可做 MIRACL-zh 子集/匹配模型验证。
3. **默认权重仍按中文生产模型 + Ecom + 演示集校准**（名称 2.5 / 标签 2.0 / 路径 1.5 / 项目元数据 1.5 / 文件元数据 1.2 / 项目摘要 1.0 / 文件摘要 0.8 / 摘要关键词 0.5、k=5）；部署到其他语言/模型时，用查询参数（`lexical_weight`/`semantic_weight`/`rrf_k` 等）或配置重标定。
4. 元数据通道的正式验证：优先在真实中文业务语料（L5）建带 name/tags/path 的标注集；如必须公开集，需引入英文/多语言 embedding 模型或中文 title+body 公开集（MIRACL-zh 子集）另做一轮。

## 4. 复现

```bash
PYTHONPATH=tmp/public-bench/pylibs python3 scripts/public-title-recall-eval.py \
  --data-dir tmp/public-bench/nfcorpus --out-json tmp/public-bench/nfcorpus/results.json
```
（默认从 hf-mirror 下载 corpus/queries/qrels；embedding 地址自动从 `feedstock-demo-embedding-1` 解析，可用 `--embed-url` 指定。）
