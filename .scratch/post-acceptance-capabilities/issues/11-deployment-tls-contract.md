Status: done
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

## Comments

### 交付信息

- 分支：`t11-tls-contract`
- 实现提交：`4c70914`（`feat(contract): 固定部署 CA 与连接器证书签发契约`）；本 issue 交付记录随后单独提交。
- 改动范围：`spec/openapi/center-v1.yaml`、`spec/schemas/connector-certificate-{request,response}.json`、`spec/schemas/audit-event.json`、`spec/errors.md`、`spec/audit-actions.md`、`spec/auth.md`、`src/sdk/{ts,go}/center` 生成物、`docs/adr/0011-deployment-ca-and-connector-enrollment.md`、`tests/contract/**`（含正/负例夹具）。未改 `spec/README.md`、业务权限/审批规则、中心代码或部署脚本。

### 最终契约决策（12/13/14/15 直接照做）

**1. 端点与授权**

- 签发：`POST /api/v1/connectors/certificate/issue?connector_id=<uuid>`（`operationId: issueConnectorCertificate`），`Authorization: Bearer <access JWT 或 PAT>`；仅连接器所有者或管理员可调用，主体是当前用户，不接受客户端自报角色，连接器凭据不能调用。非所有者/不存在 → `404 resource.not_found`（不泄露存在性）；管理员可签发任意连接器但不改变所有权；需改密/停用 → 403。成功 `200`；无状态、不持久化，因此无 `409`，请求体超限沿用 `422 validation.failed`（无 `413`）。
- 公开 CA：`GET /api/v1/ca`（`operationId: getDeploymentCa`），无认证；`200`、`Content-Type: application/pem-certificate-chain`；响应头 `X-Feedstock-CA-SHA256`（部署 CA 指纹，`^[a-f0-9]{64}$`）与 `Cache-Control: no-store`；不写审计；未配置 CA 证书 → `503 connector.certificate_unavailable`。该端点不依赖 CA 私钥或签发开关（配置 CA 证书即可）。
- 响应字段：`schema_version="1"`、`certificate_pem`（单张叶子）、`ca_certificate_pem`（与 `/ca` 一致的 CA/信任链 PEM，不含私钥）、`fingerprint_sha256`、`expires_at`（RFC 3339 UTC，等于叶子 `notAfter`）。

**2. 请求、证书 profile 与有效期**

- 请求（`connector-certificate-request.json`）：`schema_version="1"`；`public_key_pem` 仅 SPKI `BEGIN PUBLIC KEY`（RSA 2048/3072/4096 或 ECDSA P-256/P-384，LF 换行，≤8192 字符，不收私钥）；`subject_alt_names` 1..8 项，每项 `dns:<小写 LDH 主机名>` 或 `ip:<IPv4 点分十进制或 IPv6 字面量>`（无通配符/尾点/端口/CIDR/zone id/裸主机名；`dns:` 后总长 1..253，label 1..63）。`schema_version` 不支持 → `422 version.unsupported`；字段/公钥/SAN 语法、数量、规范重复 → `422 validation.failed`（字段 codes：`invalid_public_key`、`invalid_format`、`too_many`、`duplicate`）。
- 叶子：X.509 v3、`CA:FALSE`、`keyUsage=digitalSignature,keyEncipherment`、EKU 仅 `serverAuth`、`CN=feedstock-connector`、SHA-256 签名、随机正整数序列号；`notBefore = 签发时刻 - 5m`，`notAfter = 签发时刻 + CONNECTOR_CERT_TTL`；SAN 与请求（规范化后）完全一致，不自动追加。
- 中心不接收/不保存私钥，不保存证书与签发记录，不提供查询/吊销（无 CRL/OCSP）；重启不影响已签发证书。

**3. 固定部署配置项（任务 12 实现读取；13/14 写入；15 只消费）**

