# 语义检索召回率评测（8 通道加权 RRF）

[返回文档索引](README.md) · [检索实现](catalog-search.md) · [独立演示部署](demo-deploy.md) · [演示脚本](demo.md)

语义检索的第一目标是**不漏掉相关项目**（召回率），其次才是返回结果的数量与排序。检索采用**描述符摘要向量 + 元数据向量 + 词法**的 8 通道加权 RRF 多路召回；本文说明如何用 `./demo.sh eval` 在真实 API 上评测召回、扫描查询参数并设置门禁，以及演示查询集、挑战集、留出集、公开集与真实语料（L5）的评测口径。

> 评测对象是**演示语料**（12 个项目 / 29 个文件，合成数据）上的三套查询集：`queries-demo.json`（56 正例 + 4 反例）、`queries-challenge.json`（58 正例 + 10 反例）、`queries-holdout.json`（39 正例 + 10 反例）。真实业务语料验收（L5）尚未完成；真实语料需按第 7 节替换/扩充查询集后重新评测与标定，不能直接引用演示集或公开集的数字作为领域验收结论。
>
> 设计依据：[语义召回设计](design/semantic-recall.md)、[ADR-0009 描述符多向量与加权 RRF 召回](adr/0009-descriptor-multivector-rrf-recall.md)、[ADR-0012 混合检索词法与融合质量](adr/0012-hybrid-retrieval-quality.md)。查询集构造与使用纪律见 [tests/semantic-recall/README.md](../tests/semantic-recall/README.md)。

## 1. 一键评测（纯 live API）

独立演示部署后（或仓库内用 `--dir` 指向部署目录），运行：

```bash
cd tmp/acceptance/feedstock-demo
./demo.sh eval
```

评测脚本 `scripts/semantic-recall-eval.py` 只通过**真实 `/api/v1/search`** 评测，不直连 Docker DB / embedding 服务：

- 复用 `tests/e2e/e2e_common.py` 的登录 + OAuth2 PKCE 流程（默认 `zhangwei / DemoUser123`）；不创建 PAT、不修改账号状态。
- 对查询集每条正例/反例调用 `POST /api/v1/search`：默认 `search_mode=semantic`、`candidate_k=100&page_size=100`（取满融合候选池）；也支持 `--search-mode hybrid|keyword`（产品默认模式为 `hybrid`）。
- 所有参数扫描与基线覆盖都通过 `/search` 的查询参数传递（`rrf_k`、`semantic_min_score`、`metadata_min_score`、`lexical_weight`、`metadata_weight`、`semantic_weight`、`candidate_k`），不再离线重算向量/融合。
- 权限、可见性、过滤与排序完全走服务端；评测结果与 `zhangwei` 账号实际可见范围一致。
- 门禁：脚本默认 **Recall@5 ≥ 95%** 且 **反例有命中条数 ≤ 2**（宽松兜底）；当前三套查询集的冻结门禁与复核指标见第 5.4 节，不满足退出码 `1`，环境/登录/接口/参数失败退出码 `2`。可用 `--min-recall`、`--max-negative-hits` 调整。
- 报告：`--json-out <文件>` 写出机器可读结果（`schema_version=2`，含基线、各扫描变体、bootstrap CI 与门禁）；例如 `./demo.sh eval --json-out app/tmp/demo/semantic-recall-report.json`。

仓库内（未进入部署目录时）：

```bash
python3 scripts/semantic-recall-eval.py --dir tmp/acceptance/feedstock-demo
python3 scripts/semantic-recall-eval.py --dir <部署目录> --no-sweep                       # 只跑当前默认基线（快速）
python3 scripts/semantic-recall-eval.py --dir <部署目录> --search-mode hybrid            # hybrid 回归
python3 scripts/semantic-recall-eval.py --dir <部署目录> --queries tests/semantic-recall/queries-challenge.json --no-sweep --search-mode hybrid --min-recall 1.0 --max-negative-hits 8
python3 scripts/semantic-recall-eval.py --dir <部署目录> --sweep 'rrf_k=2,5,20,60;lexical_weight=0.5,1,2'
python3 scripts/semantic-recall-eval.py --dir <部署目录> --param semantic_weight=0.5 --param lexical_weight=2
python3 scripts/semantic-recall-eval.py --dir <部署目录> --queries <真实查询集.json> --bootstrap 1000 --json-out <报告.json>
```

参数覆盖与扫描只使用 `--param key=value` 与 `--sweep 'name=v1,v2;name2=v1,v2'` 形式；`--min-recall`、`--max-negative-hits`、`--sweep`/`--no-sweep`、`--json-out`、`--queries`、`--dir` 可用。

常用选项一览：

| 选项 | 说明 |
| --- | --- |
| `--dir <目录>` | 演示部署目录（含 `deploy.env`、`app/`）；默认自动探测 |
| `--queries <JSON>` | 查询集；默认 `tests/semantic-recall/queries-demo.json` |
| `--search-mode semantic\|hybrid\|keyword` | 检索模式（默认 `semantic`；产品默认 `hybrid`） |
| `--candidate-k <1..500>` / `--page-size <1..200>` | 评测取候选深度（默认 `100` / `100`；候选 Recall@100 需要均 ≥100） |
| `--param KEY=VALUE` | 基线查询参数覆盖（可重复）；支持的键为 `candidate_k`、`rrf_k`、`semantic_min_score`、`metadata_min_score`、`lexical_weight`、`metadata_weight`、`semantic_weight`（不含 `top_k`，见 2.2） |
| `--min-recall <0..1>` / `--max-negative-hits <n>` | 门禁（脚本默认 `0.95` / `2`；当前冻结门禁见 5.4） |
| `--sweep <spec>` / `--no-sweep` | 单因子参数扫描（默认开启，见第 4 节）；`--no-sweep` 只跑基线 |
| `--bootstrap <n>` / `--bootstrap-seed <n>` | bootstrap 重采样 95% CI（默认关闭；留出集冻结门禁使用 `1000`，seed 默认 `42`） |
| `--concurrency <n>` / `--timeout <秒>` | 并发请求数（默认 4）/ 单请求超时（默认 60s） |
| `--username` / `--password` | 评测账号（默认 `zhangwei / DemoUser123`） |
| `--json-out <文件>` | 写出 JSON 报告 |

