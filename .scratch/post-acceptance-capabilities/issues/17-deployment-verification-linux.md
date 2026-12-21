Status: done
Type: task
Area: deployment
Blocked by: 14, 16
Write scope: `tests/deploy/**`, `scripts/e2e-installers.sh`（名称可按仓库约定调整）

# 17 部署验证与回归（Linux 自动化）

## 背景

中心安装器、证书签发和连接器 setup/包需要一次端到端真实安装验证，证明不是单测通过但装不起来。验证必须与开发栈、人工验收栈隔离。

## 范围

- 增加 Linux 自动化验证（脚本/测试）：
  - 在临时目录用独立 Compose 项目、独立端口、独立数据卷运行中心安装器；验证：安装成功、健康检查、独立 env/证书权限、center 证书 SAN、CA 指纹、公开 CA 下载接口、初始密码文件权限且不打印明文、连接器证书签发启用/禁用行为；
  - 可重复运行：第二次运行/升级不丢失数据卷；停止/清理不残留容器/网络/卷（按参数保留数据除外）；
  - 使用任务 16 的 Linux 包对上述中心执行：解压、`setup`（非交互或伪终端，覆盖从中心下载 CA 并核对指纹/或显式 CA 文件）、生成配置、`serve`、中心看到 online、`ingest` 一个 L1 夹具、取票并从连接器下载校验 hash；验证 Windows 构建产物存在但不把它当 Linux 包运行；
  - 检查安装器/setup/serve 日志与配置输出无 secret 命中；不输出用户密码/PAT/凭据。
- 不使用/不修改 `tmp/acceptance/feedstock-demo`、不重置开发栈数据；如果环境已有开发栈占用端口，脚本应使用独立端口或明确报错。
- 记录命令、结果、环境/版本、临时资源和清理状态到 issue；失败时提供脱敏诊断（不要输出 secret）。
- 不修改产品实现；发现缺陷时在本 issue 记录并回到对应任务修复，不要用验证脚本掩盖。

## 验收

- 统一验证脚本可重复执行并通过；覆盖安装、健康、证书、setup、接入、取数、日志脱敏和清理。
- 未启用证书签发时中心仍可安装并正确拒绝签发；组织 CA/自签模式至少各验证一种（可自动化范围内）。
- 不留下运行中的临时 stack/volume；失败路径有明确退出码与脱敏诊断。

## 验证

- 运行新增验证脚本并将结果写入 issue；如耗时较长，保留关键命令行与脱敏摘要。

## Comments

### 交付信息

- 分支：`t17-deploy-verification`
- 实现提交：`2e729dc`（`test(deploy): 新增 Linux 中心安装器与连接器端到端部署验证`）；集成合并 `cb82eea`（`git merge integration/post-acceptance-capabilities --no-edit`，合入任务 03 `d12d10f`，无冲突）；本交付记录随后单独提交。
- 改动范围：
  - `scripts/e2e-installers.sh`（新增，统一入口：前置/隔离/包构建/清理/残留与开发栈保持校验）
  - `tests/deploy/run_deploy_verification.py`（新增：20 个端到端用例与敏感扫描）
  - `tests/deploy/deploy_helpers.py`（新增：env 解析、证书/指纹/链校验、脱敏、扫描与 zip 检查辅助）
  - `tests/deploy/README.md`（新增：验证矩阵、前置条件、隔离/清理、已知边界）
  - 本 issue 记录
- 未改：产品实现（`scripts/install-center.sh`、`scripts/package-center.sh`、`scripts/gen-certs.sh`、`scripts/package-connector.sh`、`src/**`、`docker/**` 等）、`docs/` 共享入口、`scripts/e2e.sh`、`scripts/lib.sh`、人工验收环境 `tmp/acceptance/feedstock-demo` 与开发栈数据。未新增运行时依赖（Python 标准库 + 仓库已有 `docker`/`openssl`/`curl`/`tar`/`git` 等）。

### 命令、前置条件与隔离

