# 版本与兼容边界

> 状态：草案，待评审 · 2026-12-15

## 1. 当前版本

| 对象 | v1 取值 |
| --- | --- |
| 中心 HTTP API | 路径前缀 `/api/v1` |
| 连接器本机 API | 路径前缀 `/v1` |
| Embedding 内部 API | 路径前缀 `/v1`（仅 `POST /v1/embed`；健康检查为 `/healthz`） |
| 跨组件/持久化 payload | `schema_version: "1"`（快照、检索结果、审计事件、ticket、心跳、核销、接入结果、embedding 请求/响应） |
| 快照 hash | `snapshot_hash_algorithm: "sha256-jcs-v1"` |

中心 `/api/v1/health` 与 embedding `/healthz` 是运维探针，不携带 `schema_version`。Embedding 服务契约见 `openapi/embedding-v1.yaml`（仅内部网络、无认证）。

`/v1` 只表示当前实现范围，不代表已承诺长期兼容多个主版本。

## 2. v1 行为

- 跨组件/持久化 payload 中带版本字段的，客户端必须发送 `schema_version`；当前只接受 `"1"`。普通 REST 资源对象由 URL 的 `v1` 版本化，不在每个资源对象中重复版本字段。
- 服务端遇到不支持的 API 主版本时返回版本错误，不按其他版本规则猜测处理。
- 服务端遇到不支持的 `schema_version` 时返回 `422 version.unsupported`，不静默降级。
- 服务端遇到不支持的 `snapshot_hash_algorithm` 时拒绝接入，不尝试用其他算法验证。
- 当前不提供 v1 以外的兼容层、迁移器或旧客户端支持窗口；这些在引入 v2 时另行设计。

## 3. 未来变更

后续如发生以下变化，属于破坏性变更，需要新主版本或新的算法标识，并由 ADR 记录：

- 删除字段、改变字段语义或必填性。
- 改变规范化规则或快照 hash 算法。
- 改变 token 主体、凭据动作或权限裁决语义。
- 改变资源身份规则或审计边界。

新增可选字段、补充不影响语义的错误码和说明性字段可以作为同主版本的增量变更。

## 4. 生成物

契约变更必须同批更新：

- JSON Schema 和 OpenAPI。
- Go/TypeScript 生成客户端或类型。
- 示例和固定测试向量。
- 契约测试及需要的兼容性测试。

在工具链引入前，先生成物以手工评审和固定向量检查为准；引入工具链后由本地命令验证生成物无漂移。
