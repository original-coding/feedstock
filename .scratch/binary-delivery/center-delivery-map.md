# 中心交付改造清单：Web 嵌入二进制、最小运行镜像、仅离线镜像安装

> 状态：梳理完成，待实施（本文件只做设计与清单，不含代码改动）
> 分支：`engineering/binary-delivery`（worktree `.worktrees/engineering-binary-delivery`）
> 任务：`task-4`；关联设计：[spec.md](spec.md) 第 2 节第 7–8 条、M3
> 日期：2026-12-30

## 0. 结论摘要

目标交付模型：

1. **Web 只随中心二进制交付**：`web` 仍由 Vite 构建到 `web/dist`，在镜像构建期复制进 Go 模块并 `go:embed` 进 `feedstock-center`；运行镜像不再包含 `web/dist` 目录，也不再包含 Node。
2. **运行镜像最小化**：构建阶段保留 Node（仅用于 Web 构建）与 Go 工具链；运行阶段改为 `debian:bookworm-slim`（提供 `/bin/sh`、coreutils、`useradd`，显式安装 `ca-certificates`），非 root uid/gid 10001，直接以 `feedstock-center` 为 entrypoint。
3. **正式安装只有离线镜像包**：`scripts/package-center-offline.sh` 仍是唯一交付包构建入口，但改为直接从已提交 git 快照构建镜像，不再调用/产生源码包；`scripts/package-center.sh` 删除；`install-center.sh` 只在离线镜像包内运行，删除源码快照与源码构建分支。
4. **源码构建仅保留在开发/CI**：`docker/center.Dockerfile` + `docker compose build`（`dev-up.sh`、`e2e.sh`、手工构建）和 `package-center-offline.sh`（CI 打包）是源码构建入口；安装器不再承担构建职责。
5. **保持现有中心功能与运维行为**：API、DB 迁移、认证/OAuth、CA/证书签发、健康检查、`center.sh` 命令面、数据目录/证书布局、部署 CA 系统信任分支、离线包“无网络安装/升级”语义均不改。

建议默认决策（可由 lead 调整）：

| 决策 | 建议 | 备注 |
| --- | --- | --- |
| Web 嵌入方式 | `src/webdist` Go 包 + `embedweb` build tag；`Dockerfile` 先建 Web 再把 `web/dist` 复制到 `src/webdist/dist` 后 `go build -tags embedweb` | 不把 Go 文件放进 `web/`，避免 `go list ./...` 扫描 `web/node_modules`；默认 `go build ./...` 不要求 `web/dist` 存在 |
| 磁盘目录与内嵌资源优先级 | 配置的 `WEB_DIST_DIR` 目录存在时用磁盘，否则用内嵌资源；都没有则 404 problem | 保持开发/测试用 `WEB_DIST_DIR` 兼容；生产镜像无 `/app/web/dist`，自然走内嵌 |
| 运行镜像基础 | `debian:bookworm-slim` + `ca-certificates` | 本机已有镜像；保留 `sh`/`stat`/`ls`/`cat`，不破坏安装器容器内自检与 `read-password`；比 Alpine 行为风险低 |
| entrypoint | 直接用 `/usr/local/bin/feedstock-center` + `CMD ["serve"]`，删除 `docker/center-entrypoint.sh` | `serve` 内部已依次迁移与 bootstrap；删除重复 migrate。若要求严格保持“先 migrate 再校验 serve 配置/日志”则保留入口脚本 |
| 只读根文件系统 | 建议在 `docker/compose.yaml` 为 `center` 加 `read_only: true`；必要时 `tmpfs: [/tmp]` | 中心只写 `/data`；加前须验证迁移/bootstrap、`center.sh`/安装器 `exec` 检查。可先作为独立小步落地 |
| `--no-build` | 从 `install-center.sh` 与生成的 `center.sh up` 移除 | 离线包始终加载包内镜像；保留只会让帮助/测试继续携带源码构建语义。若担心已有自动化，可退让为接受但无实际作用（不推荐） |
| 测试验证 | `e2e-installers.sh` / `run_deploy_verification.py` 改为消费离线包；`run_offline_package_verification.py` 继续覆盖离线包，并增加运行时断言 | 不删除中心安装器实栈覆盖，只替换输入产物与去掉 `--no-build` |

---

## 1. 现状基线（改造针对的代码事实）

| 领域 | 现状 | 位置 |
| --- | --- | --- |
| 运行镜像 | 多阶段：`web-build`/`go-build`/`runtime` 全部基于 `NODE_IMAGE=node:20-slim`；runtime 复制 `/app/web/dist`，保留 `/bin/sh` 与 Node | `docker/center.Dockerfile:1-80` |
| Web 静态服务 | 仅从 `cfg.WebDistDir`（默认 `web/dist`）读磁盘；目录不存在返回 404 problem；真实文件优先，否则 SPA fallback `index.html` | `src/surfaces/http/server.go:352-418`；`src/core/app/config.go:80,158` |
| 启动入口 | `docker/center-entrypoint.sh` 先 `feedstock-center migrate` 再 `exec feedstock-center serve`；`serve` 内部也会迁移与 bootstrap | `docker/center-entrypoint.sh:1-20`；`src/cmd/center/main.go:160-185` |
| 镜像健康检查 | Compose 直接调用镜像内二进制 `feedstock-center health --url https://127.0.0.1:8443/api/v1/health --ca /certs/ca.crt` | `docker/compose.yaml:139-144` |
| 源码包 | `scripts/package-center.sh` 从 `git archive` 生成含 `src/`、`web/`、`go.mod`、`install-center.sh` 的 `feedstock-center-<release>.tar.gz`，安装器可从源码包/仓库源码构建 | `scripts/package-center.sh:1-193` |
| 离线镜像包 | `scripts/package-center-offline.sh` 先调 `package-center.sh` 得到源码快照，再解压作为 Docker 构建上下文；最终包不含源码，只含安装文件 + `images/*.tar` + `images/manifest.env` | `scripts/package-center-offline.sh:90-102,133-196,198-231` |
| 安装器 | 同时支持“仓库 git / 源码发布包 / 离线镜像包”；`--no-build`、交互式“是否构建镜像”、`Dockerfile` 必需文件检查、`ensure_db_image` 源码拉库分支均存在 | `scripts/install-center.sh:19-24,449,521,547-622,1246-1248,1276-1283,1532-1577,2579-2642,2644-2683` |
| 安装产物 | `app/` 源码包模式下是完整源码快照；离线包模式仅 `docker/ scripts/ docs/`；`install.env` 记录 `IMAGE_SOURCE`（build/package/existing）；生成 `center.sh up [--no-build]` | `scripts/install-center.sh:1532-1577,1887,2100-2139,2181-2226` |
| 引用面 | `package-center.sh` 被 `package-center-offline.sh`、`e2e-installers.sh`、`run_deploy_verification.py`、`docs/center-install.md`、`docs/deployment.md`、`docs/acceptance-record.md`、`docs/design/systems/platform.md`、`tests/deploy/README.md` 引用 | 见第 6、9 节 |

当前机器事实（供选型参考）：`feedstock-center:local` 约 234 MB，二进制约 12.1 MB、Web 产物约 387 KB；本机已有 `debian:bookworm-slim`、`alpine:3.20/3.23`、`node:20-slim`。验证结果：`debian:bookworm-slim` 自带 `sh`/`stat`/`ls`/`cat`/`useradd`/`groupadd`，但默认 CA 证书数量为 0；`alpine:3.20` 自带 CA 证书，但无 `useradd`/`groupadd`。

---

## 2. 目标交付模型

```text
开发/CI（源码构建，仅此两处）
  A. dev/CI 镜像构建：dev-up.sh / e2e.sh / docker compose build
     docker/center.Dockerfile:
       web-build(node:20-slim) ──> web/dist
       go-build(Node 或 Debian + Go) ──> 复制 web/dist 到 src/webdist/dist
                                       ──> go build -tags embedweb ──> feedstock-center（含 Web）
       runtime(debian:bookworm-slim + ca-certificates) ──> 非 root 最小运行镜像
  B. CI 交付打包：scripts/package-center-offline.sh
       git archive <commit> ──> 临时构建目录 ──> docker build center/embedding ──> docker save
       另从同一 commit 抽取 install-center.sh/gen-certs.sh/compose/文档/RELEASE-INFO
       ──> feedstock-center-<release>-linux-<arch>.tar.gz（不含源码、构建文件）

正式交付/目标机
  解压离线镜像包 -> bash install-center.sh [非交互参数]
    校验 RELEASE-INFO + images/manifest.env（离线镜像包）
    docker load（同架构已有则复用）并 retag 为 <project>-center/<embedding>:<release>
    docker compose up -d --no-build + 重建 center 容器
    migrate（由 serve 内部执行）/ bootstrap / health / CA 自检 / 密码文件权限自检
  运维：center.sh status|up|down|logs|info|ca|read-password
```