## 2. 检索设计与查询参数

### 2.1 8 通道加权 RRF

检索单元 = 描述符：项目（名称、标签、摘要）与文件（路径、摘要）；向量化原文仅摘要，不切正文。各通道独立排序后按加权 RRF 融合：

```text
score(p) = Σ_c  w_c / (k + rank_c(p))        # k = rrf_k，默认 5
```

| 通道 | 命中信号 | 权重 | semantic | keyword | hybrid（默认） |
| --- | --- | --- | --- | --- | --- |
| 名称词法 | 查询与项目名称归一化/compact 全等（tier 2）；全部查询 token 出现在名称中（tier 1）；不做反向包含 | 2.5 | ✅ | ✅ | ✅ |
| 标签词法 | 标签全等（tier 2）；查询是标签子串、全部查询 token 被标签集合覆盖（可跨标签），或短关键词查询包含标签（tier 1） | 2.0 | ✅ | ✅ | ✅ |
| 路径词法 | 完整路径/文件名/去扩展名/分段全等（tier 2）；查询子串（忽略空白/标点/全半角/大小写）或全部 token 出现（tier 1）；不做反向包含 | 1.5 | ✅ | ✅ | ✅ |
| 摘要关键词 | 项目侧=名称+各标签+摘要、文件侧=文件摘要（字段隔离）；查询 token 全被覆盖：精确覆盖 tier 1 / CJK 模糊 n-gram 覆盖 tier 0；BM25 排序 | 0.5 | ❌ | ✅ | ✅ |
| 项目元数据向量 | 项目 `名称+排序后标签` 向量 cosine ≥ `metadata_min_score` | 1.5 | ✅ | ❌ | ✅ |
| 文件元数据向量 | 文件 `路径` 向量 cosine ≥ `metadata_min_score` | 1.2 | ✅ | ❌ | ✅ |
| 项目摘要向量 | 项目摘要向量 cosine ≥ `semantic_min_score` | 1.0 | ✅ | ❌ | ✅ |
| 文件摘要向量 | 文件摘要向量 cosine ≥ `semantic_min_score` | 0.8 | ✅ | ❌ | ✅ |

要点：

- **描述符身份信号**（名称/标签/路径/项目元数据向量/文件元数据向量）权重均高于摘要语义；通用摘要关键词按公开集校准为 0.5（低于摘要语义），详见第 6 节公开集。
- 向量下限只作用于**向量通道准入**（默认 `semantic_min_score=0.50`、`metadata_min_score=0.58`），不套在 RRF 分上；词法/摘要关键词命中**不受准入下限影响**（但仍受每通道 `candidate_k` 候选深度限制）。组权重为 0 的通道不贡献分数、不能单独使结果命中。无结果仅当在启用且权重 >0 的通道中无任何词法/摘要关键词命中，且所有向量通道无达到下限的候选。
- 名称/标签/路径通道无独立打分，按档位、`updated_at` 与标识排序；摘要关键词通道由 BM25 分排序。词法的精确/子串等级（tier 2/1）与摘要关键词档位（1/0）**不改变通道权重**，只决定该通道内候选排序，并在 RRF 同分时作为精确层次参与最终并列（摘要关键词模糊档 0 不抬升精确层次）。名称/标签/路径的通道权重固定为 2.5/2.0/1.5。
- 词法统一做 NFKC/小写/空白折叠、标点与空白分隔、CJK 连续片段与拉丁/数字/下划线词切分；摘要关键词使用 CJK 二元 n-gram 覆盖 + BM25（`k1=1.2`、`b=0`），规则与边界见 [语义召回设计](design/semantic-recall.md) 第 3.2 节与 [catalog-search.md](catalog-search.md) 第 5.2 节。
- 每通道候选深度与融合池默认 `candidate_k=100`；最终返回由 `page_size` 或 `top_k` 决定（上限 200）。
- **项目级命中即可**：项目名称/标签/元数据命中即返回项目卡片，`matched_files` 可为空；文件命中通过 best-per-channel 把项目带入候选并写入 `matched_files`。
- 排序并列：项目按 RRF 分降序 → 精确层次 → `updated_at` 降序 → `project_id` 升序；文件按自身 RRF 分降序 → 精确层次 → `updated_at` 降序 → `path` 升序。
- 响应字段保持不变是当前设计；`matched_by` 仍为 `keyword`/`semantic`/`both`；审计 `reason` 仍为 `mode`/`ok`。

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

