Status: ready-for-agent
Type: task
Area: agent-access
Blocked by: none
Write scope: `src/internal/agentguide/**`、`spec/mcp/**`、`src/internal/connector/mcp/contract/**`

# 01 唯一 agent 指南与 MCP 契约

先读 `.scratch/agent-cli-ingest/spec.md` §2、§3，尤其是 §3.2–§3.4。本 issue 只做**指南源与契约**，不改 MCP/CLI 运行时代码（由 02、03 完成），不改文档（由 04、06 完成）。契约先行，后续代码按本 issue 的契约实现。

## 背景

当前独立 SKILL 包、三工具 MCP、旧 agent 二进制/旧下载命令是既成事实。本任务要：

- 把 agent 指南收敛成 **唯一一份** Markdown，供 CLI 与 MCP 共用；
- MCP 增至 5 个工具：保留 3 个中心工具，新增 `feedstock_get_ingest_guide`、`feedstock_get_ingest_work_root`；
- 在契约层明确两个本地只读工具的最小结果包络（不套 `schema_version`/`request_id`）；
- 重写 `initialize.instructions`，强调 feedstock 数据接入，移除自身凭据/CA 指引；
- 新增工作根不可用错误码 `mcp.work_root_unavailable`；
- 把 `spec/mcp` 与连接器内嵌镜像同步。

## 交付

### 1. 唯一指南源

- 新增 `src/internal/agentguide/guide.md` 与 `src/internal/agentguide/guide.go`（`//go:embed guide.md`，导出固定文本，例如 `func Text() string`；包内不得再复制第二份指南）。
- 指南按 spec §3.4 的 7 块组织，精简、自包含：范围、前置/实例、流程、硬约束、命令、错误/停止、自身凭据边界。目标约 ≤100 行/8 KB；不复制 `docs/data-governance.md` 全文。
- 必须包含：`feedstock_get_ingest_work_root`、`feedstock-connector-agent --work-root <work_root>`、`validate`/`ingest`、`content_hash`、`L1`/`L2`、`discoverability`、完整快照、业务凭据/敏感信息/原文样本禁入、`feedstock-connector-agent guide` 可再次查看等关键信息；下载明确不在本指南范围。
- 必须**不包含**自身凭据/配置信息：`PAT`（作为自身认证时）、`secrets/pat.txt`、`connector.json`、`install.env`、`--pat`、`--pat-file`、`--config`、`--home`、`FEEDSTOCK_PAT*`、`ca trust`、`ca_cert_file`、`tls.key`、`--work-root` 之外的实例定位/认证指引。
- **允许**业务凭据治理规则：业务数据中的密码、访问令牌、连接器凭据、私钥、ticket 等不得进入描述符/请求/日志；不要展示匹配内容。不要把“业务凭据”误删。
- 建议在 `src/internal/agentguide/` 放一个测试或供 02/03 复用的内容断言（禁止自身凭据 pattern、必需 section/关键词、行数/大小预算）。具体测试可放 02/03，但源文件必须可被两处 import。

### 2. `spec/mcp` 契约

- `spec/mcp/tools.json`：
  - 保留现有三个工具的顺序、输入/输出 schema/行为，仅更新描述中旧 `feedstock-connector-download` 引用为 agent CLI 的 `download` 子命令（不写自身凭据）。
  - 追加两个工具，顺序：`feedstock_get_ingest_guide`、`feedstock_get_ingest_work_root`。
  - `feedstock_get_ingest_guide`：`title`/`description` 明确“feedstock 数据接入”；`inputSchema` 为空对象（`additionalProperties:false`）；**不提供 `outputSchema`**（返回 Markdown 文本，非结构化对象）；注释为只读、本地、不开放世界（`readOnlyHint:true`、`openWorldHint:false`，按现有 annotations 结构）；说明先调用本工具再取工作根。
  - `feedstock_get_ingest_work_root`：描述明确“feedstock 数据接入工作根目录/宿主机数据目录”；`inputSchema` 空对象；`outputSchema` 仅 `work_root` 字符串且 **required 仅 `work_root`**，不要求 `schema_version`/`request_id`；只读/本地 annotations。
  - 结果包络（写入 README 并作为实现目标）：
    - guide：`content[0].text` = 指南 Markdown，无 `structuredContent`，`isError:false`；
    - root：`content[0].text` = 紧凑 JSON `{"work_root":"..."}`，`structuredContent` 同对象，无 `schema_version`/`request_id`，`isError:false`；
    - 错误仍为 `{code,message,request_id}` + `isError:true`。
  - 不把 guide/root 套入现有 `finishOutput` 的 `schema_version`/`request_id` 约定；在 README/契约测试说明这是本地只读工具例外。现有 3 工具保持原约定。
