Status: done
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

## Comments

### 分支、提交与改动范围

- **分支**：`t10-retrieval-docs`（基于 `integration/post-acceptance-capabilities` 的 `5f07bd1`，已含任务 05 规范收敛、07 查询集、08 优化实现、09 评测结论）。
- **提交**：`a822de5`（`docs(retrieval): 同步混合检索设计、评测文档与 ADR`）；本 issue 记录随后提交。按流程在提交后合并 `integration/post-acceptance-capabilities`，合并记录以本分支 `git log` 为准。
- **改动文档**：
  - `docs/design/semantic-recall.md`：按最终实现与任务 09 结论重写通道命中条件/权重、归一化与 token 切分、名称/标签/路径多 token 与反向包含边界、摘要关键词字段隔离 + CJK 二元 n-gram 覆盖 + BM25（`k1=1.2`、`b=0`，tier 1/0）、稳定排序与 `exactTier`、默认值、生命周期与限制；第 2.2 节保留指向 `docs/data-governance.md` 的简短指针；删除“空白 token 子串/不做中文分词/ProjectSearchText”等过时口径与旧试验表。
  - `docs/semantic-recall.md`：三套查询集（demo 56+4、challenge 58+10、holdout 39+10）的来源与使用纪律、基线→当前对照（semantic/hybrid、strict/MRR/nDCG/反例/bootstrap）、`keyword` 消融、反例与已知排序/未命中、冻结门禁命令与阈值、23 变体参数扫描与保持默认依据、Ecom 复跑及离线边界、L5 未完成声明。
  - `docs/catalog-search.md`：实现口径同步（`lexical.go`/`summary_keyword.go`、字段隔离、BM25、排序/精确层次、默认参数、查询参数与响应字段不变）；测试清单补充词法/混合测试；清理过时的 `ProjectSearchText`/空白 token 口径。
  - `docs/adr/0009-descriptor-multivector-rrf-recall.md`：补充与 ADR-0012 的关联，并将“不做中文分词”明确为“不做词典/统计中文分词”。
  - 新增 `docs/adr/0012-hybrid-retrieval-quality.md`：记录最终词法/融合决策、取舍、未采用方向与 L5 边界；未修改 ADR 索引。
  - `src/core/model/model.go`：仅更新 `ProjectSearchText` 的过时注释（说明摘要关键词通道按字段隔离、不直接调用该函数）；不改变行为或导出签名。
- **未改**：`docs/current.md`、`docs/README.md`、`docs/design/README.md`、`AGENTS.md`、检索实现/默认值/配置/契约/响应字段、人工验收环境与开发栈数据。

### 关键最终口径与数据来源

