# 部署 CA、连接器证书签发与信任引导

> 状态：已接受 · 2026-12-18
> 接口契约：[spec/openapi/center-v1.yaml](../../spec/openapi/center-v1.yaml) · [spec/auth.md](../../spec/auth.md) · [spec/errors.md](../../spec/errors.md) · [spec/audit-actions.md](../../spec/audit-actions.md)
> 相关决策：[连接器架构](0004-connector-architecture.md) · [MVP 部署与验收范围](0007-mvp-deployment-and-verification-scope.md) · [部署说明](../deployment.md)

**决策**

1. **两种可替换的信任模式**：快速 Linux 部署默认使用**自签部署 CA**（部署独占 CA 证书与私钥，中心与连接器证书均由该 CA 签发，启用签发时由中心自动为连接器签发短期 TLS 服务器证书）；生产环境仍可使用**组织 CA**（中心配置组织 CA 证书，只有提供 CA 私钥时才启用自动签发，否则关闭签发接口，连接器使用组织预签证书或外部签发流程）。两种模式共用同一套接口、错误码、SAN 策略与信任引导；切换只需改部署配置，不改契约与客户端流程。
2. **中心持有 CA 私钥的边界**：CA 私钥只经权限收紧的只读文件进入中心主机/容器，仅用于签发连接器叶子证书；不进镜像、不进版本库、不写日志、不进数据库、不返回调用方。连接器密钥对在连接器本机生成，只向中心提交 SPKI 公钥与受限 SAN；中心不接收私钥，不保存证书与签发记录，不提供证书查询或吊销。
3. **不提供在线吊销**：本方案不实现 CRL、OCSP 或中心侧吊销列表。连接器证书有效期由部署配置决定且应短于 CA；轮换/续期通过重新运行连接器 `setup` 申请新叶子实现（同一 CA 下客户端信任不变）。中心 TLS 证书由安装器用同一 CA 重签；部署 CA 轮换需要重新分发信任并更新指纹，不提供在线轮换。
4. **签发开关由部署配置决定**：仅当 `CONNECTOR_CA_CERT_FILE` 与 `CONNECTOR_CA_KEY_FILE` 同时配置且有效时启用签发；未配置时接口明确返回 `503 connector.certificate_unavailable`，不得启动失败、静默生成 CA 或降级为无证书/明文。`GET /api/v1/ca` 只依赖 CA 证书，不依赖私钥或签发开关。
5. **SAN 只按受限范围签发**：证书 SAN 与请求（规范化后）完全一致，不自动追加名字；中心按“loopback、请求来源 IP、部署允许域名后缀、部署允许 CIDR”的并集放行，并强制排除中心自身访问身份与保留名/IP。中心侧校验是权威控制，部署 CA 的 X.509 name constraints 仅作纵深防御。
6. **指纹与信任引导固定**：证书指纹统一为 DER 编码的 SHA-256 小写十六进制（64 字符、无冒号、无前缀）。`GET /api/v1/ca` 响应头 `X-Feedstock-CA-SHA256` 给出部署 CA（PEM 首张证书）指纹；签发响应 `fingerprint_sha256` 给出叶子证书指纹。连接器 `setup`/安装器必须把 CA 指纹与安装器输出的指纹或预先提供的 CA 文件/指纹核对后再信任，或显式选择已配置的系统信任库（`--ca-source system`，以系统信任根校验中心 TLS）；仅下载成功不构成信任。
7. **签发接口写审计**：`connector.certificate_issue` 记录成功 `allow`/失败 `deny`，resource 为 `connector`（`id=<connector_id>`），不记录公钥、证书、SAN 或私钥内容；`GET /api/v1/ca` 是公开非秘密端点，不写审计。
8. **自动连接器域名与证书 SAN 派生**：连接器证书 SAN 由 `setup` 自动派生为 loopback、`<SHA-256(connector_id)[:8]>.feedstock-connector.internal`、`external_ip`（默认 `127.0.0.1`）及可选 `extra_sans`；中心与安装器默认允许 `feedstock-connector.internal` 后缀。`public_fetch_origin` 默认 `https://<external_ip>:<listen_port>`，固定路径 `/v1/files/content` 不进入配置。中心证书始终包含 loopback 与 `center.feedstock.internal`；证书 SAN 中的全部中心地址同时作为允许的浏览器 Origin（连接器 `allowed_origins` 默认据此推导，可手工增补），各 Origin 会话按 host-only Cookie 独立。

