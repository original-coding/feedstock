# Embedding 模型对比评测

> 运行日期：2026-12-15（UTC 03:47 / Asia/Shanghai 11:47） · 分支 `t02-embedding` · 脚本：`src/embedding/eval/run_eval.py` · 数据集：`src/embedding/eval/dataset.json` · 服务说明：[embedding.md](embedding.md)

## 1. 目的与范围

为 MVP 默认 embedding 模型选型提供可重复的对比证据。候选：

- `BAAI/bge-small-zh-v1.5`（512 维，中文）
- `sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2`（384 维，多语言）

对比维度：中文语义召回、同义/简称查询、英文标识符/中英混合查询、加载与查询延迟、内存、模型体积、许可证与部署复杂度。

**范围声明**：本评测使用固定的小型合成中文回归集（16 个文档、18 条查询），**不是真实业务语料**，也不用于公开基准选型（本对比未运行 C-MTEB）。T22 另行用公开集 C-MTEB EcomRetrieval 验证了默认模型 `bge-small-zh-v1.5` 的检索基线与 RRF 参数（100,902 标题 / 1,000 查询；dense+BGE 指令 nDCG@10 55.72，与榜单 55.71 对齐；见 [design/semantic-recall.md](design/semantic-recall.md) §5.2），该评测服务于召回方案校准，不改变本节的模型对比结论。结论只代表本回归集与资源指标，**真实业务语料验收未完成**；领域验收需在使用方提供真实语料后补做（`docs/design/acceptance.md` §3.2、§6.3）。

## 2. 环境与可复现性

| 项目 | 值 |
| --- | --- |
| 运行时间 | 2026-12-15T03:47:30Z（bge）/ 03:47:32Z（MiniLM），整轮约 3.8s |
| 主机 | Linux 6.6（WSL2），Intel(R) Core(TM) i7-14700KF，28 逻辑 CPU，15 GiB 内存 |
| Python / fastembed | 3.12.13 / 0.10.0 |
| 执行方式 | 每个模型独立子进程；`--offline`（`HF_HUB_OFFLINE=1`），只读本地缓存 |
| 指标实现 | `src/embedding/eval/run_eval.py`（纯函数部分由 `tests/embedding/test_eval_metrics.py` 校验） |
| 推理路径 | `FastEmbedBackend` + 服务同款 L2 归一化（进程内调用，不经过 HTTP） |
| 运行命令 | `cd src/embedding && uv run python eval/run_eval.py --offline --json-out ../../tmp/embedding-eval.json` |

延迟为单进程、单客户端、无并发、CPU 推理；内存为 `/proc/self/status` 的 `VmRSS`/`VmHWM`（包含 Python、fastembed、onnxruntime 等进程基线，不是纯模型权重占用）。数值随机器负载有波动，比较时看量级与相对关系。

## 3. 模型与版本

| 项目 | bge-small-zh | paraphrase-multilingual-MiniLM-L12-v2 |
| --- | --- | --- |
| 服务 `model_id` | `BAAI/bge-small-zh-v1.5` | `sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2` |
| 服务 `model_version` | `bge-small-zh-v1.5-1` | `paraphrase-multilingual-MiniLM-L12-v2-1` |
| fastembed 实际仓库 | `Qdrant/bge-small-zh-v1.5` | `Qdrant/paraphrase-multilingual-MiniLM-L12-v2-onnx-Q` |
| 模型文件 | `model_optimized.onnx` | `model_optimized.onnx` |
| 缓存快照 revision | `46fbe35fd4374a00fee7de77dfddaeb6dd6a2c59` | `faf4aa4225822f3bc6376869cb1164e8e3feedd0` |
| 维度 | 512 | 384 |
| 许可证（fastembed 元数据） | `mit` | `apache-2.0` |
| 模型文件体积（快照实际文件） | 90.8 MB | 240.5 MB |
| 输入截断（fastembed 描述） | 512 tokens，中文，2023 | 128 tokens，约 50 语言，2019 |

许可证与分发说明：