开发/测试兼容路径：本地 `WEB_DIST_DIR=web/dist go run ./src/cmd/center`（未带 `embedweb` tag 时走磁盘）；`go build ./...`/`go test ./...` 默认不要求 `web/dist` 存在。

---

## 3. Web 嵌入设计

### 3.1 约束

- `go:embed` 只能嵌入“包含 embed 指令的 Go 包目录及其子目录”，不能用 `..`；当前 Go module 根在仓库根，Web 产物在 `web/dist`。
- `go build ./...`、`go test ./...`、`go vet ./...` 在仓库常规 CI 中必须继续通过，不能要求先构建 Web。
- `web/` 是 npm 项目，安装依赖后存在 `web/node_modules`；若把 Go 包放在 `web/` 根，`go list ./...` 可能遍历 `web/node_modules`，风险高。
- 开发/E2E 仍需要 `WEB_DIST_DIR` 指向本地 `web/dist` 的能力；`tests/center/auth_test.go:1401` 的 SPA 测试通过临时目录验证磁盘静态服务，不能回归。

### 3.2 推荐方案：`src/webdist` 包 + `embedweb` build tag

新增：

- `src/webdist/embed_disabled.go`
  ```go
  //go:build !embedweb
  package webdist

  import "io/fs"

  // FS 在未启用 embedweb 时返回 nil，中心回退到 WEB_DIST_DIR/磁盘。
  func FS() fs.FS { return nil }
  ```
- `src/webdist/embed_enabled.go`
  ```go
  //go:build embedweb
  package webdist

  import (
      "embed"
      "io/fs"
  )

  //go:embed all:dist
  var assets embed.FS

  // FS 返回以 dist/ 为根的只读资源树，供 SPA 静态服务使用。
  func FS() fs.FS {
      sub, err := fs.Sub(assets, "dist")
      if err != nil {
          return nil
      }
      return sub
  }
  ```
- `src/webdist/dist/` 是构建产物目录，不提交；加入 `.gitignore` 与 `.dockerignore`（以及 `scripts/check-docs.py` 的 `SKIP_PREFIXES` 可选项）。
- 可选：`src/webdist/webdist_test.go` 验证未带 tag 时 `FS()==nil`；嵌入路径用 HTTP 层 `fstest.MapFS` 单测覆盖。

构建方式（Dockerfile 内，开发/CI 标准路径）：

```dockerfile
# 阶段 1 已产出 /build/web/dist
# 阶段 2：
COPY --from=web-build /build/web/dist /build/src/webdist/dist
RUN go build -tags embedweb -trimpath \
      -ldflags "-s -w -X main.appCommit=${APP_COMMIT}" \
      -o /out/feedstock-center ./src/cmd/center
```

`go build ./...`（不带 tag）编译 `embed_disabled.go`，不要求 `dist` 存在；带 tag 时必须先有 `src/webdist/dist`（由 Dockerfile 保证）。不要把 `src/webdist/dist` 提交到仓库。

本地嵌入二进制（可选，仅开发/CI 需要）：

```bash
cd web && bash ../scripts/run.sh npm run build
rm -rf ../src/webdist/dist && cp -a dist ../src/webdist/dist
cd .. && bash scripts/run.sh go build -tags embedweb -trimpath -o tmp/bin/feedstock-center ./src/cmd/center
```

是否新增 `scripts/build-center.sh` 封装上述三步：**不强制**；若 CI 需要非 Docker 的本地二进制再新增，Dockerfile 仍是唯一嵌入构建事实源。

### 3.3 SPA 静态服务改造（`src/surfaces/http/server.go`）

在保留现有磁盘逻辑与 SPA 行为的前提下增加内嵌分支：

1. 解析资源源：
   - `cfg.WebDistDir != ""` 且 `os.Stat(filepath.Abs(root))` 为目录 → **磁盘模式**（现有逻辑不变，含目录存在但无 `index.html` 时返回 404、不混用内嵌）。
   - 否则取 `webdist.FS()`；非 nil → **内嵌模式**。
   - 都没有 → `404 resource.not_found`（保持现有“WEB_DIST_DIR 不存在返回 404”的可测试行为；常规单测未带 tag，`FS()==nil`）。
2. 内嵌模式路径映射：
   - `clean := path.Clean("/" + r.URL.Path)`，`rel := strings.TrimPrefix(clean, "/")`；空或 `.` → `index.html`。
   - 用 `fs.Stat(assets, rel)` 检查常规文件；是常规文件则读出并作为静态响应（`mime.TypeByExtension`、html 的 `Cache-Control: no-cache`、`http.ServeContent` 与磁盘模式共同辅助函数）。
   - 若目标不是常规文件，则用 `fs.Stat(assets, "index.html")` 做 SPA fallback；缺失则 404 problem。
   - 对 `rel` 做 `fs.ValidPath`/根内校验；拒绝目录穿越（保留现有 `..%2f` 安全断言）。
   - 与磁盘模式一致：`GET`/`HEAD` 可用；`/assets/missing.js` 仍按现有行为回退 `index.html`（不改成 404，避免行为回归）。
3. 日志与帮助：
   - `src/cmd/center/main.go:223-230` 启动日志增加 `web_assets`（`embedded` 或 `disk:<abs>`），`web_dist_dir` 可保留；不打印秘密。
   - `src/core/app/config.go:76`、`src/cmd/center/main.go:65-76` 注释/usage 说明 `WEB_DIST_DIR` 仅作为开发/测试覆盖；`DefaultWebDistDir` 可保持 `"web/dist"`（磁盘存在才优先，容器内 `/app/web/dist` 不存在自然走内嵌）。
   - 若采用“显式 `WEB_DIST_DIR` 指向不存在目录必须 404 而不回退内嵌”的更严格语义，可在 `Config` 增加显式标记或把默认值改为空；建议默认用上面的“目录存在→内嵌→404”，并在文档写明。
4. 测试：
   - 保留 `tests/center/auth_test.go` 的磁盘 SPA/穿越测试。
   - 增加内嵌分支单测（`fstest.MapFS` 或抽出的 `serveFS` 辅助函数）：`/`、`/assets/app.js`、SPA fallback、缺失资源/穿越、html `Cache-Control`、`HEAD`。
   - 增加一次真实嵌入构建验证（Docker 构建或 CI 命令），确认 `integration` 镜像无 `/app/web/dist` 时仍返回首页与资源。

### 3.4 `WEB_DIST_DIR` 兼容矩阵

| 场景 | `WEB_DIST_DIR` | 磁盘 `web/dist` | 二进制带 `embedweb` | 结果 |
| --- | --- | --- | --- | --- |
| 生产离线镜像 | 未设置（compose 不再注入） | 容器内不存在 | 是 | 内嵌资源 |
| 本地开发（`go run`/本地 build） | 未设置 | `web/dist` 存在 | 否 | 磁盘资源（兼容现状） |
| 本地开发显式指定 | `WEB_DIST_DIR=/abs/dist` | 存在 | 否/是 | 该磁盘目录优先 |
| Go 单测 harness | `cfg.WebDistDir=t.TempDir()/dist`（常不存在） | 不存在 | 否（默认 go test） | 404，不误服务内嵌 |
| Go 单测 SPA | `cfg.WebDistDir=临时 dist` | 存在 | 否 | 磁盘资源 |
| Web E2E（默认 `dev-up` 构建镜像） | 未设置 | 宿主可能有/无 `web/dist` | 是 | 内嵌（来自当前构建镜像） |

- 从 `docker/compose.yaml:90` 删除 `WEB_DIST_DIR: /app/web/dist`（否则语义误导且依赖不存在的目录）。
- `docs/web.md`、`docs/deployment.md` 补充：生产镜像使用内嵌资源；`WEB_DIST_DIR` 为开发/测试覆盖；修改 Web 后需重建中心镜像（`scripts/dev-up.sh --build` 或 `docker compose build center`）。

### 3.5 Web E2E 与 dist 校验

- `tests/web/run.sh:136-148` 当前校验“中心返回的入口 JS 与本地 `web/dist` 一致”（本地 `web/dist/index.html` 存在时）。改嵌入后该检查仍有效，但本地 `web/dist` 可能缺失/过期：
  - `scripts/e2e.sh:326-330` 默认 `dev-up` 重建镜像（镜像内 Web 即当前源码），保留 `WEB_E2E_SKIP_DIST_CHECK=1`。
  - `--no-build` 路径下，若本地无 `web/dist` 会跳过检查；建议在 `tests/web/run.sh` 或 `e2e.sh` 的 `--no-build` 路径先 `npm run build` 再校验，或接受“无本地 dist 时仅验证服务可用”。
  - 增加运行时断言：默认 e2e/离线实栈确认中心容器无 `/app/web/dist` 目录，仍能返回首页与 JS 资源（证明走内嵌），且运行时无 Node。

---

## 4. 最小运行镜像方案

### 4.1 基础镜像与阶段划分

