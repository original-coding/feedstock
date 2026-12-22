# 连接器（feedstock-connector）实现说明

> 状态：MVP v1 实现文档 · 2026-12-18
> 代码：`src/connector/`（TypeScript/Node，零运行时 npm 依赖）· 测试：`src/connector/test/`
> 上游事实源：`spec/`（接口契约）、`docs/current.md`（业务规则）、`docs/design/systems/connector.md`、`docs/adr/0004`、`docs/adr/0005`、`docs/adr/0011`。
> 相关文档：[连接器终端配置](connector-setup.md) · [连接器 Linux 容器化安装](connector-container.md) · [中心 Linux 安装](center-install.md) · [Windows 连接器人工验收](windows-connector-acceptance.md) · [部署与验收手册](deployment.md)。

## 1. 职责与边界

连接器是安装在数据源一侧的数据平面组件，只使用一个对外 HTTPS 监听端口：

- **本机项目接入**（`POST /v1/projects/ingest`，只接受本机回环直连）：校验输入与密级规则、校验/复制本地文件到内容寻址 blob、生成规范化快照与 `sha256-jcs-v1` 快照 hash、提交中心、在中心确认后原子切换当前快照。
- **凭 ticket 取数**（`POST /v1/files/content`，可跨设备）：先向中心核销一次性 ticket，再按中心返回的项目/路径/hash 定位本地当前清单与 blob，校验 blob 的 SHA-256 后流式返回完整单文件。
- **心跳**：启动即报、之后每 `heartbeat_interval_ms`（默认 15 秒）向中心上报取数地址、软件版本、`storage_dir` 所在磁盘容量与占用。
- **本机接入 CLI 与终端配置**：`feedstock-connector ingest --config <path> --request <path|->` 只封装本机接入接口（PAT 可来自 `--pat`、`--pat-file` 或环境变量）；`feedstock-connector setup` 在终端完成连接器身份、PAT、TLS 与启动配置生成（见 [connector-setup.md](connector-setup.md)）；另有 `--help`/`--version`。不提供取数、状态或远程管理命令。
- **单进程本地存储**：内容寻址 blob + 不可变快照清单 + `current` 指针 + `pending` 恢复标记。

连接器**不做**以下事情（与 ADR-0004/0005 一致）：

- 不裁决全局授权；是否可见、是否可 `fetch_raw`、ticket 是否有效以及文件是否仍是所请求版本由中心在核销时裁决。连接器只做本地凭据校验、核销与本地完整性校验。
- 不向中心回传下载成功/失败、耗时、用户或 hash；不保存取数回执。取数审计只有中心的 ticket 签发/核销。
- 不签发 ticket、不缓存 ticket、不代理项目 ZIP、不提供 HTTP Range、不支持多文件下载。
- 不自动清理历史 blob/manifest；不提供删除入口；不做备份/恢复。
- 不把用户 PAT 或连接器凭据写入磁盘、日志或错误；不记录请求体、文件内容、ticket 明文。
- 不提供第二个数据管理端口或回环 HTTP 入口。

## 2. 配置

`--config <path>` 指向 JSON 文件（示例：`src/connector/config.example.json`）。未知字段、缺失必填项、错误类型或非法 URL 会让加载失败（不会回显配置值/凭据）。

| 字段 | 必填 | 默认 | 说明 |
| --- | --- | --- | --- |
| `connector_id` | 是 | — | 连接器 UUID（中心创建连接器时分配） |
| `credential` | 是 | — | 连接器凭据 `fsc_...`（仅 `[A-Za-z0-9_-]`，最长 512）。用于 `X-Feedstock-Connector-Token` |
| `center_url` | 是 | — | 中心基地址，必须 `https://`，最长 2048。连接器调用 `{center_url}/api/v1/connector/...` |
| `ca_cert_file` | 否 | 系统信任库 | 校验中心 TLS（以及 CLI 校验本机 API TLS）的 CA 证书文件。部署 CA/组织 CA 场景应配置（`setup` 默认写入） |
| `listen_host` | 是 | — | 监听地址，如 `0.0.0.0` 或 `127.0.0.1` |
| `listen_port` | 是 | — | 监听端口，1..65535（接入与取数共用） |
| `tls_cert_file` | 是 | — | 服务端证书（部署 CA 或组织 CA 签发；SAN 需覆盖调用方使用的主机名/IP） |
| `tls_key_file` | 是 | — | 服务端私钥 |
| `public_fetch_url` | 是 | — | 上报给中心的取数地址，必须 `https://`，最长 2048；心跳中作为 `fetch_url` |
| `local_api_url` | 否 | `https://127.0.0.1:<listen_port>` | CLI 调用的本机 API 基地址，必须 `https://` |
| `storage_dir` | 是 | — | 本地存储根目录 |
| `allowed_origins` | 否 | `[]` | 仅取数端点的 CORS 允许来源（如 `["https://localhost:8443"]`）。每项必须是 origin（无路径/查询/凭据），保存为 `URL.origin`（去掉尾部 `/`） |
| `software_version` | 是 | — | 心跳中的软件版本，1..128 字符，无控制字符 |
| `heartbeat_interval_ms` | 否 | `15000` | 心跳周期（整数，1..3600000）。测试可缩短 |

补充：

- 相对路径（`storage_dir`、`tls_cert_file`、`tls_key_file`、`ca_cert_file`）相对**配置文件所在目录**解析；绝对路径按原样规范化。
- 配置加载只做结构/格式校验，不检查证书文件是否存在或可读；缺失的证书/CA 文件在服务启动（或 CLI 初始化）时产生明确错误。
- `allowed_origins` 只影响取数端点的 CORS 响应头；不会拒绝未知 `Origin` 的非浏览器请求（CORS 由浏览器执行）。
- TLS 最低版本 TLS 1.2。中心 HTTP 客户端默认校验证书与主机名（`rejectUnauthorized` 开启）。

