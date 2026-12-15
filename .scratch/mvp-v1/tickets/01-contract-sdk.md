# T01 契约补充、生成物与契约测试

> Status: done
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

## Comments

### 2026-12-15 · T01 implementer（`impl-contract`）

- 分支：`t01-contract-sdk`（worktree `.worktrees/01-contract-sdk`，基于 `integration/mvp-v1` `700e95e`）
- 实现提交：`22daf42ac6ba0ece1a8164f0a192d86695d004f0`（`feat(contract): 补充实现期契约、SDK 生成物与契约测试`）；本 ticket 状态/报告随后单独提交。
- 状态：done

#### 交付摘要

- `spec/`：`User` 必填 `is_admin`；`FileDetail` 必填 `access_status`（`owner/direct/granted/pending/requestable`）；`project.update`/`file.update` 同步写入 `audit-actions.md`、`audit-event.json` 与 `/audit/query` 枚举；`GET /api/v1/health`（无认证，`200 {"status":"ok"}` / `503` Problem，`HealthResponse` 组件）；新增 `spec/openapi/embedding-v1.yaml` 与 `embedding-request.json`、`embedding-response.json`、`embedding-health.json`；`X-Request-Id`（`^[A-Za-z0-9_.-]{1,128}$`、回显、用于 problem `request_id`/`instance`）、健康检查运维用途、embedding 仅内部网络/无认证写入 `spec/README.md`；`versioning.md` 补充 embedding 版本字段。
- 文档：`docs/design/systems/contract.md`、`embedding.md` 将已确定的实现期事实（默认 `BAAI/bge-small-zh-v1.5`、内部接口、契约细节）从“待评审/待确认”更新为 v1 实现基线；未改 `docs/current.md` 与 ADR。
- 生成物：`src/sdk/ts/{center,connector}.d.ts`（`openapi-typescript@7.13.0`，直接读取 3.1）；`src/sdk/go/{center,connector}/types.gen.go`（`oapi-codegen@v2.4.1`）；`src/sdk/go/go.mod`+`go.sum`（独立模块）与 `src/sdk/README.md`；`src/sdk/scripts/gen.mjs` 提供 `npm run gen` / `npm run check`；`src/sdk/package.json` 固定 `openapi-typescript@7.13.0`、`typescript@5.9.3`、`yaml@2.9.1`。
- 契约测试：`tests/contract/` 共 210 个 pytest 用例；135 个正/负例 JSON 夹具覆盖全部 `spec/schemas/*.json` 与中心内联 `User`/`FileDetail`/`HealthResponse`；OpenAPI 3.1 校验、全部 `$ref` 解析、problem 示例与错误码表一致性、Python 独立重算快照向量、embedding 跨字段语义（等长/维度/L2/不回显文本）与三处审计动作枚举一致性。
- 入口：`scripts/contract-check.sh`（可执行、`set -euo pipefail`、自动 source 工具链、自动建 `tmp/contract-venv` 与 `npm ci`）；`tests/contract/README.md` 说明用法与夹具布局。

#### 生成工具版本与命令

- TS：`openapi-typescript@7.13.0`（Node 22；`npm --prefix src/sdk ci` 后 `npm run gen`）；`typescript@5.9.3` 做 `tsc --noEmit --strict`。
- Go：`oapi-codegen@v2.4.1`（`go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.4.1`）。该版本不支持 OpenAPI 3.1，也无法解析外部 `$ref` + `$defs`（`unexpected reference depth`），按 ticket 允许的最小生成脚本回退：`src/sdk/scripts/bundle-openapi.mjs` 将 3.1 确定性打包为 3.0.3（外部 JSON Schema 内联、`$defs` 展平为命名组件、`const`→单值 `enum`；仅用于 Go 生成，`spec/` 保持 3.1），再生成 types。打包产物写 `tmp/sdk-gen/`，不提交。
- 无漂移：`npm run check` 重新生成到 `tmp/sdk-gen/` 与提交物逐字节比较（手工改文件已验证会失败并列出路径）；`go build ./...`、`npm run typecheck`、`gofmt` 均通过。
- Python：`requirements.txt` 固定 `pytest==9.2.0`、`jsonschema==4.26.0`、`openapi-spec-validator==0.9.0`、`PyYAML==6.0.5`、`rfc8785==0.1.4`、`rfc3339-validator==0.1.4`；运行于 `tmp/contract-venv`（Python 3.12，`uv`；不入库）。

