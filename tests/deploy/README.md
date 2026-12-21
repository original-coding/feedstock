# 部署验证与回归（Linux 自动化）

本目录承载中心 Linux 安装器与连接器 Linux 安装包的端到端真实部署验证，由 [`scripts/e2e-installers.sh`](../../scripts/e2e-installers.sh) 统一驱动；Linux 离线镜像安装/更新包（中心容器 + 连接器容器）由 [`scripts/e2e-offline-packages.sh`](../../scripts/e2e-offline-packages.sh) 驱动，脚本为 `run_offline_package_verification.py`。验证在临时目录、独立 Compose 项目/网络/端口与安装目录 `data/` 持久化目录中从发布包真实安装，不触碰开发栈（`feedstock`）与人工验收环境（`tmp/acceptance/feedstock-demo`），结束后默认清理全部临时资源。

相关文档：[中心安装器与发布包](../../docs/center-install.md) · [连接器终端配置](../../docs/connector-setup.md) · [部署与验收手册](../../docs/deployment.md) · [部署 CA 与连接器证书签发 ADR](../../docs/adr/0011-deployment-ca-and-connector-enrollment.md) · [连接器包说明](../../src/connector/README.md)

## 运行

```bash
source tmp/toolchain/env.sh          # 如尚未加载工具链（连接器包构建会用到 Node）
bash scripts/e2e-installers.sh       # 安装器/独立连接器包验证（默认清理）
bash scripts/e2e-installers.sh --help
bash scripts/e2e-offline-packages.sh # 离线安装/更新包验证（默认清理）
bash scripts/e2e-offline-packages.sh --help
```

- 退出码：`0` 全部通过且清理完成；`1` 验证失败或清理/残留/保持校验失败；`2` 前置、参数或发布包构建失败。
- 失败时只输出脱敏诊断（类别/数量或已替换秘密的日志末尾）；加 `--keep-work` 可保留工作目录与临时中心栈用于排查（不自动清理）。
- 默认参数：Compose 项目/网络 `feedstock-eval-17`、中心 `https://127.0.0.2:9143`、连接器 `127.0.0.1:9644`。端口 `8443/8543/9043/9243/9443/9543/9643` 为保留/其他栈常用端口，脚本会拒绝使用；启动前检查目标端口与项目资源是否空闲，有残留时需显式 `--reset-stale` 清理（仅清理本项目资源）或换参数。
- 选项：`--no-build`（复用已有 `tmp/center-package/*.tar.gz` 与 `tmp/connector-package/*`）、`--rebuild-connector`、`--keep-work`、`--reset-stale`、`--project`、`--center-port`、`--connector-port`、`--work-dir`。
- 离线包脚本选项：`--no-build`/`--reuse-packages` 跳过打包与镜像构建，复用 `tmp/center-package-offline/feedstock-center-<HEAD>-linux-<arch>.tar.gz` 与 `tmp/connector-container-package/feedstock-connector-<HEAD>-linux-<arch>.tar.gz`；`--center-package`/`--connector-package` 可指定已有包路径；`--reuse-images` 仅在重新打包时跳过 Docker 镜像构建。`e2e-installers.sh --no-build` 只复用源码/独立连接器包，中心首次安装仍从源码包构建镜像；需要跳过镜像构建时使用离线包流程。
- 默认行为：中心发布包每次从当前 `HEAD` 构建到本次工作目录；连接器包在 `tmp/connector-package/` 缺失，或包内 `BUILD-INFO.json` 的 commit 与当前 `HEAD` 的 `src/connector` 不一致时重新构建（`scripts/package-connector.sh`），否则复用并校验一致性。验证要求连接器包基于当前集成代码；`--no-build` 要求现有包已存在且 `src/connector` 与其 commit 一致。
- 首次运行需要构建中心/embedding 镜像（依赖 Docker 构建缓存/网络）；连接器包缺失时的构建依赖 Node 运行时缓存或网络，失败会非零退出，不会省略 Windows 包。

## 前置条件

| 依赖 | 说明 |
| --- | --- |
| Linux + Docker 29+（`docker compose` 插件） | 当前用户可访问 Docker daemon；中心/embedding 构建来源与 `docs/deployment.md` 一致 |
| `openssl`、`curl`、`tar`、`sha256sum`、`python3`、`git`、`awk`、`grep`、`find`、`sort` | `git` 用于从 `HEAD` 生成中心发布包与校验连接器包 commit；Python 仅用标准库 |
| 空闲端口 | 默认 `9143`（中心）与 `9644`（连接器）；与开发栈/人工验收栈及其他临时栈隔离 |
| 磁盘/内存 | 与 `docs/deployment.md` 一致；一次只运行一套临时中心栈 |
| 开发栈/人工验收栈 | 可选；若运行中，脚本验证前后均保持运行且健康状态不降级（不修改其数据/配置） |

