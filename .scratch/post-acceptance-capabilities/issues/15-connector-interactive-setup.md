Status: ready-for-agent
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
