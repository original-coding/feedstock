Status: done
Type: task
Area: retrieval-quality
Blocked by: 07, 08
Write scope: `src/core/app/config.go`, `src/core/search/**`（仅最终默认参数如确实需要）, `docker/compose.yaml`（仅检索默认值键）, `scripts/dev-up.sh`（仅检索默认值键）, `tests/semantic-recall/**`

# 09 检索评测、参数标定与回归结论

## 背景

任务 08 提供候选实现，任务 07 提供挑战/留出查询集。本任务负责用可复现的 live API 评测做最终取舍，并对系统默认参数（`rrf_k`、通道权重、下限等）给出有依据的结论，而不是凭单条查询或主观偏好改默认。

## 范围

- 在**独立临时演示部署或开发栈**上用当前代码运行评测；不得使用/修改人工验收环境 `tmp/acceptance/feedstock-demo`。如使用临时部署，使用独立 Compose 项目、端口、目录并清理。
- 至少运行：
  - 演示集（semantic 与 hybrid）；
  - 任务 07 的挑战集与 holdout（最终判定只用 holdout）；
  - 公开集 EcomRetrieval（按现行脚本/数据，确认代码改进对公开指标的影响；无法运行时说明原因）。
- 对候选实现与参数组合做单因子/必要的小网格评测，检查：
  - 演示集 Recall@5 不回退；strict@5、MRR、nDCG@10 是否提升；
  - holdout 的正例/反例表现；
  - Ecom 的 R@5/R@10/R@100/nDCG@10 是否回退；
  - 零结果、平均返回数、反例命中是否恶化；
  - 对中文空格/标点、同义词、名称/标签/路径、长查询等类别的分别表现。
- 独立复核“过拟合”风险：holdout 不参与调参；如为提升单项指标而调整默认值，必须说明取舍。
- 如最终建议改变系统默认值，更新 `src/core/app/config.go` 默认常量、`docker/compose.yaml` 与 `scripts/dev-up.sh` 的检索默认值键及文档引用；如保持原默认，明确记录“保持默认”。
- 将最终指标、命令、环境版本、参数、查询集、反例明细写入 issue；不写真实凭据。必要时在 `tests/semantic-recall/` 增加可复现的评测入口或说明，但不修改人工验收环境。
- 不修改 `docs/design/semantic-recall.md` 等最终文档（任务 10 负责）。

## 验收

- 有一份完整、可复现的对照结论：基线 vs 候选；演示/挑战/holdout/公开集的指标均列出；回退项有解释。
- 结论能回答“为什么保留/放弃每项改动”和“默认参数是否变化”；没有未经评测的特判。
- 新默认值（如有）在代码、部署默认值和后续文档中一致；不在本任务留下未同步的配置漂移。
- 评测不污染/不重置人工验收环境，临时资源已清理。

## 验证

- 保留实际命令、报告 JSON 路径（临时产物可清理，指标写入 issue）、环境版本；与 `docs/semantic-recall.md` 当前基线对照。
- 如涉及默认值变更，运行检索相关 Go 测试，并提醒任务 10/19 同步文档。

## Comments

### 分支、提交与改动范围

- **分支**：`t09-retrieval-tuning`（基于 `integration/post-acceptance-capabilities` 的 `aa35ddd69`，已含任务 07 查询集与任务 08 候选实现）。
- **提交**：
  - `3d2ee6d`：`docs(retrieval-eval): 冻结检索评测门禁并记录任务 09 结论`（更新 `tests/semantic-recall/README.md`）。
  - `5065e7c`：`docs(retrieval-eval): 记录任务 09 评测、标定与回归结论`（本 issue）。
  - `c310e64`：`Merge branch 'integration/post-acceptance-capabilities' into t09-retrieval-tuning`（合并集成分支；最终 HEAD 以本分支 `git log` 为准）。
