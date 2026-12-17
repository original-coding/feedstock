# Web 管理与发现界面（T08）

> 状态：已实现并通过真实栈 Web E2E 验收（2026-12-15：**15 passed / 0 failed / 0 skipped**；T01–T06 中心 + T03 连接器 + 真实 embedding；详见第 6.6 节）
> 代码：`web/`（React 18 + TypeScript + Vite，手写 CSS，无重型 UI 库）；测试：`tests/web/`（Playwright + 系统 Chrome）
> 相关规则：`docs/current.md` 第 2、7、8、9、10、11 节；`docs/design/systems/web.md`；`docs/design/acceptance.md` 4.1；`spec/openapi/center-v1.yaml`、`spec/auth.md`、`spec/errors.md`、`spec/audit-actions.md`；`notes/implementation.md` 第 6 节

## 1. 职责与边界

Web 是浏览器侧的管理与发现界面，只做交互与展示：

- **服务端裁决**：所有授权、可见性、访问状态、字段修改权限、下载资格均由中心服务端判定；前端按 `is_admin`、owner、grant 信息适度展示/隐藏按钮，但隐藏或禁用不是安全边界（Playwright 中同时用直接 API 验证越权被拒）。
- **不代理原文**：下载走「中心签发一次性 ticket → 浏览器直连连接器取数（`Authorization: Bearer <ticket>`）→ WebCrypto SHA-256 校验 → 保存」，中心与 Web 都不代理文件字节。
- **不保存 token**：access token 只在内存；refresh token 只在 HttpOnly Cookie；`sessionStorage` 仅暂存 PKCE verifier/state；`localStorage` 不使用。
- **不展示/不落库凭据明文**：PAT、连接器凭据、用户初始/重置密码只在创建/重置响应中显示一次，关闭即从内存清除；列表与后续查询不显示明文。
- **无删除入口**：不提供项目/文件/用户/组/连接器的删除操作；文件从快照移除由接入流程隐藏，历史版本与授权保留。
- **移动端不支持**：以桌面浏览器（≥1024px）为主；窄屏仅做基本降级。

## 2. 页面清单

所有页面为 history 路由（中心 SPA fallback 把非 `/api/` 的 GET 返回 `index.html`）。

