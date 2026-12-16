# 语义检索召回率评测（T22：8 通道加权 RRF）

[返回文档索引](README.md) · [检索实现](catalog-search.md) · [独立演示部署](demo-deploy.md) · [演示脚本](demo.md)

语义检索的第一目标是**不漏掉相关项目**（召回率），其次才是返回结果的数量与排序。T22 起检索改为**描述符摘要向量 + 元数据向量 + 词法**的 8 通道加权 RRF 多路召回；本文说明如何用 `./demo.sh eval` 在真实 API 上评测召回、扫描查询参数并设置门禁，以及演示集、公开集与真实语料（L5）的评测口径。

> 评测对象是**演示语料**（12 个项目 / 29 个文件，合成数据）。真实业务语料验收（L5）尚未完成；真实语料需按第 7 节替换/扩充查询集后重新评测与标定，不能直接引用演示集或公开集的数字作为领域验收结论。
>
> 设计依据：[语义召回设计](design/semantic-recall.md) 与 [ADR-0009 描述符多向量与加权 RRF 召回](adr/0009-descriptor-multivector-rrf-recall.md)；设计输入：`.scratch/mvp-v1/notes/semantic-recall-design.md`（设计稿）、`.scratch/mvp-v1/notes/kb-semantic-recall-research.md`（开源调研）、`.scratch/mvp-v1/notes/public-ecom-benchmark.md`、`.scratch/mvp-v1/notes/public-nfcorpus-benchmark.md`（公开集）。

## 1. 一键评测（纯 live API）

独立演示部署后（或仓库内用 `--dir` 指向部署目录），运行：

```bash
cd /home/lightning/work/feedstock-demo
./demo.sh eval
```

评测脚本 `scripts/semantic-recall-eval.py` 只通过**真实 `/api/v1/search`** 评测，不直连 Docker DB / embedding 服务：

- 复用 `tests/e2e/e2e_common.py` 的登录 + OAuth2 PKCE 流程（默认 `zhangwei / DemoUser123`）；不创建 PAT、不修改账号状态。
- 对查询集每条正例/反例调用 `POST /api/v1/search`：默认 `search_mode=semantic`、`candidate_k=100&page_size=100`（取满融合候选池）；也支持 `--search-mode hybrid|keyword`。
- 所有参数扫描与基线覆盖都通过 `/search` 的 T22 查询参数传递（`rrf_k`、`semantic_min_score`、`metadata_min_score`、`lexical_weight`、`metadata_weight`、`semantic_weight`、`candidate_k`），不再离线重算向量/融合。
- 权限、可见性、过滤与排序完全走服务端；评测结果与 `zhangwei` 账号实际可见范围一致。
- 门禁：默认 **Recall@5 ≥ 95%** 且 **反例有命中条数 ≤ 2**；不满足退出码 `1`，环境/登录/接口/参数失败退出码 `2`。可用 `--min-recall`、`--max-negative-hits` 调整。
- 报告：`--json-out <文件>` 写出机器可读结果（`schema_version=2`，含基线、各扫描变体、bootstrap CI 与门禁）；例如 `./demo.sh eval --json-out app/tmp/demo/semantic-recall-report.json`。

仓库内（未进入部署目录时）：

```bash
python3 scripts/semantic-recall-eval.py --dir /home/lightning/work/feedstock-demo
python3 scripts/semantic-recall-eval.py --dir <部署目录> --no-sweep                       # 只跑当前默认基线（快速）
python3 scripts/semantic-recall-eval.py --dir <部署目录> --search-mode hybrid            # hybrid 回归
python3 scripts/semantic-recall-eval.py --dir <部署目录> --sweep 'rrf_k=2,5,20,60;lexical_weight=0.5,1,2'
python3 scripts/semantic-recall-eval.py --dir <部署目录> --param semantic_weight=0.5 --param lexical_weight=2
python3 scripts/semantic-recall-eval.py --dir <部署目录> --queries <真实查询集.json> --bootstrap 1000 --json-out <报告.json>
```

