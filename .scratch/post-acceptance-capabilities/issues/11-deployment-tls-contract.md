Status: ready-for-agent
Type: task
Area: deployment
Blocked by: none
Write scope: `spec/openapi/center-v1.yaml`, `spec/schemas/connector-certificate-*.json`, `spec/errors.md`, `spec/audit-actions.md`, `spec/auth.md`, `src/sdk/**`（生成物）, `docs/adr/0011-deployment-ca-and-connector-enrollment.md`

# 11 部署证书信任模型与签发契约

## 背景

连接器终端配置需要自动完成 TLS，而浏览器/客户端直连连接器取数需要统一信任根。当前仓库只有开发固定测试 CA，中心也没有连接器证书签发能力。先固定部署 CA、证书签发接口和错误/审计契约，供中心实现与连接器安装器使用。

## 范围（默认方案，详见 spec 第 6.1 节）

- 在 `spec/openapi/center-v1.yaml` 新增受认证接口（建议 `POST /api/v1/connectors/certificate/issue?connector_id=<uuid>`）：
  - 仅连接器所有者或管理员可调用；主体仍是当前用户，不接受客户端自报角色；
  - 请求包含 `schema_version`、`public_key_pem`（SPKI）、`subject_alt_names`（DNS/IP，数量和格式受限）；
  - SAN 不能任意签发：契约/配置必须限定允许的部署域名后缀、网段/来源 IP 与 loopback，禁止中心自身主机名/IP 和保留名，并说明部署 CA 的 name constraints 方案；需要任意域名或无法验证控制权的域名时走组织 CA；
  - 响应包含 `schema_version`、`certificate_pem`、`ca_certificate_pem`、`fingerprint_sha256`、`expires_at`；
  - 服务端使用部署 CA 签发 TLS 服务器证书（serverAuth，非 CA），有效期由部署配置决定；不存储私钥/证书或提供吊销；该接口既供连接器 setup 自动调用，也允许后台/脚本以当前用户身份手动为连接器签发（输入本机生成的公钥和 SAN，作为可选兼容路径）；
  - CA 未配置/未启用时明确返回错误（建议新增 `connector.certificate_unavailable`，HTTP 状态与 code 在本任务定稿），不得静默签发或降级。
- 新增公开 CA 下载接口（建议 `GET /api/v1/ca`，无认证，返回部署 CA/信任链 PEM，不返回私钥、不做秘密输出）；供连接器 setup、MCP 和内部工具获取信任锚。契约要说明这是公开证书、非秘密，不写审计或按最小审计处理。
- 新增对应 JSON Schema；新增审计动作（建议 `connector.certificate_issue`，成功 allow/失败 deny，resource connector）并同步 `spec/audit-actions.md` 与事件 schema/枚举；如有字段/枚举变化同步错误码与认证文档。
- 写 ADR：自签部署 CA 模式 vs 组织 CA 模式、中心持有 CA 私钥的边界、无 CRL/OCSP、是否启用签发由部署配置决定；默认方案需可替换。
- 重新生成 `src/sdk` 生成物并确保无漂移；更新契约测试（schema 正/负例、OpenAPI 校验）以覆盖新接口。
- 不编辑 `spec/README.md`（任务 19 接入索引）；不改业务权限/审批规则。

## 验收

- 契约字段、状态、错误、审计动作和 SDK 生成物一致；`bash scripts/contract-check.sh` 通过。
- 明确认证、所有权、SAN 范围校验（不是只校验字符串格式）、有效期/轮换和“未启用时拒绝”的行为；没有新增客户端权限声明。
- ADR 只保留最终决策和约束，不写过程历史。
- 中心实现（12）、证书脚本（13）、安装器（14/15）可按此契约并行开发。
- 本轮验收以自动签发路径为准；后台手动签发/组织 CA 预签证书为可选兼容，不作为必做项。

## 验证

- 运行契约测试/生成物无漂移检查；OpenAPI 引用可解析。记录命令与结果。
