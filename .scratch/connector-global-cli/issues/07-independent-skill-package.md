Status: done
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

### 交付（分支 `t07-skill-package`）

- 实现提交：`20654e2`（`feat(skills): 独立交付数据治理 SKILL 并改为 CLI-only`）；合并提交：`81456b3`（`git merge --no-edit integration/connector-global-cli`，含 T06 `d8c2990`，无冲突）。
- 删除：`.agents/skills/feedstock-retrieval/` 全部 5 个文件。
- 数据治理 SKILL 改为 CLI-only：
  - `SKILL.md`（127 行，description 258 字符）：删除“技能位置与配置（跟随连接器安装目录）”整节及 `connector.sh`/`connector.json`/`pat.txt`/`readlink`/`CONNECTOR_HOME`/`FEEDSTOCK_PAT`/`serve --config` 等说明；新增“运行环境与连接器（CLI-only）”；第 6 步只使用 `feedstock-connector status --json`、`feedstock-connector start`、`feedstock-connector ingest --request <file>`，先用 `command -v feedstock-connector`/`Get-Command` 确认 PATH；CLI 缺失、实例未完成 `setup`、`status` 报错或有限等待后仍不就绪时停止并提示用户先安装连接器、完成 `setup`。不自行安装连接器、不生成配置、不读取/索要 PAT；`status --json` 只读 `install_kind`/`process_state`/`online` 等状态字段，不记录/展示路径类字段。
  - 明确真实接入使用连接器主机上的绝对 `local_disk_path`（容器安装形态按宿主绝对路径只读挂载，相对路径可能被拒绝）；`assets/README.md`、`docs/data-governance.md` 同步。
  - `references/commit-checklist.md`：A/F/H 节改为 CLI-only 与停止/升级提示；去除 `connector.json`/`connector.sh`/`--config`/`PAT=`/`FEEDSTOCK_PAT`；B/E/F 强调绝对 `local_disk_path`。
  - `scripts/check_ingest_request.py`：保留校验逻辑与示例行为，仅更新帮助/文档字符串中的绝对路径与容器挂载说明。
  - `tests/run-tests.py`：固定用例 26 → 38，新增 CLI-only 文档必需内容、禁用路径/连接器/秘密、skills 目录唯一性检查；原辅助脚本固定用例保留。
- `scripts/package-skills.sh`：
  - 只保留 `feedstock-data-governance` 规格/校验/输出；删除检索 spec、`check_retrieval_content`、`spec/mcp` 快照导出、检索固定用例；`--format`/`--ref`/`--out-dir` 保留。
  - 输出目录清理旧的 `feedstock-*.zip`/`feedstock-*.tar.gz`、`.stage`、`unpacked`；成功后只保留本次归档（不再残留 `unpacked/`）。
  - 新增校验：包内文件必须等于治理清单（9 个，拒绝任何额外文件）；禁止路径/内容（旧技能安装布局 `skills/feedstock`、`connector.sh|cmd|ps1|json|env`、`install.env`、`install-info.txt`、`pat.txt`、`data/secrets`、`readlink`/`SKILL_REAL`/`CONNECTOR_HOME`/`CONNECTOR_CONFIG`/`PAT_FILE`、`.local/share/feedstock-connector`、`LOCALAPPDATA...feedstock-connector`、`安装目录`、`feedstock-connector serve`、`--config`、`PAT=`/`--pat`、`connector-control`/`WindowsApps`/`server.js`/`cli.js`/`node.exe`、未知 `feedstock-*` 技能/资源名等）；保留 secret/host path 扫描、frontmatter/行数/链接/schema/示例校验。
  - 修复包内技能自身相对链接被改写为仓库路径（`.agents/skills/...`）的问题：将技能源目录前缀映射到包根，包内 18 条相对链接均保持包内相对路径并可解析。
- `docs/data-governance.md`（本任务唯一允许编辑的 `docs/` 文件；最小改动，供 T08 润色）：
  - §1.2 SKILL 链接改为“数据治理 SKILL（`SKILL.md`）”；§7.1 凭据保密去 `connector.json`/`--pat`；§7.2 setup 流程去 `connector.json`/PAT 路径，启动改为 `feedstock-connector start` + `status --json`；§7.3 改为“已有连接器 + `feedstock-connector ingest --request`”，去 `--config`/`connector.json`/`export FEEDSTOCK_PAT`/stdin 方式，补绝对 `local_disk_path` 与 CLI 缺失/未 setup 停止提示；§9.2 步骤 3/4 同步；§10.1 检索 curl 块去掉 `FEEDSTOCK_PAT=` 赋值（改为注释说明由环境变量提供）；§11.1/§11.2/§13.1/§13.2/附录 A 同步去 `--pat`/`connector.json`/PAT 文件路径并强调绝对路径与 CLI-only。业务规则内容未改。
  - 该文档会被原样复制为包内 `references/data-governance.md`；后续 T08 修改后必须重跑 `bash scripts/package-skills.sh` 并刷新包大小/hash。