其余 `q`、`search_mode`、过滤条件（`tag`、`connector_id`、`classification`、`project_name`、`path`、`updated_from`、`updated_to`、`access_status`）、`page`/`page_size` 保持既有语义。参数非法返回 `422 validation.failed`（字段定位）；参数仅影响本次请求的召回/排序，不影响权限、可见性与条数上限。系统默认由部署配置/env 决定（`CANDIDATE_K`、`RRF_K`、`SEMANTIC_MIN_SCORE`、`METADATA_MIN_SCORE`、`LEXICAL_WEIGHT`、`METADATA_WEIGHT`、`SEMANTIC_WEIGHT`），未传参数时使用系统默认。组权重为 0 时该组不贡献分数、不能单独使结果命中（可用于消融）。

## 3. 查询集与指标

三套查询集均位于 `tests/semantic-recall/`，事实来源为 `scripts/seed-demo.py` 的 12 个项目 / 29 个文件描述符（合成数据，不引用正文）；查询由这些描述符对应的名称、别名、标签、路径、摘要问题与反例构造，三集查询文本互不重复。构造方法、类别定义与使用纪律见 [tests/semantic-recall/README.md](../tests/semantic-recall/README.md)。

| 查询集 | 文件 | 正例 / 反例 | 文件级可选标注 | 角色与使用纪律 |
| --- | --- | --- | --- | --- |
| 演示集 | `queries-demo.json` | 56 / 4 | 12 | 回归基线；发布前回归目标 Recall@5 100%；可调参但保持既有回归。 |
| 挑战集 | `queries-challenge.json` | 58 / 10 | 11 | 开发反馈与消融；可据开发反馈迭代，但需重跑基线并记录查询集版本；不用于最终判定。 |
| 留出集 | `queries-holdout.json` | 39 / 10 | 7 | 仅最终判定；不参与参数扫描、候选取舍、阈值选择或查询集修改。 |

- **演示集类别**：`name` 12（项目名称直接查询，如 `招聘面试题库`、`数据治理规范`）、`short` 22（短词/标签，如 `招聘`、`回款`、`收入`、`差旅`、`预算底稿`、`代码评审`）、`natural` 21（自然语言/同义改写，如 `招聘数据`、`本周回款情况`、`研发代码评审流程`、`客户拜访话术`）、`tag` 1（`FAQ`）。
- **挑战集类别**：`space_punct` 6、`identity_name` 4、`identity_tag` 8、`identity_path` 5、`alias` 6、`long_natural` 7、`paraphrase` 10、`semantic` 7、`multi_project` 5。覆盖中文空格/标点割裂（`招聘 面试`、`编码 规范`、`客户/案例`、`客服 FAQ` 等）、别名/缩写、名称/标签/路径身份、长自然语言、同义改写、摘要语义、多意图与泛化反例。
- **留出集类别**：`space_punct` 4、`identity_name` 4、`identity_tag` 5、`identity_path` 4、`alias` 5、`long_natural` 5、`paraphrase` 6、`semantic` 6；多项目可接受性通过 `acceptable` 表达。
- **反例**：`negative_queries` 为演示语料主题之外的查询，部分刻意共享 `流程`、`规范`、`方案`、`预算`、`客户`、`销售`、`财务`、`数据`、`活动`、`模板` 等泛化词，用于观察词法/融合放宽后的误召回；有命中不直接等于实现错误，应结合命中条数、返回条数与明细评估。
- **可见范围**：评测默认使用 `zhangwei` 账号，可见全部 12 个项目（含 `hidden` 的 `高管驾驶舱`）；`市场活动素材` 的隐藏文件 `内部/预算底稿.md` 对 `zhangwei` 不可见，未作为查询目标或 `expected_files`。
- 每条正例：`expected` 为主要期望项目（可多个），`acceptable` 为语义可接受的其它项目（如 `预算` 可接受 `市场活动素材` 或 `财务报销指南`）。**Recall@k 以命中 `expected ∪ acceptable` 为准**；`strict_recall@5` 只认 `expected`。
- 可选 `expected_files`：仅用于文件级参考指标，**不作门禁**；`matched_files` 可空（项目级命中即可）。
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
| 反例命中 | 反例中有任意返回的条数（及总返回条数、命中明细） |
| 分类别 Recall@5 | 按各查询集 `category` 分组统计（JSON 同时给出 hit1） |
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

`--sweep` 格式为 `name=v1,v2;name2=v1,v2`（`;` 分隔参数，`,` 分隔取值）；可只扫部分维度，如 `--sweep 'rrf_k=2,5,20,60;lexical_weight=0.5,1,2'`。默认维度共 19 个变体 + 基线（约 1200 次查询；并发默认 4，实际耗时取决于部署，`--no-sweep` 可只跑基线）。`candidate_k` 也可显式扫描/覆盖，但默认不扫；`top_k` 与评测取候选的分页互斥，不接受作为扫描参数。`--no-sweep` 只跑当前默认基线。`--param key=value` 可设置自定义基线（扫描围绕该基线进行）。

扫描纪律：参数扫描只在演示集与挑战集上做，留出集不参与任何扫描或取舍。默认扫描之外，当前标定还显式扫描了 `candidate_k=20,50,100,200`（与默认 19 个变体合计 23 个变体）；关键变体的结果与默认值决策见 5.5 节。

扫描表列：`R@1 / R@5 / R@10 / strict@5 / MRR / nDCG@10 / 候选R@100 / 零结果 / 平均返回 / 反例`；各变体 95% CI（如启用）见 JSON 的 `sweep.rows[].ci95`。扫描全部通过 `/search` 查询参数完成，不改变服务端默认配置；若某组参数需要成为新默认，改部署 env/配置并重新部署后再跑基线。

## 5. 当前基线与对照结果

