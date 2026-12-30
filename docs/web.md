# Web 管理与发现界面

> 状态：已实现；主流程以人读名称展示（授权/待办/审计/连接器/项目详情/用户组不再要求或主展示 UUID），原始 ID 与协议字段收进技术详情或高级筛选。自动化检查为 `cd web && npm run check` 与 `tests/web/` Playwright；真实栈验收结果见 [acceptance-record.md](acceptance-record.md)。
> 代码：`web/`（React 18 + TypeScript + Vite，手写 CSS + 轻量图标库，无重型 UI 组件库）；测试：`web/test/`、`tests/web/`（Playwright + 系统 Chrome）
> 相关规则：`docs/current.md` 第 2、7、8、9、10、11 节；`docs/design/systems/web.md`；`docs/design/acceptance.md` 4.1；`spec/openapi/center-v1.yaml`、`spec/auth.md`、`spec/errors.md`、`spec/audit-actions.md`

## 1. 职责与边界

Web 是浏览器侧的管理与发现界面，只做交互与展示：

- **服务端裁决**：所有授权、可见性、访问状态、字段修改权限、下载资格均由中心服务端判定；前端按 `is_admin`、owner、grant 信息适度展示/隐藏按钮，但隐藏或禁用不是安全边界（Playwright 中同时用直接 API 验证越权被拒）。
- **不代理原文**：下载走「中心签发一次性 ticket → 浏览器直连连接器取数（`Authorization: Bearer <ticket>`）→ WebCrypto SHA-256 校验 → 保存」，中心与 Web 都不代理文件字节。
- **不保存 token**：access token 只在内存；refresh token 只在 HttpOnly Cookie；`sessionStorage` 仅暂存 PKCE verifier/state；`localStorage` 不使用。
- **不展示/不落库凭据明文**：PAT、连接器凭据、用户初始/重置密码只在创建/重置响应中显示一次，关闭即从内存清除；列表与后续查询不显示明文。
- **删除边界**：项目所有者/管理员可删除项目在中心的目录记录与检索索引（二次确认；不删除连接器原始数据）；不提供文件、用户、组、连接器与连接器原始数据的删除操作；文件从快照移除由接入流程隐藏，历史版本与授权保留。
- **移动端不支持**：以桌面浏览器（≥1024px）为主；窄屏仅做基本降级。

## 2. 页面清单

所有页面为 history 路由（中心 SPA fallback 把非 `/api/` 的 GET 返回 `index.html`）。

> 界面术语：`owner` 在资源上显示为“所有者”、在用户组上显示为“负责人”；`PAT` 显示为“个人令牌”；`ticket` 显示为“取数凭证”；`hidden` 显示为“隐藏”；组合条件以“同时生效”表述。
>
> **名称与 ID 展示规则**：主区域展示服务端返回的人读名称/路径/用户名（授权主体与资源、连接器、项目/文件所属连接器、审计操作者与资源）；名称缺失时显示明确占位（如“未命名连接器”“用户（未解析）”“项目（当前不可见）”“未解析”），不把完整 UUID 当作主文本。原始 UUID、SHA-256、事件 ID、请求 ID 与协议字段收进可展开的“技术详情”或“高级筛选（按 ID）”，仍可查看与复制。仅对调用方可见的资源返回名称；名称只用于展示，不参与权限判断。

