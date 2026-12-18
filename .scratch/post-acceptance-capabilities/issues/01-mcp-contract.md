Status: ready-for-agent
Type: task
Area: agent-access
Blocked by: none
Write scope: `spec/mcp/**`, `docs/adr/0010-mcp-surface.md`

# 01 MCP 工具契约与安全边界

## 背景

需要新增检索、项目详情、授权申请和原文下载的 MCP 表面，但当前 `spec/`、`docs/design/` 与 `docs/backlog.md` 都明确没有 MCP 契约。先固定协议、工具、认证、错误和下载安全边界，后续实现按契约落地。

## 范围

- 在 `spec/mcp/` 写 MCP 表面契约（README + 机器可校验的工具定义/示例，具体文件形式自定），至少覆盖：
  - 传输：stdio 与 Streamable HTTP；HTTP 的 `Authorization: Bearer <PAT>`；stdio 的 PAT 来源；启动参数/环境变量约定；
  - 工具：`feedstock_search_projects`、`feedstock_get_project`、`feedstock_request_access`、`feedstock_download_file`；
  - 工具输入/输出结构、可选参数、默认值、错误映射（中心 problem+json → MCP 工具错误）、`request_id`；
  - 结果必须保留的溯源字段（连接器、路径、hash、时效/在线状态、密级/可见性/访问状态）；
  - 下载安全：目录约束、防目录穿越、临时文件+校验+原子重命名、hash 校验、权限、失败清理；
  - 认证与最小披露：不记录 PAT/ticket/原文，stdout 仅协议消息，HTTP 非回环必须使用 HTTPS 与 CA 信任；
  - MCP 协议版本/能力协商与工具列表的版本策略。
- 写 `docs/adr/0010-mcp-surface.md`：记录独立 agent 侧进程、直连连接器、中心不代理原文、stdio/HTTP 两种形态、工具边界与不做治理 MCP 的决策。
- 不新增中心 API；不增加业务权限、角色或审计动作。调用失败沿用中心错误码。
- 不要编辑 `spec/README.md` 等共享索引，任务 19 统一接入；但契约文件本身必须可独立发现。

## 验收

- 契约明确到可以直接实现：工具名称、参数、返回值、错误、鉴权、传输、下载路径和包内容均有唯一约定。
- 与 `docs/current.md`、`spec/` 现有错误/审计/认证约定一致；没有泄露敏感数据或绕过服务端裁决的设计。
- 明确不做：治理 MCP、检索 CLI、代他人操作、客户端自报权限、中心代理原文、默认跳过 TLS 校验。
- ADR 只记录当前最终决策，不写过程历史。

## 验证

- 人工对照现有 API 契约检查每个工具所需字段和调用端点；复杂入参可先写示例 JSON 并校验字段名。
- 若在 `spec/` 增加机器可读 schema，确保结构可被后续契约测试读取；不要求本任务实现 MCP。
