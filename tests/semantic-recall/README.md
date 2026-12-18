# 语义检索评测查询集

本目录是 `scripts/semantic-recall-eval.py` 使用的查询集与说明。查询集针对**演示语料**（`scripts/seed-demo.py` 写入的 12 个项目 / 29 个文件，全部为合成数据），不包含真实业务数据；评测口径、指标定义、参数扫描与公开集见 [docs/semantic-recall.md](../../docs/semantic-recall.md)。

## 1. 文件与查询集

| 文件 | 角色 | 正例 | 反例 | 文件级可选标注 | 说明 |
| --- | --- | --- | --- | --- | --- |
| `queries-demo.json` | 演示集 / 回归 | 56 | 4 | 12 | 既有回归集，保持原样；发布前回归目标 Recall@5 100%。 |
| `queries-challenge.json` | 挑战集 / 开发反馈 | 58 | 10 | 11 | 覆盖空格/标点、长句、别名、身份/摘要命中、多项目与泛化反例；用于任务 08/09 的开发反馈与消融对比。 |
| `queries-holdout.json` | 留出集 / 仅最终判定 | 39 | 10 | 7 | 与演示集、挑战集查询文本不重复；不参与调参，只在任务 09 做最终判定。 |

三个文件使用同一结构：`schema_version`、`name`、`description`、`corpus`、`notes`、`queries[]`、`negative_queries[]`。`queries[]` 的 `id`/`category`/`query`/`expected`/`acceptable`（可选 `expected_files`、`note`）与 `queries-demo.json` 完全一致，可被现有评测脚本直接加载，无需脚本改动。

类别（`category`）统计：

| 类别 | 含义 | 挑战集 | 留出集 |
| --- | --- | --- | --- |
| `space_punct` | 中文空格/标点/分词割裂（`招聘 面试`、`编码 规范`、`客户/案例`、`客服 FAQ`、全角括号/顿号等） | 6 | 4 |
| `identity_name` | 名称身份：项目名称子串/简称命中（如 `案例库`） | 4 | 4 |
| `identity_tag` | 标签身份：标签全等/反向包含及多标签组合（如 `交付`、`活动复盘素材`） | 8 | 5 |
| `identity_path` | 路径身份：文件名/去扩展名/目录分段命中（如 `新人手册`、`会议纪要`） | 5 | 4 |
| `alias` | 短关键词/业务别名（如 `客诉`、`续约`、`异议处理`） | 6 | 5 |
| `long_natural` | 长自然语言问句（含多意图、多条件） | 7 | 5 |
| `paraphrase` | 同义改写（不复用名称/标签原词） | 10 | 6 |
| `semantic` | 摘要语义命中（尽量避开名称/标签/路径字面词） | 7 | 6 |
| `multi_project` | 一句多意图，`expected` 含多个相关项目 | 5 | 0 |

> 留出集通过 `acceptable`（如 `分析` 可接受季度经营复盘、`发票抬头和合同主体不一致` 可接受财务报销指南）覆盖多项目可接受性，不单设 `multi_project` 类别。

## 2. 来源与构造方法

- **事实来源**：`scripts/seed-demo.py` 中的项目名称、标签、摘要、文件路径、文件摘要；不引用正文内容（当前检索只索引描述符，不切正文）。查询由这些描述符对应的真实用户可能的问法改写而来，不写死项目名/标签做特判。
- **可见范围**：评测默认使用 `zhangwei` 账号，可见全部 12 个项目（含 `hidden` 的 `高管驾驶舱`）；`市场活动素材` 的隐藏文件 `内部/预算底稿.md` 对 `zhangwei` 不可见，因此查询集不以该文件为目标或 `expected_files`。
- **构造原则**：
  1. **不重复演示集**：不复制或近义改写 `queries-demo.json` 的 56 条正例与 4 条反例；挑战集、留出集、演示集三者之间查询文本不重复。
  2. **覆盖真实查询形态**：空格/标点割裂、多 token 组合、长句、同义改写、子串名称、路径/文件名、标签、别名、摘要语义、多意图与无关反例。
  3. **标签诚实**：`expected` 必须是描述符能够合理支撑的主项目；不把仅在正文出现、描述符未覆盖的概念（如正文中的“独立跟单”“授权到期提醒”）作为正例期望，避免把数据覆盖问题误判为检索缺陷。
  4. **反例设计**：`negative_queries` 为演示语料主题之外的查询，部分刻意共享泛化词（`流程`、`规范`、`方案`、`预算`、`客户`、`销售`、`财务`、`数据`、`活动`、`模板` 等），用于观察词法/融合放宽后的**误召回**；有命中不直接等于实现错误，但应结合命中数、返回条数与明细评估。
  5. **挑战集与留出集独立**：挑战集先按目标场景构造，可据开发反馈迭代（迭代后需重跑基线）；留出集独立构造，仅记录基线、不用于调参或选型，之后不因结果修改。