| 路由 | 页面 | 主要能力 | 数据来源（中心 API，均为 POST） |
| --- | --- | --- | --- |
| `/login` | 登录 | 账号密码登录；错误提示（凭据错误、停用、校验）；登录成功后按需进入强制改密或 PKCE 授权 | `POST /auth/login`、`/oauth/authorize` |
| `/change-password` | 改密（强制/主动） | 首次登录或管理员重置后强制改密；密码策略前端预校验 + 服务端 422 字段错误；改密后撤销全部会话，用新密码重新登录并重新走 PKCE；可退出登录 | `POST /auth/password`、`POST /auth/login`、`/oauth/authorize` |
| `/oauth/callback` | OAuth 回调 | 校验 `state` 与 PKCE verifier、换 access token、调用 `/auth/me`、清理 URL 后进入 `/discover`；失败展示错误并清理一次性状态 | `POST /oauth/token`、`/auth/me` |
| `/discover` | 发现 | 自由文本 + 模式（hybrid/keyword/semantic）；过滤（connector/tag/classification/project_name/path/updated_from/to/access_status）；分页；项目卡片以连接器名称+所有者、项目名/摘要、标签、最高密级、owner、更新时间、在线/离线、命中文件与片段、matched_by、访问状态、access_summary 展示；连接器筛选项使用连接器名称（无名称回退“未命名连接器”，未知 ID 回退保留选项）；操作：查看详情、申请访问、下载、跳转管理 | `POST /search`、`/projects/detail`、`/files/fetch-ticket`、`/grants/create`、`/connectors/list` |
| `/manage` | 数据管理 | 连接器 → 项目 → 文件树（目录折叠/展开；连接器分组以名称+所有者为首，回退“未命名连接器”）；项目/文件详情；技术详情（项目/文件/连接器 ID 与内容 SHA-256）；编辑摘要、标签、discoverability（按权限显示；文件级 `manage_grants` 不显示文件编辑入口，仅项目级管理权可改文件摘要）；授权、申请、撤销入口；资源授权列表；所有者/管理员删除项目在中心的目录与检索索引（二次确认，不删除连接器原始数据）；支持 `?project_id=&file_id=` 深链（技术入口） | `POST /search`、`/connectors/list`、`/projects/detail`、`/projects/update`、`/projects/delete`、`/files/update`、`/grants/list|create|revoke`、`/files/fetch-ticket` |
| `/todos` | 待办 | 待我审批（owner 的 pending 申请：资源名称/路径、申请人/组、用途、申请期限、批准/拒绝+拒绝原因）；我发起的待审批申请（可撤回）；其他与我相关的待审批；卡片技术详情展示授权 ID、原始资源/主体 ID 等 | `POST /grants/list?state=pending`、`/grants/approve|reject|revoke`、`/projects/detail`、`/groups/list`、`/grants/subject-candidates`（候选人/姓名解析）、`/users/list`（仅 admin） |
| `/grants` | 授权 | 授权列表与主筛选（state/action/resource_type/subject_type + 资源选择器：按可见项目/文件选择；按项目筛选包含该项目下的文件级授权，按文件筛选仅匹配该文件）；高级筛选（按 ID）可折叠，提供 `resource_id`/`subject_id`；状态/动作/期限/申请期限/创建者/审批信息；批准入口跳转待办；撤销/撤回；主动发起授权（项目/文件批量、个人/组、view/fetch_raw/manage_grants、用途、期限）；个人受益人使用可搜索用户选择器（按姓名/用户名，可选按用户 ID 匹配，主显示显示名（@用户名），UUID 在次要提示/选项 ID 提示），组授权选择用户组；混合密级项目的项目级 view/fetch_raw 由服务端返回 `422 validation.failed` 并在弹窗展示；资源/主体名称由服务端按可见记录解析，缺失显示“未解析/当前不可见”占位 | `POST /grants/list|create|revoke`、`/grants/subject-candidates`、`/projects/detail`、`/groups/list`、`/users/list`（仅 admin） |
| `/pats` | 个人令牌 | 列表（名称/创建/到期/最近使用/状态，不显示明文）；创建（明文只显示一次并提示保存）；未过期令牌原地延期（token 不变，1–3650 天）；撤销；已过期令牌不能延期 | `POST /pats/list|create|extend|revoke` |
| `/connectors` | 连接器 | 列表（普通用户自己的；管理员全部），以名称+所有者为主、在线/离线、fetch_url、软件版本、磁盘容量/占用、last_seen，连接器 ID 收进技术详情；创建弹窗可填可选名称（默认预填“<显示名> 的连接器”，可修改或留空；成功后名称显示在凭据一次性弹窗与卡片）；重置凭据（只显示一次）；撤销凭据；管理员可管理任意连接器但不能查看明文 | `POST /connectors/list|create|detail|credential/reset|credential/revoke` |
| `/users` | 用户管理（仅 admin） | 列表（姓名/用户名、角色/启用状态/时间；用户 ID 收进技术详情）；创建（初始密码只显示一次）；改显示名；启用/停用（预置 admin 受保护不可停用）；重置密码（一次性）；普通用户直接访问显示无权限页 | `POST /users/list|create|update|password-reset` |
| `/groups` | 用户组 | 列表（所有登录用户可见；组名为主，组 ID 收进技术详情）；管理员创建组/改名称与负责人；成员查看/加/删（admin 或组负责人）；添加成员为可搜索输入框：按姓名/用户名，可选按用户 ID 匹配候选（候选不含系统管理员；按 ID 匹配时选项显示 ID 提示），无匹配时下拉展示全部可添加用户（可滚动选择）；非负责人仅见组名/负责人，看不到成员；负责人不自动成为成员、不自动获得资源权限 | `POST /groups/list|create|detail|update|members/list|members/candidates|add|remove`、`/users/list`（仅 admin） |
| `/audit` | 审计 | 主筛选（action/操作者用户名 `actor_username` 精确匹配/decision/时间范围）+ 分页表格；高级筛选（按 ID/协议字段）可折叠，提供 `actor_id`/`resource_type`/`resource_id` 等原始 ID 条件；主行展示**时间精确到秒**、动作、操作者显示名/用户名、来源网络 IP、资源显示名（项目名/文件路径/组名/连接器名/PAT 名等）、决策、原因；行内“技术详情”可展开查看并复制操作者/资源原始 ID、事件 ID、请求 ID 与协议字段；范围完全由服务端控制，只读 | `POST /audit/query` |

状态与体验：

- 每个数据页均区分 **加载中 / 空状态 / 错误态（可重试）/ 无权限**；连接器离线时在卡片与详情给出离线提示，下载/更新失败展示 problem 信息。
- 危险/状态变更操作（停用/启用、重置密码、重置/撤销凭据、撤销授权、批准/拒绝、撤回、移除成员）使用确认弹窗；拒绝申请可填原因。
- 全局 Toast 展示操作结果；下载成功/失败、凭据一次性明文、错误提示均可用 `data-testid` 定位（供 Playwright 断言）。
- 视觉采用 OpenConnector 风格：左侧分组导航、顶部页面栏、浅色中性色、卡片/状态徽章/输入框/表格统一；样式统一在 `web/src/styles.css`，图标使用 `lucide-react`。
- 左侧分组导航按 `is_admin` 隐藏「用户」入口；`/users` 直接访问对普通用户显示无权限页（不调用管理 API）；其余页面也可通过直接 API 验证 403/404。

## 3. 认证与会话

### 3.1 登录与 PKCE S256

1. `POST /api/v1/auth/login`（`credentials: include`）提交 `{username, password}`，服务端建立 `feedstock_session` Cookie。
2. 响应 `password_change_required=true` → 进入 `/change-password`；否则直接进入第 3 步。
3. 生成 PKCE：`code_verifier` = 32 随机字节 base64url（43 字符，满足 43–128 与字符集）；`code_challenge` = `BASE64URL(SHA-256(verifier))`；`state` = 24 随机字节 base64url。**仅 `{verifier, state}`** 写入 `sessionStorage` 的 `feedstock.pkce`。
4. 整页跳转 `GET /api/v1/oauth/authorize?response_type=code&client_id=feedstock-web&redirect_uri=<origin>/oauth/callback&code_challenge=...&code_challenge_method=S256&state=...`（verifier 绝不出现在 URL）。
5. 中心 302 到 `/oauth/callback?code=&state=`；SPA 校验 `state`，原子读取并删除 `sessionStorage` 中的 PKCE 数据，然后 `POST /oauth/token`（`application/x-www-form-urlencoded`，`grant_type=authorization_code`、`code`、`client_id`、`redirect_uri`、`code_verifier`）。
6. 响应 `{access_token, token_type, expires_in}`；access token 仅写入内存 `TokenStore`；refresh token 由服务端写入 `feedstock_refresh` HttpOnly Cookie（响应体不返回）。
7. 调用 `POST /auth/me`（Bearer）得到当前用户（含 `is_admin`）；URL 用 `history.replaceState` 清掉 `code/state` 后进入 `/discover`。