## 验证矩阵

| 用例 | 验证内容 |
| --- | --- |
| 0.1 预检 | 中心发布包、Linux/Windows 连接器包存在；Windows zip 完整性/必需条目；连接器包基于当前 `src/connector`；端口空闲、无本项目残留 |
| 1.1 端口占用错误路径 | 安装端口被占用时安装器非零退出、诊断说明端口占用、不创建项目资源、无敏感模式命中 |
| 1.2 发布包安装 | 从 `scripts/package-center.sh` 产物非交互安装：独立目录、`--build`、自签部署 CA、启用签发、健康检查 |
| 1.3 布局/隔离/权限 | `center.env` 0600、`install.env` 0644、`install-info.txt` 0644、`center.sh` 0755；证书目录 0750、证书 0644、私钥 0640 且属组 `HOST_GID`；独立项目/网络/数据目录/镜像，不使用保留栈名/端口 |
| 1.4 健康与证书 | 健康检查经访问主机（`127.0.0.2`）且校验 CA；中心证书 SAN 含 `localhost`、`127.0.0.1`、访问主机；`openssl verify` 通过；CA 为部署独占 CA（非测试 CA）且指纹本地独立重算并与 `install.env`/`install-info.txt` 一致 |
| 1.5 `/api/v1/ca` | 无认证 200、`application/pem-certificate-chain`、`Cache-Control: no-store`、`X-Feedstock-CA-SHA256` 与响应体首张证书指纹一致、无 `PRIVATE KEY`；`center.sh ca/info/status` 与安装日志/容器日志采集 |
| 1.6 初始密码 | `/data/admin-initial-password` 权限 600；`center.sh read-password` 与容器内文件一致；安装输出/日志/`install-info.txt`/`install.env`/`center.sh` 输出无明文 |
| 1.7 启用签发挂载 | `docker inspect` 确认 `/certs/deploy-ca.key`、`/certs/deploy-ca.crt`、`/certs/center.key` 等只读挂载；容器内可读且不可写；`CONNECTOR_CA_*` 注入正确；`serve --config-check` 通过 |
| 1.8 管理员与数据源账户 | 初始密码登录要求改密；改密后旧密码失效、新密码登录成功；创建普通用户 `alice`（`is_admin=false`）作为连接器所属数据源账户 |
| 2.1 连接器包入口 | 解压 Linux 包并运行 `--help`/`--version`/`setup --help`（列出 setup/serve/ingest、`--non-interactive`、`--ca-fingerprint`、`--pat-file` 等）；Windows zip 仅结构/哈希检查，不在 Linux 运行 |
| 2.2 CA 指纹错误路径 | `setup` 使用错误 CA 指纹：非零退出、诊断说明指纹不匹配、不写 `connector.json`/PAT、不在中心创建连接器/资源、输出无秘密 |
| 2.3 非交互 setup | 从中心下载 CA 并用 `--ca-fingerprint` 核对；alice 登录 → 强制改密 → 自动创建 PAT 与连接器 → 自动申请证书；产物 `0600`/目录 `0700`；`connector.json` 不含 PAT/密码/私钥/原文标记；TLS 证书链/SAN/EKU/私钥匹配；连接器 owner 为 alice；存在 `connector.certificate_issue` allow 审计；alice 新密码生效、旧初始密码失效、PAT 可用 |
| 2.4 serve | 用包内 `serve` 启动；中心显示 `online=true`、`fetch_url`/`software_version`/`last_seen_at` 与配置一致 |
| 2.5 ingest 与检索 | 生成 L1 夹具（含唯一原文标记）并通过包内 `ingest --pat-file` 提交；`created`；中心 keyword 检索命中；项目详情 owner=alice、L1、文件 hash/密级/归属正确 |
| 2.6 ticket 与下载 | `fetch-ticket` 返回 `fst_` 票据；直连连接器下载字节与夹具一致、SHA-256 与 `X-Feedstock-Content-Hash` 一致、响应头/CORS 正确 |
| 2.7 停止 serve | 优雅停止、进程退出、连接器端口释放、serve 日志已采集 |
| 3.1 同目录重跑（禁用签发 + `--no-build`） | 持久化数据目录标记（文件权限/内容）不变；初始密码文件内容不变；admin/alice 新密码、PAT、连接器、项目与文件保留；CA 不变；不要求 center 容器 ID 不变（单文件 bind mount 会重建 center 加载证书） |
| 3.2 禁用签发行为 | `/api/v1/ca` 仍 200；`compose.ca-only.generated.yaml` 生成；宿主机 `ca.key` 0600；容器内无 `/certs/deploy-ca.key` 与 `/certs/ca.key`；`CONNECTOR_CA_KEY_FILE` 为空；签发接口返回 `503 connector.certificate_unavailable`；`install-info.txt`/`center.sh info` 反映未启用 |
| 4.1 组织 CA 切换（`org-ca`） | 独立生成组织 CA；用 `--tls-mode org-ca --ca-cert --ca-key --issuance off --no-build` 切换；CA 指纹/内容切换为组织 CA；中心证书由组织 CA 签发且 SAN 正确；`/api/v1/ca` 返回组织 CA；数据目录/初始密码/管理员/alice/项目/连接器保留；CA 私钥不挂载；签发仍 503 |
| 5.1 敏感扫描 | 先运行扫描器自检（合成探针，确认已知秘密与全部兜底模式都能被检出，且 `connector.json` 例外模式不把自身 `fsc_` 判为命中）；再扫描安装器/setup/serve/ingest 输出与失败诊断、安装日志、容器日志、`install-info.txt`、`install.env`、`center.sh` 输出与 `connector.json`（例外：允许其自身的 `fsc_` 连接器凭据）；已知秘密（JWT、DB 口令、管理员/用户初始与当前密码、PAT、连接器凭据、ticket、原文标记）与兜底模式（`fspat_`/`fsc_`/`fst_`、JWT 三段、私钥 PEM 标记）均须 0 命中；命中时非零退出且只输出类别/数量 |