- 两个候选均为宽松许可证（MIT / Apache-2.0），通过 fastembed 的 ONNX 转换仓库分发（`Qdrant/*`）。许可证信息取自 fastembed `list_supported_models()` 元数据；正式分发前应按实际下载快照核对上游模型卡与权重条款。
- 运行时分发：fastembed（Apache-2.0）、onnxruntime（MIT）、FastAPI/uvicorn 等均为宽松许可证；模型权重在镜像构建期从 `HF_ENDPOINT`（本机 `https://hf-mirror.com`）下载并烘焙进镜像，运行期不再联网。
- 部署复杂度：两者都用同一 fastembed 运行时与同一镜像构建流程，CPU 即可运行；差异主要是模型体积、内存与维度（bge 512 维，索引每条向量多 128 个 float；MiniLM 384 维略省索引空间）。

## 4. 数据集与指标

`src/embedding/eval/dataset.json`：16 个合成文档（收入周报、项目计划、运营周会纪要、人员名单、入职指引、财务报销、薪酬调整、服务网关、容器平台、值班手册、故障复盘、OKR 复盘、采购与供应商、SLA、安全合规、客户支持），18 条查询分三类：

- **语义召回**（7 条）：查询与目标文档无（或极少）字面重叠，如“客户欠款什么时候能收回来”→ 收入周报、“服务响应变慢怎么排查”→ 线上故障复盘。
- **同义/简称**（5 条）：“回款”“周会”“涨薪”“值班”“工单”。其中“回款”同时与收入周报、运营周会纪要相关，相关集合记为 2 个文档，避免不合理惩罚。
- **英文标识符/中英混合**（6 条）：“API gateway”“on-call”“K8s 集群扩容”“OKR”“SLA”“Q3 roadmap”。

方法：

- 查询与文档向量分别做 L2 归一化，按余弦相似度（等价于单位向量点积）降序排序；同分按文档 id 升序，保证可重复。
- **Hit@1**：首个相关文档排名第 1 的查询比例；**Hit@3**：首个相关文档进入前 3 的比例；**Recall@3**：前 3 中命中的相关文档占全部相关文档的比例（多相关文档时才有区别）；**MRR**：首个相关文档排名倒数的均值。
- 延迟：加载时间；16 文档批量嵌入 10 次取 P50；单条查询嵌入 30 次（轮询 18 条查询）取 P50/P95；正式测量前均有 warmup。
- 内存：加载后 `VmRSS` 与评测结束后的峰值 `VmHWM`。
- 模型体积：缓存快照目录中实际文件去重后的大小。

## 5. 结果（2026-12-15 实际运行）

### 5.1 总体指标

| 模型 | 维度 | 许可证 | Hit@1 | Hit@3 | Recall@3 | MRR | 加载 (s) | 单条查询 P50 / P95 (ms) | 批量 16 文档 P50 (ms) | 模型体积 (MB) | 加载后 / 峰值 RSS (MB) |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `BAAI/bge-small-zh-v1.5` | 512 | mit | 77.8% | 94.4% | 94.4% | 0.863 | 0.12 | 1.5 / 2.1 | 23.7 | 90.8 | 207.6 / 221.3 |
| `sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2` | 384 | apache-2.0 | 83.3% | 94.4% | 91.7% | 0.887 | 0.71 | 3.3 / 4.1 | 32.5 | 240.5 | 641.5 / 655.7 |

### 5.2 分类别指标（Hit@1 / MRR）

| 类别 | 查询数 | bge-small-zh Hit@1 | bge-small-zh MRR | MiniLM Hit@1 | MiniLM MRR |
| --- | --- | --- | --- | --- | --- |
| 语义召回（`semantic`） | 7 | 85.7% | 0.929 | 85.7% | 0.929 |
| 同义/简称（`synonym`） | 5 | 100.0% | 1.000 | 60.0% | 0.692 |
| 英文标识符/中英混合（`identifier`） | 6 | 50.0% | 0.672 | 100.0% | 1.000 |

### 5.3 逐查询结果