- **语料变更**：查询集绑定 `seed-demo.py` 的 12 项目/29 文件描述符。若演示语料、标签、摘要或文件增删改，必须重新核对 `expected`/`acceptable`/`expected_files`，并重跑三个查询集的基线；不要只改其中一套。

## 3. expected / acceptable / expected_files 规则

- `expected`：**主要期望项目**，可多个（如 `经营` 同时期望 `季度经营复盘` 与 `高管驾驶舱`）；项目名必须与语料中的项目名完全一致。
- `acceptable`：**语义上同样可接受的其它项目**（如 `规范` 可接受 `数据治理规范`、`分析` 可接受 `季度经营复盘`）；用于容纳合理歧义与多种问法，不得为了抬高指标随意扩大。
- `strict@5` 只认 `expected`；`Recall@k`、`MRR`、`nDCG@10` 以命中 `expected ∪ acceptable` 为准。多项目 `expected` 视为均相关（`nDCG@10` 的 IDCG 按相关项目数截断到 10）。
- `expected_files`：**仅文件级参考标注，不作门禁**；按返回项目顺序展开 `matched_files` 计算 file Recall@5/10、MRR。项目级命中即可，`matched_files` 可为空；文件级指标偏低不直接判失败。
- `negative_queries`：每条仅需 `id`、`query` 与可选 `note`；不计入 Recall，单独输出有命中条数、总返回条数与命中明细。

## 4. 使用纪律

| 查询集 | 可用于调参/选型 | 用途与冻结门禁 |
| --- | --- | --- |
| `queries-demo.json` | 可（既有回归） | 回归基线：冻结门禁 `--min-recall 1.0 --max-negative-hits 2`（当前反例 1/4）；发布前回归目标 Recall@5 100%。脚本默认 `0.95/2` 仅作宽松兜底。 |
| `queries-challenge.json` | **可**（开发反馈） | 用于观察候选实现、单因子/小网格对比与消融；可按开发反馈迭代，但需同步更新本文件并在 issue 记录基线与改动。冻结门禁 `--min-recall 1.0 --max-negative-hits 8`（当前反例 8/10）；`R@1`/`MRR`/`nDCG@10` 作为复核指标，不低于当前集成基线（hybrid 74.1% / 0.8540 / 0.8843，semantic 72.4% / 0.8411 / 0.8769）；文件级仅参考。 |
| `queries-holdout.json` | **不可** | 只在任务 09 做最终判定；不得用于参数扫描、候选取舍、阈值选择或查询集修改。冻结门禁 `--min-recall 1.0 --max-negative-hits 7` + `--bootstrap 1000`；当前两种模式均 `R@5` 100%、反例 7/10（19 条）、`R@1` 89.7%、`MRR` 0.9274、`nDCG@10` 0.9452，后续不得低于该基线。 |

补充约定：

- 任务 07 记录查询集与基线，任务 09 完成参数标定、冻结门禁与最终判定（见 [issue 07](../../.scratch/post-acceptance-capabilities/issues/07-retrieval-eval-datasets.md)、[issue 09](../../.scratch/post-acceptance-capabilities/issues/09-retrieval-evaluation-tuning.md) 的 `Comments`）；后续回归使用同一部署版本、同一查询集、同一 `candidate_k/page_size` 与 `search_mode`。
- 挑战集与留出集的基线指标（尤其反例命中数）与演示集量级不同，不套用演示集门禁。脚本自动门禁只有 `Recall@5` 与反例命中条数；`R@1`/`MRR`/`nDCG@10`、分类别、零结果与平均返回需人工对比基线。诊断/消融运行可显式传 `--min-recall 0 --max-negative-hits 100` 只采集指标。
- **任务 08 改动结论**：词法归一化/多 token 匹配与摘要关键词 n-gram+BM25 改进全部保留。纯词法 `keyword` 模式在演示/挑战/留出三集的 R@5 均提升（+3.6/+8.6/+5.1pp）且反例命中未增加；`semantic`/`hybrid` 在演示集与留出集与基线持平，挑战集 hybrid 的 `R@1`/`R@3`/`MRR`/`nDCG@10` 优于基线、反例与返回条数不变。详见 issue 09。
- **默认参数结论（任务 09）**：系统默认保持 `rrf_k=5`、`candidate_k=100`、`semantic_min_score=0.50`、`metadata_min_score=0.58`、三组权重 `1.0`。演示集与挑战集单因子扫描未发现同时改善演示集、挑战集与公开集且不抬高反例的默认变更；`rrf_k=2`、`metadata_min_score=0.62` 等在挑战集有收益但在公开集/演示集或稳定性上有取舍，暂不改变默认，查询时可用 `--param` 覆盖。详见 issue 09。
- 公开集 EcomRetrieval 由离线脚本 `scripts/public-recall-eval.py` 评测：它只验证标题文本上的 dense/BM25/加权 RRF 参数，**不经过中心新词法实现**，也无法覆盖元数据通道；其基线 R@5 0.668 / R@10 0.767 / R@100 0.916 / nDCG@10 0.5819 在任务 09 复跑中未回退。
- 改动系统默认值后重新部署再跑基线；参数扫描或候选对比必须使用同一部署版本、同一查询集、同一 `candidate_k/page_size` 与 `search_mode`。
- 不得记录/提交真实凭据、原文或未脱敏个人信息；评测报告为运行产物，写入部署目录或 `tmp/`，不入库。

