Status: done
Type: task
Area: docs-governance
Blocked by: 01, 03
Write scope: `.agents/skills/**`（删除）、`scripts/package-skills.sh`、`tests/connector/test-skill-package.sh`、`docs/data-governance.md`、`docs/current.md`、`AGENTS.md`、`README.md`、`docs/adr/**`（新增 ADR）、`spec/versioning.md`

# 04 退役独立 SKILL 包，迁移指南与范围文档

先读 spec §2.2–§2.3、§4 与 issue 01/03 的产出。本 issue 负责删除独立 SKILL 交付与打包/测试入口、把人类规范/范围/导航/ADR 改成当前模型。完整技术文档（mcp/connector/deploy 等）与 e2e 由 06 批量更新；本 issue 先改入口、范围、治理规范与 ADR，避免后续文档/链接检查断裂。

## 1. 删除独立 SKILL

- 删除整个 `.agents/skills/feedstock-data-governance/`（SKILL.md、references、assets、scripts、tests）；删除 `.agents/skills/.gitkeep`；如 `.agents/` 空则删除。
- 删除 `scripts/package-skills.sh`、`tests/connector/test-skill-package.sh`。
- 删除/更新调用它们的地方：`scripts/e2e-installers.sh` 的测试列表、`AGENTS.md`/`README.md`/`docs/README.md`/`docs/deployment.md` 等（脚本/详细文档在 05/06 改，本 issue 至少不留入口文档死链）。
- 不保留“影子 SKILL.md”；指南源只有 `src/internal/agentguide/guide.md`（01 创建）。
- 旧 `.agents/skills` 安装残留清理逻辑保留/更新（由 03/05 处理；本 issue 只删源与打包入口）。

## 2. 迁移人工规范与校验脚本

- `docs/data-governance.md`：
  - 保留完整人类/所有者规范与业务规则（分类、密级、discoverability、审批、错误、评测、附录等）；不改成 agent 精简指南。
  - 更新所有旧 SKILL/旧 CLI/旧校验脚本/旧二进制引用：`feedstock-connector-ingest` → `feedstock-connector-agent ingest`（含 `--work-root`/MCP 工作根说明）；`feedstock-connector-download` → `feedstock-connector-agent download`；删除 SKILL 独立包/`.agents/skills` 链接；把“本规范与 agent SKILL”等表述改为人类规范 + agent 指南。
  - `check_ingest_request.py` 已删除：§9.2/附录 A 中的脚本路径/嵌入副本/用法需移除或替换为 `feedstock-connector-agent validate --request <file>` 说明；不要留下指向不存在脚本的引用。
  - 保留自身凭据/运维说明（人类/所有者可读）；可加一段说明：agent 指南由 `feedstock-connector-agent guide` / MCP `feedstock_get_ingest_guide` 提供，不复制本规范全文，且不向 agent 暴露自身凭据/配置。
  - 业务规则内容不随意改；如与 03 的 Go 预检/新命令不一致处（仅命令/字段所在流程）同步。
- `docs/current.md`：
  - 范围边界改为：连接器以两 Go 二进制交付（`feedstock-connector`、`feedstock-connector-agent`）；主 CLI 无 ingest/download；agent CLI 工作根模式；MCP 5 工具（3 检索/详情/申请 + 2 只读接入指引/工作根）；独立数据治理 SKILL 已取消；不再说“三二进制/两个 agent 工具/独立 SKILL/不做治理 MCP”；将“不做治理 MCP”改为“不提供治理写操作；MCP 仅提供只读接入指引与工作根”。
  - 旧直跑模式、卸载/清理、包内容、验收环境等当前范围同步。
- `spec/versioning.md`：移除 SKILL 独立版本/分发条目；agent CLI 与连接器应用同版本源；保留/更新 agent 工具版本说明。
- 保持 `docs/data-governance.md` 链接到新指南入口与 `docs/mcp.md` 的工具说明（文档批量更新在 06）。

## 3. 入口与导航

- `AGENTS.md`：
  - 导航“本地 MCP 契约、配置、三工具”改为五工具（3 访问 + 2 接入指引/工作根）；“数据治理”去掉独立 SKILL 包；指向 `docs/data-governance.md` + `feedstock-connector-agent guide`/MCP guide；范围边界改为两二进制/无独立 SKILL/5 工具。
  - 命令区：删除 `package-skills.sh`/`test-skill-package.sh`；构建/包测试描述更新为两二进制；保留行数预算（≤180 行，实际尽量精炼）。
  - 不保留过期三工具/三二进制/独立 SKILL 描述；不要修改与本任务无关的业务/测试约定。
