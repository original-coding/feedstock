Status: done
Type: task
Area: deployment
Blocked by: 11
Write scope: `src/core/connectors/**`, `src/surfaces/http/connectors_routes.go`, `src/core/app/config.go`, `src/cmd/center/**`, `src/core/audit/**`, `tests/center/connector_certificate*_test.go`, `docker/compose.yaml`（仅中心配置环境变量）

# 12 中心连接器证书签发实现

## 背景

任务 11 给出部署 CA 和连接器证书签发契约。本任务在中心实现签发能力、配置、审计和测试，使自签部署模式下连接器安装器能通过认证接口获得同一部署 CA 签发的 TLS 证书。

## 范围

- 增加部署配置（名称可按代码风格调整，但需在 issue 说明并与任务 14 对齐）：
  - 连接器 CA 证书文件、CA 私钥文件（可选；两者都配置才启用签发）、证书有效期、允许签发的部署域名/网段/来源 IP 范围、`SAN` 数量/格式限制；
  - 未配置时接口不可用，按契约返回明确错误；不能启动失败或静默生成证书。
- 实现 `POST /connectors/certificate/issue`：校验 user 身份、连接器所有权/管理员、请求 schema 版本和字段、SAN（DNS/IP 合法、数量限制、无 NUL/控制字符、禁止不支持的格式，并且每个 SAN 必须落在部署允许的域名/网段/来源 IP/loopback 范围内，不得等于中心自身访问主机名/IP 或其他保留名）；调用 CA 签发短期服务器证书；返回证书/CA/指纹/有效期；写 `connector.certificate_issue` 审计（allow/deny，不记录私钥、PAT 或公钥全文之外的多余信息）。
- 私钥只在内存解析/签名，不打印、不写日志、不返回；不写 DB（无需新迁移）。证书不可吊销/查询；重启不影响已签发证书。
- 仅在配置开启时启用签发；确保组织 CA 模式（没有 CA 私钥）下不会误启用。
- 实现公开 CA 下载接口（按任务 11 契约）：只返回配置的部署 CA/信任链 PEM，不带私钥、不依赖 CA 私钥是否启用签发；响应对未认证调用可用，并避免缓存敏感内容。
- 测试：使用临时 CA 和 TLS 客户端覆盖成功、非所有者拒绝、管理员允许、SAN 非法、请求版本/字段非法、未配置拒绝、审计记录；验证返回的证书能通过 CA 验证且 SAN/EKU 正确。测试不得读取固定测试 CA 私钥作为生产依赖（测试可用临时 CA）。
- 不修改中心检索/授权/取数业务逻辑；不新增业务角色。

## 验收

- 带 CA 配置时接口按契约工作；无 CA 配置时明确失败；失败不写部分状态/不泄露私钥。
- 中心与生成物一致，相关测试全绿；审计动作/错误码与任务 11 一致。
- 配置通过现有环境变量/Compose 注入方式提供，不把 CA 私钥写入镜像或日志。

## 验证

- 运行新增 Go 测试与相关 `tests/center` 测试；可用 `openssl verify` 校验测试返回证书链。

## Comments

### 交付信息

- 分支：`t12-center-cert`
- 实现提交：`49a1ab1`（`feat(center): 实现部署 CA 连接器证书签发与公开 CA 下载`）；本 issue 交付记录随后单独提交，分支最终 HEAD 为合并 `integration/post-acceptance-capabilities` 后的合并提交。
- 改动范围：`src/core/connectors/cert/**`（新增 CA 加载、SAN 策略、X.509 签发）、`src/core/connectors/certificate.go`（服务与审计）、`src/core/connectors/connectors.go`（装配）、`src/core/app/config.go`（配置读取与启动校验）、`src/core/apperr/apperr.go` + `apperr_test.go`（新错误码）、`src/core/audit/audit.go`（新审计动作）、`src/surfaces/http/connectors_routes.go`（两个端点）、`docker/compose.yaml`（仅中心 6 个环境变量透传）、`tests/center/connector_certificate*_test.go`（5 个新测试文件，全部使用运行期生成的临时 CA）。
- 未改：检索/授权/取数业务逻辑、数据库/迁移、业务角色、共享索引（`README.md`/`docs/README.md`/`docs/current.md`/`spec/README.md` 等）、`spec/` 与 SDK 生成物（任务 11 已固定）。

