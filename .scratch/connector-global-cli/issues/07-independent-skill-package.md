Status: ready-for-agent
Type: task
Area: agent-access
Blocked by: none
Write scope: `.agents/skills/**`、`scripts/package-skills.sh`、`tests/connector/test-skill-package.sh`

# 07 SKILL 包独立改造

## 背景

规划 `.scratch/connector-global-cli/spec.md` 将 SKILL 独立发布：不再提供 `feedstock-retrieval`；数据治理 SKILL 只通过 PATH 中的全局 CLI `feedstock-connector` 完成接入，不接触安装目录、配置或 PAT 路径；`scripts/package-skills.sh` 只生成 `tmp/skill-packages/feedstock-data-governance.zip`，且包内无检索技能、无安装路径、无凭据。

先读 `.scratch/connector-global-cli/spec.md` 第 2、5、6（T07）节，以及 `tmp/notes/connector-global-cli/03-windows-skills-tests.md`（若存在）。

## 交付

### 1. 删除检索 SKILL

- 删除 `.agents/skills/feedstock-retrieval/` 整个目录；确认仓库不再有该技能的源码/资源/测试。
- 不在其他 skill 中引用检索 skill 的交付或安装方式；检索上下文由 MCP 提供（MCP 文档/代码不在本任务范围，由 T08 更新文档）。

### 2. 数据治理 SKILL 改为 CLI-only

- 更新 `.agents/skills/feedstock-data-governance/SKILL.md` 与 `references/`、`assets/`、`scripts/`（保留 `scripts/check_ingest_request.py` 和现有数据治理 references/assets）：
  - 删除“通过技能真实路径/安装目录/`connector.sh`/`connector.json`/PAT 路径定位连接器或读取秘密”的全部说明；技能文档中不得出现安装目录、`connector.sh`、`connector.json`、PAT 路径（含 `secrets/pat.txt` 等）。
  - 工作流只使用：
    ```bash
    feedstock-connector status --json
    feedstock-connector start
    feedstock-connector ingest --request <ingest-request.json>
    ```
  - 流程：
    1. 先确认 `feedstock-connector` 存在于 PATH（`command -v feedstock-connector` / `where`），不存在则明确停止，提示用户先安装连接器（连接器安装包/安装器）并完成 setup；不自行安装连接器或生成配置。
    2. `feedstock-connector status --json`（或 `status`）判断实例状态；解析 JSON 字段说明，检查是否已完成 setup（如 config/status 错误或实例无效时如何识别）。
    3. 未运行则 `feedstock-connector start`，然后轮询/等待 `status` 可用（给出有限等待与失败提示）。
    4. 执行 `feedstock-connector ingest --request <file>`。
    5. 失败时按 CLI 给出的错误和下一步命令处理，不绕过 CLI、不直接运行连接器内部命令、不自行写配置/请求秘密。
  - 实例未完成 setup 或 CLI 报配置/实例错误时停止，并要求用户先安装连接器、完成 setup。
  - 保留数据治理规范引用与现有 `scripts/check_ingest_request.py` 用法/说明；更新 `SKILL.md` 行数预算（`package-skills.sh` 校验 <= 260 行）与触发词（description 仍包含数据治理/接入触发分支）。
- 更新 `.agents/skills/feedstock-data-governance/tests/run-tests.py`（或对应测试）以匹配 CLI-only 流程、无路径/秘密内容；保留并更新辅助脚本测试。
- 包内不包含凭据、PAT、安装路径、连接器程序/配置；`docs/data-governance.md` 等引用资源随包复制时也不得带安装路径或秘密（若复制内容含旧 skills/安装目录说明，请在 Comments 提醒 T08 修改源文档；必要时本任务只改 SKILL 内引用版本路径）。

### 3. `scripts/package-skills.sh`

- 只包含 `feedstock-data-governance` 一个 SKILL 规格；删除 `feedstock-retrieval` 的规格、校验、固定用例、产物、帮助/日志/摘要与测试输出。
- 仅生成 `tmp/skill-packages/feedstock-data-governance.zip`（保留 `--format`、`--ref`、`--out-dir` 等现有选项与输出约定；若 `--format` 仍支持 tar.gz 亦只针对治理 skill，按现有设计处理）。
- 校验规则调整：
  - 保留 frontmatter/行数/触发词/资源链接/秘密扫描等现有校验；新增/强化“包内不得包含检索技能、安装路径、凭据/PAT、连接器运行时/配置/秘密”的检查。
  - 删除针对 retrieval 的固定用例；保留治理 skill 的固定用例并更新为 CLI-only 语义。
  - 保持使用 Python `zipfile` 打包以避免中文文件名/本机 zip 差异等现有行为。
- 帮助/输出明确只产出数据治理 SKILL 包；不依赖 `feedstock-retrieval` 目录。

### 4. 测试

- 新增 `tests/connector/test-skill-package.sh`（或等价的轻量校验脚本，可被 T08 集成）：
  - 运行 `bash scripts/package-skills.sh --out-dir <临时目录>`，断言只生成 `feedstock-data-governance.zip`，不含 `feedstock-retrieval`；
  - 解压检查包内容不含 `skills/` 之外不应有的连接器文件/凭据/安装路径模式（如 `connector.sh`、`connector.json`、`secrets/pat.txt`、`~/.local/share/feedstock-connector`、`PAT=`/`fsc_` 等）与检索技能；
  - 运行 SKILL 内测试/固定用例；检查 SKILL.md 中无被禁止路径与旧命令。
- 不编辑 `docs/*`（除 `.agents/skills` 内文档）、`tests/deploy/*`；T08 会更新全局文档与验收描述。

## 验收

- `.agents/skills/feedstock-retrieval/` 已删除；仓库相关脚本/测试不再引用它。
- 数据治理 SKILL 只通过 `feedstock-connector` 全局 CLI 工作；CLI 缺失或实例未 setup 时明确停止并提示先安装/完成 setup；SKILL 文档不出现安装目录/`connector.sh`/`connector.json`/PAT 路径。
- `bash scripts/package-skills.sh` 只生成 `feedstock-data-governance.zip`，包内无检索技能、无安装路径、无凭据、无连接器内容；校验通过。
- 现有数据治理 references/assets 与 `scripts/check_ingest_request.py` 保留可用。

## 验证

- `bash scripts/package-skills.sh`（并检查 `tmp/skill-packages/` 仅一个 zip）
- `bash tests/connector/test-skill-package.sh`
- Python 校验/内嵌测试（由 `package-skills.sh` 运行）
- 在 `Comments` 记录包清单/大小、校验结论、测试结果、给 T08 的文档更新要点（README/AGENTS/docs/验收记录移除检索 SKILL、更新数据治理 SKILL 使用与独立打包说明）。

## Comments