兼容旧参数：`--threshold <0..1>` 等价于 `--param semantic_min_score=<值>`；裸数值 `--sweep 0.45,0.50,0.55` 等价于 `semantic_min_score=...`。`--min-recall`、`--max-negative-hits`、`--sweep`/`--no-sweep`、`--json-out`、`--queries`、`--dir` 保持可用。

常用选项一览：

| 选项 | 说明 |
| --- | --- |
| `--dir <目录>` | 演示部署目录（含 `deploy.env`、`app/`）；默认自动探测 |
| `--queries <JSON>` | 查询集；默认 `tests/semantic-recall/queries-demo.json` |
| `--search-mode semantic\|hybrid\|keyword` | 检索模式（默认 `semantic`） |
| `--candidate-k <1..500>` / `--page-size <1..200>` | 评测取候选深度（默认 `100` / `100`；候选 Recall@100 需要均 ≥100） |
| `--param KEY=VALUE` | 基线查询参数覆盖（可重复）；支持的键为 `candidate_k`、`rrf_k`、`semantic_min_score`、`metadata_min_score`、`lexical_weight`、`metadata_weight`、`semantic_weight`（不含 `top_k`，见 2.2） |
| `--threshold <0..1>` | 兼容旧参数，等价 `--param semantic_min_score=...` |
| `--min-recall <0..1>` / `--max-negative-hits <n>` | 门禁（默认 `0.95` / `2`） |
| `--sweep <spec>` / `--no-sweep` | 单因子参数扫描（默认开启，见第 4 节）；`--no-sweep` 只跑基线 |
| `--bootstrap <n>` / `--bootstrap-seed <n>` | bootstrap 重采样 95% CI（默认关闭；真实语料 holdout 建议 `1000`） |
| `--concurrency <n>` / `--timeout <秒>` | 并发请求数（默认 4）/ 单请求超时（默认 60s） |
| `--username` / `--password` | 评测账号（默认 `zhangwei / DemoUser123`） |
| `--json-out <文件>` | 写出 JSON 报告 |

## 2. T22 检索设计与查询参数

### 2.1 8 通道加权 RRF

检索单元 = 描述符：项目（名称、标签、摘要）与文件（路径、摘要）；向量化原文仅摘要，不切正文。各通道独立排序后按加权 RRF 融合：

```text
score(p) = Σ_c  w_c / (k + rank_c(p))        # k = rrf_k，默认 5
```

| 通道 | 命中信号 | 权重 | semantic | keyword | hybrid（默认） |
| --- | --- | --- | --- | --- | --- |
| 名称词法 | 查询与项目名称全等（tier 2）/ 查询是名称子串（tier 1）；tier 仅用于通道内排序与最终并列，不改权重 | 2.5 | ✅ | ✅ | ✅ |
| 标签词法 | 标签全等（tier 2）/ 查询是标签子串，或短关键词查询（≤8 rune、无空白）包含标签（tier 1） | 2.0 | ✅ | ✅ | ✅ |
| 路径词法 | 命中文件路径/分段/文件名（全等 tier 2 / 子串 tier 1，同上） | 1.5 | ✅ | ✅ | ✅ |
| 摘要关键词 | 项目侧 `名称+标签+摘要`（`ProjectSearchText`）/ 文件侧文件摘要关键词 | 0.5 | ❌ | ✅ | ✅ |
| 项目元数据向量 | 项目 `名称+排序后标签` 向量 cosine ≥ `metadata_min_score` | 1.5 | ✅ | ❌ | ✅ |
| 文件元数据向量 | 文件 `路径` 向量 cosine ≥ `metadata_min_score` | 1.2 | ✅ | ❌ | ✅ |
| 项目摘要向量 | 项目摘要向量 cosine ≥ `semantic_min_score` | 1.0 | ✅ | ❌ | ✅ |
| 文件摘要向量 | 文件摘要向量 cosine ≥ `semantic_min_score` | 0.8 | ✅ | ❌ | ✅ |