- **改动范围**：仅 `tests/semantic-recall/README.md` 与 `.scratch/post-acceptance-capabilities/issues/09-retrieval-evaluation-tuning.md`。**未改检索实现、未改系统默认值、未改 `src/core/app/config.go`、`docker/compose.yaml`、`scripts/dev-up.sh`、人工验收环境或开发栈数据**；未新增运行时依赖；临时报告未入库。
- **结论摘要**：任务 08 的词法归一化、多 token 匹配、摘要关键词 CJK n-gram + BM25 改动**全部保留**；系统默认参数**保持默认**（`rrf_k=5`、`candidate_k=100`、`semantic_min_score=0.50`、`metadata_min_score=0.58`、三组权重 `1.0`）。演示/留出集与基线持平，挑战集 hybrid 排序指标提升，反例未恶化；公开集 Ecom 未回退。

### 评测环境与可复现命令

- **独立临时部署**：`tmp/eval/feedstock-eval-09`，Compose 项目 `feedstock-eval-09`，端口 `8943` / `9943,9944`；使用仓库固定测试 CA；`seed-demo.py` 灌入 12 项目 / 29 文件，自检 26 项通过；评测账号 `zhangwei`（合成演示账号，凭据不记录）。未使用/未修改人工验收环境 `tmp/acceptance/feedstock-demo` 与开发栈 `feedstock` 的共享数据或索引。
- **候选版本**：`t09-retrieval-tuning@aa35ddd69`（镜像 `feedstock-eval-09-center:aa35ddd69`、`feedstock-eval-09-embedding:aa35ddd69`）。
- **基线与独立复核**：候选评测完成后，在同一目录/端口先清理候选栈，再用 `--ref d85673fcd` 部署 `main@d85673fcd` 复跑基线；semantic/hybrid 的 demo、challenge、holdout 指标与任务 07 记录逐项一致，证明环境/查询集可复现。基线部署额外采集了 `keyword` 模式作为任务 08 词法改动的消融证据，随后清理。
- **工具版本**：Linux 6.6.87.2-microsoft-standard-WSL2；Go 1.23.6；Python 3.10.12；Docker 29.7.2；Node v22.22.2；embedding 模型沿用 `BAAI/bge-small-zh-v1.5`。
- **部署命令**：
  ```bash
  source tmp/toolchain/env.sh
  bash scripts/demo.sh deploy --dir tmp/eval --project-name feedstock-eval-09 \
    --center-port 8943 --connector-ports 9943,9944 --ref t09-retrieval-tuning
  # 基线复核：先 down --volumes --purge 后同目录部署
  bash scripts/demo.sh deploy --dir tmp/eval --project-name feedstock-eval-09 \
    --center-port 8943 --connector-ports 9943,9944 --ref d85673fcd
  ```
- **评测命令**（`T=tmp/eval/feedstock-eval-09`，报告写入临时目录 `tmp/eval/reports/`，清理时删除）：
  ```bash
  # 三套查询集 × semantic/hybrid/keyword；challenge/holdout 为诊断采集时传 --min-recall 0 --max-negative-hits 100
  for set in demo challenge holdout; do for mode in semantic hybrid keyword; do
    python3 scripts/semantic-recall-eval.py --dir "$T" \
      --queries tests/semantic-recall/queries-$set.json --no-sweep --search-mode $mode \
      --min-recall 0 --max-negative-hits 100 --json-out tmp/eval/reports/$set-$mode.json
  done; done
  # holdout 加 --bootstrap 1000（seed=42）
  # 单因子扫描（仅演示集与挑战集；holdout 不参与调参）
  SPEC='rrf_k=2,5,20,60;lexical_weight=0.5,1,2;metadata_weight=0.5,1,2;semantic_weight=0.5,1,2;semantic_min_score=0.45,0.50,0.55;metadata_min_score=0.55,0.58,0.62;candidate_k=20,50,100,200'
  for cfg in "demo hybrid" "challenge hybrid" "challenge semantic" "demo semantic"; do set -- $cfg
    python3 scripts/semantic-recall-eval.py --dir "$T" --queries tests/semantic-recall/queries-$1.json \
      --search-mode $2 --min-recall 0 --max-negative-hits 100 --sweep "$SPEC" \
      --json-out tmp/eval/reports/sweep-$1-$2.json
  done
  # 最终冻结门禁判定（结果均退出码 0/PASS）
  python3 scripts/semantic-recall-eval.py --dir "$T" --no-sweep --search-mode semantic \
    --min-recall 1.0 --max-negative-hits 2
  python3 scripts/semantic-recall-eval.py --dir "$T" --no-sweep --search-mode hybrid \
    --min-recall 1.0 --max-negative-hits 2
  for mode in semantic hybrid; do
    python3 scripts/semantic-recall-eval.py --dir "$T" --queries tests/semantic-recall/queries-challenge.json \
      --no-sweep --search-mode $mode --min-recall 1.0 --max-negative-hits 8
    python3 scripts/semantic-recall-eval.py --dir "$T" --queries tests/semantic-recall/queries-holdout.json \
      --no-sweep --search-mode $mode --bootstrap 1000 --min-recall 1.0 --max-negative-hits 7
  done
  ```
