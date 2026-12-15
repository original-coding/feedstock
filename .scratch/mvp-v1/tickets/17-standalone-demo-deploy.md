# T17 独立演示部署：指定目录一键部署、与开发环节解耦

> Status: in-progress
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