### 3.2 自动刷新与 401 处理

- token 临近过期（默认提前 60 秒）或缺失时，在发请求前用 `grant_type=refresh_token&client_id=feedstock-web` 刷新（Cookie 自动携带；**单飞**，并发请求共享同一次刷新）；refresh token 每次轮换，旧 refresh 立即失效。
- 业务请求收到 401（`auth.token_invalid` / `auth.token_expired` / `auth.login_required`）时，刷新一次并重试一次；刷新失败/重试仍 401 → 清空内存 token、提示「会话已失效，请重新登录」并回 `/login`。
- `403 auth.account_disabled` → 清空会话、提示「账号已停用」并回 `/login`；`403 auth.password_change_required` → 要求重新登录改密。
- refresh 返回 5xx/网络错误视为暂时不可用，不误判为登出，由页面/离线态展示并可重试。
- 启动恢复：在 `/discover`、`/manage` 等受保护路由加载时，若存在登录态提示 Cookie，则尝试 `refresh_token` 重建内存 access token，再 `/auth/me`；刷新失败回 `/login`。`/change-password` 刷新时先尝试用登录会话 Cookie 调 `/auth/me`（强制改密期间允许），成功后继续改密流程。
- **无敏感信息的登录态提示 Cookie**：`feedstock_web_hint=1`（`Path=/; SameSite=Strict`，HTTPS 下加 `Secure`，不含任何凭据）。仅用于判断是否值得尝试 refresh，避免匿名首次访问受保护路由时产生无意义的 401 与浏览器控制台报错；真正认证仍完全由 HttpOnly 的 `feedstock_session` / `feedstock_refresh` 与服务端裁决。登录成功写入、登出/刷新失败/账号停用清除。

### 3.3 强制改密

- 首次登录或管理员重置后：`POST /auth/password`（`current_password`、`new_password`）；前端预校验密码策略（ASCII 可打印、≥8 位、同时含字母与数字）并展示服务端 `422` 字段错误；当前密码错误给出「当前密码不正确」。
- 改密成功后服务端撤销**全部**登录会话（含当前）与全部 refresh token，并清除 `feedstock_session`/`feedstock_refresh` cookie（`spec/auth.md` 2.2：登录会话在改密时结束）。
- SPA 随后用 `username + new_password` 自动 `POST /auth/login` 建立新 session，再继续 PKCE 获取新的 access/refresh（用户无需再次输入密码）；若自动重新登录失败则清空本地态、提示并跳 `/login`。
- 已登录用户可在顶部「修改密码」主动改密，流程相同（改密 → 重新登录 → PKCE 回到应用）。旧会话在改密后不能访问 `/auth/me`、`/oauth/authorize`、取数等任何需要认证的端点。

### 3.4 登出与停用

- 登出：`POST /auth/logout`（Cookie 会话/refresh），无论服务端结果如何都清空内存 token、提示 Cookie 并回 `/login`。
- 停用立即失效：管理员停用后，已登录页面的下一次 API 请求收到 `403 auth.account_disabled`（或 401）→ 清空会话、提示并回 `/login`；刷新页面因 refresh 已被撤销直接回登录页；旧 access token 与 PAT 立即被服务端拒绝。

### 3.5 令牌与敏感信息约束（实现与测试共同保证）

- `localStorage` 不使用；`sessionStorage` 只写入 `feedstock.pkce`（仅 `verifier`、`state`），回调后立即删除。
- access/refresh token、PAT、连接器凭据、ticket 明文不进入 URL、`localStorage`/`sessionStorage`、日志、Toast 或 React 持久状态；ticket 只在中心响应体与连接器请求头中出现。
- 一次性明文（PAT、连接器凭据、初始密码、重置密码）只在创建/重置后由弹窗展示；关闭即清除组件状态，列表与后续查询不显示；测试断言关闭后页面文本不再包含明文。
- 前端不打印 token/请求体；错误提示使用 `spec/errors.md` 的 `code` 映射中文文案，仅未知错误码回退服务端 `detail`。

## 4. 下载流与 CA / CORS 要求

### 4.1 流程

