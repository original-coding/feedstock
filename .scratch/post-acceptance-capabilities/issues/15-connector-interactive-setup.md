Status: done
Type: task
Area: deployment
Blocked by: 11, 12
Write scope: `src/connector/src/cli.ts`, `src/connector/src/setup.ts`（或等价新文件）, `src/connector/src/config.ts`, `src/connector/test/setup*.test.ts`, `docs/connector-setup.md`

# 15 连接器终端交互式 setup

## 背景

连接器当前需要先在中心后台创建连接器、重置/复制凭据和 PAT，再手工编辑配置 JSON、CA、TLS 证书和端口。需要把这条配置流程收进连接器命令行的终端交互，使 Linux/Windows 用户在一个命令内完成身份、端口、TLS 与配置。

## 范围

- 新增 `feedstock-connector setup`（同时支持 `node dist/cli.js setup` 调用），交互式为主，支持非交互参数供测试。**核心产物是可启动的 `connector.json` 和配套凭据文件，不要求启动服务**。支持两条获取路径并可混合：
  - 终端引导：登录中心后创建/复用连接器、PAT，并申请证书；
  - 后台手动/已有配置：用户在 Web/API 创建好连接器、凭据和 PAT，setup 接受已有 connector_id、连接器凭据、PAT、CA/证书/私钥并落盘；
  - `setup` 的每个凭据/证书步骤都要能单独选择“终端创建/自动申请”或“使用已有/手动提供”，不要把两条流程写死为互斥。
  - 配置路径/安装目录、中心 URL、CA 信任（文件、系统信任或从中心公开 CA 下载接口获取）、监听主机/端口、`public_fetch_url` 的主机、`storage_dir`、`allowed_origins`、软件版本等；写配置前校验并采用 `0600` 权限。
  - CA 引导流程：中心 URL 确定后可下载部署 CA/信任链；首次必须显示下载到的 CA 指纹并与中心安装器输出核对（或接收调用方提供的已知 CA 文件/指纹），不能仅凭下载行为静默信任。确认后保存 CA 文件、写入 `ca_cert_file`，并按平台提示/权限安装到系统信任；非交互模式用显式指纹或 CA 文件完成。
  - 身份与 token：
    - **登录/使用的必须是连接器所属数据源账户**（不是管理员或共享服务账号）；终端提示明确说明这一点；支持已有 PAT（参数/环境变量/文件）或终端登录用户名/密码；
    - 登录走现有 `/auth/login`；如 `password_change_required`，在终端引导改密并重新登录；不保存用户密码；
    - 未提供可用 PAT 时，通过认证会话调用现有 `/pats/create` 创建命名 PAT，保存到独立 `0600` 文件并提示路径/有效期，不打印 token；
    - 未提供连接器身份时，调用现有 `/connectors/create` 创建连接器，把返回的只显示一次凭据写入配置（不打印）；支持复用已有 connector_id/credential，但必须校验连接器 owner 与登录账户一致；不一致时拒绝继续并提示改用 owner 账户或由 owner 执行 setup；管理员不得借 setup 转移所有权或取得明文凭据；连接器凭据重置/撤销等管理能力如提供，必须走现有 API 并写审计。
  - TLS：
    - 终端引导：自签部署 CA 模式：本机生成密钥对，将公钥与 SAN 经任务 11 的签发接口提交中心，保存服务端签发的证书；校验证书与 CA/私钥匹配；
    - 手动签发/已有证书：支持用户提供已签发的组织证书/私钥或后台签发结果；也支持 setup 生成密钥并输出待签公钥/SAN（或等价证书请求）供中心后台/接口或组织 CA 手动签发，再回填证书；
    - SAN 只从实际 `public_fetch_url`/监听地址和 loopback 派生，不提供任意 SAN 输入；中心拒绝超出部署允许范围的 SAN 时给出可操作提示；
    - `public_fetch_url` 的 DNS/IP SAN 与实际访问地址一致；不默认跳过中心 TLS 校验；不把 CA 私钥写入连接器配置。
  - 可选把部署 CA 安装到当前用户/系统信任（Linux 与 Windows 的可行路径；权限不足时给出明确提示，不静默声称完成）；
  - 写入后加载配置做本地校验；可选验证中心连通/凭据可用，但不要求自动启动服务；输出下一步 `serve` 命令和配置/秘密文件位置（`connector.json`、PAT 文件、TLS 文件等，均 `0600`）。服务启动配置不含 PAT；`ingest` 通过 PAT 文件/环境变量使用数据接入凭据。
