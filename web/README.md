# feedstock Web（管理与发现界面）

React 18 + TypeScript + Vite 单页应用；构建产物 `dist/` 在中心镜像构建期嵌入 `feedstock-center` 二进制并由中心同源提供（运行镜像不含 `web/dist`、Node 或源码；`WEB_DIST_DIR` 仅作开发/测试的磁盘覆盖）。完整说明（页面清单、认证流、下载/CORS/CA、Playwright 运行方式、Chrome/Edge、限制与契约缺口）见 [docs/web.md](../docs/web.md)。

## 快速命令

首次在仓库根执行 `bash scripts/setup-env.sh`；以下直接命令通过 `scripts/run.sh` 使用项目 Node：

```bash
cd web
bash ../scripts/run.sh npm install      # 首次安装依赖
bash ../scripts/run.sh npm run typecheck # tsc --noEmit
bash ../scripts/run.sh npm run test      # 单元测试（PKCE / 令牌与 API 客户端 / 下载校验 / 表单与权限逻辑）
bash ../scripts/run.sh npm run build     # 产出 dist/（镜像构建期复制到 src/webdist/dist 并嵌入二进制）
bash ../scripts/run.sh npm run check     # typecheck + test + build
```

## 关键约束

- access token 只在内存；refresh token 只在 HttpOnly Cookie；`sessionStorage` 仅暂存 PKCE verifier/state；不使用 `localStorage`。
- 下载：中心签发一次性 ticket → 浏览器直连连接器（`Authorization: Bearer <ticket>`）→ WebCrypto SHA-256 校验 → 保存；中心与 Web 不代理原文。
- 不展示凭据明文（创建/重置时只显示一次）；仅项目所有者/管理员可删除项目在中心的目录与检索索引（不删除连接器原始数据），不提供文件/用户/组/连接器及连接器原始数据删除入口；所有权限由中心服务端裁决。
- 不引入重型 UI 组件库；样式统一在 `src/styles.css`，导航图标使用轻量 `lucide-react`。

## 代码结构

```
src/
  App.tsx              路由守卫与页面装配
  auth/AuthProvider.tsx 登录/强制改密/PKCE 回调/刷新/登出/会话恢复状态机
  router/router.tsx    history 路由（Link / useRouter）
  lib/
    api.ts             中心 API 客户端（内存 token、自动 refresh、401 重试、problem 解析）
    pkce.ts            PKCE S256、授权 URL、sessionStorage verifier/state
    download.ts        ticket → 直连连接器 → SHA-256 校验 → 保存
    problem.ts         错误码 → 中文提示
    permissions.ts     前端权限提示（编辑/撤销/审批/授权预校验）
    resourceIndex.ts   授权资源 ID → 项目/文件/owner 解析
    validation.ts / format.ts / tree.ts
  components/          Layout、Toast、DownloadProvider、弹窗、GrantCard、GrantDialogs、EditModals、ProjectDetailModal 等
  pages/               Login/ChangePassword/OAuthCallback/Discover/Manage/Todos/Grants/Pats/Connectors/Users/Groups/Audit
test/                  单元测试（tsx --test）
```

Web 端到端测试（真实中心/连接器 + Playwright）：`tests/web/run.sh`（见 [docs/web.md](../docs/web.md) 第 6 节）。
