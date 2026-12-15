# T08 Web 管理与发现界面

> Status: done
> Blocked by: 无（可先对契约开发；Playwright 端到端待平台栈与 E2E 就绪后运行）
> Branch: `t08-web`（worktree `.worktrees/08-web`，从 `integration/mvp-v1` 创建）
> 写入范围：`web/`、`tests/web/`、`docs/web.md`；不改中心/连接器/embedding/spec/平台脚本。

## 背景与指针

- 必读：`notes/implementation.md` 第 0、2、3、6 节；`docs/current.md` 第 2、7、8、9、10、11 节；`docs/adr/0003`、`0007`；`docs/design/systems/web.md`、`docs/design/acceptance.md` 4.1；`spec/openapi/center-v1.yaml`、`spec/schemas/search-result.json`、`spec/auth.md`。
- 环境：WSL；`source tmp/toolchain/env.sh`；`HOME` 不可写，npm 用 `npm_config_cache`；系统 Chrome `/opt/google/chrome/chrome`；Playwright 全局包 `/opt/dsh-e2e/node_modules`（`@playwright/test` 1.64）。WSL 浏览器约束见 `wsl-browser` skill（先用 `skill` 加载；`.browser-tmp/` 放工作区，`--no-sandbox --disable-dev-shm-usage`，HOME 指向可写目录）。`web/` 用 npm 安装依赖（vite、react、react-dom、typescript、@vitejs/plugin-react；避免重型 UI 库）。
- 契约补充（T01 落 spec，按 notes 实现）：`User.is_admin`、`FileDetail.access_status`。不要依赖尚未存在的字段以外的接口。

## 交付物

1. `web/` React + TypeScript + Vite SPA：
   - 认证：登录、首次/重置后强制改密、PKCE S256 授权码流程、access token 仅内存、refresh 走 HttpOnly cookie、启动/401 自动 refresh、登出、密码策略错误提示；`sessionStorage` 仅存 PKCE verifier/state；不把 token 写入 localStorage/sessionStorage/URL/console。
   - 路由/页面（history 路由；中心 SPA fallback 会服务 `/oauth/callback` 等）：
     - `/login`、`/change-password`、`/oauth/callback`；
     - `/discover`：自由文本 + 模式（hybrid/keyword/semantic）+ 过滤（connector/tag/classification/project_name/path/updated_from/to/access_status）+ 分页；项目卡片字段完整（连接器、项目名/摘要、标签、最高密级、owner、更新时间、离线标记、命中文件与摘要片段、访问状态汇总）；操作：查看详情、申请访问、下载（按 access_status）、跳转管理；
     - `/manage`：连接器 → 项目 → 文件树（折叠/展开）、详情、编辑摘要/标签/discoverability（按权限显示；服务端仍裁决）、授权/申请/撤销入口、无删除入口；
     - `/todos`：owner 的待审批队列（项目/文件摘要、申请人、用途、期限、批准/拒绝）；我发起的待审批申请；
     - `/grants`：授权列表/过滤、主动授权（owner/manager；可批量选择同密级文件/项目、个人/组、view/fetch_raw/manage_grants、用途、期限）、撤销、状态展示；
     - `/pats`：列表、创建（明文只显示一次并提示保存）、撤销、期限；
     - `/connectors`：普通用户自己的/管理员全部；创建（凭据只显示一次）、重置（只显示一次）、撤销；在线/离线、fetch_url、版本、磁盘、last_seen；
     - `/users`（admin）：列表、创建（初始密码只显示一次）、启用/停用、重置密码（只显示一次）、改显示名；
     - `/groups`：列表、创建（admin）、改 owner/名称（admin）、成员查看/加/删（admin 或组 owner）；
     - `/audit`：过滤（action/actor/resource/decision/from/to）分页表格，展示全部约定字段；范围由服务端控制；
     - 角色与权限：导航/按钮按 `is_admin`、owner、grant 信息适度展示，但前端只做体验；错误/空/未登录/无权限/离线/取数失败状态清晰。
   - 下载：按 notes 第 6 节：`fetch-ticket` → 浏览器直连连接器 POST（Authorization Bearer ticket）→ SHA-256 校验（WebCrypto）→ 保存；失败展示 problem 信息；不代理原文。
   - `npm run build` 产出 `web/dist`；`npm run typecheck`（`tsc --noEmit`）通过；`web/README.md` 或 `docs/web.md` 写构建/开发说明。