| 路由 | 页面 | 主要能力 | 数据来源（中心 API，均为 POST） |
| --- | --- | --- | --- |
| `/login` | 登录 | 账号密码登录；错误提示（凭据错误、停用、校验）；登录成功后按需进入强制改密或 PKCE 授权 | `POST /auth/login`、`/oauth/authorize` |
| `/change-password` | 改密（强制/主动） | 首次登录或管理员重置后强制改密；密码策略前端预校验 + 服务端 422 字段错误；改密后撤销全部会话，用新密码重新登录并重新走 PKCE；可退出登录 | `POST /auth/password`、`POST /auth/login`、`/oauth/authorize` |
| `/oauth/callback` | OAuth 回调 | 校验 `state` 与 PKCE verifier、换 access token、调用 `/auth/me`、清理 URL 后进入 `/discover`；失败展示错误并清理一次性状态 | `POST /oauth/token`、`/auth/me` |
| `/discover` | 发现 | 自由文本 + 模式（hybrid/keyword/semantic）；过滤（connector/tag/classification/project_name/path/updated_from/to/access_status）；分页；项目卡片（连接器、项目名/摘要、标签、最高密级、owner、更新时间、在线/离线、命中文件与片段、matched_by、访问状态、access_summary）；操作：查看详情、申请访问、下载、跳转管理 | `POST /search`、`/projects/detail`、`/files/fetch-ticket`、`/grants/create`、`/connectors/list` |
| `/manage` | 数据管理 | 连接器 → 项目 → 文件树（目录折叠/展开）；项目/文件详情；编辑摘要、标签、discoverability（按权限显示；文件级 `manage_grants` 不显示文件编辑入口，仅项目级管理权可改文件摘要）；授权、申请、撤销入口；资源授权列表；无删除入口；支持 `?project_id=&file_id=` 深链 | `POST /search`、`/connectors/list`、`/projects/detail`、`/projects/update`、`/files/update`、`/grants/list|create|revoke`、`/files/fetch-ticket` |
| `/todos` | 待办 | 待我审批（owner 的 pending 申请：资源摘要、申请人/组、用途、期限、批准/拒绝+拒绝原因）；我发起的待审批申请（可撤回）；其他与我相关的待审批 | `POST /grants/list?state=pending`、`/grants/approve|reject|revoke`、`/projects/detail`、`/groups/list`、`/users/list`（仅 admin） |
| `/grants` | 授权 | 授权列表与过滤（state/action/resource_type/resource_id/subject_type）；状态/动作/期限/审批信息；批准入口跳转待办；撤销/撤回；主动发起授权（项目/文件批量、个人/组、view/fetch_raw/manage_grants、用途、期限）；混合密级项目的项目级 view/fetch_raw 由服务端返回 `422 validation.failed` 并在弹窗展示 | `POST /grants/list|create|revoke`、`/projects/detail`、`/groups/list`、`/users/list`（仅 admin） |
| `/pats` | PAT | 列表（名称/创建/到期/最近使用/状态，不显示明文）；创建（明文只显示一次并提示保存）；撤销；期限 1–3650 天 | `POST /pats/list|create|revoke` |
| `/connectors` | 连接器 | 列表（普通用户自己的；管理员全部）；在线/离线、fetch_url、软件版本、磁盘容量/占用、last_seen；创建（凭据只显示一次）；重置凭据（只显示一次）；撤销凭据；管理员可管理任意连接器但不能查看明文 | `POST /connectors/list|create|detail|credential/reset|credential/revoke` |
| `/users` | 用户管理（仅 admin） | 列表（角色/启用状态/时间）；创建（初始密码只显示一次）；改显示名；启用/停用（预置 admin 受保护不可停用）；重置密码（一次性）；普通用户直接访问显示无权限页 | `POST /users/list|create|update|password-reset` |
| `/groups` | 用户组 | 列表（所有登录用户可见）；管理员创建组/改名称与 owner；成员查看/加/删（admin 或组 owner）；添加成员为可搜索输入框：按姓名/用户名/用户 ID 匹配候选（候选不含系统管理员），无匹配时下拉展示全部可添加用户（可滚动选择）；非 owner 仅见组名/owner，看不到成员；组 owner 不自动成为成员、不自动获得资源权限 | `POST /groups/list|create|detail|update|members/list|members/candidates|add|remove`、`/users/list`（仅 admin） |
| `/audit` | 审计 | 过滤（action/actor_id/resource_type/resource_id/decision/from/to）+ 分页表格；展示全部约定字段（**时间精确到秒**、动作、**操作者用户名 + ID**、**来源网络 `IP:port`**、资源含**组名**/connector/project/path、决策、原因、请求 ID、事件 ID）；范围完全由服务端控制，只读 | `POST /audit/query` |

状态与体验：

- 每个数据页均区分 **加载中 / 空状态 / 错误态（可重试）/ 无权限**；连接器离线时在卡片与详情给出离线提示，下载/更新失败展示 problem 信息。
- 危险/状态变更操作（停用/启用、重置密码、重置/撤销凭据、撤销授权、批准/拒绝、撤回、移除成员）使用确认弹窗；拒绝申请可填原因。
- 全局 Toast 展示操作结果；下载成功/失败、凭据一次性明文、错误提示均可用 `data-testid` 定位（供 Playwright 断言）。
- 顶部导航按 `is_admin` 隐藏「用户」入口；`/users` 直接访问对普通用户显示无权限页（不调用管理 API）；其余页面也可通过直接 API 验证 403/404。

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
- 改密成功后服务端撤销**全部**登录会话（含当前）与全部 refresh token，并清除 `feedstock_session`/`feedstock_refresh` cookie（T07 A4；`spec/auth.md` 2.2：登录会话在改密时结束）。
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