| 变量 | 默认 | 约定 |
| --- | --- | --- |
| `CONNECTOR_CA_CERT_FILE` | 空 | 部署 CA/信任链 PEM（只读挂载、签发 CA 在首、仅 CERTIFICATE 块）；`/ca` 与签发使用；未配置 → `/ca` 与签发均 503 |
| `CONNECTOR_CA_KEY_FILE` | 空 | CA 私钥 PEM（只读挂载、与证书首张匹配）；仅与证书同时配置且有效时启用签发；仅配一项不启用签发（签发 503）；显式配置但不可读/不匹配 → 启动失败，不静默生成/降级 |
| `CONNECTOR_CERT_TTL` | `720h` | 1h..8760h；Go duration 或整数秒；越界启动失败 |
| `CONNECTOR_CERT_ALLOWED_DOMAINS` | 空 | 逗号分隔小写 LDH DNS 后缀，按 `.` 边界匹配自身及子域；无通配符/前导点/端口；空值不额外允许任何非 loopback 域名 |
| `CONNECTOR_CERT_ALLOWED_CIDRS` | 空 | 逗号分隔 IPv4/IPv6 CIDR；必须拒绝 `0.0.0.0/0`、`::/0` 与空项；空值不额外允许网段 |
| `CONNECTOR_CERT_MAX_SANS` | `8` | 1..8（Schema 上限固定 8）；更小值时返回 422 `too_many` |

- 中心访问身份无需新变量：由 `WEB_ORIGIN` 主机名 + `TLS_CERT_FILE` 中非 loopback DNS/IP SAN 推导（未配置 `TLS_CERT_FILE` 时仅 `WEB_ORIGIN`）。
- 13/14 共用命名：`CENTER_EXTRA_SAN_DNS`、`CENTER_EXTRA_SAN_IPS`（`scripts/gen-certs.sh` 为中心证书追加 SAN，逗号分隔、去重、校验）；`FEEDSTOCK_CA_CERT`/`FEEDSTOCK_CA_KEY` 仍是 `gen-certs.sh` 的 CA 来源；`EXTRA_SAN_IPS` 保留为连接器开发/验收用途。安装器启用签发时只读挂载 CA 证书+私钥并注入 `CONNECTOR_CA_*`；`WEB_ORIGIN` 与中心访问地址一致。

**4. SAN 策略（中心侧裁决，非仅格式校验）**

按顺序：先语法/数量/规范重复校验 → 保留名/IP 拒绝 → loopback 允许 → 中心访问身份拒绝 → 请求来源 IP 允许 → 允许域名/允许 CIDR 允许 → 其余拒绝。

- loopback（不受中心身份限制）：DNS `localhost`、`*.localhost`；IP `127.0.0.0/8`、`::1`。
- 保留名：`center`、`feedstock-center`、`feedstock`、`db`、`embedding`、`postgres`、`host.docker.internal`、`gateway.docker.internal`、`metadata`、`metadata.google.internal`；保留 IP：`0.0.0.0/8`、`169.254.0.0/16`、`224.0.0.0/4`、`240.0.0.0/4`、`::`、`fe80::/10`、`ff00::/8`。
- 请求来源 IP 只取 TCP 对端，不信转发头；IPv4-mapped IPv6 归一为 IPv4。
- 中心身份（`WEB_ORIGIN` 主机 + 中心 TLS 证书非 loopback SAN）精确匹配即拒绝，即使同时命中来源 IP/允许域名/CIDR。
- 同机取舍：同机默认用 loopback（`public_fetch_url` 用 `localhost`/`127.0.0.1`）一定可用；**中心访问主机名 == 部署域名时，该裸域名不能作为连接器 SAN**，跨设备用部署域名下独立主机名（如 `connector.<domain>`，配置 `CONNECTOR_CERT_ALLOWED_DOMAINS=<domain>` 即允许子域）或允许 CIDR 内且非中心身份的主机 IP；中心按 IP 访问时，连接器跨设备复用同一 IP 也不可签发，需独立主机名/IP 或组织 CA 预签证书。安装器应把部署域名/连接器网段写入上述 env（仅 loopback 可留空）。
- name constraints：自签部署 CA 建议携带 permitted DNS/IP 约束作纵深防御（须同时覆盖中心与连接器名字），但不作为唯一控制；中心侧规则始终权威。

