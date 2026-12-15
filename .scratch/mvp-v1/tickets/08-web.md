# T08 Web 管理与发现界面

> Status: ready-for-agent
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
