Status: done
Type: task
Area: agent-access
Blocked by: 02
Write scope: `tests/mcp/**`, `scripts/e2e-mcp.sh`

# 03 MCP 测试与实栈验证

## 背景

MCP 是新的对外表面，必须在协议层和真实业务链路上验证；不能只看单元测试或只调用 tools/list。目标是用真实中心、真实连接器、真实 ticket 证明检索和下载可用，并证明 MCP 没有绕过权限或泄露秘密。

## 范围

- 在 `tests/mcp/` 增加自动化测试，覆盖：
  - stdio JSON-RPC 初始化、通知、`tools/list`、`ping`、非法请求/未知工具/参数校验；
  - `tools/list` 与任务 01 的契约一致（工具名、schema、描述）；
  - HTTP 模式 bearer 认证、无 token/错 token、非回环 TLS 配置；
  - 搜索过滤和分页参数映射；项目详情；以当前用户申请访问（pending 结果）；不存在/不可见资源返回安全错误；
  - 下载：成功保存并校验 SHA-256；hash 不匹配、目录穿越尝试、空/过大响应、连接器离线等失败路径；ticket 不落日志；
  - 工具结果包含必要的溯源字段。
- `scripts/e2e-mcp.sh`：在已运行的开发验收栈上启动 MCP（stdio 和/或 HTTP），通过真实中心登录/PAT 完成：
  - 检索并拿到项目/文件；
  - 请求一个 L1 public 文件的 ticket 并从真实连接器下载，校验 hash；
  - 发起一次访问申请（状态为 pending 即可）并检查服务端结果；
  - 日志/输出敏感扫描，确认无 PAT、ticket、密码、原文标记。
- 脚本不得重置人工验收环境或开发栈数据；依赖已有 `tmp/e2e`/开发栈状态时，脚本要能清晰报错并说明前置条件。若必须在临时栈运行，使用独立 Compose 项目和端口并清理。
- 不把测试中的真实凭据写入仓库或输出；使用已有测试工具注入 secret。

## 验收

- `go test`/测试入口全绿；`scripts/e2e-mcp.sh` 在开发栈验收环境可重复执行。
- 成功路径证明检索、详情、申请和下载；负向路径证明 hash/路径/认证/权限错误不会成功。
- 无敏感信息出现在 stdout/stderr 或日志扫描结果中。
- 如果 Windows 二进制暂不能在本机运行，至少在测试说明中列出未覆盖项，由任务 17/18 处理平台验证。

## 验证

- 运行 MCP 包测试和 `bash scripts/e2e-mcp.sh`；保留命令与脱敏结果摘要到 issue。

## Comments