| 候选 | 体积/本机 | 优点 | 缺点/结论 |
| --- | --- | --- | --- |
| `debian:bookworm-slim` | 本机已有 | 有 `sh`、coreutils、`useradd/groupadd`；与当前 `node:20-slim`（Debian）行为最接近；安装器容器内 `sh -c 'stat -c %a ...'`、`ls -l`、`cat`、`test -r` 全部兼容 | 默认无 CA 证书，需 `apt-get install ca-certificates`（当前 Dockerfile 已有 apt 步骤）；**推荐** |
| `alpine:3.20` | 本机已有，~7 MB | 极小；自带 CA；busybox 提供 `sh`/`stat`/`ls`/`cat` | 无 `useradd/groupadd`（改用 `addgroup/adduser` 或数字用户）；busybox 与 GNU 工具差异需回归；不推荐作为首选 |
| `distroless/static` / `scratch` | — | 最小、无 shell | 安装器 `run_compose exec ... sh -c`、`center.sh read-password`（`cat`）、`/certs` 诊断 `ls` 全部失效，需重写运维实现；**不采用** |
| 保留 `node:20-slim` | 234 MB 现状 | 零改动 | 违反“运行镜像移除 Node”；不采用 |

构建阶段建议保持现状（`web-build` 用 `NODE_IMAGE=node:20-slim`；`go-build` 可与当前一样基于 node 镜像下载 Go，或新增 `GO_BUILD_IMAGE=debian:bookworm-slim` 以去掉构建期 Node）。交付要求只约束运行镜像；为降低构建变量改动，**最小改动方案**保持两个构建阶段不变，只改 runtime。若同步清理构建期 Node，需新增 `GO_BUILD_IMAGE` 并更新 `docker/compose.yaml`、`package-center-offline.sh`、`dev-up.sh`、`docs/deployment.md`。

### 4.2 `docker/center.Dockerfile` 目标形态

```dockerfile
ARG NODE_IMAGE=node:20-slim
ARG RUNTIME_IMAGE=debian:bookworm-slim

# web-build：保持 node:20-slim，npm ci/install + npm run build -> /build/web/dist

# go-build：保持 Go 下载；新增
COPY --from=web-build /build/web/dist /build/src/webdist/dist
RUN go build -tags embedweb -trimpath -ldflags "-s -w -X main.appCommit=${APP_COMMIT}" \
      -o /out/feedstock-center ./src/cmd/center

# runtime
FROM ${RUNTIME_IMAGE} AS runtime
ARG APP_UID=10001
ARG APP_GID=10001
RUN set -eux; \
    apt-get update; \
    apt-get install -y --no-install-recommends ca-certificates; \
    rm -rf /var/lib/apt/lists/*; \
    groupadd --system --gid "$APP_GID" feedstock; \
    useradd --system --uid "$APP_UID" --gid "$APP_GID" --home-dir /app --shell /usr/sbin/nologin feedstock; \
    mkdir -p /app /data /certs; \
    chown -R feedstock:feedstock /app /data
WORKDIR /app
COPY --from=go-build /out/feedstock-center /usr/local/bin/feedstock-center
RUN chmod 0755 /usr/local/bin/feedstock-center; chown -R feedstock:feedstock /app
USER 10001:10001
EXPOSE 8443
ENTRYPOINT ["/usr/local/bin/feedstock-center"]
CMD ["serve"]
```

要点：

- **不再** `COPY --from=web-build /build/web/dist /app/web/dist`；不再 `COPY center-entrypoint.sh`（若保留入口脚本见 4.3）。
- `ca-certificates` 必须有；若构建环境 apt 不可用，可改为 `COPY --from=go-build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt`（go-build 阶段现有 apt 会安装 CA），但推荐标准 apt 安装以保留完整 `/etc/ssl/certs` 布局。
- `/usr/local/bin/feedstock-center` 路径、`USER 10001:10001`、`/data`、`/certs`、`EXPOSE 8443` 是安装器、Compose healthcheck、离线验证与 `center.sh read-password` 的既有契约，必须保留。
- 镜像中不再有 `node`、`npm`、`node_modules`、`/app/web/dist`、源码、Dockerfile、测试与构建脚本。

### 4.3 入口脚本：直接用 binary 的评估

**事实**：`src/cmd/center/main.go` 的 `runServe` 在开始监听前已执行 `store.Migrate` 与 `auth.BootstrapAdmin`（`main.go:160-185`）；`docker/center-entrypoint.sh` 只是先再跑一次 `feedstock-center migrate`（随后 `serve` 再跑一次幂等迁移）。

**建议**：删除 `docker/center-entrypoint.sh`，`ENTRYPOINT ["/usr/local/bin/feedstock-center"]`、`CMD ["serve"]`。理由：

- `docker run image` → `serve`；`docker run image migrate` / `docker compose run --rm center migrate` / `docker exec ... health ...` 行为保持。
- 减少镜像文件与一次重复迁移；PID 1 直接是 Go 进程，SIGTERM 优雅退出逻辑不变。
- 安装器的 `serve --config-check` 与 `health` 均直接调用二进制，不依赖入口脚本。

**需要记录的行为差异**（需保留检查）：

- 当前入口脚本先 `migrate`（只校验 `DATABASE_URL`）再 `serve`（校验完整配置）。直连后顺序变为先校验 serve 配置，再迁移；若 `JWT_SECRET` 等 serve 配置非法而数据库可用，数据库不会被预先迁移。**迁移失败不会启动服务**这一不变量仍成立。
- 少了两行 `center-entrypoint: ...` 非 JSON stderr 日志；当前测试/日志扫描未断言它们（全仓检索仅 Dockerfile/docs 提及）。
- 若 lead 要求与现状逐字保持日志与顺序，可保留入口脚本（运行镜像仍有 `/bin/sh`，成本极低）；此时仍满足“运行镜像移除 Node”。但默认建议直连。

### 4.4 CA、非 root、健康检查、只读根文件系统

| 项 | 设计 | 验证点 |
| --- | --- | --- |
| CA 证书 | runtime 显式安装 `ca-certificates`，确保 `/etc/ssl/certs/ca-certificates.crt` 非空；中心 TLS 证书仍由 `/certs` 只读挂载、`CONNECTOR_CA_*` 仍只读挂载，与系统 CA 无关 | `test -s /etc/ssl/certs/ca-certificates.crt`；`feedstock-center health --url ... --ca /certs/ca.crt`；`GET /api/v1/ca` 指纹校验不变 |
| 非 root | 镜像内 `USER 10001:10001`；创建 `feedstock` 用户/组与 `/app /data /certs`；Compose 保持 `user: "10001:${HOST_GID:-1000}"`，`compose.host-data.yaml` 保持 `CENTER_APP_UID:HOST_GID` | 容器 `Id`/`Config.User` 为 10001；`/data` 属主与安装用户一致（root 安装时 10001）；私钥只读挂载且组 `HOST_GID` 可读 |
| 健康检查 | 保留 `docker/compose.yaml:139-144` 的 `feedstock-center health --url ... --ca /certs/ca.crt`；不新增 Dockerfile `HEALTHCHECK`（避免独立 `docker run` 无证书挂载时误报） | `docker compose ps` healthy；安装器等待健康检查与 `/api/v1/ca` 检查不变 |
| 容器内工具 | runtime 保留 `/bin/sh`、coreutils；安装器依赖 `run_compose exec -T center sh -c 'test -r ...'`、`ls -l`、`stat -c %a`、`cat`，`center.sh read-password` 依赖 `sh -c 'cat ...'` | 安装结束自检、`center.sh read-password`、CA 挂载检查全部通过；若换 Alpine 必须逐项验证 busybox 行为 |
| 只读根文件系统 | 中心源码写入点只有 `/data`（`auth.writePasswordFile` 在同目录 `os.CreateTemp` + rename）与 stdout 日志；TLS/CA 仅读；无 `/tmp` 写入需求。可在 compose `center` 增加 `read_only: true`（保守可加 `tmpfs: [/tmp]`）；同时可加 `cap_drop: [ALL]`、`security_opt: [no-new-privileges:true]` | 以只读根启动后跑迁移、首次管理员 bootstrap、`center.sh up/status/read-password`、安装器 `exec` 自检；确认 `/data`、`/certs` 挂载仍正常；若发现工具写根文件系统，先补 `tmpfs` 再决定是否默认启用 |
| 镜像内容 | 仅：最小 OS 用户态 + CA 证书 + `/usr/local/bin/feedstock-center`；无 Node、无 `web/dist`、无源码、无 Dockerfile | `docker run --rm --entrypoint sh <image> -c '! command -v node && test ! -e /app/web/dist && test ! -e /app/src'`；检查镜像层/大小下降 |

只读根文件系统与 `read_only` 若默认写入 `docker/compose.yaml`，会同时影响开发栈、离线安装、`demo` 部署与 E2E；建议把它作为独立可回退小步，先在 e2e/离线验证中跑通再合入。若时间紧，可不阻塞本交付，但必须评估有结论。