- `ingest` 支持从 PAT 文件读取（或安全的环境变量），新增/复用的选项需写进 `--help`；不改原有 `--pat`/env 行为。setup 生成的 PAT 文件应可直接被 ingest 使用。
- 所有终端输出/错误/日志不打印密码、PAT、连接器凭据、ticket；stdin 密码在可行平台不回显。
- 在测试中覆盖“当前登录账户不是 connector owner”路径：setup 必须拒绝复用/签发，不产生副作用；管理员身份也不能绕过所有权绑定。
- 测试使用 fake HTTPS 中心和临时目录覆盖：交互/非交互路径、新建 PAT/连接器、已有凭据复用、强制改密、错误凭据、CA 校验失败、证书签发失败、配置权限、目录不存在/不可写、端口占用、Windows 风格路径（node:path）。测试不使用真实凭据。
- 不实现 systemd/Windows Service 注册；不修改中心 API（沿用任务 11）。

## 验收

- 在 Linux 上可用 `setup` 对一个临时/真实中心完成从登录到可启动配置的完整流程；非交互模式可被自动化测试驱动。
- 配置经现有 `loadConfig` 可读；`serve` 能使用生成的证书/凭据；不出现任何 secret 明文输出。
- 默认的“终端登录创建 + 向部署 CA 自动申请证书”路径必须可用；组织证书/手动已有证书是可选兼容路径，若实现需验证，但不阻塞主验收。
- 未提供 CA 或证书校验失败时不会静默降级。
- 测试全绿；Windows 实机流程留给任务 18。

## 验证

- 运行连接器测试与 fake 中心集成测试；用真实临时部署做一次交互/非交互 setup（任务 17 可复用），并检查文件权限、配置内容、日志不含 secret。

## Comments

### 交付信息

- 分支：`t15-connector-setup`
- 实现提交：`beb4f95`（`feat(connector): 实现连接器终端交互式 setup`）；本交付记录随后单独提交。
- 改动范围：
  - `src/connector/src/setup.ts`（新增：参数解析、交互/非交互流程、预检、所有权校验、产物写入与摘要）
  - `src/connector/src/setup-tls.ts`（新增：SAN 派生、密钥生成、CA/证书/指纹/链/有效期/私钥匹配校验、系统信任安装）
  - `src/connector/src/setup-center.ts`（新增：中心用户/认证/PAT/连接器/CA/签发 HTTPS 客户端与 problem 解析）
  - `src/connector/src/cli.ts`（新增 `setup` 命令分派；`ingest` 新增 `--pat-file` / `FEEDSTOCK_PAT_FILE`）
  - `src/connector/test/setup-*.test.ts`、`test/helpers/{fake-setup-center,setup-certs,setup-io,setup-testkit}.ts`（新增）
  - `docs/connector-setup.md`（新增）
- 未改：`src/connector/README.md`、`config.example.json`、`scripts/package.mjs`、`verify-package.ts`、`scripts/package-connector.sh`、`docs/connector.md`、中心 API、共享索引；`config.ts` 未改（复用现有 `loadConfig`/`parseConfig`）。

### 用法与非交互参数

入口：`feedstock-connector setup`（打包 wrapper）与 `node dist/cli.js setup`（源码构建）。交互模式需要 TTY；`--non-interactive` 或 stdin 非 TTY 时按非交互执行。完整选项见 `setup --help`。