要点：

- **描述符身份信号**（名称/标签/路径/项目元数据向量/文件元数据向量）权重均高于摘要语义；通用摘要关键词按公开集校准为 0.5（低于摘要语义），详见第 6 节公开集。
- 向量下限只作用于**向量通道准入**（默认 `semantic_min_score=0.50`、`metadata_min_score=0.58`），不套在 RRF 分上；词法/元数据词法命中**不受准入下限影响、无条件保留**（但仍受每通道 `candidate_k` 候选深度限制）。无结果仅当无任何词法命中且所有向量通道无候选。
- 词法的精确/子串等级（tier 2/1）**不改变通道权重**：它只决定该通道内候选排序，并在 RRF 同分时作为精确层次参与最终并列；名称/标签/路径的通道权重固定为 2.5/2.0/1.5。摘要关键词通道的项目检索文本为名称+标签+摘要（`ProjectSearchText`），文件侧为文件摘要；`semantic` 不启用该通道。
- 每通道候选深度与融合池默认 `candidate_k=100`；最终返回由 `page_size` 或 `top_k` 决定（上限 200）。
- **项目级命中即可**：项目名称/标签/元数据命中即返回项目卡片，`matched_files` 可为空；文件命中通过 best-per-channel 把项目带入候选并写入 `matched_files`。
- 排序并列：RRF 分降序 → 精确层次 → `updated_at` 降序 → `project_id`/路径升序。
- 响应契约与 `matched_by`（`keyword`/`semantic`/`both`）不变；审计 `reason` 仍为 `mode`/`ok`。

`semantic` 不含摘要关键词；`keyword` 不调用 embedding；`hybrid` 启用全部 8 通道。

### 2.2 `/search` 查询参数（缺省 = 系统默认）

| 参数 | 范围 | 默认 | 说明 |
| --- | --- | --- | --- |
| `top_k` | 1..200 | 未传时用 `page_size` | 最终返回项目数；与 `page_size` 互斥，且不允许 `page>1`；不传沿用 `page`/`page_size` |
| `candidate_k` | 1..500 | 100 | 每通道候选深度与融合池上限 |
| `rrf_k` | 1..1000 | 5 | RRF 平滑常数（扫描 2/5/20/60） |
| `semantic_min_score` | 0..1 | 0.50 | 摘要向量通道准入下限 |
| `metadata_min_score` | 0..1 | 0.58 | 元数据向量通道准入下限 |
| `lexical_weight` | 0..5 | 1.0 | 词法组整体缩放（名称/标签/路径/摘要关键词按内部比例） |
| `metadata_weight` | 0..5 | 1.0 | 元数据向量组整体缩放（项目/文件按内部比例） |
| `semantic_weight` | 0..5 | 1.0 | 摘要向量组整体缩放（项目/文件按内部比例） |

原有 `q`、`search_mode`、过滤条件（`tag`、`connector_id`、`classification`、`project_name`、`path`、`updated_from`、`updated_to`、`access_status`）、`page`/`page_size` 保留。参数非法返回 `422 validation.failed`（字段定位）；参数仅影响本次请求的召回/排序，不影响权限、可见性与条数上限。系统默认由部署配置/env 决定（`CANDIDATE_K`、`RRF_K`、`SEMANTIC_MIN_SCORE`、`METADATA_MIN_SCORE`、`LEXICAL_WEIGHT`、`METADATA_WEIGHT`、`SEMANTIC_WEIGHT`），未传参数时使用系统默认。

## 3. 查询集与指标

查询集：`tests/semantic-recall/queries-demo.json`（随代码快照进入部署目录）。

