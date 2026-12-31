# 人工验收环境部署（独立演示部署）

[返回文档索引](README.md) · [演示环境与演示脚本](demo.md) · [部署与验收手册](deployment.md)

本文说明如何用**一个脚本** `scripts/demo.sh` 把 feedstock 演示环境一键部署到独立目录，并长期运行；同时开发工作区可以继续迭代 `main`、运行 `dev-up.sh` / `e2e.sh` / 开发内置 `demo-up.sh`，互不影响。

> 只需要本地临时演示/验收时，仍可直接使用开发工作区里的 `bash scripts/demo-up.sh`（8443/9443,9444，本地 MCP HTTP 回环 9445/9446，见 [demo.md](demo.md)）。
> 长期演示请用本文的独立部署（默认 **8543/9543,9544**，本地 MCP HTTP 回环 **9545/9546**，与开发端口隔离）。

## 1. 一个脚本：`--help` 与命令行参数

部署后，目标目录里只有**一个管理脚本** `<target>/demo.sh`（仓库 `scripts/demo.sh` 的副本）。访问地址、演示账号、端口、CA、命令与选项都在 `--help` 中给出：

```bash
# 在开发仓库：查看帮助（含默认访问地址/账号/命令）
bash scripts/demo.sh --help

# 一键部署到项目 tmp/acceptance（实际环境目录 tmp/acceptance/feedstock-demo）
bash scripts/demo.sh deploy --dir tmp/acceptance

# 部署后：在部署目录内查看帮助与日常管理（自动读取本目录 deploy.env）
cd tmp/acceptance/feedstock-demo
./demo.sh --help          # 当前访问地址 https://localhost:8543/、账号、版本、全部命令
./demo.sh info            # 单独输出访问地址与演示账号（便于演示时查看/复制）
./demo.sh status
./demo.sh up
./demo.sh down --volumes --purge
./demo.sh logs --service center --lines 100
./demo.sh windows
```

- 默认访问地址：**`https://localhost:8543/`**；演示账号：`admin / DemoAdmin123`；`zhangwei / lina / wangqiang / chenjing` 均为 `DemoUser123`。
- 默认部署父目录为 `tmp/acceptance`，实际环境目录为 `tmp/acceptance/feedstock-demo`；`--dir` 可指定项目 `tmp/` 下的其他父目录或仓库外父目录，实际目录为 `<父目录>/<project-name>`。人工验收环境只在明确要求时创建或更新，开发提交不会自动更新它。
- 目标目录不存在会自动创建；已有本工具的演示部署可原地更新（重置数据）；其他非空目录需 `--force`。
- 默认从 **`main` 的已提交快照**部署（`git archive`），不包含开发工作区未提交改动；可用 `--ref <branch|tag|commit>`。

### 1.1 命令速查

| 命令 | 说明 | 常用选项 |
| --- | --- | --- |
| `deploy --dir <目录>` | 部署/更新独立演示环境（在开发仓库执行；用快照构建中心/embedding 镜像与 Go 连接器镜像，不要求宿主机 Go/Node） | `--ref`、`--center-port`、`--connector-ports`、`--connector-mcp-ports`、`--project-name`、`--no-build`、`--force` |
| `info` | **单独输出访问地址与演示账号**（不含健康检查/日志；脚本或演示时随时查看） | `--dir <目录>` |
| `eval` | 语义检索召回率评测（纯 live API：Recall@1/3/5/10、strict@5、MRR、nDCG@10、候选 Recall@100、反例 + 参数扫描） | `--dir <目录>`、`--queries`、`--search-mode`、`--min-recall`、`--max-negative-hits`、`--sweep`、`--no-sweep`、`--param`、`--bootstrap`、`--json-out` |
| `status` | 访问地址、账号、版本、健康检查、容器状态 | `--dir <目录>` |
| `up` | 重置演示数据并重启（CA 不变） | `--dir <目录>`、`--no-build` |
| `down` | 停止演示环境 | `--dir <目录>`、`--volumes`、`--purge` |
| `logs` | 查看容器日志 | `--service center\|db\|embedding\|connector-zhangwei\|connector-wangqiang`、`--lines <n>` |
| `windows` | 在 WSL 内调用 PowerShell：检查/安装固定测试 CA、验证 WSL 端口与 HTTPS | `--remove`、`--no-portproxy`、`--print` |
| `help` / `--help` | 帮助（含当前访问地址、账号、端口、CA、命令与选项） | `--dir <目录>` |