- **公开集命令**（离线脚本，读取既有缓存向量，未调用开发/验收栈 embedding 服务）：
  ```bash
  PYTHONPATH=tmp/public-bench/pylibs python3 scripts/public-recall-eval.py \
    --data-dir tmp/public-bench/ecom --no-download --embed-url http://<临时部署embedding容器IP>:8080 \
    --grid --out-json tmp/eval/reports/ecom-eval09.json
  ```

### 查询集与指标对照（基线 `main@d85673f` → 候选 `t09@aa35ddd69`）

- 查询集版本：`queries-demo.json`（56 正例 + 4 反例）、`queries-challenge.json`（58 正例 + 10 反例）、`queries-holdout.json`（39 正例 + 10 反例），与任务 07 冻结版本一致；三集查询文本不重复。指标口径：`expected ∪ acceptable` 命中；`strict@5` 只认 `expected`；`candidate_k=100&page_size=100`；系统默认参数未传。
- 下表中 `A→B` 表示“基线→候选”，未变化项标“同”。

| 查询集 / 模式 | R@1 | R@3 | R@5 / strict@5 | MRR | nDCG@10 | 候选R@100 | 零结果 / 平均返回 | 反例（命中/总返回） |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| demo / semantic | 98.2%→同 | 100%→同 | 100% / 100%→同 | 0.9881→同 | 0.9876→同 | 100%→同 | 0% / 4.18→同 | 1/4（1）→同 |
| demo / hybrid | 98.2%→同 | 100%→同 | 100% / 100%→同 | 0.9911→同 | 0.9891→同 | 100%→同 | 0% / 4.18→同 | 1/4（1）→同 |
| challenge / semantic | 72.4%→同 | 96.6%→同 | 100% / 100%→同 | 0.8411→同 | 0.8769→同 | 100%→同 | 0% / 4.26→同 | 8/10（36）→同 |
| challenge / hybrid | 72.4%→**74.1%** | 96.6%→**98.3%** | 100% / 100%→同 | 0.8440→**0.8540** | 0.8792→**0.8843** | 100%→同 | 0% / 4.26→同 | 8/10（36）→同 |
| holdout / semantic | 89.7%→同 | 94.9%→同 | 100% / 100%→同 | 0.9274→同 | 0.9452→同 | 100%→同 | 0% / 3.69→同 | 7/10（19）→同 |
| holdout / hybrid | 89.7%→同 | 94.9%→同 | 100% / 100%→同 | 0.9274→同 | 0.9452→同 | 100%→同 | 0% / 3.69→同 | 7/10（19）→同 |

- **文件级（可选参考、不作门禁）**：demo `expected_files` 12 条 R@5 100%、MRR 0.917→同；challenge 11 条 R@5 100%、MRR 0.826→0.833（hybrid；semantic 0.826→同）；holdout 7 条 R@5 100%、MRR 1.000→同。
- **holdout 95% CI（bootstrap 1000，seed=42，semantic 与 hybrid 相同）**：Recall@5 100%–100%；strict@5 100%–100%；MRR 0.8547–0.9829；nDCG@10 0.8903–0.9872；候选 R@100 100%–100%。
- **候选对 holdout 仅做最终判定**：holdout 未参与任何参数扫描、候选常量调整或查询集修改；上表基线数字由任务 07 记录并经本次独立复跑逐项复核一致。
- **类别表现**：三集所有类别 Recall@5 均为 100%；challenge hybrid 的 `R@1` 为 alias 6/6、identity_name 4/4、identity_path 5/5、identity_tag **7/8**（基线 6/8）、long_natural 5/7、multi_project 4/5、paraphrase 4/10、semantic 3/7、space_punct 5/6；challenge semantic 其余类别与基线一致（identity_tag 6/8）。holdout 两种模式 `R@1` 均为 alias 4/5、identity_name 4/4、identity_path 4/4、identity_tag 5/5、long_natural 5/5、paraphrase 5/6、semantic 4/6、space_punct 4/4。demo `R@1` 为 name 12/12、natural 21/21、short 21/22（`预算` 首位非期望，R@3 命中可接受项）、tag 1/1。

