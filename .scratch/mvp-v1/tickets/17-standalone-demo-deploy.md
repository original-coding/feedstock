# T17 独立演示部署：指定目录一键部署、与开发环节解耦

> Status: done
> Blocked by: 16
> Branch: `t17-standalone-demo-deploy`（基于 `main` = `76dd560`）
> 写入范围：`scripts/demo-deploy.sh`、`scripts/{lib,dev-up,dev-down,demo-up,demo-down}.sh`、`scripts/seed-demo.py`、`scripts/windows-demo-setup.ps1`、`docker/compose.yaml`、`docs/{demo-deploy,demo,deployment,README}.md`、`README.md`、`docs/design/worktrees.md`、`.scratch`；不改业务核心/契约/API。

## 背景

用户需要演示环境**长期保持可用**，同时继续开发迭代；要求一键指定某个目录完成演示版本部署，演示不得依赖开发工作区/工具链/数据/镜像/端口/Compose 项目。

## 交付

1. 隔离参数化：
   - `docker/compose.yaml`：项目名 `COMPOSE_PROJECT_NAME`、网络名 `COMPOSE_NETWORK` 可配置（默认 `feedstock`，开发栈行为不变）。
   - `scripts/lib.sh`：`compose()` 使用 `-p <project>`（env > compose.env > feedstock）；`dev-up.sh` 持久化 `COMPOSE_PROJECT_NAME`/`COMPOSE_NETWORK`/`CONNECTOR_CONTAINER_PREFIX`/`DEMO_CONNECTOR_PORTS`；`dev-down.sh` fallback 同步。
   - `scripts/seed-demo.py`：连接器端口（`--connector-ports`/`DEMO_CONNECTOR_PORTS`，默认 9443,9444）与容器名前缀（`--connector-prefix`/`CONNECTOR_CONTAINER_PREFIX`，开发演示默认 `feedstock-dev-demo-connector`）可配置；摘要/日志/容器记录动态化。
   - `scripts/demo-up.sh`：连接器改为在 Docker node 镜像内构建（不要求宿主机 Node/npm）；动态输出端口/容器名；清理仅限本部署前缀。
   - `scripts/demo-down.sh`：只停止本部署 `.container` 记录/前缀的容器，不误停其他部署；开发演示容器前缀改为 `feedstock-dev-demo-connector-*` 以避免与独立演示 `feedstock-demo-connector-*` 冲突。
   - `scripts/windows-demo-setup.ps1`：新增 `-CenterPort`/`-ConnectorPorts`（默认仍 8443/9443,9444）。
2. 新增 `scripts/demo-deploy.sh <target-dir>`：
   - 仅从 git 提交快照（`git archive`，默认 `main`）导出到 `<target>/app`；目标目录必须在开发仓库外；已有演示部署可原地重部署，其他非空目录需 `--force`。
   - 默认独立标识：项目/网络 `feedstock-demo`、端口 8543/9543,9544、镜像 `feedstock-demo-center:<sha>`/`feedstock-demo-embedding:<sha>`、连接器 `feedstock-demo-connector-*`、卷 `feedstock-demo_*`；可 `--project-name`/`--center-port`/`--connector-ports` 覆盖。
   - 只依赖 Docker/git/bash/openssl/curl/python3；不加载开发工具链；在目标目录内构建并灌数据（26 项自检）。
   - 生成 `deploy.env`、`bin/{demo-up,demo-down,demo-status,demo-logs}.sh`、`bin/windows-demo-setup.ps1`、`DEPLOY-INFO.md`、`.deploy/manifest`；旧部署先停再替换（重置数据；支持部署到新目录/端口做蓝绿切换）。
3. 文档：新增 `docs/demo-deploy.md`（一键部署、隔离矩阵、目录结构、日常管理、更新/回滚、Windows、与开发并存、排查、限制）；`docs/demo.md`/`README.md`/`docs/README.md`/`docs/deployment.md`/`docs/design/worktrees.md` 区分“独立演示（8543）”与“开发内置演示（8443）”，更新容器名/路径/端口。
4. 验证：
   - 开发内置演示（默认参数）`demo-up` + UI 冒烟 23/23；
   - 独立部署到仓库外目录（`/home/lightning/work/feedstock-demo`）并验证健康、26 项自检、UI 冒烟 23/23、Windows 端口/信任；
   - 隔离验证：独立演示运行时在开发工作区启动开发栈/跑 E2E（使用 8443/9443/9444、Compose 项目 `feedstock`），演示保持健康、镜像/卷/容器/挂载均指向目标目录；随后恢复/保留演示运行。
   - 目标目录管理入口 `bin/demo-status.sh` 正常；`bin/demo-down.sh` + `bin/demo-up.sh` 可重启演示；重部署流程验证。

## Comments

（实现后填写）


### 2026-12-15 · T17 implementer（lead）