1. 用户点击文件「下载」（仅 `access_status` 为 `owner`/`direct`/`granted` 时展示；`pending` 显示「审批中」，`requestable` 显示「申请访问」）。hidden 文件对非 owner（含 admin）由服务端返回 `requestable`，因此只显示「申请访问」而不会显示下载（owner 仍为 `owner` 可下载）。
2. `POST /api/v1/files/fetch-ticket?file_id=<uuid>`（Bearer access token）→ `{ticket, connector_url, expires_at, file_id, file_hash}`。
3. 浏览器直连连接器：`POST <connector_url>?file_id=<uuid>`，请求头 `Authorization: Bearer <ticket>`；`credentials: 'omit'`，不带中心 Cookie；ticket 不放入 URL。连接器先向中心核销 ticket，再流式返回单文件。
4. 读取 `arrayBuffer`；用 WebCrypto `crypto.subtle.digest('SHA-256', buffer)` 计算十六进制摘要，与 `ticket.file_hash` 比较。
5. **仅当 SHA-256 一致**才触发浏览器保存：文件名优先取 `Content-Disposition` 的 `filename*=UTF-8''...`，回退 `filename=`、路径末段、`file-<id>`；清理路径分隔符与控制字符。成功 Toast 显示「下载完成：<文件名>（SHA-256 校验通过）」。
6. 失败处理（Toast 展示 problem 信息与错误码）：
   - ticket 签发失败：如 `409 connector.offline`（连接器离线）、`403 access.denied`（无 L2 权限）、`404 resource.not_found`（不可见/已移除）、`401`（会话失效自动刷新）。
   - 连接器返回错误：`ticket.invalid` / `ticket.expired` / `ticket.used` / `403 access.denied` 等透传 `code` 与中文提示。
   - 连接器不可达（离线/证书不受信/CORS 未允许）：提示「无法直连连接器：请确认连接器在线、浏览器已信任组织 CA，且连接器已允许当前 Web 来源（CORS）」。
   - SHA-256 不一致：提示校验失败并**不保存**（含期望/实际短摘要，便于排查）。
7. 不代理原文：中心只签发 ticket 并审计 `ticket.issue` / `ticket.redeem`；下载是否完成不回传中心（无回执）。

### 4.2 运维配置要求

- **CORS**：连接器配置 `allowed_origins` 必须包含 Web 的实际来源；`setup` 默认从中心 TLS 证书 SAN 推导全部中心 Web origins（主 `WEB_ORIGIN`、loopback、`center.feedstock.internal` 与额外 IP/域名），手工配置时按实际 `window.location.origin` 加入。连接器取数端点需对允许来源返回 `Access-Control-Allow-Origin`、`Access-Control-Expose-Headers: Content-Disposition, X-Feedstock-Content-Hash`，并响应 `OPTIONS` 预检（`Access-Control-Allow-Methods: POST`、`Access-Control-Allow-Headers: Authorization, Content-Type`）；错误响应也带 CORS 头，Web 才能读取 problem。
- **TLS/CA**：连接器取数地址必须为 HTTPS（`public_fetch_origin`，如 `https://127.0.0.1:9443`；固定路径 `/v1/files/content` 自动补全）；连接器证书 SAN 必须覆盖浏览器实际访问的主机名/IP，浏览器需信任签发连接器证书的部署/组织 CA（`tmp/certs/ca.crt`）。本地人工验收可在系统/浏览器信任库导入 CA；自动化测试通过 Playwright `ignoreHTTPSErrors: true` 忽略证书错误（仅测试环境）。
- **地址可达**：浏览器需能解析并访问连接器的 `public_fetch_origin`（跨设备时确保 DNS/防火墙/证书 SAN 正确）；`fetch_url` 由连接器心跳上报，Web/中心不重写。
- **在线判断**：连接器凭据未撤销且 `last_seen_at` 在 60 秒内才在线；离线时 ticket 签发返回 `409 connector.offline`。凭据撤销后立即离线。

## 5. 构建、开发与运行

### 5.1 依赖

`web/package.json`：

- 运行时：`react`、`react-dom`（18.3.1）。
- 开发/构建：`vite`（6.4.6）、`@vitejs/plugin-react`（4.7.0）、`typescript`（5.9.3）、`@types/react`、`@types/react-dom`、`@types/node`、`tsx`（仅用于运行 TS 单元测试）。
- 不引入重型 UI 组件库或路由/状态库：路由（history + popstate）、Toast、Modal、下载编排等均为手写；CSS 在 `web/src/styles.css`（无外部字体/图片依赖，仅内联 SVG favicon）。

### 5.2 命令

首次在仓库根执行 `bash scripts/setup-env.sh`；以下直接命令通过 `scripts/run.sh` 使用项目 Node：

```bash
cd web
bash ../scripts/run.sh npm install            # 首次安装依赖
bash ../scripts/run.sh npm run typecheck      # tsc --noEmit
bash ../scripts/run.sh npm run test           # 单元测试：PKCE / 令牌与 API 客户端 / 下载校验 / 表单校验 / 权限逻辑（node:test + tsx）
bash ../scripts/run.sh npm run build          # 产出 web/dist（index.html + assets/*.js|css + favicon.svg）
bash ../scripts/run.sh npm run check          # typecheck + test + build
```

- 构建产物 `web/dist`（`base: '/'`）在中心镜像构建期复制进 Go 模块 `src/webdist/dist`，并通过 `-tags embedweb` **嵌入 `feedstock-center` 二进制**；运行镜像不再包含 `web/dist` 或 Node。`web/dist/`、`src/webdist/dist/` 与 `web/node_modules/` 不提交。
- 修改 `web/` 后需重建中心镜像以更新嵌入资源：`scripts/dev-up.sh --build`（或 `docker compose build center`）并重启 `center`；`tests/web/run.sh` 在本地存在 `web/dist` 时校验中心返回的首页资源与其一致，不一致时以退出码 5 提前失败（可用 `WEB_E2E_SKIP_DIST_CHECK=1` 跳过）；本地无 `web/dist` 时跳过该对比（镜像内嵌资源由 Playwright 用例验证）。
- `WEB_DIST_DIR` 仅作为开发/测试的磁盘覆盖：目录存在时优先于嵌入资源（`WEB_DIST_DIR=/abs/dist go run ./src/cmd/center`）；生产镜像不注入 `WEB_DIST_DIR`，直接使用嵌入资源。默认 `go build ./...` / `go test ./...` 不要求 `web/dist` 存在（未带 `embedweb` 时嵌入资源为 `nil`）。

### 5.3 本地开发（可选）

```bash
cd web
VITE_DEV_CENTER=https://localhost:8443 npm run dev   # http://127.0.0.1:5173，/api 代理到中心
```

