# 系统技术选项与验收

[返回技术设计](../README.md)

本目录按 feedstock MVP 的工作流记录实现约束、各系统验收方式和待验证事项。架构取舍以 [ADR](../../adr/) 为准。

| 系统 | 文档 | 范围 |
| --- | --- | --- |
| 契约 | [contract.md](contract.md) | OpenAPI/JSON Schema、规范化、版本预留、生成客户端和契约测试 |
| 检索中心 | [center.md](center.md) | 身份、授权、目录、检索、ticket、审计和连接器管理 |
| 连接器 | [connector.md](connector.md) | 本机快照、原文存储、宿主机 agent CLI（接入/下载）、内嵌本地 MCP（5 工具）、状态上报、ticket 核销和取数 |
| Embedding | [embedding.md](embedding.md) | 自有模型推理服务、模型版本与评测 |
| Web | [web.md](web.md) | 管理与发现界面、浏览器下载和会话 |
| 平台 | [platform.md](platform.md) | Compose、本地验证脚本、E2E 和部署 |

跨系统的验收层级、夹具、追踪矩阵和待验证项见 [功能验收方式](../acceptance.md)。