### 任务 08 改动逐项评估（为什么全部保留）

| 08 改动 | 保留依据（基于本次实测） |
| --- | --- |
| NFKC/小写/空白折叠、标点分隔与 compact 匹配、统一 token 切分 | `keyword` 模式（纯词法+摘要关键词，不经向量）三集 R@5 全部提升，演示/挑战/留出分别 +3.6/+8.6/+5.1pp；典型新增命中：`FAQ / 客服`（holdout h-sp-04）、`本周回款情况`（demo natural-06）、`管理层利润与现金流`（demo natural-18）、`需求优先级怎么评估`（c-par-04）、`项目交付验收和风险清单`（c-multi-01）等。semantic 模式三集与基线持平，未观察到归一化/多 token 规则引入回归。 |
| 名称/标签/路径多 token 全包含；名称/路径不反向包含；标签反向包含仅限短关键词 | challenge hybrid 中 `需求评审流程`（c-tag-08）由 rank2 升至 rank1、`上线前检查和回滚预案`（c-par-10）由 rank4 升至 rank3；在 semantic/hybrid 下其余查询与反例返回**逐项无变化**（demo、holdout、challenge semantic 全量对比 0 处变化）。 |
| 摘要关键词字段隔离 + CJK 4 字以上 n-gram 覆盖（≥2 二元组、≥40% 覆盖、首尾锚定+前后半覆盖）+ BM25（`k1=1.2`、`b=0`） | 提升集中在 hybrid 的 `需求评审流程`、`上线前检查和回滚预案` 及 keyword 模式的长自然语言/多意图查询；demo `预算底稿` 在 keyword 下仍无命中（1 条漏召回），但未恶化；challenge/holdout/demo 的反例命中条数与总返回条数与基线完全一致（见下），未观察到“放宽词法抬高反例”。 |
| 精确档位仍为 2/1、模糊摘要 tier=0、`matched_by`/响应 schema/权重/模式/权限语义不变 | 响应排序与审计语义未变；semantic/hybrid 关键指标无回退；`keyword` 负例返回数与基线一致（challenge 6/10(10)、holdout 1/10(3)、demo 0/4）。 |
| 未改系统默认（`rrf_k`/权重/floors/candidate_k） | 保留候选即可获得挑战集 hybrid 提升；无需用默认值变更换取单项收益，避免过拟合（详见下节）。 |

- `keyword` 模式对照（基线→候选；仅用于隔离词法通道，不作为验收主模式）：

| 查询集 | R@1 | R@3 | R@5 | MRR | nDCG@10 | 零结果 | 反例（命中/总返回） | 文件级 R@5 / MRR |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| demo | 91.1%→**94.6%** | 94.6%→**98.2%** | 94.6%→**98.2%** | 0.9286→**0.9643** | 0.9141→**0.9499** | 5.4%→1.8% | 0/4（0）→同 | 41.7%/0.417→**100%/1.000** |
| challenge | 50.0%→**58.6%** | 50.0%→**58.6%** | 50.0%→**58.6%** | 0.5000→**0.5862** | 0.5000→**0.5715** | 50.0%→41.4% | 6/10（10）→同 | 63.6%/0.636→**72.7%/0.727** |
| holdout | 53.8%→**59.0%** | 53.8%→**59.0%** | 53.8%→**59.0%** | 0.5385→**0.5897** | 0.5385→**0.5897** | 46.2%→41.0% | 1/10（3）→同 | 57.1%/0.571→同 |

  > `keyword` 模式无向量通道，长自然语言/摘要语义类查询（challenge long_natural 0/7、semantic 0/7；holdout long_natural 0/5、paraphrase 1/6）零结果是模式设计使然，不是产品回归；其价值是证明 08 词法改动本身有效且未增加反例。