- **56 条正例**，类别：
  - `name` 12 条：项目名称直接查询（如 `招聘面试题库`、`数据治理规范`）；
  - `short` 22 条：短词/标签（如 `招聘`、`回款`、`收入`、`差旅`、`预算底稿`、`代码评审`）；
  - `natural` 21 条：自然语言/同义改写（如 `招聘数据`、`本周回款情况`、`研发代码评审流程`、`客户拜访话术`）；
  - `tag` 1 条：`FAQ`（标签/路径词法回归）。
- **4 条反例**：与语料无关的查询（如 `量子纠缠火星殖民xyz`、`员工食堂菜单`），用于观察误召回。
- 每条正例：`expected` 为主要期望项目；`acceptable` 为可接受的其它项目（如 `预算` 可接受 `市场活动素材` 或 `财务报销指南`）。**Recall@k 以命中 `expected ∪ acceptable` 为准**；`strict_recall@5` 只认 `expected`。
- 可选 `expected_files`（当前 12 条文件型查询）：仅用于文件级参考指标，**不作门禁**；`matched_files` 可空（项目级命中即可）。
- 回归备注（`notes` 字段）：`招聘数据` 首位必须为 `招聘面试题库`，`数据治理规范` 若出现必须排在其后；`FAQ` 在 semantic/hybrid 下应经标签/路径词法命中 `客服常见问题`。

指标（项目级为主）：

| 指标 | 定义 |
| --- | --- |
| Recall@1/3/5/10 | top-k 中命中 `expected ∪ acceptable` 的正例占比 |
| strict Recall@5 | top-5 中命中 `expected` 的正例占比（不接受 `acceptable` 兜底） |
| MRR | 候选全列表中首个命中 `expected ∪ acceptable` 的名次倒数均值 |
| nDCG@10 | BEIR 口径二值相关（`expected ∪ acceptable`），IDCG 按相关项目数截断到 10 |
| 候选 Recall@100 | `candidate_k=100&page_size=100` 的融合候选池（top-100）中命中任一的占比；候选深度不足时按实际深度标注。live API 只能观测融合后的候选池，单通道候选集需离线消融脚本 |
| 零结果率 | 返回 0 条的正例占比 |
| 平均返回 | 正例平均返回项目数 |
| 反例命中 | 4 条反例中有任意返回的条数（及总返回条数、命中明细） |
| 分类别 Recall@5 | 按 `name`/`short`/`natural`/`tag` 分组统计（JSON 同时给出 hit1） |
| 文件级（可选） | 仅对含 `expected_files` 的查询，按返回项目顺序展开 `matched_files` 计算 file Recall@5/10、MRR；**不作门禁** |
| bootstrap 95% CI | `--bootstrap N` 时对 Recall@5、strict@5、MRR、nDCG@10、候选 Recall@100 有放回重采样（默认 seed=42） |

控制台会输出基线各项指标、分类别、反例命中明细、未命中 top、`招聘数据`/`FAQ` 等重点查询 top，以及参数扫描对比表；JSON 报告含逐查询明细与各变体指标/CI。

## 4. 参数扫描

默认扫描为**单因子扫描**：以当前基线为基准（默认即系统默认参数 + 评测取候选 `candidate_k=100&page_size=100`），每次只覆盖一个查询参数，其余保持基线，便于看各参数的边际影响。默认维度：

```text
rrf_k=2,5,20,60
lexical_weight=0.5,1,2
metadata_weight=0.5,1,2
semantic_weight=0.5,1,2
semantic_min_score=0.45,0.50,0.55
metadata_min_score=0.55,0.58,0.62
```

`--sweep` 格式为 `name=v1,v2;name2=v1,v2`（`;` 分隔参数，`,` 分隔取值）；可只扫部分维度，如 `--sweep 'rrf_k=2,5,20,60;lexical_weight=0.5,1,2'`。默认维度共 19 个变体 + 基线（约 1200 次查询；并发默认 4，实际耗时取决于部署，`--no-sweep` 可只跑基线）。`candidate_k` 也可显式扫描/覆盖，但默认不扫；`top_k` 与评测取候选的分页互斥，不接受作为扫描参数。`--no-sweep` 只跑当前默认基线。`--param key=value` 可设置自定义基线（扫描围绕该基线进行）；`--threshold` 等价于 `--param semantic_min_score=...`。