## 3. 本地存储布局与语义

```
<storage_dir>/
  blobs/sha256/<sha256>                 内容寻址原文（不可变）
  manifests/<projectKey>/<snapshot>.json 不可变快照清单
  current/<projectKey>.json              {"snapshot_hash":"..."} 当前快照指针
  pending/<projectKey>.json              {"snapshot_hash":"...","phase":"prepared"|"submitted"}
  tmp/                                   写入中的临时文件；启动时清理
```

- `projectKey = sha256(project_name 的 UTF-8 字节)` 的小写十六进制。项目身份为 `(connector_id, project_name)`；本地按 `project_name` 的 `projectKey` 隔离。
- `manifests/<projectKey>/<snapshot_hash>.json` 内容即 `spec/schemas/snapshot-manifest.json`：`schema_version`、`snapshot_hash_algorithm`、`snapshot_hash`、`project`（`tags` 已排序）、`files`（按 `path` 排序、密级已解析）。清单不可变：同一路径已存在时不重写。
- `current/<projectKey>.json` 只含 `snapshot_hash`，通过临时文件 + `fsync` + `rename` 原子替换。
- `pending` 标记与恢复语义见 §3.2。
- 每个修改操作都先在 `tmp/` 写临时文件、`fsync` 文件、`rename` 到目标、尽力 `fsync` 目标目录；失败时删除临时文件，旧目标保持不变。
- 不自动删除历史 blob/manifest；不提供删除入口。

### 3.1 blob 写入与校验

1. 接入时先**读取并哈希所有本地源文件**（流式 SHA-256），与请求 `content_hash` 比对；缺失/不可读或 hash 不匹配时在写任何 blob 之前整次失败。
2. 对每个不同的 `content_hash`：若目标 blob 已存在且哈希校验通过则复用；否则把源文件复制到 `tmp/<hash>.<ts>.<rand>.tmp`，`fsync`，再次计算 SHA-256 校验，`rename` 到 `blobs/sha256/<hash>`，并 `fsync` 目录。
3. 现有 blob 损坏（哈希不符）时按上述流程重写；若并发写入同一 blob，后写者发现目标已有效可安全复用。
4. 取数时在发送任何字节前重新流式校验 blob 的 SHA-256；缺失或不符 → `503 service.unavailable`，不返回数据。校验通过后用 `Content-Length` 流式返回。

### 3.2 pending 与崩溃恢复

一次接入按以下顺序落盘（项目锁内）：

1. 校验输入/密级/源文件/构建 blob 与规范化清单（此时不改变 `current`）。
2. 写 `pending/<projectKey>.json`：`phase="prepared"`（提交中心前）。
3. 提交中心 `POST /api/v1/connector/ingest`。
   - 失败（网络/中心 problem/响应非法/快照 hash 不一致）：删除 `pending` 标记，返回错误；`current` 与既有清单不变。
4. 中心确认成功（`created`/`updated`/`unchanged`）后：
   1. 写 `pending`：`phase="submitted"`；
   2. 写不可变清单 `manifests/<projectKey>/<snapshot_hash>.json`；
   3. 原子写 `current/<projectKey>.json`；
   4. 删除 `pending`；
   5. 返回中心结果（`schema_version`/`status`/`project_id`/`snapshot_hash`）。

恢复规则（服务启动时 `storage.init`，以及每次接入该项目的锁内开头）：

- 清理 `tmp/` 下所有残留项。
- `pending` 为 `prepared`：视为中心未确认，直接删除 `pending`；不切换 `current`。
- `pending` 为 `submitted` 且对应清单存在：把 `current` 切到该清单，删除 `pending`（实现“中心已确认、切换 `current` 前崩溃”的恢复，不重复提交中心，不产生额外版本）。
- `pending` 为 `submitted` 但清单缺失（例如清单写入前崩溃）：丢弃 `pending`，`current` 不变。
- `pending` 文件损坏：删除并继续启动。

崩溃窗口与结果：

| 崩溃时点 | 重新启动后 |
| --- | --- |
| 写 `pending(prepared)` 前 | 无残留；无副作用 |
| `prepared` 之后、中心确认前 | 删除 `pending`；`current` 不变 |
| 中心已提交成功但本地尚未写 `submitted`/清单 | `pending` 为 `prepared`，按“未确认”丢弃；中心已提交的版本仍为 `unchanged` 幂等，重试同请求即可切换本地 |
| 写 `submitted` 后、清单写入前 | 清单缺失，丢弃 `pending`；重试同请求可切换 |
| 清单写入后、切换 `current` 前 | `submitted` + 清单存在 → 启动恢复切换 `current` |
| 切换 `current` 后、删除 `pending` 前 | 恢复幂等地再次写 `current` 并删除 `pending` |
| blob 临时写入期间 | `tmp/` 残留被清理；未被任何清单引用的 blob 不会出现（临时文件从不重命名到最终位置直到校验通过） |

说明与边界：

- 中心 `unchanged` 也会走完整切换流程（清单已存在则保留，`current` 幂等指向同一 hash）。
- 服务运行中若在“清单已写、`current` 切换”阶段失败，`pending(submitted)` 与清单保留；HTTP 返回 500；下一次对该项目的接入或重启会先做恢复（切换到已确认清单）。
- 恢复与写入假设**同一 `storage_dir` 同时只被一个连接器进程使用**；不支持多进程共享存储目录。
- 不清理历史 blob/manifest；磁盘容量由运维处理。