> **当前有效基线**：三套查询集在系统默认参数（不传检索参数）下的结果；评测固定 `candidate_k=100&page_size=100`。系统默认：`rrf_k=5`、`candidate_k=100`、`semantic_min_score=0.50`、`metadata_min_score=0.58`、三组权重 1.0。查询集版本：`queries-demo.json`（56+4）、`queries-challenge.json`（58+10）、`queries-holdout.json`（39+10）。
>
> 评测脚本默认 `search_mode=semantic`；`hybrid` 需显式传 `--search-mode hybrid`（产品默认模式为 `hybrid`）。报告写入 `--json-out` 指定路径（运行产物，不入库）。

### 5.1 基线 → 当前对照（semantic / hybrid）

下表中 `A→B` 表示“改进前基线 → 当前实现”，未变化项标“同”；加粗为提升。查询集与默认参数同上；反例命中数与总返回条数均与基线一致，未观察到反例恶化。

| 查询集 / 模式 | R@1 | R@3 | R@5 / strict@5 | MRR | nDCG@10 | 候选R@100 | 零结果 / 平均返回 | 反例（命中/总返回） |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| demo / semantic | 98.2%→同 | 100%→同 | 100% / 100%→同 | 0.9881→同 | 0.9876→同 | 100%→同 | 0% / 4.18→同 | 1/4（1）→同 |
| demo / hybrid | 98.2%→同 | 100%→同 | 100% / 100%→同 | 0.9911→同 | 0.9891→同 | 100%→同 | 0% / 4.18→同 | 1/4（1）→同 |
| challenge / semantic | 72.4%→同 | 96.6%→同 | 100% / 100%→同 | 0.8411→同 | 0.8769→同 | 100%→同 | 0% / 4.26→同 | 8/10（36）→同 |
| challenge / hybrid | 72.4%→**74.1%** | 96.6%→**98.3%** | 100% / 100%→同 | 0.8440→**0.8540** | 0.8792→**0.8843** | 100%→同 | 0% / 4.26→同 | 8/10（36）→同 |
| holdout / semantic | 89.7%→同 | 94.9%→同 | 100% / 100%→同 | 0.9274→同 | 0.9452→同 | 100%→同 | 0% / 3.69→同 | 7/10（19）→同 |
| holdout / hybrid | 89.7%→同 | 94.9%→同 | 100% / 100%→同 | 0.9274→同 | 0.9452→同 | 100%→同 | 0% / 3.69→同 | 7/10（19）→同 |

- **当前有效基线速查**：demo 两模式 R@1 98.2%、R@5 100%、MRR 0.9881/0.9911、nDCG@10 0.9876/0.9891、反例 1/4；challenge semantic/hybrid R@1 72.4%/74.1%、R@3 96.6%/98.3%、R@5 100%、MRR 0.8411/0.8540、nDCG@10 0.8769/0.8843、反例 8/10（36）；holdout 两模式 R@1 89.7%、R@3 94.9%、R@5 100%、MRR 0.9274、nDCG@10 0.9452、反例 7/10（19）。
- **文件级（可选参考、不作门禁）**：demo 12 条 `expected_files` R@5 100%、MRR 0.917→同；challenge 11 条 R@5 100%、MRR 0.826→0.833（hybrid；semantic 0.826→同）；holdout 7 条 R@5 100%、MRR 1.000→同。
- **holdout 95% CI**（bootstrap 1000，seed=42，semantic 与 hybrid 相同）：Recall@5 100%–100%；strict@5 100%–100%；MRR 0.8547–0.9829；nDCG@10 0.8903–0.9872；候选 R@100 100%–100%。
- **留出集纪律**：holdout 未参与任何参数扫描、候选常量调整或查询集修改；基线数字经独立复跑逐项复核一致。

### 5.2 词法与摘要关键词对照（keyword 模式）

`keyword` 模式仅启用名称/标签/路径词法与摘要关键词（不调用 embedding），用于隔离词法改动效果，不作为验收主模式。下表为“改进前基线 → 当前实现”：

| 查询集 | R@1 | R@3 | R@5 | MRR | nDCG@10 | 零结果 | 反例（命中/总返回） | 文件级 R@5 / MRR |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| demo | 91.1%→**94.6%** | 94.6%→**98.2%** | 94.6%→**98.2%** | 0.9286→**0.9643** | 0.9141→**0.9499** | 5.4%→1.8% | 0/4（0）→同 | 41.7%/0.417→**100%/1.000** |
| challenge | 50.0%→**58.6%** | 50.0%→**58.6%** | 50.0%→**58.6%** | 0.5000→**0.5862** | 0.5000→**0.5715** | 50.0%→41.4% | 6/10（10）→同 | 63.6%/0.636→**72.7%/0.727** |
| holdout | 53.8%→**59.0%** | 53.8%→**59.0%** | 53.8%→**59.0%** | 0.5385→**0.5897** | 0.5385→**0.5897** | 46.2%→41.0% | 1/10（3）→同 | 57.1%/0.571→同 |

> `keyword` 模式无向量通道，长自然语言/摘要语义类查询（challenge long_natural 0/7、semantic 0/7；holdout long_natural 0/5、paraphrase 1/6）零结果是模式设计使然，不是产品回归；其价值是证明词法改动本身有效且未增加反例。`semantic`/`hybrid` 的关键指标见 5.1：demo 与 holdout 持平，challenge hybrid 的 `R@1`/`R@3`/`MRR`/`nDCG@10` 提升，反例与返回条数不变。

### 5.3 反例与已知排序/未命中

