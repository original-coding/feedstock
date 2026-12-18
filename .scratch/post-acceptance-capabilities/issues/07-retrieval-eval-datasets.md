Status: done
Type: task
Area: retrieval-quality
Blocked by: none
Write scope: `tests/semantic-recall/**`, `scripts/semantic-recall-eval.py`

# 07 检索评测基线与挑战/留出查询集

## 背景

现有演示集 56 正例 + 4 反例已经接近满分，单独调参容易过拟合；公开集 EcomRetrieval 是重要外部验证，但只有标题、无项目元数据。需要在不依赖真实业务语料的前提下，增加能暴露中文词法/融合问题的查询集，并固定可复现的评测口径。

## 范围

- 保留 `tests/semantic-recall/queries-demo.json` 和现有指标口径；新增用于开发的挑战集和用于最终判定的 holdout 查询集（文件命名自定，需在 issue 说明），覆盖：
  - 中文分词/空格/标点：`招聘 面试`、`编码 规范`、`客户/案例` 等；
  - 长自然语言与同义改写；
  - 名称/标签/路径身份命中与摘要语义命中；
  - 短关键词、别名/缩写；
  - 不相关反例和容易误召回的泛化词；
  - 如需，标注 expected_files（仅参考、不作门禁）。
- 给查询集写清来源/构造方法、正例/反例数量、expected/acceptable 规则、如何使用；holdout 不得参与参数调优。
- 如现有 `scripts/semantic-recall-eval.py` 无法表达新类别或无法在不构建独立演示部署时针对指定中心评测，可按需要小幅扩展；保持默认行为、报告 schema 和现有命令兼容，不引入新业务字段。
- 跑一次当前代码在这些查询集上的基线，记录在 issue（指标、环境、命令、数据版本；不要写真实凭据）。

## 验收

- 查询集可被现有评测脚本加载，字段结构正确，正例/反例比例合理，说明足以让他人复现。
- 新查询确实覆盖目标场景，而不是重复演示集的近义改写；holdout 与挑战集分离。
- 基线运行成功，指标可复现；对当前结果中已知的误召回/漏召回有记录。
- 不修改检索实现（任务 08 负责），不改人工验收环境。

## 验证

- 在开发栈或临时演示部署上运行 `scripts/semantic-recall-eval.py --no-sweep`（或等价入口），保存命令和脱敏结果摘要。若使用临时部署，确保使用独立 Compose 项目/端口并清理。

## Comments

### 交付物与分支

- **分支**：`t07-eval-datasets`（基于 `integration/post-acceptance-capabilities`，基线提交 `d85673fcd`）。
- **提交**：`4e26b4e`（`test(retrieval): 新增检索评测挑战集与留出查询集`）；本 issue 记录随后提交。
- **新增文件**：
  - `tests/semantic-recall/queries-challenge.json`：开发反馈用挑战集，**58 正例 + 10 反例**，文件级可选标注 11 条；类别：`space_punct` 6、`identity_name` 4、`identity_tag` 8、`identity_path` 5、`alias` 6、`long_natural` 7、`paraphrase` 10、`semantic` 7、`multi_project` 5。
  - `tests/semantic-recall/queries-holdout.json`：仅最终判定用留出集，**39 正例 + 10 反例**，文件级可选标注 7 条；类别：`space_punct` 4、`identity_name` 4、`identity_tag` 5、`identity_path` 4、`alias` 5、`long_natural` 5、`paraphrase` 6、`semantic` 6。
  - `tests/semantic-recall/README.md`：三个查询集的来源/构造方法、正例/反例与类别计数、`expected`/`acceptable`/`expected_files` 规则、挑战集与 holdout 使用纪律、独立部署评测与清理命令。
- **未修改**：`tests/semantic-recall/queries-demo.json`、`scripts/semantic-recall-eval.py`（现有 `--dir`/`--queries`/`--bootstrap`/`--min-recall`/`--max-negative-hits`、分类别与多 `expected` 已满足需求；默认行为、报告 schema 与现有命令不变）、检索实现、共享索引文档、人工验收环境。

### 查询集说明