## 1. 信任模式与材料

| 模式 | 部署方式 | 中心是否能签发连接器证书 | 连接器证书来源 |
| --- | --- | --- | --- |
| 自签部署 CA（快速部署默认） | 安装器生成部署独占的 CA 证书与私钥；用同一 CA 签发中心 TLS 证书；CA 证书提供给中心与客户端 | 启用签发时：是（CA 私钥只读挂载进中心） | 默认由 `setup` 自动化向中心申请；也可使用预签证书（可选路径） |
| 组织 CA（生产推荐） | 中心使用组织 CA 签发的中心证书；配置组织 CA 证书/信任链；CA 私钥可给中心（若组织允许自动签发）或不提供 | 提供 CA 私钥时：是；只提供 CA 证书时：否（503 `connector.certificate_unavailable`） | 组织预签证书、外部签发流程或（提供私钥时）中心自动签发 |

- 自签部署 CA 的证书与私钥是部署独占材料，不得使用仓库测试 CA 作为生产或人工验收信任根；测试 CA 仅用于开发/自动化验收。
- 组织 CA 模式下，`GET /api/v1/ca` 返回配置的组织 CA 证书/信任链（如已配置 `CONNECTOR_CA_CERT_FILE`），供连接器/客户端获取信任锚；若客户端已通过系统信任或预置文件信任组织 CA，也可直接使用预置 CA 文件。
- 中心 TLS 证书与连接器 TLS 证书由同一 CA 签发，因此客户端只需信任该部署/组织 CA；连接器证书的 SAN 仍只覆盖连接器实际访问地址，不能复用中心身份（见第 4 节）。

## 2. 私钥与证书边界

- CA 私钥只存于中心主机（权限 `0600`/`0640`，属主为部署用户或容器运行组），仅在启用签发时以只读卷挂载进中心；不写入镜像、Compose 默认配置、环境变量值、日志、审计或数据库。配置只提供文件路径。
- 中心在内存中解析 CA 证书/私钥并签名；不把 CA 私钥写入磁盘或交换区以外的位置，不在错误信息中回显私钥或文件内容。
- 中心不持久化签发结果：不写数据库、不提供证书查询接口、不保存序列号；重启不恢复/不失效已签发证书（证书只由调用方保存）。
- 连接器私钥只存在于连接器主机（`0600` 配置/文件）；安装器与 `setup` 不打印私钥、不把私钥发给中心。中心只接受 SPKI 公钥 PEM。
- 不实现 CRL/OCSP/吊销列表；不提供在线续期或自动轮换。连接器需要续期时重新运行 `setup` 申请新叶子（同一 CA，客户端无需重新信任）；部署 CA 轮换需要重新分发新 CA 并更新所有客户端信任与指纹。

## 3. 签发接口契约