### 3.3 密级与历史

本地在提交前按中心语义解析密级，且只信任**已确认的历史清单**（`manifests/` 下的清单只在中心确认后写入）：

- 已有路径（当前或历史快照中出现过，含曾被移出快照的文件）：省略密级则沿用已记录密级；显式密级与记录不同 → 整次失败 `422 ingest.classification_change`。
- 新路径：省略密级默认 `L2`；显式 `L1`/`L2` 按请求。
- `projectMax` = 历史所有已确认清单中出现过的最高密级（首次成功接入时固定；后续接入不能提高）。新路径密级高于 `projectMax` → 整次失败 `422 ingest.unsupported_classification`。
- 请求出现 `L1`/`L2` 之外的值（`L3`/`L4`/未知/`null` 等）→ 在任何字段/文件检查前整次失败 `422 ingest.unsupported_classification`，绝不降级。
- 请求结构非法 → `422 ingest.invalid_snapshot`；空文件列表 → `422 ingest.empty_files`；字段约束（含重复 path、本地标签上限 10）→ `422 validation.failed`。完整顺序见 §4.2。

## 4. 协议（单端口 HTTPS）

API 前缀 `/v1`。除 `OPTIONS` 预检外只接受 `POST`；未知路径/不支持的方法返回 `404 resource.not_found`（`application/problem+json`，不新增错误码）。

所有响应携带 `X-Request-Id`。请求可带 `X-Request-Id`（`^[A-Za-z0-9_.-]{1,128}$`）；不合法的值会被忽略并生成 `req_<32位十六进制>`。该 ID 写入日志与 problem 的 `request_id`/`instance`，并转发给中心（中心返回的 `request_id` 不会被透传：连接器 problem 始终使用连接器自己的 ID）。

### 4.1 `POST /v1/projects/ingest`

安全：`Authorization: Bearer <用户 PAT>` + `X-Feedstock-Connector-Token: <连接器凭据>`。请求体为 `spec/schemas/ingest-request.json`。

本机来源与认证顺序：

1. **TCP 对端地址**必须是 `127.0.0.1`、`::1` 或 IPv4 映射的 `::ffff:127.0.0.1`；否则 `403 access.denied`（在认证之前）。不读取/不信任 `X-Forwarded-For`、`Forwarded`、`X-Real-IP`。
2. 连接器凭据必须与配置 `credential` 一致（常量时间比较）；缺失/错误 → `401 connector.credential_invalid`。
3. `Authorization` 必须为 `Bearer <PAT>`；缺失 → `401 auth.login_required`；格式错误/超长 → `401 auth.token_invalid`。PAT 的**有效性由中心裁决**（转发给中心）；本地不保存、不记录。
4. 解析并本地校验请求体（§4.2）。
5. 同一项目正在处理时立即 `409 connector.conflict`（带 `Retry-After: 1`，可重试）；不同项目并行。锁在进程内按 `projectKey` 持有；请求完成/失败后释放。项目名在本地校验通过后才尝试加锁。
6. 通过后提交中心；中心确认前不切换 `current`。

本地校验顺序（与中心校验规则一致）：

| 顺序 | 检查 | 错误 |
| --- | --- | --- |
| 1 | 请求体不是合法 JSON/对象；缺 `schema_version`；未知顶层字段；`project`/`files` 缺失或类型错误 | `422 ingest.invalid_snapshot`（带 `errors`） |
| 2 | `schema_version != "1"`（非字符串按结构错误处理） | `422 version.unsupported` |
| 3 | `files` 为空 | `422 ingest.empty_files` |
| 4 | 任一文件 `classification` 不是 `L1`/`L2`（含 L3/L4、未知、`null`） | `422 ingest.unsupported_classification` |
| 5 | 字段约束：项目名/摘要/标签、文件路径/本地路径/摘要/hash 格式、重复 path、未知字段、本地标签 >10 | `422 validation.failed`（`errors` 指明 `project.name`、`files[0].path` 等） |
| 6 | 已有路径密级变更 | `422 ingest.classification_change` |
| 7 | 新路径密级 > 项目最高密级 | `422 ingest.unsupported_classification` |
| 8 | 本地源文件缺失/不可读 | `422 validation.failed`（`files[i].local_disk_path`） |
| 9 | 本地源文件 SHA-256 与 `content_hash` 不一致（含读取后变化） | `422 ingest.hash_mismatch` |
| 10 | 中心提交：网络/TLS/超时 | `503 service.unavailable`（`current` 不变，可重试） |
| 11 | 中心非 2xx problem | 透传中心 `status`/`code`/`title`/`detail`/`errors`（见 §5） |
| 12 | 中心 2xx 但响应不符合 `ingest-result.json`、或返回的 `snapshot_hash` 不等于本地计算值 | `503 service.unavailable`（不切换） |

字段规则（与 `spec/schemas/ingest-request.json` + `spec/canonicalization.md` 一致）：长度按 Unicode 码点计数；文本原样使用（不 trim/不改大小写/不做 Unicode 归一化）；文件 `path` 为相对 POSIX 路径（不以 `/` 开头或结尾、无空段/`.`/`..`、无 NUL、≤4096）；`content_hash` 为 64 位小写十六进制；标签允许重复、按 UTF-8 字节序排序后进入 hash；本地接入最多 10 个标签（中心最多 128，中心仍独立校验）。