```bash
source tmp/toolchain/env.sh
bash scripts/e2e-installers.sh          # 完整验证；默认清理
bash scripts/e2e-installers.sh --help   # 全部选项
```

- 环境：Linux、Docker 29.7.2、Docker Compose v5.5.0、OpenSSL 3.0.2、Python 3.10.12、Node（连接器包构建/运行时 v22.22.2）。
- 默认隔离：Compose 项目/网络 `feedstock-eval-17`、中心 `https://127.0.0.2:9143`、连接器 `127.0.0.1:9644`、独立数据卷 `<project>_pgdata`/`<project>_center-data`、独立镜像 `<project>-center:<version>`/`<project>-embedding:<version>`、工作目录 `tmp/deploy-e2e/run-<UTC>-<pid>`。
- 端口：脚本拒绝保留/常用端口 `8443/8543/9043/9243/9443/9543/9643`；本机 9643 被其他进程占用，故连接器默认使用 9644（`--center-port`/`--connector-port` 可覆盖）。启动前检查端口与项目遗留资源；遗留资源需 `--reset-stale` 显式清理（仅本项目容器/网络/卷/镜像），否则报错且不继续。
- 发布包策略：中心发布包每次从当前 `HEAD` 构建到本次工作目录（`scripts/package-center.sh`）；连接器包优先复用 `tmp/connector-package/` 中与 `HEAD` 的 `src/connector` 一致的产物（包内 `BUILD-INFO.json` commit 校验），缺失/过期或 `--rebuild-connector` 时运行 `scripts/package-connector.sh`；`--no-build` 复用已有包，缺包直接失败。
- 错误路径与清理：退出码 `0` 全通过；`1` 验证/清理/残留/保持校验失败；`2` 前置、参数或包构建失败；默认结束清理临时栈/卷/网络/镜像/工作目录并校验端口空闲与开发栈/人工验收栈状态；`--keep-work` 保留现场用于排查（不自动清理）。

### 验证结果（20/20 通过）

在合并任务 03 后的 `cb82eeaf8` 上完整实跑：`run_id=ee18f55f`，**20 通过 / 0 失败**，耗时 36.6s（含中心镜像构建 19.5s；缓存命中）。同一脚本另实跑 `--no-build`（20/20，36.0s）与 `--reset-stale` 清理旧调试栈后运行（20/20），均退出 0。

产物与环境（非秘密）：

| 项 | 值 |
| --- | --- |
| 中心发布包 | `feedstock-center-cb82eeaf8.tar.gz`（5,890,253 字节，sha256 `3b78751f18c7a210b285fa40c9bb62d08e49d4e817ce3445cc21850a553d8ad3`；`built` 时间戳导致每次重建 sha 变化） |
| 连接器 Linux 包 | `tmp/connector-package/feedstock-connector-linux-x86_64.tar.gz`（43,996,502 字节，sha256 `c75a711bc2b2e56aa244206452f5aa548eae404c30cf26c8d3b1d5b341d5823d`；`BUILD-INFO` commit `6de1c6455601`，与当前 HEAD 的 `src/connector` 无 diff；Node v22.22.2） |
| 连接器 Windows 包 | `tmp/connector-package/feedstock-connector-windows-x64.zip`（33,295,935 字节，sha256 `de7f60379d0b0149ba5d3511e9e557f806565d5bd0aef5e7d2e5b865568cd038`；30 条目；zip 完整性/必需项/禁止项检查通过，**未在 Linux 运行**） |

用例与脱敏证据：