- 2026-12-18 · implementer · 分支 `t03-mcp-tests` · 实现提交 `8abb5b5`（随后合并 `integration/post-acceptance-capabilities`；最终 HEAD 以分支最新提交为准）
- 交付结构：
  - `tests/mcp/run.sh`：一条命令入口（构建 `tmp/feedstock-mcp` → 运行黑盒测试；支持 `--no-build`、`--binary <path>`、`-k`）；`tests/mcp/README.md`：入口、覆盖矩阵、实栈分工与未覆盖边界。
  - `tests/mcp/harness.py`：测试 PKI、fake 中心/连接器（HTTPS、请求记录、problem/重定向/截断/分块/无 Content-Length 响应）、stdio/HTTP 进程驱动、JSON Schema 子集校验、契约加载、秘密登记/脱敏/扫描、合成夹具。
  - `tests/mcp/test_contract.py`（8 项）：`spec/mcp/*.json` 交叉引用；示例请求/结果/错误 schema；真实二进制 `initialize` 逐值等于 `server.json` 与示例；`tools/list` 与 `tools.json` 深度一致（工具名/顺序/标题/描述/输入输出 schema/annotations，无 `nextCursor`）；`tools/list` 参数规则；示例错误码/消息与实机一致。
  - `tests/mcp/test_stdio.py`（15 项）：initialize/通知/`tools/list`/`ping`；未初始化/重复初始化；非法 JSON/UTF-8/批处理/信封/id；未知方法/工具；`tools/call` 参数结构；`mcp.invalid_arguments`（不访问中心）；超 1 MiB 行；stdout 仅协议消息；EOF/SIGINT 退出 0；`--help`/`--version`/启动配置退出码、帮助不回显配置值；下载目录（`/`、非 `0700`、自动创建 `0700`）与 PAT 来源校验。
  - `tests/mcp/test_http.py`（17 项）：Bearer 认证（缺失/非法/错 token/过期/禁用）、中心 `/auth/me` problem 镜像与不可达 503、每次请求重新鉴权；`MCP-Protocol-Version` 缺失/不支持/协商；Origin 白名单（默认拒绝、大小写/端口/末尾斜杠、环境变量、非法配置）；404/405+`Allow: POST`；Content-Type/Accept/Content-Encoding；1 MiB 限制（Content-Length 与分块）；400 JSON-RPC 错误；通知 202 空体；无会话/无 SSE/无 CORS；请求 ID 与中心关联；回环明文/回环 TLS/非回环强制 TLS 与监听失败退出码 1；`HTTP_PROXY` 等被忽略；日志不泄露。
  - `tests/mcp/test_tools.py`（12 项）：检索过滤与分页参数映射（`q`、`search_mode`、`connector_id`、`tags` 保序去重、密级/项目名/路径/时间 UTC 归一、`access_status`、`top_k`、`page`）；诊断参数与角色/越权参数拒绝；输出投影丢弃未声明字段；项目详情与不可见安全错误；申请访问（stdio 先 `/auth/me` 再 `/grants/create`、受益人固定当前用户、`expires_in_days` 省略不发送、pending 结果、200/201 兼容、中心错误透传、subject/action 不一致防御）；HTTP 模式复用传输层身份；日志不含 q/purpose。
  - `tests/mcp/test_download.py`（17 项）：成功落盘/SHA-256/0600/0700/溯源/ticket 仅发连接器/PAT 不发连接器/请求 ID 关联/覆盖既有文件；响应头与实际字节 hash 不匹配及非法 hash 格式；目录穿越（`filename*`、反斜杠、NUL/控制字符、临时名前缀）与中心 `path` 含 `..`；文件名归一化（`filename*`、反斜杠、尾随点、Windows 保留名、UTF-8 截断、回退）；空响应规则；Content-Length 与流式超限；截断响应；连接器离线/problem 透传/重定向/媒体类型/编码；ticket 响应校验；文件不在可见列表的本地 `resource.not_found`；目标为目录/符号链接冲突与原子替换；日志/输出不含 PAT/ticket/原文标记/路径。
  - `scripts/e2e-mcp.sh` + `tests/mcp/e2e_real.py`：独立临时演示部署上的实栈驱动（真实中心/连接器/PAT/ticket）、敏感扫描与自清理。
- 自动化测试结果：
  - 命令：`bash tests/mcp/run.sh`（先 `source tmp/toolchain/env.sh`；构建 `tmp/feedstock-mcp`）。
  - 结果：`Ran 69 tests in ~32s` → `OK`（退出码 0）；纯离线、临时目录，不访问真实栈、不读写仓库数据卷或 `tmp/e2e`。
  - 覆盖：契约一致性、stdio/HTTP 协议与错误、搜索/详情/申请、下载成功与全部指定失败路径、认证与 TLS/回环、权限边界、敏感信息不泄露；见上覆盖矩阵与 `tests/mcp/README.md`。
- 实栈 E2E 结果：
  - 命令：`bash scripts/e2e-mcp.sh`（默认：独立临时部署 `tmp/eval/feedstock-eval-mcp`，Compose 项目 `feedstock-eval-mcp`，端口 `9243/9343,9344`，`--ref HEAD` 仅部署已提交快照；从快照构建 `feedstock-mcp`；演示账号 `lina` 临时 PAT）。
  - 结果：**10/10 项通过**（退出码 0）。链路：`tools/list` 契约一致 → keyword 检索“编码规范”命中 `研发知识库/规范/编码规范.md`（L1 public direct；`classification=L2` 过滤排除纯 L1 项目；hidden 项目检索不可见）→ 项目详情 → 以 lina 申请 `客户成功案例库/方案/交付手册.md` `fetch_raw` 得到 `pending`（经中心 `/grants/list` 复核且详情 `access_status=pending`）→ 以真实 ticket 从真实连接器下载 `研发知识库/规范/编码规范.md`：409 bytes，落盘 SHA-256 `62073763aae6abe6f3687e6e24896bdd780d8c92c7b648fb113b3cda16cd537e`，等于检索/详情 hash 与 `demo-info.json` 独立真值；`saved_path` 位于下载目录、文件 `0600`、目录 `0700`、无临时残留；结果保留连接器/路径/hash/更新时间/在线/密级/可见性/访问状态 → hidden 项目/文件在检索、详情、申请、下载均安全返回 `resource.not_found` 且不回显 ID/名称。
  - 敏感扫描：MCP stdout/stderr、中心 compose 日志、两个连接器容器日志，共 5 个来源；已知秘密 13 条（PAT、演示账号/管理员初始密码、连接器凭据、JWT 密钥、下载原文标记 5 条）+ 前缀/JWT/Bearer 模式；**0 命中**；MCP stdout 全部为 JSON-RPC 行、EOF 退出 0；工具结果/输出不含下载原文。
  - 清理状态：临时栈容器/网络/数据卷、临时镜像、`tmp/eval/feedstock-eval-mcp`、`tmp/e2e-mcp` 均已清理；端口 `9243/9343/9344` 已释放；开发栈 `feedstock` 与人工验收 `feedstock-demo` 未触碰（保持运行）。
  - 复用/失败/安全路径实测：`--target tmp/eval/feedstock-eval-mcp` 复用模式通过（不停止/不清理目标）；`--keep` 保留现场通过；停止王强连接器后复用模式失败路径：退出码 1、目标未被修改、保留 `tmp/e2e-mcp/`（`report.json` 与日志已脱敏，无 PAT/ticket/密码/原文）、失败诊断脱敏；随后手工清理。安全拒绝：`--project-name feedstock|feedstock-demo`、`--center-port 8443|8543`、`--connector-ports 9343,9444`、`--dir tmp/acceptance`、`--target tmp/acceptance/feedstock-demo` 均退出 2，未触碰保留环境。