- 端点：`POST /api/v1/connectors/certificate/issue?connector_id=<uuid>`（`operationId: issueConnectorCertificate`）。
- 认证与授权：`Authorization: Bearer <access JWT 或 PAT>`，主体是当前用户；服务端按当前数据裁决，不接受客户端自报角色，连接器凭据不能调用。仅连接器所有者或系统管理员可调用；非所有者按不可见处理，返回 `404 resource.not_found`（不泄露存在性）；管理员可为任意连接器签发且不改变所有权。需先改密/账号停用等按通用规则返回 403。
- 请求（`spec/schemas/connector-certificate-request.json`）：`schema_version` 固定 `"1"`；`public_key_pem` 为 SPKI 公钥 PEM（仅 `BEGIN PUBLIC KEY`，支持 RSA 2048/3072/4096 与 ECDSA P-256/P-384）；`subject_alt_names` 为 1..8 项 `dns:<小写 LDH 主机名>` 或 `ip:<IPv4/IPv6 字面量>`，接受部署 `CONNECTOR_CERT_MAX_SANS`（默认 8，不得超过 8）进一步收紧。
- 响应（`spec/schemas/connector-certificate-response.json`）：`200`，JSON 包含 `schema_version`、`certificate_pem`（单张叶子证书）、`ca_certificate_pem`（部署 CA/信任链，与同一时刻 `GET /api/v1/ca` 一致）、`fingerprint_sha256`（叶子证书 DER 的 SHA-256 小写 hex）、`expires_at`（RFC 3339 UTC，等于叶子 `notAfter`）。
- 状态码与错误：`200` 成功；`401` 未认证/token 无效或过期；`403` 需改密或账号停用等；`404 resource.not_found`；`422 validation.failed`（字段、公钥、SAN 语法/数量/重复）、`422 version.unsupported`（`schema_version` 不支持）、`422 connector.certificate_san_not_allowed`（SAN 超出范围/中心身份/保留名）；`503 connector.certificate_unavailable`（未启用签发或 CA 材料不可用）、`503 service.unavailable`（依赖不可用）；其他内部错误 `500 internal.error`。不引入 `409`（无状态、无并发冲突）或 `413`（请求体受全局上限约束，超限沿用现有 `422 validation.failed`）。错误码定义见 [spec/errors.md](../../spec/errors.md)。
- 叶子证书 profile：X.509 v3；`basicConstraints` 为 `CA:FALSE`；`keyUsage` 为 `digitalSignature,keyEncipherment`；`extendedKeyUsage` 仅 `serverAuth`（不含 `clientAuth`）；Subject `CN=feedstock-connector`；签名算法随 CA 密钥类型：RSA 与 ECDSA 使用 SHA-256（`SHA256WithRSA` / `ECDSAWithSHA256`），Ed25519 使用 `PureEd25519`；序列号为随机正整数；`notBefore = 签发时刻 - 5m`（时钟偏差容忍），`notAfter = 签发时刻 + CONNECTOR_CERT_TTL`；SAN 扩展与请求（规范化后）完全一致。
- 审计：`connector.certificate_issue`，resource `{"type":"connector","id":"<connector_id>"}`，actor 为当前用户；成功 `allow`/`reason=ok`，已认证请求失败 `deny`（`reason` 为 `not_found` 或对应错误码）。不记录公钥、证书、SAN、私钥或 CA 路径。成功签发必须在返回证书前完成 `allow` 审计写入；审计写入失败时不返回证书（`500 internal.error`）。未认证的 401 不写本动作审计。`GET /api/v1/ca` 不写审计。

## 4. SAN 范围策略与同机部署

### 4.1 允许与禁止集合

中心对每个请求 SAN 先做语法/数量/重复校验（失败 → `422 validation.failed`），再规范化（DNS 小写；IP 解析并归一，IPv4-mapped IPv6 归一为 IPv4，IPv6 使用标准压缩小写）并按以下顺序裁决：

1. **保留名/IP → 拒绝**（`connector.certificate_san_not_allowed`，`code=reserved_name`）：DNS 保留名 `center`、`feedstock-center`、`feedstock`、`db`、`embedding`、`postgres`、`host.docker.internal`、`gateway.docker.internal`、`metadata`、`metadata.google.internal`；IP 保留段 `0.0.0.0/8`、`169.254.0.0/16`（含云元数据地址）、`224.0.0.0/4`、`240.0.0.0/4`、`::`、`fe80::/10`、`ff00::/8`。
2. **loopback → 允许**：DNS `localhost`、`*.localhost`；IP `127.0.0.0/8`、`::1`。loopback 是本地可达地址，不受第 3 步中心自身访问身份限制（见 4.2）。
3. **中心自身访问身份 → 拒绝**（`code=center_identity`）：中心访问身份集合 = `WEB_ORIGIN` 的主机名（DNS 或 IP）+ 已配置的中心 TLS 证书（`TLS_CERT_FILE`）中所有非 loopback 的 DNS/IP SAN；精确匹配（IP 按规范化值）即拒绝，即使它同时也是请求来源 IP 或落在允许域名/CIDR 内。
4. **请求来源 IP → 允许**：只取中心接收请求的 TCP 对端 IP，不读取也不信任 `X-Forwarded-For`、`Forwarded`、`X-Real-IP` 等转发头；仅 IPv4/IPv6 字面量，且不命中第 1、3 步。
5. **部署允许域名 → 允许**：DNS SAN 等于 `CONNECTOR_CERT_ALLOWED_DOMAINS` 某项或为其子域（按 `.` 边界做后缀匹配，如允许 `feedstock.example.internal` 时允许 `feedstock.example.internal` 与 `connector.feedstock.example.internal`，不允许 `evilfeedstock.example.internal`）；不带通配符、尾点、端口或前导点。
6. **部署允许 CIDR → 允许**：IP SAN 落在 `CONNECTOR_CERT_ALLOWED_CIDRS` 某项内，且不命中第 1、3 步。
7. 其余一律拒绝（`code=not_allowed`）。

