Status: ready-for-agent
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

（实施后追加：删除/迁移清单、剩余引用、check-docs 结果、给 05/06 的具体待办。）