> `deploy` 的 `--dir` 是父目录；`info/status/up/down/logs/windows/eval` 的 `--dir` 是实际部署目录（如 `tmp/acceptance/feedstock-demo`），也可在部署目录内直接运行 `./demo.sh`。
>
> 在部署目录外管理已有部署时，可 `bash tmp/acceptance/feedstock-demo/demo.sh status`（脚本会自动定位同目录 `deploy.env`），或 `bash scripts/demo.sh status --dir <目录>`。

### 1.2 部署选项

| 选项 | 默认 | 说明 |
| --- | --- | --- |
| `--dir <目录>` | `tmp/acceptance` | 部署父目录（默认项目 `tmp/acceptance`）；实际环境目录为 `<父目录>/<project-name>`；也可作为 `deploy` 的位置参数 |
| `--ref <git-ref>` | `main` | 部署的提交；只取已提交内容 |
| `--center-port <port>` | `8543` | 演示中心 HTTPS 端口（**禁止开发默认 8443**，脚本拒绝） |
| `--connector-ports <a,b>` | `9543,9544` | 两个连接器 HTTPS 端口（**禁止开发默认 9443/9444**，脚本拒绝） |
| `--connector-mcp-ports <a,b>` | `9545,9546` | 两个连接器本地 MCP HTTP 回环端口；须互不相同且不同于中心/HTTPS 端口（**禁止开发默认 9445/9446**，脚本拒绝）；两个连接器显式分配，避免默认 `listen_port + 1` 与第二个连接器 HTTPS 端口冲突 |
| `--project-name <name>` | `feedstock-demo` | Compose 项目/网络/连接器前缀/镜像前缀；**禁止开发保留的 `feedstock`** |
| `--no-build` | 关 | 复用已有中心/embedding 镜像（同一提交已构建过时更快）；连接器镜像缺失时仍会按需从快照 `docker/connector.Dockerfile` 构建 |
| `--force` | 关 | 允许写入非空且非既有演示部署的目录（谨慎） |

蓝绿/零中断切换示例：

```bash
bash scripts/demo.sh deploy --dir tmp/acceptance --project-name feedstock-demo-b --center-port 8643 --connector-ports 9643,9644 --connector-mcp-ports 9645,9646
# 新环境目录为 tmp/acceptance/feedstock-demo-b；验证无误后，停掉旧目录
tmp/acceptance/feedstock-demo/demo.sh down --volumes --purge
```

## 2. 隔离保证（为什么开发迭代不会影响演示）

部署完成后，`<target>/app` 是一份提交快照，运行期只使用该目录内的代码、证书、连接器配置与数据，不挂载、不引用开发工作区。

| 维度 | 开发栈（`dev-up.sh` / `e2e.sh` / 开发工作区） | 开发内置演示（`scripts/demo-up.sh`） | 人工验收环境（`scripts/demo.sh deploy`） |
| --- | --- | --- | --- |
| 代码来源 | 开发工作区（可随时改动） | 开发工作区 | `<target>/app` 提交快照（默认 `main`） |
| Compose 项目 / 网络 | `feedstock` / `feedstock` | `feedstock` / `feedstock` | `feedstock-demo` / `feedstock-demo`（可用 `--project-name` 改） |
| 宿主机端口 | 8443 / 9443,9444（MCP 9445,9446） | 8443 / 9443,9444（MCP 9445,9446） | **8543 / 9543,9544（MCP 9545,9546）** |
| 镜像 | `feedstock-center:local`、`feedstock-embedding:local` | 同开发栈 | `feedstock-demo-center:<sha>`、`feedstock-demo-embedding:<sha>`、`feedstock-demo-connector:<sha>` |
| 数据卷 | `feedstock_pgdata`、`feedstock_center-data` | 同开发栈 | `feedstock-demo_pgdata`、`feedstock-demo_center-data` |
| 连接器 | 本机 Go 进程（E2E 临时，非容器） | 容器 `feedstock-dev-demo-connector-zhangwei/wangqiang`（Go 两二进制 + 最小运行镜像，host 网络） | 容器 `feedstock-demo-connector-zhangwei/wangqiang`（快照 `docker/connector.Dockerfile` 构建的 Go 连接器镜像，host 网络） |
| 运行期文件 | `<repo>/tmp/` | `<repo>/tmp/`（含 `certs`、`demo`） | `<target>/app/tmp/`（含 `certs`、`demo`、`compose.env`） |
| 测试 CA | `docker/certs/test-ca.crt`（固定） | 同左 | 同左（同一张 CA，指纹不变） |