- **事实来源**：`scripts/seed-demo.py` 的 12 个项目 / 29 个文件描述符（名称、标签、摘要、路径、文件摘要），不引用正文、真实业务数据或凭据；评测账号 `zhangwei` 可见全部 12 个项目（含 hidden 的 `高管驾驶舱`）；`市场活动素材` 的隐藏文件 `内部/预算底稿.md` 对评测账号不可见，未作为目标或 `expected_files`。
- **构造方法**：按“空格/标点割裂、长自然语言、同义改写、名称/标签/路径身份、摘要语义、短关键词/别名、多意图”分别构造；与演示集 56 正例/4 反例及彼此查询文本均不重复（三集合计 177 条唯一查询）。反例选取语料主题之外、但共享 `流程/规范/方案/预算/客户/销售/财务/数据/模板/活动/规则` 等泛化词的查询，以观察误召回。
- **期望规则**：`expected` 为主项目（可多个，如 `经营` 同时期望 `季度经营复盘` 与 `高管驾驶舱`），`acceptable` 为语义可接受的其它项目；`Recall@k`/`MRR`/`nDCG@10` 按 `expected ∪ acceptable`，`strict@5` 只认 `expected`；`expected_files` 仅文件级参考、不作门禁。
- **挑战集 vs holdout**：挑战集用于任务 08/09 开发反馈与消融；首轮探测后补充了多 token、多意图与误召回观察项，最终版本为 58+10。holdout 独立构造，未因探测或基线结果修改，**不参与调参**，只在任务 09 最终判定；任务 07 仅记录基线指标（含 bootstrap 1000）。

### 基线环境与命令

- **部署**：独立临时部署 `tmp/eval/feedstock-eval-07`，Compose 项目 `feedstock-eval-07`，端口 `8843` / `9843,9844`；`--ref main` → `main@d85673fcd`；镜像 `feedstock-eval-07-center:d85673fcd`、`feedstock-eval-07-embedding:d85673fcd`；`seed-demo.py` 灌入 12 项目/29 文件并自检 26 项通过；评测账号 `zhangwei`。未使用/未修改人工验收环境 `tmp/acceptance/feedstock-demo` 与开发栈 `feedstock` 的共享数据。
- **系统默认**（未传查询参数，据 `compose.env`）：`rrf_k=5`、`semantic_min_score=0.50`、`metadata_min_score=0.58`、`lexical_weight=metadata_weight=semantic_weight=1.0`；评测固定 `candidate_k=100&page_size=100`。
- **命令**（均在 worktree 内执行；报告写入临时目录，清理时删除）：
  ```bash
  bash scripts/demo.sh deploy --dir tmp/eval --project-name feedstock-eval-07 \
    --center-port 8843 --connector-ports 9843,9844 --ref main
  python3 scripts/semantic-recall-eval.py --dir tmp/eval/feedstock-eval-07 \
    --queries tests/semantic-recall/queries-demo.json --no-sweep --search-mode semantic \
    --json-out tmp/eval/reports/demo-semantic.json
  python3 scripts/semantic-recall-eval.py --dir tmp/eval/feedstock-eval-07 \
    --queries tests/semantic-recall/queries-demo.json --no-sweep --search-mode hybrid \
    --json-out tmp/eval/reports/demo-hybrid.json
  for set in challenge holdout; do for mode in semantic hybrid; do
    python3 scripts/semantic-recall-eval.py --dir tmp/eval/feedstock-eval-07 \
      --queries tests/semantic-recall/queries-$set.json --no-sweep --search-mode $mode \
      --min-recall 0 --max-negative-hits 100 --json-out tmp/eval/reports/$set-$mode.json
  done; done
  # holdout 另加 --bootstrap 1000；报告基线指标不变，仅增加 95% CI
  ```
  > 挑战集/留出集为诊断集，运行显式传 `--min-recall 0 --max-negative-hits 100` 仅采集指标；默认门禁（0.95/2）为演示集设置，正式门禁由任务 09 冻结。

### 基线指标（集成基线 `main@d85673fcd`，2026-12-18）

