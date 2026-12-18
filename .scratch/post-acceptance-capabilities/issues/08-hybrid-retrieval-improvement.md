Status: done
Type: task
Area: retrieval-quality
Blocked by: none
Write scope: `src/core/search/**`, `tests/center/search*_test.go`

# 08 混合检索词法与融合优化实现

## 背景

当前 8 通道加权 RRF 中，摘要关键词通道按空白切分 token 做子串匹配，不做中文分词/BM25；名称/标签/路径词法也只有简单子串。面对中文无空格、标点/空格割裂、多 token 身份查询和自然语言时，存在可改进的词法召回和排序空间。需要在不改变 API 响应结构和权限语义的前提下做深度优化。

## 范围

- 先复现当前基线，再在 `src/core/search/` 内实现并比较候选改进，例如：
  - 查询/文本的 Unicode 全半角、空白、标点归一化，中文连续片段与拉丁语词的统一切分；
  - 名称/标签/路径的多 token 全包含或覆盖策略，避免长查询反向匹配造成误召回；
  - 摘要关键词通道升级为 CJK 字符/二元 n-gram + BM25 或等价打分，并保持“所有 token/覆盖”语义可控；
  - 稳定排序、精确档位与 RRF 融合的兼容处理；
  - 如确有必要，可增加基于现有向量的轻量融合/重排，但不得默认引入 LLM、查询改写或新 embedding 模型。
- 保持：
  - 响应 schema、字段、`matched_by`、`access_summary`、审计语义不变；
  - 查询参数/默认值接口不在本任务新增；若需要新增外部参数，先回到任务 07/09 与契约，不得自行扩展；
  - `keyword` 模式不调用 embedding；`semantic`/`hybrid` 的可见性、过滤、候选深度与分页语义不变；
  - 无 q 的更新排序、项目级命中即可、`matched_files` 可空等现有语义。
- 为新增的归一化/切分/打分/匹配函数补聚焦测试；覆盖中文无空格、标点、大小写/全半角、标签反向包含边界、长查询不误匹配、空查询、候选排序稳定。
- 性能保持在当前实现量级；若复杂度过高，记录取舍，不引入未经评估的外部搜索服务。

## 验收

- 单元/集成测试覆盖新增逻辑和关键边界；现有搜索相关测试不回归。
- 同一输入在测试中可稳定复现；不因动态 map 顺序产生不确定排序。
- 代码实现的是检索质量改进，不是只对某几个演示查询的特判；不得写死演示项目名/标签。
- 最终是否保留某项改进由任务 09 的评测决定；本任务可先提供候选并说明预期。

## 验证

- 运行 `go test ./src/core/search/...` 及搜索相关的 `tests/center` 测试。
- 基于现有演示集/公开集做开发反馈，完整基线/挑战/holdout 判定由任务 09 负责；在本任务 issue 记录候选效果，避免无依据地改变系统默认。

## Comments

### 分支与提交

- **分支**：`t08-hybrid-retrieval`（基于 `integration/post-acceptance-capabilities` 的 `d85673fcd`）。
- **实现提交**：`bc16f3f`（`feat(retrieval): 归一化词法匹配与摘要关键词 n-gram/BM25 优化`）；随后按流程合并 `integration/post-acceptance-capabilities`（合并提交以本分支 `git log` 为准）。
- **改动范围**：`src/core/search/{lexical.go,summary_keyword.go,retrieval.go,search.go,lexical_test.go}`、`tests/center/search_hybrid_lexical_test.go`；`go.mod` 仅把已在 `go.sum` 中的 `golang.org/x/text v0.21.0` 从 indirect 提升为 direct（NFKC 归一化，无新模块下载、无 go.sum 变化）。未改响应 schema、`matched_by`、`access_summary`、审计、`/search` 参数、系统默认配置、文档、共享索引、人工验收环境或开发栈。

### 实现方案（确定性词法改进）

1. **归一化与统一切分（`lexical.go`）**
   - 查询与文本统一：NFKC 全半角归一 → 小写 → Unicode 空白折叠为单空格并去首尾；标点/空白/连字符作为分隔符；`compact` 文本去掉空白与标点（保留 CJK、字母、数字、下划线），用于忽略空格/标点/全半角差异的匹配。
   - token 切分：CJK 连续片段与拉丁/数字/下划线词分开，混合文本（如 `2024年Q4收入周报`）切为 `2024/年/q4/收入周报`；token 首尾下划线裁剪；查询与文本使用同一规则。
