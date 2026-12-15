# T01 契约补充、生成物与契约测试

> Status: ready-for-agent
> Blocked by: 无
> Branch: `t01-contract-sdk`（worktree `.worktrees/01-contract-sdk`，从 `integration/mvp-v1` 创建）
> 写入范围：`spec/`、`src/sdk/`、`tests/contract/`、`scripts/contract-check.sh`、`src/sdk/package.json` 等生成工具配置；不改业务实现。

## 背景与指针

- 先读：`notes/implementation.md` 第 0、2 节；`spec/README.md`、`spec/openapi/center-v1.yaml`、`spec/openapi/connector-v1.yaml`、`spec/schemas/*`、`spec/errors.md`、`spec/audit-actions.md`。
- 现状：`spec/` 已是 v1 草案，但缺实现期补充（`User.is_admin`、`FileDetail.access_status`、`project.update`/`file.update` 审计动作、`/api/v1/health`、embedding 内部契约）与契约测试/生成物。

## 交付物

1. `spec/` 增补（同批更新文档、schema、OpenAPI、示例/测试）：
   - `User` 增加必填 `is_admin: boolean`（OpenAPI `User` schema 与所有相关响应一致）。
   - `FileDetail` 增加必填 `access_status` 枚举（`owner/direct/granted/pending/requestable`）。
   - 审计动作新增 `project.update`、`file.update`：`spec/audit-actions.md`、`spec/schemas/audit-event.json` 枚举、`center-v1.yaml` `/audit/query` 的 action 枚举。
   - `GET /api/v1/health` → `200 {"status":"ok"}`（无认证），加入 `center-v1.yaml`，并在 `spec/README.md` 说明其运维用途。
   - Embedding 内部契约：新增 `spec/openapi/embedding-v1.yaml`、`spec/schemas/embedding-request.json`、`embedding-response.json`、`embedding-health.json`，字段与语义严格按 `notes/implementation.md` 第 2 节第 5 条与第 5 节；`spec/README.md` 增加入口并注明仅内部网络、无认证。
   - `X-Request-Id` 约定写入 `spec/README.md`。
   - 更新 `docs/design/systems/contract.md` 与 `docs/design/systems/embedding.md` 中“待确认”的相应表述（若已由本次实现确定：模型默认 bge-small-zh、内部接口）。
2. 生成物（提交进仓库、可重复生成、无漂移检查）：
   - `src/sdk/ts/`：由 `openapi-typescript` 生成中心与连接器类型（`center.d.ts`、`connector.d.ts` 或等价），附 `src/sdk/package.json`、生成脚本与 README。
   - `src/sdk/go/`：由 `oapi-codegen` 生成中心/连接器类型（至少 types）。若工具对 OpenAPI 3.1/外部 `$ref` 不兼容，使用可重复的最小生成脚本并在 README/Comments 说明；生成物必须可 `go build`。
   - `src/sdk/README.md`：说明生成命令、工具版本、无漂移检查。
3. 契约测试（`tests/contract/`）：
   - Python pytest（`requirements.txt` 固定依赖；用 `uv venv` 或 `python3 -m venv` 可装）：用 `openapi-spec-validator` 校验两个 OpenAPI + embedding OpenAPI；用 `jsonschema`（2020-12）校验所有 schema 及正/负例（快照清单、接入请求/结果、problem、search-result、audit-event、ticket、ticket 核销、heartbeat、embedding 请求/响应/健康）；验证 problem 示例；验证固定快照向量结构（canonical_json 与 hash 一致，可用 Python 实现或 `rfc8785`）。
   - 跨语言向量入口：校验 `spec/fixtures/snapshot-hash-v1.json` 在 Go 中心实现（T05 提供 `go test ./tests/center -run TestSnapshotHashVectors` 或等价）与 TS 连接器实现（T03 的 `npm test`）中通过；`scripts/contract-check.sh` 统一编排：Python 契约测试 + `go test` 向量 + 连接器向量测试 + 生成物无漂移检查。脚本在依赖 ticket 合并前允许对缺失目标给出清晰失败；合并后必须全绿。
   - 可选：校验 OpenAPI 中引用的 schema 文件全部存在、错误码表与 problem 示例一致。
4. `scripts/contract-check.sh`（可执行，`set -euo pipefail`，source 环境见 `notes` 第 0 节；不把 venv 提交进仓库，放 `tmp/`）。
5. 在 `## Comments` 记录：生成工具版本与命令、任何对 spec 的偏差/补充、测试结果。

## 验收

- `bash scripts/contract-check.sh`（在依赖合入后）全绿；至少 Python 契约测试与生成物无漂移在本 ticket 内全绿。
- 所有修改的 schema/OpenAPI 互相引用可解析；负例（空文件列表、L3/L4、错误 hash、额外字段、错误 schema_version 等）被 schema/测试拒绝。
- 生成的 Go/TS 产物与源契约一致，重新生成不产生 diff。
- 不修改业务实现目录；不动 `docs/current.md` 与 ADR（除非发现事实错误，先在 Comments 说明）。

## 完成后

- 更新 ticket `Status: done`，Comments 写分支/提交/测试输出/遗留；合并由 lead 指派 merger 执行。