- **反例命中**（semantic 与 hybrid 一致；`keyword` 不高于基线；总返回条数相同，未出现新增命中项）：
  - **demo 1/4（1 条）**：`员工食堂菜单`→`运营周会`。
  - **challenge 8/10（36 条）**：未命中 `员工考勤请假制度`、`服务器机房搬迁方案`；命中：`采购招标流程`→财务报销指南/研发知识库/客服常见问题/数据治理规范/客户成功案例库（10）；`团建旅游行程安排`→财务报销指南/运营周会（2）；`劳动合同续签模板`→研发知识库/客户成功案例库/招聘面试题库/运营周会（4）；`员工绩效考核办法`→招聘面试题库/数据治理规范/运营周会/销售培训资料/研发知识库（5）；`专利申报流程`→财务报销指南/研发知识库/客服常见问题/数据治理规范/运营周会（6）；`财务审计年报`→财务报销指南/数据治理规范/运营周会（3）；`销售提成计算规则`→销售培训资料/数据治理规范/财务报销指南（3）；`数据仓库搭建教程`→数据治理规范/季度经营复盘/招聘面试题库（3）。
  - **holdout 7/10（19 条）**：未命中 `员工健康体检预约`、`咖啡机采购与维修`、`年会抽奖环节主持词`；命中：`办公室装修预算方案`→市场活动素材/招聘面试题库/高管驾驶舱/运营周会/研发知识库（5）；`公司股权激励分配方案`→高管驾驶舱/市场活动素材（2）；`机房空调巡检记录`→财务报销指南（1）；`商标注册申请流程`→研发知识库/客服常见问题/财务报销指南/数据治理规范/客户成功案例库（5）；`会议室预订使用规则`→运营周会/高管驾驶舱（2）；`仓库库存盘点差异处理`→客户成功案例库/季度经营复盘/招聘面试题库（3）；`在线课程视频剪辑规范`→研发知识库（1）。
  - **共性**：泛化词（`流程`/`规范`/`方案`/`预算`/`数据`/`模板` 等）导致多项目弱命中；摘要关键词的模糊规则未增加命中条数或总返回。后续若继续抑制反例，应结合真实语料与业务可接受度，不宜仅凭合成集抬高向量下限或关闭摘要关键词通道。
- **已知排序/未命中**（三集 Recall@5 均无漏召回；问题集中在 R@1/R@3 排序与反例）：
  - demo：`预算` semantic rank3、hybrid rank2（`产品需求池` 首位；`市场活动素材` 为可接受项，位于 R@3 内）。
  - challenge hybrid R@1 未中 15 条（semantic 16 条）：`c-par-09 客户续约合同审批流程`、`c-par-06 候选人评分标准`、`c-par-08 客户拜访前要准备什么`、`c-sem-03 项目做完后怎么验收`、`c-sem-04 公司赚钱能力和资金周转` 等 rank2；`c-sp-06 市场 活动 预算 投放 复盘`、`c-par-02 发布上线前要核对哪些事项`、`c-par-10 上线前检查和回滚预案`、`c-sem-06 办完一场推广后怎么做总结` rank3；`c-sem-05 客户被压价时怎么回应` rank5；其余为未中 rank1 但 R@3/R@5 命中。相较基线，hybrid 的显著变化为 `c-tag-08 需求评审流程`（rank2→1）与 `c-par-10 上线前检查和回滚预案`（rank4→3）。
  - holdout R@1 未中 4 条（与基线相同）：`h-alias-02 验收标准` rank3、`h-par-02 客户说预算有限时销售怎么回应` rank3、`h-sem-04 大客户集中度太高有什么风险和应对办法` rank4、`h-sem-05 客户已有类似工具时怎么介绍我们的差异` rank4；R@5 全部命中。
- **零结果/平均返回**：semantic 与 hybrid 在三集均为零结果 0%、平均返回 4.18/4.26/3.69；未观察到返回条数膨胀。

### 5.4 冻结门禁与使用纪律

| 查询集 | 调参/选型 | 冻结门禁 | 复核指标与说明 |
| --- | --- | --- | --- |
| `queries-demo.json` | 可（回归） | `--min-recall 1.0 --max-negative-hits 2`（当前反例 1/4） | 发布前回归目标 Recall@5 100%；脚本默认 `0.95/2` 仅为宽松兜底。 |
| `queries-challenge.json` | 可（开发反馈） | `--min-recall 1.0 --max-negative-hits 8`（当前反例 8/10） | `R@1`/`MRR`/`nDCG@10` 人工复核不低于当前基线：hybrid 74.1% / 0.8540 / 0.8843，semantic 72.4% / 0.8411 / 0.8769；文件级仅参考。 |
| `queries-holdout.json` | **不可**（仅最终判定） | `--min-recall 1.0 --max-negative-hits 7 --bootstrap 1000`（当前反例 7/10，19 条） | 两种模式 `R@1` 89.7%、`MRR` 0.9274、`nDCG@10` 0.9452 不得低于基线；同时报告 bootstrap 95% CI。 |