| 用例 | 结果与证据 |
| --- | --- |
| 0.1 预检 | 发布包、Linux/Windows 连接器包存在；Windows zip 结构与哈希检查；连接器包基于当前 `src/connector`；端口 9143/9644 空闲、无 `feedstock-eval-17` 残留 |
| 1.1 端口占用错误路径 | 占用随机端口后安装器非零退出（rc=1），stderr：`ERROR: 宿主机端口 <port> 已被占用；请改用空闲端口（--port）或先停止占用进程`；未创建项目资源；无敏感模式命中 |
| 1.2 发布包安装 | 从发布包解压后非交互 `--build` 安装：自签部署 CA、启用签发、健康通过；输出与日志无秘密 |
| 1.3 布局/权限/隔离 | `center.env` 0600、`install.env` 0644、`install-info.txt` 0644、`center.sh` 0755；证书目录 0750、`ca.crt`/`center.crt` 0644、`center.key`/`ca.key` 0640 且属组 `HOST_GID`；项目/网络/卷/镜像标签均为 `feedstock-eval-17`，未使用保留名/端口；`center.env` 未写入初始密码明文 |
| 1.4 健康/证书/CA | `https://127.0.0.2:9143/api/v1/health` 200 `{"status":"ok"}`；中心 SAN 含 `DNS:localhost`、`IP:127.0.0.1`、`IP:127.0.0.2`；`openssl verify -CAfile ca.crt -verify_hostname localhost -verify_ip 127.0.0.2 center.crt` OK；CA subject 为 `CN = feedstock Deployment CA`（非测试 CA）、`CA:TRUE`；CA 指纹本地独立重算与 `install.env`/`install-info.txt`/`center.sh ca` 一致 |
| 1.5 `/api/v1/ca` | 无认证 200；`Content-Type: application/pem-certificate-chain`、`Cache-Control: no-store`；`X-Feedstock-CA-SHA256` 与响应体首张证书指纹一致且等于 CA 指纹；响应体无 `PRIVATE KEY`；`center.sh ca/info/status` 与安装/容器日志已采集 |
| 1.6 初始密码 | `read-password` 与容器 `/data/admin-initial-password` 哈希一致；容器文件权限 600；安装输出、`install-info.txt`、`install.env`、安装日志、容器日志、`center.sh` 输出均无明文密码 |
| 1.7 启用签发挂载 | `docker inspect`：`/certs/deploy-ca.key`、`/certs/deploy-ca.crt`、`/certs/center.key`、`/certs/ca.crt` 均 `RW=false`；容器内可读且不可写、不存在 `/certs/ca.key`；`CONNECTOR_CA_CERT_FILE=/certs/deploy-ca.crt`、`CONNECTOR_CA_KEY_FILE=/certs/deploy-ca.key`；`serve --config-check` 通过 |
| 1.8 管理员与 alice | 初始密码登录 `password_change_required=true`；改密后旧密码 401、新密码登录成功；创建普通用户 `alice`（`is_admin=false`）作为数据源账户 |
| 2.1 连接器包入口 | Linux 包 `--help` 列出 setup/serve/ingest；`--version`、`setup --help`（含 `--non-interactive`/`--ca-fingerprint`/`--new-password-file`/`--pat-file`/`serve --config`）；Windows 包仅结构检查 |
| 2.2 CA 指纹错误路径 | `setup --ca-fingerprint <错误值>` 非零退出，诊断 `CA 指纹不匹配...已中止`；未写 `connector.json`/PAT，未在中心创建连接器；输出无密码/token/私钥 |
| 2.3 非交互 setup | 从 `/api/v1/ca` 下载 CA 并以 `--ca-fingerprint` 核对；alice 登录强制改密后创建命名 PAT 与连接器并自动申请证书；`connector.json`/`secrets/*` 权限 0600、`secrets/` 与 `storage/` 0700；`connector.json` 含连接器凭据但**不含 PAT/密码/私钥/原文标记**；PAT 仅在 `secrets/pat.txt`；TLS 证书链到部署 CA、SAN 为 `dns:localhost`/`ip:127.0.0.1`、EKU serverAuth、私钥匹配；连接器 owner 为 alice；存在 `connector.certificate_issue` allow 审计；alice 新密码生效、旧初始密码失效、PAT 可用 |
| 2.4 serve | 包内 `serve` 启动后中心 `online=true`；`fetch_url=https://localhost:9644/v1/files/content`、`software_version=0.1.0`、`last_seen_at` 存在；心跳到达 |
| 2.5 ingest + 检索/详情 | 包内 `ingest --pat-file` 提交 L1 夹具（含唯一原文标记）→ `status=created`；alice PAT keyword 检索命中项目（owner=alice、L1、`access_summary=direct`、`connector_online=true`）；项目详情 owner=alice、`project_max_classification=L1`、文件 hash/密级/`access_status=owner` 正确 |
| 2.6 ticket + 下载 | `fetch-ticket` 返回 `fst_` 票据（`file_hash` 与夹具一致）；直连连接器下载 200：字节与夹具一致、SHA-256 一致、`X-Feedstock-Content-Hash` 一致、`Content-Type: application/octet-stream`、`Content-Disposition` attachment + `filename*`、`Content-Length` 正确、CORS `Access-Control-Allow-Origin` 等于中心 origin |
| 2.7 停止 serve | SIGTERM 优雅停止、进程退出、9644 空闲、`connector.pid` 清理、serve 日志已采集且无秘密 |
| 3.1 同目录重跑（`--issuance off --no-build`） | 退出 0；`_pgdata`/`_center-data` CreatedAt 不变；初始密码文件哈希不变；admin/alice 新密码、alice PAT、连接器、项目/文件/`file_id` 均保留；CA 内容/指纹不变。未断言 center 容器 ID 不变（单文件 bind mount 会重建 center） |
| 3.2 禁用签发 | `compose.ca-only.generated.yaml` 生成；宿主机 `ca.key` 0600；容器内无 `/certs/deploy-ca.key` 与 `/certs/ca.key`、`/certs/ca.crt` 只读、`CONNECTOR_CA_KEY_FILE` 为空；`/api/v1/ca` 仍 200 且指纹一致；签发接口返回 `503 connector.certificate_unavailable` 且无 `certificate_pem`；`install-info.txt`/`center.sh info` 显示未启用 |
| 4.1 组织 CA 切换（`org-ca`） | 生成独立组织 CA（`CN=feedstock Org Eval CA`）后以 `--tls-mode org-ca --ca-cert --ca-key --issuance off --no-build` 切换成功；运行时 `ca.crt` 与组织 CA 字节一致、CA 指纹切换；中心证书由组织 CA 签发且 SAN 正确（`openssl verify` 通过）；`/api/v1/ca` 返回组织 CA；数据卷/初始密码/管理员/alice/PAT/项目/连接器全部保留；CA 私钥不挂载；签发仍返回 503 |
| 5.1 敏感扫描 | 先跑扫描器自检（合成探针覆盖全部已知秘密类别与 `fspat_`/`fsc_`/`fst_`/JWT/私钥模式，并验证 `connector.json` 例外模式）；再扫描 **49 个目标**（安装器/错误路径/setup/serve/ingest 输出与失败诊断、安装日志、容器日志、`install-info.txt`、`install.env`、`center.sh` 输出、`connector.json`）；已知秘密 11 条（JWT 1、DB 口令 1、密码 4、PAT 1、连接器凭据 1、ticket 1、原文标记 2）+ 5 类兜底模式 → **0 命中**；`connector.json` 仅允许自身 `fsc_` 凭据，另断言不含 PAT/密码/私钥/原文标记 |