| # | 类别 | 查询 | 相关文档 | bge-small-zh Top1（分） | bge-small-zh 首个相关排名 | MiniLM Top1（分） | MiniLM 首个相关排名 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| q01 | 语义召回 | 客户欠款什么时候能收回来 | `income-weekly` | `income-weekly`（0.614） | 1 | `income-weekly`（0.639） | 1 |
| q02 | 语义召回 | 服务响应变慢怎么排查 | `incident-review` | `incident-review`（0.658） | 1 | `incident-review`（0.720） | 1 |
| q03 | 语义召回 | 新同事入职要准备什么 | `hiring-guide` | `hiring-guide`（0.693） | 1 | `hiring-guide`（0.687） | 1 |
| q04 | 语义召回 | 下周有哪些重要交付节点 | `project-plan` | `ops-weekly`（0.633） | 2 | `ops-weekly`（0.631） | 2 |
| q05 | 语义召回 | 出差产生的费用怎么报销 | `expense-policy` | `expense-policy`（0.680） | 1 | `expense-policy`（0.597） | 1 |
| q06 | 语义召回 | 谁负责对接外部供应商 | `vendor-procurement` | `vendor-procurement`（0.666） | 1 | `vendor-procurement`（0.669） | 1 |
| q07 | 语义召回 | 数据权限审批 | `security-guide` | `security-guide`（0.719） | 1 | `security-guide`（0.821） | 1 |
| q08 | 同义/简称 | 回款 | `income-weekly`, `ops-weekly` | `income-weekly`（0.618） | 1 | `income-weekly`（0.574） | 1 |
| q09 | 同义/简称 | 周会 | `ops-weekly` | `ops-weekly`（0.606） | 1 | `ops-weekly`（0.620） | 1 |
| q10 | 同义/简称 | 涨薪 | `comp-adjust` | `comp-adjust`（0.613） | 1 | `comp-adjust`（0.661） | 1 |
| q11 | 同义/简称 | 值班 | `oncall-runbook` | `oncall-runbook`（0.627） | 1 | `people-roster`（0.427） | 8 |
| q12 | 同义/简称 | 工单 | `customer-support` | `customer-support`（0.619） | 1 | `people-roster`（0.416） | 3 |
| q13 | 英文标识符/中英混合 | API gateway | `api-gateway` | `api-gateway`（0.592） | 1 | `api-gateway`（0.819） | 1 |
| q14 | 英文标识符/中英混合 | on-call | `oncall-runbook` | `oncall-runbook`（0.621） | 1 | `oncall-runbook`（0.564） | 1 |
| q15 | 英文标识符/中英混合 | K8s 集群扩容 | `k8s-platform` | `k8s-platform`（0.730） | 1 | `k8s-platform`（0.670） | 1 |
| q16 | 英文标识符/中英混合 | OKR | `okr-review` | `k8s-platform`（0.482） | 5 | `okr-review`（0.470） | 1 |
| q17 | 英文标识符/中英混合 | SLA | `sla-policy` | `k8s-platform`（0.482） | 2 | `sla-policy`（0.417） | 1 |
| q18 | 英文标识符/中英混合 | Q3 roadmap | `project-plan` | `api-gateway`（0.548） | 3 | `project-plan`（0.575） | 1 |

> 排名为 1 即 Hit@1；Hit@3 表示首个相关文档进入前 3；Recall@3 为前 3 中命中的相关文档比例；MRR 为首个相关文档排名的倒数均值。

## 6. 分析