### 参数扫描与默认值决策

- **范围**：仅在候选部署上对 demo 与 challenge 做单因子扫描（23 个变体：`rrf_k=2,5,20,60`；三组权重 `0.5,1,2`；`semantic_min_score=0.45,0.50,0.55`；`metadata_min_score=0.55,0.58,0.62`；`candidate_k=20,50,100,200`），并做关键变体的逐查询诊断。**holdout 未参与任何扫描或取舍**。
- **关键结果（challenge hybrid 为观察重点；`默认` 指 `rrf_k=5`、权重 1.0、floors 0.50/0.58、`candidate_k=100`）**：

| 变体 | demo / hybrid | challenge / hybrid | challenge / semantic | 评估 |
| --- | --- | --- | --- | --- |
| 当前默认 | R@1 98.2%、MRR 0.991、nDCG 0.9891、反例 1/4 | R@1 74.1%、MRR 0.854、nDCG 0.8843、反例 8/10 | R@1 72.4%、MRR 0.841、nDCG 0.8769、反例 8/10 | 工作点 |
| `rrf_k=2` | R@1 98.2%、MRR 0.991（semantic 0.988→0.991） | R@1 77.6%、MRR 0.880、nDCG 0.9037 | R@1 77.6%、MRR 0.876、nDCG 0.9003 | challenge/demo 有收益；但 Ecom 上 k=2 相对 k=5：R@5 0.672 vs 0.668、R@10 **0.763 vs 0.767**、nDCG 0.5819 相同，且 k=5 是既有 Ecom 校准默认 → 不改为默认，可查询覆盖 |
| `lexical_weight=2` | R@1 100%、MRR 1.000、nDCG 0.9931 | R@1 75.9%、MRR 0.866、nDCG 0.8929 | R@1 74.1%、MRR 0.850、nDCG 0.8808 | 仅演示集明显；Ecom 已证 BM25 权重高于语义会降 top-k；保留默认 1.0 |
| `metadata_weight=0.5` | 同默认 | R@1 77.6%、MRR 0.874、nDCG 0.8992 | R@1 77.6%、MRR 0.873、nDCG 0.8980 | 与“身份元数据权重高于摘要语义”的公开集校准方向相反，Ecom 无法验证元数据通道 → 保持 1.0 |
| `semantic_weight=2` | 同默认 | R@1 77.6%、MRR 0.873、nDCG 0.8980 | R@1 77.6%、MRR 0.873、nDCG 0.8980 | 同上，仅挑战集收益，无公开集依据 → 保持 1.0 |
| `semantic_min_score=0.45` | R@1 96.4%、平均返回 7.43、反例 3/4 | R@1 75.9%、平均返回 7.09、反例 10/10 | 平均返回 7.09、反例 10/10 | 放宽下限只增噪声与反例 → 保持 0.50 |
| `semantic_min_score=0.55` | R@5 98.2%、零结果 1.8% | R@5 96.6%、零结果 1.7% | R@5 96.6%、零结果 1.7% | 收紧导致 R@5 回退 → 保持 0.50 |
| `metadata_min_score=0.55` | R@1 96.4% | R@1 84.5%、MRR 0.903、nDCG 0.9191、反例 8/10 | R@1 82.8%、MRR 0.894、nDCG 0.9113 | demo 回退；challenge 的非单调收益提示阈值为小语料局部现象 → 保持 0.58 |
| `metadata_min_score=0.62` | 同默认（平均返回 4.18→4.16） | R@1 82.8%、MRR 0.900、nDCG 0.9186、反例 8/10 | R@1 82.8%、MRR 0.899、nDCG 0.9174 | challenge 提升但 0.55 与 0.62 同时高、0.58 局部低（小语料非单调）；Ecom 无元数据通道验证，真实语料风险未知 → 保持 0.58；列为 L5 候选 |
| `candidate_k=20/50/100/200` | 全部同默认 | 全部同默认（候选 R@100 仅深度标注变化） | 全部同默认 | 20 已足够当前语料；保持 100 与既有候选 R@100 口径一致 |