2. `tests/web/` Playwright（Chrome 自动化；参考 `wsl-browser`）：
   - `tests/web/run.sh`：读取 `tmp/e2e/e2e-state.json`（后端 E2E 产物，字段见 notes 第 7 节：`base_url`、`ca_cert`、`admin`、`users`、`groups`、`connectors`、`projects`、`connector_config`、`storage_dir`）；如连接器未在线，用 `node src/connector/dist/server.js --config "$connector_config"` 启动并等在线；调用全局 playwright（`NODE_PATH=/opt/dsh-e2e/node_modules`，`HOME` 指向 `.browser-tmp/home`，`--no-sandbox --disable-dev-shm-usage`，`ignoreHTTPSErrors: true`）；产物放 `.browser-tmp/out`；退出码反映结果。
   - 规格（CJS 或 ESM 均可，需可运行；建议 `tests/web/e2e/*.spec.js` + `playwright.config.cjs`）覆盖：
     - 首次登录强制改密、密码策略错误、PKCE 登录、刷新（刷新页面仍保持登录）、登出；管理员重置密码后强制改密；停用用户立即失效（已登录页面后续 API 被拒/刷新回登录）。
     - PAT 创建（只显示一次）、列表不显示明文、撤销。
     - 用户/组/连接器管理：admin 创建用户/组/加成员；普通用户看不到管理入口且直接 API 403；连接器创建/重置/撤销后在界面正确显示状态；普通用户只看到自己的连接器。
     - 发现：关键词、语义（真实 embedding）、过滤组合、分页、hidden 不出现、无结果空态、离线标记。
     - 申请-审批-下载：bob 在发现/详情申请 L2；alice 在待办批准；bob 下载成功并校验（文件字节与已知 hash 或至少文件保存且 SHA-256 与 ticket file_hash 一致；可在页面显示校验结果或通过下载事件断言）；撤销后下载失败/不可用；越权直接访问 API 被拒绝。
     - 管理树/详情/编辑权限边界（owner 可改 discoverability；manager 只能改摘要/标签；无删除入口）。
     - 审计页：普通用户仅自己的记录、owner/admin 范围正确；不显示敏感信息。
     - 错误/空状态：未登录跳转、无权限提示、连接器离线下载失败。
   - 可补充 API 级 setup（用 Node fetch + CA）创建测试专用数据（唯一前缀），使测试可重复；但核心流程走浏览器。
   - 结果记录（通过/失败数、截图/报告路径）供验收记录引用。
3. `docs/web.md`：页面清单、认证流、下载流与 CA/CORS 要求、构建与运行、Playwright 运行方式、Chrome 自动化 / Edge 人工说明、已知限制（移动端不支持）。
4. Comments：分支/提交、构建/测试结果（栈就绪后需实际跑并附结果；若暂时无法跑全量，说明阻塞点与已跑部分）、与契约的偏差、遗留。

## 验收

- `cd web && npm run typecheck && npm run build` 成功，产物可由中心静态服务。
- 关键流程 Playwright 通过（栈就绪后必须实际运行；Chrome 自动化；截图/报告留 `.browser-tmp/out`），无控制台错误/敏感 token 泄漏（检查 localStorage/sessionStorage/URL/console）。
- 不修改后端实现；如发现后端缺陷/契约缺口，记录 Comments 并通知 lead（由对应 ticket 修复）。

## 完成后

- 更新 ticket `Status: done`；若测试待栈就绪，保持 `in-progress` 并通知 lead，待环境可用后补齐结果再 done。

## Comments

### 2026-12-15 · T08 implementer（impl-web）