补充约束：

- 中心进程未设置 `CONNECTOR_CERT_ALLOWED_DOMAINS` 时默认允许连接器自动域名后缀 `feedstock-connector.internal`；显式设置为空串可清空默认允许域名。`CONNECTOR_CERT_ALLOWED_CIDRS` 默认为空。安装器默认同样包含该后缀，并按非 loopback DNS 访问主机补充该主机。
- 配置校验必须拒绝 `0.0.0.0/0`、`::/0`、通配符/前导点/空项等宽松项，避免把受限签发退化为任意域名/IP；非法配置在启动时失败，不静默忽略。
- 连接器 `setup` 不提供任意 SAN 输入：主 SAN 集合由 loopback、自动连接器域名、`external_ip`、非通配 `listen_host` 与已配置的 `extra_sans` 自动派生；`--extra-san` 仅用于显式追加其他可达 DNS/IP，仍须通过中心的允许域名/CIDR 与中心身份排除规则。`public_fetch_origin` 的主机必须落在派生集合中。
- 默认不允许公网任意域名或无法验证控制权的域名；需要这类证书或部署域名必须与中心访问主机名共用且无法使用独立连接器主机名/IP 时，改用组织 CA 预签证书。

### 4.2 同机 Linux 部署与“中心访问主机名 == 部署域名”的取舍

同一 CA 既签中心证书又签连接器证书。如果连接器证书可以携带中心自身访问主机名/IP，被攻陷的连接器就可能以中心身份对客户端冒充中心；因此**非 loopback 的中心访问主机名/IP 一律不得作为连接器 SAN**，即使它等于部署域名或请求来源 IP。取舍如下：

- **同机默认可用**：中心与连接器同机时，连接器 `external_ip` 默认 `127.0.0.1`，`public_fetch_origin` 默认 `https://127.0.0.1:<端口>`（Linux 容器默认 `9044`、Windows 独立包默认 `9045`）。loopback 属于 4.1 的例外，不受中心访问身份限制，因此即使中心主 `WEB_ORIGIN` 为 `https://localhost:8443` 也能正常签发并访问；证书同时包含确定性连接器自动域名与 loopback。
- **中心访问主机名与部署域名相同**（例如中心 `https://feedstock.example.internal:8443`，部署域名为 `feedstock.example.internal`）：该裸主机名是中心访问身份，**不能**作为连接器 SAN。跨设备访问连接器应使用部署域名下独立的连接器主机名（如 `connector.feedstock.example.internal`，需 DNS/主机记录指向连接器主机；域名后缀配置 `feedstock.example.internal` 即允许其子域），或使用不属于中心访问身份、且在允许 CIDR 内的主机 IP。`setup` 必须按自动派生集合覆盖实际 `public_fetch_origin` 的主机（默认用 `external_ip`；独立主机名/IP 通过 `extra_sans` 追加），中心拒绝时返回 `connector.certificate_san_not_allowed` 并给出可操作提示（改用独立主机名/loopback、追加 extra SAN 或已有证书）。
- **中心按 IP 访问**（如 `https://192.168.1.10:8443`）：同机连接器使用 loopback 仍可用；跨设备若连接器也必须使用 `192.168.1.10`，该 IP 属中心访问身份，不能签发，应改用独立连接器主机名、另一个 IP，或组织 CA 预签证书。
- **安装器配置**：安装器默认把 `feedstock-connector.internal` 写入 `CONNECTOR_CERT_ALLOWED_DOMAINS`；访问主机为非 loopback DNS 时再加入该主机（供连接器子域使用）。连接器额外使用的网段/主机 IP 写入 `CONNECTOR_CERT_ALLOWED_CIDRS`（命中中心身份的 IP 仍会被中心自身身份规则拒绝）。`--allowed-cidrs` 是连接器 IP SAN 白名单，不是 mTLS；中心自身证书的额外固定 IP SAN 由安装器 `--extra-san-ips` 加入中心证书，与连接器白名单分开。`WEB_ORIGIN` 与中心证书 SAN 应包含中心实际访问主机名及默认 `center.feedstock.internal`，中心据此计算禁止集合与允许的浏览器 Origin。