敏感扫描不扫描按设计必须含秘密的文件：`center.env`、`app/tmp/certs/*.key`、连接器 `secrets/*`；`connector.json` 的 `credential` 属设计允许并由专门断言约束。`read-password` stdout 与容器密码文件内容不进入捕获/扫描目标。

### 重复运行、升级与清理状态

- 同目录重跑与组织 CA 切换均保留数据卷、管理员/用户密码、PAT、连接器、项目与文件；重跑/切换后 CA 与禁用签发行为符合任务 12/14 契约。
- 默认清理：结束后无 `feedstock-eval-17` 容器/网络/卷/镜像（`docker ps -a`/`volume ls`/`network ls`/`images` 均无），9143/9644 空闲，工作目录已删除；`--keep-work` 路径经人工清理后亦无残留。
- 开发栈/人工验收栈保持：验证前后 `feedstock-center-1`、`feedstock-db-1`、`feedstock-embedding-1`、`feedstock-demo-center-1`、`feedstock-demo-db-1`、`feedstock-demo-embedding-1` 均 `Up ... (healthy)`，`feedstock-demo-connector-wangqiang/zhangwei` 仍运行；脚本未调用 `e2e.sh`/`dev-up.sh`/`demo*.sh`，未修改 `tmp/acceptance/feedstock-demo` 或开发栈数据。
- 保留的构建产物：`tmp/center-package/`、`tmp/connector-package/`（gitignore，未提交，供重复运行/任务 18/19 复用）；验证日志 `tmp/deploy-e2e/run-final-merged.log`（gitignore，无秘密）。

