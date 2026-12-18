# 契约测试（`tests/contract/`）

校验 `spec/` 中的 OpenAPI 与 JSON Schema，并保护实现期契约补充（`User.is_admin`、`FileDetail.access_status`、`project.update`/`file.update`、`/api/v1/health`、embedding 内部契约、`X-Request-Id`）以及部署 CA 与连接器证书签发契约（`POST /api/v1/connectors/certificate/issue`、`GET /api/v1/ca`、`connector.certificate_issue`、`connector.certificate_*` 错误码和 ADR 0011）。

## 运行

```bash
# 完整门禁（Python 契约测试 + 生成物无漂移/编译 + 跨语言向量）
bash scripts/contract-check.sh

# 依赖实现（连接器 / canonical 向量）尚未合入时
CONTRACT_SKIP_IMPL=1 bash scripts/contract-check.sh
```

`scripts/contract-check.sh` 会自动创建 `tmp/contract-venv`（Python 3.12，`uv` 或 `venv`）并安装 `requirements.txt` 的固定依赖；依赖与生成缓存都在 `tmp/`，不提交。

直接运行 Python 测试（已有 venv 时）：

```bash
tmp/contract-venv/bin/python -m pytest -q tests/contract
```

## 覆盖内容

| 文件 | 覆盖 |
| --- | --- |
| `test_openapi_contract.py` | 三个 OpenAPI 3.1 文档合法性、全部 `$ref` 可解析；`/health`、`User.is_admin`、`FileDetail.access_status`、审计动作、连接器 Problem 响应 |
| `test_connector_certificate_contract.py` | 证书签发/CA 下载接口形状与认证边界、SAN 语法/数量上限、指纹 = 叶子证书 DER 的 SHA-256、错误/状态码约定、ADR 0011 固定配置项与信任引导、认证文档同步 |
| `test_json_schemas.py` | 所有 `spec/schemas/*.json` 的 2020-12 元校验、正/负例夹具、边界值（批量/文本长度/tags/page_size/证书 SAN 与 PEM 格式） |
| `test_snapshot_vectors.py` | `spec/fixtures/snapshot-hash-v1.json` 的规范化、JCS、SHA-256 独立重算；乱序稳定性；与 `canonicalization.md` 一致 |
| `test_problem_and_errors.py` | `spec/errors.md` 的 problem 示例与错误码表一致性；证书错误码（503/422）与 SAN 字段定位；错误体不含敏感字段 |
| `test_audit_actions.py` | `audit-actions.md`、`audit-event.json`、`/audit/query` 三处动作枚举完全一致；`connector.certificate_issue` 的 allow/deny 与 resource 约定 |
| `test_embedding_contract.py` | embedding API 仅内部/无认证；请求/响应/健康字段集合、错误码与跨字段语义（等长、维度、L2 归一化、不回显文本） |
| `test_contract_docs.py` | `spec/README.md`、版本文档、设计文档与 `scripts/contract-check.sh` 入口约定 |
| `test_sdk_artifacts.py` | `src/sdk/` 生成物包含新契约字段与证书类型/动作枚举；生成工具版本固定；README/package.json/Go 模块与忽略规则 |

## 夹具布局

`fixtures/positive/<schema>/<case>.json` 必须通过对应 schema；`fixtures/negative/<schema>/<case>.json` 必须被拒绝。`<schema>` 为 `spec/schemas/<schema>.json` 的文件名（不带 `.json`），或中心 OpenAPI 内联 schema 的别名：`center-user`（`User`）、`center-filedetail`（`FileDetail`）、`center-health`（`HealthResponse`）。

`tests/contract/test_json_schemas.py` 会自动发现夹具，并要求每个 schema（含三个中心内联 schema）至少各有 1 个正例与 1 个负例；新增 schema 或 fixture 目录需要同步更新 `EXPECTED_SCHEMAS` 或 `CENTER_INLINE_SCHEMAS`。

## 注意

- 期望值来自 `spec/` 与固定向量，不在测试里复制实现逻辑；快照向量的 Python 重算是独立实现，Go/TS 侧由 `scripts/contract-check.sh` 第 3 步执行。
- Embedding 响应的 `vectors` 与 `texts` 等长、每维等于 `dimension` 且 L2 归一化无法用 JSON Schema 单独表达，由 `test_embedding_contract.py` 的跨字段检查与实现测试共同保证。
- 生成物不要手工修改：修改 `spec/` 后在 `src/sdk` 执行 `npm run gen`，详见 `src/sdk/README.md`。
