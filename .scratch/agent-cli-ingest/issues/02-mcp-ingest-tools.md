Status: ready-for-agent
Type: task
Area: agent-access
Blocked by: 01
Write scope: `src/internal/connector/mcp/**`、`docker/connector-compose.yaml`、`src/internal/connector/instance/serve.go`（仅工作根传递）、`tests/connector/test-container-install.sh`（仅新增 MCP/工作根断言时）

# 02 实现 MCP 接入指南与工作根工具

先读 spec §2.4、§3.2–§3.3 与 issue 01 的最终契约。本 issue 在 01 的契约/指南源上实现两个本地只读工具、工作根解析与容器注入；不改 agent CLI（03）或打包（05）。

## 交付

### 1. 工作根解析

- 将 MCP 的“宿主工作根”作为显式可测试的解析逻辑（可放 `handler.go`/新 `workroot.go`）：
  - 输入：`dataDir`（当前 `NewHandler` 的参数，来自 `filepath.Dir(configPath)`）、环境变量 `FEEDSTOCK_CONNECTOR_WORK_ROOT`。
  - 规则：
    1. 若 env 非空：校验为绝对路径/非空（按实现选择；至少拒绝相对/空/控制字符），返回它；
    2. 否则若 `dataDir` 不是容器 `/data`：返回清理后的 `dataDir`（独立包/Windows `<install>/data`、演示宿主配置目录）；
    3. 否则（容器 `/data` 且无 env）：返回 `mcp.work_root_unavailable` 工具错误，**绝不返回 `/data`**。
  - 不在 MCP 内读取 `install.env`/指针/PAT/CA；不把工作根写入日志（可记录不可用错误类别，不记录敏感路径；工具结果按契约返回路径）。
  - 独立包/Windows 不需要 env；容器由 `docker/connector-compose.yaml` 注入 `FEEDSTOCK_CONNECTOR_WORK_ROOT=${CONNECTOR_DATA_DIR}`（`CONNECTOR_DATA_DIR` 已由 `connector.env`/安装器提供，Compose 已用 `--env-file`）。确认升级/手动 compose 同样生效；不要改 `install.env` 字段。
- `NewHandler`/`Handler` 保留或注入解析后的 work root；如 `WithWorkRoot` 便于测试，可增加 Option。`serve.go` 无需传 host path（env/dataDir 已足够）；如传递，保持兼容。
- 容器 env 缺失时 `tools/call` 调 root 工具返回 `isError:true` 的 `{code:"mcp.work_root_unavailable", ...}`；guide 工具不依赖工作根，仍可返回。其他三工具不受影响。

### 2. 本地只读工具与结果包络

- `tools.go`/`executeTool`：
  - 新增 `feedstock_get_ingest_guide`、`feedstock_get_ingest_work_root`；它们不接收 center/pat 调用，不访问中心/不产生网络请求/不产生审计。
  - guide：返回 `content[0].text = agentguide.Text()`，无 `structuredContent`，`isError:false`；不把 guide 作为 JSON 对象/`schema_version`/`request_id` 输出。
  - root：返回 `content[0].text = compact JSON {"work_root":"..."}`，`structuredContent = {"work_root":"..."}`，无 `schema_version`/`request_id`；`isError:false`；工作根不可用走上述错误。
  - 现有三个工具继续走 `finishOutput` 的原包络/错误映射，行为不变。
- `handler.go`：当前 `handleToolsCall` 假设成功结果都是 JSON 对象（`outcome.structured` → JSON + structuredContent）。需要为本地工具增加明确路径/结果类型（例如 `toolOutcome` 增加 `text`/`local` 标志或独立 handler 分支），支持：
  - raw Markdown content；
  - root 的 content + structuredContent（无 schema_version/request_id）；
  - 本地工具错误走既有 `toolError` 归一化/日志（不记录指南正文/敏感信息）。
  - 不得破坏现有 3 工具的输出、日志、request_id 行为。
- `contract.go`：新增 `mcp.work_root_unavailable` 的安全消息（英文/与现有 safeMessages 一致，避免路径/凭据）；`spec/mcp/errors.json` 由 01 定义。示例/本地工具描述来自 01。
- 工具描述/`initialize.instructions` 使用 01 的最终文本；不得在 runtime 另行硬编码一份旧 instructions。确认 `initialize` 返回与 `spec/mcp/server.json` 精确一致（版本覆盖除外）。

### 3. 契约镜像与测试

- 更新 `src/internal/connector/mcp/contract/*` 仅如 01 未完成；本 issue 确保与 01 spec 对齐。
- 更新测试：
  - `contract_test.go`：5 工具/顺序/镜像/initialize instructions；示例校验区分中心工具（原 envelope）与本地工具（guide raw Markdown、root minimal JSON）；不再要求本地工具含 `schema_version`/`request_id`；新增 `mcp.work_root_unavailable` 错误示例/覆盖；旧 `PAT`/`ca trust` instructions 断言删除，改为“feedstock 数据接入”/两个工具/agent CLI。
  - `handler_test.go`、`protocol_test.go`：工具数 3→5；tools/list 精确 5；unknown tool 仍拒绝旧下载/未知；本地工具调用结果形状；错误/日志安全。
  - 新增 `workroot_test.go` 或 `tools_test.go` 用例：env 覆盖、standalone dataDir、容器 `/data` + env 成功、容器 `/data` 无 env 返回 `mcp.work_root_unavailable` 且结果不含 `/data`、无 center 调用（中心请求计数 0）、guide 结果等于 agentguide.Text()、指南不含自身凭据模式、本地工具仍要求现有 PAT/loopback/Host 认证。
  - 更新 `testutil_test.go` 的 `NewHandler` harness 以支持 env/work root 注入（不污染主机环境；使用 `t.Setenv` 或 Option）。
- 容器 `test-container-install.sh` 可在本 issue 或 05 增加 env/MCP 断言；至少 Go 单测覆盖 env 规则。

### 4. 不做的内容

- 不改 agent CLI/主 CLI 的 `ingest`/`download` 命令、移除旧二进制/旧主 CLI 子命令（03）。
- 不改 `mcp config` 的 `download_command`/instructions（03/04）；不改文档/静态门禁（04/05/06）；不删除 SKILL（04）。

## 验收

- MCP `tools/list` 精确 5 工具，顺序与 spec 一致；`initialize` 文案/结构符合 01；guide/root 结果包络符合 §3.3；工作根解析满足上述 4 条。
- 容器 compose 注入 `FEEDSTOCK_CONNECTOR_WORK_ROOT=${CONNECTOR_DATA_DIR}`；缺失 env 的容器 root 工具返回 `mcp.work_root_unavailable`，不返回 `/data`。
- 现有三工具行为/输出/错误/日志不回归；本地工具无中心请求；认证/回环/Host/Origin 约束仍覆盖所有工具。
- Go MCP 测试通过；契约测试不再断言旧 3 工具/旧 instructions。

## 验证

```bash
bash scripts/run.sh go test ./src/internal/connector/mcp/... -count=1
bash scripts/run.sh go test ./src/internal/connector/... -count=1
# 如已构建容器包/镜像，再跑（05 后）：
bash tests/connector/test-container-install.sh
```

- 在 Comments 记录新增/修改测试、容器 env 断言、失败路径、与本 issue 相关的未覆盖项（例如真实容器 env 由 07 验证）。

## Comments

（实施后追加：工作根解析矩阵、测试结果、容器注入验证、给 05/06/07 的要点。）
