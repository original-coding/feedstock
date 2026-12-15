# T20 检索修正：项目名称/标签纳入检索文本 + 默认语义阈值校准 0.60

> Status: in-progress
> Blocked by: 19
> 分支：`t20-search-name-tags`（基于 `main`）
> 写入范围：`src/core/{model,ingest,catalog,search,app}`、`docker/compose.yaml`、`scripts/{dev-up.sh,demo-ui-smoke.cjs}`、`tests/center`、`docs/*`、`.scratch`。

## 背景

演示中用户以张伟账号在“语义”模式搜索 `招聘数据`，首位出现 `数据治理规范`，而期望的 `招聘面试题库` 排第 2，且返回 11 个项目（几乎全部可见项目）。

根因（实测 BGE-small-zh 余弦相似度与代码）：
1. 项目检索文本只有项目摘要；**项目名称与标签未参与语义/关键词匹配**。`招聘面试题库` 摘要不含“招聘”，`数据治理规范` 摘要含“数据”两次 → 查询 `招聘数据` 对 `数据治理规范` 0.571 > `招聘面试题库` 0.530。
2. 默认 `SEMANTIC_MIN_SCORE=0.45` 对 bge-small-zh 偏低：`招聘数据` 下 9/12 项目向量、14/29 文件向量 ≥0.45；再叠加文件命中，返回 11 个项目（仅 `销售培训资料` 未命中）。`数据治理规范` 的命中文件为 `规范/质量检查.md`（“数据质量检查规则与问题上报流程”）。

## 修正

1. 项目检索文本统一为 `名称 + 标签（空格分隔） + 摘要`（`model.ProjectSearchText`）：
   - ingest 的项目向量改用该文本；catalog patch 在**摘要或标签变化**时重算项目向量（原先仅摘要变化）；search 的 keyword 对项目名称/标签/摘要匹配；文件仍匹配文件摘要。
   - 文档/规范同步：`docs/current.md`、`docs/design/systems/{center,contract}.md`、`docs/catalog-search.md`、`docs/demo.md`、`docs/embedding-eval.md`、`docs/deployment.md`、notes。
2. 默认语义阈值 `0.45 → 0.60`（`DefaultSemanticMinScore`、compose、dev-up 默认值；env 可覆盖）。语义模式改为高精度；短词/标识符用默认 hybrid 或 keyword。
   - 实测（名称+标签+摘要）：
     - `招聘数据`：`招聘面试题库` 0.625（第 1）、`数据治理规范` 0.597；阈值 0.60 下仅命中招聘面试题库；其余项目最高 0.492。
     - `招聘`：招聘面试题库 0.670，其余最高 0.486；关键词“招聘”经名称/标签直接命中。
     - `回款`：文件 0.704（运营周会）命中；`收入周报`：文件 0.799 / 项目 0.640；均 ≥0.60。
     - 短词 `收入`/`差旅`/`预算` 纯语义可能低于 0.60（0.54/0.51/0.50），hybrid/keyword 仍可命中；文档已提示。
3. 测试：
   - 更新 ingest 项目向量文本断言；catalog 标签变更重嵌入与文本断言；新增 `TestSearchKeywordMatchesProjectNameAndTags`；
   - `scripts/demo-ui-smoke.cjs` 新增 3 条回归断言：语义 `招聘数据` 首位为招聘面试题库且不含数据治理规范、关键词 `招聘` 命中（冒烟 23→26 项）；
   - 复跑 Go 集成测试、E2E（后端 60/60、Web 15/15、日志扫描 0、gates）、目标独立演示重部署 + 冒烟。
4. 升级注意：已有项目向量不会自动重建（旧向量仅摘要）；演示重部署/重新接入自动重建；生产升级需重新接入或 patch 项目摘要/标签以触发重算（文档已记录）。

## Comments

（实现后填写）