- **通道与默认值**：8 通道权重保持 2.5/2.0/1.5/0.5/1.5/1.2/1.0/0.8；`rrf_k=5`、`candidate_k=100`、`semantic_min_score=0.50`、`metadata_min_score=0.58`、三组权重 1.0；已核对 `src/core/app/config.go`、`docker/compose.yaml`、`scripts/dev-up.sh` 三处一致。模式、无 q 排序、项目级命中、`matched_files` 可空、`matched_by`、审计边界不变。
- **词法**：NFKC → 小写 → 空白折叠；空白/标点/连字符作为分隔符；CJK 连续片段与拉丁/数字/下划线切分；CJK token 在 compact 文本匹配、拉丁/数字/下划线 token 在归一化文本匹配；名称/标签/路径多 token 覆盖，名称与路径不做反向包含，标签反向包含仅限无空白/标点且 ≤8 rune 的查询、标签 ≥2 rune；纯标点查询仅全等匹配。
- **摘要关键词**：项目侧名称+各标签+摘要、文件侧文件摘要，字段分别归一化并以换行/NUL 隔离；拉丁/数字与 1–3 字 CJK 要求精确；≥4 且 ≤128 rune 的 CJK 允许二元 n-gram 覆盖（≥2 个不同二元组、去重覆盖率 ≥0.40、覆盖前半/后半、首或尾锚定）；>128 rune 仅精确；精确 tier 1/模糊 tier 0（模糊不抬升 `exactTier`，`matched_by` 仍为 `keyword`）；BM25 `k1=1.2`、`b=0`，IDF 取当前请求中通过可见性与项目级精确过滤的项目或这些项目的可见文件。词法/BM25 查询时实时计算，不落库、不触发重嵌入。
- **评测与门禁来源**：查询集与构造来源取自任务 07 与 `tests/semantic-recall/` 实际文件（脚本核对 demo 56+4、challenge 58+10、holdout 39+10，文件级标注 12/11/7）；基线/对照/CI/`keyword` 消融/参数扫描与“保持默认”结论取自任务 09 Comments（holdout 未参与扫描）；冻结门禁 demo `1.0/2`、challenge `1.0/8`、holdout `1.0/7` + `--bootstrap 1000`；公开集 Ecom 基线 0.668/0.767/0.916/0.5819，保留离线脚本边界。文档中的“基线→当前”为评测对照口径，不代表检索行为/默认值在本任务发生变更。
- **数据治理**：`docs/design/semantic-recall.md` 第 2.2 节保持指向 `docs/data-governance.md`；对照该文第 10.2 节引用的 `--queries`/`--no-sweep`/`--bootstrap`/`--json-out` 与默认参数名核对无变化，未改该文。
- **边界声明**：仅中文语义；不默认 LLM 重排/查询改写/新模型/词典分词；Ecom 离线脚本不经过中心新词法、仅有标题且无元数据；L5 未完成，不把合成集或公开集结论写成领域验收通过。

### 验证结果

- `bash scripts/check-docs.sh`：通过（68 个 Markdown、438 条相对链接；README 61/120 行、AGENTS 76/180 行）。
- `git diff --check`：通过。
- `go test ./src/core/search/... -count=1`：通过；`go test ./src/core/model/... -count=1`、`gofmt -l src/core/model/model.go`、`go vet ./src/core/model/...`：通过/无输出。
- 人工对照：脚本核对文档常量与 `channelSpecs`/`config.go`/`compose.yaml`/`dev-up.sh`、模糊常量、三套查询集计数与文件标注；检索目标文档不含 `ProjectSearchText`、`空白 token`、`不做中文分词`、`2026-12-16` 等过时口径；新增/修改的相对链接全部通过门禁。
- 未运行 e2e/全量评测（本任务不改检索行为/默认值）；未触碰开发栈、人工验收环境或 `tmp/acceptance`。

### 遗留 / 风险

- 共享索引按约定未改，需任务 19 接入：`docs/design/README.md` 第 4 节第 2 条仍写“空白 token 子串匹配（摘要关键词）…不做中文分词”（旧口径）；`docs/README.md` ADR 索引仍为“0001–0009”，未列 0010–0012；`docs/design/README.md` 语义召回基线表尚未引用 ADR-0012。
- `tests/semantic-recall/README.md` 不在本任务写入范围、未修改；其仍含任务 07/09 过程引用与 issue 链接，任务 19 可在最终收口时统一为当前状态口径。
- `model.ProjectSearchText` 未删除（无调用方，保留导出函数以免扩大变更面），仅更新注释；如后续决定移除，需按代码变更流程单独评估。
- Ecom 离线边界、摘要模糊启发式与 BM25 `b=0` 的已知风险保留；后续若调整默认参数或词法常量，须按 `docs/semantic-recall.md` 5.4 重跑三集（holdout 仅单次最终判定）。
- 本任务未重新运行 live 评测：基线/对照/门禁数值来自任务 09 在独立临时部署上的复跑结论；如需最终集成复验，由任务 19 按 `tests/semantic-recall/README.md` 第 5 节在独立部署重跑。