| 查询集 / 模式 | 正例/反例 | Recall@1 | Recall@3 | Recall@5 | strict@5 | MRR | nDCG@10 | 候选R@100 | 零结果 | 平均返回 | 反例命中（总返回） |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| demo / semantic | 56/4 | 98.2% | 100% | 100% | 100% | 0.988 | 0.9876 | 100% | 0% | 4.18 | 1/4（1） |
| demo / hybrid | 56/4 | 98.2% | 100% | 100% | 100% | 0.991 | 0.9891 | 100% | 0% | 4.18 | 1/4（1） |
| challenge / semantic | 58/10 | 72.4% | 96.6% | 100% | 100% | 0.841 | 0.8769 | 100% | 0% | 4.26 | 8/10（36） |
| challenge / hybrid | 58/10 | 72.4% | 96.6% | 100% | 100% | 0.844 | 0.8792 | 100% | 0% | 4.26 | 8/10（36） |
| holdout / semantic | 39/10 | 89.7% | 94.9% | 100% | 100% | 0.927 | 0.9452 | 100% | 0% | 3.69 | 7/10（19） |
| holdout / hybrid | 39/10 | 89.7% | 94.9% | 100% | 100% | 0.927 | 0.9452 | 100% | 0% | 3.69 | 7/10（19） |

- **分类别 Recall@5**：demo 全类别 100%；challenge 与 holdout 全类别 100%（challenge hit@1 最低：`semantic` 3/7、`paraphrase` 4/10、`long_natural` 5/7；holdout hit@1 最低：`alias` 4/5、`semantic` 4/6）。
- **文件级（可选参考，不作门禁）**：demo 12 条 R@5 100%、MRR 0.917；challenge 11 条 R@5 100%、MRR 0.826（`c-par-02` 文件 rank2、`c-par-07` rank3、`c-par-10` rank4）；holdout 7 条 R@5 100%、MRR 1.000。
- **holdout bootstrap 95% CI**（1000 次，seed=42）：Recall@5 100%–100%、strict@5 100%–100%、MRR 0.855–0.983、nDCG@10 0.8903–0.9872、候选R@100 100%–100%。
- **演示集回归**：与 `docs/semantic-recall.md` 当前基线一致（semantic MRR 0.988/nDCG 0.9876、hybrid 0.991/0.9891，反例 `员工食堂菜单` 1/4）。

### 已知误召回与排序/漏召回

- **Recall@5 未命中**：三集均无（0 条）；当前问题集中在 **R@1/R@3 排序** 与 **反例误召回**。
- **挑战集 R@1 未中 16 条（R@3 未中 2 条）**：
  - rank 4–5（已接近漏召回）：`上线前检查和回滚预案`（研发知识库 rank4，数据治理规范/运营周会/客户成功案例库在前）；`客户被压价时怎么回应`（销售培训资料 rank5，客户成功案例库/客服常见问题/运营周会/财务报销指南在前）。
  - 多 token/标签与泛化标签误召回：`市场 活动 预算 投放 复盘`（市场活动素材 rank3，客户成功案例库/季度经营复盘在前）；`活动复盘素材`（semantic rank3、hybrid rank2，客户成功案例库/季度经营复盘在前）；`需求评审流程`（客服常见问题 rank1，研发知识库 rank2、产品需求池 rank3）；`项目里程碑和交付时间`（客户成功案例库 rank1，产品需求池 rank2、运营周会 rank3）；`客户续约合同审批流程`（客服常见问题 rank1，客户成功案例库 rank2）。
  - 摘要语义/跨项目混淆：`发布上线前要核对哪些事项`（数据治理规范 rank1、产品需求池 rank2、研发知识库 rank3）；`候选人评分标准`（研发知识库 rank1、招聘面试题库 rank2）；`上线后要观察什么指标`（数据治理规范 rank1、研发知识库 rank2）；`客户拜访前要准备什么`（客户成功案例库 rank1、销售培训资料 rank2）；`销售新人遇到客户压价、说预算有限时怎么回应`（客户成功案例库 rank1、销售培训资料 rank2）；`项目做完后怎么验收、什么算合格`（研发知识库 rank1、客户成功案例库 rank2）；`公司赚钱能力和资金周转怎么样`（运营周会 rank1、高管驾驶舱 rank2）；`办完一场推广后怎么做总结和下次优化`（客户成功案例库 rank1、产品需求池 rank2、市场活动素材 rank3）。