1. 用户点击文件「下载」（仅 `access_status` 为 `owner` / `direct` / `granted` 时展示；`pending` 显示「审批中」，`requestable` 显示「申请访问」）。hidden 文件对非 owner（含 admin）由服务端返回 `requestable`，因此只显示「申请访问」而不会显示下载（owner 仍为 `owner` 可下载；T07 A1）。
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

- **CORS**：连接器配置 `allowed_origins` 必须包含 Web 的来源（`WEB_ORIGIN`，如 `https://localhost:8443`）；连接器取数端点需对允许来源返回 `Access-Control-Allow-Origin`、`Access-Control-Expose-Headers: Content-Disposition, X-Feedstock-Content-Hash`，并响应 `OPTIONS` 预检（`Access-Control-Allow-Methods: POST`、`Access-Control-Allow-Headers: Authorization, Content-Type`）；错误响应也带 CORS 头，Web 才能读取 problem。
- **TLS/CA**：连接器取数地址必须为 HTTPS（`public_fetch_url`，如 `https://localhost:9443/v1/files/content`）；浏览器需信任签发连接器证书的组织 CA（`tmp/certs/ca.crt`）。本地人工验收可在系统/浏览器信任库导入 CA；自动化测试通过 Playwright `ignoreHTTPSErrors: true` 忽略证书错误（仅测试环境）。
- **地址可达**：浏览器需能解析并访问连接器的 `public_fetch_url`（跨设备时确保 DNS/防火墙/证书 SAN 正确）；`fetch_url` 由连接器心跳上报，Web/中心不重写。
- **在线判断**：连接器凭据未撤销且 `last_seen_at` 在 60 秒内才在线；离线时 ticket 签发返回 `409 connector.offline`。凭据撤销后立即离线。

## 5. 构建、开发与运行

### 5.1 依赖

`web/package.json`：

- 运行时：`react`、`react-dom`（18.3.1）。
- 开发/构建：`vite`（6.4.6）、`@vitejs/plugin-react`（4.7.0）、`typescript`（5.9.3）、`@types/react`、`@types/react-dom`、`@types/node`、`tsx`（仅用于运行 TS 单元测试）。
- 不引入重型 UI 组件库或路由/状态库：路由（history + popstate）、Toast、Modal、下载编排等均为手写；CSS 在 `web/src/styles.css`（无外部字体/图片依赖，仅内联 SVG favicon）。

### 5.2 命令

```bash
cd web
npm install            # 首次安装依赖（npm_config_cache 已在 tmp/toolchain/env.sh 配置）
npm run typecheck      # tsc --noEmit
npm run test           # 单元测试：PKCE / 令牌与 API 客户端 / 下载校验 / 表单校验 / 权限逻辑（node:test + tsx）
npm run build          # 产出 web/dist（index.html + assets/*.js|css + favicon.svg）
npm run check          # typecheck + test + build
```

- 构建产物 `web/dist` 由中心同源静态服务（`base: '/'`）。`web/dist/` 与 `web/node_modules/` 不提交（`web/.gitignore`）。
- 修改 `web/` 后需重新构建并让中心提供新的 `web/dist`：Compose 部署执行 `scripts/dev-up.sh --build`（或重新 `docker compose build center`）并重启 `center`；`tests/web/run.sh` 会校验中心返回的首页资源与当前 worktree 的 `web/dist` 是否一致，不一致时以退出码 5 提前失败（可用 `WEB_E2E_SKIP_DIST_CHECK=1` 跳过）。

### 5.3 本地开发（可选）

```bash
cd web
VITE_DEV_CENTER=https://localhost:8443 npm run dev   # http://127.0.0.1:5173，/api 代理到中心
```

注意：OAuth 的 `redirect_uri` 固定为 `WEB_ORIGIN + "/oauth/callback"`。若用 Vite dev server 调试登录，需要把中心的 `WEB_ORIGIN` 配成 `http://127.0.0.1:5173`（并在连接器 `allowed_origins` 加入该来源）；常规验收直接使用中心同源提供的 `web/dist`，无需 dev server。

### 5.4 运行时要求