- 门禁口径：挑战集/留出集的反例基线（8/10、7/10）显著高于演示集，不套用演示集的 `1.0/2`；冻结值来自当前基线，当前实现满足。脚本自动门禁只自动约束 Recall@5 与反例命中条数；`R@1`/`MRR`/`nDCG@10`、分类别、零结果与平均返回需人工对比基线。后续若调整默认参数或词法常量，必须重跑三集；留出集只能在冻结后做单次判定。
- 诊断/消融运行可显式传 `--min-recall 0 --max-negative-hits 100` 只采集指标；正式判定使用上表冻结值。
- 公开集 EcomRetrieval 的离线门槛：`R@5 ≥ 0.668`、`R@10 ≥ 0.767`、`R@100 ≥ 0.916`、`nDCG@10 ≥ 0.5819`（不低于校准 RRF 基线，且不低于 dense/BM25）；边界见第 6 节。
- 冻结门禁命令（在独立临时演示部署上运行；不要使用人工验收环境 `tmp/acceptance/feedstock-demo` 或重置开发栈共享数据）：

```bash
# 演示集：R@5 100%、反例 ≤2
python3 scripts/semantic-recall-eval.py --dir <部署目录> --no-sweep \
  --search-mode semantic --min-recall 1.0 --max-negative-hits 2
python3 scripts/semantic-recall-eval.py --dir <部署目录> --no-sweep \
  --search-mode hybrid --min-recall 1.0 --max-negative-hits 2

# 挑战集：R@5 100%、反例 ≤8；留出集：R@5 100%、反例 ≤7 + bootstrap 1000
for mode in semantic hybrid; do
  python3 scripts/semantic-recall-eval.py --dir <部署目录> \
    --queries tests/semantic-recall/queries-challenge.json --no-sweep --search-mode "$mode" \
    --min-recall 1.0 --max-negative-hits 8
  python3 scripts/semantic-recall-eval.py --dir <部署目录> \
    --queries tests/semantic-recall/queries-holdout.json --no-sweep --search-mode "$mode" \
    --bootstrap 1000 --min-recall 1.0 --max-negative-hits 7
done
```

### 5.5 参数扫描与“保持默认”依据

- **范围**：在演示集与挑战集上做单因子扫描（默认 19 个变体 + 显式 `candidate_k=20,50,100,200` 共 23 个变体）；**holdout 未参与任何扫描或取舍**。关键变体的挑战集逐查询诊断与公开集对照一并评估。
- **关键结果**（`默认` 指 `rrf_k=5`、三组权重 1.0、floors 0.50/0.58、`candidate_k=100`）：

| 变体 | demo / hybrid | challenge / hybrid | challenge / semantic | 评估 |
| --- | --- | --- | --- | --- |
| 当前默认 | R@1 98.2%、MRR 0.991、nDCG 0.9891、反例 1/4 | R@1 74.1%、MRR 0.8540、nDCG 0.8843、反例 8/10 | R@1 72.4%、MRR 0.8411、nDCG 0.8769、反例 8/10 | 工作点 |
| `rrf_k=2` | R@1 98.2%、MRR 0.991（semantic 0.988→0.991） | R@1 77.6%、MRR 0.880、nDCG 0.9037 | R@1 77.6%、MRR 0.876、nDCG 0.9003 | challenge/demo 有收益；Ecom 上 k=2 相对 k=5：R@5 0.672 vs 0.668、R@10 **0.763 vs 0.767**、nDCG 0.5819 相同，且 k=5 为既有 Ecom 校准默认 → 不改为默认，可查询覆盖 |
| `lexical_weight=2` | R@1 100%、MRR 1.000、nDCG 0.9931 | R@1 75.9%、MRR 0.866、nDCG 0.8929 | R@1 74.1%、MRR 0.850、nDCG 0.8808 | 仅演示集明显；Ecom 已证 BM25 权重高于语义会降 top-k；保留默认 1.0 |
| `metadata_weight=0.5` | 同默认 | R@1 77.6%、MRR 0.874、nDCG 0.8992 | R@1 77.6%、MRR 0.873、nDCG 0.8980 | 与“身份元数据权重高于摘要语义”的公开集校准方向相反，Ecom 无法验证元数据通道 → 保持 1.0 |
| `semantic_weight=2` | 同默认 | R@1 77.6%、MRR 0.873、nDCG 0.8980 | R@1 77.6%、MRR 0.873、nDCG 0.8980 | 同上，仅挑战集收益，无公开集依据 → 保持 1.0 |
| `semantic_min_score=0.45` | R@1 96.4%、平均返回 7.43、反例 3/4 | R@1 75.9%、平均返回 7.09、反例 10/10 | 平均返回 7.09、反例 10/10 | 放宽下限只增噪声与反例 → 保持 0.50 |
| `semantic_min_score=0.55` | R@5 98.2%、零结果 1.8% | R@5 96.6%、零结果 1.7% | R@5 96.6%、零结果 1.7% | 收紧导致 R@5 回退 → 保持 0.50 |
| `metadata_min_score=0.55` | R@1 96.4% | R@1 84.5%、MRR 0.903、nDCG 0.9191、反例 8/10 | R@1 82.8%、MRR 0.894、nDCG 0.9113 | demo 回退；challenge 的非单调收益提示阈值为小语料局部现象 → 保持 0.58 |
| `metadata_min_score=0.62` | 同默认（平均返回 4.18→4.16） | R@1 82.8%、MRR 0.900、nDCG 0.9186、反例 8/10 | R@1 82.8%、MRR 0.899、nDCG 0.9174 | challenge 提升但 0.55 与 0.62 同时高、0.58 局部低（小语料非单调）；Ecom 无元数据通道验证，真实语料风险未知 → 保持 0.58；列为 L5 候选 |
| `candidate_k=20/50/100/200` | 全部同默认 | 全部同默认（候选 R@100 仅深度标注变化） | 全部同默认 | 20 已足够当前语料；保持 100 与既有候选 R@100 口径一致 |