### 最终配置与端点行为（与任务 11/13/14/15 对齐）

**环境变量**：与 ADR 0011 完全一致，未改名。

| 环境变量 | 默认 | 本实现行为 |
| --- | --- | --- |
| `CONNECTOR_CA_CERT_FILE` | 空 | 部署 CA/信任链 PEM（仅 `CERTIFICATE` 块，签发 CA 在首，首张须为 CA）；配置后 `/api/v1/ca` 可用；未配置时 `/ca` 与签发均 503 |
| `CONNECTOR_CA_KEY_FILE` | 空 | CA 私钥 PEM（PKCS#1 RSA / SEC1 EC / PKCS#8，仅单块）；与证书同时配置且匹配时启用签发；仅配之一不启用（有效密钥单配时启动通过但签发 503）；显式配置但不可读/解析失败/不匹配、首张证书非 CA 均启动失败，错误只含环境变量名与通用原因，不回显路径、密钥或文件内容 |
| `CONNECTOR_CERT_TTL` | `720h` | Go duration 或整数秒；`1h..8760h`，越界启动失败 |
| `CONNECTOR_CERT_ALLOWED_DOMAINS` | 空 | 逗号分隔小写 LDH DNS 后缀（trim 两侧空白；空项/通配符/前导点/尾点/端口/下划线/大写均启动失败） |
| `CONNECTOR_CERT_ALLOWED_CIDRS` | 空 | 逗号分隔 IPv4/IPv6 CIDR；空项/非法/前缀长度 0（`0.0.0.0/0`、`::/0`）启动失败 |
| `CONNECTOR_CERT_MAX_SANS` | `8` | 整数 `1..8`，越界启动失败；请求项数超过该值返回 422 `validation.failed`（`code=too_many`） |

- Go 侧字段名（`app.Config`）：`ConnectorCACertFile`、`ConnectorCAKeyFile`、`ConnectorCertTTL`、`ConnectorCertAllowedDomains`、`ConnectorCertAllowedCIDRs`、`ConnectorCertMaxSANs`；常量 `DefaultConnectorCertTTL=720h`、`DefaultConnectorCertMaxSANs=8`。任务 14 只需按上表注入环境变量，无需依赖 Go 字段名。
- 启动行为：6 个变量均未配置时启动成功、`/ca` 与签发均 `503 connector.certificate_unavailable`。显式配置非法策略或 CA 材料问题在 `ValidateForServe`/`center serve --config-check` 阶段失败。`docker/compose.yaml` 仅为中心透传这 6 个变量且默认值为空，不启用签发、不挂载 CA 私钥。
- 中心访问身份：由 `WEB_ORIGIN` 主机名（DNS/IP 规范化）与 `TLS_CERT_FILE` 首张证书的非 loopback DNS/IP SAN 推导；`TLS_CERT_FILE` 未配置时只用 `WEB_ORIGIN`。`TLS_CERT_FILE` 在签发时不可读/无法解析会失败关闭（500 `internal.error`），不会跳过中心身份排除。
- `GET /api/v1/ca`：公开无认证；`200`，`Content-Type: application/pem-certificate-chain`，`X-Feedstock-CA-SHA256`（PEM 首张证书 DER 的 SHA-256 小写 hex），`Cache-Control: no-store`；响应体为规范化 CA/信任链 PEM（签发 CA 在前），不写审计；仅依赖 CA 证书（证书有效但私钥缺失/不匹配时仍可下载）；未配置或 CA 证书不可用返回 `503 connector.certificate_unavailable`。
- `POST /api/v1/connectors/certificate/issue?connector_id=<uuid>`：Bearer access JWT 或 PAT（连接器凭据不能调用）；仅所有者或管理员，非所有者/不存在按不可见 404 `resource.not_found`，管理员签发不改变所有权；需改密 403；不持久化、不返回查询/吊销。
  - 处理顺序：认证 → `connector_id` 解析/需改密 → 请求 JSON 严格解码 → 连接器存在性/所有权 → 签发开关（503）→ `schema_version`（422 `version.unsupported`）→ 公钥与 SAN 语法/数量/规范化重复（聚合 422 `validation.failed`；codes：`invalid_public_key`、`invalid_format`、`too_many`、`duplicate`）→ 中心身份推导 → SAN 范围裁决 → 内存签发 → allow 审计 → 200。
  - 公钥仅接受 SPKI `BEGIN PUBLIC KEY`（LF 换行，RSA 2048/3072/4096、ECDSA P-256/P-384）；SAN 仅接受 `dns:<小写 LDH>` 与 `ip:<IPv4 或纯 IPv6 字面量>`，拒绝通配符/尾点/端口/CIDR/zone/裸主机名/大写 DNS/IPv4-mapped IPv6/控制字符/超长/重复。
  - SAN 裁决严格按 ADR 4.1：保留名/IP → loopback（`localhost`、`*.localhost`、`127.0.0.0/8`、`::1`，不受中心身份限制）→ 中心身份 → 仅取 `RemoteAddr` 的 TCP 对端来源 IP（忽略 `X-Forwarded-For`/`Forwarded`/`X-Real-IP`）→ 允许域名后缀（`.` 边界）→ 允许 CIDR → 拒绝。失败返回 `422 connector.certificate_san_not_allowed`，`errors[]` 逐项 `subject_alt_names[i]` + `center_identity`/`reserved_name`/`not_allowed`。
  - 叶子证书：X.509 v3、`CA:FALSE`、`keyUsage=digitalSignature,keyEncipherment`、EKU 仅 `serverAuth`、`CN=feedstock-connector`、SHA-256 签名、随机正整数序列号；`notBefore=now-5m`、`notAfter=now+TTL`（取可注入时钟）；SAN 与规范化后的请求完全一致，不追加名字。响应字段严格按 schema：`schema_version`、`certificate_pem`（单张叶子）、`ca_certificate_pem`（与同一时刻 `/ca` 一致）、`fingerprint_sha256`、`expires_at`（RFC3339 UTC = 叶子 `notAfter`）。