2. **名称/标签/路径多 token 匹配（`lexical.go`）**
   - 名称：归一化/compact 全等为 tier 2；查询全部 token 均出现在名称中为 tier 1；**不做**“名称包含于长查询”的反向匹配。
   - 标签：归一化/compact 全等为 tier 2；查询是标签子串、或全部 token 被标签集合覆盖（可跨标签）为 tier 1；仅对**无空白/标点分隔且 ≤8 rune** 的短关键词保留“查询包含标签”（tier 1，标签 ≥2 rune），长查询与多词查询不做反向包含。
   - 路径：完整路径/文件名/去扩展名文件名/分段全等（含 compact 全等）为 tier 2；忽略空格/标点/全半角的子串或多 token 全包含为 tier 1；不做路径反向包含。例：`收入周报` → `收入/周报.md`；`编码 规范` / `规范 编码` → `规范/编码规范.md`；`客户/案例` / `客户 案例` → `客户/案例复盘.md`。
   - 纯标点查询只允许精确全等，不做子串/反向匹配。
   - 名称/标签/路径精确档位仍为 2/1，保持既有 RRF 精确层次与通道权重不变。
3. **摘要关键词通道升级（`summary_keyword.go`）**
   - 项目侧检索文本仍为“名称 + 各标签 + 摘要”，文件侧为文件摘要；按字段隔离归一化文本（换行/NUL 分隔），避免跨字段拼出子串或二元组（旧实现将标签以空格拼接）。
   - 覆盖语义：查询 token 必须全部被覆盖。拉丁/数字词与 1–3 字 CJK token 要求精确子串；≥4 字 CJK token 在精确子串不成立时允许 CJK 二元 n-gram 覆盖（`summaryFuzzyMinCoverage=0.40`、至少 `summaryFuzzyMinMatchedBigrams=2` 个不同二元组，且命中需同时落在查询前半/后半并锚定首或尾二元组，抑制“只共享常见后缀/中间片段”的误召回，如 `客服常见问题` 不因 `常见问题` 命中财务报销指南）；>128 rune 的超长 token 只允许精确匹配以约束最坏开销。
   - 分档：全部 token 精确覆盖 = tier 1（沿用既有摘要关键词档位）；出现 n-gram 覆盖 = tier 0（通道内排在精确档之后，不参与最终 `exactTier` 并列，不改变精确命中并列语义；命中仍计入 `keyword` 词法信号，`matched_by` 仍为 `keyword`）。
   - 打分：BM25 词频饱和 + 通道语料内 IDF；`k1=1.2`，**长度归一化 `b=0`**（不做文档长度惩罚），使相同词频的精确命中保持既有 `updated_at` 并列顺序，避免改变 RRF 精确档位兼容性与现有回归预期；重复词频/更稀有词获得更高分。查询词项为 CJK 去重二元组（单字取单字）+ 拉丁/数字整词，按排序后的词项顺序累加，保证浮点结果可复现。
   - 通道排序统一为：档位降序 → 分数降序 → `updated_at` 降序 → `project_id`/`path`/`name` 确定性升序；文件文档按 `project_id` 排序后构造，避免 map 顺序影响。
4. **不变项**：8 通道权重、RRF 公式、`rrf_k`/`candidate_k`/floors/组权重与默认值、模式语义、可见性/过滤/分页/无 q 排序、项目级命中与空 `matched_files`、`access_summary`、`matched_by`/审计、响应字段均未变；未引入新依赖服务、LLM、查询改写或 embedding 模型。

### 关键常量与预期（供 09 标定）

| 常量 | 值 | 说明/预期 |
| --- | --- | --- |
| `summaryFuzzyMinRunes` | 4 | 1–3 字 CJK token 只做精确匹配，避免短词模糊泛化 |
| `summaryFuzzyMaxRunes` | 128 | 超长 token 仅精确匹配，约束模糊匹配开销 |
| `summaryFuzzyMinMatchedBigrams` | 2 | 至少 2 个不同二元组命中 |
| `summaryFuzzyMinCoverage` | 0.40 | 去重二元组覆盖率下限；配合首尾锚定与前后半覆盖抑制误召回 |
| `bm25K1` | 1.2 | BM25 词频饱和参数 |
| BM25 长度归一化 | `b=0` | 保持精确命中按 `updated_at` 并列；若 09 评估后要启用长度惩罚，需同步复核 `search_modes_test.go` 中关键词并列顺序预期 |
| 标签反向包含上限 | 无分隔符且 ≤8 rune、标签 ≥2 rune | 与旧行为边界一致；多 token/含标点/长查询不做反向 |

