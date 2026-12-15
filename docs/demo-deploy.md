# 独立演示部署（长期可用，与开发解耦）

[返回文档索引](README.md) · [演示环境与演示脚本](demo.md) · [部署与验收手册](deployment.md)

本文说明如何把 feedstock 演示环境**一键部署到一个独立目录**，并让它长期保持运行，同时开发工作区可以继续迭代 `main`、运行 `dev-up.sh` / `e2e.sh` / `demo-up.sh`，互不影响。

> 适用场景：需要一直给人演示的“演示版本”；开发环境继续开发新功能。
> 只需要本地临时演示/验收时，仍可直接使用开发工作区里的 `bash scripts/demo-up.sh`（见 [demo.md](demo.md)）。

## 1. 一键部署

在开发仓库（含 `scripts/demo-deploy.sh` 的版本）中执行：

```bash
bash scripts/demo-deploy.sh /home/lightning/work/feedstock-demo
```

- 目标目录**必须在开发仓库之外**（推荐 `/home/lightning/work/feedstock-demo`）；不存在会自动创建，已有本工具的演示部署会原地更新，其他非空目录需 `--force`。
- 默认从 **`main` 的已提交快照**部署（`git archive`），不包含开发工作区未提交改动；可用 `--ref <branch|tag|commit>` 指定提交。
- **端口/项目强制隔离**：演示端口不能是开发栈/E2E 默认的 `8443/9443/9444`，项目名不能是 `feedstock`；默认 `8543/9543,9544` 与 `feedstock-demo`，与开发栈并存不冲突。
- 部署完成后演示栈与两个连接器保持运行，访问地址默认 **`https://localhost:8543/`**。
- 演示账号不变：`admin / DemoAdmin123`；`zhangwei / lina / wangqiang / chenjing` 均为 `DemoUser123`。

常用选项：

| 选项 | 默认 | 说明 |
| --- | --- | --- |
| `--ref <git-ref>` | `main` | 部署的提交；只取已提交内容 |
| `--center-port <port>` | `8543` | 演示中心 HTTPS 端口（**禁止使用开发默认 8443**；脚本会拒绝） |
| `--connector-ports <a,b>` | `9543,9544` | 两个连接器宿主机端口（**禁止使用开发默认 9443/9444**；脚本会拒绝） |
| `--project-name <name>` | `feedstock-demo` | Compose 项目/网络/连接器前缀/镜像前缀；同机多套演示可各用一个；**禁止使用开发保留的 `feedstock`** |
| `--no-build` | 关 | 复用已有镜像（同一提交且已构建过时更快） |
| `--force` | 关 | 允许写入非空且非既有演示部署的目录（谨慎） |

示例：换目录 + 端口做蓝绿切换：

```bash
bash scripts/demo-deploy.sh /home/lightning/work/feedstock-demo-b --center-port 8643 --connector-ports 9643,9644
# 验证无误后，把旧目录停掉：/home/lightning/work/feedstock-demo/bin/demo-down.sh --volumes --purge
```

## 2. 隔离保证（为什么开发迭代不会影响演示）

部署完成后，`<target>/app` 是一份提交快照，运行期只使用该目录内的代码、证书、连接器配置与数据，不挂载、不引用开发工作区。

| 维度 | 开发栈（`dev-up.sh` / `e2e.sh` / 开发工作区） | 开发内置演示（`scripts/demo-up.sh`） | 独立演示部署（`demo-deploy.sh`） |
| --- | --- | --- | --- |
| 代码来源 | 开发工作区（可随时改动） | 开发工作区 | `<target>/app` 提交快照（默认 `main`） |
| Compose 项目 / 网络 | `feedstock` / `feedstock` | `feedstock` / `feedstock` | `feedstock-demo` / `feedstock-demo`（可用 `--project-name` 改） |
| 宿主机端口 | 8443 / 9443、9444 | 8443 / 9443、9444 | **8543 / 9543、9544** |
| 镜像 | `feedstock-center:local`、`feedstock-embedding:local` | 同开发栈 | `feedstock-demo-center:<sha>`、`feedstock-demo-embedding:<sha>` |
| 数据卷 | `feedstock_pgdata`、`feedstock_center-data` | 同开发栈 | `feedstock-demo_pgdata`、`feedstock-demo_center-data` |
| 连接器 | 本机 node 进程（E2E 临时，非容器） | 容器 `feedstock-dev-demo-connector-zhangwei/wangqiang` | 容器 `feedstock-demo-connector-zhangwei/wangqiang` |
| 运行期文件 | `<repo>/tmp/` | `<repo>/tmp/`（含 `certs`、`demo`） | `<target>/app/tmp/`（含 `certs`、`demo`、`compose.env`） |
| 测试 CA | `docker/certs/test-ca.crt`（固定） | 同左 | 同左（同一张 CA，指纹不变） |