- **默认值决策：保持默认（不改代码/配置）**。依据：① 候选实现不依赖默认变更即可在挑战集 hybrid 提升且反例不变；② 有收益的变体均存在明确取舍或风险：`rrf_k=2` 在 Ecom 上 R@10 轻微下降、`metadata_min_score=0.62`/`metadata_weight=0.5`/`semantic_weight=2` 只有合成挑战集与 12 项目小语料证据、Ecom 无法验证元数据通道，且 `metadata_min_score` 在 0.55–0.62 间非单调；③ `semantic_min_score` 与 `lexical_weight` 的扫描复现了原有校准结论；④ 避免用合成集单因子最优点替代基于公开集+演示集校准的默认值，降低过拟合风险。`src/core/app/config.go`、`docker/compose.yaml`、`scripts/dev-up.sh` 三处默认值均未变，无配置漂移。
- **Go 验证**：`go test ./src/core/search/... -count=1` 通过（`ok`；本次无代码变更，作为回归确认）。

### 公开集 EcomRetrieval 对照

- **命令与数据**：`PYTHONPATH=tmp/public-bench/pylibs python3 scripts/public-recall-eval.py --data-dir tmp/public-bench/ecom --no-download --embed-url <临时部署embedding> --grid --out-json ...`；100,902 标题 / 1,000 查询 / 1,000 qrels；直接读取 `tmp/public-bench/ecom` 已缓存的向量，未重新嵌入、未修改数据或产品语义。
- **复跑结果与既有 `results-full.json` 的 `metrics` 与 `grid` 逐项完全一致**：

| 方案 | R@5 | R@10 | R@100 | nDCG@10 |
| --- | --- | --- | --- | --- |
| dense（无指令） | 0.650 | 0.732 | 0.892 | 0.5686 |
| dense（BGE 指令） | 0.637 | 0.723 | 0.894 | 0.5572 |
| BM25 bigram | 0.511 | 0.583 | 0.807 | 0.4402 |
| 校准 RRF（BM25 0.5 / dense 1.0，k=5） | **0.668** | **0.767** | **0.916** | **0.5819** |
| 校准 RRF + floor 0.50 | 0.666 | 0.766 | 0.917 | 0.5815 |

- **是否回退**：R@5 / R@10 / R@100 / nDCG@10 **均未回退**（与既有基线数值完全相同；相对 dense/BM25 基线仍全面更优）。
- **解释边界（必须随结论引用）**：`scripts/public-recall-eval.py` 是离线脚本，使用自带的字符 bigram BM25（`k1=1.5,b=0.75`）与缓存向量，**不经过中心 Go 实现的新词法/摘要关键词通道**；Ecom 仅有商品标题，无独立名称/标签/路径/元数据字段，**无法验证元数据通道、元数据下限与多 token 身份匹配**。因此 Ecom 复跑的作用是确认“默认参数、向量与既有 RRF 校准未变且无回退”，不能用来证明任务 08 新词法对公开集的影响；08 新词法收益的证据来自三套演示语料查询集的 `keyword`/`hybrid` 对照。未为跑 Ecom 修改任何产品语义。

### 反例明细、已知误召回与未命中（候选默认参数）

