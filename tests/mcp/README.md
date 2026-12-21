# MCP 自动化测试（`tests/mcp`）

本目录是 `feedstock-mcp` 的**黑盒测试**：启动真实构建的二进制，通过 stdio JSON-RPC 与 Streamable HTTP 协议驱动，对 fake 中心/连接器（本地临时 PKI + HTTPS，Python 标准库）验证契约、协议、认证、权限边界、下载安全与敏感信息不泄露。真实中心 + 真实连接器 + 真实 ticket 的跨栈验证见 [`scripts/e2e-mcp.sh`](../../scripts/e2e-mcp.sh)。

- 运行时依赖：Python 3 标准库 + `openssl`（生成临时测试 PKI）+ Go 工具链（构建二进制）。不新增 Python/Go 依赖；不访问真实栈、不读写仓库数据卷或 `tmp/e2e`。
- 契约事实源：`spec/mcp/tools.json`、`server.json`、`errors.json`、`schemas/tool-error.json`、`examples/`；测试只从契约读取期望值，不复制期望常量。

## 一条命令运行

```bash
source tmp/toolchain/env.sh      # 加载本机 Go/Python 工具链（系统已具备可跳过）
bash tests/mcp/run.sh            # 构建 tmp/feedstock-mcp 并运行全部测试
bash tests/mcp/run.sh --no-build # 复用已有 tmp/feedstock-mcp
bash tests/mcp/run.sh --binary /path/to/feedstock-mcp
bash tests/mcp/run.sh -k search  # 其余参数传给 unittest（如 -k 过滤）
```

退出码：0 全部通过；1 有失败用例；2 依赖/二进制缺失。测试失败信息会自动脱敏已登记的 PAT/ticket/原文标记。

## 文件与覆盖矩阵

| 文件 | 覆盖 |
| --- | --- |
| `harness.py` | 测试 PKI、fake 中心/连接器（请求记录、problem/重定向/截断/分块响应）、stdio 与 HTTP 进程驱动、JSON Schema 子集校验、契约加载、秘密登记/脱敏/扫描、合成响应夹具 |
| `test_contract.py` | `spec/mcp/*.json` 交叉引用；示例请求/结果/错误与 schema；真实二进制 `initialize` 逐值等于 `server.json` 与示例；`tools/list` 与 `spec/mcp/tools.json` 深度相等（工具名、顺序、标题、描述、输入/输出 schema、annotations，无 `nextCursor`）；`tools/list` 参数规则；示例错误码/消息与实机一致 |
| `test_stdio.py` | stdio 初始化/通知/`tools/list`/`ping`；未初始化/重复初始化；非法 JSON、非法 UTF-8、批处理、非法信封与 `id`；未知方法/工具；`tools/call` 参数结构；参数校验错误（`mcp.invalid_arguments`，不访问中心）；超 1 MiB 行；stdout 仅协议消息；EOF/SIGINT 退出码；`--help`/`--version`/启动配置退出码与帮助不回显配置值；下载目录（`/`、非 `0700`、自动创建 `0700`）与 PAT 来源（文件/环境变量/空/控制字符/目录）校验 |
| `test_http.py` | Bearer 认证（缺失/非法/错 token/过期/禁用）、中心 `/auth/me` problem 镜像与不可达 503、每次请求重新鉴权；`MCP-Protocol-Version` 缺失/不支持/协商；Origin 白名单（默认拒绝、大小写/端口/末尾斜杠、环境变量、非法配置）；404/405 + `Allow: POST`；Content-Type/Accept/Content-Encoding；1 MiB 限制（Content-Length 与分块）；JSON-RPC 400 错误；通知 202 空体；无会话/无 SSE/无 CORS；请求 ID 与中心关联；回环明文、回环 TLS、非回环强制 TLS（缺证书/私钥/不匹配、回环成对校验退出 2）；监听失败退出 1；`HTTP_PROXY` 等被忽略；日志不泄露 |
| `test_tools.py` | 检索过滤与分页映射（`q`、`search_mode`、`connector_id`、`tags` 保序去重、密级/项目名/路径/时间 UTC 归一、`access_status`、`top_k`、`page`）；诊断参数与角色/越权参数拒绝；结果溯源字段与未声明字段投影丢弃；项目详情映射与不可见安全错误；申请访问（stdio 先 `/auth/me` 再 `/grants/create`、受益人固定当前用户、`expires_in_days` 省略不发送、pending 结果、200/201 兼容、中心错误透传、subjects/action 不一致防御）；HTTP 模式复用传输层身份；日志不含 q/purpose |
| `test_download.py` | 下载成功（落盘、0600/0700、SHA-256、溯源、ticket 仅发连接器、PAT 不发连接器、请求 ID 关联、覆盖既有文件）；响应头/实际字节 hash 不匹配与非法 hash 格式；目录穿越（`filename*`、反斜杠、NUL/控制字符、临时名前缀）与中心 `path` 含 `..`；文件名归一化（`filename*`、反斜杠、尾随点、Windows 保留名、UTF-8 截断、回退）；空响应规则；Content-Length 与流式超限；截断响应；连接器离线/problem 透传/重定向/媒体类型/编码；ticket 响应校验；文件不在可见列表的本地 `resource.not_found`；目标为目录/符号链接冲突；日志/输出不含 PAT、ticket、原文标记、路径 |

`tools/list`、`initialize`、示例与错误测试直接以 `spec/mcp/` 为期望值；`src/mcp` 包内测试继续承担实现内部单元/边界覆盖，本目录补齐独立黑盒与协议/安全矩阵。

## 与实栈验证的分工

- `tests/mcp/run.sh`：**离线、快速、可重复**；用 fake 中心/连接器精确断言请求参数映射、错误码、请求头与失败路径。
- `scripts/e2e-mcp.sh`：**实栈**；在独立临时演示部署（独立 Compose 项目/端口/数据卷）上，用演示账号与 PAT 走真实中心/连接器，验证检索 → 项目/文件 → 申请访问（pending）→ 请求 L1 public 文件 ticket 并从真实连接器下载校验 SHA-256，并扫描 MCP 输出、中心与连接器日志中的 PAT/ticket/密码/原文标记；结束后清理临时栈与产物。默认从 `--ref`（默认 `HEAD`）提交快照部署并自清理；`--target <已有独立演示部署>` 可复用已有临时目标（不停止/不清理目标），`--keep` 保留现场用于排查。

## 未覆盖与边界

- **Windows 实际运行**：本目录只在 Linux 运行真实二进制；Windows 交叉构建与包结构由 `scripts/package-mcp.sh` 校验。MCP 在 Windows 上的实机运行、证书信任与 ACL 行为尚未验证；Windows 连接器的实机验收另按 [docs/windows-connector-acceptance.md](../../docs/windows-connector-acceptance.md) 人工执行。下载文件名规则中的 Windows 保留设备名回退已在 Linux 侧覆盖。
- **固定超时与大上限**：1 GiB 默认上限与 15s/30s/30min 超时按契约常量实现，本目录用小上限（`--max-download-bytes 16`）与截断/流式响应覆盖同一代码路径，不等待真实长超时。
- **TLS 证书链细节**：测试 PKI 覆盖 CA 信任、主机名/IP SAN 校验与“无跳过校验参数”；不验证系统信任库或真实部署 CA 轮换（由部署与证书验收覆盖）。
- **共享 HTTP 下载目录多租户隔离**：契约明确不在范围；测试验证单用户下载目录权限与目标冲突，不验证多租户隔离。