#### 测试命令与结果（本分支）

- `CONTRACT_SKIP_IMPL=1 bash scripts/contract-check.sh`：**通过**
  - Python 契约测试：`210 passed in 6.41s`
  - 生成物：`generated SDK artifacts are up to date (openapi-typescript 7.13.0, oapi-codegen v2.4.1)`；`tsc --noEmit` 与 `go build ./...` 通过
  - 第 3 步因 T03/T05 尚未合入按开关跳过（仅跑前半部分）。
- `bash scripts/contract-check.sh`（不跳过）：前两步通过，第 3 步按约定清晰失败：`ERROR: 未找到 T05 的 src/core/canonical/；若依赖尚未合入，请设置 CONTRACT_SKIP_IMPL=1 ...`（exit 1），未静默通过。
- 单独：`tmp/contract-venv/bin/python -m pytest -q tests/contract` → `210 passed`；`cd src/sdk && npm run check && npm run typecheck`；`cd src/sdk/go && go build ./...`。
- 负例覆盖：空文件列表、L3/L4、错误 content/snapshot hash、额外字段、错误 `schema_version`/算法、非法路径/项目名、超限 tags、embedding 批量/文本/维度/向量形状等均被拒绝；`errors.md` problem 示例与错误码表一致。
- 提交后 `git status --porcelain` 干净（含本 ticket 更新提交）。

#### 与 notes/ticket 的偏差与补充

1. `HealthResponse` 作为 `center-v1.yaml` 内联组件（未新增 `health.json`）；`503` 复用 `Problem`，与 notes 第 2 节第 4 条一致。中心 200 结构严格为 `{"status":"ok"}`。
2. 为让 `oapi-codegen` 生成强类型枚举，给 `spec/schemas/*.json` 中 `enum`/`const` 字段显式补了 `type: "string"`（纯显式化、语义不变；全部正/负例与三端生成已验证）。`center-v1.yaml` 的对应 `enum`/`const` 也补了 `type: string`。
3. Go 生成物放在独立模块 `src/sdk/go`（`module github.com/original-coding/feedstock/src/sdk/go`，依赖 `github.com/oapi-codegen/runtime v1.1.1`），不修改根 `go.mod`（T04 范围），因此本分支即可 `go build ./...`；根 `go test ./...` 不会遍历嵌套模块；生成物为 `center`/`connector` 两个仅含 types 的包（未生成 server/client 调用代码）。
4. `embedding-response` 的 `vectors` 与 `texts` 等长、每维等于 `dimension`、L2 归一化无法仅靠 JSON Schema 表达：schema 约束形状/边界，`tests/contract/test_embedding_contract.py` 用跨字段断言校验，T02 实现测试须覆盖；`embedding-health` 按 notes 不带 `schema_version`（`/healthz` 为运维探针）；`/healthz` 未就绪返回 503 `service.unavailable`（Problem）。
5. `X-Request-Id` 按要求写入 `spec/README.md` 基本约定，未在 OpenAPI 每个 operation 上添加 header 定义（notes 只要求 README；由 T04/T03 实现并测试）。
6. 审计动作 `project.update`/`file.update` 的触发描述区分 owner/admin 与管理者权限边界（管理者不能改 discoverability）；三处枚举顺序与内容完全一致。
7. 未新增业务错误码；未改业务实现、根 `go.mod`、`docs/current.md` 与 ADR。

#### 遗留 / 合并后待办

- 合并 T03/T05 后必须去掉 `CONTRACT_SKIP_IMPL` 跑全量 `bash scripts/contract-check.sh`，确认 `go test ./src/core/canonical/` 与 `(cd src/connector && npm test)` 全绿；连接器缺依赖时脚本会先 `npm ci`。
- 根 `go.mod` 合并后，`src/sdk/go` 仍为独立模块；若希望 SDK 纳入根模块，需另开 ticket 处理依赖合并（本 ticket 不改根 `go.mod`）。
- T02 真实 embedding 实现、T04 `X-Request-Id`/health、T05 `access_status`、T06/T08 使用新字段/审计动作均由各 ticket 实现；本 ticket 只负责契约、生成物与契约测试。
- 真实业务语料上的 embedding 质量验收仍为遗留（另见 `docs/design/systems/embedding.md` 第 4 节）。
