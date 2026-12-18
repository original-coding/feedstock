Status: ready-for-agent
Type: task
Area: retrieval-quality
Blocked by: 05, 09
Write scope: `docs/design/semantic-recall.md`, `docs/semantic-recall.md`, `docs/catalog-search.md`, `docs/adr/0009-descriptor-multivector-rrf-recall.md`, `docs/adr/0012-hybrid-retrieval-quality.md`（如需要）

# 10 检索设计、评测文档与 ADR 更新

## 背景

任务 08/09 改变了词法/排序或默认参数后，文档必须反映当前实现与最终决策；任务 05 还会收敛摘要/标签写作规范。不能只改代码不更新设计/评测文档。

## 范围

- 按最终实现与任务 09 的结论更新：
  - `docs/design/semantic-recall.md`：通道命中条件、词法规则（归一化/n-gram/BM25 等）、融合/排序、默认值、数据生命周期与限制；
  - `docs/semantic-recall.md`：评测方法、查询集、基线/挑战/holdout/公开集结果、参数扫描和建议，保持当前状态表述；
  - `docs/catalog-search.md`：实现口径（与设计一致）；
  - 必要时更新 `docs/adr/0009-...` 或新增 ADR（若使用新编号，默认预留 `0012-hybrid-retrieval-quality.md`），记录最终词法/融合决策和未采用的替代方案；不记录过程历史。
- 确保任务 05 的写作规范链接不被重复长文覆盖；评测结果只保留当前有效基线和结论，不保留过期试验表。
- 不修改 `docs/README.md`/`docs/design/README.md` 等共享索引；任务 19 接入。不修改 `docs/current.md` 业务规则（若确需业务规则确认，回到项目负责人）。
- 文档用中文，链接相对路径正确；遵守 `scripts/check-docs.sh` 的当前状态和历史信息规则。

## 验收

- 文档描述与实际通道、参数、默认值、模式语义一致；每个重新标定的默认值能追溯到评测依据。
- 明确“仅中文语义”“不默认 LLM 重排/查询改写/新模型”“L5 未完成”等边界；不把公开集结果写成领域验收通过。
- 设计文档和评测文档的角色分工清晰，没有互相矛盾的基线或参数。
- 相对链接/文档门禁通过（或任务 19 前已修复本任务范围内问题）。

## 验证

- 人工对照代码常量/测试更新检查；运行 `bash scripts/check-docs.sh`，确认本任务涉及文档无门禁错误。