```sh
# 已有 PAT + 新建连接器 + 下载部署 CA 核对指纹 + 自动申请证书
feedstock-connector setup --non-interactive \
  --install-dir /etc/feedstock/connector \
  --center-url https://center.example.internal:8443 \
  --ca-fingerprint <64位小写hex> \
  --pat-file /run/secrets/feedstock-pat \
  --listen-host 0.0.0.0 --listen-port 9443 \
  --public-fetch-url https://connector.example.internal:9443/v1/files/content

# 数据源账户登录创建 PAT 与连接器（密码从文件/stdin；被要求改密时加 --new-password-file）
feedstock-connector setup --non-interactive \
  --install-dir /etc/feedstock/connector --center-url https://center.example.internal:8443 \
  --ca-file /etc/feedstock/installer/ca.crt \
  --username alice --password-file /run/secrets/center-password \
  --listen-host 0.0.0.0 --listen-port 9443

# 复用已有连接器（owner 必须为当前账户）+ 已有 PAT + 已有 TLS 证书
feedstock-connector setup --non-interactive \
  --install-dir /etc/feedstock/connector --center-url https://center.example.internal:8443 \
  --ca-file /etc/feedstock/installer/ca.crt --pat-file /run/secrets/feedstock-pat \
  --connector-id <uuid> --connector-credential-file /run/secrets/connector-credential \
  --tls-cert-file /etc/feedstock/certs/connector.crt --tls-key-file /etc/feedstock/certs/connector.key \
  --listen-host 0.0.0.0 --listen-port 9443
```

- 其余选项：`--ca-source <download|file|system>`、`--install-system-ca`、`--public-fetch-url`、`--local-api-url`、`--storage-dir`、`--allowed-origins`（逗号分隔）、`--software-version`、`--heartbeat-interval-ms`、`--connector-credential`、`--pat`、`--pat-name`、`--pat-output-file`、`--password-stdin`、`--secrets-dir`、`--config`；环境变量：`FEEDSTOCK_CENTER_URL`、`FEEDSTOCK_CA_FILE`、`FEEDSTOCK_CA_FINGERPRINT`、`FEEDSTOCK_USERNAME`、`FEEDSTOCK_PAT`、`FEEDSTOCK_PAT_FILE`（显式参数优先）。密码/新密码只接受文件、stdin 或交互不回显提示，不接受命令行参数或环境变量。
- 交互流程：安装目录（默认当前目录）→ 中心 URL → 监听/取数/存储/来源/版本/心跳 → 本地预检（目录、端口）→ CA 来源与指纹确认 → 可选系统信任安装确认 → TLS 来源（自动/已有）→ 连接器身份（新建/复用）→ PAT（登录创建/文件/粘贴）→ 登录与强制改密 → 校验所有权 → 创建/复用 → 签发/校验证书 → 写文件 → 摘要与下一步。
- 产物（默认布局）：`connector.json`（0600，含 connector_id/credential/center_url/ca_cert_file/监听/TLS/public_fetch_url/local_api_url/storage_dir/allowed_origins/software_version/heartbeat，不含 PAT）；`secrets/pat.txt`（0600）、`secrets/ca.crt`（0600；系统信任模式不写）、`secrets/tls.crt`、`secrets/tls.key`（0600）；`storage/`。写入后调用现有 `loadConfig` 校验；不启动服务；输出下一步 `serve`/`ingest` 命令与路径，不输出密码/PAT/凭据/私钥。
- 退出码：`0` 成功；`1` 中心/认证/所有权/CA 信任/证书签发失败；`2` 用法、输入、本地路径/端口或已有证书校验错误。成功时 stdout 输出摘要；失败时 stderr 以 `error:` 输出，均不含 secret。

### 关键行为与安全边界