成功响应 `200`：`spec/schemas/ingest-result.json`（中心结果：`schema_version`、`status`、`project_id`、`snapshot_hash`）。

### 4.2 `POST /v1/files/content?file_id=<uuid>`

安全：`Authorization: Bearer <ticket>`（一次性 ticket，来自中心 `POST /api/v1/files/fetch-ticket`）。可跨设备；不要求回环。

处理顺序：

1. 取数端点 CORS 处理（§4.4）；`OPTIONS` 预检返回 `204`。
2. 解析 `Authorization`：缺失/非 `Bearer`/超长 → `401 ticket.invalid`。
3. `file_id` 必须恰好出现一次且为 UUID；缺失/非法/重复 → `422 validation.failed`（`errors[].field="file_id"`）。本地校验失败不会调用中心。
4. 调中心 `POST /api/v1/connector/tickets/redeem`，头 `X-Feedstock-Connector-Token`，体 `{schema_version:"1", ticket, file_id}`；**不转发送给中心的 ticket 的 `Authorization` 头，ticket 不出现在 URL**。
   - 中心网络/TLS/超时 → `503 service.unavailable`。
   - 中心非 2xx problem → 透传（§5）；不返回文件数据。
   - 中心 2xx 响应不符合 `ticket-redemption.json`、`file.file_id` 与请求不一致 → `503 service.unavailable`。
5. 按返回的 `project_name`/`path`/`content_hash` 定位本地当前清单（`current` → 清单）；要求清单存在、项目名一致、路径存在且 `content_hash` 等于核销返回的 hash；否则 `503 service.unavailable`。
   - 说明：`snapshot-manifest.json` 不包含 `project_id`，本地清单/指针也未存 `project_id`；连接器的项目身份是 `(connector_id, project_name)`，因此定位使用 `project_name+path+content_hash`，核销响应的 `project_id` 不参与本地匹配（见 §10 偏差）。
6. 校验本地 blob 的 SHA-256 等于 `content_hash`；缺失/不符 → `503 service.unavailable`（不发送任何字节）。**注意：ticket 在步骤 4 已被中心核销；本地校验失败后需要重新签发 ticket。** 这是“先核销、后校验本地数据”的必然结果，连接器不回传失败给中心。
7. 通过后流式返回完整文件（无 Range/ZIP/多文件）。

成功响应头：

| 头 | 值 |
| --- | --- |
| `Content-Type` | `application/octet-stream` |
| `Content-Length` | blob 字节数 |
| `Content-Disposition` | `attachment; filename*=UTF-8''<RFC 5987 编码的路径末段文件名>` |
| `X-Feedstock-Content-Hash` | `content_hash`（64 位小写十六进制） |
| `Accept-Ranges` | `none` |
| `Cache-Control` | `no-store` |
| `X-Content-Type-Options` | `nosniff` |
| CORS 头 | 见 §4.4（允许的 Origin） |
| `X-Request-Id` | 回显/生成的请求 ID |

- **Range**：不支持；带 `Range` 的请求被忽略，始终返回 `200` 完整文件（无 `206`/`Content-Range`）。
- **ZIP/多文件**：不存在归档端点；`file_id` 重复返回 `422`；`/v1/files/zip` 等未知路径返回 `404`。
- 连接器不缓存/不签发 ticket；并发核销由中心保证只成功一次（其余按中心 problem 透传 `409 ticket.used`）。

### 4.3 心跳（连接器 → 中心）

- 启动监听后立即发送一次，然后每 `heartbeat_interval_ms`（默认 15000）发送一次；同一时刻最多一个在途心跳。
- `POST {center_url}/api/v1/connector/heartbeat`，头 `X-Feedstock-Connector-Token`、`X-Request-Id`（每次生成）；体符合 `spec/schemas/heartbeat.json`：
  - `fetch_url = public_fetch_url`
  - `software_version = config.software_version`
  - `disk_capacity_bytes` / `disk_used_bytes`：对 `storage_dir` 执行 `statfs`（容量 = `bsize * blocks`，占用 = `bsize * (blocks - bfree)`，非负整数，限制在安全整数内；`statfs` 失败时回退 `0/0`）。
- 非 2xx 或传输失败只写 `warn` 日志（状态码/错误码，无响应体），不重试更快、不影响接入/取数，下个周期继续；成功心跳不逐条写日志。
- 心跳不写审计、不携带用户 PAT。中心按收到时间判断 `last_seen_at`/离线（>60 秒）。
- 日志示例（失败）：`{"time":"...","level":"warn","msg":"heartbeat rejected by center","request_id":"req_...","status":500,"code":"internal.error"}`。

### 4.4 CORS（仅取数端点）

- 仅当请求 `Origin` 与 `allowed_origins`（规范化后的 origin）精确匹配时，取数端点的成功与错误响应（含 `404` 方法错误）返回：
  - `Access-Control-Allow-Origin: <origin>`
  - `Access-Control-Expose-Headers: Content-Disposition, X-Feedstock-Content-Hash`
  - `Vary: Origin`
- `OPTIONS /v1/files/content`：`204`，`Access-Control-Allow-Methods: POST`、`Access-Control-Allow-Headers: Authorization, Content-Type`、`Access-Control-Max-Age: 600`、`X-Request-Id`，允许的 Origin 额外带 `Access-Control-Allow-Origin` 与 `Vary: Origin`。预检不需要认证。
- 未配置或未知的 `Origin`：不返回 CORS 头；非浏览器调用方仍可正常取数（不做 Origin 拒绝，浏览器按缺少 ACAO 阻止读取）。
- 接入端点不开放 CORS：`OPTIONS /v1/projects/ingest` 返回 `404` 且无 CORS 头。

