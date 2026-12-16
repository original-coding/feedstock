# Embedding 服务：实现约束与验收

[返回技术设计](../README.md)

## 1. 职责

feedstock 自有的语义向量服务，负责：

- 接收来自中心的文本批量请求，返回向量和模型信息。
- 加载、运行和替换 embedding 模型；记录模型 ID、版本和向量维度。
- 提供健康检查，暴露内部 HTTP 接口供中心调用。

它不保存业务数据、不做检索裁决、不做授权，也不依赖模型网关或其他系统。中心负责索引和检索，embedding 服务是无状态推理组件。

内部 HTTP 契约见 [spec/openapi/embedding-v1.yaml](../../../spec/openapi/embedding-v1.yaml)：`GET /healthz` 与 `POST /v1/embed`，仅内部网络访问、无认证，不对外暴露，也不经中心 API 网关暴露。

## 2. 已确认实现

- MVP 不依赖模型网关或外部 embedding 服务；feedstock 自己提供模型。
- 服务用 Python 3.12 + FastAPI + uvicorn + `fastembed` 实现，作为独立容器与中心放在同一套 Compose 中，中心通过内部 HTTP 调用。
- 实现位于 `src/embedding/`，由独立 ticket 负责；中心只消费契约接口。
- MVP 默认模型为 `BAAI/bge-small-zh-v1.5`（512 维、L2 归一化；`model_id` 默认 `BAAI/bge-small-zh-v1.5`、`model_version` 默认 `bge-small-zh-v1.5-1`，可由环境变量覆盖）。模型对比与评测由 embedding 服务实现产出（`docs/embedding-eval.md`），结论默认为 bge-small-zh；真实业务语料验收未完成。模型版本随索引记录；更换模型或版本需重置数据卷并重新接入，当前向量加载只认当前模型版本，不混用其他模型/版本的向量；不保留旧数据兼容。
- 服务不反向依赖中心业务库；不得记录请求文本、原文或未脱敏个人信息到日志，错误 detail 不回显文本。
- MVP 以 CPU 运行、优先简单部署；模型加载在启动时完成，加载完成前 `/healthz` 返回 `503 service.unavailable`。批量上限 64 条、每项文本上限 4096 字符按契约执行；模型/运行时与资源需求由部署配置决定。

详见 [ADR-0008](../../adr/0008-feedstock-own-embedding-service.md)。

## 3. 功能验收方式

| 验收项 | 方式 | 通过标准 |
| --- | --- | --- |
| 内部接口 | 契约测试（`spec/openapi/embedding-v1.yaml`、`tests/contract/`） | 输入文本、批量、模型信息、错误字段和超时语义符合契约；`/healthz` 就绪/未就绪语义正确 |
| 向量正确性 | 固定输入与模型版本 | 返回维度、L2 归一化、距离度量符合约定；模型变更可识别 |
| 模型版本 | 集成测试 | 索引记录模型 ID/版本；模型更换需重置数据卷并重新接入，检索只加载当前模型版本向量 |
| 功能集成 | 中心 + 测试替身 | 非质量类集成测试可使用确定性向量替身；不依赖真实模型速度 |
| 质量评估 | 公开中文检索基准、固定回归用例、真实业务语料（人工验收时由使用方提供） | 按约定评测指标和版本记录；没有真实语料时不能宣称领域验收通过 |
| 替换与重置 | 选两个候选模型做对比 | 选定后确认重置/重新接入流程和验收；不混用其他模型/版本的向量，不保留旧数据兼容 |
| 日志与最小披露 | 日志检查 | 不出现请求文本、原文、凭据或未脱敏个人信息 |

模型对比至少覆盖：中文语义召回、同义/简称/英文标识符查询、延迟与资源占用、部署复杂度、许可证与分发方式。

## 4. 当前确定项与遗留

已确定：

- MVP 默认模型 `BAAI/bge-small-zh-v1.5`，运行时 Python + FastAPI + uvicorn + `fastembed`；确定性后端仅用于测试。
- 内部接口与字段已在 `spec/openapi/embedding-v1.yaml` 及 `spec/schemas/embedding-*.json` 落定：仅内部网络、无认证；批量 1..64、每项文本 1..4096 字符；错误使用 `application/problem+json`（`validation.failed` 422、`service.unavailable` 503、`internal.error` 500）。
- 启动时加载模型，`/healthz` 在模型就绪前返回 503；中心客户端超时由中心配置 `EmbeddingTimeout` 控制。

遗留：

- 真实业务语料上的召回/延迟评测需在使用方提供语料后补做；当前评测结论只代表固定回归集。
- CPU/GPU 资源配额与生产规模的超时/批大小调优在部署验收时确认。