- 连接器构建：开发内置演示要求宿主机 Go 工具链（构建 `tmp/connector-binaries/`），连接器容器由最小运行镜像承载 Go 二进制（`CONNECTOR_RUNTIME_IMAGE` > `RUNTIME_IMAGE` > `debian:bookworm-slim`）；独立部署不要求宿主机 Go/Node，在 Docker 构建阶段用快照内 `docker/connector.Dockerfile` 编译两二进制并生成连接器镜像（默认 `<project>-connector:<短提交>`，可由 `CONNECTOR_IMAGE` 覆盖；镜像已存在则复用；需要构建网络与 Go 模块源，可用 `CONNECTOR_BUILD_IMAGE`/`CONNECTOR_RUNTIME_IMAGE`/`RUNTIME_IMAGE`/`CONNECTOR_GO_DOWNLOAD_URL`/`GO_DOWNLOAD_URL`/`GOPROXY`/`GOSUMDB` 等覆盖；构建日志写入 `app/tmp/logs/connector-image-build.log`）。

因此：

- 开发里重新构建 `feedstock-center:local`、跑 `e2e.sh`（会重置 `feedstock` 项目的卷）、`dev-down --volumes`、切分支/改代码，**都不会触碰**独立演示的容器、镜像、卷、网络、端口和快照。
- 独立演示与开发栈可以**同时运行**：开发用 8443/9443,9444 与 MCP 9445,9446，演示用 8543/9543,9544 与 MCP 9545,9546。
- Windows 上已安装的固定测试 CA 对两者都有效，**不需要重新安装**；只是访问地址/端口不同（`https://localhost:8543/`）。
- 目标目录可直接整体保留/搬移（同机）；不要放进开发仓库里（脚本会拒绝）。

## 3. 目标目录结构

```text
<target-dir>/
  app/                    # 提交快照（代码、docker/、scripts/、docs/、docker/certs/test-ca.crt 等）
    tmp/                  # 运行期：certs、compose.env(0600)、demo 配置/存储/摘要/截图、日志
  deploy.env              # 本部署的非秘密配置（项目/端口/镜像/连接器前缀/版本）
  demo.sh                 # 唯一管理脚本（本仓库 scripts/demo.sh 的副本；--help 给出地址/账号/命令）
  DEPLOY-INFO.md          # 简要部署信息（地址/账号/版本/隔离标识/更新说明）
  .deploy/manifest        # 部署元数据（版本、时间、端口、镜像、CA 指纹）
```

> 注意：`app/tmp/` 含连接器凭据、JWT 密钥、初始密码与演示数据，仅限本机，不要外传/提交。

## 4. 日常管理（都在 `./demo.sh`）

```bash
cd tmp/acceptance/feedstock-demo
./demo.sh --help          # 先看帮助：当前访问地址、账号、版本、命令
./demo.sh info            # 只输出访问地址与演示账号
./demo.sh eval            # 语义召回率评测（Recall@1/3/5/10、nDCG@10、反例 + 参数扫描；见 docs/semantic-recall.md）
./demo.sh status          # 健康检查 + 容器状态
./demo.sh up              # 重置演示数据并重启（约 1–2 分钟）
./demo.sh down            # 停止（保留数据卷）
./demo.sh down --volumes --purge   # 停止并清理数据/运行期文件
./demo.sh logs --service center --lines 100
./demo.sh windows         # 检查/安装 Windows 测试 CA 与端口（WSL 内调用 PowerShell）
```