1. **中文短查询与同义/简称：bge 明显更稳。** “值班”“工单”两条超短中文查询，bge 都以约 0.62 的首位相似度命中；MiniLM 把“值班”排到第 8、“工单”排到第 3，且首位是 `people-roster`。bge 在同义/简称类 5/5、MRR 1.000；MiniLM 3/5、MRR 0.692。中文查询到中文摘要的语义映射是 MVP 主场景（运营周会、回款、周会等）的核心路径。
2. **英文标识符/缩写：MiniLM 明显更强。** “OKR”“SLA”“Q3 roadmap”三条 bge 分别排第 5、第 2、第 3；MiniLM 全部命中，且“API gateway”相似度 0.819（bge 0.592）。bge 对纯英文短缩写/英文短语的语义空间较弱（中文模型）；“on-call”“K8s 集群扩容”这类与中文混排或较多上下文的查询 bge 仍能命中。
3. **两类共同盲区。** q04“下周有哪些重要交付节点”两模型都把 `ops-weekly` 排在 `project-plan` 前面（`ops-weekly` 文本同时含“人员安排/待办”，与查询字面与语义都更近）；相关文档仍在第 2，Hit@3 命中。这说明摘要措辞与文档间区分度会影响排序，真实语料上需要继续用业务查询回归。
4. **资源：bge 更轻。** 模型体积 90.8 MB vs 240.5 MB（约 1/2.6）；加载后 RSS 207.6 MB vs 641.5 MB（约 1/3.1）、峰值 221.3 vs 655.7 MB；单条查询 P50 1.5 ms vs 3.3 ms（约 2.2 倍）；16 文档批量 23.7 ms vs 32.5 ms；加载 0.12 s vs 0.71 s。内存差异远大于权重体积差异，推测与 ONNX Runtime 会话/arena 及模型结构有关，但趋势与多次运行一致。对 15 GiB 内存的单机 Compose 部署，bge 留出的余量明显更大。
5. **归一化发现（实现相关）。** fastembed 的 MiniLM 输出不是单位范数：未归一化时点积出现 18.05 等值（范数 > 1），bge 输出接近单位范数。评测在计算余弦前显式归一化；服务也对所有后端统一做 L2 归一化。若服务假设“模型输出已归一化”，MiniLM 这类模型会让余弦相似度失真——这验证了服务端显式归一化的必要性。
6. **与中心检索（T22）的关系。** 中心检索已改为 8 通道加权 RRF：名称/标签/路径词法、摘要关键词，以及项目/文件摘要向量与元数据向量；摘要/元数据向量只接受 cosine 不低于各自准入下限（`SEMANTIC_MIN_SCORE=0.50`、`METADATA_MIN_SCORE=0.58`）的候选，下限不套在 RRF 分上（见 [design/semantic-recall.md](design/semantic-recall.md)）。`OKR`、`SLA`、`API gateway`、`on-call`、`K8s` 这类精确 token/标识符由词法通道（名称/标签/路径/摘要关键词）兜底，语义只负责同义与自然语言查询；因此 bge 的英文缩写弱点在 hybrid 下被部分缓解。`Q3 roadmap` 这类“英文词 + 中文摘要不含该英文词”的查询最吃亏（词法不命中；语义排第 3，相似度 0.457）。`0.457` 低于摘要向量准入下限 0.50，在 `semantic` 模式下不命中；真实语料验收时需重跑准入下限与权重标定。**T22 产品范围仅中文语义、不承诺英文语义召回**：英文查询主要依赖词法/精确匹配；NFCorpus（英文）上中文模型 dense nDCG@10 仅 0.0806，仅作背景与权重敏感性证据（见 [design/semantic-recall.md](design/semantic-recall.md) §5.3）。建议真实语料验收时专门覆盖“英文缩写/英文短语查中文摘要”，并考虑在摘要/别名中保留常用英文标识符。

## 7. 结论

- **MVP 默认模型选 `BAAI/bge-small-zh-v1.5`**（服务默认 `model_id=BAAI/bge-small-zh-v1.5`、`model_version=bge-small-zh-v1.5-1`、512 维、L2 归一化）。理由：
  1. 中文短查询、同义/简称查询的 Hit@1 与 MRR 明显更好（5/5、MRR 1.000），直接对应 MVP 的中文运营/项目检索场景；
  2. 模型体积、内存与延迟约为候选的 1/3～1/2，更适合单机 CPU Compose 与后续扩容；
  3. 英文标识符/缩写弱点可由中心词法通道（名称/标签/路径/摘要关键词）命中缓解；`OKR`/`SLA` 等精确 token 不会只依赖语义。T22 当前范围仅中文语义，英文语义不在承诺内。