- **分支/提交**：分支 `t08-web`（worktree `.worktrees/08-web`，已 rebase 到含 T01/T02/T03/T04 的 `integration/mvp-v1`，当前 HEAD 基于 `75e90ac`）；实现提交 `6ab35ad`（`feat(web): 实现管理与发现 SPA、下载校验与 Playwright 规格`）、`3deec9c`（`fix(web): 改密仅使用登录会话 cookie，保留当前 session 以便改密后重新 PKCE`）、ticket 报告提交 `a82ebdc` 及本更新提交。
- **状态**：`in-progress` —— Web 代码、构建、单元测试、Playwright 规格与 `run.sh` 已就绪；真实栈 Web E2E 尚未运行（`tmp/e2e/e2e-state.json` 尚不存在，T05/T06/T09 仍在并行实现），按 ticket 要求保持 `in-progress`，待栈就绪后实际运行并补齐结果再改 `done`。
- **写入范围**：`web/`（含 `web/.gitignore`、`web/README.md`）、`tests/web/`、`docs/web.md`、本 ticket。未改后端/连接器/embedding/spec/平台脚本。

#### 已完成与可独立验证的结果

- `cd web && npm run typecheck`：通过（`tsc --noEmit`，strict，含 tests）。
- 联调预检（对照已合入的 T03/T04 实现）：确认登录/改密/`auth/me`/OAuth token/Origin 校验、Cookie 属性、`is_admin`、连接器在线/撤销、审计范围与 `project.update`/`file.update` 动作、连接器本机接入请求与 `Content-Disposition` 文件名等与 Web 实现一致；发现并修复**主动改密**路径：`POST /auth/password` 若带 Bearer，T04 无法识别当前 session 会撤销全部 session，导致改密后重新 PKCE 失败——现改为仅用会话 cookie（`auth: false`），并加单测断言“即使内存有 token 也不附带 Bearer”。
- `cd web && npm run test`：**65 项全部通过**（node:test + tsx）。覆盖：PKCE S256（RFC 7636 已知向量、verifier/state 长度与字符集、授权 URL、sessionStorage 只存/即删 verifier+state）、TokenStore（仅内存）、API 客户端（登录/PKCE 换 token/附带 Bearer+credentials/查询数组/204/错误解析、到期主动 refresh、401 单飞 refresh 重试、refresh 失败/停用/需改密处理、网络错误、logout 清理、不写 URL/存储）、下载流程（ticket→直连连接器 POST+Authorization Bearer ticket+credentials omit→SHA-256 校验→保存；hash 不一致不保存；ticket 错误/连接器 problem/离线/不可达/5xx/保存失败；Content-Disposition 文件名与路径清理；连接器 URL 只带 file_id）、表单校验（密码策略、改密、用户/组/PAT/用途/期限、标签、datetime-local→UTC）、格式化与状态映射、权限逻辑（编辑/撤销/审批/授权预校验/批量同密级/fetch_raw 仅 L2）。
- `cd web && npm run build`：成功，产出 `web/dist`（`index.html` + `assets/index-*.js|css` + `favicon.svg`；JS ≈334 kB / gzip ≈97 kB，CSS ≈33 kB / gzip ≈7 kB）；`npm run check`（typecheck+test+build）全绿。
- `tests/web` 静态检查：所有 `.cjs` 通过 `node --check`；`bash -n tests/web/run.sh` 通过；`run.sh` 在 `tmp/e2e/e2e-state.json` 缺失时实测输出「等待平台栈就绪」并以退出码 **2** 结束（不会伪造通过）。
- 本地 UI 冒烟（**非验收**，仅开发期替代）：在真实栈就绪前，用 `.browser-tmp/mock/` 的临时假中心 + 真实系统 Chrome/Playwright 跑通 73 项界面断言（未登录跳转、首次登录强制改密、弱密码/不一致、PKCE 登录、刷新保持、登出、关键词/语义标识/过滤/空态/详情弹窗/分页控件、管理树折叠/详情/编辑摘要/无删除、Bob 申请→Alice 待办批准→浏览器下载事件+字节/SHA-256 校验→撤销→失去下载资格、PAT 创建一次/撤销、连接器创建/重置/撤销、用户创建/停用/重置、组创建/加/删成员、审计范围/过滤、普通用户 `/users` 无权限、无控制台错误、无 token 泄漏）。截图为 `.browser-tmp/out/smoke-*.png`（未提交、不纳入验收证据）；该假中心不替代真实栈。