## 5. 运行方式

在独立临时演示部署上运行（不要使用人工验收环境 `tmp/acceptance/feedstock-demo`，也不要重置开发栈共享数据）：

```bash
# 1) 独立临时部署（端口/项目名/目录均与开发栈、人工验收环境隔离）
bash scripts/demo.sh deploy --dir tmp/eval --project-name feedstock-eval-09 \
  --center-port 8943 --connector-ports 9943,9944 --ref integration/post-acceptance-capabilities

# 2) 演示集回归（冻结门禁：R@5 100%、反例 ≤2；semantic 与 hybrid）
python3 scripts/semantic-recall-eval.py --dir tmp/eval/feedstock-eval-09 --no-sweep \
  --search-mode semantic --min-recall 1.0 --max-negative-hits 2 --json-out tmp/eval/reports/demo-semantic.json
python3 scripts/semantic-recall-eval.py --dir tmp/eval/feedstock-eval-09 --no-sweep \
  --search-mode hybrid --min-recall 1.0 --max-negative-hits 2 --json-out tmp/eval/reports/demo-hybrid.json

# 3) 挑战集 / 留出集最终判定（冻结门禁；留出集加 bootstrap 1000）
for mode in semantic hybrid; do
  python3 scripts/semantic-recall-eval.py --dir tmp/eval/feedstock-eval-09 \
    --queries tests/semantic-recall/queries-challenge.json --no-sweep --search-mode $mode \
    --min-recall 1.0 --max-negative-hits 8 --json-out tmp/eval/reports/challenge-$mode.json
  python3 scripts/semantic-recall-eval.py --dir tmp/eval/feedstock-eval-09 \
    --queries tests/semantic-recall/queries-holdout.json --no-sweep --search-mode $mode \
    --bootstrap 1000 --min-recall 1.0 --max-negative-hits 7 --json-out tmp/eval/reports/holdout-$mode.json
done

# 4) 参数扫描/诊断（仅演示集与挑战集；holdout 不参与调参）
python3 scripts/semantic-recall-eval.py --dir tmp/eval/feedstock-eval-09 \
  --queries tests/semantic-recall/queries-challenge.json --search-mode hybrid \
  --min-recall 0 --max-negative-hits 100 --sweep 'rrf_k=2,5,20,60;metadata_min_score=0.55,0.58,0.62' \
  --json-out tmp/eval/reports/sweep-challenge-hybrid.json

# 5) 清理临时部署与目录
tmp/eval/feedstock-eval-09/demo.sh down --volumes --purge
rm -rf tmp/eval
```

- 在部署目录内也可用 `./demo.sh eval --queries <查询集> --no-sweep ...`；`--dir` 指向含 `deploy.env` 与 `app/` 的部署目录。
- 指标、`--sweep`、`--param`、`--bootstrap`、`--json-out` 与报告 schema 见 [docs/semantic-recall.md](../../docs/semantic-recall.md) 第 1–4 节；脚本默认行为与报告 schema 未因新增查询集而改变。
- 若需复现某次评测，请同时记录：部署版本（`deploy.env` 的 `DEPLOY_REF@DEPLOY_COMMIT`）、查询集文件名/版本、`search_mode`、`candidate_k`/`page_size`、是否传入 `--param`、`--bootstrap` 次数与种子。
