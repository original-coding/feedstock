# feedstock SDK 生成物

`src/sdk/` 保存由 `spec/` 契约生成的调用方类型，**不要手工修改生成物**。`spec/` 是唯一事实源；修改契约后必须重新生成并提交。

## 1. 生成物

| 路径 | 内容 | 生成器 |
| --- | --- | --- |
| `ts/center.d.ts` | 中心 API（`spec/openapi/center-v1.yaml`）的 TypeScript 路径、请求/响应与共享 schema 类型 | `openapi-typescript` 7.13.0 |
| `ts/connector.d.ts` | 连接器本机 API（`spec/openapi/connector-v1.yaml`）的 TypeScript 类型 | `openapi-typescript` 7.13.0 |
| `go/center/types.gen.go` | 中心 API 的 Go 类型（含 `User.IsAdmin`、`FileDetail.AccessStatus`、`HealthResponse`、审计动作枚举等） | `oapi-codegen` v2.4.1 |
| `go/connector/types.gen.go` | 连接器本机 API 的 Go 类型（`IngestRequest`、`IngestResult`、`Problem` 等） | `oapi-codegen` v2.4.1 |

说明：

- TypeScript 产物包含 `paths`、`components` 与 `operations`，可直接用于类型化客户端。
- Go 产物只生成类型（`-generate types`），不生成服务端/客户端调用代码；Go 模块位于 `src/sdk/go`，是独立模块（`module github.com/original-coding/feedstock/src/sdk/go`），不加入根模块的 `go test ./...`，用 `cd src/sdk/go && go build ./...` 单独编译。
- 生成物使用 `spec/` 中的共享 JSON Schema（`spec/schemas/*.json`），不是手抄副本。

## 2. 工具与版本

| 工具 | 版本 | 用途 |
| --- | --- | --- |
| `openapi-typescript` | 7.13.0 | 读取 OpenAPI 3.1，生成 `ts/*.d.ts` |
| `typescript` | 5.9.3 | 对生成物做 `tsc --noEmit --strict` 类型检查 |
| `yaml` | 2.9.1 | 为 Go 生成打包 OpenAPI（`scripts/bundle-openapi.mjs`） |
| `oapi-codegen` | v2.4.1 | 从打包后的 3.0.3 文档生成 Go 类型 |

版本固定在 `package.json` 与 `package-lock.json` 中；`oapi-codegen` 由 `go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.4.1` 调用（可用环境变量 `OAPI_CODEGEN` 覆盖为本地二进制）。

### Go 生成前的打包（工具兼容回退）

`oapi-codegen` v2.4.1 不支持 OpenAPI 3.1，也无法解析 `spec/` 中“OpenAPI 组件 → 外部 JSON Schema 文件 → `$defs`”的引用（会报 `unexpected reference depth`），因此不能直接读取 `spec/openapi/*.yaml`。`scripts/bundle-openapi.mjs` 先做确定性的兼容打包，再交给 `oapi-codegen`：

- OpenAPI 版本标记从 3.1.0 改为 3.0.3（仅用于生成；`spec/` 保持 3.1）。
- 外部 `$ref: ../schemas/<name>.json` 内联为 `components.schemas` 组件；`$defs` 展平为 `<Component><Def>` 命名组件并重写引用（如 `SearchPageMatchedFile`、`SnapshotManifestProject`）。
- OpenAPI 3.1 的 `const` 转为单值 `enum`；`enum` 补齐字符串 `type`（`spec/` 中已显式声明）。
- 打包结果写到 `tmp/.sdk-gen/<name>.bundled.json`（不提交）；生成前校验所有残留 `$ref` 都指向 `#/components/...`，遇到不支持的远程引用或未解析引用会直接失败。

TypeScript 侧不需要打包，`openapi-typescript` 直接读取 OpenAPI 3.1 与外部 schema。

## 3. 生成与无漂移检查

```bash
# 1) 安装生成依赖（node_modules 不入库）
cd src/sdk
bash ../../scripts/run.sh npm ci

# 2) 重新生成全部产物
bash ../../scripts/run.sh npm run gen

# 3) 校验生成物与 spec/ 无漂移（生成到 tmp/ 后逐字节比较，不修改工作区）
bash ../../scripts/run.sh npm run check

# 4) 编译检查
bash ../../scripts/run.sh npm run typecheck
(cd go && bash ../../../scripts/run.sh go build ./...)
```

- `npm run gen`：调用 `scripts/gen.mjs`，写入 `ts/*.d.ts` 与 `go/*/types.gen.go`。
- `npm run check`：同一脚本加 `--check`，在 `tmp/.sdk-gen/` 重新生成并比较；任何文件不一致会列出路径并以非零退出，提示运行 `npm run gen`。
- 统一入口：仓库根执行 `bash scripts/contract-check.sh`，其中包含 `npm run check`、`npm run typecheck`、`cd src/sdk/go && go build ./...`，以及 Python 契约测试与跨语言快照向量测试。
- `src/sdk/go/go.mod`/`go.sum` 是手写维护的模块文件（不属于生成物）；生成脚本只写 `types.gen.go`。
- 重新生成需要 Go 工具链与 npm 依赖；若 `go run ...@v2.4.1` 首次下载失败，先确认已 `source` 上面的环境（`GOPROXY=https://goproxy.cn,direct`）。