- `README.md`：
  - 项目入口/仓库结构/快速开始中旧三二进制、SKILL 包、`package-skills`/`test-skill-package`、旧下载命令更新；数据治理指向新指南/agent CLI；保持 ≤120 行。
- `docs/README.md` 的索引（数据治理/连接器/MCP/ADR 条目）同步；不要动无关生态 SKILL 泛称。
- `tests/connector/README.md` 的 skill 测试行由 06 改；本 issue 如需避免死链可先改该行（或留给 06，但最终不能引用已删除脚本）。

## 4. ADR（取代旧决策记录）

- 新增 `docs/adr/0016-agent-cli-and-mcp-ingest-guide.md`（编号按当前实际下一个可用号核对），记录：
  - 两二进制（主 CLI + agent CLI）、删除旧 agent 二进制/直跑模式/主 CLI ingress/download；
  - 唯一精简 agent 指南（CLI+MCP 共用）、`docs/data-governance.md` 保留人类规范；
  - MCP 5 工具、本地 guide/root 最小包络、工作根=数据目录、容器 env 注入、缺失不返回 `/data`；
  - 自身凭据边界 vs 业务凭据治理；
  - 不再独立 SKILL、无兼容别名、升级清理旧残留；
  - 与 ADR-0014/0015（两 agent 工具/SKILL、三二进制）的关系：新 ADR 取代相应决策；旧 ADR 可保留历史并在必要时加“superseded by 0016”指向，不重写历史内容。
- 更新 `docs/design/README.md` 的 ADR 索引/决策摘要（若列出 ADR-0014/0015 的当前结论，指向 0016）；其他旧 ADR 仅加 superseded 注记（如适用）。

## 5. 不做 / 注意

- 不修改 `src/**`、`scripts` 打包/安装器（除删除 package-skills 相关；05 处理其余）、`spec/mcp`（01 完成）、`tests/deploy/**`、完整 `docs/mcp.md`/`docs/connector*.md`/`docs/deployment.md`（06）。
- 历史 `docs/acceptance-record.md` 不篡改，只在 08 追加本阶段验证记录；旧 `.scratch/**` 保留为历史，不批量改。
- 不要删 `docs/roadmap.md`/`docs/architecture`/`docs/scenarios` 中泛指 agent SKILL 生态的内容。
- `check-docs.sh` 在 04 完成时可能仍因 06 未改的文档引用旧脚本/旧二进制而失败；记录并交给 06，不要留下本 issue 引入的死链（尤其 `.agents/skills/` 链接）。

## 验收

- `.agents/skills/feedstock-data-governance/`、`.agents/skills/`、`scripts/package-skills.sh`、`tests/connector/test-skill-package.sh` 均删除；本 issue 范围内无残留引用。
- `docs/data-governance.md` 不再指向已删除 SKILL/脚本；新的 CLI/指南/工作根说明与 01/03 一致；完整业务规范保留。
- `docs/current.md`/`AGENTS.md`/`README.md`/`spec/versioning.md` 当前范围与两二进制/五工具/无独立 SKILL 一致；行数预算通过（若 `check-docs.sh` 被 06 未改项阻断，记录剩余项）。
- 新 ADR 存在并被引用；旧 ADR 历史不被改写。
- 无 `.agents/skills`/`package-skills`/`test-skill-package` 的新死链（06 负责清理全仓旧引用）。

## 验证

```bash
git status --short
grep -RIn "package-skills\|test-skill-package\|\.agents/skills\|feedstock-data-governance" \
  AGENTS.md README.md docs spec scripts tests src --exclude-dir=acceptance-record.md || true
bash scripts/check-docs.sh   # 如被 06 项阻断，记录剩余并继续
```

- 在 Comments 记录删除清单、仍待 06 处理的引用、文档计数/预算、ADR 编号与取代说明。

## Comments