- 浏览器：Chrome（自动化/主验收）；Edge 人工验收（同为 Chromium 内核，流程一致）。不支持移动端。
- 需要 `crypto.subtle` 与 `crypto.getRandomValues`（HTTPS 或 localhost 安全上下文；中心以 HTTPS 提供）。
- 会话有效期：access token 约 30 分钟，refresh 约 8 小时（与中心配置一致）。

## 6. Playwright Web E2E

### 6.1 位置与组成

```
tests/web/
  run.sh                  # 入口：读取 state、确保状态连接器在线、校验 web/dist、运行 Playwright、输出摘要与报告路径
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

- 平台栈已启动（真实中心 + PostgreSQL + embedding + 连接器构建产物 `src/connector/dist/server.js`），并已完成 T09 后端 E2E，生成 `tmp/e2e/e2e-state.json`（字段：`base_url`、`ca_cert`、`admin`、`users`（alice/bob/charlie，含当前有效密码）、`groups`、`connectors`、`projects`、`connector_config`、`storage_dir`）。
- 中心同源提供当前 worktree 构建的 `web/dist`（见 5.2 的构建与校验）。
- 全局 Playwright：`/opt/dsh-e2e/node_modules`（`@playwright/test` 1.64）；系统 Chrome：`/opt/google/chrome/chrome`。
- WSL 环境：`HOME` 不可写 → `run.sh` 将 `HOME` 指向 `.browser-tmp/home`；Chrome 以 `--no-sandbox --disable-dev-shm-usage` 启动；`NODE_EXTRA_CA_CERTS` 指向 state 的 `ca_cert` 供 Node API 辅助信任组织 CA；浏览器上下文 `ignoreHTTPSErrors: true`。所有临时产物在 `.browser-tmp/`（不提交）。
- 若 `tmp/e2e/e2e-state.json` 不存在：`run.sh` 打印「等待平台栈就绪」并以退出码 **2** 结束，不运行浏览器测试、不伪造通过。

### 6.3 运行

```bash
# 在仓库根（或 worktree 根）执行；建议先 source tmp/toolchain/env.sh
bash tests/web/run.sh                    # 全量 Web 规格
bash tests/web/run.sh -g "发现"           # 仅跑匹配用例（参数透传给 Playwright）
bash tests/web/run.sh -g "申请-审批-下载"
E2E_STATE=/abs/path/e2e-state.json bash tests/web/run.sh
WEB_E2E_SKIP_DIST_CHECK=1 bash tests/web/run.sh
```

`run.sh` 行为：

1. 读取 state（优先 `E2E_STATE`；其次当前 worktree 的 `tmp/e2e/e2e-state.json`；再回退主工作区 `tmp/e2e/e2e-state.json` 与主工作区下最新的 `.worktrees/*/tmp/e2e/e2e-state.json`）。主工作区根由 `git rev-parse --git-common-dir` 推导，不硬编码绝对路径（T07 B7）；缺 state → 退出码 2。
2. 设置 `NODE_EXTRA_CA_CERTS`、`NODE_PATH`、可写 `HOME`、`E2E_*` 环境变量与产物目录 `.browser-tmp/out`。
3. 校验中心可访问、且中心返回的 Web 入口与当前 `web/dist` 一致（防止测到旧界面）。
4. 若 state 对应的状态连接器未在线：按 state 的 `connector_config` 启动 `node src/connector/dist/server.js --config "$connector_config"`（可用 `FEEDSTOCK_CONNECTOR_SERVER` 覆盖路径；worktree 无构建产物时依次回退主工作区 `src/connector/dist/server.js` 与主工作区下已构建的 `.worktrees/*/src/connector/dist/server.js`，均为相对仓库根的路径），轮询等在线（最长 40 秒）；`run.sh` 结束时停止自己启动的状态连接器。
5. 运行 Playwright（`global-setup` 创建唯一 runId 测试数据；`global-teardown` 清理测试连接器与 setup PAT）。
6. 输出结果摘要（通过/失败/跳过数、耗时）与报告/截图路径；退出码即 Playwright 结果。

> 在尚未构建连接器的 worktree 运行前：先 `cd src/connector && npm ci && npm run build`，或设置 `FEEDSTOCK_CONNECTOR_SERVER` 指向已构建的 `server.js`。若 state 在其他 worktree，可显式 `E2E_STATE=<path>/tmp/e2e/e2e-state.json bash tests/web/run.sh`，或依赖上述基于主仓库根的 `.worktrees/*` 自动回退（无需硬编码绝对路径）。

产物（`.browser-tmp/out/`，不提交）：

- `web-e2e-report.json`（JSON 报告，含 `stats`）、`web-e2e-html/index.html`（HTML 报告）、`web-e2e-summary.txt`（摘要）；
- `screenshots/*.png`（关键步骤截图：登录/强制改密/发现/管理/待办/授权/下载/连接器/用户/组/审计/离线等）；
- `playwright-artifacts/`（失败用例 trace 与失败截图）；
- `downloads/`（下载校验用文件，内容为合成测试夹具）；
- `state-connector.log`、`test-connector.log`（连接器日志，不含秘密）；
- `web-e2e-setup.json`（含测试用户初始密码等一次性夹具，文件权限 600，不提交、不打印）。

### 6.4 测试数据（可重复、唯一前缀）

`global-setup` 每个 run 使用唯一 `runId`（`we2e<时间><随机>`），不修改 T09 state 中的已有项目/连接器/用户（除测试自建数据）：

- 通过 alice 创建**测试专用连接器**（`connector_id` 唯一），克隆 state 的 `connector_config` 生成第二份配置（独立端口/存储/`public_fetch_url`，`allowed_origins` 含 Web 来源），启动第二个真实连接器进程。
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

### 6.5 覆盖对照（`docs/design/acceptance.md` 4.1 与 ticket 清单）

| 验收项 | 规格 |
| --- | --- |
| 未登录跳转、首次登录强制改密、密码策略错误、PKCE S256、刷新保持、登出、无 token 泄漏（localStorage/sessionStorage/URL/console/cookie） | `01-auth` |
| 管理员重置密码后强制改密；停用用户立即失效（已登录页面后续 API/刷新回登录 + PAT/access 失效）；重新启用；预置 admin 不可停用 | `01-auth` |
| PAT 创建（只显示一次）、多命名/期限、列表不显示明文、撤销后 API 立即失效 | `02-pat-connectors` |
| 连接器创建/重置/撤销（凭据只显示一次与状态）、普通用户只见自己的、管理员见全部但看不到明文、普通用户直接 API 403 | `02-pat-connectors` |
| 发现：关键词/语义（真实 embedding）/混合、过滤组合（connector/tag/classification/project_name/path/updated_from/access_status）、分页、无结果空态、详情弹窗、访问状态、hidden 不出现（owner/admin 例外）与直接 API 404；admin 对 hidden 描述符可见但取数 403（含 L1，access_status=requestable），owner 可取 | `03-discover` |
| 管理：连接器→项目→文件树折叠、项目/文件详情、编辑摘要/标签/discoverability（owner）、无删除入口、委托管理权边界（项目级管理者可改摘要/标签、API 403 改 discoverability、未授权项目 403；文件级管理者可管理该文件授权但无编辑入口且 API 403 改摘要） | `04-manage` |
| 申请-审批-下载：bob 申请 L2 → alice 待办批准 → 浏览器下载（下载事件、字节与 SHA-256 校验、文件名）→ L1 直接下载 → 撤销 → 失去下载资格 + 直接 API 403；拒绝（带原因）与撤回 | `05-grant-download` |
| 连接器离线：发现离线标记、下载失败展示 problem（`connector.offline`）且不触发保存、API 409 | `05-grant-download` |
| 用户/组管理：创建用户（初始密码一次）、改显示名；创建组、加成员；组 owner 管理成员（移除/按 UUID 添加）；非 owner 成员受限与 API 403 | `06-users-groups-audit` |
| 审计范围：admin 全部、alice（所有者）相关、bob 仅自己操作与参与授权；动作过滤；8 字段完整；q 不落审计；敏感信息扫描；分页控件 | `06-users-groups-audit` |
| 错误/无权限/离线：普通用户 `/users` 无权限页、检索网络失败错误态与重试、启动刷新时网络失败离线态与恢复 | `06-users-groups-audit` |

### 6.6 证据与判定（2026-12-15 实测）

- **运行命令**：`bash tests/web/run.sh`（不设 `E2E_STATE`，自动使用当前 worktree 或主工作区 `tmp/e2e/e2e-state.json` / `.worktrees/*/tmp/e2e/e2e-state.json`；T07 起回退路径均相对主仓库根解析，不硬编码绝对路径）。
- **环境**：T09 全栈（center/db/embedding healthy；`https://localhost:8443`；`CLOCK_OFFSET=0s`）；state 由 T09 后端 E2E 产出（59/59 全绿）；9443 空闲，`run.sh` 按 state 的 `connector_config` 启动状态连接器并等在线；`global-setup` 新建测试专用连接器（随机空闲端口）与 6 个唯一前缀项目、2 个测试用户；测试结束停连接器并撤销 setup PAT。
- **结果**：**15 passed / 0 failed / 0 skipped / 0 flaky**，耗时约 76.8s，退出码 0；`web-e2e-report.json` 的 `stats = {expected: 15, skipped: 0, unexpected: 0, flaky: 0}`。
- **首轮失败与修复**：T09 首次运行得到 12 passed / 1 failed / 2 skipped。唯一失败为测试断言 `waitToast('已移出')` 与 UI 文案 `已将 <显示名> 移出「组名」` 不连续匹配（后端 `group.member_remove` 实际成功、审计正常）；将断言改为 `'移出'` 后，serial 模式下被跳过的「审计」「错误/无权限/中心不可用」2 条恢复运行并通过；同时把硬编码显示名 `'Bob 分析'` 改为读取 state 的 `bob.display_name`（实际为“普通用户 Bob”）。未改 `web/src`，无需重建 center 镜像。
- **产物路径**（`.browser-tmp/` 不提交）：`.worktrees/08-web/.browser-tmp/out/web-e2e-report.json`、`web-e2e-html/index.html`、`web-e2e-summary.txt`、`screenshots/*.png`（57 张）、`downloads/`（下载字节校验夹具）、`playwright-artifacts/`（最终全绿时为空，仅失败时生成 trace/失败截图）。
- **后端缺陷**：Web E2E 未发现后端缺陷；契约缺口按已知限制处理（见 8.2，lead 确认不扩接口）。
- **T09 最终全量验收证据**：`scripts/e2e.sh`（重置 DB → 后端 E2E → 连接器打包 → Web E2E → 日志扫描）会在 T09 的 worktree 再跑一次 Web 并产出最终截图/报告（`.worktrees/09-platform/.browser-tmp/out/` 与 `tmp/e2e-run/`）；Web 侧 15/15 已独立实测通过。
- 通过标准：`run.sh` 退出码 0，JSON 报告 `stats.unexpected=0`；截图/报告路径记录在 `docs/acceptance-record.md`（由 lead/T10 汇总）与 T08 ticket Comments。
- 若栈暂时不可用：`run.sh` 退出码 2 并明确提示，不产生通过结论；可独立验证的部分为 `npm run check`（typecheck + 单元测试 + 构建）、`tests/web` 静态/语法检查与本文档。
- 本地 UI 冒烟（开发期替代，不替代验收）：真实栈就绪前，用临时假中心 + 真实 Chrome 跑通 73 项界面断言（产物在 `.browser-tmp/out/smoke-*.png`，不提交）；该冒烟不纳入验收证据。