### 4.5 构建参数/脚本默认值变化

| 变量 | 现状 | 目标 | 涉及文件 |
| --- | --- | --- | --- |
| `RUNTIME_IMAGE` | `node:20-slim` | `debian:bookworm-slim` | `docker/center.Dockerfile`、`docker/compose.yaml:75`、`scripts/package-center-offline.sh:141`、`scripts/dev-up.sh:151`、`docs/deployment.md:75-79,281` |
| `NODE_IMAGE` | 构建阶段 + 运行阶段 | 仅 Web/Go 构建阶段（若 go-build 仍用 node） | 上述文件与 docs；`demo-up.sh` 仍用 `NODE_IMAGE` 构建连接器，不能删除变量 |
| `WEB_DIST_DIR` | compose 固定 `/app/web/dist` | 从 compose 移除；仅开发/测试覆盖，文档说明 | `docker/compose.yaml:90`、`docs/deployment.md`、`docs/web.md`、`src/core/app/config.go`、`src/cmd/center/main.go` |
| 新增 `GO_BUILD_IMAGE`（可选） | — | 若希望构建期也去 Node，`GO_BUILD_IMAGE=debian:bookworm-slim` | Dockerfile/脚本/文档；非必需 |

注意：`scripts/dev-up.sh` 的 `pick` 会优先复用已有 `tmp/compose.env` 的键。已有开发环境若保存了 `RUNTIME_IMAGE=node:20-slim`，仅改默认值会继续用 Node 运行镜像；需在 dev-up 强制覆盖 `RUNTIME_IMAGE` 默认值（允许 shell 显式覆盖）、或改用新变量名、或在文档明确删除/更新 `tmp/compose.env`。`package-center-offline.sh` 通过 shell 环境传参，无此历史值问题。

### 4.6 镜像验收断言（建议加入离线包/部署/E2E 测试）

- `docker inspect`：`Config.User` 为 `10001:10001`（或 Compose 覆盖的 `10001:<HOST_GID>`）、`Entrypoint` 为 `/usr/local/bin/feedstock-center`（若直连）、`Cmd` 为 `serve`；`ReadonlyRootfs` 若启用为 true。
- 容器内：`! command -v node`、`! command -v npm`、`test ! -e /app/web/dist`、`test ! -e /app/src`、`test -s /etc/ssl/certs/ca-certificates.crt`、`test -x /usr/local/bin/feedstock-center`。
- HTTP：`GET /` 返回 HTML 且引用 `/assets/index-*.js`；该 JS 返回 200 且 `Content-Type` 含 `javascript`；`HEAD /` 正常；SPA 路由回退 `index.html`；缺失目录场景仍 404 problem（单测）。
- 迁移/运维：首次启动生成 `/data/admin-initial-password`（0600）；`center.sh read-password` 可读；`serve --config-check` 通过；`/api/v1/health`、`/api/v1/ca` 指纹校验通过。

---

## 5. 打包与安装链路改造

### 5.1 `scripts/package-center-offline.sh`：直接从已提交快照构建

**目标**：不再调用 `package-center.sh`，不生成/交付源码包；仍只从 `--ref` 指定的**已提交 git 快照**构建镜像，确保 `RELEASE-INFO.commit` 与镜像内容一致。

改造点（相对当前 `scripts/package-center-offline.sh`）：

1. 删除 `SRC_PKG_DIR`、`SRC_TAR`、`PKG` 及 `package-center.sh` 调用（当前 91、95-102 行）。
2. 在 `$WORK/build-src` 直接导出构建所需已提交路径：
   ```bash
   BUILD_SRC="$WORK/build-src"
   mkdir -p "$BUILD_SRC"
   git -C "$ROOT" archive --format=tar "$COMMIT" -- \
     .dockerignore go.mod go.sum src web docker VERSION | tar -xf - -C "$BUILD_SRC"
   for req in .dockerignore go.mod go.sum docker/center.Dockerfile src/embedding/Dockerfile \
              web/package.json src/webdist/embed_enabled.go; do
     [ -e "$BUILD_SRC/$req" ] || die "构建快照缺少必需文件: $req"
   done
   ```
   - `git archive` 天然排除未提交改动、`tmp/`、`node_modules`、`web/dist`、`src/connector/dist` 等未跟踪产物；`docker/certs` 仍会出现在临时目录，但 `.dockerignore` 已排除 `docker/certs`，且 Dockerfile 不复制它；临时目录在 `$WORK` 下随清理删除，不进入交付包。
   - 如希望进一步缩小上下文，可只导出上述路径；`src` 包含 `src/embedding` 与 `src/webdist`，`web` 包含 lockfile，`docker` 包含 Dockerfile/entrypoint/compose。
3. 镜像构建命令改为 `-f "$BUILD_SRC/docker/center.Dockerfile"`、`-f "$BUILD_SRC/src/embedding/Dockerfile"`，上下文 `"$BUILD_SRC"`；构建参数保留现有项并更新 `RUNTIME_IMAGE` 默认值（若新增构建参数一并传入）；错误提示去掉对“源码包”的引用，改为“构建快照/镜像构建失败”。
4. 最终交付包抽取逻辑保持不变（当前 185-189 行）：从 `$COMMIT` 导出 `scripts/install-center.sh`、`scripts/gen-certs.sh`、`docker/compose.yaml`、`docker/compose.host-data.yaml`、`docker/compose.connector-ca.yaml`、`docs/center-install.md`；移动到顶层 `install-center.sh`；保留 `images/{center,embedding,db}.tar`、`images/manifest.env`、`RELEASE-INFO`、`package-info.txt`、`package-info` 字段。
5. 复用/重建逻辑保留：按版本复用最终包；按同架构复用已有 center/embedding 镜像；`--rebuild` 强制重建；数据库镜像从 `DB_IMAGE` 拉取并打 `feedstock-postgres:pg16` 标签；架构检查保留。
6. 增强校验（建议）：
   - 最终包禁止项扫描保留（当前 250-255 行：不得含 `src|web|spec|tests|tmp|go.mod|go.sum|README/AGENTS|scripts/package-|docker/*Dockerfile`）。
   - 新增对已构建 center 镜像的轻量冒烟：`docker run --rm --network none "$CENTER_REF" --version`（不依赖 DB/网络）；可再加 `! command -v node`、`test ! -e /app/web/dist` 的镜像检查，避免把 Node 或外置 Web 带进包。若 runtime 无 shell 则跳过 shell 检查（当前选 Debian 有 sh）。
   - 校验 `install-center.sh --help`（已有）、`bash -n`、镜像文件存在（已有）。
7. 注释/输出更新：删除“先用 package-center.sh 生成完整源码快照”的说明；改为“直接用已提交快照构建镜像；不交付源码包”。输出尾部说明保持“仅含安装/运行文件与预构建镜像”。

### 5.2 `scripts/install-center.sh`：源码分支移除

目标：脚本**只能在离线镜像安装包内运行**；仓库里的 `scripts/install-center.sh` 是打包源与开发/CI 入口，直接从仓库运行应给出明确错误并引导使用 `package-center-offline.sh`，不再有 git 模式、源码包模式或镜像构建。

按现有代码块逐项改造：