- **默认值决策：保持默认**。依据：① 当前词法/摘要关键词实现在不改变默认参数的情况下即可在挑战集 hybrid 取得排序收益，且反例未恶化；② 有收益的变体均存在明确取舍或风险：`rrf_k=2` 在 Ecom 上 R@10 轻微下降、`metadata_min_score=0.62`/`metadata_weight=0.5`/`semantic_weight=2` 只有合成挑战集与 12 项目小语料证据，Ecom 无法验证元数据通道，且 `metadata_min_score` 在 0.55–0.62 间非单调；③ `semantic_min_score` 与 `lexical_weight` 的扫描复现了既有校准结论；④ 避免用合成集单因子最优点替代基于公开集+演示集校准的默认值，降低过拟合风险。
- 默认值在 `src/core/app/config.go`、`docker/compose.yaml`、`scripts/dev-up.sh` 三处一致，无配置漂移；`go test ./src/core/search/... -count=1` 通过。

## 6. 公开数据集评测

公开集用于在真实语料之外校准权重、`rrf_k`、floors 与候选深度，并与同类开源项目默认参数对照；脚本在 `scripts/`，结果见本文。**当前仅中文**：语义检索以中文 + `bge-small-zh-v1.5` 为准，不引入英文/多语言模型、不承诺英文语义召回；英文仅保留词法/精确匹配的附带能力。**NFCorpus 只作背景证据，不纳入验收门禁。**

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
| 校准 RRF + floor 0.50 | 0.666 | 0.766 | 0.917 | 0.5815 |

- **既有离线脚本复跑**：校准 RRF 的 R@5/R@10/R@100/nDCG@10 为 0.668/0.767/0.916/0.5819，与既有基线逐项一致、未回退，且相对 dense 与 BM25 基线仍全面更优。该复跑使用既有离线脚本（自带字符 bigram BM25 与缓存向量），不经过中心 Go 新词法/摘要关键词实现；Ecom 仅有商品标题、无描述符摘要/元数据通道。因此“未回退”只证明默认参数、向量与既有离线校准未变，**新代码对 Ecom 的直接影响未做 live 重测**（列为剩余风险）；不能据此宣称“新代码已在公开集验证不回退”。
- **结论**：① 校准 RRF 在 R@5/R@10/R@100/nDCG 均优于 dense 与 BM25；② 通用 BM25 权重高于语义（2.0/1.0、0.7/0.3）会降低 top-k 指标，最佳区间 0.4–0.6×语义 → 摘要关键词默认 0.5，而描述符身份通道权重高于语义；③ k 需按数据调：1 个相关文档/查询时 k=2–5 优、k=60 明显降 R@5/R@10 → 默认 k=5；k=2 相对 k=5 的 R@5 0.672 vs 0.668、R@10 0.763 vs 0.767、nDCG 相同，默认保持 k=5，可按请求覆盖；④ floor 0.50 在混合 RRF 下基本无损（dense-only R@100 -0.7pp），可降到 0.45；⑤ 同类项目默认参数表现分化，必须按数据标定并允许查询时覆盖。
- **边界（必须随结论引用）**：`scripts/public-recall-eval.py` 是离线脚本，使用自带字符 bigram BM25（`k1=1.5, b=0.75`）与缓存向量，**不经过中心 Go 实现的新词法/摘要关键词通道**；Ecom 仅有商品标题，无独立名称/标签/路径/元数据字段，**无法验证元数据通道、元数据下限与多 token 身份匹配**。因此 Ecom 复跑的作用是确认“默认参数、向量与既有 RRF 校准未变且无回退”，不能用来证明新词法对公开集的影响；新词法的收益证据来自三套演示语料查询集的 `keyword`/`hybrid` 对照。未为跑 Ecom 修改任何产品语义。
- 脚本：`scripts/public-recall-eval.py`。

### 6.2 BEIR / NFCorpus（英文，仅背景/权重敏感性）

- 3,633 docs / 323 test queries / 12,334 qrels，约 1–2 分钟跑完；有 title + 正文。
- 结果：BM25 title+body nDCG@10 **0.3102**（BEIR 公开 BM25 约 0.325，协议基本对齐）；生产中文模型 `bge-small-zh` 在英文上 dense 仅 **0.0806**；此时元数据优先 RRF（nDCG 0.198）低于 BM25，RAGFlow 比例 0.7 BM25/0.3 dense 为 0.282。
- 结论：语义通道弱/语言不匹配时，通用词法权重应更高、语义权重更低；默认权重须按模型/语料/语言标定，查询参数覆盖必要。NFCorpus 是英文 + 中文模型，**不能公平验证元数据优先设计**，不作为验收依据；公开集校准以 Ecom 为主（既有离线脚本；新代码未在 Ecom live 重测）。MIRACL-zh（~733MB 压缩、10 分片、15–30+ 分钟）与 T2Retrieval（118k 长文、无 title）暂不投入。
- 脚本：`scripts/public-title-recall-eval.py`。

## 7. 扩展到真实语料（L5 验收）

演示语料的三套查询集（56+4、58+10、39+10）均为合成数据，**不得据此宣称 L5 领域检索验收通过**；公开集 Ecom 也仅为标题文本。真实语料建议：