- 审计：`connector.certificate_issue`，resource `connector`（`id=connector_id`；`connector_id` 非法/缺失时只带 type），不记录公钥/证书/SAN/私钥/CA 路径；成功先同步写 `allow/ok` 再返回证书，审计写入失败返回 500 `internal.error` 且不返回证书；已认证失败（404/422/503/500、需改密 403）尽力写 `deny`（reason 为 `not_found` 或错误码）；未认证 401 不写；`/ca` 不写。`audit.KnownActions` 已注册新动作（`/audit/query` 可按该 action 过滤）。

### 验证命令与结果

- `source /home/lightning/work/feedstock/tmp/toolchain/env.sh && go build ./...` → 通过。
- `PG_PORT=55434 bash tests/center/run.sh -count=1 ./...` → 全绿（`tests/center` 约 67s，含 5 个新增 `connector_certificate*_test.go` 及原有中心/单元测试）。
- `bash scripts/contract-check.sh` → 全部通过（Python 契约测试、SDK 生成物无漂移/编译、Go/TS 跨语言向量）；本任务未改 `spec/` 与 `src/sdk/`。
- 手工二进制配置检查（`center serve --config-check`）：无 CA 配置、有效 CA 证书+私钥 → 退出 0；`CONNECTOR_CERT_TTL=30m`、`CONNECTOR_CERT_ALLOWED_CIDRS=0.0.0.0/0`、CA 证书与私钥不匹配 → 退出 1，stderr 仅输出环境变量级通用原因，不含秘密/路径/文件内容。
- `docker compose -f docker/compose.yaml config`（带 `JWT_SECRET`）→ 6 个变量均以空值透传到 center，Compose 配置合法。
- 新增测试覆盖：临时 CA 成功签发并用 `crypto/x509` 独立验证链/SAN/EKU/KU/TTL/指纹/公钥，RSA 2048/3072 与 ECDSA P-256/P-384 客户端公钥，链式 CA（intermediate 在首 + root）与 `/ca` 顺序/指纹；非所有者 404 且不签发、管理员允许且不改所有权、所有者、PAT、未认证 401 无审计、连接器凭据拒绝；保留名/IP、loopback、中心身份（`WEB_ORIGIN` 主机/IP 与 `TLS_CERT_FILE` SAN）、来源 IP（含 IPv6 与伪造转发头）、域名边界、IPv4/IPv6 CIDR、多 SAN 逐项定位；版本/JSON/未知字段/公钥/SAN 语法/重复/数量限制；未配置/仅证书/仅私钥/证书私钥不匹配/非法 CA 证书/审计失败；配置默认值、env 解析与启动失败/边界；`/ca` 响应头/无认证/不写审计/未配置 503；审计 allow/deny 及不泄露敏感字段。