| 现有块 | 处理 |
| --- | --- |
| 头部说明（1-16）、用法（413-494） | 改为“中心离线镜像安装/升级”；移除源码包/构建说明与 `--no-build`；示例去掉 `--no-build`；说明需在解压后的离线包内运行 |
| `SOURCE_ROOT` 判定（19-24） | 改为 `PKG_ROOT="$SCRIPT_DIR"`；要求 `$PKG_ROOT/RELEASE-INFO` 与 `images/manifest.env`（`--help` 仍应可在仓库运行，校验放在参数解析之后） |
| 选项解析（409, 521, 676） | 删除 `--no-build` 相关变量/分支；传 `--no-build` 按未知参数报错（或按 lead 决定保留为无效果；不推荐） |
| 来源模式（547-575） | 删除 `git` 分支与 `SOURCE_MODE`；固定从 `RELEASE-INFO` 读取 `version`/`release_version`/`commit`，校验字段齐全与格式；可校验 `pattern=offline-images` 与 manifest 中镜像名/版本一致性 |
| 离线清单与必需文件（577-622） | 保留并强化：`images/manifest.env` 必须存在；校验 7 个字段、镜像文件存在、路径安全（无绝对路径/`..`）、主机架构匹配；必需文件只保留离线包列表（`scripts/gen-certs.sh`、`docker/compose*.yaml`、`docs/center-install.md`、`RELEASE-INFO`），删除源码必需文件（`Dockerfile`/`src/cmd/center`/`web/package.json`/`go.mod`/`.dockerignore`/README/AGENTS）与 `DEFAULT_BUILD`/`BUILD_RAW` |
| 安装目录安全边界（701-717） | 保留“安装目录不能位于包目录内”；删除仓库 `tmp/` 例外；保留“不要在安装目录 `app/` 内运行安装器” |
| 交互式构建提问（1246-1248） | 删除“是否构建/重建镜像”；文档交互步骤相应重编号 |
| `IMAGE_SOURCE`（1276-1283） | 固定 `IMAGE_SOURCE="package"`；移除 `EFFECTIVE_BUILD`、`build/existing` 分支 |
| 数据库镜像（1423-1431, 2622-2642） | 始终 `DB_IMAGE="$OFFLINE_DB_IMAGE"`；删除 `ensure_db_image` 源码拉库/打标签分支与 `DB_IMAGE` 环境覆盖分支 |
| 安装文件复制（1532-1577） | 始终复制离线包 `docker scripts docs` + `RELEASE-INFO` 到 `app/`；删除 `git archive`/源码快照分支与 `src/connector/test`、`web/dist` 等源码清理项；保留 `app/tmp` 保留与原子切换 |
| 镜像加载（2579-2620） | `load_offline_images` 无条件执行（去掉 `OFFLINE_IMAGES`/`EFFECTIVE_BUILD` 守卫）；保留同架构已有镜像跳过、`docker load`、按项目标签 retag、失败诊断与脱敏 |
| Compose 启动（2644-2683） | 始终 `compose up -d --no-build`，不再有 `--build`；保留随后 `--force-recreate --no-deps center`；错误提示去掉“源码不完整/构建失败”，改为镜像加载/启动失败，保留日志位置与排查提示 |
| 生成的 `center.sh`（2100-2139, 2181-2226） | 帮助改为 `up [--timeout <秒>]`；`cmd_up` 移除 `--no-build` 分支与“默认构建”逻辑，始终 `--no-build`；说明升级通过重跑新离线包的安装器；保留 `status/info/ca/down/logs/read-password` 全部行为 |
| `install.env` / `install-info.txt` / 输出（1887, 2817-2875） | 保留 `SOURCE_VERSION`/`SOURCE_APP_VERSION`/`SOURCE_COMMIT`/`IMAGE_SOURCE` 字段（测试/`center.sh info` 依赖）；`IMAGE_SOURCE` 固定 `package`；镜像来源文案只描述离线镜像；删除构建失败相关条目；保留 CA/信任/初始密码/管理入口信息 |
| 信任分支（2300 起及测试接缝） | 不动；保留 `# --- center trust test seam begin/end` 标记，`tests/connector/test-center-ca-trust.sh` 继续提取 |
| 版本字符校验（573-575） | 保留发布版本对镜像标签字符的校验；错误文案去掉“源码版本号”，改“发布版本号” |

**保留不变**：依赖检查、Linux 检查、Docker/Compose 检查、端口/网络冲突、安装目录/数据目录布局、证书生成与校验、`compose.connector-ca.yaml`/`compose.ca-only.generated.yaml`、系统信任、初始密码、健康检查、`/api/v1/ca` 与容器内材料校验、`serve --config-check`、密码文件权限检查、`center.sh` 其余命令。

### 5.3 删除 `scripts/package-center.sh` 的连锁影响

- 删除脚本本身；不再有“中心源码包”产品。
- 文档/注释中所有指向 `scripts/package-center.sh` 的链接与命令移除（`docs/center-install.md:8` 是相对链接，不删会导致 `check-docs.sh` 失败）。
- `tests/deploy/run_deploy_verification.py` 与 `scripts/e2e-installers.sh` 改为消费离线包（见第 8 节）。
- `docs/acceptance-record.md` 的复跑命令与包描述更新；历史哈希行可保留为记录，但复跑命令必须使用离线包。
- 源码包原有校验（解压 `--help`、脚本语法、禁止项）大部分由 `package-center-offline.sh` 的最终包校验与安装器测试覆盖；无需保留空脚本。

### 5.4 目标官方流程

```bash
# 构建/发布机（源码构建仅开发/CI）
bash scripts/package-center-offline.sh [--ref <git-ref>] [--out-dir <目录>] [--rebuild]
# -> tmp/center-package-offline/feedstock-center-<release>-linux-<arch>.tar.gz

# 目标机（离线）
tar -xzf feedstock-center-<release>-linux-<arch>.tar.gz
cd feedstock-center-<release>-linux-<arch>
bash install-center.sh                      # 交互式
bash install-center.sh --non-interactive \
  --install-dir "$HOME/.local/share/feedstock-center" --host <主机> --port 9043 \
  --project-name feedstock-center --tls-mode self-signed --issuance on \
  --trust-system-ca

# 升级：解压新离线包，对原 --install-dir 重跑 install-center.sh（保留 data/、CA、密钥、初始密码）
# 运维：<安装目录>/center.sh status|up|down|logs|info|ca|read-password
```

开发/CI 构建中心镜像：`bash scripts/dev-up.sh`、`docker compose build center`、`bash scripts/package-center-offline.sh`；安装器不再提供构建选项。

### 5.5 必须保留的离线包/安装器行为

- 离线包内容与路径：顶层 `install-center.sh`、`scripts/gen-certs.sh`、`docker/compose.yaml`、`docker/compose.host-data.yaml`、`docker/compose.connector-ca.yaml`、`docs/center-install.md`、`RELEASE-INFO`、`images/{center,embedding,db}.tar`、`images/manifest.env`；无源码/构建文件/测试/秘密。
- 目标机零构建网络：`docker load` 包内三镜像（或复用同架构已有镜像）后启动；`db` 镜像稳定标签 `feedstock-postgres:pg16` 且不发布宿主端口；架构不匹配明确失败。
- 升级保留：`data/postgres`、`data/center`、`app/tmp/certs`、`center.env` 随机密钥/初始密码、部署 CA、管理员/数据/连接器；`install.env` 字段与 `center.sh` 输出保持。
- 证书与信任：自签/组织 CA、签发开关、CA 只读挂载/无签发不挂载 CA 私钥、`GET /api/v1/ca` 与指纹校验、系统信任分支与 `--no-trust-system-ca` 语义。
- 无网络/无 Docker Hub 兜底：目标机仅需 Docker/Compose 与基础工具；不因移除 Node 增加目标机依赖。

---

## 6. 文件变更清单

### 6.1 删除

| 路径 | 原因 |
| --- | --- |
| `scripts/package-center.sh` | 中心源码包不再交付；由 `package-center-offline.sh` 直接构建替代 |
| `docker/center-entrypoint.sh` | 推荐直连二进制；`serve` 已迁移/bootstrap，运维子命令由二进制提供（若 lead 选择保留入口脚本，则改为保留并只在镜像中复制，不删） |

### 6.2 新增

| 路径 | 作用 |
| --- | --- |
| `src/webdist/embed_disabled.go` | 默认构建（无 tag）返回 nil，保证 `go build ./...` / `go test ./...` 不依赖 `web/dist` |
| `src/webdist/embed_enabled.go` | `embedweb` tag 下 `//go:embed all:dist`，返回以 `dist` 为根的 `fs.FS` |
| `src/webdist/webdist_test.go` | 可选：验证默认无内嵌；配合 `fstest.MapFS` 的静态服务测试（也可放 `src/surfaces/http/`） |
| `src/surfaces/http/web_assets_test.go`（建议） | 内嵌资源 SPA fallback、路径 traversal、HEAD/Content-Type/Cache-Control 单测 |
| 可选：`scripts/build-center.sh` | 仅当 CI 需要非 Docker 的本地嵌入二进制构建时新增；否则不增，Dockerfile 为事实源 |

### 6.3 修改

**Go / Web 服务**

| 路径 | 改动 |
| --- | --- |
| `src/surfaces/http/server.go` | `serveSPA` 增加磁盘→内嵌→404 选择与统一 `fs.FS` 服务辅助；保留 SPA fallback、`Cache-Control`、mime、HEAD、穿越防护 |
| `src/core/app/config.go` | 更新 `WebDistDir`/`WEB_DIST_DIR` 注释与默认语义（默认 `web/dist` 仅在磁盘存在时优先）；如需严格 override 可加显式标记 |
| `src/cmd/center/main.go` | 启动日志增加 `web_assets`；usage 说明 `WEB_DIST_DIR` 仅开发/测试覆盖；保持子命令/迁移/退出行为 |
| `web/README.md` | 说明 Web 产物在中心镜像构建时嵌入二进制、生产不依赖运行时 Node |

**镜像 / Compose / 运行配置**