1. **规模与划分**：150–300 条查询；按项目/用户/场景分层划分 **dev / holdout（约 70/30）**；只在 dev 上调参（权重、`rrf_k`、floors、摘要/标签改进），holdout 只用于最终报告与门禁，避免过拟合。
2. **类别覆盖**：`name`、`tag`、`short`、`natural`、`en_abbrev`（英文缩写/标识符，仅作词法兜底观察）、`path`/`file`（可选文件级）、`multi_project`（允许多个可接受项目）、`negative`；真实查询需覆盖同义词、口语、跨项目歧义与权限相关场景。
3. **标注**：使用 `queries-demo.json` 字段（`query`、`expected`、`acceptable`、`category`、可选 `expected_files`）；`expected` 为必须命中的主项目，`acceptable` 为可接受的其它项目，避免标注过窄；文件级标注可选、不作门禁。
4. **运行与报告**：在目标部署运行
   ```bash
   ./demo.sh eval --queries <真实查询集.json> --bootstrap 1000 --min-recall 0.95 --max-negative-hits <n> --json-out <报告.json>
   ```
   dev 与 holdout 分别报告 Recall@1/3/5/10、strict@5、MRR、nDCG@10、候选 Recall@100、零结果率、平均返回、反例命中、分类别与 bootstrap 95% CI；同时做消融（单路 → 加权 RRF → floor → 候选深度）以确认多路收益。
5. **门禁建议**：holdout 项目 Recall@5 不低于基线（可设 ≥95% 目标，按业务调整）；分类别不退化；反例不升高；名称/标签类 top1 不降；演示回归保持当前冻结门禁；公开集不劣于 dense/BM25 基线。合成集的冻结门禁（5.4）只作参考，L5 需在 dev 阶段重新冻结后用于 holdout。
6. **归因**：未命中先看标注是否合理、摘要/标签/路径是否覆盖查询意图（按 [数据治理规范](data-governance.md)），再考虑权重/`rrf_k`/floors；不要靠提高阈值掩盖召回问题。真实语料需重新标定 `metadata_min_score` 与 `semantic_min_score`。

## 8. 与其它测试的关系

- **E2E**（`tests/e2e/backend.py` 6.4、Web `03-discover`）：验证真实 embedding 链路、`matched_by`、hybrid/keyword 与 semantic 基本命中（`回款`、`收入周报`）、查询参数校验（`top_k`、组权重、floors 等由中心测试覆盖）及权限/排序契约；不改演示数据。
- **演示冒烟**（`scripts/demo-ui-smoke.cjs`，32 项检查/26 张截图）：验证页面语义检索 `回款`、`招聘数据`（首位招聘面试题库，数据治理规范若出现排其后）、`FAQ`（语义命中客服常见问题）与关键词 `招聘`；并通过同源 API 断言查询参数：`top_k=1` 生效、`top_k`+`page_size` 返回 `422 validation.failed`、`semantic_min_score=1&metadata_min_score=1` 时仅词法命中（招聘面试题库/数据治理规范）、`rrf_k`/`candidate_k`/三种组权重被接受。**不新增截图**，共 26 张。
- **召回评测**（本文）：在三套查询集上量化 Recall@k、nDCG@10、候选 Recall@100、反例与参数扫描，并执行冻结门禁；真实语料（L5）验收应以此为基础扩充查询集并保存报告。
- **公开集脚本**：`scripts/public-recall-eval.py`、`scripts/public-title-recall-eval.py`（离线评测权重/k/floor，不依赖中心部署）；结果与结论见第 6 节。
- **词法与融合测试**：`src/core/search/lexical_test.go` 与 `tests/center/search_hybrid_lexical_test.go` 覆盖归一化/切分、名称/标签/路径多 token 与反向包含边界、摘要关键词 n-gram 覆盖/锚定/BM25/字段隔离及 HTTP 集成；详见 [catalog-search.md](catalog-search.md) 第 6 节。

## 9. 已知限制

- 三套演示查询集均为合成语料手工标注（56+4、58+10、39+10），规模小，不代表真实业务分布；公开集 Ecom 只有标题文本、无描述符元数据，且离线脚本不经过中心新词法实现，元数据通道与新词法均未在公开集验证。
- 当前仅中文；英文查询只依赖词法/精确匹配，不承诺英文语义召回（NFCorpus 仅背景证据）。
- 文件级指标依赖 `matched_files`，而项目级命中时 `matched_files` 可为空；因此文件级 Recall 可能偏低，仅作参考、不作门禁。
- 评测只看期望项目是否进入 top-k 与排序指标，不评估摘要可读性、回答质量或细粒度相关性等级；排序质量由 MRR、nDCG@10 与人工演示补充观察。
- 摘要关键词模糊匹配为确定性启发式（覆盖率、最少二元组、首尾锚定、前后半覆盖）；BM25 采用 `b=0` 不做长度归一化。真实业务语料可能需要对模糊门槛/常量重新评估（L5）。
- 参数扫描为单因子扫描，不覆盖参数组合/交互；如需网格或消融组合，可多次指定 `--sweep`/`--param` 或后续扩展。
- `keyword` 模式无向量通道，长自然语言/摘要语义类查询零结果属模式设计使然，不应作为产品回归判断。
- 系统默认参数以部署 env/配置为准；脚本展示的默认值由 `compose.env` 推断（缺失项用设计默认），基线指标始终以实际 API 响应为准；修改权重/floors/k 需重新部署或查询时覆盖，不改变已建向量；词法/BM25 规则变化只需重新部署，不改向量；模型/向量方案变化需重置数据卷并重新接入（当前版本不提供回填/重建工具，见 [deployment.md](deployment.md) 第 6.4 节）。
- 三套演示集与公开集结论均不构成 L5 领域验收；真实语料（L5）完成前不宣称领域检索验收通过。