#### Web E2E（待运行）

- 规格：`tests/web/e2e/01-auth.spec.cjs`、`02-pat-connectors.spec.cjs`、`03-discover.spec.cjs`、`04-manage.spec.cjs`、`05-grant-download.spec.cjs`、`06-users-groups-audit.spec.cjs`；覆盖 ticket 清单（登录/强制改密/密码策略/PKCE/刷新/登出/重置后强制改密/停用立即失效、PAT、用户/组/连接器管理、发现关键词/真实 embedding 语义/混合/过滤组合/分页/hidden/空态/离线、管理树/详情/编辑权限边界/无删除、申请-审批-下载+字节与 SHA-256 校验/撤销/拒绝/撤回/离线取数失败、审计范围/字段/q 不落审计/无敏感信息、错误/无权限/中心不可用与离线启动恢复、越权直接 API 403/404）。
- 运行方式：`bash tests/web/run.sh`（可在栈就绪后**真实运行**；`E2E_STATE` 可指定 state；`-g` 过滤；参数透传 Playwright）。`run.sh` 会：读 state→校验中心与 `web/dist` 一致→必要时按 state 的 `connector_config` 启动状态连接器并等在线→运行 Playwright→输出 passed/failed 摘要与报告路径→返回退出码（2=缺 state/环境，3/4=连接器，5=中心静态资源与当前 `web/dist` 不一致）。产物：`.browser-tmp/out/{web-e2e-report.json,web-e2e-html/,web-e2e-summary.txt,screenshots/,playwright-artifacts/,downloads/}`。
- 测试数据：`global-setup` 每个 run 用唯一 `runId`，以 alice 创建测试专用连接器并在随机空闲端口启动**第二个真实连接器进程**，用 alice 的 setup PAT 通过连接器本机接入创建 6 个测试项目（`WebE2E-<runId>-*`：L2 回款周报 / 离线文档 / L2 回款指标 / L1 管理权限 / L1 隐藏验证 / L1 分页验证），管理员创建 2 个测试用户（首次强制改密、停用）；`global-teardown` 停测试连接器并撤销 setup PAT；不修改 state 中既有项目/连接器/用户。
- **等待项**：T05/T06 合入 integration、T09 栈与 `tmp/e2e/e2e-state.json` 就绪、中心用当前 `web/dist` 重新构建并重启（`scripts/e2e.sh`/`dev-up.sh --build`）。栈就绪后由 lead 恢复我继续跑 Web E2E、修复联调问题并把通过/失败数、截图/报告路径与结论补到这里，再改 `Status: done`。
- 已与 T09 对齐：根 `.gitignore` 已加 `.browser-tmp/`；`scripts/e2e.sh` 默认 `--build` 用当前 `web/` 构建 center 镜像，默认设 `WEB_E2E_SKIP_DIST_CHECK=1`（避免本地旧 `web/dist` 误报；`--no-build` 时保留 dist 校验并提示重建）；T09 日志扫描已包含 `.browser-tmp/out/*.log`；state 按约定字段（含 `connectors.alice/bob`、`projects.weekly/research`、`files`、`connector_config`、`storage_dir`；密码为结束时当前有效密码、无强制改密；`connector.json` 的 `allowed_origins` 含 `https://localhost:8443` 及 `base_url` origin）。

#### 与契约的偏差 / 契约缺口（不擅自扩接口，已同步 lead）

实现严格按 `spec/` + notes 第 2 节补充字段（`User.is_admin`、`FileDetail.access_status`、审计动作 `project.update`/`file.update`）。发现以下**契约缺口**（不阻塞主流程，前端已做降级/说明，详见 `docs/web.md` 8.2）：