| 路径 | 改动 |
| --- | --- |
| `docker/center.Dockerfile` | go-build 复制 `web/dist` 到 `src/webdist/dist` 并 `-tags embedweb`；runtime 改 `debian:bookworm-slim` + `ca-certificates`；移除 Node/Web 目录复制/入口脚本；保留非 root、路径、端口；更新注释与构建参数默认值 |
| `docker/compose.yaml` | 删除 `WEB_DIST_DIR: /app/web/dist`；`RUNTIME_IMAGE` 默认改 `debian:bookworm-slim`；可选 `read_only`/`tmpfs`/cap 加固；保留 healthcheck/挂载/user/CA 覆盖 |
| `docker/compose.host-data.yaml` | 无需改；继续覆盖 `user` 与 `/data`（唯一需确认与只读根兼容） |
| `docker/compose.connector-ca.yaml` | 无需改；只读 CA 挂载语义保持 |
| `.dockerignore` | 增加 `src/webdist/dist`（避免本地嵌入产物进入上下文）；保留 `web/dist`、`docker/certs` 等 |
| `.gitignore` | 增加 `src/webdist/dist/` |
| `scripts/dev-up.sh` | `RUNTIME_IMAGE` 默认改新基础；避免旧 `tmp/compose.env` 的 `RUNTIME_IMAGE=node:20-slim` 残留（强制默认/迁出）；若新增构建参数同步 `MANAGED_KEYS_RE` |
| `scripts/demo-up.sh` / `scripts/demo.sh` | 检查默认镜像变量与文档引用；`NODE_IMAGE` 仍用于连接器构建，不要误删 |

**打包 / 安装脚本**

| 路径 | 改动 |
| --- | --- |
| `scripts/package-center-offline.sh` | 删除 `package-center.sh` 调用与源码包解压；用 `git archive "$COMMIT"` 直接建立构建快照；更新构建参数默认值；保留/增强离线包内容、复用、manifest、RELEASE-INFO、校验与输出；可加镜像轻量冒烟 |
| `scripts/install-center.sh` | 按 5.2 移除源码/git 分支、构建提示、`--no-build`、`ensure_db_image`、源码必需文件；固定离线加载；更新 `center.sh`/帮助/输出/错误；保留信任接缝、证书/密码/健康检查/升级语义 |
| `scripts/e2e-installers.sh` | 中心产物改为离线包（构建/复用 `tmp/center-package-offline`）；移除 `package-center.sh` 与 `tmp/center-package` 引用；`--no-build` 语义改“复用已有离线中心包 + 连接器包”；更新 help/说明/调用参数 |
| `scripts/check-deploy-static.py` | 新增离线唯一路径/无源码包/嵌入与运行镜像静态检查；更新 `center.sh` 静态夹具（若字段/帮助变化）与离线 DB 镜像检查；移除对 `--no-build` 的隐含假设（如有） |
| `scripts/check-docs.py`（可选） | 若生成 `src/webdist/dist` 未被 gitignore 覆盖，加入 `SKIP_PREFIXES`（已 gitignore 时可不改） |
| `scripts/e2e.sh` | 更新 Web E2E dist 检查注释/行为（默认重建镜像→内嵌；`--no-build` 时按本地 `web/dist` 校验）；`--with-gates` 可增加嵌入/无 Node 运行时断言；命令说明更新 |
| `scripts/demo.sh` / `scripts/package-skills.sh` 等 | 仅检查受影响的镜像默认变量/文档；无源码包引用则不必要改 |

**测试**

| 路径 | 改动 |
| --- | --- |
| `tests/deploy/run_deploy_verification.py` | 输入改为离线中心包：预检 `images/manifest.env`/三镜像/`RELEASE-INFO pattern=offline-images`/包内无源码；`install_base_args` 移除 `build`/`--no-build`；阶段 3/4 去掉 `--no-build`；`IMAGE_SOURCE` 断言为 `package`；更新说明/错误文案；增加无 Node/嵌入 Web/只读根（若启用）断言 |
| `tests/deploy/run_offline_package_verification.py` | 适配安装器输出/字段变化（预计很少）；补充离线镜像唯一路径、runtime 无 Node、无 `/app/web/dist`、嵌入 Web 响应、只读根（若启用）断言 |
| `tests/deploy/README.md` | 更新中心包来源、`e2e-installers` 行为、`--no-build` 语义、验证矩阵条目（1.2、3.1、4.1 等） |
| `tests/center/auth_test.go` / `tests/center/harness_test.go` | 保留现有 SPA 磁盘测试；增加内嵌 FS 分支测试（可抽辅助函数/包内测试）；更新 `tests/center/README.md` 的 `WebDistDir` 说明 |
| `tests/connector/test-center-ca-trust.sh` | 预期无需改；若脚本重排必须保留 trust seam 标记与提取逻辑 |
| `tests/web/run.sh` | 更新注释/前置说明（中心由镜像内嵌提供 Web）；按 3.5 决定是否在缺本地 `web/dist` 时构建/跳过校验；不改 Playwright 断言 |
| `tests/e2e/backend.py` / `scripts/e2e-backend.sh` | 可增加 `center` 镜像/容器无 Node、无外置 Web 目录断言；默认链路已覆盖内嵌 Web |
| `scripts/e2e-offline-packages.sh` | 无需改流程；其 Python 驱动适配中心离线包断言 |

**文档**

见第 9 节。

---

## 7. 实施顺序（含依赖）

> 每阶段结束都运行对应验证；不要先删 `package-center.sh` 再补构建链路，避免中间态不可打包。

**Phase 0：决策锁定与基线**
- 与 lead 确认第 12 节决策（entrypoint、`read_only`、`--no-build`、运行基础、run_deploy 迁移策略）。
- 保留基线环境，不改人工验收环境；记录当前镜像大小/镜像内容作为对照。

**Phase 1：Web 嵌入（代码 + 镜像）**
1. 新增 `src/webdist` 两个文件、`.gitignore`/`.dockerignore` 条目。
2. 改造 `src/surfaces/http/server.go` 的 `serveSPA`（磁盘优先、内嵌回退），更新 `config.go`/`main.go` 注释与日志；增加/调整 Go 测试。
3. 修改 `docker/center.Dockerfile`：复制 dist + `-tags embedweb`；同时切换 runtime 为非 Node 基础（可与 Phase 2 合并提交，但先保证嵌入构建通过）。
4. 验证：`go build ./...`、`go test ./...`（无 tag）；带 tag 构建并检查 `feedstock-center --version`；`docker compose build center` 或 `dev-up`；`curl /` 与 `/assets/*`；`WEB_DIST_DIR` 磁盘模式回归。

**Phase 2：最小运行镜像 / Compose**
1. 运行镜像改 `debian:bookworm-slim` + `ca-certificates`、非 root、直连 entrypoint（删除 `center-entrypoint.sh`）；更新 compose/dev-up 默认值与清理旧 `RUNTIME_IMAGE` 残留。
2. 决定并验证只读根文件系统；更新 healthcheck/挂载检查。
3. 验证：镜像无 Node/无 `/app/web/dist`、非 root、CA、健康检查；`run_compose exec` 自检；`center.sh read-password`；Web E2E 或离线实栈。

**Phase 3：打包链路**
1. 改 `scripts/package-center-offline.sh` 直接 `git archive` 构建；更新参数/注释/校验。
2. 删除 `scripts/package-center.sh`。
3. 验证：干净/已提交 HEAD 构建离线包；解压检查包内容/禁止项/manifest/RELEASE-INFO；镜像无 Node、内嵌 Web；安装器 `--help`；用现有安装器跑一次离线安装冒烟（此时安装器仍兼容离线路径）。

**Phase 4：安装器离线唯一路径**
1. 按 5.2 重构 `scripts/install-center.sh`；更新生成 `center.sh`、帮助、`install-info`、错误文案；保留信任接缝。
2. 更新 `scripts/e2e-installers.sh`、`tests/deploy/run_deploy_verification.py` 为离线包输入并去 `--no-build`；更新 `tests/deploy/README.md`。
3. 验证：`bash tests/connector/test-center-ca-trust.sh`；离线单机安装（自签/组织 CA、签发开/关、升级、`center.sh` 全命令）；`e2e-installers.sh`；`e2e-offline-packages.sh`。

**Phase 5：门禁、文档与全量收尾**
1. 更新 `scripts/check-deploy-static.py`（离线唯一路径/无源码包/嵌入/runtime）；更新 `scripts/e2e.sh` 与 Web E2E 说明。
2. 更新 README/AGENTS/docs 全部引用；运行 `scripts/check-docs.sh`。
3. 全量验证：`bash scripts/e2e.sh --with-gates`、`bash scripts/e2e-offline-packages.sh --rebuild`、`bash scripts/e2e-installers.sh`；全仓 grep 无删除/旧路径引用；镜像/包大小记录。

---

## 8. 测试与门禁更新点