- 产品问题：**未发现契约/实现缺陷，未修改 `src/**`/`spec/**`，未放宽任何断言**。记录一个行为观察（非缺陷）：连接器容器刚停止、中心心跳尚未标记离线时，取票可能仍成功，MCP 直连失败返回 `mcp.connector_unreachable`；符合契约 5.5（中心 `connector.offline` 与直连失败不混用），该场景同时验证了实栈失败诊断与清理。
- 给 04/19 的要点：
  - 04 打包产物可用 `bash tests/mcp/run.sh --binary <解压后的 feedstock-mcp>` 做离线契约/协议冒烟（需 Python 3 与 openssl；不访问真实栈）。
  - 19 更新共享入口/验收文档时，建议链接 `tests/mcp/README.md` 与 `scripts/e2e-mcp.sh`，并将 MCP 专项门禁写为：`bash tests/mcp/run.sh`（离线 69 项，约 35s）+ `bash scripts/e2e-mcp.sh`（实栈约 80s，需 Docker 与 9243/9343/9344 空闲；独立临时栈，默认自清理，不重置开发栈/人工验收环境）。若纳入 `scripts/e2e.sh`，请放在集成节点并避免与开发栈端口/数据冲突。
  - 04 的 `docs/mcp.md`/`src/mcp/README.md` 目前未引用 `tests/mcp` 与 `scripts/e2e-mcp.sh`；19 可按需补充；本任务未改共享索引或任务 04 范围。
- 遗留/风险：
  - Windows 真实运行/证书信任/ACL 留给任务 17/18 平台验收；本任务在 Linux 运行真实二进制，Windows 保留设备名文件名回退已在 Linux 侧覆盖。
  - 固定超时（15s/30s/30min）与 1 GiB 默认上限未做真实耗时/大文件验证；以 `--max-download-bytes 16`、截断/流式响应与小体积覆盖同一代码路径。
  - 实栈脚本依赖 Docker 镜像构建（首次/无缓存较慢）与默认端口空闲；可用 `--dir/--project-name/--center-port/--connector-ports` 调整；`--ref` 只部署已提交内容。
  - TLS 覆盖自签 CA 信任、主机名/IP 校验、无跳过校验参数与回环/非回环行为；不覆盖系统信任库或真实部署 CA 轮换（部署/证书任务范围）。
  - 共享 HTTP 下载目录的多租户隔离不在契约范围，未覆盖。
- 无秘密：本记录、测试输出、报告与脚本均不含 PAT、ticket、密码或原文；实栈凭据为临时演示部署生成，随清理销毁。
- 合并后复测（2026-12-18 · 合并 `integration/post-acceptance-capabilities` 提交 `f419076`，含任务 04/14/15/16 变更后）：
  - `bash tests/mcp/run.sh` → `Ran 69 tests in ~33s` → `OK`（退出码 0）。
  - `bash scripts/e2e-mcp.sh` → 10/10 项通过（退出码 0；检索/详情/申请 pending/真实 ticket+L1 public 下载 SHA-256/权限边界/日志扫描 0 命中）；临时栈/镜像/部署目录/运行产物均已清理，端口 `9243/9343/9344` 释放，开发栈与人工验收环境未触碰。
