Status: ready-for-agent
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