扫描表列：`R@1 / R@5 / R@10 / strict@5 / MRR / nDCG@10 / 候选R@100 / 零结果 / 平均返回 / 反例`；各变体 95% CI（如启用）见 JSON 的 `sweep.rows[].ci95`。扫描全部通过 `/search` 查询参数完成，不改变服务端默认配置；若某组参数需要成为新默认，改部署 env/配置并重新部署后再跑基线。

## 5. 当前基线（2026-12-16 实测）

> **部署**：独立演示 `main@9ba374a40`（T22 实现；12 项目 / 29 文件；查询集 56 正例 + 4 反例；12 条可选文件级标注）。
> **命令**：
> ```bash
> ./demo.sh eval --json-out app/tmp/demo/semantic-recall-semantic.json
> ./demo.sh eval --search-mode hybrid --json-out app/tmp/demo/semantic-recall-hybrid.json
> ```
> 基线为**不传检索参数**（系统默认：`rrf_k=5`、`candidate_k=100`、`semantic_min_score=0.50`、`metadata_min_score=0.58`、三组权重 1.0）；评测额外传 `candidate_k=100&page_size=100` 取满融合候选池。报告在部署目录 `app/tmp/demo/`（运行产物，不入库）。
> **历史对照**：T21 旧设计（单摘要向量 + 关键词、0.50 阈值）semantic Recall@5 98.2%，仅作历史；T22 起不可直接与旧口径比较。

| 指标 | semantic | hybrid（默认） |
| --- | --- | --- |
| 正例 / 反例 | 56 / 4 | 56 / 4 |
| Recall@1 / @3 / @5 / @10 | **98.2% / 100% / 100% / 100%** | **98.2% / 100% / 100% / 100%** |
| strict Recall@5 | 100% | 100% |
| MRR | 0.988 | 0.991 |
| nDCG@10 | 0.9876 | 0.9891 |
| 候选 Recall@100 | 100% | 100% |
| 零结果率 / 平均返回 | 0% / 4.18 | 0% / 4.18 |
| 反例有命中条数 | 1/4（`员工食堂菜单` → 运营周会） | 1/4（同左） |
| 分类 Recall@5（name/short/natural/tag） | 12/12、22/22、21/21、1/1 | 12/12、22/22、21/21、1/1 |
| 分类 hit@1 | name 12/12、natural 21/21、tag 1/1、short 21/22（`预算` 首位非期望但 R@3 命中可接受项） | 同左 |
| 文件级（12 条可选标注，不作门禁） | R@5 100%、R@10 100%、MRR 0.917 | 同左 |

- **未命中（Recall@5）**：无。
- **重点查询 top**（semantic 与 hybrid 一致）：`招聘数据` → 招聘面试题库、数据治理规范、季度经营复盘、运营周会、产品需求池；`FAQ` → 客服常见问题；`招聘` → 招聘面试题库、财务报销指南、运营周会；`回款` → 运营周会、客户成功案例库、研发知识库；`上线` → 研发知识库。
- **说明**：`招聘数据` 首位已为招聘面试题库（元数据向量 + 标签词法），`数据治理规范` 作为相关弱匹配排在其后；`FAQ` 经标签（FAQ）+ 文件路径（客服/FAQ.md）命中；`预算` 首位为产品需求池（语义），R@3 命中可接受项市场活动素材，故 Recall@5 100%。

### 5.1 默认参数扫描（单因子；完整表见 JSON）