- 实施结果：独立数据治理 SKILL 及其打包/测试入口已删除；人类治理规范、范围/入口文档、版本说明、ADR 与设计索引已迁移到两二进制/5 工具/唯一 agent 指南/无直跑模式模型。分支 `agent-cli/04-remove-skill-and-docs`，提交 `7681eb8`（`docs: 退役独立数据治理 SKILL 并收敛 agent 指南与范围文档`）。
- 删除清单：`.agents/skills/feedstock-data-governance/`（9 个文件：`SKILL.md`、`assets/**`、`references/commit-checklist.md`、`scripts/check_ingest_request.py`、`tests/run-tests.py`）、`.agents/skills/.gitkeep`（`.agents/` 目录已移除）、`scripts/package-skills.sh`、`tests/connector/test-skill-package.sh`。
- 迁移清单：
  - `docs/data-governance.md`：保留完整人类/所有者规范与全部业务规则（853→734 行）；新增 §1.2 agent 指南说明（`feedstock-connector-agent guide` / MCP `feedstock_get_ingest_guide`，源 `src/internal/agentguide/guide.md`，不复制全文、不暴露自身凭据/配置）；§7.2/§7.3 改为 `feedstock-connector-agent --work-root <work_root> validate|ingest`、工作根=数据目录与容器 `.ingest-tmp` 语义、无 `--pat`/`--config`/`--home` 覆盖；§9.2 改为 `validate` 预检（`ingest` 自动同套预检）并保留可选 jsonschema 校验；§10.1“数据接入技能”改“数据接入流程/agent 指南”；§13 走查与附录 A 改为 `validate` 说明，已整体移除旧 Python 脚本路径/嵌入副本/用法；保留人类可读的自身凭据/运维提示。
  - `docs/current.md`：§1 范围边界改为两二进制（`feedstock-connector` 运维/全局 CLI、无 `ingest`/`download`；`feedstock-connector-agent` 宿主机 `guide`/`validate`/`ingest`/`download`，仅 `--work-root`）、MCP 5 工具（3 中心 + 2 只读接入指南/工作根）、“不提供治理写操作；MCP 仅提供只读接入指引与工作根”、独立 SKILL 取消、无直跑模式/旧入口；同步部署包内容为两二进制、升级/卸载清理旧 agent 工具与旧 `skills` 残留、Windows 验收口径（Go 两二进制）；§9/§12 下载改 `feedstock-connector-agent download`。
  - `AGENTS.md`：导航“三工具”→“五工具（检索/详情/申请 + 接入指南/工作根）”；数据治理行去独立 SKILL，指向 `docs/data-governance.md` + `guide`/MCP guide + `validate`；命令区删除 `package-skills.sh`/`test-skill-package.sh`，构建/包内容改两二进制，Go 测试补 `agentguide`/`cmd/feedstock-connector-agent`；范围边界改两二进制/五工具/无独立 SKILL/无直跑/旧残留清理；100 行（≤180）。
  - `README.md`：入口、核心概念、快速开始、仓库结构、文档导航、当前状态改为两二进制/5 工具/唯一指南/无独立 SKILL；命令区改 `feedstock-connector-agent guide|validate|ingest|download`；91 行（≤120）。
  - `docs/README.md`：同步数据治理、MCP（五工具/agent CLI 下载）、连接器容器/Windows（两二进制/旧残留清理）、连接器实现、spec/mcp（五工具）、agentguide/agentcli 入口与 ADR 索引；保留 OPAT 交付清单中泛称 SKILL/MCP。
  - `spec/versioning.md`：删除 SKILL 独立版本/分发/归档/构建元数据行；连接器版本源明确 `feedstock-connector` 与 `feedstock-connector-agent` 共用；本地 MCP 版本说明区分 3 个中心工具（带 `schema_version`）与 2 个本地只读工具（最小包络，见 `spec/mcp/README.md` §5.6）；未改 `spec/mcp/**`、`spec/README.md`。
  - ADR：新增 `docs/adr/0016-agent-cli-and-mcp-ingest-guide.md`（核对当前下一可用号为 0016）；记录两二进制、删除旧 agent 二进制/直跑/主 CLI ingest+download、工作根=数据目录与容器 `/data` 映射/`.ingest-tmp`、唯一指南（CLI+MCP）与人类规范分工、`FEEDSTOCK_CONNECTOR_WORK_ROOT=${CONNECTOR_DATA_DIR}` 注入及缺失不返回 `/data`、5 工具与最小包络、自身凭据边界 vs 业务凭据治理、取消独立 SKILL/无兼容别名/旧残留清理、与 ADR-0013/0014/0015 关系。旧 ADR 仅加“部分取代 by 0016”注记，原文未改写（含既有历史内容）。
  - `docs/design/README.md`：同步范围/工作流表、Mermaid、基线表（运行时/本地 MCP/Agent CLI/连接器二进制交付）、未定稿事项与 ADR 索引当前决策指向 0016；保留 0013/0014/0015 历史链接并标注取代关系。