注意：OAuth 的 `redirect_uri` 必须等于允许的 Web origin 下的 `/oauth/callback`；允许列表由主 `WEB_ORIGIN` 与中心证书 SAN 决定。若用 Vite dev server 调试登录，需要把中心的 `WEB_ORIGIN` 配成 `http://127.0.0.1:5173`（或把该来源纳入允许 origin），并在连接器 `allowed_origins` 加入该来源；调试非 Vite 构建产物时也可在本地运行中心并设置 `WEB_DIST_DIR` 指向 `web/dist`。常规验收直接使用中心同源提供的镜像内嵌资源，无需 dev server。通过中心域名或 IP 访问 Web 时，各 origin 独立登录。

### 5.4 运行时要求

- 浏览器：Chrome（自动化/主验收）；Edge 人工验收（同为 Chromium 内核，流程一致）。不支持移动端。
- 需要 `crypto.subtle` 与 `crypto.getRandomValues`（HTTPS 或 localhost 安全上下文；中心以 HTTPS 提供）。
- 会话有效期：access token 约 30 分钟，refresh 约 8 小时（与中心配置一致）。

## 6. Playwright Web E2E

### 6.1 位置与组成

```
tests/web/
  run.sh                  # 入口：读取 state、确保状态连接器在线、校验 web/dist（本地存在时）、运行 Playwright、输出摘要与报告路径
  playwright.config.cjs   # 系统 Chrome、单 worker、串行、JSON/HTML/list 报告、global setup/teardown
  global-setup.cjs        # 唯一 runId：创建测试连接器并启动第二个真实连接器进程；通过连接器本机接入创建 6 个测试项目；创建 2 个测试用户
  global-teardown.cjs     # 停止测试连接器、尽力撤销 setup PAT
  helpers/                # state 读取、API 登录（真实 PKCE）/越权断言、浏览器交互、截图
  e2e/01-auth.spec.cjs
  e2e/02-pat-connectors.spec.cjs
  e2e/03-discover.spec.cjs
  e2e/04-manage.spec.cjs
  e2e/05-grant-download.spec.cjs
  e2e/06-users-groups-audit.spec.cjs
```

### 6.2 前置条件

- 平台栈已启动（真实中心 + PostgreSQL + embedding + 连接器 Go 二进制 `tmp/connector-binaries/feedstock-connector`，缺失或过期时由 `run.sh` 调用 `scripts/build-connector-binaries.sh` 构建），并已完成后端 E2E，生成 `tmp/e2e/e2e-state.json`（字段：`base_url`、`ca_cert`、`admin`、`users`（alice/bob/charlie，含当前有效密码）、`groups`、`connectors`、`projects`、`connector_config`、`storage_dir`）。
- 中心同源提供 Web 静态资源：默认镜像在构建期把 `web/dist` 嵌入二进制（见 5.2）；本地开发可用 `WEB_DIST_DIR` 指向 `web/dist` 覆盖。
- Playwright：`bash scripts/setup-env.sh` 安装到仓库 `tmp/playwright/node_modules`（`@playwright/test` 1.64；缺失时回退 `/opt/dsh-e2e/node_modules`）；系统 Chrome：`/opt/google/chrome/chrome`。
- WSL 环境：`HOME` 不可写 → `run.sh` 将 `HOME` 指向 `.browser-tmp/home`；Chrome 以 `--no-sandbox --disable-dev-shm-usage` 启动；`NODE_EXTRA_CA_CERTS` 指向 state 的 `ca_cert` 供 Node API 辅助信任组织 CA；浏览器上下文 `ignoreHTTPSErrors: true`。Docker 等网络接口变化会让 Chrome 以 `ERR_NETWORK_CHANGED` 中止导航；`ui.goto`/`ui.login`/`ui.changePasswordAndWait` 只对该类暂态错误重试，其他失败直接抛出。所有临时产物在 `.browser-tmp/`（不提交）。
- 若 `tmp/e2e/e2e-state.json` 不存在：`run.sh` 打印「等待平台栈就绪」并以退出码 **2** 结束，不运行浏览器测试、不伪造通过。

### 6.3 运行

```bash
# 在仓库根执行；首次先运行 bash scripts/setup-env.sh
bash tests/web/run.sh --preflight        # 仅检查 Playwright/Chrome（不读取 state、不跑测试）
bash tests/web/run.sh                    # 全量 Web 规格
bash tests/web/run.sh -g "发现"           # 仅跑匹配用例（参数透传给 Playwright）
bash tests/web/run.sh -g "申请-审批-下载"
E2E_STATE=/abs/path/e2e-state.json bash tests/web/run.sh
WEB_E2E_SKIP_DIST_CHECK=1 bash tests/web/run.sh
```

`run.sh` 行为：

1. 读取 state（优先 `E2E_STATE`；其次当前仓库 `tmp/e2e/e2e-state.json`）；缺 state → 退出码 2。
2. 设置 `NODE_EXTRA_CA_CERTS`、`NODE_PATH`、可写 `HOME`、`E2E_*` 环境变量与产物目录 `.browser-tmp/out`。
3. 校验中心可访问；本地存在 `web/dist` 时校验中心返回的 Web 入口与其一致（防止测到旧界面），本地无 `web/dist` 时跳过该对比。
4. 若 state 对应的状态连接器未在线：按 state 的 `connector_config` 启动 `feedstock-connector serve --config "$connector_config"`（优先使用 `FEEDSTOCK_CONNECTOR_SERVER`；否则解析/构建 `tmp/connector-binaries/feedstock-connector`），轮询等在线（最长 40 秒）；`run.sh` 结束时停止自己启动的状态连接器。
5. 运行 Playwright（`global-setup` 创建唯一 runId 测试数据；`global-teardown` 清理测试连接器与 setup PAT）。
6. 输出结果摘要（通过/失败/跳过数、耗时）与报告/截图路径；退出码即 Playwright 结果。