- 预期收益：中文空格/标点割裂、无空格路径/身份查询、多 token 名称/标签/路径、自然语言长查询的摘要词法覆盖；预期风险：40% 覆盖率下可能对共享 `数据/规范/项目/流程` 等常见二元组的查询增加弱命中，但已通过锚定/前后半/最短长度限制；负例与反例是否恶化由 09 在 challenge/holdout 判定。**未根据 holdout 结果调参**。
- 默认参数未改（`rrf_k=5`、`candidate_k=100`、floors 0.50/0.58、组权重 1.0 保持），候选改进在现有通道/权重下生效；由 09 决定保留、回退或调整默认值/常量。

### 测试与验证

- `go test ./src/core/search/... -count=1`：**通过**。`src/core/search/lexical_test.go` 覆盖：全半角/大小写/空白/标点归一化与统一 token 切分；名称多 token 全包含与反向边界；标签反向包含 8/9 rune 边界、标点/多 token 未覆盖项、短混合关键词；路径多 token 与 `收入周报`/`编码 规范` 等；纯标点查询；摘要关键词精确/模糊覆盖、首尾锚定与负例抑制、重复二元组位置覆盖、超长 token、BM25 词频/IDF/确定性及 `b=0` 并列行为。
- `tests/center/search_hybrid_lexical_test.go` 覆盖 HTTP 集成：`招聘 面试`/`招聘、面试`、`招聘 财务` 不命中、`编码 规范`/`规范 编码`、`收入周报`、`收入 回款`、`ＦＡＱ`/`faq`、`本周回款情况`（fuzzy 文件命中 + `matched_by=keyword`）、`差旅报销标准`、`客服常见问题` 不被财务报销指南后缀误召回、无关/中文长查询/中英混合负例、空/空白/纯标点查询、`access_status` 仍按 `matched_files`、隐藏项目不泄露、标签反向短/长边界、BM25 词频项目/文件排序与 5 次重复请求稳定顺序、keyword 不调用 embedding。
- `PG_PORT=55433 bash tests/center/run.sh -count=1 ./...`：**通过**（`tests/center` 56.9s；`./src/...` 全部包通过）。原有搜索测试（`search_test.go`/`search_modes_test.go`/`search_recall_test.go`/`search_validation_test.go`）无回归；`gofmt -l src tests`、`go vet ./src/core/search/...` 无输出。
- 开发反馈（独立临时部署，条件允许时执行；不替代 09 最终判定）：
  - 部署：`bash scripts/demo.sh deploy --dir tmp/eval --project-name feedstock-eval-08 --center-port 8743 --connector-ports 9743,9744 --ref t08-hybrid-retrieval`，部署版本 `bc16f3f`；12 项目/29 文件，seed 自检 26 项通过。评测仅通过 live `/search`（`--no-sweep`，`candidate_k=100&page_size=100`，系统默认参数）。
  - 查询集：demo 用仓库内 `queries-demo.json`；challenge/holdout 在合并前从任务 07 分支只读导出到临时目录（`queries-challenge.json` 58+10、`queries-holdout.json` 39+10），仅作开发反馈，未改查询集、未按其调参、未写回；challenge 用于观察候选效果，holdout 仅观察。
  - 结果（候选 `bc16f3f` vs 任务 07 记录的 `main@d85673f` 基线）：

| 查询集 / 模式 | R@1 | R@3 | R@5 / strict@5 | MRR | nDCG@10 | 反例命中（总返回） | 平均返回 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| demo / semantic | 98.2% | 100% | 100% / 100% | 0.9881 | 0.9876 | 1/4（1） | 4.1786 |
| demo / hybrid | 98.2% | 100% | 100% / 100% | 0.9911 | 0.9891 | 1/4（1） | 4.1786 |
| challenge / semantic | 72.4% | 96.6% | 100% / 100% | 0.8411 | 0.8769 | 8/10（36） | 4.2586 |
| challenge / hybrid | **74.1%** | **98.3%** | 100% / 100% | **0.8540** | **0.8843** | 8/10（36） | 4.2586 |
| holdout / semantic | 89.7% | 94.9% | 100% / 100% | 0.9274 | 0.9452 | 7/10（19） | 3.6923 |
| holdout / hybrid | 89.7% | 94.9% | 100% / 100% | 0.9274 | 0.9452 | 7/10（19） | 3.6923 |

  - 对照结论：demo 与 holdout 各项与基线持平；challenge 在 semantic 持平，在 hybrid 上 R@1 +1.7pp、R@3 +1.7pp（`c-par-10 上线前检查和回滚预案` 研发知识库 rank4→3）、MRR +0.010、nDCG@10 +0.0051（`c-tag-08 需求评审流程` 研发知识库 rank2→1），反例命中数/总返回与基线一致（8/10，36 条）；未观察到反例恶化。demo 反例仍为 `员工食堂菜单` → 运营周会 1/4，与基线一致。候选返回数基本不变（demo/challenge 平均返回 4.18/4.26）。
  - 清理：已 `demo.sh down --volumes --purge`，删除临时目录/报告与 `feedstock-eval-08-*` 镜像；复核无 `feedstock-eval-08` 容器/卷/网络残留；未触碰人工验收环境 `feedstock-demo` 与开发栈 `feedstock`。
  - 说明：以上为小规模合成语料上的开发反馈，不构成领域验收；公开集 Ecom/NFCorpus 与最终判定由 09 执行。

