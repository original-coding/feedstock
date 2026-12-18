Status: done
Type: task
Area: agent-access
Blocked by: 01, 05
Write scope: `.agents/skills/**`, `scripts/package-skills.sh`

# 06 Agent SKILL 资源包与打包

## 背景

除 MCP 外，需要可复用、可分发的 agent 技能资源：一个指导数据治理/接入，一个指导检索/申请/下载。技能必须能被 agent 自主触发，内容可维护，并能打成独立包分发。

## 范围

- 在 `.agents/skills/feedstock-data-governance/` 创建 model-invoked skill：
  - `SKILL.md` 带规范 frontmatter（`name`、`description`；description 写清“准备/更新项目描述符、接入数据、检查治理质量”等触发分支）；
  - 工作流：盘点和选择文件 → 写项目/文件描述符 → 敏感信息与密级检查 → 生成/校验接入请求（含 hash）→ **确认连接器/PAT 属于项目数据所属账户** → 用连接器 setup/ingest 提交 → 用检索结果验证 → 处理失败/更新；不得用共享服务账号代替数据所有者完成首次接入；
  - 引用任务 05 的规范作为单一事实源；不为每个细节在 skill 中重复长文；
  - 提供必要的 assets（如 `ingest-request` 示例）和可通过终端执行的检查/辅助脚本；脚本须跨平台、写明前置条件，不能依赖真实凭据。
- 在 `.agents/skills/feedstock-retrieval/` 创建 model-invoked skill：
  - 工作流：先通过 MCP 检索 → 看项目详情/访问状态 → 需要时申请授权（view/fetch_raw）→ 有权限后下载并校验 hash → 报告来源/时效/访问限制；
  - 引用任务 01 的 MCP 工具契约；不复制工具 schema 全文，必要时给示例；
  - 明确失败/待审批/连接器离线的处理，不绕过服务端权限。
- 新增 `scripts/package-skills.sh`：把 skill 目录打成可分发压缩包（zip/tar.gz），把任务 05 的治理规范复制进数据治理包（若包需要自包含），输出到 `tmp/skill-packages/`，校验包结构与无 secret、无环境专属路径。
- 不修改 `docs/README.md`/`README.md`/`AGENTS.md` 等共享索引；任务 19 接入。

## 验收

- 两个 skill 都有有效 frontmatter、清晰的触发描述、步骤完成条件和按需披露的 references/scripts/assets；agent 不需要读整份仓库就能按步骤执行。
- 数据治理 skill 与任务 05 的规范一致；检索 skill 与任务 01 的工具名/参数一致。
- 包可重复构建，解压后结构完整；示例和脚本不包含真实凭据、原文或本机绝对路径。
- 至少用静态检查/加载检查证明 frontmatter 可被 skill 发现；如有辅助脚本，至少有一个固定输入用例验证其输出符合 `spec/schemas/ingest-request.json` 的形状（不要求实际调用中心）。

## 验证

- 运行 `bash scripts/package-skills.sh`；检查两个压缩包内容；对 skill 的 `SKILL.md` 做 frontmatter/相对链接检查。若运行环境有 agent skill 加载器，完成一次加载冒烟，并记录结果。

## Comments

- 分支：`t06-skills`
- 提交：实现提交 `c566320`（`feat(skills): 新增数据治理与检索 skill 及打包校验`）；交付记录为本文件所在提交。
- 两个 skill 结构：
  - `.agents/skills/feedstock-data-governance/`：`SKILL.md`（116 行；frontmatter `name`/`description` 覆盖盘点选文件、项目/文件描述符、密级与敏感信息、接入请求生成/校验、账户与连接器归属、`setup`/`ingest` 提交、检索验证、失败处理与复核等触发分支）；`references/commit-checklist.md`（提交前逐项检查与命令）；`scripts/check_ingest_request.py`（Python 3 标准库，只读离线，校验字段/长度/路径/标签/密级/hash/本地文件一致性与疑似凭据）；`assets/ingest-request.example.json`、`assets/example-src/面试/{题库,评估表}.md`（合成示例，hash 对应）与 `assets/README.md`；`tests/run-tests.py`（固定用例，不打包）。
  - `.agents/skills/feedstock-retrieval/`：`SKILL.md`（97 行；触发分支含检索、详情/访问状态、申请授权、下载与 hash 校验、来源/时效/访问限制报告）；`references/tool-reference.md`（四个工具关键参数、默认值、结果字段、错误与调用示例）；`references/access-and-errors.md`（访问状态、申请/授权状态、失败与重试矩阵、独立校验命令）；`assets/report-template.md`、`assets/example-session.md`（合成走查）。
