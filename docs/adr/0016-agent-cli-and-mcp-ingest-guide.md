# Agent CLI 合并与 MCP 数据接入指南

> 状态：已接受 · 2026-12-31
> 取代：[ADR-0013](0013-connector-hosted-local-mcp.md) 中“三工具/下载与容器 ingest 由旧 agent 工具承担”的决策、[ADR-0014](0014-agent-cli-boundary.md) 中“两个 agent 工具、直跑模式、独立 SKILL”的决策、[ADR-0015](0015-connector-binary-delivery.md) 中“三二进制交付”的决策；三份 ADR 的其余历史内容保留。
> 相关：[docs/current.md](../current.md) · [docs/data-governance.md](../data-governance.md) · [docs/mcp.md](../mcp.md) · [spec/mcp/README.md](../../spec/mcp/README.md) · [spec/versioning.md](../../spec/versioning.md) · [docs/design/README.md](../design/README.md)

**背景**

上一阶段以 Go 三二进制（`feedstock-connector`、`feedstock-connector-download`、`feedstock-connector-ingest`）交付连接器，并独立发布数据治理 SKILL 包（含 Python 校验脚本 `check_ingest_request.py`）；连接器本地 MCP 只提供三个中心工具，下载、接入与治理规则分散在旧 agent 工具和 SKILL 中，MCP/工具/文档需要分别维护一致。

本阶段收敛范围：取消独立 SKILL 包，把 agent 需要的接入指引、离线预检与接入/下载合并为一个宿主机 agent CLI，并在 MCP 中提供只读的接入指南与工作根工具；完整人类/所有者规范继续保留在 `docs/data-governance.md`。业务规则、中心 API、权限/审批/审计、连接器存储与快照 hash 规则不变。

**决策**

1. **交付两个 Go 二进制**：`feedstock-connector` 负责运行时、运维、全局 CLI 与实例控制（`serve`、`health`、`setup`、`status`、`info`、`start`、`stop`、`restart`、`logs`、`use`、`uninstall`、`mcp config`、`ca download/trust`），**不再提供** `ingest`/`download` 子命令；`feedstock-connector-agent` 是宿主机 agent CLI，只提供 `guide`、`validate`、`ingest`、`download`，仅在宿主机安装/运行。删除 `feedstock-connector-download`、`feedstock-connector-ingest` 两个旧二进制及旧命令入口，不保留兼容别名；两个二进制共用连接器版本来源（`src/cmd/feedstock-connector/VERSION`）。
2. **实例只由工作根选择**：`feedstock-connector-agent` 只接受 `--work-root <宿主数据目录>` 选择实例；不读取 `install.env`、当前实例指针、`FEEDSTOCK_CONNECTOR_HOME` 或默认安装目录，无默认实例。`guide`/`validate` 不要求 `--work-root`，`ingest`/`download` 必须提供。工作根是**数据目录**（含 `connector.json` 与 `secrets/pat.txt`）：独立包/Windows 为 `<install>/data`，容器为宿主侧数据目录（容器内 `/data` 的宿主映射），演示 raw `serve` 为宿主配置目录。
3. **删除旧 agent 工具的实例/直跑模式**：移除 `--config`、`--pat`、`--pat-file`、`--home` 等凭据/实例覆盖参数与直跑模式；容器 `ingest` 的 `/data` 路径映射由 agent CLI 按 `connector.json` 的 `/data` 路径视图自动判定，把宿主普通可读源文件复制到 `<work-root>/.ingest-tmp/<task>/` 并改写临时请求为 `/data/.ingest-tmp/...`（相对路径按当前工作目录解析，`/data/...` 保持原样，原始请求不修改，成功/失败清理）；独立包/Windows/演示 raw `serve` 直接读取宿主路径，不复制。
4. **唯一一份精简 agent 指南**：指南唯一来源为 `src/internal/agentguide/guide.md`（Go `//go:embed`）；`feedstock-connector-agent guide` 与 MCP 工具 `feedstock_get_ingest_guide` 返回同一份文本。指南按范围、前置/实例、流程、硬约束、命令、错误/停止、自身凭据边界精简组织，不复制完整规范；`docs/data-governance.md` 保留为人类/所有者完整规范（含自身凭据/运维说明）。不再保留“影子 SKILL.md”，其他包/目录不得复制指南正文。
5. **预检迁入 agent CLI**：治理检查从旧 Python 脚本迁移到 Go，覆盖字段/未知字段/`schema_version`、长度/字符/路径/标签/密级约束、`files` 非空、重复路径、`content_hash` 格式及其与本地源文件 SHA-256 一致性、请求文本中的业务凭据/敏感信息模式（不显示匹配内容）。`validate` 只读离线运行（0 通过、1 校验失败、2 用法/读取/JSON 错误）；`ingest` 提交前自动运行同一套预检，发现错误直接拒绝、不提交，不提供跳过开关。预检不调用中心做归属/最高密级预检，不扫描源文件全文；归属、权限、密级、discoverability 仍由连接器/中心裁决。
6. **MCP 精确 5 工具**：保留 `feedstock_search_projects`、`feedstock_get_project`、`feedstock_request_access` 三个中心工具，新增本地只读 `feedstock_get_ingest_guide` 与 `feedstock_get_ingest_work_root`。本地工具沿用 PAT 认证与回环/Host/Origin 限制，不调用中心、不产生业务查询/审计；结果使用最小包络（guide 返回指南 Markdown、无 `structuredContent`/`outputSchema`；root 返回紧凑 `{"work_root":"..."}`、`structuredContent` 同对象，均无 `schema_version`/`request_id`）；错误仍为 `{code,message,request_id}` + `isError:true`。`initialize.instructions` 强调 feedstock 数据接入并引导 guide → 工作根 → 宿主机 agent CLI。
7. **工作根解析与容器注入**：MCP 仅在 `FEEDSTOCK_CONNECTOR_WORK_ROOT` 非空时返回该宿主数据目录；否则当数据目录不是容器 `/data` 时返回该目录；数据目录为 `/data` 且缺少该环境变量时返回 `mcp.work_root_unavailable`，**不得**返回 `/data`。容器 compose 注入 `FEEDSTOCK_CONNECTOR_WORK_ROOT=${CONNECTOR_DATA_DIR}`。同机多实例通过各自 MCP 与 `--work-root` 显式选择，不依赖实例指针。
8. **自身凭据边界与业务凭据治理分离**：agent 可见的 MCP 描述/结果、`initialize.instructions` 与 agent CLI 全部输出（帮助、指南、预检、接入、下载、错误）不得出现当前实例自身的 PAT、连接器凭据、CA/私钥、`connector.json`/`secrets`/`install.env` 路径或 `--pat`/`--config`/`--home`/`FEEDSTOCK_PAT*`/`ca trust` 等配置信息；实例/配置错误统一为通用“当前实例不可用/需运维处理”文案（可带 `request_id`）。业务数据中的密码、访问令牌、连接器凭据、私钥、ticket 等仍是治理检查对象，命中时只提示疑似敏感信息并阻断，不展示匹配内容。
9. **取消独立 SKILL 交付**：删除 `.agents/skills/feedstock-data-governance/`、`.agents/skills/.gitkeep`、`scripts/package-skills.sh` 与 `tests/connector/test-skill-package.sh`；不再有 SKILL 独立版本/分发行或打包入口。升级清理旧 `feedstock-connector-download`/`feedstock-connector-ingest` 与旧 `skills`（含 `<data>/skills`）/`.download-tmp` 残留，卸载清理 `<install>/skills` 与旧 agent 工具残留（数据目录默认保留），但不提供旧入口执行能力；`install.env` 字段与语义保留，agent CLI 不读取它。
10. **文档与范围对齐**：`docs/current.md`、`AGENTS.md`、`README.md`、`docs/README.md`、`spec/versioning.md` 与 `docs/design/README.md` 按两二进制、五工具、无独立 SKILL、无直跑模式更新；既有验收记录与过程材料不改写。