### 给 09 / 10 的要点

- **09**：当前默认参数未改；请用合并后的 challenge/holdout 做对照并决定是否保留全部候选。建议重点看 hybrid 的 R@1/R@3/MRR/nDCG 与反例，以及摘要关键词版本（`keyword`/`hybrid`）与 `lexical_weight` 的交互；`semantic` 不启用摘要关键词，但会受名称/标签/路径多 token 规则影响。可标定常量：`summaryFuzzyMinCoverage`（0.40）、`summaryFuzzyMinRunes`（4）、`summaryFuzzyMinMatchedBigrams`（2）、`summaryFuzzyMaxRunes`（128）、`bm25K1`（1.2）与 `b`（当前 0）；如启用文档长度归一化或提高覆盖率阈值，需复核关键词并列顺序/精确档位兼容与既有测试。若 09 要调整系统默认（rrf_k/权重/floors），按任务 09 范围同步配置与文档。
- **10**：需同步文档（本任务未改 `docs/`）：`docs/design/semantic-recall.md` §2.1/§3.1/§3.2/§6（统一 NFKC/空白/标点归一化与 token 切分、名称/标签/路径多 token 全包含与标签短关键词反向边界、摘要关键词 CJK 二元 n-gram 覆盖 + BM25、精确 tier=1/模糊 tier=0、纯标点精确匹配、`b=0` 取舍、移除“空白 token 子串/不做中文分词”旧描述并说明无词典分词的 n-gram 覆盖）；`docs/catalog-search.md` §5.2/§5.5/§6/§7（实现口径、字段隔离、测试与限制）；`docs/semantic-recall.md` §2.1/§2.2/§3/§5/§6（8 通道表摘要关键词行、实现说明、若 09 重跑后的基线数字与 challenge/holdout 查询集说明）。另：`src/core/model/model.go` 的 `ProjectSearchText` 注释仍写“用于 keyword/hybrid 的摘要关键词匹配”，实现已改为在 `search` 内按字段构造；10/19 可顺手更新注释或说明。`docs/design/semantic-recall.md` 中 `ProjectSearchText` 的引用同样需更新。

### 遗留与风险

- 模糊覆盖为确定性启发式（覆盖率 + 二元组最少命中 + 首尾锚定 + 前后半覆盖），仍可能在未见语料上对共享常见二元组的查询产生弱命中；当前 challenge/holdout 未观察到反例或命中数恶化，但样本为合成集，真实业务语料（L5）需重标定。
- BM25 为 `b=0` 的等价实现（词频饱和 + IDF），未使用文档长度归一化；这是为保持既有精确命中 `updated_at` 并列与 RRF 精确档位兼容的刻意取舍，若 09 认为需要长度惩罚，应作为独立候选并重跑回归。
- 摘要模糊命中在 `exactTier` 中为 0（不抬升层次），`matched_by` 仍为 `keyword`；API 不返回通道/分数明细，无法在响应中区分精确与模糊命中（保持既有契约）。
- 词法/BM25 仍在 Go 内按可见项目/文件实时计算，复杂度随查询词项与可见语料线性增长；已用最短长度/超长 token 上限约束最坏情况，未做 SQL/pgvector 下推或缓存（沿用既有取舍）。
- `go.mod` 的 `golang.org/x/text` 由 indirect 提升为 direct（原版本已在依赖图中，无新增模块/下载）；若与集成分支的 `go.mod` 有并发改动，合并时需保留该直接依赖并运行 `go mod tidy` 复核。
- 合并 `integration/post-acceptance-capabilities` 后需按最终合并结果复跑检索相关测试与全量 `tests/center`（本 issue 已在合并前记录上述结果；最终 HEAD 以合并后为准）。