- **账户与所有权**：登录提示与用户名提示明确要求使用连接器所属数据源账户；创建 PAT/连接器均归属当前账户。复用已有 `connector_id` 时以当前 PAT/会话调用 `/connectors/detail`，要求 `owner.user_id === 当前用户`；非所有者（中心 404）与管理员（中心 200 但 owner 不同）均拒绝，且所有权校验先于 PAT 创建（不匹配时无 PAT/连接器/证书/文件副作用）；setup 不调用凭据重置/撤销，不转移所有权、不获取他人凭据明文。管理员账户仅在自身就是所有者时可用（复用他人一律拒绝；新建自有连接器时输出管理员提示）。
- **登录与改密**：`/auth/login` → `password_change_required` 时交互两次输入新密码（校验策略）或非交互 `--new-password-file`，调用 `/auth/password` 后重新登录；密码不落盘、不打印。PAT 仅由 `/pats/create` 创建一次并写独立 0600 文件，不打印 token。
- **CA 信任引导**：下载模式只用未验证 TLS 做一次 `GET /api/v1/ca` 引导，随后要求响应头 `X-Feedstock-CA-SHA256` 与首张证书独立计算一致，再与 `--ca-fingerprint`/`FEEDSTOCK_CA_FINGERPRINT`（或交互输入指纹/`yes` 确认，或已有 CA 文件）核对；非交互未提供期望指纹即失败。CA 文件模式把 CA 复制为 `secrets/ca.crt`；系统信任模式先用系统信任库校验中心 TLS，再在已验证连接上取 `/api/v1/ca` 校验证书链。确认后立即用 CA 校验中心 TLS，之后所有认证/签发调用均校验证书；不默认跳过校验。
- **系统信任**：`--install-system-ca`（交互为 CA 确认后的 y/N 提示，默认否）在 CA 写盘后尽力安装：Linux Debian/RHEL 目录 + `update-ca-certificates`/`update-ca-trust extract`（需 root），Windows `certutil -user -addstore Root`；非 root/失败/不支持的平台明确输出“未安装”与手工命令，不静默声称成功。
- **TLS/SAN**：本机生成 RSA 2048 密钥对，仅发送 SPKI 公钥与 SAN；SAN 仅由 `public_fetch_url` 主机、非通配 `listen_host`、`local_api_url`（须为 loopback 或已覆盖）与 loopback 派生，无任意 SAN 输入；写入前校验响应 schema、CA 指纹、证书链、`CA:FALSE`、EKU `serverAuth`、SAN 与请求集合一致、`fingerprint_sha256`、`expires_at`=`notAfter`、私钥匹配、有效期；全部通过后 0600 写入。503 提示改用已有/组织 CA 预签证书或启用中心 CA 配置；SAN 拒绝逐项显示原因并提示 loopback/独立连接器主机名/允许域或 CIDR/已有证书；不静默降级。已有证书路径校验链、SAN 覆盖、私钥匹配、EKU、有效期（支持“签发 CA 在前”的链），校验通过后复制为 0600。
- **PAT 与 ingest**：`ingest` 新增 `--pat-file <path>` 与环境变量 `FEEDSTOCK_PAT_FILE`；优先级 `--pat` > `--pat-file` > `FEEDSTOCK_PAT` > `FEEDSTOCK_PAT_FILE`；空/不可读/非法内容退出码 2 且不回显；`--pat`/`FEEDSTOCK_PAT` 原行为保持。setup 生成的 `secrets/pat.txt` 可直接用于 `ingest`（测试用真实 CLI 完成“setup 产物 → serve → ingest”闭环）。

### 测试与验证