**5. 指纹与信任引导**

- 唯一规范：`F(cert) = lowercase_hex(SHA-256(DER(cert)))`，64 字符、无冒号、无前缀；shell/Node/Go 的等价实现写在 ADR 0011 第 5.1 节。
- 部署 CA 指纹 = `F(PEM 首张证书)`；`X-Feedstock-CA-SHA256` 即该值。签发响应 `fingerprint_sha256 = F(certificate_pem)`（叶子）；`setup` 需独立校验响应头/体一致、`ca_certificate_pem` 首张指纹等于已信任 CA、叶子指纹等于独立计算、SAN/有效期/私钥匹配。
- 信任引导：`setup` 必须把下载到的 CA 指纹与安装器输出或预置 CA 文件/指纹核对后再信任；不得仅凭未验证 TLS 下载成功就静默信任；非交互必须显式给指纹或 CA 文件。组织 CA/已有证书路径同样校验证书链、私钥、SAN、有效期，不跳过校验。

**6. 错误码、审计与文档**

- 新错误码：`connector.certificate_unavailable`（503；未启用签发/CA 不可用；`/ca` 未配置 CA 证书也返回）；`connector.certificate_san_not_allowed`（422；`errors[].field=subject_alt_names[i]`，`code` 为 `center_identity`/`reserved_name`/`not_allowed`）。其余用 `validation.failed`/`version.unsupported`/`resource.not_found`/401/403。
- 审计：`connector.certificate_issue`，resource `{type:"connector", id:<connector_id>}`，actor 为当前用户；成功 `allow`/`reason=ok`，已认证请求失败 `deny`（`reason=not_found` 或错误码）；不记录公钥、证书、SAN、私钥或 CA 路径；成功须先写 allow 审计再返回证书，审计失败不返回；未认证 401 不写本动作；`/ca` 不写审计。审计枚举同步在 `audit-actions.md`、`audit-event.json`、`/audit/query`。

### 验证

- `tmp/contract-venv/bin/python -m pytest -q -p no:cacheprovider tests/contract` → **239 passed**（含新 schema 正/负例、OpenAPI 3.1 校验与引用解析、指纹 = DER SHA-256 独立重算、审计/错误码/ADR/认证文档一致性）。
- `cd src/sdk && npm run check && npm run typecheck && cd go && go build ./...` → 通过；`npm run gen` 后生成物无漂移。
- `bash scripts/contract-check.sh` → 全部通过（Python 契约测试、SDK 无漂移/编译、Go/TS 跨语言向量）。
- `bash scripts/check-docs.sh` → OK（63 个 Markdown、307 条相对链接）。

### 遗留 / 风险 / 需任务 19 接入的共享索引

- 按分工未改共享索引：`spec/README.md`（新增 schema/接口/ADR 条目）、`docs/design/README.md`（ADR 0011 索引）、`docs/deployment.md` 6.1 环境变量表与第 3 节证书说明、`docs/design/systems/contract.md` 与 `platform.md` 的证书段落；建议任务 19 统一接入（本 issue 已将详情写入 ADR 0011 与 spec）。
- 无 CRL/OCSP/在线吊销与查询；CA 轮换需重新分发信任并更新指纹；连接器续期靠重新 `setup`。自签部署 CA 的 X.509 name constraints 由安装器/组织 CA 决定，契约不强制；中心侧校验为权威控制。
- 同机跨设备访问若必须复用中心访问主机名/IP，自动签发不可用（需独立主机名/IP 或组织 CA 预签证书）——这是安全取舍，已在 ADR 与 OpenAPI 明确。
- 中心实现（12）、证书/SAN 脚本（13）、安装器（14/15）与实栈验证不在本任务范围；本轮以自动签发路径为验收，组织 CA/手动签发仅契约兼容。
- 测试夹具含公开证书/公钥与仅用于负向校验的伪 `PRIVATE KEY` 占位文本，无真实密钥或秘密。