| 变体 | R@1 | R@5 | 候选R@100 | 零结果 | 平均返回 | 反例 | 备注 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 当前默认 | 98.2% | 100% | 100% | 0% | 4.18 | 1/4 | semantic / hybrid 均 R@5 100% |
| `rrf_k=2` | 98.2% | 100% | 100% | 0% | 4.18 | 1/4 | MRR 0.991 / nDCG 0.9891（略优于 k=5）；k=20/60 与默认一致 |
| `lexical_weight=0.5/2` | 98.2% | 100% | 100% | 0% | 4.18 | 1/4 | semantic 无变化；hybrid 下 `lexical_weight=2` 使 R@1=100%、MRR=1.000、nDCG=0.9931（默认仍取 1.0，按公开集校准） |
| `metadata_weight=0.5/2` | 98.2% | 100% | 100% | 0% | 4.18 | 1/4 | 演示集元数据/摘要信号同向，默认区间稳定 |
| `semantic_weight=0.5/2` | 98.2% | 100% | 100% | 0% | 4.18 | 1/4 | 同上 |
| `semantic_min_score=0.45` | 96.4% | 100% | 100% | 0% | 7.43 | 3/4 | 放宽下限：召回不升、噪声/反例上升 → 保持 0.50 |
| `semantic_min_score=0.55` | 98.2% | 98.2% | 98.2% | 1.8% | 2.30 | 0/4 | 收紧下限：漏召回 1 条（上线）→ 不回退 |
| `metadata_min_score=0.55` | 96.4% | 100% | 100% | 0% | 4.23 | 1/4 | 放宽元数据下限：首位稳定性下降（R@1 -1.8pp）；0.58/0.62 稳定 |
| `rrf_k=2`（hybrid） | 98.2% | 100% | 100% | 0% | 4.18 | 1/4 | 与 semantic 相同；k 在 2–60 对召回无影响 |

结论：演示集上默认参数为稳定工作点（Recall@5 100%、反例 1/4）；放宽 `semantic_min_score` 到 0.45 只增噪声，收紧到 0.55 丢召回；`rrf_k=2` 可略升 MRR/nDCG，但默认 k=5 与公开集（Ecom）校准一致；`lexical_weight=2` 在 hybrid 可把演示集 R@1 提至 100%，但属于演示集过拟合风险，保持默认 1.0，可用查询参数按场景覆盖。

门禁口径：演示集默认 `--min-recall 0.95 --max-negative-hits 2`；发布前回归建议 `--min-recall 1.0`（演示集目标 Recall@5 100%）。真实语料 holdout 门禁见第 7 节。

## 6. 公开数据集评测

公开集用于在真实语料之外校准权重、`rrf_k`、floors 与候选深度，并与同类开源项目默认参数对照；脚本与原始结果在 `.scratch/mvp-v1/notes/`。**当前仅中文**：语义检索以中文 + `bge-small-zh-v1.5` 为准，不引入英文/多语言模型、不承诺英文语义召回；英文仅保留词法/精确匹配的附带能力。**NFCorpus 只作背景证据，不纳入验收门禁。**

### 6.1 C-MTEB / EcomRetrieval（中文主验证）

- 数据：100,902 商品标题 / 1,000 查询 / 1 qrel 每查询；embedding 为生产同款 `bge-small-zh-v1.5`；BM25 字符 bigram；各通道 top100、融合 top100；指标 Recall@1/5/10/100、MRR@10、nDCG@10（BEIR 口径）。
- 公开基线对齐：`dense` + BGE 查询指令 nDCG@10 **55.72**，与 C-MTEB 排行榜 `bge-small-zh-v1.5` EcomRetrieval **55.71** 一致 → 评测协议/链路可信。
- 结果（完整 100,902 语料 / 1,000 查询）：