## 7. Chrome / Edge 说明

- **Chrome 自动化（主验收）**：`tests/web/run.sh` 使用系统 Chrome（`/opt/google/chrome/chrome`）与 Playwright `@playwright/test` 1.64；`ignoreHTTPSErrors: true` 仅用于测试环境信任自签 CA；`--no-sandbox --disable-dev-shm-usage` 适配 WSL/容器。
- **Edge 人工验收**：Edge 为 Chromium 内核，页面与流程一致。人工验收步骤：
  1. 将 `tmp/certs/ca.crt` 导入系统/Edge 受信任根证书（或按部署文档信任组织 CA），重启浏览器；
  2. 访问 `https://localhost:8443`，用管理员/普通用户账号走：登录（首次改密）→ 发现（关键词/语义/过滤/分页）→ 查看详情 → 申请 → 所有者待办批准 → 下载并确认文件与 SHA-256 提示 → 撤销 → 管理页编辑/授权 → 连接器/用户/组/PAT/审计；
  3. 在 Edge DevTools 确认：`localStorage` 为空、`sessionStorage` 无 token、Console 无脚本错误、Network 中 ticket 只在连接器请求头、无 token 明文出现在 URL/日志；
  4. 断网/离线场景：停止连接器或撤销凭据后下载应失败并展示 problem；重新启用/恢复后正常。