- `source /home/lightning/work/feedstock/tmp/toolchain/env.sh`
- `cd src/connector && npm test` → **160 passed / 0 failed**（含既有连接器测试与新增 setup 测试）。
- `npm run typecheck` → 通过。
- `bash scripts/check-docs.sh` → OK（68 个 Markdown、434 条相对链接）。
- `git diff --check` → 通过。
- 新增测试文件：`setup-helpers.test.ts`（SAN/指纹/PEM/layout win32/系统信任计划与安装）、`setup-tls.test.ts`（证书链/CA/SAN/密钥/有效期/响应校验）、`setup-auth.test.ts`（登录/强制改密/错误密码/PAT 复用与创建/复用连接器/PAT 与登录两种 owner 不一致含管理员/无效 PAT/环境变量/`--password-stdin`/脱敏）、`setup-ca-tls.test.ts`（CA 指纹缺失与不符/响应头不一致/`/ca` 503/CA 文件/系统信任失败/非 root 安装提示/503 与 SAN 拒绝/允许域成功/所有签发响应故障/已有证书成功与失败）、`setup-preflight.test.ts`（URL/本地配置/端口占用/目录与文件目标/不可写/路径冲突/嵌套目录/`--config` 单独布局）、`setup-interactive.test.ts`（完整交互默认流程含改密与 CA 指纹确认、已有 CA 确认+粘贴 PAT+复用连接器+已有证书、拒绝 CA 指纹、弱密码重试、PAT 文件选择）、`setup-noninteractive.test.ts`（产物 0600、可启动、真实 CLI ingest 闭环）、`setup-ingest-cli.test.ts`（`setup --help`、CLI 非交互 spawn、PAT 文件优先级与错误）。测试使用本地 fake HTTPS 中心与临时目录，不接真实中心、不使用真实凭据。

### 给任务 16/17 的联调要点

- **16（连接器包）**：
  - `dist/cli.js setup` 已可直接运行；当前 wrapper 的非 `serve` 分支会把 `setup` 透传给 `dist/cli.js`（无需新分支即可用），建议在 Linux/Windows 入口显式增加 `setup` 分支与包内 README/`--help` 说明，并验证 `setup --help`、带空格路径、退出码。
  - 包验证可对 fake 中心运行非交互 setup；测试用 fake 中心与脚本化 IO 位于 `src/connector/test/helpers/`（不打包，仅供测试复用/参考）。注意 `verify-package.ts` 需先 `npm run build` 再 spawn `dist/cli.js`。
  - 包内 README、`config.example.json`、`docs/connector.md` 的 CLI/配置说明由 16/19 同步（本任务未改）。
- **17（Linux 真实部署验证）**：
  - 非交互示例（同机 loopback；CA 指纹取自中心安装器输出或 `GET /api/v1/ca` 的 `X-Feedstock-CA-SHA256`；PAT 由数据源账户在中心或在 setup 中登录创建）：

    ```sh
    <pkg>/feedstock-connector setup --non-interactive \
      --install-dir "$WORK/connector" \
      --center-url "https://localhost:${CENTER_PORT}" \
      --ca-fingerprint "$CA_SHA256" \
      --username alice --password-file "$SECRETS/center-password" \
      --listen-host 127.0.0.1 --listen-port 9443 \
      --public-fetch-url "https://localhost:9443/v1/files/content"
    <pkg>/feedstock-connector serve --config "$WORK/connector/connector.json"
    <pkg>/feedstock-connector ingest --config "$WORK/connector/connector.json" \
      --request "$WORK/request.json" --pat-file "$WORK/connector/secrets/pat.txt"
    ```

  - 若中心与连接器同机且中心访问主机名是部署域名：连接器 `public_fetch_url` 用 `https://localhost:<port>/v1/files/content`（loopback 可签发）；跨设备用独立连接器主机名（`connector.<domain>`）并让安装器配置 `CONNECTOR_CERT_ALLOWED_DOMAINS`。不要把中心访问主机名/IP 作为连接器 SAN。
  - setup 预检要求监听端口空闲；续期/重跑前先停止旧连接器或换端口。listen host/port 与 `local_api_url` 需匹配（默认 `127.0.0.1`）；若用 `--listen-host 0.0.0.0` 默认 public URL 为 `https://localhost:<port>/v1/files/content`。
  - 日志/输出脱敏检查：setup stdout/stderr 不应出现密码、PAT（`fspat_`）、连接器凭据（`fsc_`）、`BEGIN PRIVATE KEY`；PAT 仅在 `secrets/pat.txt`，连接器凭据仅在 `connector.json`；CA 指纹、路径、connector_id、用户名属于可公开信息。
  - 组织 CA/自签中心安装器输出：若安装器启用了 `CONNECTOR_CA_CERT_FILE` + 私钥，自动签发可直接工作；未启用签发（或仅 CA 证书）时 setup 会 503 并提示用 `--tls-cert-file`/`--tls-key-file` 提供组织预签证书（不得跳过校验）；系统信任模式要求 `/api/v1/ca` 可用。
  - 非 root 执行 `--install-system-ca` 会明确输出“未安装”与手工命令（不是失败退出；退出码仍 0）。17 可检查该提示或使用 `--ca-file` 跳过系统信任。