### 4.3 name constraints 纵深防御

- 自签部署 CA 可在 CA 证书中携带 X.509 name constraints（permitted DNS/IP），与部署允许域名/CIDR 对齐，作为客户端校验的纵深防御；组织 CA 由其自身策略决定。name constraints 不是唯一控制，**中心侧 SAN 裁决始终权威**：部分客户端不强制 IP name constraints 或忽略约束扩展，且同一 CA 也签发中心证书。
- 若部署 CA 带 name constraints，必须同时覆盖中心证书 SAN（否则中心证书会被严格客户端拒绝）与允许的连接器范围；中心访问身份排除仍由第 4.1 节执行。
- name constraints 的具体生成由部署安装器/组织 CA 决定，不改变本契约的请求、响应与错误码。

### 4.4 浏览器 Origin 与连接器 `allowed_origins`

- 中心主 `WEB_ORIGIN` 默认 `https://localhost:9043`；中心证书始终包含 loopback、`center.feedstock.internal`、通过 `--host` 指定的访问主机与 `--extra-san-ips` 追加的固定 IP。中心启动时把证书中全部 DNS/IP SAN（按主 `WEB_ORIGIN` 的 scheme 与端口）加入允许的浏览器 Origin；Web 登录、写接口 `Origin` 校验、OAuth 授权回调与 token 换票均接受这些 Origin。
- 浏览器 Cookie 按 host-only 作用域隔离，因此通过中心域名与不同 IP 访问时各自独立登录；中心不要求所有访问都经过单一 origin 或反向代理。
- 连接器 `setup` 从中心 TLS 证书 SAN 推导全部中心 Origin 作为默认 `allowed_origins`，允许保留已有/手工增补；浏览器直连连接器取数时，连接器证书 SAN 需覆盖实际访问地址，浏览器需信任部署 CA。
- 程序不修改客户端 hosts；需要在客户端解析 `center.feedstock.internal`、连接器自动域名或自定义域名时，由用户按输出提示在 Windows `C:\Windows\System32\drivers\etc\hosts` 或 Linux/macOS `/etc/hosts` 添加 `<IP> <域名>`。

## 5. 指纹定义与信任引导

### 5.1 规范指纹

对任意 X.509 证书 `C`：`F(C) = lowercase_hex(SHA-256(DER(C)))`，固定 64 个十六进制字符、小写、无冒号、无 `sha256:` 前缀。等价的跨脚本实现：

```bash
# shell / OpenSSL：先转 DER，再对 DER 取 SHA-256
openssl x509 -in cert.pem -outform DER | sha256sum | awk '{print $1}'
```

```js
// Node.js：X509Certificate.raw 即 DER
import { X509Certificate, createHash } from 'node:crypto';
const fp = createHash('sha256').update(new X509Certificate(pem).raw).digest('hex');
```

```go
// Go
sum := sha256.Sum256(cert.Raw)
fp := hex.EncodeToString(sum[:])
```

`openssl x509 -fingerprint -sha256` 默认输出大写冒号分隔格式，仅可用于人工展示，必须先转为上述规范形式再比较/存储。

- **部署 CA 指纹**：`F(PEM 首张证书)`；`GET /api/v1/ca` 响应头 `X-Feedstock-CA-SHA256` 即该值，连接器/安装器应校验响应头与对响应体首张证书独立计算的结果一致。
- **叶证书指纹**：签发响应 `fingerprint_sha256 = F(certificate_pem)`；`setup` 必须校验其等于对 `certificate_pem` 独立计算的值，并校验 `ca_certificate_pem` 首张证书的指纹等于已信任 CA 指纹。
- 自签部署 CA 模式仅一张自签 CA 证书；组织 CA 信任链按“直接签发叶子的 CA 在前、上级/根 CA 在后”顺序返回，指纹只取首张。