1. **静态门禁 `scripts/check-deploy-static.py`**
   - `scripts/package-center.sh` 必须不存在；`package-center-offline.sh` 不得包含 `package-center.sh`，必须包含直接 `git archive "$COMMIT"`（或等价已提交快照导出）、三类 `images/*.tar` 与 `manifest.env` 生成。
   - `install-center.sh` 不得包含 `SOURCE_MODE`/`git -C`/`docker/center.Dockerfile`/`source` 构建分支/`--no-build`/源码必需文件列表；必须要求 `images/manifest.env` 并调用离线镜像加载；保留 trust seam 标记。
   - `docker/center.Dockerfile`：go-build 阶段存在 `web/dist`→`src/webdist/dist` 复制与 `-tags embedweb`；runtime 阶段不含 `NODE_IMAGE`/`node` 安装、不含 `/app/web/dist`、不使用 `center-entrypoint.sh`（若选择直连）；含 `ca-certificates`、`USER 10001`、`/usr/local/bin/feedstock-center`。
   - `docker/compose.yaml` 不再有 `WEB_DIST_DIR: /app/web/dist`；保留 healthcheck 与只读挂载；`RUNTIME_IMAGE` 默认不再为 Node；若启用只读根则断言 `read_only: true`。
   - 保留 `check_center_offline_db_image`、`check_center_script_info`（更新静态夹具变量，确保 `set -u` 下 `center.sh info` 通过）。
   - 建议新增“无旧引用”扫描：除历史 `.scratch`/`acceptance-record` 记录外，`scripts/`、`tests/`、`docs/`、`README/AGENTS` 不出现 `package-center.sh`、`tmp/center-package`、源码包安装说明。
2. **Go 测试**
   - `tests/center/run.sh -count=1 ./...`：无 tag 下编译/运行；保留 `TestSPAStaticServing`；新增内嵌 FS 分支单测。
   - 增加一次 `-tags embedweb` 构建冒烟（可用临时 dist 或 Docker 镜像）验证 embed 文件编译，避免只在打包时发现。
3. **Web / E2E**
   - `cd web && npm run check` 不回归；`web/dist` 仍按 Vite 约定生成。
   - `scripts/e2e.sh` 默认重建镜像后 Web E2E 命中内嵌资源；`WEB_E2E_SKIP_DIST_CHECK` 语义与文档同步；`--no-build` 路径明确是否要求本地 `web/dist`。
   - 建议在 e2e/部署验证明示断言：容器无 Node、无 `/app/web/dist`，`GET /` 与 `/assets/index-*.js` 正常，容器内无源码/Dockerfile。
4. **部署实栈**
   - `scripts/e2e-installers.sh`：改从 `tmp/center-package-offline` 构建/复用中心离线包，`--no-build` 复用已有中心离线包与连接器包；仍保留中心安装器 + 连接器独立包全矩阵。
   - `tests/deploy/run_deploy_verification.py`：按 6.3 更新输入/断言；`--center-package` 参数保留，内容改为离线包。
   - `tests/deploy/run_offline_package_verification.py`：已是离线路径，补运行时断言；与 `e2e-installers` 可复用同一中心离线包，避免重复构建。
   - `tests/connector/test-center-ca-trust.sh`：确保仍能提取信任块并通过。
   - `tests/deploy/README.md` 与命令帮助同步。
5. **文档门禁**：`bash scripts/check-docs.sh`（删除链接、README ≤120 行、AGENTS ≤180 行、相对链接全绿）；更新任何被删除脚本的链接。
6. **建议的全仓检查**
   ```bash
   git grep -n -E 'package-center\.sh|tmp/center-package([^O]|$)|raw/.*web/dist|WEB_DIST_DIR: /app/web/dist|center-entrypoint|node:20-slim' -- ':!*.md'
   ```
   并对 `README.md`、`AGENTS.md`、`docs/` 做人工核对，确保仅保留开发/CI 构建与运行镜像必要引用。

---

## 9. 文档更新点

| 文件 | 更新内容 |
| --- | --- |
| `README.md` | 快速开始把“直接运行 `scripts/install-center.sh`”改为“`package-center-offline.sh` → 解压 → `install-center.sh`”；当前状态句明确中心只交付离线镜像 / 运行镜像无 Node / Web 嵌入；保持入口预算 |
| `AGENTS.md` | 命令区保留 `package-center-offline.sh`，补充离线包为唯一正式安装路径与打包需已提交快照；当前范围/不包含项同步；保持入口预算 |
| `docs/center-install.md` | 大改：标题/入口去掉源码包；第 1 节前置条件（目标机无需源码/Node/Go；构建机条件）；2.1/2.2 改为离线包流程；第 3 节参数表删 `--no-build`、改源码相关说明；第 4 节交互步骤删除构建询问并重编号；第 5 节布局去掉“源码包为完整源码快照”，说明 app 仅运行文件；第 9 节升级改为离线包；第 11 节改为“离线镜像安装/更新包”：直接 git archive 构建、包内容、校验、复用/`--rebuild`、目标机能力；第 12 节排障“构建失败”改镜像构建/加载失败；第 13 节限制补充源码构建仅开发/CI |
| `docs/deployment.md` | 第 1/2 节工具/网络/镜像基础：构建阶段 node、运行阶段 debian slim、无 Node；2.1 镜像来源；6.3 构建变量表（`RUNTIME_IMAGE`、可选 `GO_BUILD_IMAGE`、`NODE_IMAGE` 仅构建；`DB_IMAGE` 去除源码安装措辞；增加 `WEB_DIST_DIR` 开发覆盖说明）；第 11 节入口脚本/迁移描述；8.4/11 命令清单删 `package-center.sh`、更新 `e2e-installers` 描述；Web E2E 段落（482 行附近）改内嵌/校验语义；排障节（597 行附近）移除源码构建失败/源码包描述 |
| `docs/web.md` | 5.2：`web/dist` 在镜像构建时嵌入中心二进制；修改 Web 后重建镜像；`WEB_DIST_DIR` 仅开发/测试覆盖；5.3 本地开发；6.1/6.2/6.3：中心同源提供镜像内嵌资源；dist 校验的本地前提与 `WEB_E2E_SKIP_DIST_CHECK` 语义；必要时补“无 Node/无外置 dist”验收 |
| `web/README.md` | 首句说明构建产物嵌入中心二进制；构建命令仍产出 `dist/`；生产不依赖 Node |
| `docs/current.md` | 部署与安装条目：“中心 Linux 安装器与发布包、中心离线镜像安装/更新包”改为“中心 Linux 离线镜像安装/更新包（安装器随包交付，仅离线镜像正式路径）”；当前范围措辞同步 |
| `docs/README.md` | 第 40 行文档标题改为“中心 Linux 交互式部署与离线镜像包”；简述安装器/CA/签发/密码/`center.sh`/离线镜像包；第 61 行部署验证描述可顺带更新 |
| `docs/design/systems/platform.md` | 第 20 行中心部署改为“离线镜像安装包 + 包内安装器”；第 36 行干净部署验收改为从离线镜像包运行安装器；可注明源码构建仅开发/CI |
| `docs/design/acceptance.md` | 第 63 行“临时发布包”改为“临时离线镜像包”，与新交付一致 |
| `docs/acceptance-record.md` | 第 144/159 行复跑命令删除 `package-center.sh`/`--no-build`，改 `package-center-offline.sh`/离线包；第 171 行产物说明保留 `tmp/center-package-offline`，去掉 `tmp/center-package`；历史哈希/验收记录行按最终验收结果更新即可，不保留旧命令 |
| `tests/deploy/README.md` | 中心包/离线包描述、`e2e-installers` 选项与矩阵（1.2 发布包安装→离线镜像包安装、3.1/4.1 去 `--no-build`）、前置条件（构建快照/镜像来源）、复用规则 |
| `tests/center/README.md` | 若有 `WebDistDir`/SPA 测试说明，补充内嵌资源与 `WEB_DIST_DIR` 覆盖说明 |

所有文档遵循“只描述当前状态与最终决策”：不写历史方案、旧参数别名或兼容说明。

---

## 10. 风险与缓解