- 自动化测试忽略证书错误不能替代真实环境 CA 信任验证：部署/人工验收需在信任 CA 的浏览器中确认 HTTPS 下载可用。
- Windows/macOS 浏览器不在本轮开发验收范围（见 ADR-0007）；移动端不支持。

## 8. 已知限制与契约缺口

### 8.1 界面/实现限制

- **移动端不支持**：布局以桌面为主（≥1024px），窄屏仅基本降级；不保证触屏/小屏体验。
- **管理树/搜索结果规模**：`/search` 单页最多 200 个项目；管理树与授权资源解析按该上限加载可见项目。项目很多时需分页/懒加载优化（MVP 未做）。
- **授权列表无分页**：`/grants/list` 契约返回数组，页面一次展示全部（按创建时间倒序）；数据量大时需后端分页扩展。
- **待办/授权资源解析**：`/grants/list` 只返回资源 ID；文件 ID 需通过可见项目详情解析。已做优化（仅取授权引用与本人项目；仍有未解析文件时再按可见项目补取一次；无授权时不取详情），但作为受益人/管理员仍可能触发对多个可见项目的 `project.view` 审计。
- **下载为单文件、无断点续传/Range/ZIP**（与服务端范围一致）；大文件需整块读入内存做 SHA-256 校验后再保存。
- **自动刷新**：token 过期/401 时刷新；无后台定时刷新（页面空闲超过 access TTL 后的首个请求会触发 refresh）。
- **下载结果不回传**：成功/失败仅前端 Toast 展示；不写回审计（中心只记录 ticket 签发/核销）。
- **错误提示**：`describeError` 对已知 code 映射中文；未知 code 回退服务端 `detail`，可能为英文；`validation.failed` 会拼接字段消息（如混合密级项目级授权由服务端返回字段 `resources` 的英文消息，弹窗直接展示）。
- **审计来源网络**：审计事件记录操作请求的 TCP 对端 IP/端口（`network.ip`/`network.port`），不读取/不信任 `X-Forwarded-For`、`Forwarded`、`X-Real-IP` 等转发头；后台/系统事件无来源网络，页面显示 `—`。当前部署无内置反向代理；若生产前置反代，需按 [backlog.md](backlog.md) 的可信代理策略扩展后才能记录真实客户端 IP。