- 新增 `tests/connector/test-skill-package.sh`：打包到临时目录（预置旧检索产物验证清理）、断言输出目录仅 `feedstock-data-governance.zip`、解压校验 9 文件清单/无检索技能/无禁用路径与内容/CLI-only 内容/frontmatter/行数/schema 一致性、运行包内校验脚本与固定用例、源码检索引用清理、`--format tar.gz` 仅产出治理归档。

### 包清单/大小（合并后重跑）

- 产物：`tmp/skill-packages/feedstock-data-governance.zip`（输出目录仅此文件）；9 个文件，52,607 字节，sha256=`bf4ab3284283eb239575abb3a5ed9aa56a6f67a1664cf2793e1774779fb1c757`；`--ref HEAD` 重跑 hash 一致。
- 包清单：`SKILL.md`；`references/{data-governance.md,commit-checklist.md,ingest-request.schema.json}`；`scripts/check_ingest_request.py`；`assets/{README.md,ingest-request.example.json,example-src/面试/题库.md,example-src/面试/评估表.md}`。
- `SKILL.md`：127 行（预算 ≤260）；description 258 字符，命中触发词 `描述符/快照/接入/治理`；未引用检索技能。
- 包内无检索技能、无 `connector.sh|connector.json|install.env|pat.txt|data/secrets`、无安装目录/默认目录、无 `serve --config`/`--config`/`--pat`/`PAT=`、无真实凭据形态与本机绝对路径（9 文件扫描通过）。

### 验证结果

- `bash scripts/package-skills.sh`：退出码 0；固定用例 38/38；仅产出治理 zip；结构/链接（18 条）/秘密/连接器内容扫描通过。
- `bash tests/connector/test-skill-package.sh`：退出码 0（全部断言通过，含 `--format tar.gz`）。
- `python3 .agents/skills/feedstock-data-governance/tests/run-tests.py --schema spec/schemas/ingest-request.json`：38/38 通过。
- `bash scripts/package-skills.sh --ref HEAD --out-dir <临时目录>`：退出码 0，hash 与工作树一致；预置旧 `feedstock-retrieval.zip` 被清理。
- `bash scripts/check-docs.sh`：通过（80 个 Markdown，771 条相对链接）。
- `grep -rn 'feedstock-retrieval' .agents scripts/package-skills.sh`：无匹配。
- 负向验证：在 `SKILL.md` 加入 `connector.json`/检索技能名、在 `assets/` 放额外连接器配置、在 README 放真实 PAT 形态均被拒绝（非零退出），随后已恢复。
- 合并：`git -C "$wt" merge --no-edit integration/connector-global-cli` 无冲突；合并后重跑打包、`test-skill-package.sh`、`check-docs.sh` 均通过。

### 给 T08 的文档/测试要点

1. 移除检索 SKILL 交付描述（保留 MCP 文档）：`README.md:33`、`docs/README.md:60`、`docs/design/acceptance.md:156`、`docs/deployment.md:520,635`、`docs/acceptance-record.md:24,41` 等；`docs/connector.md:297`、`docs/connector-container.md:16,64`、`docs/design/windows-connector-tray.md:31`、`docs/windows-connector-acceptance.md:17`（skills/检索技能，与 T06 一起）。
2. `README`/`AGENTS`/`docs/current.md` 范围边界：检索 SKILL → 仅数据治理 SKILL，并补全局 CLI/独立交付说明。
3. 刷新验收记录中的 SKILL 包数字：旧“数据治理 9 文件 + 检索 21 文件、固定用例 26/26、旧大小/hash”已过期；当前为单包 9 文件、52,607 字节、sha256 `bf4ab328...`、固定用例 38/38；若 T08 再改 `docs/data-governance.md`，包内容/hash 会变化，需重跑并刷新。
4. `docs/data-governance.md` 已最小改为 CLI-only；请复核并与 T01/T02/T03 最终命令面（`status --json` 字段、`start`、`ingest --request`、PAT/config 由 CLI 读取）及容器 `local_disk_path` 绝对路径行为对齐；如需继续修改该文档，请同步保持 `scripts/package-skills.sh` 的禁止项校验通过（不出现 `connector.json`/`connector.sh`/`--config`/`serve`/`安装目录`/`PAT=`/`--pat`/检索技能名/未知 `feedstock-*` 名称）。
5. `tests/connector/README.md` 增加 `tests/connector/test-skill-package.sh` 入口与说明；可将该脚本接入 `scripts/e2e.sh`/`e2e-installers.sh` 或分项门禁（本任务未改这些文件）。
6. 包内结构/校验说明（`docs/deployment.md` 8.4、`docs/acceptance-record.md`）更新为“只生成 `tmp/skill-packages/feedstock-data-governance.zip`，清理旧产物，包内无检索技能/路径/凭据”。
7. 本任务未改 `tests/deploy/**`、`README.md`、`AGENTS.md`、`scripts/package-connector*.sh`、`src/connector/**`、`tests/connector/README.md`；`scripts/package-connector-container.sh` 已由 T06 去掉 SKILL 打包调用。