### 给 13/14/15 的联调要点

- **13（证书与 SAN 脚本）**：启用签发时由 Compose override 只读挂载 CA 证书与 CA 私钥，并注入 `CONNECTOR_CA_CERT_FILE`/`CONNECTOR_CA_KEY_FILE`；`CONNECTOR_CA_CERT_FILE` 按“签发 CA 在前、上级/根在后”输出；默认 `docker/compose.yaml` 不挂载 CA 私钥，仅透传 6 个变量。`WEB_ORIGIN` 与中心 TLS 证书（含 `CENTER_EXTRA_SAN_*`）中的非 loopback 名字都会成为禁止签发的中心身份，因此不要把连接器要用的名字加入中心 SAN。
- **14（中心安装器）**：自签部署 CA 必须由安装器生成部署独占 CA（不得复用仓库测试 CA）；启用签发时注入 6 个变量并确保 CA 私钥文件对 center 运行用户（uid 10001 及宿主机组）可读、权限收紧；组织 CA 模式只提供 `CONNECTOR_CA_CERT_FILE`、不提供私钥（`/ca` 可用、签发 503）。把部署域名写入 `CONNECTOR_CERT_ALLOWED_DOMAINS`，连接器网段/主机 IP 写入 `CONNECTOR_CERT_ALLOWED_CIDRS`（不得含 `0.0.0.0/0`、`::/0`）；同机默认 `localhost`/`127.0.0.1` 可留空；中心访问主机名/IP 即使出现在允许域名/CIDR 中也会被拒绝。仅同机 loopback 场景可不配置 CA 私钥，但连接器需预签证书。
- **15（连接器 setup）**：信任引导先 `GET /api/v1/ca`（无认证），用独立计算的 PEM 首张证书 DER SHA-256 核对 `X-Feedstock-CA-SHA256` 与安装器输出/已知指纹后再信任；签发调用使用用户 Bearer JWT 或 PAT（不要用连接器凭据），提交本机生成的 SPKI 公钥 PEM（LF 换行）与按实际 `public_fetch_url` 派生的 SAN（`dns:<小写>`/`ip:<字面量>`，仅 loopback/允许域名子域/允许 CIDR/来源 IP，绝不使用中心访问主机名/IP）；收到 `connector.certificate_san_not_allowed` 时按 `errors[].code` 给出可操作提示（改用独立连接器主机名/loopback 或已有证书），收到 503 时走预签证书/组织 CA，不静默降级或跳过校验；签发后校验叶子链、SAN、EKU/KU、`expires_at`、私钥匹配与 `fingerprint_sha256`。

### 遗留 / 风险

- 共享索引与部署文档（`docs/deployment.md` 环境变量表/证书说明、`docs/connector.md`、`docs/design/README.md` ADR 索引等）按任务 11 约定留给任务 19 统一接入；当前事实源为 ADR 0011、`spec/` 与本 issue。
- 无 CRL/OCSP/在线吊销与证书查询，不持久化签发结果；重启不影响已签发证书；续期由连接器重新 `setup` 申请新叶子；CA 轮换需重新分发信任与指纹。
- 启动时不单独校验 `TLS_CERT_FILE`（沿用现有配置校验范围）；若其配置但签发时不可读/无法解析，签发失败关闭返回 500，且中心 TLS 服务本身在启动阶段也会因证书不可用而失败。
- 403 `auth.account_disabled` 由认证层直接拒绝且当前认证接口不返回 actor，故本动作不写该 403 的 deny 审计；需改密 403（认证后可取得 actor）会写 deny。其余已认证失败均写 deny。
- 本任务测试使用运行期临时 CA/密钥，不依赖仓库固定测试 CA 私钥；测试中未调用 `openssl` 可执行文件，证书链由 Go `crypto/x509` 独立验证。