- 语义召回率评测：`./demo.sh eval`（纯 live API；56 正例 + 4 反例；8 通道加权 RRF 与查询参数扫描；实测基线见 [semantic-recall.md](semantic-recall.md) §5；真实语料替换查询集后重跑）。
- 演示栈/连接器容器均设置 `restart: unless-stopped`；WSL/Docker 重启后会自动拉起（前提是目标目录仍在、镜像/卷仍在）。
- 重新演示一遍：`./demo.sh up`（重置数据；固定测试 CA 不变，Windows 无需重装信任）。
- 只重启不重置：`docker restart feedstock-demo-center-1` 等；但不要手工拼装数据；需要干净数据时直接用 `./demo.sh up`。
- 不要在演示目录运行 `app/scripts/e2e.sh`：E2E 默认面向开发栈（Compose 项目 `feedstock`、8443/9443,9444）并会重置其数据；演示部署应保持只读，E2E 请在开发工作区运行。

### 4.1 本地 MCP

独立演示的两个连接器 MCP 地址为 `http://127.0.0.1:9545/mcp`（张伟）与 `http://127.0.0.1:9546/mcp`（王强）；PAT 文件分别为 `app/tmp/demo/zhangwei/secrets/pat.txt`、`app/tmp/demo/wangqiang/secrets/pat.txt`（`demo-info.json` 也提供 `mcp_url`/`pat_file`）。两个连接器的宿主数据目录（工作根）分别为 `app/tmp/demo/zhangwei` 与 `app/tmp/demo/wangqiang`；`feedstock_get_ingest_work_root` 返回该宿主目录（演示 raw `serve` 数据目录即工作根，不返回 `/data`），可直接作为宿主机 `feedstock-connector-agent --work-root <工作根> validate|ingest|download` 的选择。客户端配置示例与说明见 [demo.md](demo.md) 第 3.1 节；PAT 不要写入日志/仓库。

## 5. 更新与重部署

开发继续迭代后，把新提交合入 `main`（或指定其他 ref），然后重新部署：

```bash
bash scripts/demo.sh deploy --dir tmp/acceptance
```

- 新部署会先停止旧演示栈（连接器 + Compose + 卷）并**重置演示数据**，再替换 `app/` 快照、重建镜像（新标签 `<project>-center:<sha>`、`<project>-embedding:<sha>` 与 `<project>-connector:<sha>`）、重新灌数据；期间演示有短暂中断。
- 旧镜像/旧快照不会自动删除；如需回滚，用旧提交重新执行 `--ref <old-sha>`（会再次重置数据），或切回之前保留的目录。
- 需要不中断切换时，用第 1.2 节示例：部署到新目录 + 新端口/项目名，验证后再停旧目录。
- 演示数据不保留（每次重部署重置）；需要保留现场时请勿重部署，或自行备份 `app/tmp`（MVP 无正式备份/恢复能力）。

## 6. Windows 访问与证书

- 固定测试 CA 已由 Windows 引导脚本安装到当前 Windows 用户；**CA 指纹不变，无需重装**。WSL2 会把演示端口转发到 Windows `localhost`。
- 在 WSL 中推荐直接运行 `./demo.sh windows`（会自动带上当前部署端口，如 8543/9543,9544；内部调用 `app/scripts/windows-demo-setup.ps1`，等价于 PowerShell 命令）：
  ```bash
  cd tmp/acceptance/feedstock-demo
  ./demo.sh windows
  ./demo.sh windows --print   # 只打印等价 PowerShell 命令
  ./demo.sh windows --remove  # 卸载测试 CA / portproxy
  ```
  预期输出：`[ok] test CA already trusted`、`HTTPS center trusted (https://localhost:8543/api/v1/health -> 200)`、`HTTPS connector :9543/:9544 trusted`。
- 也可在 Windows PowerShell 手动运行（直接调用部署目录的脚本并带端口）：
  ```powershell
  powershell -NoProfile -ExecutionPolicy Bypass -Command "& '\\wsl.localhost\Ubuntu-22.04\home\lightning\work\feedstock\tmp\acceptance\feedstock-demo\app\scripts\windows-demo-setup.ps1' -CenterPort 8543 -ConnectorPorts 9543,9544"
  ```