### 5.2 公开 CA 下载与信任引导

- `GET /api/v1/ca`：无认证；`Content-Type: application/pem-certificate-chain`；响应体为部署 CA/信任链 PEM（不含私钥）；固定 `Cache-Control: no-store`；`X-Feedstock-CA-SHA256` 给出部署 CA 指纹；不写审计；未配置 CA 证书时返回 `503 connector.certificate_unavailable`。
- 这是公开证书材料，不是秘密；但**下载成功不等于可信**：未验证 TLS 上同时伪造响应体与响应头是可行的。
- 信任引导必须满足其一：
  1. 用户从中心安装器输出获得 CA 指纹（以及 CA 文件路径/下载地址），`setup` 下载 `/api/v1/ca` 后比对指纹；或
  2. 用户提供已知 CA 文件/指纹，`setup` 直接使用该信任锚；或
  3. 非交互自动化显式传入期望指纹、CA 文件，或显式选择已配置的系统信任库（`--ca-source system`；要求部署 CA 已安装到系统受信任根）；不提供静默默认或跳过校验的开关。
- 确认指纹后，`setup` 保存 CA 文件、把它作为 `ca_cert_file` 并用于校验中心 TLS；之后才调用认证接口与签发接口。若响应头、响应体独立计算值与期望值任一不一致，必须中止并不写入信任/配置。
- 系统信任库模式不写入 `ca_cert_file`：`setup` 先以系统信任根校验中心 TLS，再经已验证 TLS 获取 `/api/v1/ca` 并校验后续证书链；系统信任库未包含该 CA 时直接失败，不回退为跳过校验。
- 签发后 `setup` 还须校验：叶子证书由受信任 CA 签发、SAN 与请求一致、`expires_at` 与叶子 `notAfter` 一致、叶子公钥与本机私钥匹配、`fingerprint_sha256` 与独立计算一致；全部通过后以 `0600` 写入证书/私钥/配置。
- 组织 CA/已有证书路径同样必须校验证书链、私钥匹配、SAN 与有效期，不得跳过校验或静默降级。

## 6. 部署配置（环境变量与默认值）

以下名称由本 ADR 与契约固定，中心、证书脚本、安装器与连接器 `setup` 共用；配置只给路径与受限策略，不把秘密写入环境变量值。

| 变量 | 默认 | 行为与校验 |
| --- | --- | --- |
| `CONNECTOR_CA_CERT_FILE` | 空（未配置） | 部署 CA 证书/信任链 PEM 文件（只读挂载；签发 CA 在首；只含 `CERTIFICATE` 块）。`GET /api/v1/ca` 与签发使用；未配置时 `/ca` 与签发均返回 `503 connector.certificate_unavailable`。 |
| `CONNECTOR_CA_KEY_FILE` | 空（未配置） | 部署 CA 私钥 PEM 文件（只读挂载；与 `CONNECTOR_CA_CERT_FILE` 首张证书匹配）。支持未加密的 RSA、ECDSA 或 Ed25519 私钥（PKCS#1 `RSA PRIVATE KEY`、SEC1 `EC PRIVATE KEY` 或 PKCS#8 `PRIVATE KEY`）；自签部署 CA 默认由安装器生成 RSA 3072。仅同时配置证书与私钥时启用签发；仅配置其一不启用（未配置一侧视为功能关闭），签发返回 `503 connector.certificate_unavailable`。显式配置但文件不可读/解析失败/密钥类型不支持/证书与私钥不匹配属配置错误，启动失败且错误不含秘密；不得静默生成 CA 或降级。 |
| `CONNECTOR_CERT_TTL` | `720h`（30 天） | 叶证书有效期；Go duration 或整数秒；允许 `1h..8760h`（365 天）。`notBefore = 签发时刻 - 5m`，`notAfter = 签发时刻 + CONNECTOR_CERT_TTL`，`expires_at = notAfter`。越界启动失败。 |
| `CONNECTOR_CERT_ALLOWED_DOMAINS` | 空 | 逗号分隔的小写 LDH DNS 后缀（无通配符、无前导点、无端口、无空项）；允许该项本身及其子域。空值不允许任何非 loopback 部署域名。非法项启动失败。 |
| `CONNECTOR_CERT_ALLOWED_CIDRS` | 空 | 逗号分隔的 IPv4/IPv6 CIDR；必须拒绝 `0.0.0.0/0`、`::/0` 与空项。空值不额外允许任何网段（loopback 与请求来源 IP 仍按 4.1 允许）。非法项启动失败。 |
| `CONNECTOR_CERT_MAX_SANS` | `8` | 单次请求允许的 SAN 数量上限；整数 `1..8`（契约 JSON Schema 固定上限 8）；配置更小值时超出返回 `422 validation.failed`（`code=too_many`）；越界启动失败。 |