1. **`Grant` 响应缺创建者、项目 ID、申请期限**：`/grants/list` 仅返回资源 ID（无 project_id/path/名称）、`subject.id` 只有用户/组 ID、无 `created_by`、无 requested days。导致：(a) 非管理员 owner 无法调用 `/users/list`，待办/授权中用户主体只能显示「用户 `<uuid>`」（组主体可用 `groups/list` 显示组名）；(b) “我发起的待审批”无法覆盖组受益人/管理者发起的记录，仅能按 subject=自己/资源归属/有效 manage_grants 归类并展示其余相关 pending；(c) 审批队列只能展示待审批截止/授权到期时间，无法展示申请的有效期天数（`expires_in_days` 未回显）。前端已做资源解析优化（仅按授权引用与本人项目取详情，必要再按可见项目补取；无授权不取详情）以减少 `project.view` 审计噪声。
2. **`Connector` 响应无凭据状态**：撤销后仅能由 `online=false` 推断；页面本次会话内以本地标记显示「凭据已撤销」，刷新后仅显示离线；重置/撤销入口保留（可重新重置）。
3. **`/users/list`、`/groups/members/list` 仅管理员/组 owner**：非管理员 owner 主动授权给个人、组 owner 添加成员时需填写用户 UUID（组授权可通过 `groups/list` 选择）；功能可用但体验受限。已通过“管理员走下拉、非管理员输入 UUID”兼容。
4. **`access_status`/`is_admin` 缺失降级**：Web 以可选字段读取；`is_admin` 缺失仅对预置 `admin` 用户名降级；`access_status` 缺失按 owner/L1 推断（不会把未授权 L2 误判为可下载）。T01 已合入补充字段，后端按 notes 返回即可。
5. 后端缺陷：截至提交尚无真实栈联调，**未发现/未确认后端缺陷**；栈就绪跑 Web E2E 后如发现缺陷将记录于此并通知 lead 由对应 ticket 修复。

#### 遗留

- 真实栈 Web E2E 运行与结果补齐（主要等待项，见上）。
- Edge 人工验收 + 真实 CA 信任环境的 HTTPS 下载验收（按 `docs/web.md` 第 7 节人工执行，记录进验收记录）。
- 移动端不支持（非 MVP 范围）；授权列表无分页、管理树单页 200 项目上限、文件整块读入校验等限制已写入 `docs/web.md` 第 8 节。
- 本地 UI 冒烟用临时假中心位于 `.browser-tmp/`（未提交）；`tests/web` 不依赖它。

### 2026-12-15 · 真实栈 Web E2E 验收结果与完成报告（impl-web）

- **状态**：`done`（真实栈 Web E2E 已实际运行并全绿；T09 最终全量 `scripts/e2e.sh` 会再跑一次 Web 作为验收证据）。
- **分支/提交**：`t08-web` 已 fast-forward 到含 T01–T06 的 `integration/mvp-v1`（`8f55003`）；真实栈修复提交 **`a3d2aa9`**（`fix(web-e2e): 修正用户组/用户名断言并支持 worktree 的 state 与连接器自动回退`）；此前实现/修复提交 `6ab35ad`、`3deec9c`、`a82ebdc`、`2242aa3` 已被合入集成分支（merge `1357e05`）。工作树干净；未提交 `node_modules`/`dist`/`.browser-tmp`/`tmp`。
- **运行命令与环境**：
  - `E2E_STATE=/home/lightning/work/feedstock/.worktrees/09-platform/tmp/e2e/e2e-state.json bash tests/web/run.sh`
  - T09 全栈 running（center/db/embedding healthy；`https://localhost:8443`；`CLOCK_OFFSET=0s`）；state 由 T09 后端 E2E（59/59 全绿）产出；9443 空闲，`run.sh` 按 state 的 `connector_config` 自动启动状态连接器并等在线（结束后停掉自己启动的）；`global-setup` 用唯一 `runId` 新建测试连接器（随机空闲端口）+ 6 个测试项目 + 2 个测试用户；`global-teardown` 停测试连接器并撤销 setup PAT。
  - 为运行 T08 worktree，先执行 `cd src/connector && npm ci && npm run build`；同时给 `run.sh`/`global-setup` 增加 `.worktrees/*` 自动回退（state 与 `server.js`），**不设 `E2E_STATE` 的第二次全量运行同样 15/15 通过**（自动回退命中 `.worktrees/09-platform/tmp/e2e/e2e-state.json`）。