| 方案 | R@5 | R@10 | R@100 | nDCG@10 |
| --- | --- | --- | --- | --- |
| dense（无指令） | 0.650 | 0.732 | 0.892 | 0.5686 |
| dense（BGE 指令） | 0.637 | 0.723 | 0.894 | 0.5572 |
| BM25 bigram | 0.511 | 0.583 | 0.807 | 0.4402 |
| FastGPT 默认（equal RRF k=60） | 0.624 | 0.713 | 0.912 | 0.5341 |
| RAGFlow 权重比（0.7/0.3 RRF k=60） | 0.599 | 0.672 | 0.865 | 0.5101 |
| **校准 RRF（BM25 0.5 / dense 1.0，k=5）** | **0.668** | **0.767** | **0.916** | **0.5819** |

- 结论：① 校准 RRF 在 R@5/R@10/R@100/nDCG 均优于 dense 与 BM25；② 通用 BM25 权重高于语义（2.0/1.0、0.7/0.3）会降低 top-k 指标，最佳区间 0.4–0.6×语义 → 摘要关键词默认 0.5，而描述符身份通道权重高于语义；③ k 需按数据调：1 个相关文档/查询时 k=2–5 优、k=60 明显降 R@5/R@10 → 默认 k=5；④ floor 0.50 在混合 RRF 下基本无损（dense-only R@100 -0.7pp），可降到 0.45；⑤ 同类项目默认参数表现分化，必须按数据标定并允许查询时覆盖。
- 局限：Ecom 只有标题文本，无独立 name/tags/path，**元数据通道未在公开集验证**；BM25 为 bigram 近似；无 rerank。元数据通道验证依赖演示集与真实中文语料（L5）。
- 文件：`.scratch/mvp-v1/notes/public-ecom-benchmark.md`、`.scratch/mvp-v1/notes/public-ecom-results.json`；脚本 `scripts/public-recall-eval.py`。

### 6.2 BEIR / NFCorpus（英文，仅背景/权重敏感性）

- 3,633 docs / 323 test queries / 12,334 qrels，约 1–2 分钟跑完；有 title + 正文。
- 结果：BM25 title+body nDCG@10 **0.3102**（BEIR 公开 BM25 约 0.325，协议基本对齐）；生产中文模型 `bge-small-zh` 在英文上 dense 仅 **0.0806**；此时元数据优先 RRF（nDCG 0.198）低于 BM25，RAGFlow 比例 0.7 BM25/0.3 dense 为 0.282。
- 结论：语义通道弱/语言不匹配时，通用词法权重应更高、语义权重更低；默认权重须按模型/语料/语言标定，查询参数覆盖必要。NFCorpus 是英文 + 中文模型，**不能公平验证元数据优先设计**，不作为验收依据；公开集验收以 Ecom 为主。MIRACL-zh（~733MB 压缩、10 分片、15–30+ 分钟）与 T2Retrieval（118k 长文、无 title）暂不投入。
- 文件：`.scratch/mvp-v1/notes/public-nfcorpus-benchmark.md`、`.scratch/mvp-v1/notes/public-nfcorpus-results.json`；脚本 `scripts/public-title-recall-eval.py`。

## 7. 扩展到真实语料（L5 验收）

演示集仅 56 + 4 且为合成语料，**不得据此宣称 L5 领域检索验收通过**。真实语料建议：

1. **规模与划分**：150–300 条查询；按项目/用户/场景分层划分 **dev / holdout（约 70/30）**；只在 dev 上调参（权重、`rrf_k`、floors、摘要/标签改进），holdout 只用于最终报告与门禁，避免过拟合。
2. **类别覆盖**：`name`、`tag`、`short`、`natural`、`en_abbrev`（英文缩写/标识符，仅作词法兜底观察）、`path`/`file`（可选文件级）、`multi_project`（允许多个可接受项目）、`negative`；真实查询需覆盖同义词、口语、跨项目歧义与权限相关场景。
3. **标注**：沿用 `queries-demo.json` 字段（`query`、`expected`、`acceptable`、`category`、可选 `expected_files`）；`expected` 为必须命中的主项目，`acceptable` 为可接受的其它项目，避免标注过窄；文件级标注可选、不作门禁。
4. **运行与报告**：在目标部署运行
   ```bash
   ./demo.sh eval --queries <真实查询集.json> --bootstrap 1000 --min-recall 0.95 --max-negative-hits <n> --json-out <报告.json>
   ```
   dev 与 holdout 分别报告 Recall@1/3/5/10、strict@5、MRR、nDCG@10、候选 Recall@100、零结果率、平均返回、反例命中、分类别与 bootstrap 95% CI；同时做消融（单路 → 加权 RRF → floor → 候选深度）以确认多路收益。