- 打包与校验：
  - `bash scripts/package-skills.sh` 输出到 `tmp/skill-packages/`（不入库）：`feedstock-data-governance.zip`（9 文件、50603 字节、sha256 `3c3e5495390fa9b4d97dda5d537251369a3f5572544c7bc89e0ff3e15b511fa6`）与 `feedstock-retrieval.zip`（21 文件、51384 字节、sha256 `b08d0febf8914c34bb3303ded22083460d41477ab7aec633eb3e17c272d19d58`）；连续两次构建 sha256 相同。解压目录为 `tmp/skill-packages/unpacked/<skill>/<skill>`。
  - 本环境没有 `zip` 命令，默认走 Python zipfile；`bash scripts/package-skills.sh --format tar.gz` 回退也已实跑并通过（治理 9 文件 43148 字节、检索 21 文件 38524 字节）。包结构、frontmatter（name/description、触发词、model-invoked、SKILL.md 行数预算）、包内相对链接（治理 11 条、检索 17 条）、凭据形态与本机绝对路径扫描全部通过；失败非零退出。
  - 数据治理包在打包时复制 `docs/data-governance.md` → `references/data-governance.md` 与 `spec/schemas/ingest-request.json` → `references/ingest-request.schema.json`，并改写跨文档链接（包内副本链接改为相对路径，仓库其他文档改为“仓库路径 `docs/...`”文字）；包内 `SKILL.md`、检查清单与规范副本链接均可解析，仓库不维护重复副本。
  - 检索包在打包时复制 `spec/mcp/README.md`、`spec/mcp/errors.json` 与 `spec/mcp/examples/` 作为参考，**不复制** `tools.json`、`server.json`、`schemas/tool-error.json`（保持“不复制完整 schema”）；包内链接同样改写并可解析。
  - 加载冒烟：用本机 DSH `skill-filesystem` provider 扫描 worktree 与解压后的两个包；两个 skill 均成功加载正文、`modelInvocable=true`、无 warning（worktree 中来源为 `project-agents`，解压包中来源为 `custom`）。
  - `bash scripts/check-docs.sh`：OK（75 个 Markdown、448 条相对链接；README 61/120、AGENTS 76/180 行）。未修改 `README.md`、`AGENTS.md`、`docs/README.md` 与 `docs/data-governance.md`。
- 辅助脚本固定用例：在 `.agents/skills/feedstock-data-governance` 执行 `python3 tests/run-tests.py --schema ../../../spec/schemas/ingest-request.json`，26/26 通过：示例请求通过内置 2020-12 子集校验器与 `jsonschema` 交叉校验；脚本对示例退出 0 并输出 `[OK] ... 2 个文件`；覆盖 16 类无效输入（顶层/文件未知字段、版本、空 files、重复/绝对/含 `..` 路径、L3、hash 不符、源文件缺失、描述符疑似凭据、项目名 `/` 与 `..`、标签超限、hash 格式、空摘要）；覆盖无参数退出 2 与 `--help`；省略 classification 时输出默认/沿用提示。解压后的治理包内脚本对示例再次返回 0。
- 给 19 的接入/链接要点：
  - 在 `docs/README.md` 增加两个 skill 的入口；在 `AGENTS.md` 导航中增加 Agent SKILL 指针（保持 README/AGENTS 入口预算）。
  - 任务 15 的 `docs/connector-setup.md` 与任务 04 的 `docs/mcp.md` 合入后，可在数据治理 skill/检查清单补充 `setup` 交互与 PAT 文件选项的文档链接，在检索 skill 补充 MCP 接入/CA 信任文档链接；当前按“以安装包内说明与 `setup --help`/`ingest --help` 为准”处理，未链接不存在的文件。
  - 可把 `bash scripts/package-skills.sh` 纳入发布/检查清单；当前仅依赖 bash、Python 3 标准库（可选系统 zip），不联网、毫秒级，不会增加门禁环境依赖。
  - `spec/mcp` 工具/错误表或 `docs/data-governance.md` 变更后重新运行打包脚本，包内副本与校验会同步更新；若新增工具或错误码，同步更新两个 skill 的 references 与 `content_checks`。
- 遗留/风险：
  - 系统 `zip` 命令分支（`zip -qr -X`）因本环境缺少 `zip` 未实跑；默认 Python zipfile 与 `--format tar.gz` 两条路径均已实跑并通过解压校验。
  - `setup` 由任务 15 交付、MCP 服务与实栈调用由任务 02/03 交付；本任务只做静态契约对齐与技能/打包校验，未在真实中心或连接器上执行 `setup`/MCP 调用。
  - 规范与契约副本中指向仓库其他文档的链接在包内改为“仓库路径 `...`”文字，不可点击；完整仓库文档仍以源码库为准。包内 schema/规范副本只在打包时生成，仓库不重复维护。
  - `check_ingest_request.py` 是提交前自检，不替代连接器/中心校验：不检查项目历史密级、归属权限、连接器在线与 discoverability。