- **holdout R@1 未中 4 条**：`验收标准`（数据治理规范、研发知识库在前，客户成功案例库 rank3）；`客户说预算有限时销售怎么回应`（客户成功案例库、财务报销指南在前，销售培训资料 rank3）；`大客户集中度太高有什么风险和应对办法`（高管驾驶舱 rank4）；`客户已有类似工具时怎么介绍我们的差异`（销售培训资料 rank4）。
- **反例命中（semantic 与 hybrid 一致）**：
  - challenge 8/10：`采购招标流程`→财务报销指南/研发知识库/客服常见问题/数据治理规范/客户成功案例库（10 条）；`团建旅游行程安排`→财务报销指南/运营周会；`劳动合同续签模板`→研发知识库/客户成功案例库/招聘面试题库/运营周会；`员工绩效考核办法`→招聘面试题库/数据治理规范/运营周会/销售培训资料/研发知识库；`专利申报流程`→财务报销指南/研发知识库/客服常见问题/数据治理规范/运营周会；`财务审计年报`→财务报销指南/数据治理规范/运营周会；`销售提成计算规则`→销售培训资料/数据治理规范/财务报销指南；`数据仓库搭建教程`→数据治理规范/季度经营复盘/招聘面试题库。未命中：`员工考勤请假制度`、`服务器机房搬迁方案`。
  - holdout 7/10：`办公室装修预算方案`→市场活动素材/招聘面试题库/高管驾驶舱/运营周会/研发知识库；`公司股权激励分配方案`→高管驾驶舱/市场活动素材；`机房空调巡检记录`→财务报销指南；`商标注册申请流程`→研发知识库/客服常见问题/财务报销指南/数据治理规范/客户成功案例库；`会议室预订使用规则`→运营周会/高管驾驶舱；`仓库库存盘点差异处理`→客户成功案例库/季度经营复盘/招聘面试题库；`在线课程视频剪辑规范`→研发知识库。未命中：`员工健康体检预约`、`咖啡机采购与维修`、`年会抽奖环节主持词`。
- **hybrid vs semantic**：仅 `活动复盘素材` 从 rank3 升至 rank2（及 `经营` 尾部差异），challenge MRR +0.003、nDCG +0.0023；holdout 无变化。摘要关键词通道（0.5 权重、空白 token 全包含）对紧凑中文、多 token、标点组合帮助有限。
- **描述符覆盖局限（未纳入查询集）**：探测 `新员工怎么快速独立跟单` 返回 0 条，因“独立跟单”只在正文、描述符未覆盖；按“不切正文”设计未作为正例，避免让任务 08 追正文概念。若后续数据治理/真实语料需要覆盖此类问法，应改摘要/标签而非放宽检索。
- **反例共性**：泛化词导致多项目召回；挑战集 8/10、holdout 7/10 有命中，说明“多 token 全包含/放宽词法”需同时控制反例，不能只看正例 R@5。

### 给任务 08 / 09 的要点

- **08（实现）**：用 challenge 做开发反馈，重点验证查询/文本归一化（全半角、空白、标点）、名称/标签/路径的多 token 覆盖、摘要关键词 CJK n-gram/BM25 与融合排序；改动不得写死项目名/标签，不得引入 holdout 特判；每次候选对比同时看 challenge 与 demo 的 R@1/MRR/nDCG/反例，避免为正例放宽而抬高反例。
- **09（评测/标定）**：demo 保持 Recall@5 100%、反例 1/4 不回退；challenge/holdout 基线 Recall@5 均 100%，改进目标应看 R@1/MRR/nDCG/反例（不劣于本基线）；challenge 可迭代但需重跑基线并记录版本；holdout 冻结、仅最终判定，使用 `--bootstrap 1000`；默认门禁 0.95/2 不直接套用，门禁值由 09 依据基线冻结（holdout 反例基线 7/10）；报告需写明查询集版本与部署版本，且不得把合成集结论写成 L5 领域验收。
- **文档/后续**：`docs/semantic-recall.md` 的正式查询集/基线/门禁说明由任务 10 更新；本 issue 与 `tests/semantic-recall/README.md` 记录当前构造与使用纪律。

### 临时资源清理

- 已执行 `tmp/eval/feedstock-eval-07/demo.sh down --volumes --purge`，并删除 `tmp/eval` 与临时镜像 `feedstock-eval-07-center:d85673fcd`、`feedstock-eval-07-embedding:d85673fcd`。
- 复核：`8843/9843/9844` 端口空闲，无 `feedstock-eval-07` 容器/卷/网络/镜像残留；人工验收环境 `feedstock-demo`（8543/9543,9544）与开发栈 `feedstock`（8443）保持运行、未改动。
- 环境问题：无；部署、seed 自检（26 项）与三套查询集评测均成功。报告为临时产物，未入库；指标已在本文记录。