- 浏览器打开 **`https://localhost:8543/`**；如果 Chrome/Edge 之前打开过旧页面/旧端口，请完全退出并重启浏览器。
- 换到别的 Windows 机器：先跑上面的 Windows 引导（安装同一测试 CA），再重启浏览器。
- 用 `curl.exe` 手动测试时，因测试 CA 无 CRL/OCSP，Schannel 可能报 `CRYPT_E_NO_REVOCATION_CHECK`，加 `--ssl-no-revoke`；浏览器与引导脚本不受影响。

## 7. 与开发环境同时运行

```bash
# 开发：默认端口 8443/9443,9444（MCP 9445,9446），Compose 项目 feedstock
cd <仓库根目录>
bash scripts/demo-up.sh          # 开发内置演示（8443/9443,9444，MCP 9445,9446；连接器 feedstock-dev-demo-connector-*）
bash scripts/e2e.sh              # 全量验收（重置 feedstock 项目数据；不影响独立演示）
bash scripts/dev-up.sh           # 开发栈
bash scripts/dev-down.sh --volumes

# 独立演示：8543/9543,9544（MCP 9545,9546），Compose 项目 feedstock-demo，始终独立运行
tmp/acceptance/feedstock-demo/demo.sh status
```

- 开发内置演示与开发栈**不能同时**使用同一组端口/Compose 项目（原有设计）；独立演示不受此限制。
- 若开发需要临时改端口，可 `CENTER_PORT=... bash scripts/dev-up.sh`（或 `DEMO_CONNECTOR_PORTS`/`DEMO_CONNECTOR_MCP_PORTS`），但 E2E 默认使用 8443/9443,9444（MCP 9445,9446），独立演示已避开这些端口。

## 8. 故障排查

| 现象 | 排查/处理 |
| --- | --- |
| 目标目录非空报错 | 确认是否已有演示部署（有 `deploy.env` 会原地更新）；否则换空目录或 `--force` |
| 端口被占用 | `demo.sh deploy` 会检查 `8543/9543,9544` 与 MCP `9545,9546`；被占用时换 `--center-port/--connector-ports/--connector-mcp-ports`，或停止占用者（开发栈默认 8443/9443,9444 与 MCP 9445,9446） |
| 中心不健康 | `./demo.sh status`、`./demo.sh logs --service center --lines 100`；确认 Docker/WSL 正常、目标目录仍在；`./demo.sh up` 重置 |
| 连接器离线/下载失败 | `docker ps \| grep feedstock-demo-connector`；`./demo.sh logs --service connector-zhangwei --lines 100`；`./demo.sh windows` 确认端口/CA；`./demo.sh up` 重置 |
| 连接器镜像构建失败 | 独立部署在 Docker 构建期编译 Go 两二进制：检查构建网络/Go 下载源/模块源（`CONNECTOR_BUILD_IMAGE`/`RUNTIME_IMAGE`/`CONNECTOR_GO_DOWNLOAD_URL`/`GOPROXY`/`GOSUMDB`），或通过 `CONNECTOR_IMAGE` 复用已有连接器镜像；开发内置演示需先 `bash scripts/setup-env.sh` 准备 Go 工具链并成功运行 `scripts/build-connector-binaries.sh` |
| Chrome 证书错误/下载 network.error | 完全重启浏览器；`./demo.sh windows`；确认访问的是 `https://localhost:8543/`（不是 8443，也不是 WSL IP） |
| 重新部署后数据变了 | 正常：重部署会重置演示数据；需要保留数据请勿重部署 |
| 部署目录能删吗 | 先 `./demo.sh down --volumes --purge`，再删目录；否则容器/卷/连接器可能残留（`docker rm -f feedstock-demo-connector-*`、`docker compose -p feedstock-demo down -v`） |

## 9. 限制与生产边界

- 仅单机 Docker Compose 部署；不提供高可用/多副本/零中断切换/备份恢复；重部署会重置数据。
- 使用仓库固定**测试 CA**（`docker/certs/test-ca.crt`）与合成演示数据、固定演示密码；仅用于本机演示。
- 目标目录快照来自已提交 git 内容，不自动跟随开发工作区；更新需显式重部署。
- 生产部署（组织正式 CA、NAT/内外网、SAN、多机等）不在本流程范围；已确认事项见 [backlog.md](backlog.md)「生产部署与网络（MVP 后）」。