**与 ADR-0013/0014/0015 的关系**

- [ADR-0013](0013-connector-hosted-local-mcp.md) 的连接器内嵌 MCP、回环/Host 限制、连接器 PAT 认证、不提供下载工具、不复制业务裁决等决策继续有效；其“三工具”“下载由旧 agent 工具完成”“容器 ingest 由旧 agent 工具复制改写”等部分由本文取代（现为 5 工具，下载/接入统一由 `feedstock-connector-agent` 完成）。
- [ADR-0014](0014-agent-cli-boundary.md) 的“业务命令与运维命令分层、agent 不预检连接器状态/不自动启动、不依赖 Node/Docker/shell、不新增 MCP 下载工具”继续有效；其“两个自包含 agent 工具”“实例模式 + 未安装直跑模式”“统一入口委托 `ingest`/`download`”“独立 SKILL 承载治理规则”的决策由本文取代。
- [ADR-0015](0015-connector-binary-delivery.md) 的“连接器全部 Go 实现、无 Node 运行时/可读源码、共用版本来源、发布版本格式、`SHA256SUMS`、不引入代码签名/自动更新”继续有效；其“初始交付三个 Go 二进制（主 CLI + download + ingest）”由本文取代为两个 Go 二进制（主 CLI + `feedstock-connector-agent`）。
- 三份 ADR 保留历史背景与其余有效决策，不重写原文。

**后果**

- 连接器交付物收敛为两个 Go 二进制；旧 agent 工具与独立 SKILL 包不再构建、打包或安装，旧主机残留由升级/卸载清理。连接器包文件清单、安装器/Windows 资产、静态门禁与测试同步收敛（由打包/测试类任务实施）。
- agent 会话只通过 `guide`/`validate`/`ingest`/`download` 与 `--work-root` 工作；不再有指针/默认实例/直跑凭据参数，契约、指南与命令面一一对应；多实例场景由调用方显式选择工作根。
- 唯一指南源消除了 CLI 与 MCP 文本漂移；完整治理规范仍只有 `docs/data-governance.md` 一份，避免 agent 指南膨胀或与规范分叉。
- 容器工作根的宿主数据目录必须由 compose 注入；缺省会得到 `mcp.work_root_unavailable` 而不是误导性的 `/data`。容器/独立包/演示三类工作根形状与 `.ingest-tmp` 行为需要持续由测试与验收覆盖。
- 自身凭据脱敏与业务凭据治理成为两条独立、可测试的边界；后续新增 agent 可见文本需同时满足两者。
- 文档、MCP 契约、打包/安装器、E2E 与验收记录需按新模型成批更新；Windows 实机主链路、Linux 真实 root/sudo 系统信任等人工验收项不在本决策范围内。