- 验证：
  - 删除确认：`.agents/`、`scripts/package-skills.sh`、`tests/connector/test-skill-package.sh` 均不存在；`git status` 干净。
  - `bash scripts/check-docs.sh`：**OK**（80 个 Markdown / 865 条相对链接；README 91/120 行，AGENTS 100/180 行）。
  - `git diff --check`：通过；行数：`docs/data-governance.md` 734、`docs/current.md` 216、`docs/design/README.md` 102、`docs/README.md` 70、`spec/versioning.md` 71、ADR-0016 40。
  - 合并集成分支：`git merge --no-edit engineering/binary-delivery` = Already up to date（当时 tip `d44875d`）；提交 `7681eb8` 基于该 tip。
  - `grep -RIn "package-skills\|test-skill-package\|\.agents/skills\|feedstock-data-governance"` 本 issue 范围内仅剩 ADR-0016 的删除清单声明与历史 ADR 注记；`docs/current.md`/`AGENTS.md`/`README.md`/`docs/design/README.md` 中旧二进制/“SKILL”字样均为“已移除/清理/不再分发”的当前状态说明。
- 给 05 的具体待办：
  - `scripts/e2e-installers.sh:112` 仍列 `tests/connector/test-skill-package.sh`（已删除，需从 `CONNECTOR_TEST_SCRIPTS` 移除，5 个脚本）；同时更新其 `CONNECTOR_PKG_PATHS`、旧二进制/计数/三工具断言。
  - 打包/安装器/Windows/静态脚本仍按三二进制与旧命令：`scripts/build-connector-binaries.sh`、`package-connector.sh`、`package-connector-container.sh`、`connector-container-package-files.txt`、`check-connector-package.py`、`check-deploy-static.py`、`install-connector.sh`、`lib.sh`、`e2e-backend.sh`、`demo-up.sh`、`src/connector/windows/{install,uninstall}-connector-windows.ps1`、`src/connector/README.md` 与 `tests/connector/test-{package-content,standalone-install,container-install,windows-files}.sh`；容器 compose env 注入已在 02 完成，需补断言。`scripts/package-skills.sh` 已删除，确认无打包引用。
- 给 06 的具体待办（本 issue 不改，`check-docs` 当前不报）：
  - 文档仍含旧模型：`docs/mcp.md`（三工具/旧下载/CA 文案）、`docs/connector.md`、`docs/connector-setup.md:404`（仍运行 `test-skill-package.sh`）、`docs/connector-container.md`、`docs/deployment.md`、`docs/windows-connector-acceptance.md`、`docs/backlog.md`、`docs/design/acceptance.md`、`docs/design/windows-connector-tray.md`、`docs/design/systems/{connector,contract,platform}.md`；`spec/README.md`（三工具/旧下载/旧二进制）与 `spec/errors.md:75`（旧下载命令）按 06 范围清理。
  - 测试/门禁：`tests/connector/README.md`（24/61 行 `test-skill-package.sh`/`package-skills.sh`）、`tests/deploy/README.md:52`（6 脚本含已删项）、`tests/deploy/**`、`scripts/check-deploy-static.py`、`tests/e2e/**` 与静态门禁按两二进制/五工具/新 instructions 更新；`scripts/check-deploy-static.py` 旧 instructions 断言需与 01/05 对齐。
  - 本分支提交时 ticket 03 尚未合入集成分支（其工作区仍有未提交改动），`src/**` 下旧二进制/三工具引用与 `src/cmd/feedstock-connector-agent` 需在 03 合入后复核；本 issue 文档依据 03 工作区的 `agentcli.go`/`guide.md`/`workroot.go` 实际行为编写。03 合入后建议核对 `AGENTS.md` 测试命令的 `./src/cmd/feedstock-connector-agent/...` 与指南/命令文案是否需微调。
  - 有意保留、不要当作残留清理：历史 ADR-0013/0014/0015 原文与 supersede 注记、ADR-0016 删除/旧残留清单、`docs/current.md`/`AGENTS.md`/`README.md` 的旧入口移除说明、`src/internal/agentguide/guide_test.go` 的禁用 pattern 断言、`docs/acceptance-record.md` 与 `.scratch/**` 历史。
