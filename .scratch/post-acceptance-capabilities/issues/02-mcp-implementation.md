Status: ready-for-agent
Type: task
Area: agent-access
Blocked by: 01
Write scope: `src/mcp/**`, `src/cmd/feedstock-mcp/**`, `go.mod`, `go.sum`

# 02 MCP 服务实现（stdio + Streamable HTTP）

## 背景

按任务 01 的契约实现独立 MCP 进程。目标不是再写一套检索/授权逻辑，而是把中心 HTTP API 和连接器取数流程封装为 agent 可用工具。

## 范围

- 新增 `src/cmd/feedstock-mcp` 入口和 `src/mcp` 包（或等价结构），实现：
  - JSON-RPC 2.0/MCP 初始化、capabilities、`tools/list`、`tools/call`、`ping`、通知处理；
  - stdio 模式：newline-delimited JSON-RPC，日志只能写 stderr；
  - Streamable HTTP 模式：POST MCP 消息；按契约支持会话/协议版本或返回规范允许的无状态响应；支持 GET/DELETE 时遵守 MCP 规范，不支持时明确返回允许的状态；
  - 四个工具及其输入校验、中心 API 调用、结果组装、错误映射。
- 中心客户端：
  - 读取 `FEEDSTOCK_CENTER_URL`、PAT（环境变量/文件）、CA 文件（环境变量/启动参数）等配置；
  - 只通过公开 HTTP API 调用检索、项目详情、授权申请、取票；不得直连 DB；
  - 取票后直连 `connector_url`，使用 ticket，流式写临时文件，校验 `file_hash`（以及响应头 hash，若存在），原子落盘；
  - 下载目录必须由显式配置指定，禁止目录穿越；失败和校验不匹配时清理临时文件。
- 支持 `--help`、`--version`、基本配置/参数校验；不把 PAT、ticket、响应原文写入日志或错误文本。
- 不新增中心端点、不修改现有业务逻辑；不在 MCP 内做权限判断或审批。

## 验收

- 二进制可在 Linux 构建并启动；stdio 下完成 initialize → tools/list → 工具调用；HTTP 模式可用 bearer 认证。
- 搜索、详情、申请、下载四个工具均可用；下载结果保存路径、大小、hash 正确，错误 hash 必须失败。
- 中心错误码、request_id 和 HTTP 状态映射到 MCP 工具错误；不泄露内部细节。
- `go build ./...` 通过；如新增模块依赖，在 issue 说明用途和替代方案（优先标准库）。
- 结束时不止实现“能返回文本”：按契约保留溯源字段和访问状态。

## 验证

- 先做面向 fake 中心/连接器的包内测试或临时运行验证，完整跨栈验证由任务 03 负责。
- 检查 stdout 不包含日志；检查错误路径不包含 secret 字面量。