- **反例命中与基线完全一致**（semantic 与 hybrid 相同；`keyword` 也不高于基线），总返回条数相同，未出现新的反例命中项：
  - **demo 1/4（1 条）**：`员工食堂菜单`→`运营周会`。
  - **challenge 8/10（36 条）**：`员工考勤请假制度`、`服务器机房搬迁方案` 无命中；`采购招标流程`→财务报销指南/研发知识库/客服常见问题/数据治理规范/客户成功案例库（10）；`团建旅游行程安排`→财务报销指南/运营周会（2）；`劳动合同续签模板`→研发知识库/客户成功案例库/招聘面试题库/运营周会（4）；`员工绩效考核办法`→招聘面试题库/数据治理规范/运营周会/销售培训资料/研发知识库（5）；`专利申报流程`→财务报销指南/研发知识库/客服常见问题/数据治理规范/运营周会（6）；`财务审计年报`→财务报销指南/数据治理规范/运营周会（3）；`销售提成计算规则`→销售培训资料/数据治理规范/财务报销指南（3）；`数据仓库搭建教程`→数据治理规范/季度经营复盘/招聘面试题库（3）。
  - **holdout 7/10（19 条）**：`员工健康体检预约`、`咖啡机采购与维修`、`年会抽奖环节主持词` 无命中；`办公室装修预算方案`→市场活动素材/招聘面试题库/高管驾驶舱/运营周会/研发知识库（5）；`公司股权激励分配方案`→高管驾驶舱/市场活动素材（2）；`机房空调巡检记录`→财务报销指南（1）；`商标注册申请流程`→研发知识库/客服常见问题/财务报销指南/数据治理规范/客户成功案例库（5）；`会议室预订使用规则`→运营周会/高管驾驶舱（2）；`仓库库存盘点差异处理`→客户成功案例库/季度经营复盘/招聘面试题库（3）；`在线课程视频剪辑规范`→研发知识库（1）。
  - 共性：泛化词（流程/规范/方案/预算/数据/模板等）导致多项目弱命中；08 的模糊摘要规则未增加命中条数或总返回。后续若继续抑制反例，应结合真实语料与业务可接受度，不宜仅凭合成集抬高向量下限或关闭摘要关键词通道。
- **已知排序/未命中（R@5 三集均为 0 漏召回；问题集中在 R@1/R@3 排序与反例）**：
  - demo：`预算` semantic rank3、hybrid rank2（`产品需求池` 首位；`市场活动素材` 可接受项在 R@3 内）。
  - challenge hybrid R@1 未中 15 条（semantic 16 条）：`c-par-09 客户续约合同审批流程`/`c-par-06 候选人评分标准`/`c-par-08 客户拜访前要准备什么`/`c-sem-03 项目做完后怎么验收`/`c-sem-04 公司赚钱能力和资金周转` 等 rank2；`c-sp-06 市场 活动 预算 投放 复盘`、`c-par-02 发布上线前要核对哪些事项`、`c-par-10 上线前检查和回滚预案`、`c-sem-06 办完一场推广后怎么做总结` rank3；`c-sem-05 客户被压价时怎么回应` rank5；其余为未中 rank1 但 R@3/R@5 命中。相较基线，hybrid 的显著变化仅为 c-tag-08（2→1）与 c-par-10（4→3）。
  - holdout R@1 未中 4 条（与基线相同）：`h-alias-02 验收标准` rank3、`h-par-02 客户说预算有限时销售怎么回应` rank3、`h-sem-04 大客户集中度太高有什么风险和应对办法` rank4、`h-sem-05 客户已有类似工具时怎么介绍我们的差异` rank4；R@5 全部命中。
- **零结果/平均返回**：semantic 与 hybrid 在三集均为零结果 0%、平均返回 4.18/4.26/3.69（与基线一致）；未观察到返回条数膨胀。`keyword` 模式零结果较高属模式设计使然（无向量通道），见上节。

### 冻结门禁与最终判定

