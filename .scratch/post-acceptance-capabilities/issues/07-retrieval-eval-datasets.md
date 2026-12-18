Status: ready-for-agent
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
