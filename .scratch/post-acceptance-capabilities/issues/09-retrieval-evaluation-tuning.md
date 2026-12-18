Status: ready-for-agent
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