- 提交：`d2ff038`（独立演示部署 + 隔离参数化 + 文档）、`832d66e`（强制独立端口/项目 + 中断残留清理）、`14854f3`（Windows 引导入口参数修正）；均已在 `main` 并推送。
- 隔离实现：
  - `docker/compose.yaml` 项目名/网络名可配置；`scripts/lib.sh` `compose()` 传 `-p`；`dev-up.sh` 持久化 `COMPOSE_PROJECT_NAME`/`COMPOSE_NETWORK`/`CONNECTOR_CONTAINER_PREFIX`/`DEMO_CONNECTOR_PORTS`；`dev-down.sh` fallback 同步。
  - `scripts/seed-demo.py` 连接器端口/容器前缀可配置，摘要/日志动态；`demo-up.sh` 连接器改为 Docker node 镜像内构建（不依赖宿主机 Node/npm）；`demo-down.sh` 仅停本部署记录的容器/前缀；开发内置演示容器前缀改为 `feedstock-dev-demo-connector-*`，独立演示为 `feedstock-demo-connector-*`。
  - `scripts/demo-deploy.sh <target>`：`git archive` 提交快照（默认 `main`）→ 目标外目录；默认 `feedstock-demo` 项目/网络、端口 **8543 / 9543,9544**、镜像 `feedstock-demo-{center,embedding}:<sha>`、卷 `feedstock-demo_*`、连接器 `feedstock-demo-connector-*`；**拒绝**开发默认端口 8443/9443/9444 与项目名 `feedstock`；支持已有演示部署原地重部署（含中断残留清理）、`--ref/--center-port/--connector-ports/--project-name/--no-build/--force`；生成 `deploy.env`、`bin/{demo-up,demo-down,demo-status,demo-logs}.sh`、`bin/windows-demo-setup.ps1`、`DEPLOY-INFO.md`、`.deploy/manifest`。
  - `scripts/windows-demo-setup.ps1` 增加 `-CenterPort`/`-ConnectorPorts`（默认仍 8443/9443,9444）；目标目录生成带演示端口的 PowerShell 入口。
- 实测（本机）：
  - 开发内置演示（默认参数）：`bash scripts/demo-up.sh` 成功；连接器 `feedstock-dev-demo-connector-*`（9443/9444）；UI 冒烟 **23/23**。
  - 独立部署：`bash scripts/demo-deploy.sh /home/lightning/work/feedstock-demo` 成功；**8543/9543,9544**；`bin/demo-status.sh` 健康；26 项 seed 自检全过；目标目录 UI 冒烟 **23/23**（26 张截图写入 `app/tmp/demo/screenshots`）。
  - 隔离/并存：独立演示运行期间，在开发工作区执行 `bash scripts/e2e.sh --with-gates`（使用 8443/9443/9444、Compose 项目 `feedstock`，会重建 `feedstock-center:local` 并重置 `feedstock` 卷）：**全绿**（后端 60/60、Web 15/15、日志扫描 0、Go 全绿、契约/连接器/embedding/Web 门禁全绿）；E2E 后独立演示仍健康（`https://localhost:8543/api/v1/health` ok）、连接器在线、UI 冒烟再次 **23/23**。`docker inspect` 确认演示 center 仅挂载 `/home/lightning/work/feedstock-demo/app/tmp/certs/*` 与 `feedstock-demo_center-data`，连接器挂载目标 `app/`；镜像为 `feedstock-demo-*:<sha>`。
  - 目标目录 `bin/demo-status.sh`、`bin/demo-logs.sh` 可用；重复部署（重部署）验证见下。
- 文档：新增 `docs/demo-deploy.md`；`README.md`、`docs/README.md`、`docs/demo.md`、`docs/deployment.md`、`docs/design/worktrees.md` 已更新（独立演示 8543 vs 开发内置演示 8443、容器名/端口/路径）。
- 备注：部署目录 `/home/lightning/work/feedstock-demo` 在开发仓库外；Windows 固定测试 CA 不变（指纹 `f32f76f3…e944a`），无需重装。

### 最终部署与复核（2026-12-15 16:2x）

- 最终 `main` 部署到 `/home/lightning/work/feedstock-demo`（`main@3de2b4049`，`feedstock-demo` 项目，端口 **8543 / 9543,9544**，镜像 `feedstock-demo-center:3de2b4049` / `feedstock-demo-embedding:3de2b4049`；旧标签镜像已清理）。
- 验证：
  - 重部署流程：旧演示被 `bin/demo-down.sh` 停止并清卷 → 替换 app 快照 → 重建镜像 → 重灌数据；`bin/demo-status.sh` 健康；
  - `bin/demo-up.sh`（重置数据）与 `bin/demo-logs.sh` 可用；目标目录 UI 冒烟 **23/23**；
  - Windows 入口 `bin/windows-demo-setup.ps1`（`-CenterPort 8543 -ConnectorPorts 9543,9544`）输出 CA 已信任、8543/9543/9544 可达、center 200、connector TLS OK；
  - 开发侧 `e2e.sh --with-gates` 全绿后停止开发栈；演示保持运行；当前仅独立演示容器/端口在运行（8543/9543,9544），开发端口 8443/9443/9444 空闲；
  - CA 指纹不变（`f32f76f3…e944a`）。
- 备注：本 ticket 最终记录提交晚于目标快照一个文档提交；如需目标目录包含该记录，重跑 `demo-deploy.sh` 即可。

> 后续：T18 将部署/管理入口收敛为单脚本 `scripts/demo.sh`（目标目录内 `./demo.sh --help` 给出地址/账号/命令）；T17 的 `bin/` 多脚本布局已由 T18 取代。