### 8.2 契约缺口（不擅自扩接口；已记录 ticket Comments 通知 lead）

1. **`Grant` 响应缺创建者、项目 ID 与申请期限字段**：只有 `grant_id/resources/subject/action/state/purpose/created_at/expires_at/decided_*`。
   - 待办/授权页无法区分「我发起的申请」与「他人发起、我作为组受益人/管理者参与的授权」；也无法精确展示“申请期限（requested days）”，仅能展示待批截止/授权到期时间。
   - `subject.id` 只有用户 ID/组 ID：非管理员无法调用 `/users/list`，因此用户主体在待办/授权中可能显示为「用户 `<uuid>`」而非姓名；组主体可通过 `groups/list` 显示组名。管理员视图可解析全部姓名；**非管理员若为某个组的 owner，会通过 `/groups/members/list` 解析自己与该组成员**（`web/src/lib/directory.ts`），其余用户仍回退 UUID（悬停标题保留原始 ID）。**审计页不受此限制**：审计查询响应由服务端对可见事件补充 `actor.username` 与 `resource.group_name`（按当前用户/组记录解析，不存名称快照），因此普通用户/owner 也能看到可见事件中的操作者用户名与组名；待办/授权页的用户主体解析仍按上述规则。
   - 前端按 `resources` 是否归属自己/有效 `manage_grants` 归类审批与撤销入口；`manage_grants` 的受益人无法通过接口判断“创建者”，故“我发起的待审批”未覆盖所有管理者发起的场景（可在授权页看到并撤销）。