- **结果（修复后，两次全量实跑）**：
  - `15 passed / 0 failed / 0 skipped / 0 flaky`；耗时 76.4s / 76.8s；退出码 0；`web-e2e-report.json`：`stats = {expected: 15, skipped: 0, unexpected: 0, flaky: 0}`。
  - 通过用例：01 认证 2 条（未登录跳转/强制改密/密码策略/PKCE S256/刷新/登出/无 token 泄漏；管理员重置后强制改密/停用立即失效/重新启用/admin 保护）；02 PAT 与连接器 2 条；03 发现 3 条（关键词/过滤/分页/空态/详情；真实 embedding 语义与混合；hidden 与 404）；04 管理 2 条（树/详情/编辑/无删除；manage_grants 委托权限边界）；05 申请-审批-下载/拒绝/撤回/离线失败 3 条；06 用户组/审计/错误离线 3 条。
  - **首轮失败与修复**：T09 首次运行结果为 12 passed / 1 failed / 2 skipped。唯一失败为 `06-users-groups-audit` 的 `waitToast(charliePage, '已移出')` 与 UI 文案 `已将 ${display_name} 移出「${group.name}」` 不连续匹配（后端 `group.member_remove` 实际成功并写审计 `recorded/ok`；串行模式下后续审计、错误/离线 2 条被跳过）。修复（提交 `a3d2aa9`）：断言改为 `'移出'`；另一处硬编码当前用户显示名 `'Bob 分析'` 改为读取 state 的 `bob.display_name`（实际为“普通用户 Bob”）。**未改 `web/src`，无需重建 center 镜像**；修复后原被跳过的 2 条（审计范围/字段/无敏感信息；错误/无权限/中心不可用/离线恢复）全部恢复并通过。
- **证据路径**（`.browser-tmp/` 不提交）：
  - 本次运行（T08 worktree）：`.worktrees/08-web/.browser-tmp/out/web-e2e-report.json`、`web-e2e-html/index.html`、`web-e2e-summary.txt`（`passed=15 failed=0 skipped=0 flaky=0 duration_ms=76791`）、`screenshots/`（57 张：`auth-*`、`connector-*`、`discover-*`、`manage-*`、`grant-*`、`offline-*`、`pat-*`、`users-*`、`audit-*`、`errors-*`）、`downloads/`（下载字节校验夹具）、`playwright-artifacts/`（最终全绿为空，无失败 trace）。
  - T09 首轮失败 trace/截图：`.worktrees/09-platform/.browser-tmp/out/playwright-artifacts/06-users-groups-audit-*/`（仅作失败过程记录）。
  - **T09 最终全量 `scripts/e2e.sh`**（重置 DB → 后端 E2E → 连接器打包 → Web E2E → 日志扫描）会在 T09 worktree 再跑一次 Web 并产出最终证据（`.worktrees/09-platform/.browser-tmp/out/`、`tmp/e2e-run/web.log`），供 `docs/acceptance-record.md` 引用。
- **后端缺陷**：Web E2E 未发现后端缺陷（后端 E2E 59/59 全绿；Web 侧 15/15 全绿）。此前联调预检发现的 T04 主动改密会话语义已在 Web 侧按契约修正（`3deec9c`，改密仅用会话 cookie）。契约缺口（`Grant` 缺 creator/project_id/requested days、`Connector` 无凭据状态、`/users/list` 仅管理员等）按 lead 决定作已知限制处理，不扩接口；前端降级/说明见 `docs/web.md` 8.2。
- **遗留**：① T09 最终全量 `scripts/e2e.sh` 与 `docs/acceptance-record.md` 汇总；② Edge 人工验收 + 真实 CA 信任环境的 HTTPS 下载验收（按 `docs/web.md` 第 7 节人工执行）；③ 移动端不支持（非 MVP）；④ 上述契约缺口是否在后续版本扩展接口由 lead/产品决定。