因此：

- 开发里重新构建 `feedstock-center:local`、跑 `e2e.sh`（会重置 `feedstock` 项目的卷）、`dev-down --volumes`、切分支/改代码，**都不会触碰**独立演示的容器、镜像、卷、网络、端口和快照。
- 独立演示与开发栈可以**同时运行**：开发用 8443/9443/9444，演示用 8543/9543/9544。
- Windows 上已安装的固定测试 CA 对两者都有效，**不需要重新安装**；只是访问地址/端口不同（`https://localhost:8543/`）。
- 演示目录可直接整体保留/搬移（同机）；不要放进开发仓库里（脚本会拒绝目标位于仓库内）。

## 3. 目标目录结构

```text
<target-dir>/
  app/                    # 提交快照（代码、docker/、scripts/、docs/、docker/certs/test-ca.crt 等）
    tmp/                  # 运行期：cert、compose.env(0600)、demo 配置/存储/摘要/截图、日志
  deploy.env              # 本部署的非秘密配置（项目/端口/镜像/连接器前缀/版本）
  bin/
    demo-up.sh            # 重置演示数据并重启（CA 不变）
    demo-down.sh          # 停止；--volumes --purge 清理数据
    demo-status.sh        # 健康检查 + 容器状态
    demo-logs.sh          # center|db|embedding|connector-zhangwei|connector-wangqiang [lines]
    windows-demo-setup.ps1# Windows：检查/安装测试 CA、检查 WSL 端口与 HTTPS（已带演示端口）
  DEPLOY-INFO.md          # 访问地址、账号、管理命令、更新/Windows 说明
  .deploy/manifest        # 部署元数据（版本、时间、端口、镜像、CA 指纹）
  a-tmp...?               # 无；运行期全部在 app/tmp 内
```

> 注意：`app/tmp/` 含连接器凭据、JWT 密钥、初始密码与演示数据，仅限本机，不要外传/提交。

## 4. 日常管理

```bash
cd /home/lightning/work/feedstock-demo

bin/demo-status.sh                  # 健康检查 + 容器状态（推荐先跑）
bin/demo-up.sh                      # 重置演示数据并重启（约 1–2 分钟）
bin/demo-down.sh                    # 停止（保留数据卷）
bin/demo-down.sh --volumes --purge  # 停止并清理数据/临时文件
bin/demo-logs.sh center 100         # 查看日志
```

- 演示栈/连接器容器均设置 `restart: unless-stopped`；WSL/Docker 重启后会自动拉起（前提是目标目录仍在、镜像/卷仍在）。
- 重新演示一遍：`bin/demo-up.sh`（重置数据；固定测试 CA 不变，Windows 无需重装信任）。
- 只重启不重置：`docker restart feedstock-demo-center-1` 等；但不要手工拼装数据；需要干净数据时直接用 `bin/demo-up.sh`。
- 不要在演示目录运行 `app/scripts/e2e.sh`：E2E 默认面向开发栈（Compose 项目 `feedstock`、8443/9443/9444）并会重置其数据；演示部署应保持只读，E2E 请在开发工作区运行。

## 5. 更新与重部署

开发继续迭代后，把新提交合入 `main`（或指定其他 ref），然后重新部署：

```bash
bash scripts/demo-deploy.sh /home/lightning/work/feedstock-demo
```

- 新部署会先停止旧演示栈（连接器 + Compose + 卷）并**重置演示数据**，再替换 `app/` 快照、重建镜像（新标签 `<project>-center:<sha>`）、重新灌数据；期间演示有短暂中断。
- 旧镜像/旧快照不会自动删除；如需回滚，用旧提交重新执行 `--ref <old-sha>`（会再次重置数据），或切回之前保留的目录。
- 需要不中断切换时，用第 1 节示例：部署到新目录 + 新端口/项目名，验证后再停旧目录。
- 演示数据不保留（每次重部署重置）；需要保留现场时请勿重部署，或自行备份 `app/tmp`（MVP 无正式备份/恢复能力）。

## 6. Windows 访问与证书