产物（`.browser-tmp/out/`，不提交）：

- `web-e2e-report.json`（JSON 报告，含 `stats`）、`web-e2e-html/index.html`（HTML 报告）、`web-e2e-summary.txt`（摘要）；
- `screenshots/*.png`（关键步骤截图：登录/强制改密/发现/管理/待办/授权/下载/连接器/用户/组/审计/离线等）；
- `playwright-artifacts/`（失败用例 trace 与失败截图）；
- `downloads/`（下载校验用文件，内容为合成测试夹具）；
- `state-connector.log`、`test-connector.log`（连接器日志，不含秘密）；
- `web-e2e-setup.json`（含测试用户初始密码等一次性夹具，文件权限 600，不提交、不打印）。

### 6.4 测试数据（可重复、唯一前缀）

`global-setup` 每个 run 使用唯一 `runId`（`we2e<时间><随机>`），不修改 e2e state 中的已有项目/连接器/用户（除测试自建数据）：

- 通过 alice 创建**测试专用连接器**（`connector_id` 唯一），克隆 state 的 `connector_config` 生成第二份配置（独立端口/存储/`public_fetch_origin`/`external_ip`，`allowed_origins` 含 Web 来源），启动第二个真实连接器进程。
- 用 alice 的 setup PAT（1 天期，teardown 撤销）通过连接器本机接入接口 `POST /v1/projects/ingest` 创建 6 个测试项目（全部包含 runId；L2/L1 混合）：
  - `p1`：回款周报（L2 `收入/周报.md` + L1 `计划/安排.md`）→ 关键词/语义、申请-审批-下载-撤销；
  - `p2`：离线文档（L1 `离线/说明.md`）→ 连接器离线下载失败；
  - `p3`：回款指标（L2 `数据/指标.md`）→ 拒绝/撤回；
  - `p4`：管理权限（L1 `说明/权限.md`）→ manage_grants 委托管理边界；
  - `p5`：隐藏验证（L1 `隐藏/内容.md`）→ hidden 不可见/恢复；
  - `p6`：分页验证（L1 `分页/记录.md`）→ 分页。
- 管理员创建 2 个测试用户：`we2e-<runId>-new`（首次登录强制改密 + 重置后强制改密）、`we2e-<runId>-blk`（停用立即失效 + 重新启用）。
- 测试中的 API 级断言（越权 403/404、409 offline、审计 q 不落库等）使用 `helpers/api.cjs` 以真实 PKCE 登录取得的内存 access token 或 UI 创建的 PAT；不落盘 token。
- `web-e2e-setup.json` 只保存测试 ID/夹具（含一次性初始密码，文件 600）；连接器凭据、access/refresh token、PAT 不写入。

### 6.5 覆盖对照（`docs/design/acceptance.md` 4.1）

| 验收项 | 规格 |
| --- | --- |
| 未登录跳转、首次登录强制改密、密码策略错误、PKCE S256、刷新保持、登出、无 token 泄漏（localStorage/sessionStorage/URL/console/cookie） | `01-auth` |
| 管理员重置密码后强制改密；停用用户立即失效（已登录页面后续 API/刷新回登录 + PAT/access 失效）；重新启用；预置 admin 不可停用 | `01-auth` |
| PAT 创建（只显示一次）、多命名/期限、列表不显示明文、未过期原地延期、撤销后 API 立即失效 | `02-pat-connectors` |
| 连接器创建/重置/撤销（凭据只显示一次与状态）、创建可填名称并校验默认名/名称展示/技术详情含 ID、普通用户只见自己的、管理员见全部但看不到明文、普通用户直接 API 403 | `02-pat-connectors` |
| 发现：关键词/语义（真实 embedding）/混合、过滤组合（connector/tag/classification/project_name/path/updated_from/access_status）、分页、无结果空态、详情弹窗、访问状态、hidden 不出现（owner/admin 例外）与直接 API 404；admin 对 hidden 描述符可见但取数 403（含 L1，access_status=requestable），owner 可取；卡片/详情展示连接器名称与所有者，项目/连接器 ID 与内容 SHA-256 收进技术详情 | `03-discover` |
| 管理：连接器→项目→文件树折叠、项目/文件详情、技术详情（项目/文件/连接器 ID、SHA-256）、编辑摘要/标签/discoverability（owner）、删除项目（owner/admin，仅中心侧，二次确认）、委托管理权边界（项目级管理者可改摘要/标签、API 403 改 discoverability、未授权项目 403；文件级管理者可管理该文件授权但无编辑入口且 API 403 改摘要） | `04-manage` |
| 申请-审批-下载：bob 申请 L2 → alice 待办批准 → 浏览器下载（下载事件、字节与 SHA-256 校验、文件名）→ L1 直接下载 → 撤销 → 失去下载资格 + 直接 API 403；拒绝（带原因）与撤回；待办/授权卡片主区域无原始 UUID、显示资源/主体名称与申请期限、技术详情含授权 ID 与原始引用；授权筛选使用项目/文件选择器，高级 ID 筛选可折叠 | `05-grant-download` |
| 连接器离线：发现离线标记、下载失败展示 problem（`connector.offline`）且不触发保存、API 409 | `05-grant-download` |
| 用户/组管理：创建用户（初始密码一次）、改显示名；创建组、加成员；组 owner 管理成员（移除/按姓名/用户名添加，可选按 ID 匹配并显示 ID 提示）；组卡/用户卡无 UUID 主文本、ID 收进技术详情；非 owner 成员受限与 API 403 | `06-users-groups-audit` |
| 审计范围：admin 全部、alice（所有者）相关、bob 仅自己操作与参与授权；动作过滤与操作者用户名主筛选；主行不出现原始 UUID、展示名称/路径/用户名，行内技术详情保留 8 字段/原始 ID/事件 ID/请求 ID；高级 ID 筛选可折叠；q 不落审计；敏感信息扫描；分页控件 | `06-users-groups-audit` |
| 错误/无权限/离线：普通用户 `/users` 无权限页、检索网络失败错误态与重试、启动刷新时网络失败离线态与恢复 | `06-users-groups-audit` |