### 4.5 错误响应

错误均为 `application/problem+json`（`spec/schemas/problem.json`）：`type = urn:feedstock:error:<code>`、`title`、`status`、可选 `detail`/`errors`、`instance = request_id`、`code`、`request_id`。校验错误 `errors` 只含 `field`/`message`（可选 `code`），不回显输入值或文件内容。

连接器本地产生的错误码：`access.denied`(403)、`auth.login_required`(401)、`auth.token_invalid`(401)、`connector.credential_invalid`(401)、`connector.conflict`(409)、`version.unsupported`(422)、`ingest.empty_files`(422)、`ingest.invalid_snapshot`(422)、`ingest.hash_mismatch`(422)、`ingest.classification_change`(422)、`ingest.unsupported_classification`(422)、`validation.failed`(422)、`ticket.invalid`(401)、`service.unavailable`(503)、`internal.error`(500)、`resource.not_found`(404，未知路径/方法)。

## 5. 中心错误映射

中心返回非 2xx 时：

1. 若响应体是合法 problem（`code` 匹配 `^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`），连接器透传：`code`、HTTP 状态码（中心 HTTP 状态为 400..599 时用它；否则用中心体中的 `status`，再否则 503）、`title`（中心非空则保留，否则按 code 生成）、`detail`、`errors`（清洗：仅保留非空 `field`/`message`，限制数量/长度）。`type` 重新生成为 `urn:feedstock:error:<code>`；`request_id`/`instance` 始终用连接器自己的请求 ID。因此中心 `409 connector.conflict`、`422 ingest.hash_mismatch`/`ingest.classification_change`/`ingest.unsupported_classification`/`ingest.invalid_snapshot`、`401 auth.token_invalid`/`auth.token_expired`、`403 access.denied`、`503 service.unavailable`、`409 ticket.used`、`401 ticket.expired`/`ticket.invalid`、`401 connector.credential_invalid` 等均保持语义。
2. 若中心响应不是合法 problem（非 JSON、缺 code、未知形状）：按 HTTP 状态回退：
   - 400 → `validation.failed`(400)；422 → `validation.failed`(422)；403 → `access.denied`(403)；404 → `resource.not_found`(404)；409 → 接入 `connector.conflict`(409) / 核销 `ticket.used`(409)；401 → 接入 `auth.token_invalid`(401) / 核销 `ticket.invalid`(401)；其余（含 5xx、418 等）→ `service.unavailable`(503)。
3. 中心不可达（连接失败、TLS、超时、响应过大）：`503 service.unavailable`。
4. 中心 2xx 但响应体不符合 `ingest-result.json`/`ticket-redemption.json`，或接入返回的 `snapshot_hash` 与本地计算值不同、核销返回的 `file_id` 与请求不同：`503 service.unavailable`，不切换 `current`、不返回数据。
5. 失败的接入不会留下指向不完整快照的 `current`；错误 detail 不包含原文本地路径、请求体、凭据或 ticket。

## 6. 本机接入 CLI 与进程入口

### 6.1 服务进程

```sh
node dist/server.js --config /path/to/connector.json
# 打包后的 wrapper 等价入口：
feedstock-connector serve --config /path/to/connector.json
```

- 启动顺序：读取并校验配置 → 读取 TLS/CA → `storage.init`（清理 `tmp/`、恢复 `pending`）→ 打开 HTTPS 监听 → 立即心跳并启动周期心跳 → 输出 `connector listening` JSON 日志。
- `SIGINT`/`SIGTERM`：停止心跳、关闭监听（含存活连接），输出 `connector stopped`，退出码 0。
- 日志：stdout 上的 JSON lines（`time`、`level`、`msg`，请求完成日志另含 `request_id`、`method`、`path`（仅 pathname，不含查询串）、`status`、`duration_ms`，错误响应另含 `code`）。不记录 Authorization、cookie、请求体、响应体、文件内容、凭据、ticket 或本地绝对路径。启动/恢复/心跳失败只记元数据。
- 参数：`--config <path>`；`--help`/`-h`；`--version`/`-V`；错误参数退出码 2；启动失败退出码 1（JSON 错误日志，不含凭据）。

### 6.2 CLI（本机接入与终端配置）

```sh
feedstock-connector ingest --config <path> --request <path|-> [--pat <PAT> | --pat-file <path>]
feedstock-connector setup [options]
feedstock-connector --help
feedstock-connector --version
```

- `dist/cli.js` 提供 `ingest`、`setup`、`--help`、`--version`；`fetch`/`status`/`serve`/`list`/`download` 等一律 `unknown command` 退出码 2。`serve` 是打包 wrapper 的服务入口，不属于 `dist/cli.js` 的命令集；打包入口 `feedstock-connector --help` 列出 `setup`/`serve`/`ingest`，`setup --help`、`ingest --help`、`serve --help` 分别显示对应命令的用法。
- PAT 优先级：`--pat` > `--pat-file` > `FEEDSTOCK_PAT` > `FEEDSTOCK_PAT_FILE`；都没有 → 退出码 2。PAT 不写入输出/错误/日志。`setup` 写出的 `secrets/pat.txt` 可直接作为 `--pat-file`。
- `setup` 的交互/非交互流程、CA 指纹核对、所有权约束、自动签发与已有证书路径见 [connector-setup.md](connector-setup.md)；`setup` 不启动服务。
- CLI 读取配置得到 `local_api_url`、`connector credential`、`ca_cert_file`；向 `{local_api_url}/v1/projects/ingest` 发送 `POST`（HTTPS，校验本机证书），头 `Authorization: Bearer <PAT>`、`X-Feedstock-Connector-Token`、`Content-Type: application/json`。
- `--request -` 从 stdin 读取原始请求 JSON；否则按当前目录解析文件路径。CLI 不做请求语义校验（由连接器服务校验），只负责传输并呈现结果。
- 输出与退出码：
  - `0`：成功；stdout 输出 ingest-result JSON（单行）；stderr 为空。
  - `1`：请求/API/网络错误；stdout 为空；stderr 输出 problem+json（或无法读取请求文件/无法连接本机 API 的错误说明，不含凭据）。
  - `2`：用法或配置错误（未知命令/选项、缺参数、缺 PAT、配置非法）。