- 固定测试 CA 已由 `scripts/windows-demo-setup.ps1` 安装到当前 Windows 用户；**CA 指纹不变，无需重装**。WSL2 会把演示端口转发到 Windows `localhost`。
- 验证/修复（Windows PowerShell，直接使用目标目录生成好的入口）：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File "\\wsl.localhost\Ubuntu-22.04\home\lightning\work\feedstock-demo\bin\windows-demo-setup.ps1"
```

  它会输出 `[ok] test CA already trusted`、`HTTPS center trusted (https://localhost:8543/api/v1/health -> 200)`、`HTTPS connector :9543/:9544 trusted`。
- 浏览器打开 **`https://localhost:8543/`**；如果 Chrome/Edge 之前打开过旧页面/旧端口，请完全退出并重启浏览器。演示账号同 `docs/demo.md`。
- 若换到别的 Windows 机器：先跑上面的 `windows-demo-setup.ps1` 安装同一测试 CA（或手动导入 `app/docker/certs/test-ca.crt`），再重启浏览器。
- 用 `curl.exe` 手动测试时，因测试 CA 无 CRL/OCSP，Schannel 可能报 `CRYPT_E_NO_REVOCATION_CHECK`，加 `--ssl-no-revoke`；脚本与浏览器不受影响。

## 7. 与开发环境同时运行

```bash
# 开发：默认端口 8443/9443/9444，Compose 项目 feedstock
cd /home/lightning/work/feedstock
source tmp/toolchain/env.sh
bash scripts/demo-up.sh          # 开发内置演示（会用 8443/9443/9444，连接器 feedstock-dev-demo-connector-*）
bash scripts/e2e.sh              # 全量验收（重置 feedstock 项目数据；不影响独立演示）
bash scripts/dev-up.sh           # 开发栈
bash scripts/dev-down.sh --volumes

# 独立演示：8543/9543/9544，Compose 项目 feedstock-demo，始终独立运行
/home/lightning/work/feedstock-demo/bin/demo-status.sh
```

- 开发内置演示与开发栈**不能同时**使用同一组端口/Compose 项目（这是原有设计）；独立演示不受此限制。
- 若开发需要临时改端口，可 `CENTER_PORT=... bash scripts/dev-up.sh`，但 E2E 默认使用 8443/9443/9444，独立演示已避开这些端口。

## 8. 故障排查

| 现象 | 排查/处理 |
| --- | --- |
| 目标目录非空报错 | 确认是否已有演示部署（有 `deploy.env`+`bin/demo-down.sh` 会原地更新）；否则换空目录或 `--force` |
| 端口被占用 | `demo-deploy.sh` 会检查 `8543/9543/9544`；被占用时换 `--center-port/--connector-ports`，或停止占用者（开发栈默认 8443/9443/9444） |
| 中心不健康 | `bin/demo-status.sh`、`bin/demo-logs.sh center 100`；确认 Docker/WSL 正常、目标目录仍在；`bin/demo-up.sh` 重置 |
| 连接器离线/下载失败 | `docker ps | grep feedstock-demo-connector`；`bin/demo-logs.sh connector-zhangwei 100`；Windows 跑 `bin/windows-demo-setup.ps1` 确认端口/CA；`bin/demo-up.sh` 重置 |
| Chrome 证书错误/下载 network.error | 完全重启浏览器；Windows 跑 `bin/windows-demo-setup.ps1`；确认访问的是 `https://localhost:8543/`（不是 8443，也不是 WSL IP） |
| 重新部署后数据变了 | 正常：重部署会重置演示数据；需要保留数据请勿重部署 |
| 部署目录能删吗 | 先 `bin/demo-down.sh --volumes --purge`，再删目录；否则容器/卷/连接器可能残留（`docker rm -f feedstock-demo-connector-*`、`docker compose -p feedstock-demo down -v`） |

## 9. 限制与生产边界

- 仅单机 Docker Compose 部署；不提供高可用/多副本/零中断切换/备份恢复；重部署会重置数据。
- 使用仓库固定**测试 CA**（`docker/certs/test-ca.crt`）与合成演示数据、固定演示密码；仅用于本机演示。
- 目标目录快照来自已提交 git 内容，不自动跟随开发工作区；更新需显式重部署。
- 生产部署（组织正式 CA、NAT/内外网、SAN、多机等）不在本流程范围；已确认事项见 [backlog.md](backlog.md)「生产部署与网络（MVP 后）」。