- **候选 MiniLM 的价值**：整体 Hit@1/MRR 略高（主要来自英文标识符 6/6），且 384 维略省索引空间；但中文短查询不稳定、资源占用明显更高。若后续真实语料显示英文查询占比高，可重新评估 MiniLM，或采用“bge + 英文别名/关键词增强”的组合；T22 当前不考虑英文语义，如改变范围需另立方案、重标定默认参数并重置数据卷重新接入。
- **真实业务语料验收未完成**：本结论只覆盖 16 文档/18 查询的合成回归集与单机资源指标；本对比未跑公开基准（T22 另行用 EcomRetrieval 完成公开召回验证，见 [design/semantic-recall.md](design/semantic-recall.md)），未覆盖真实项目/文件摘要的措辞、长度与分布，也未做并发 HTTP 压测。领域验收需在使用方提供真实语料后按 `docs/design/acceptance.md` 的 L5 流程补做，并记录模型版本与快照 revision。
- **模型版本与数据生命周期**：本次评测对应的权重快照 revision 已记录在上表；部署/换模型时按 `docs/embedding.md` §4 处理：提升 `EMBEDDING_MODEL_VERSION`（或换 `model_id`），重建并重启 embedding 服务后重置数据卷并重新接入（当前版本不保留旧版本/旧数据兼容，不提供回填或重建工具），检索只加载当前模型版本的向量；详见 [deployment.md](deployment.md) 第 6.4 节与 [ADR-0009](adr/0009-descriptor-multivector-rrf-recall.md)。

## 8. 复现

```bash
source /home/lightning/work/feedstock/tmp/toolchain/env.sh
cd src/embedding
uv sync

# 首次需要下载两个模型（经 HF_ENDPOINT，本机为 https://hf-mirror.com）：
uv run python eval/run_eval.py

# 缓存已存在时离线复跑（推荐，结果稳定且不触网）：
uv run python eval/run_eval.py --offline --json-out ../../tmp/embedding-eval.json

# 只跑一个模型或调整测量次数：
uv run python eval/run_eval.py --offline --model BAAI/bge-small-zh-v1.5 --runs 20 --single-runs 50
```

- 脚本默认对比两个候选模型，每个模型独立子进程；`--json-out` 输出完整 JSON（逐查询排名、延迟分布、内存、环境、缓存 revision）。
- 修改 `src/embedding/eval/dataset.json` 可扩充回归集；`tests/embedding/test_eval_metrics.py` 会校验数据集完整性（相关文档存在、类别覆盖、无重复 id）。
- 指标函数（`rank_documents`、`summarize`、`latency_stats`、`load_dataset`）有独立单元测试，保证评测数学与数据集校验可回归。
- 若更换模型/权重或主机，请重新运行并更新本文档的日期、环境、revision 与结果表；不要沿用旧数值。

## 9. 限制

- 合成小样本（16 文档、18 查询、3 类别），统计置信度有限；单条查询的排名变化就会影响 Hit@1 数个百分点。
- 本模型对比未运行公开基准；T22 另用 EcomRetrieval 完成公开召回验证（见 [design/semantic-recall.md](design/semantic-recall.md)），但未使用真实业务语料；不能宣称领域验收通过。
- 英文语义不在 T22 范围：NFCorpus（英文）上中文模型 dense nDCG@10 仅 0.0806，仅作权重敏感性与背景证据；英文查询只保留词法/精确匹配的附带能力，不承诺语义召回。
- 延迟/内存是单进程、无并发、CPU 的进程内测量；未测并发吞吐、长文本（接近 4096 字符）与超过 512 token 截断的真实行为。
- 模型许可证取自 fastembed 元数据，未逐文件复核上游模型卡；分发前需核对实际快照。
- 未评估不同的 query/passage 前缀（两个模型在 fastembed 描述中均标注不需要前缀）；若后续引入前缀策略，需连同重新接入一起重新评测。