| # | 风险 | 影响 | 缓解/验证 |
| --- | --- | --- | --- |
| 1 | `go:embed` 让默认 `go build ./...` 依赖 `web/dist` | 单测/CI/开发无法编译 | 使用 `embedweb` build tag + 默认 `embed_disabled.go`；CI 同时验证无 tag 与带 tag 构建；不提交 `dist` |
| 2 | 把 Go 包放进 `web/` 导致 `go list ./...` 扫描 `node_modules` 或与 npm 工具冲突 | Go 测试变慢/误编译依赖 | 选择 `src/webdist` 独立包；仅在构建阶段复制 `dist` |
| 3 | 内嵌资源与磁盘 `web/dist` 混用/陈旧，Web E2E 假通过 | 界面版本错误 | 目录存在才走磁盘、不混用；生产镜像无 `web/dist`；E2E 默认重建镜像并校验入口资源；必要时在 `--no-build` 前构建本地 dist |
| 4 | 移除运行镜像 Node 破坏隐藏依赖 | 安装器 `exec` 自检、`read-password`、健康检查失败 | 选 Debian slim 保留 `sh`/coreutils；逐项实跑安装器自检/`center.sh`；镜像内 `! command -v node` 断言 |
| 5 | 直接二进制改变迁移/配置校验顺序或日志 | 极少数启动失败路径/日志断言变化 | 已知差异写入文档；测试迁移失败仍不启动服务；若要求严格一致可保留入口脚本 |
| 6 | 只读根文件系统存在未发现的写点 | 迁移/bootstrap/exec 失败 | 先以独立小步加 `read_only`，覆盖迁移、bootstrap、密码文件、安装器自检；必要时加 `tmpfs:/tmp`；不影响 `/data` 与 `/certs` |
| 7 | 删除源码包/`--no-build` 破坏既有自动化或用户命令 | 测试/脚本/文档失败，升级流程困惑 | 同步改 `e2e-installers`/`run_deploy`/文档；仓库脚本从源码运行给明确引导；官方流程只保留离线包 |
| 8 | `package-center-offline.sh` 直接用 `git archive` 构建上下文不完整或带秘密 | 镜像构建失败或秘密进入上下文 | 明确导出路径并在构建前 `[ -e ]` 校验；依赖 `.dockerignore` 排除 `docker/certs`/`tests`/`tmp`；临时目录不交付且清理；`--ref`/commit 校验 |
| 9 | 已有 `tmp/compose.env` 固定 `RUNTIME_IMAGE=node:20-slim` 导致开发机仍构建 Node 运行镜像 | 开发/验收与交付不一致 | dev-up 强制默认运行基础或改用新变量名；文档提示清理/更新 env 文件；构建后检查镜像无 Node |
| 10 | 离线包中 `docker/compose.yaml` 仍含 `build:` 段，手动 `docker compose up` 会因无 Dockerfile 失败 | 运维误操作 | 安装器/`center.sh` 始终 `--no-build`；文档明确只用 `center.sh`/安装器；可选在打包时剥离 build 段（需额外维护，暂不强制） |
| 11 | `run_deploy_verification.py` 改离线包后覆盖范围/耗时变化 | 中心安装器回归遗漏或重复构建 | 保留全部断言仅换输入；`e2e-offline-packages` 与 `e2e-installers` 复用同版本离线包；必要时合并重复的离线安装步骤 |
| 12 | 离线包/镜像哈希变化、验收记录/测试硬编码 | 文档/测试失败 | 不硬编码哈希；`package-info.txt`/`RELEASE-INFO` 作为事实源；验收后统一更新记录 |
| 13 | Debian slim 的 `apt-get` 在离线构建网络不可达 | 运行镜像构建失败 | 当前 Dockerfile 已依赖 apt 安装 CA；若构建环境无 apt，可改为从 go-build 复制 CA bundle；保留构建参数/镜像源可覆盖 |
| 14 | 多架构打包（amd64/arm64）基础镜像/下载 URL 不匹配 | 目标架构安装失败 | 保持现有按宿主架构构建与 Go URL 构造；`debian:bookworm-slim` 为多架构官方镜像；沿用 manifest 架构校验与错误提示 |

---

## 11. 需要保留的行为（回归清单）

**中心 API / 数据**
- 全部 `/api/v1/*` 路由、认证/OAuth/PKCE/Cookie/Origin、PAT、用户/组、连接器、审计、目录/接入/授权/审批/ticket、`/api/v1/health`、`/api/v1/ca`、证书签发与错误码不变。
- 嵌入 SQL 迁移（`src/core/migrations`）与 `serve` 启动迁移顺序目的不变；`migrate` 子命令仍可独立执行；迁移失败不启动监听；不引入历史兼容/回填。
- 初始管理员 bootstrap、初始密码文件原子写（0600）、首次改密、重启不重复创建管理员；`serve --config-check`、`health`、`--version`/`--help` 子命令保持。
- 日志 JSON lines、请求 ID、敏感信息不落日志；日志扫描门禁继续通过。

**Web**
- 同源 `/` SPA、history fallback、`/assets/*` 静态资源、HTML `Cache-Control: no-cache`、MIME 类型、`GET/HEAD`、目录穿越拒绝、缺失目录 404 problem。
- 开发/测试的 `WEB_DIST_DIR` 磁盘覆盖能力；`web/dist` 构建方式（Vite `base:'/'`）。
- Web E2E 断言与 OAuth redirect/origin 行为不变。

**镜像 / 部署**
- 镜像入口路径 `/usr/local/bin/feedstock-center`、非 root uid/gid 10001、Compose `HOST_GID` 组读取私钥、`/certs` 只读挂载、`/data` 数据目录、`EXPOSE 8443`。
- Compose healthcheck 命令与 `/api/v1/health` 语义；`db` 不发布宿主端口；embedding 构建/健康检查不变。
- 安装器全部参数（除移除的 `--no-build` 与源码构建项）：安装目录/主机/端口/项目/网络/管理员/密码/TLS 模式/CA/预签证书/签发策略/extra SAN/trust/force-certs/health-timeout/non-interactive；交互式流程（除构建询问）；`center.sh` 命令面。
- 部署 CA/组织 CA、证书 SAN、`center.feedstock.internal`、系统信任分支、`CA_TRUST_STATE`/`CA_TRUST_STORE`、`--no-trust-system-ca` 真正跳过、失败继续。
- 离线镜像包内容/布局/命名/`manifest.env`/`RELEASE-INFO`/`package-info.txt`；`docker load`/同架构复用、升级保留 `data/`、CA、随机密钥、初始密码；目标机零构建网络。
- `scripts/package-center-offline.sh` 的 `--ref`、`--out-dir`、`--rebuild`、复用逻辑与输出路径 `tmp/center-package-offline/`。

**开发/CI**
- `dev-up.sh`/`e2e.sh`/`e2e-backend.sh` 构建并启动 Compose 栈、重置数据卷、等待健康的行为；`WEB_DIST_DIR` 本地开发路径。
- `tests/center`、`tests/web`、`contract-check`、`check-docs`、`check-deploy-static` 门禁可运行；README/AGENTS 行数预算与链接检查。
- 现有 `package-center-offline.sh` 与离线包验证脚本的自动复用/`--rebuild` 行为。

---

## 12. 待确认决策（建议默认）

1. **是否保留 `docker/center-entrypoint.sh`**：建议删除并直连二进制（`serve` 已迁移/bootstrap）；若要求逐字保留启动日志与“先迁移后校验 serve 配置”顺序，则保留脚本，仅不在运行镜像引入 Node。
2. **是否启用只读根文件系统**：建议启用并作为独立变更验证；若风险/时间不允许，可先不改 compose，但要在镜像方案中记录已评估。
3. **`--no-build`**：建议从安装器/`center.sh up` 完全移除并更新全部测试/文档；若存在仓库外自动化依赖，可在 lead 确认后保留为“无效果”参数（不作为默认推荐）。
4. **运行基础镜像**：默认 `debian:bookworm-slim` + `ca-certificates`；若追求更小体积且愿意回归 busybox 行为，可换 Alpine（需改 `useradd/groupadd` 并验证安装器自检）。
5. **`go-build` 是否也去 Node**：默认保持现状（Node 仅构建阶段使用，运行镜像已无 Node）；若要求构建链彻底去 Node，引入 `GO_BUILD_IMAGE=debian:bookworm-slim` 并同步全部构建参数。
6. **`run_deploy_verification.py` 的输入**：建议改为离线镜像包（保持全部中心安装器/升级/组织 CA 断言）；若希望收敛测试数量，可评估把其独有场景并入离线包验证后再决定是否保留双脚本。
7. **发布物 `SHA256SUMS`**：spec 第 2 节第 10 条要求发布物增加 `SHA256SUMS`；本清单暂保留 `package-info.txt` 单一 sha256。建议由发布/CI 任务统一为离线包、连接器包、SKILL 包生成 `SHA256SUMS`，避免各打包脚本各写一份。
8. **内嵌资源与 `WEB_DIST_DIR` 严格语义**：默认“目录存在则磁盘优先，否则内嵌”；若希望显式 `WEB_DIST_DIR` 指向不存在目录时强制 404 而非回退内嵌，可在实施时增加显式标记（影响较小，但需额外配置字段/测试）。

---

## 附：关键验证命令（实施后）

```bash
# 代码/构建
bash scripts/run.sh go build ./...
bash scripts/run.sh go test ./...                 # 或 tests/center/run.sh
cd web && bash ../scripts/run.sh npm run check

# 开发/CI 镜像与嵌入 Web
bash scripts/dev-up.sh --build
curl -sk --cacert tmp/certs/ca.crt https://localhost:8443/ | grep -o '/assets/index-[^"]*\.js'
docker compose --env-file tmp/compose.env -f docker/compose.yaml exec center sh -c \
  '! command -v node; test ! -e /app/web/dist; test ! -e /app/src; test -s /etc/ssl/certs/ca-certificates.crt'

# 离线包构建/校验
bash scripts/package-center-offline.sh --rebuild
tar -tzf tmp/center-package-offline/feedstock-center-*-linux-*.tar.gz | head -50

# 安装器/离线实栈
bash tests/connector/test-center-ca-trust.sh
bash scripts/e2e-installers.sh
bash scripts/e2e-offline-packages.sh --rebuild

# 门禁
python3 scripts/check-deploy-static.py
bash scripts/check-docs.sh
bash scripts/e2e.sh --with-gates
```