- CLI 不提供重试、并发或 `--insecure` 选项；所有调用都经本机 HTTPS 与连接器配置的 CA。

## 7. 打包、安装与运行

### 7.1 构建与打包

```sh
cd src/connector
npm install          # 仅开发依赖：typescript、@types/node、tsx
npm run build        # tsc -> dist/
npm run package      # 构建 + 获取/校验官方 Node 运行时 + 打包 Linux tar.gz 与 Windows zip + 完整校验
npm run verify-package
```

`npm run package`：

- 产出 `dist-package/feedstock-connector-<version>-linux-x64.tar.gz` 与 `dist-package/feedstock-connector-<version>-windows-x64.zip`（不提交，`dist-package/` 已 gitignore）。
- 两个包都内置官方 Node LTS 运行时（默认 `v22.22.2`，`FEEDSTOCK_NODE_VERSION` 可覆盖）：Linux 为 `runtime/bin/node`，Windows 为 `runtime/node.exe`；均附带 `runtime/LICENSE`。运行时不使用构建机 `process.execPath`，而是从 nodejs.org 或镜像下载官方归档，按官方 `SHASUMS256.txt` 校验 SHA-256 后缓存到 `src/connector/tmp/node-runtime-cache/`；每次构建重新核对缓存，不匹配则丢弃重下。网络不可用且缓存不完整时非零失败、明确报错，不会省略 Windows 包。`FEEDSTOCK_NODE_MIRROR`/`NODE_DIST_MIRROR`（逗号分隔）可指定优先镜像，`FEEDSTOCK_NODE_OFFLINE=1` 仅使用缓存。
- Linux 包内容：`dist/`、`runtime/bin/node`、`runtime/LICENSE`、`bin/feedstock-connector`（POSIX sh wrapper，支持 `setup`/`serve`/`ingest`/`--help`/`--version`）、`skills/`（`feedstock-data-governance` 与 `feedstock-retrieval`）、`config.example.json`、`README.md`、`docs/connector.md`、`docs/connector-setup.md`、`BUILD-INFO.json`。
- Windows 包内容：`dist/`、`runtime/node.exe`、`runtime/LICENSE`、根目录 `feedstock-connector.cmd` 与 `feedstock-connector.ps1`（定位 `runtime\node.exe` 并原样转发参数与退出码）、`feedstock-connector-tray.cmd`/`.ps1`（托盘后台应用）、`install-connector-windows.cmd`/`.ps1`（安装/更新脚本）、`uninstall-connector-windows.cmd`/`.ps1`（卸载脚本）、`bin/feedstock-connector.cjs`（分发 `serve` → `server.js`，其余 → `cli.js`）、`skills/`、`config.example.json`、`README.md`、`docs/*`、`BUILD-INFO.json`。
- 不打包 `node_modules`、测试、TypeScript 源码、秘密文件或构建机绝对路径；目标机无需安装 Node/npm。
- `BUILD-INFO.json` 记录 `package`/`version`/`platform`/`arch`/`entrypoint`、`node_version`/`node_binary`、`runtime{version,source,archive,archive_sha256,binary,binary_sha256}`、`commit`/`commit_short`/`built_at` 与除自身外的全部文件 SHA-256（`files`）。
- 自动解压到 `dist-package/verify-linux/` 与 `dist-package/verify-windows/` 并运行 `scripts/verify-package.ts`：Linux 包完整冒烟（`--help`/`--version`/`setup --help`/`serve --help`/`ingest --help`、入口对带空格路径的配置读取、对 fake 中心执行非交互 `setup` 并用生成配置启动 `serve`/心跳/`ingest`/停止、对另一 fake 中心完成 `ingest` created+unchanged、ticket 核销与流式取数、优雅退出与日志脱敏）；Windows 包检查归档结构、CLI/托盘/安装脚本内容与 CRLF、运行时 PE 头、`BUILD-INFO` 文件/运行时哈希、与缓存官方归档的校验和链、与 Linux 包共享文件的一致性，并用宿主 Node 交叉验证 launcher 的参数转发与退出码；Windows 原生执行（`.cmd`/`.ps1`/`node.exe`/WinForms 托盘/安装更新/证书存储/交互 TTY）在 Linux 上明确标记跳过，不计为通过。任何已执行检查失败则 `npm run package` 非零退出。
- 单独重验：`npm run verify-package`（默认取 `dist-package/` 下最新 Linux tar.gz 与 Windows zip，两者缺一即失败；可传 `--linux-only`/`--windows-only` 或显式产物路径）。跳过验证：`node scripts/package.mjs --skip-verify`。
- 打包依赖系统 `tar`、`python3`（创建/检查 Windows zip）、`git`（记录 commit，缺失时记为 `unknown`）；验证阶段另需 `openssl` 生成测试证书与 `python3`。

### 7.2 解压与运行