敏感扫描**不**扫描按设计必须包含秘密的文件：`center.env`（JWT/DB 口令）、`app/tmp/certs/*.key`（部署 CA/中心私钥）、连接器 `secrets/*`（PAT、CA、TLS 私钥）、`connector.json` 中的 `credential` 字段（连接器凭据写入配置是设计行为；已单独断言其不含 PAT/密码/私钥/原文标记）。`connector.json` 以外的输出/日志/信息文件不得出现任何连接器凭据。

## 隔离、清理与残留校验

- 全部临时状态位于工作目录（默认 `tmp/deploy-e2e/run-<UTC>-<pid>`，已 gitignore）；安装目录、发布包、连接器包解压、夹具、秘密文件与捕获日志均在其中。
- 清理：停止连接器进程 → `center.sh down --volumes`（删除临时安装目录的 `data/`）→ 删除本项目容器/网络/卷/镜像 → 校验无残留、临时端口空闲 → 删除工作目录。不使用 `scripts/e2e.sh`/`dev-up.sh`/`demo*.sh`，不触碰 `feedstock`、`feedstock-demo` 与 `tmp/acceptance/feedstock-demo`。
- 开发栈/人工验收栈：脚本在开始前记录 `feedstock-*`、`feedstock-demo-*` 容器状态，结束时要求验证前运行的容器仍运行且健康状态不降级；若本来未运行则跳过。
- `--keep-work` 保留工作目录与临时栈（便于排查），此时不执行清理与残留校验；按输出提示手动清理。
- 中途失败或中断也通过退出钩子执行清理（`--keep-work` 除外）。

## 已知边界

- 仅覆盖 Linux 自动化；Windows 连接器实机运行、Windows 证书存储与 `.cmd`/PowerShell 入口按 [docs/windows-connector-acceptance.md](../../docs/windows-connector-acceptance.md) 人工验收（`tmp/connector-package/feedstock-connector-windows-x64.zip` 只做结构/哈希检查）。
- 不覆盖系统信任安装成功路径（需要 root/免密 sudo）、交互式 TTY setup、浏览器信任、systemd/HA/断点续传、CRL/OCSP、备份恢复；非交互 setup 使用 `--ca-fingerprint` 从中心下载 CA 的主路径。
- 不覆盖组织 CA 无 CA 私钥时的预签中心证书路径（由中心安装器验证覆盖）；本脚本的组织 CA 场景为“组织 CA 证书 + 私钥 + 关闭签发”。
- 不修改产品实现；验证发现缺陷时在 issue 记录复现与证据，由实现修复并补充回归测试，不用脚本绕过或放宽断言。
- 首次运行耗时取决于 Docker 镜像构建缓存与连接器包构建（Node 运行时缓存/网络）；重复运行复用本地镜像与连接器包。