- `spec/mcp/server.json`：
  - `tool_order` 追加两个工具，总 5 个。
  - 重写 `initialize_result.instructions`：强调“feedstock 数据接入”；说明先调用 `feedstock_get_ingest_guide`、调用 `feedstock_get_ingest_work_root` 取工作根、再使用宿主机 `feedstock-connector-agent` 的 `guide`/`validate`/`ingest`；保留检索/访问申请说明；下载改为 agent CLI `download`；**不出现 PAT/CA/“无需部署 CA”/`ca trust`/自身配置/secrets**。现有工具下载命令统一更新为新 agent CLI。
  - 更新 `spec/mcp/examples/initialize.result.json` 的 instructions 精确一致。
- `spec/mcp/examples/`：
  - 新增 `get_ingest_guide.request.json` / `.result.json`（结果文本为 Markdown，无 structuredContent、isError=false）与 `get_ingest_work_root.request.json` / `.result.json`（结果 `{"work_root":"/host/data"}`，content+structuredContent，isError=false）。
  - 现有三个工具示例保持通过原 schema。
- `spec/mcp/errors.json`：
  - 新增本地工具错误码 `mcp.work_root_unavailable`（含义：容器实例未注入宿主工作根/工作根不可用；不得返回 `/data`）；同步 `spec/mcp/README.md` 错误表与安全消息说明。
- `spec/mcp/README.md`：
  - 5 工具列表/顺序；两个本地工具与结果包络；工作根解析与容器 env `FEEDSTOCK_CONNECTOR_WORK_ROOT=${CONNECTOR_DATA_DIR}`；缺失 env 行为；本地工具不调用中心/不产生业务数据；强调“MCP 不提供治理写操作，只提供只读接入指引与工作根”；旧“三个工具/不做治理 MCP”表述改为当前现状；下载命令更新为 agent CLI。
  - 指引内容与 `src/internal/agentguide/guide.md` 的关系：MCP 返回同一份指南；不复制完整人类规范。
- 同步 `src/internal/connector/mcp/contract/tools.json`、`server.json`（手工镜像，无生成器）；保持与 `spec/mcp/` 字节一致。
- 更新 `spec/README.md`/`spec/versioning.md` 中工具数量/旧 SKILL/旧二进制/下载命令的引用（如果这些属于契约/版本说明；详细文档由 04/06 收尾）。

### 3. 交付边界

- 本 issue **不要**实现 handler/tools/CLI；只改契约、指南源、镜像、必要的契约内容测试占位。运行时代码与 Go 测试由 02/03 更新。
- 不修改 `docs/**`、`AGENTS.md`、`README.md`、`scripts/**`（除后续 issue 明确项）；不删 SKILL（由 04 删除）。

## 验收

- `src/internal/agentguide/guide.md` 存在、可被 Go embed，满足 §3.4 全部必需内容与禁止自身凭据约束。
- `spec/mcp/tools.json` 恰好 5 工具、顺序正确、JSON 合法；两个新工具 schema/annotations/包络符合上述；现有 3 工具 schema 未破坏。
- `spec/mcp/server.json`/examples 同步；instructions 含“feedstock 数据接入”与两个新工具指引，无自身 PAT/CA/`ca trust`/旧下载命令。
- `spec/mcp/errors.json`/README 包含 `mcp.work_root_unavailable` 与本地工具例外。
- `src/internal/connector/mcp/contract/{tools,server}.json` 与 `spec/mcp/` 一致。

## 验证

```bash
python3 -m json.tool spec/mcp/tools.json >/dev/null
python3 -m json.tool spec/mcp/server.json >/dev/null
python3 -m json.tool spec/mcp/errors.json >/dev/null
cmp spec/mcp/tools.json src/internal/connector/mcp/contract/tools.json
cmp spec/mcp/server.json src/internal/connector/mcp/contract/server.json
# 指南内容扫描可由临时脚本/后续 Go 测试完成；至少人工核对 7 块、行数/大小、禁止项
```

- 契约测试/静态检查在 02/05/06 更新后会失败，属预期；本 issue 交付时说明尚未运行的联动门禁。
- 在 Comments 记录指南大小/行数、工具顺序、包络决定、给 02/03/06 的实现要点。

## Comments

（实施后追加：指南行数/大小、契约差异摘要、验证结果、给下游的最小必要信息。）