### 发现的产品问题

- 无。20 项端到端验证全部通过，未发现安装器、证书签发、连接器 setup/serve/ingest、取票下载或脱敏缺陷；未修改产品实现、未用脚本绕过或放宽断言。
- 非缺陷观察：同目录重跑/切换组织 CA 时安装器按设计重建 center 容器以加载证书；同机 loopback 自动签发路径（`public_fetch_url=https://localhost:9644/...`）正常；本机 9643 被其他进程占用，默认连接器端口改为 9644 以避免冲突。

### 给任务 19 的门禁接入要点

- 建议分项命令：`bash scripts/e2e-installers.sh`（完整，默认清理）；可选 `--no-build` 复用包、`--reset-stale` 清理本项目遗留、`--keep-work` 保留现场。前置：Linux + Docker/Compose、9143/9644 空闲、Docker 镜像构建缓存（首次或重建中心镜像）；连接器包缺失时需 Node 运行时缓存/网络（或先 `scripts/package-connector.sh`）。
- 耗时：缓存命中约 36–40s（中心镜像构建约 20s；其余约 17s）；冷构建取决于 Docker/网络。它不重置开发栈，不应并入 `scripts/e2e.sh` 的默认重置流程；可作为独立分项门禁/人工验收前检查。
- 文档接入：在 `docs/deployment.md` 第 8.4 节增加分项命令、`docs/acceptance-record.md` 记录本次 Linux 自动化验证与 Windows 人工验收未完成状态、`docs/design/acceptance.md` 部署层级引用；`tests/deploy/README.md` 可作为细节入口链接（未改共享索引）。
- Windows 实机、Windows 证书存储与 `.cmd`/PowerShell 入口仍需任务 18；本任务只验证 Windows 构建产物存在、结构与哈希，不把它当 Linux 包运行。
- 脚本使用独立项目/端口/卷/目录，不依赖任务 03 MCP 测试或任务 18；合并任务 03 后已复测通过（本次最终运行即基于合并后 HEAD）。

### 遗留 / 风险

- 仅 Linux 自动化；Windows 实机（任务 18）、系统信任安装成功路径（root/免密 sudo）、交互式 TTY setup、组织 CA 无 CA 私钥的预签中心证书路径（任务 14 已覆盖）不在本脚本范围；本脚本 org-ca 场景为“组织 CA 证书 + 私钥 + 关闭签发”。
- 首次运行依赖中心/embedding 镜像构建来源与连接器包构建（Node 运行时缓存/网络）；离线环境需已有镜像与包（`--no-build`）。
- 端口/项目可参数化；若 9143/9644 被其他进程占用，脚本在启动前报错且不产生副作用；遗留项目资源需 `--reset-stale`。
- `--keep-work` 保留临时栈/目录，需按输出提示手动清理；默认路径自动清理并校验残留与栈保持。
- 连接器包复用按“包内 commit 与 HEAD 的 `src/connector` 无 diff”判定；连接器构建输入之外变更不影响复用，若需强制重建用 `--rebuild-connector`。
- 中心发布包 sha256 随构建时间戳变化；依赖包哈希的记录以实际运行产物为准。