- **文档/索引**：`docs/connector.md` §6.2/§7（CLI 命令集、配置说明）、`docs/deployment.md` §7（安装/配置入口）与 `docs/README.md` 索引未改，需 19 统一接入；新增行为已在 `docs/connector-setup.md` 说明。

### 遗留 / 风险

- **无 CSRs 单独输出模式**：未实现“只生成密钥并输出待签公钥/SAN/CSR 供组织 CA 签发”的独立模式；手动/组织 CA 路径为外部签发后 `--tls-cert-file/--tls-key-file` 回填并完成完整校验（或中心启用组织 CA+私钥时走自动签发）。本任务验收要求的手动路径为可选兼容，主路径自动签发已完整实现。
- **真实中心联调**：本任务测试均基于 fake 中心；已对照中心实现/契约核对路径、认证（cookie + PAT）、所有权 404/200、签发错误码与字段；真实安装器+中心+连接器包的端到端由任务 17 验证。
- **Windows 实机**：路径解析（win32）、系统信任计划（`certutil -user`）与交互行为有单测覆盖；真实 Windows 终端不回显、证书根存储与 wrapper 入口需人工验收（任务 18）。
- **系统信任自动安装**：Linux 仅覆盖 Debian/Ubuntu 与 RHEL 系路径，且只有 root 才能成功；其他发行版/非 root 仅提示手工命令；未修改真实系统信任目录做集成测试（单测注入命令执行器）。
- **端口与续期**：setup 预检监听端口必须空闲，续期需先停旧连接器或换端口；不提供自动滚动重启。
- **中心侧无回滚**：创建 PAT/连接器后若签发或本地写入失败，中心资源不会自动回滚（错误提示与文档已说明；可复用已有 connector_id 重试或撤销 PAT/重置凭据）。
- **已有证书路径允许额外 SAN**（组织 CA 证书可能携带额外名字），仅要求覆盖派生所需 SAN；自动签发路径要求 SAN 与请求完全一致。
- **管理员新建自有连接器**：仅做提示不拒绝（所有权绑定仍强制）；若业务要求管理员账户完全不得作为数据源账户，需在后续明确规则后收紧。
- 无 CRL/OCSP、无在线 CA 轮换；`--ca-source system` 依赖 `/api/v1/ca`；`--install-system-ca` 不覆盖 macOS。

### 合并后复测（integration/post-acceptance-capabilities）

- 已合并 `integration/post-acceptance-capabilities`（合并提交 `eced911`）；合并无冲突，未改 `src/connector` 既有文件与 `docs/connector-setup.md`。
- 合并后 `cd src/connector && npm test` → **160 passed / 0 failed**；`npm run typecheck` 通过；`git diff --check` 通过。
- `bash scripts/check-docs.sh`：合并前 68 个 Markdown/434 条链接通过；合并后新增集成内容中出现 1 个问题：`src/mcp/stdio_test.go:312: 出现此前状态描述`（来自集成提交 `e80cd93` 的注释文字，不在任务 15 写入范围）。任务 15 新增/修改的文档与链接本身通过检查；该问题需任务 02 或最终集成（任务 19）处理。