```sh
tar -xzf feedstock-connector-0.1.0-linux-x64.tar.gz
cd feedstock-connector-0.1.0-linux-x64
./bin/feedstock-connector --help                 # 列出 setup / serve / ingest
./bin/feedstock-connector setup --install-dir /etc/feedstock/connector
./bin/feedstock-connector serve --config /etc/feedstock/connector/connector.json
./bin/feedstock-connector ingest --config /etc/feedstock/connector/connector.json \
  --request request.json --pat-file /etc/feedstock/connector/secrets/pat.txt
```

- `config.example.json` 使用 Linux 生产默认端口 `9044`；Windows `setup` 默认监听 `9045`（与 Linux 生产/开发/验收端口隔离），手工配置 Windows 时请按 `9045` 调整示例。
- `setup` 生成 `connector.json`（0600，不含 PAT）、`secrets/pat.txt`、`secrets/ca.crt`、`secrets/tls.crt`、`secrets/tls.key` 与 `storage/`；`config.example.json` 仅用于手工配置（字段与 setup 产物一致，凭据为占位符）。
- `setup` 会把包内 `skills/` 安装/更新到 `<安装目录>/skills/`（Windows 安装脚本也执行同样布局）；外部 agent 通过技能目录符号链接使用，技能配置跟随 `<安装目录>` 中的 `connector.json` 与 `secrets/pat.txt`。技能目录不在 `data/` 内，升级 `data/` 时保留。
- Linux wrapper 用包内 `runtime/bin/node` 启动 `dist/cli.js`（`setup`/`ingest`/默认）或 `dist/server.js`（`serve`）；`--help`/`-h` 打印包级用法（含 setup/serve/ingest）。不依赖系统 Node。
- Windows：解压 zip 后可直接运行 `feedstock-connector.cmd setup` / `serve` / `ingest`，或运行 `install-connector-windows.cmd` 安装到 `%LOCALAPPDATA%\feedstock-connector`（可用 `-InstallDir`）；安装后在 Windows“应用和功能”中注册卸载项，开始菜单也提供卸载入口，默认保留 `data\`，`uninstall-connector-windows.cmd -PurgeData` 可同时删除数据目录；托盘应用由用户从开始菜单快捷方式自行启动（`-Start` 可安装后立即启动），开机自启动可选（`-AutoStart` 或托盘菜单 `Start with Windows`）；数据目录为 `<安装目录>\data`，技能目录为 `<安装目录>\skills`，升级时保留数据目录并替换技能目录。托盘/安装设计见 [design/windows-connector-tray.md](design/windows-connector-tray.md)，实机验收见 [windows-connector-acceptance.md](windows-connector-acceptance.md)。参数中的带空格路径用双引号，入口原样转发参数并返回相同退出码（`0` 成功、`1` 运行/中心/签发错误、`2` 用法或配置错误）。PowerShell 执行策略阻止 `.ps1` 时改用 `.cmd` 或 `powershell -ExecutionPolicy Bypass -File ...`。
- 需要系统 glibc 等基础运行库与包内 Node 二进制匹配；不需要 `npm install`。
- 运行前准备：中心可达、连接器证书与私钥、部署 CA/组织 CA（`ca_cert_file`）、`storage_dir` 可写、`listen_port` 可绑定；调用方（浏览器/CLI/MCP）本机信任部署 CA 或组织 CA。
- 数据源本地文件路径（`local_disk_path`）只在接入请求中使用，不提交中心。

### 7.3 平台与验证范围

- **Linux x64**：构建、打包、解压、`setup`（非交互，对 fake 中心）、`serve`、心跳、`ingest`、ticket 取数与取数后校验已由 `verify-package` 与 `scripts/package-connector.sh` 执行；`scripts/package-connector.sh --smoke` 另对开发栈做真实接入冒烟。
- **Windows x64**：交付 zip 内置官方 `node.exe`、`.cmd`/PowerShell 入口、托盘应用与安装/更新脚本；自动化检查归档结构、运行时/文件哈希、官方校验和链、CLI/托盘/安装脚本内容与 CRLF，并用宿主 Node 验证 launcher 的参数转发、带空格路径与退出码。真实 Windows 上的 `.cmd`/`.ps1` 执行、WinForms 托盘、安装/更新、启动项、证书存储与交互式 `setup` 需按人工验收清单在 Windows 机器上完成，Linux 自动化不宣称其已通过。
- **macOS**：不提供安装包，未验证。
- 连接器服务化（systemd/Windows Service）、代码签名/自动更新、反向代理/NAT 后的 `public_fetch_url`、跨平台文件锁不在本轮实现/验证范围；Linux 运维使用 [连接器 Linux 容器化安装](connector-container.md) 的离线镜像包，Windows 使用托盘安装/更新脚本（[design/windows-connector-tray.md](design/windows-connector-tray.md)），两者都在安装目录 `data/` 保留数据，且不改变本文的协议、配置与存储语义。

## 8. 与中心的边界与契约/实现偏差

1. **`project_id` 不落本地**：`snapshot-manifest.json` 无 `project_id`，`current`/`pending` 按设计只存 `snapshot_hash`。取数时按中心核销返回的 `project_name` + `path` + `content_hash` 定位本地清单；`project_id` 不参与匹配。项目身份仍由 `connector_id + project_name` 唯一确定。
2. **problem 的 `request_id`/`instance`**：连接器始终使用自己的请求 ID（透传中心问题时不保留中心 ID）；`type` 按 `code` 重新生成，`title`/`detail`/`errors` 尽量保留中心值。
3. **中心 500/未知形状响应**：非 problem 的 5xx/未识别状态映射为 `503 service.unavailable`（不把中心内部错误细节透出）。合法 problem 的 `500 internal.error` 仍按中心 problem 透传 500。
4. **`Content-Disposition` 文件名**：使用路径末段（basename）的 RFC 5987 编码；不携带目录部分。
5. **Range**：被忽略并返回完整 `200`（而非 `416`/`206`）；`Accept-Ranges: none`。
6. **历史密级与项目最高密级**：本地从已确认清单集合推导（中心以数据库历史为准）；若本地存储被手工清空/破坏，本地可能放行、由中心最终拒绝（中心始终独立校验）；反之本地可能比中心更严格（例如历史清单被删）。正常流程两者一致。
7. **本地错误码与中心错误码差异**：本地字段校验用 `validation.failed`，中心对字段错误用 `ingest.invalid_snapshot`；本地结构错误用 `ingest.invalid_snapshot`。路径/标签/重复 path 等本地拒绝时不会到达中心。
8. **ticket 已核销后本地核对失败**：返回 `503 service.unavailable`，但 ticket 已被中心消费；调用方需重新签发 ticket（连接器不回传失败，符合 ADR-0005）。
9. **`X-Request-Id`**：接入/取数/心跳转发到中心；中心与连接器的响应均回显连接器请求 ID，用于串联日志、审计与错误响应。
10. **单进程假设**：项目锁为进程内锁，`pending` 恢复与 `tmp/` 清理假设单进程独占 `storage_dir`；多进程共享同一目录不受支持。
11. **接入成功但 `current` 切换失败**：返回 `500 internal.error`；`pending(submitted)` + 清单保留，由重启或该项目下次接入恢复；中心已确认的版本仍幂等。正常不会出现，属于故障注入覆盖路径。
12. **空文件（0 字节）**：允许（其 SHA-256 为 `e3b0c442...`）；`summary` 仍必须非空。
13. **额外响应头**：`Cache-Control: no-store`、`X-Content-Type-Options: nosniff`、`Accept-Ranges: none`、`Retry-After`（本地冲突）等不属于问题字段，不影响契约。

## 9. 运行与测试命令

```sh
cd src/connector
npm test             # pretest 先构建；node --import tsx --test test/*.test.ts
npm run build        # tsc -p tsconfig.json
npm run typecheck    # tsc --noEmit
npm run package      # 构建 + 获取运行时 + 打包 Linux/Windows + 完整校验
npm run verify-package
```

- 测试不依赖真实中心：每个测试套件用 `openssl` 在 `src/connector/tmp/` 临时生成 CA/服务端证书，启动本地 fake HTTPS 中心（实现 heartbeat/ingest/tickets redeem 三个连接器协议端点），连接器进程内启动（或由 CLI/打包验证以子进程启动），存储与数据均在 `tmp/` 临时目录，结束清理。
- 测试覆盖：固定快照向量（`spec/fixtures/snapshot-hash-v1.json` 两向量 + 乱序/请求元数据不影响 hash）、本机来源（回环允许、非回环拒绝且伪造转发头无效）、正向接入（创建/更新/幂等/密级继承/移除-恢复/历史保留）、负向接入（结构/版本/空列表/L3-L4/字段/路径/标签/重复 path/hash 不匹配/文件缺失/密级变更/高于最高密级/认证组合/中心错误透传）、原子写与并发读者、同项目冲突/不同项目并行/锁释放、崩溃恢复（pending submitted/prepared/缺清单/损坏/临时文件）、取数（核销、错误映射、并发一次性、blob 缺失/篡改、响应不匹配、CORS、无 Range/ZIP、不回传下载结果）、心跳（字段/周期/失败重试/中心宕机恢复）、CLI（命令面/退出码/stdin/--pat/env/错误不泄密）、敏感信息（日志/错误/problem 不含 PAT/凭据/ticket/内容/请求体）。
- 打包相关测试（`test/package-*.test.ts`）覆盖运行时版本/校验和解析、镜像选择与离线模式、Linux wrapper 与 Windows launcher 的参数转发/退出码、入口脚本内容与包内容禁止项；测试不访问网络。
- 测试文件与说明见 `tests/connector/README.md`。
- 非回环来源测试需要本机存在一个非回环 IPv4 地址（自动读取网卡）；没有时该用例会跳过。IPv6 `::1` 的判定由单元测试覆盖。

## 10. 已知遗留与风险

- Windows 原生执行（`.cmd`/`.ps1`/`node.exe`/证书存储/交互 TTY）与 macOS 未验证（见 §7.3）；Windows 包本身的结构、哈希与入口脚本由 Linux 自动化检查，真实运行按 [windows-connector-acceptance.md](windows-connector-acceptance.md) 人工验收，未完成前不写“Windows 已验证”。
- 磁盘清理、历史版本保留策略未实现（按设计不自动清理）；大文件场景下取数会读两遍 blob（校验 + 流式发送），超大文件的内存/IO 预算未专门压测。
- 本地项目锁仅进程内有效；多实例共享 `storage_dir` 不受支持。
- `storage_dir` 所在磁盘写满、目录权限错误等 I/O 故障只做错误映射与恢复语义处理，未做容量预警。
- 心跳使用 `statfs` 估算文件系统容量/占用；在特殊文件系统上可能失败并回退 `0/0`（日志可见心跳被中心接受）。
- 连接器与真实中心的联调由后端 E2E 与 `scripts/e2e-installers.sh` 验证；本组件的单元/集成测试使用 fake center。
- 连接器不实现审计、用户/授权管理或连接器生命周期管理；这些都在中心。