### 6.6 验证入口与证据

- **Web 单测/类型/构建**：`cd web && npm run check`（`web/test/` 含格式化、授权资源解析、用户选择器、校验与权限逻辑）。
- **真实栈 E2E**：`bash tests/web/run.sh`（不设 `E2E_STATE` 时使用当前仓库 `tmp/e2e/e2e-state.json`）；环境为真实中心/数据库/Embedding 与真实连接器，`https://localhost:8443`，`CLOCK_OFFSET=0s`；前置状态由后端 E2E 产生。
- **通过标准**：`run.sh` 退出码 0，`web-e2e-report.json` 的 `stats.unexpected=0`；产物在 `.browser-tmp/out/`（`web-e2e-report.json`、`web-e2e-html/index.html`、`web-e2e-summary.txt`、`screenshots/*.png`、`downloads/`、`playwright-artifacts/`、`state-connector.log`、`test-connector.log` 等，不提交）。
- 全量验收的实际运行环境、命令与结果见 [acceptance-record.md](acceptance-record.md)；若栈暂时不可用，`run.sh` 退出码 2 并明确提示，不产生通过结论；可独立验证的部分为 `npm run check`。
- 本地 UI 冒烟（开发期替代，不替代验收）：真实栈就绪前，用临时假中心 + 真实 Chrome 跑通界面断言，产物在 `.browser-tmp/out/smoke-*.png`（不提交）；该冒烟不纳入验收证据。

## 7. Chrome / Edge 说明

- **Chrome 自动化（主验收）**：`tests/web/run.sh` 使用系统 Chrome（`/opt/google/chrome/chrome`）与 Playwright `@playwright/test` 1.64；`ignoreHTTPSErrors: true` 仅用于测试环境信任自签 CA；`--no-sandbox --disable-dev-shm-usage` 适配 WSL/容器。
- **Edge 人工验收**：Edge 为 Chromium 内核，页面与流程一致。人工验收步骤：
  1. 将 `tmp/certs/ca.crt` 导入系统/Edge 受信任根证书（或按部署文档信任组织 CA），重启浏览器；
  2. 访问 `https://localhost:8443`，用管理员/普通用户账号走：登录（首次改密）→ 发现（关键词/语义/过滤/分页）→ 查看详情 → 申请 → 所有者待办批准 → 下载并确认文件与 SHA-256 提示 → 撤销 → 管理页编辑/授权 → 连接器/用户/组/PAT/审计；
  3. 在 Edge DevTools 确认：`localStorage` 为空、`sessionStorage` 无 token、Console 无脚本错误、Network 中 ticket 只在连接器请求头、无 token 明文出现在 URL/日志；
  4. 断网/离线场景：停止连接器或撤销凭据后下载应失败并展示 problem；重新启用/恢复后正常。
- 自动化测试忽略证书错误不能替代真实环境 CA 信任验证：部署/人工验收需在信任 CA 的浏览器中确认 HTTPS 下载可用。
- Windows/macOS 浏览器不在本轮开发验收范围（见 ADR-0007）；移动端不支持。

## 8. 已知限制与已确认增补

### 8.1 界面/实现限制

- **移动端不支持**：布局以桌面为主（≥1024px），窄屏仅基本降级；不保证触屏/小屏体验。
- **管理树/搜索结果规模**：`/search` 单页最多 200 个项目；管理树与授权资源解析按该上限加载可见项目。项目很多时需分页/懒加载优化（MVP 未做）。
- **授权列表无分页**：`/grants/list` 契约返回数组，页面一次展示全部（按创建时间倒序）；数据量大时需后端分页扩展。
- **名称可见性**：服务端只对调用方可见的主体/资源补充名称；不可见、hidden、已删除或已移出快照的资源只保留原始 `type`/`id`，页面显示“未解析/当前不可见”占位，不显示 UUID 主文本。名称在查询时按当前记录解析、不存快照，改名后新查询生效；名称不用于授权裁决，缺失时前端保守降级。
- **授权资源筛选的数据来源**：项目/文件选择器加载调用方可见项目/文件（与 `/search` 同一边界）；没有可见项目或资源不在可见列表时，使用折叠的“高级筛选（按 ID）”输入原始 ID。选择器条件与高级 `resource_id` 写入同一筛选字段，二者互斥覆盖。筛选语义：`resource_type=project`（或仅传 `resource_id`）时匹配项目级授权与该项目下的文件级授权（`grant_resources.project_id`）；`resource_type=file` 时只匹配该文件。筛选仅与调用方可见范围取交集，不扩大可见授权。
- **下载为单文件、无断点续传/Range/ZIP**（与服务端范围一致）；大文件需整块读入内存做 SHA-256 校验后再保存。
- **自动刷新**：token 过期/401 时刷新；无后台定时刷新（页面空闲超过 access TTL 后的首个请求会触发 refresh）。
- **下载结果不回传**：成功/失败仅前端 Toast 展示；不写回审计（中心只记录 ticket 签发/核销）。
- **错误提示**：`describeError` 对已知 code 映射中文；未知 code 回退服务端 `detail`，可能为英文；`validation.failed` 会拼接字段消息（如混合密级项目级授权由服务端返回字段 `resources` 的英文消息，弹窗直接展示）。
- **审计来源网络**：审计事件记录操作请求的 TCP 对端 IP（`network.ip`；不记录端口），不读取/不信任 `X-Forwarded-For`、`Forwarded`、`X-Real-IP` 等转发头；后台/系统事件无来源网络，页面显示 `—`。当前部署无内置反向代理；若生产前置反代，需按 [backlog.md](backlog.md) 的可信代理策略扩展后才能记录真实客户端 IP。