5. **门禁建议**：holdout 项目 Recall@5 不低于基线（可设 ≥95% 目标，按业务调整）；分类别不退化；反例不升高；名称/标签类 top1 不降；演示回归 Recall@5 目标 100%（默认脚本门禁 95%，发布前可调至 `--min-recall 1.0`）；公开集不劣于 dense/BM25 基线。门禁值需在 dev 阶段确定后冻结到 holdout。
6. **归因**：未命中先看标注是否合理、摘要/标签/路径是否覆盖查询意图（按 2.1 的写作规范），再考虑权重/`rrf_k`/floors；不要靠提高阈值掩盖召回问题。真实语料需重新标定 `metadata_min_score` 与 `semantic_min_score`。

## 8. 与其它测试的关系

- **E2E**（`tests/e2e/backend.py` 6.4、Web `03-discover`）：验证真实 embedding 链路、`matched_by`、hybrid/keyword 与 semantic 基本命中（`回款`、`收入周报`）、查询参数校验（`top_k`、组权重、floors 等由中心测试覆盖）及权限/排序契约；不改演示数据。
- **演示冒烟**（`scripts/demo-ui-smoke.cjs`，32 项检查 / 26 张截图）：验证页面语义检索 `回款`、`招聘数据`（首位招聘面试题库，数据治理规范若出现排其后）、`FAQ`（语义命中客服常见问题）与关键词 `招聘`；并通过同源 API 断言 T22 查询参数：`top_k=1` 生效、`top_k`+`page_size` 返回 `422 validation.failed`、`semantic_min_score=1&metadata_min_score=1` 时仅词法命中（招聘面试题库/数据治理规范）、`rrf_k`/`candidate_k`/三种组权重被接受。**不新增截图**，共 26 张。
- **召回评测**（本文）：在查询集上量化 Recall@k、nDCG@10、候选 Recall@100、反例与参数扫描；真实语料（L5）验收应以此为基础扩充查询集并保存报告。
- **公开集脚本**：`scripts/public-recall-eval.py`、`scripts/public-title-recall-eval.py`（离线评测权重/k/floor，不依赖中心部署）；结果与结论见第 6 节。

## 9. 已知限制

- 演示查询集为合成语料手工标注（56 正例 + 4 反例），规模小，不代表真实业务分布；公开集 Ecom 只有标题文本、无描述符元数据，元数据通道尚未在公开集验证。
- 当前仅中文；英文查询只依赖词法/精确匹配，不承诺英文语义召回（NFCorpus 仅背景证据）。
- 文件级指标依赖 `matched_files`，而项目级命中时 `matched_files` 可为空；因此文件级 Recall 可能偏低，仅作参考、不作门禁。
- 评测只看期望项目是否进入 top-k 与排序指标，不评估摘要可读性、回答质量或细粒度相关性等级；排序质量由 MRR、nDCG@10 与人工演示补充观察。
- 参数扫描为单因子扫描，不覆盖参数组合/交互；如需网格或消融组合，可多次指定 `--sweep`/`--param` 或后续扩展。
- 系统默认参数以部署 env/配置为准；脚本展示的默认值由 `compose.env` 推断（缺失项用设计默认），基线指标始终以实际 API 响应为准；修改权重/floors/k 需重新部署或查询时覆盖，不改变已建向量；模型/向量方案变化需按 T22 约定重嵌入/回填。
- 演示集过小，不据此下强结论；真实语料（L5）完成前不宣称领域检索验收通过。