2. **`Connector` 响应无凭据状态字段**：撤销凭据后只能依据 `online=false` 推断；页面在本次会话内用本地标记显示「凭据已撤销」，刷新后仅显示离线。重置/撤销按钮仍保留（管理员/所有者可重新重置）。
3. **`/users/list` 仅管理员**：与上条相关，非管理员 owner 无法枚举全部用户（主动授权给个人时：自己及自己作为 owner 的组成员可从下拉选择，其余需填写对方 UUID；组授权可通过 `groups/list` 选择）。组 owner **添加成员**时改由 `POST /groups/members/candidates` 获取本组可添加候选（启用、非系统管理员且未在组内），可在输入框按姓名/用户名/用户 ID 搜索；该接口仅管理员或该组 owner 可调用（其他用户 403），不能用于枚举全部用户。主动授权给个人仍受此限制。
4. **`access_status` / `is_admin`**：为 T01 补充字段；Web 已按 notes 实现并在缺失时做安全降级（`is_admin` 缺失仅对预置 `admin` 用户名降级；`access_status` 缺失按 owner/L1 推断）；若后端未返回这些字段，界面仍可运行但部分状态展示可能不精确。
5. **审计事件 `project.update`/`file.update`**：由 T01 补充；Web 审计动作筛选包含这两个动作；若后端未写入，筛选结果为空（不报错）。

以上均不阻塞主流程，并已在真实栈 Web E2E 的 15 个场景中验证可通过（前端已做降级/说明）；如后续发现后端行为与契约不一致，按 ticket Comments 记录并通知 lead 修复。

## 9. 安全与验收要点

- 服务端仍是唯一安全边界：Playwright 对以下越权直接调用 API 断言被拒：普通用户 `users/list` → 403；非组 owner/非管理员查询候选用户或添加组成员 → 403；隐藏项目详情/文件 ticket → 404；admin 对 hidden 文件取 ticket → 403（含 L1；owner 可取）；未授权 L2 取 ticket → 403；撤销后取 ticket → 403；非所有者/管理者修改项目 → 403；管理者改 discoverability → 403；文件级管理者改文件摘要 → 403。UI 隐藏/禁用仅作体验。
- 凭据/密码/PAT/连接器凭据只显示一次；审计页与页面文本扫描不含密码、PAT/连接器凭据/ticket 前缀、原文内容；`localStorage` 为空、`sessionStorage` 仅 PKCE 且使用后清除；URL 不出现 access token/code 残留。
- 审计查询范围完全由服务端控制；Web 不提供修改/删除审计入口；`search.execute` 不记录 q（测试断言审计行不含搜索关键词）。
- 无删除入口；所有破坏性/状态变更操作均有确认；拒绝申请可填写原因（T07 A5 起只保存在授权记录 `decision_reason`，审计 reason 固定机器码 `rejected`/`ok`，不写入用户自由文本）。

## 10. 遗留

- **T09 最终全量 `scripts/e2e.sh` 与验收记录**：Web 侧已独立实测 15/15 通过（见 6.6）；T09 将在其 worktree 重置 DB 后跑最终全量并产出 `tmp/e2e-run/` 与 `.browser-tmp/out/` 证据，由 lead/T10 汇总进 `docs/acceptance-record.md`。
- Edge 人工验收与真实 CA 信任环境验收由人工按第 7 节执行（记录进验收记录）。
- 上述契约缺口是否在后续版本扩展接口，由 lead/产品决定（当前按已知限制处理）。