### 8.2 已确认增补与仍有限制

**已落地的人读名称增补**（仅向后兼容的可选响应字段；不改变权限、范围或枚举边界；契约见 [spec/README.md](../spec/README.md) 第 8 节）：

1. **`Grant` 响应**：`resources[]` 为 `GrantResource`（`type`/`id` 必填；可见资源补充 `project_id`、`project_name`、`file_path`、`classification`、`owner`），`subject` 为 `GrantSubject`（补充 `display_name`、user 的 `username`），顶层补充 `created_by` 与 `requested_days`。待办/授权卡据此展示资源/主体名称、申请期限与创建者，区分「我发起的」与「我参与的」；不可见资源只保留 `type`/`id`。
2. **`Connector` 名称**：`Connector` 增加可选 `name`（1..128 字符，不要求唯一，未命名时省略）；`POST /connectors/create` 接受可选 `{name}` 请求体；`/search` 的项目卡片与 `/projects/detail` 补充 `connector_name` 与 `connector_owner`（仅对可见项目）。未命名连接器显示“未命名连接器（所有者）”；现有连接器不做名称回填。
3. **审计显示名与操作者用户名筛选**：`AuditEvent` 按当前记录补充 `actor.display_name`/`actor.connector_name`、`resource.display_name`/`resource.project_name`/`resource.connector_name`；`POST /audit/query` 增加可选 `actor_username` 精确过滤（去首尾空白、区分大小写、仅匹配 user actor）。主行使用名称，原始 ID/事件 ID/请求 ID 在行内“技术详情”保留。
4. **连接器创建入口**：连接器页新增创建弹窗可填名称（默认预填“<显示名> 的连接器”，可修改或留空）；凭据仍只显示一次。
5. **目录枚举边界不变**：`/users/list` 仅管理员；主动授权的个人受益人候选人通过 `POST /grants/subject-candidates`（仅资源所有者、管理员或有效 `manage_grants` 持有者）；组 owner 添加成员通过 `POST /groups/members/candidates`。普通用户与无授权管理能力的用户仍不能枚举全部用户；但可在可见的待办/授权中看到参与者名称、在可见审计事件中看到操作者/资源名称。不新增按名称枚举用户/连接器/隐藏资源的接口。

**仍有限制**：

1. **`Connector` 响应无凭据状态字段**：撤销凭据后只能依据 `online=false` 推断；页面在本次会话内用本地标记显示「凭据已撤销」，刷新后仅显示离线。重置/撤销按钮仍保留（管理员/所有者可重新重置）。
2. **`access_status`/`is_admin`**：Web 按当前契约字段展示，并在缺失时做安全降级（`is_admin` 缺失仅对预置 `admin` 用户名降级；`access_status` 缺失按 owner/L1 推断）；若后端未返回这些字段，界面仍可运行但部分状态展示可能不精确。
3. **审计事件 `project.update`/`file.update`**：Web 审计动作筛选包含这两个动作；若后端未写入，筛选结果为空（不报错）。
4. **未新增的增补**：`POST /connectors/update`（重命名旧连接器）、`POST /audit/actors`（操作者候选下拉）与 Grant 分页未纳入本轮；`/grants/list` 仍返回数组，旧连接器保持未命名回退。

以上不阻塞主流程；名称增补与筛选行为由中心 Go 集成测试、契约测试与 Web 单测/Playwright 覆盖。如后续发现后端行为与契约不一致，按已知限制记录并修复。

## 9. 安全与验收要点

- 服务端仍是唯一安全边界：Playwright 对以下越权直接调用 API 断言被拒：普通用户 `users/list` → 403；非组 owner/非管理员查询组成员候选或添加组成员 → 403；无授权管理能力的用户查询授权候选人 → 403；隐藏项目详情/文件 ticket → 404；admin 对 hidden 文件取 ticket → 403（含 L1；owner 可取）；未授权 L2 取 ticket → 403；撤销后取 ticket → 403；非所有者/管理者修改项目 → 403；管理者改 discoverability → 403；文件级管理者改文件摘要 → 403。UI 隐藏/禁用仅作体验。
- 名称增补不扩大枚举：名称只对调用方本来可见的授权/事件/项目/资源补充；不可见资源不返回名称/父项目/所有者；不新增按名称枚举用户或连接器的接口；客户端不因名称存在/缺失改变权限判断。
- 凭据/密码/PAT/连接器凭据只显示一次；审计页与页面文本扫描不含密码、PAT/连接器凭据/ticket 前缀、原文内容；`localStorage` 为空、`sessionStorage` 仅 PKCE 且使用后清除；URL 不出现 access token/code 残留；主流程页面文本不出现原始 UUID（由 Playwright 断言主行/主卡文本），技术详情按需展开。
- 审计查询范围完全由服务端控制；Web 不提供修改/删除审计入口；`search.execute` 不记录 q（测试断言审计行不含搜索关键词）。
- 删除边界同第 1 节：项目删除仅 owner/admin 可在管理页执行，二次确认并提示不删除连接器原始数据；不提供文件、用户、组、连接器与连接器原始数据删除入口。所有破坏性/状态变更操作均有确认；拒绝申请可填写原因（只保存在授权记录 `decision_reason`，审计 reason 固定机器码 `rejected`/`ok`，不写入用户自由文本）。

## 10. 遗留

- Edge 人工验收与真实 CA 信任环境验收由人工按第 7 节执行（记录进验收记录）。
- 第 8.2 节“仍有限制”中的连接器凭据状态字段、旧连接器重命名、审计操作者候选与授权分页是否在后续版本扩展接口，由 lead/产品决定（当前按已知限制处理）。