- **演示集（回归）**：`--min-recall 1.0 --max-negative-hits 2`（基线反例 1/4）。本次 semantic/hybrid 均 PASS。
- **挑战集**：`--min-recall 1.0 --max-negative-hits 8`（基线反例 8/10）；`R@1`/`MRR`/`nDCG@10` 人工复核不低于当前基线（hybrid 74.1% / 0.8540 / 0.8843；semantic 72.4% / 0.8411 / 0.8769），文件级仅参考。本次 semantic/hybrid 均 PASS。
- **留出集（最终判定）**：`--bootstrap 1000 --min-recall 1.0 --max-negative-hits 7`（基线反例 7/10、19 条）；`R@1` 89.7%、`MRR` 0.9274、`nDCG@10` 0.9452 不得低于基线；同时报告 bootstrap 95% CI（MRR 0.8547–0.9829、nDCG 0.8903–0.9872）。本次 semantic/hybrid 均 PASS（退出码 0）。
- **公开集**：`R@5 ≥ 0.668`、`R@10 ≥ 0.767`、`R@100 ≥ 0.916`、`nDCG@10 ≥ 0.5819`（不低于校准 RRF 基线，且不低于 dense/BM25）；本次完全一致。
- **门禁口径说明**：挑战/留出集的反例基线显著高于 demo（8/10、7/10），故不套用 demo 的 `0.95/2`；冻结值来自任务 07 基线，候选在默认参数下满足。门禁只自动约束 R@5 与反例条数，其余指标靠报告人工对比；后续若调整默认或词法常量，必须重跑三集，且 holdout 仍需冻结后单次判定。
- **范围声明**：以上为 12 项目合成演示语料 + Ecom 公开标题集上的结论，**不构成 L5 真实业务语料领域验收**；真实语料到位后需按 `docs/semantic-recall.md` 第 7 节重新划分 dev/holdout、重标 `metadata_min_score`/`semantic_min_score` 与权重并重跑。

### 清理状态

- 已执行候选与基线两轮的 `demo.sh down --volumes --purge`，并删除 `tmp/eval`、临时报告与 `feedstock-eval-09-center:*`、`feedstock-eval-09-embedding:*` 临时镜像。
- 复核：`8943` / `9943` / `9944` 端口空闲；无 `feedstock-eval-09` 容器、卷、网络、镜像残留；未使用/未修改人工验收环境 `tmp/acceptance/feedstock-demo`（8543/9543,9544）与开发栈 `feedstock`（8443），未改动共享索引或演示数据。
- 无环境问题；部署、seed 自检（26 项）、三集 × 三模式评测、扫描与公开集复跑均成功。报告为临时产物，未入库；指标与命令已记录于本文。

### 给任务 10 / 19 的要点

- **10（文档）**：
  - `docs/semantic-recall.md`：补充挑战集（58+10）与留出集（39+10）的类别/用途/基线；写入上述冻结门禁（demo 1.0/2、challenge 1.0/8、holdout 1.0/7+bootstrap 1000）；写入“默认参数保持不变”的结论；更新公开集 Ecom 对照说明（数值未变，并注明离线脚本边界）；保留“合成集/公开集不等于 L5 领域验收”声明。
  - `docs/design/semantic-recall.md`：按任务 08 的交接同步新词法/摘要关键词实现（NFKC、多 token、n-gram+BM25、`b=0`、tier 规则），删除“空白 token 子串/不做中文分词”旧描述；补充挑战/留出集与冻结门禁结论；不要沿用 08 之前的 `ProjectSearchText` 旧描述。
  - 默认值表述保持 `rrf_k=5`、`candidate_k=100`、`semantic_min_score=0.50`、`metadata_min_score=0.58`、三组权重 1.0；本次未改代码/配置默认。
- **19（集成/门禁）**：使用 `tests/semantic-recall/README.md` 第 5 节的冻结门禁命令，在**独立临时部署**上重跑三集 × semantic/hybrid + Ecom；确认 demo 1.0/2、challenge 1.0/8、holdout 1.0/7 通过且 R@1/MRR/nDCG 不低于上述基线；确认 `config.go`/`compose.yaml`/`dev-up.sh` 默认值一致且无漂移；不要用 `tmp/acceptance/feedstock-demo` 或开发栈数据做修改性操作；最终结论须注明 L5 未完成。
- **关键数字速查**：候选 challenge/hybrid R@1 74.1%、R@3 98.3%、R@5 100%、MRR 0.8540、nDCG@10 0.8843、反例 8/10（36）；holdout 两模式 R@1 89.7%、R@3 94.9%、R@5 100%、MRR 0.9274、nDCG@10 0.9452、反例 7/10（19）；demo 两模式 R@1 98.2%、R@5 100%、MRR 0.988/0.991、nDCG 0.9876/0.9891、反例 1/4（1）；Ecom 校准 RRF R@5 0.668 / R@10 0.767 / R@100 0.916 / nDCG@10 0.5819。