中心自身访问身份不需要新增变量：由 `WEB_ORIGIN` 的主机名与 `TLS_CERT_FILE` 中非 loopback SAN 推导（未配置 `TLS_CERT_FILE` 时仅使用 `WEB_ORIGIN` 主机名）。允许的浏览器 Origin 同样从 `TLS_CERT_FILE` 的 DNS/IP SAN 推导（未配置时仅有 `WEB_ORIGIN`）。`CONNECTOR_CA_CERT_FILE`、`CONNECTOR_CA_KEY_FILE`、`CONNECTOR_CERT_TTL`、`CONNECTOR_CERT_ALLOWED_DOMAINS`、`CONNECTOR_CERT_ALLOWED_CIDRS`、`CONNECTOR_CERT_MAX_SANS` 仅由中心进程读取。

证书脚本与安装器约定：

- `CENTER_EXTRA_SAN_DNS`、`CENTER_EXTRA_SAN_IPS`：`scripts/gen-certs.sh` 为中心证书追加的 DNS/IP SAN（逗号分隔，去重、校验基本格式；不替代默认 `localhost`/`127.0.0.1`/`center.feedstock.internal`）。`gen-certs.sh` 默认已包含 `center.feedstock.internal`；安装器再把访问主机与 `--extra-san-ips` 写入对应变量。`WEB_ORIGIN` 以访问主机为准，证书其他 SAN 作为额外允许的浏览器 Origin。
- `FEEDSTOCK_CA_CERT`、`FEEDSTOCK_CA_KEY`：`scripts/gen-certs.sh` 的 CA 来源覆盖（自签部署 CA 或组织 CA）；安装器生成/提供部署 CA 时通过它们让中心证书与连接器证书由同一 CA 签发。
- `EXTRA_SAN_IPS`：`scripts/gen-certs.sh` 连接器开发/验收证书的额外 IP SAN，保持既有测试用途；自动签发路径的连接器 SAN 由 `setup` 按实际访问地址派生；`--extra-san` 仅追加显式额外 SAN。

## 7. 后果与限制

- 自签部署 CA 让 Linux 快速部署无需人工逐张签发证书；但部署 CA 私钥由中心主机持有，组织策略不接受该边界时应使用组织 CA 并关闭签发（只提供 CA 证书），连接器改用预签证书；手动签发/组织 CA 预签路径为可选兼容，不阻塞自动签发主路径。
- 没有 CRL/OCSP/在线吊销：证书在有效期内始终可用；私钥泄漏只能通过缩短 `CONNECTOR_CERT_TTL`、重新 `setup` 轮换或更换 CA 缓解。
- 同一 CA 下中心与连接器共享信任根；SAN 策略与中心身份排除是防止连接器冒充中心的关键控制，必须由中心实现严格执行并有负向测试覆盖。
- name constraints 作为纵深防御可能受客户端实现差异影响，不能替代中心侧校验；部署 CA 带约束时必须同时覆盖中心与允许的连接器名字。
- 连接器同机跨设备访问若只能使用中心访问主机名/IP，则自动签发不可用，需独立连接器主机名/IP 或组织 CA 预签证书；`setup` 与安装器应给出可操作提示。
- 本方案不实现 systemd/Windows Service 或浏览器证书信任自动化；系统/浏览器信任安装由安装器与 `setup` 按平台提示执行，失败时明确报告而不静默声称成功。
