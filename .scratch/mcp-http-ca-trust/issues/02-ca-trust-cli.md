Status: done
Type: task
Area: ca-trust
Blocked by: none（实现需基于任务 01 合入后的集成分支）
Write scope: `scripts/connector-ca-trust.sh`（新增）、`scripts/connector-control.sh`、`scripts/connector-cli.sh`、`scripts/install-connector.sh`、`scripts/install-connector-standalone.sh`、`scripts/install-center.sh`、`scripts/package-connector.sh`、`scripts/package-connector-container.sh`、`src/connector/src/setup*.ts`、`src/connector/src/cli.ts`（如 `ca` 命令放在运行时 CLI）、`src/connector/src/ca*.ts`（如需要）、`src/connector/test/**`、`src/connector/windows/connector.ps1`、`src/connector/windows/feedstock-connector-cli.ps1`、`src/connector/windows/install-connector-windows.ps1`、`src/connector/scripts/package.mjs`、`src/connector/scripts/verify-package.ts`、`tests/connector/**`、`tests/connector/README.md`、`docs/connector-setup.md`、`docs/connector-container.md`、`docs/connector.md`、`docs/windows-connector-acceptance.md`、`docs/deployment.md`、`docs/current.md`、`AGENTS.md`、`.scratch/mcp-http-ca-trust/**`

# 02 CA 根证书系统信任与 CLI 手动信任

## 目标

按 [spec.md](../spec.md) §2.2 实现：中心/连接器安装器与直接 setup 默认检查并请求确认安装部署 CA 到系统信任；Linux 容器/独立包/Windows 安装器宿主侧处理；CLI `ca download` / `ca trust` 手动下载与本地信任。**不实现** MCP HTTP 端口（任务 01 已完成）；不恢复 Web `/system/ca` 页面、不修改 `GET /api/v1/ca` 协议。

## 交付

1. **Linux CA helper `scripts/connector-ca-trust.sh`**（source-only 函数库；同时纳入 Linux 容器包与独立包顶层，更新打包/校验/部署文件清单）：
   - 信任检查：识别 Debian/Ubuntu、RHEL/Fedora、SUSE、Arch、Alpine 的系统 CA bundle/锚目录/更新命令；用 `openssl` 校验 CA 首张证书对系统 bundle，回退锚文件（`feedstock-connector-ca.crt`）内容比对；无法确认→未信任；输出稳定可解析状态（已信任/未信任/CA 文件缺失）。
   - 安装：root 直接或 `sudo`（交互）/`sudo -n`（非交互）复制锚文件并执行对应更新命令；安装后复检；失败/无权限明确返回失败+手动命令；不修改浏览器 NSS；不打印秘密。
   - 提供手动命令文本、当前平台/store 描述；测试可注入 fake `openssl`/`sudo`/`install`/`update-*`（PATH mock）而不真实修改宿主系统信任。
2. **setup（TS）**：
   - `setup-tls.ts` 新增/调整系统信任检查与安装（Linux 使用 helper 等价逻辑/TS 实现；支持 Debian/RHEL/SUSE/Arch/Alpine；非 root 交互 `sudo`；非交互 `sudo -n`；Windows 当前用户/管理员本机；已信任不安装；复检）。
   - `setup.ts`：先检查是否已信任；交互式未信任提示默认 **是**（已信任不提示）；确认后请求权限安装并复检；拒绝/失败如实输出“未安装”+手动命令并继续；新增 `--no-install-system-ca`（抑制提示/安装；保留 `--install-system-ca`）；非交互默认：未信任时尝试安装（Linux root/`sudo -n`、Windows 当前用户/管理员本机），失败警告继续；`--install-system-ca` 显式请求、`--no-install-system-ca` 跳过；CA 文件缺失/系统信任模式跳过并提示；摘要 `系统信任:` 准确（已信任/已安装/未安装原因）；`--help` 更新。
   - 安装器调用 setup 时统一传 `--no-install-system-ca`，由安装器执行宿主信任步骤，避免双提示/重复安装。
3. **中心安装器 `scripts/install-center.sh`**：
   - 交互/非交互默认行为按 spec：先检查已信任不提示；未信任交互提示默认是；非交互默认尝试（root/`sudo -n`）；`--trust-system-ca`/`--no-trust-system-ca`、`CENTER_INSTALL_TRUST_CA` 保留并区分显式值；失败/拒绝警告+手动命令并继续（或按现有 fatal 语义说明；默认应不阻塞安装除非显式要求；与 02 统一）；更新摘要/状态/手工命令；沿用现有发行版支持。
   - 注意不改变 CA 生成/证书签发逻辑。
4. **连接器 Linux 安装器（容器 `scripts/install-connector.sh`、独立包 `scripts/install-connector-standalone.sh`）**：
   - source helper；新增 `--trust-system-ca` / `--no-trust-system-ca`（环境变量可选一致）；兼容 `--` 后 `--install-system-ca`/`--no-install-system-ca` 映射为宿主信任请求/跳过并剥离（避免 setup 重复）；setup 传 `--no-install-system-ca`；容器 setup 不再在容器内提示/安装。
   - 安装/升级/`--reconfigure` 后，若宿主 `<data>/secrets/ca.crt` 存在：已信任→提示；未信任→交互提示默认是→root/sudo 安装/复检；拒绝/失败→手动命令继续；非交互默认尝试（root/`sudo -n`），失败警告继续；`--no-trust-system-ca` 跳过；CA 缺失（系统信任模式）→明确跳过提示。摘要/最终输出显示系统信任状态；不等待交互输入（非交互）；不打印秘密。
   - 帮助/README/示例更新；`install.env` 可记录信任状态（如需）；安装器不因信任失败而误报已安装。
5. **Windows**：
   - `install-connector-windows.ps1`：新增 `-TrustSystemCa`/`-NoTrustSystemCa`；检查 `CurrentUser\Root`/`LocalMachine\Root`（SHA-1 拇指印）；未信任交互提示默认是（`Read-Host` 默认 y；输入重定向不提示）；普通用户 `certutil -user -addstore Root`，管理员 `certutil -addstore Root`；复检；失败/拒绝警告继续；非交互默认尝试（当前用户/管理员本机），`-NoTrustSystemCa` 跳过；setup 传 `--no-install-system-ca`；`$SetupArgs` 中 `--install-system-ca`/`--no-install-system-ca` 映射/剥离；最终输出信任状态；保持 UTF-8 BOM+CRLF。
   - `connector.ps1`/`feedstock-connector-cli.ps1`：`ca download`/`ca trust`（PS 实现或转发运行时；支持 `--out`/`--force`/`--yes`/`--json`、`--home`、帮助、错误/退出码）；全局 CLI `--json` 白名单/参数转发；与 Linux 输出/JSON/退出码一致（静态断言覆盖，原生人工）。
   - setup 直接执行：同 2；Windows 检查/提示/安装/复检。
6. **CLI `ca download` / `ca trust`（Linux 控制入口/全局 CLI + Windows；容器/独立包均可用）**：
   - 严格按 spec §2.2：本地 `<data>/secrets/ca.crt` 优先，缺失从实例配置中心 `GET /api/v1/ca` 获取（用实例 CA/系统信任校验 TLS）；`ca download` 默认当前目录 `feedstock-deployment-ca.crt`、`--out` 可选、父目录自动创建、已存在默认失败/`--force`、只写文件；`ca trust` 检查→已信任/提示默认是/`--yes`/非 TTY 无 `--yes` 退出 2/`sudo` 交互或 `sudo -n`/Windows CurrentUser/管理员本机/复检/失败手动命令；要求已有实例（`--home`）、不要求连接器运行；JSON 字段/退出码按 spec；帮助/`--json` 转发/敏感输出；脚本兼容容器形态（宿主侧执行，不把 `ca trust` 放进容器）。
   - 不提供 `ca status`；不恢复 Web `/system/ca`。
7. **打包/校验**：
   - `connector-ca-trust.sh` 纳入 Linux 容器包与独立包顶层（原 4 脚本→5 文件，更新 package/verify/容器与独立包文件清单/测试/文档）；`verify-package.ts` 等校验；包复用输入/e2e 脚本如涉及（任务 03 可同步）；Windows 包包含更新后的模板/安装器；`package-connector.sh`、`package-connector-container.sh` 通过。
8. **测试**：
   - setup 单测：信任检查/已信任不提示/交互默认是/回答 n/确认后 sudo/root/Windows certutil/管理员本机/拒绝/失败/`--install-system-ca`/`--no-install-system-ca`/`--help`/摘要；现有交互测试中提示变化（未信任才提示、默认是）更新。
   - Linux helper/安装器 shell 测试：fake openssl/sudo/update 命令覆盖已信任、未信任确认 y/n、非交互默认尝试成功/失败/无权限、`--trust-system-ca`/`--no-trust-system-ca`/`--install-system-ca` 映射、容器/独立包宿主处理与 setup 不双提示、升级/无 setup、CA 缺失、帮助/参数/敏感输出、不真实写系统信任；更新 `test-control-entry.sh`（容器 setup `--install-system-ca` 行为）、`test-container-install.sh`、`test-standalone-install.sh`、`test-windows-files.sh`；可新增 `tests/connector/test-ca-trust.sh`。
   - CLI `ca` 测试（Linux/容器/独立包/Windows 静态）：默认/`--out`/`--force`/`--json`、本文/源缺失/中心获取、已信任/确认/`--yes`/非 TTY/失败/退出码、`--home`、不要求连接器运行、不打印秘密、帮助/全局转发。
   - 中心安装器测试（Go/脚本测试若有）与 e2e 由任务 03 更新；本任务跑单元/shell/Windows 静态/打包；**不要求**全量 `e2e.sh` 与 `tests/deploy` 实栈（任务 03 负责；Comments 列明待更新点）。
   - 门禁：`cd src/connector && npm test && npm run typecheck`；相关 `tests/connector/test-*.sh`；`bash scripts/check-docs.sh`；`package-connector.sh`/`package-connector-container.sh`；`git -c core.whitespace=cr-at-eol diff --check`。文档 `docs/acceptance-record.md` 留给任务 03。
9. 收尾：Comments 记录交付/接口（CLI 输出/JSON/退出码、helper 函数、安装器参数/环境变量、信任状态/待 03 更新点）；中文 commit；合并集成分支最新提交并重跑关键检查；不要 push/PR；不删 worktree。

## Comments

## Comments

### 交付摘要（实现提交 `c306bf9c7`，基于 `integration/mcp-http-ca-trust@0543343`）

**新增/接口**

- `scripts/connector-ca-trust.sh`（source-only 辅助库，纳入 Linux 容器包与独立包顶层；原 4 脚本 → 5 文件）：
  - `ca_trust_detect`：识别 Debian/Ubuntu、RHEL/Fedora、SUSE、Arch、Alpine 的 bundle/锚目录/更新命令；锚文件 `feedstock-connector-ca.crt`。
  - `ca_trust_inspect`：`openssl verify -CAfile <bundle> -no-CApath -no-CAstore <首张证书>`；openssl 或 bundle 不可用时回退比对锚文件首张证书；无法确认视为未信任；退出码 `0` 已信任 / `1` 未信任 / `2` CA 缺失或无效；结果写入 `CA_TRUST_STATUS/DETAIL/STORE/MANUAL_COMMAND/...`。
  - `ca_trust_install <ca> <allow_password>`：root 直装或 `sudo`/`sudo -n` 复制锚文件+更新命令；安装后复检；失败保持未安装并保留手工命令；结果写入 `CA_TRUST_INSTALL_RESULT/MESSAGE`。
  - `ca_trust_apply_host <ca> <auto|yes|no> <interactive>`：安装器/控制入口宿主流程（已信任不提示；未信任交互确认默认是；非交互尝试；拒绝/失败/缺 CA 均不阻塞）；结果写入 `CA_TRUST_ACTION/SUMMARY/MANUAL_COMMAND/STORE`。
  - `ca_trust_action_state` 与 `ca_trust_update_install_env`：`CA_TRUST_STATE`（`trusted|installed|skipped|missing|declined|not_installed`）与 `CA_TRUST_STORE` 原子写入 `install.env`。
  - 测试接缝：`CONNECTOR_CA_TRUST_ROOT`（fake root）与 `CONNECTOR_CA_TRUST_EUID`（fake UID）；测试通过 PATH mock `openssl`/`sudo`/`install`/`update-*`，不读写真实 `/etc`、`/usr` 或系统信任。
- `feedstock-connector ca download [--out <文件>] [--force] [--json]`：
  - 默认当前目录 `feedstock-deployment-ca.crt`；`--out` 精确路径、父目录自动创建；已存在默认失败（退出 1）；`--force` 原子替换且不写穿符号链接；拒绝覆盖实例 `<data>/secrets/ca.crt`；只写文件，不改系统信任/实例 CA；不要求连接器运行。
  - 来源：优先 `<data>/secrets/ca.crt`；缺失时从实例中心 `GET /api/v1/ca` 获取，并用实例 CA（`connector.json ca_cert_file`）或系统信任校验 TLS；校验 `X-Feedstock-CA-SHA256` 响应头与响应体首张证书 SHA-256 一致，拒绝缺失/不一致/无效/含私钥标记的响应；本地 CA 场景完全离线。中心获取优先 `curl`，无 curl 的独立包宿主回退包内 Node；容器宿主无 curl/Node 时给出明确错误。
  - `--json` 字段顺序：`ca_file`、`sha256`（证书 SHA-256 指纹）、`source`（`instance|center`）、`bytes`。
- `feedstock-connector ca trust [--yes] [--json]`：
  - 先检查；已信任 → `already_trusted` 退出 0（不提示、不修改）；未信任交互确认默认是（回车安装）；`--yes` 跳过确认；非 TTY 未 `--yes` 不等待输入，退出 2 并在 JSON `message`/stderr 提示加 `--yes` 与手工命令；交互拒绝退出 1。
  - `--yes` 下 Linux 非 root 用 `sudo -n`，失败给出手工命令并退出 1；交互 TTY 允许 `sudo` 提示密码；Windows 普通用户 `certutil -user -addstore Root`（管理员 `certutil -addstore Root`）；安装后复检；成功/失败均写 `install.env` 状态。
  - `--json` 字段顺序：`ca_file`（本次使用的 CA 文件；中心获取时为临时文件）、`ca_fingerprint`、`platform`（`linux|windows`）、`trusted`、`action`（`already_trusted|installed|failed`）、`store`、`manual_command`（失败为命令，否则 `null`）、`message`。
  - 退出码：`0` 成功/已信任/安装并复检成功；`1` 导出目标已存在（未 `--force`）、目标不可写，或安装/复检失败（含交互拒绝）；`2` 用法错误、实例未配置、CA 不可用（本地与中心均不可用）、非 TTY 未 `--yes`。
  - 不提供 `ca status`；不恢复 Web `/system/ca`；容器形态在宿主侧执行（不调用 Docker）；`--home` 由全局 CLI 处理；不打印 PAT/凭据/私钥/证书内容。
- 全局 CLI `scripts/connector-cli.sh`：`ca` 加入帮助/已知命令/参数校验（子命令、`--out`、`--force`、`--yes`）/转发/`--json` 白名单；`help ca`/`ca --help`。
- 实例控制入口 `scripts/connector-control.sh`：新增 `ca` 命令与帮助；`setup` 容器形态把 `--install-system-ca`/`--no-install-system-ca` 映射为宿主信任并从容器 setup 参数剥离，容器 setup 始终收到 `--no-install-system-ca`，成功后宿主侧执行检查/确认/安装；卸载移除 `connector-ca-trust.sh`；`install.env` 记录信任状态。
- 安装器：
  - Linux 容器/独立包：新增 `--trust-system-ca`/`--no-trust-system-ca` 与 `CONNECTOR_INSTALL_TRUST_CA=1|0`；`--` 后 `--install-system-ca`/`--no-install-system-ca` 映射宿主请求并剥离；setup 统一传 `--no-install-system-ca`；首装/升级/`--reconfigure` 后只要 `<data>/secrets/ca.crt` 存在即执行宿主检查/确认/安装/复检；失败/拒绝警告+中文手工命令并继续；CA 缺失/无效跳过并明确提示；`--trust-system-ca` 与 `--no-trust-system-ca` 互斥；摘要/`install-info.txt` 显示系统信任状态；安装器把辅助库安装到 `<install-dir>/connector-ca-trust.sh`。
  - Windows `install-connector-windows.ps1`：`-TrustSystemCa`/`-NoTrustSystemCa`、`CONNECTOR_INSTALL_TRUST_CA`、`-SetupArgs` 映射/剥离、setup 传 `--no-install-system-ca`；检查 `CurrentUser\Root`/`LocalMachine\Root`（SHA-1）；未信任交互确认默认是/非交互尝试；`certutil -user`（普通用户，不弹 UAC）/管理员本机；复检；失败/拒绝警告继续；`install.env` 记录 `CA_TRUST_STATE/CA_TRUST_INSTALLED/CA_TRUST_FILE`；`install-info.txt`/最终输出显示状态与手工命令。
  - 中心 `scripts/install-center.sh`：默认检查已信任（不提示）；未信任交互确认默认是（提示移至 CA 准备完成后）、非交互尝试（root/`sudo -n`）；`--trust-system-ca`/`--no-trust-system-ca`/`CENTER_INSTALL_TRUST_CA` 区分显式值；失败/拒绝警告+手工命令并继续（不再 fatal）；支持 Alpine；锚文件保留 `<project>-deploy-ca.crt`；`install.env` 新增 `CA_TRUST_STATE`；`center.sh info`/摘要/`install-info.txt` 显示状态；不改变 CA 生成/签发逻辑。
  - Windows `connector.ps1`/`feedstock-connector-cli.ps1`：原生实现 `ca download`/`ca trust`（bundled Node 获取中心 CA + TLS/指纹校验；证书存储检查；`certutil` 安装；交互确认/`--yes`/`--json`/退出码与 Linux 一致）；全局 CLI 帮助/参数转发/`--json` 白名单；保持 UTF-8 BOM + CRLF。
- setup（TS）：
  - `setup-tls.ts`：新 `detectSystemTrustTarget`/`inspectSystemTrust`/`installSystemTrust`（Linux 发行版目标、bundle 验证+锚文件回退、`sudo`/`sudo -n`、Windows CurrentUser/LocalMachine + `certutil`、安装后复检、失败保留手工命令）；`SystemTrustEnv` 支持 `rootPrefix`（测试接缝）、`readFile`、交互式 `run`。
  - `setup.ts`：`--install-system-ca`/`--no-install-system-ca`（互斥）；默认先检查已信任（不提示）；未信任交互确认默认是（原默认否更新）；非交互尝试（root/`sudo -n`/Windows 当前用户或管理员本机）；拒绝/失败/无权限输出“未安装”+手工命令并继续，不改变退出码；摘要 `系统信任:` 显示 `已信任`/`已安装`/`未安装`（原因与手工命令）；`--ca-source system` 保持跳过并提示；`--help` 更新。
- 打包/校验：`package.mjs`、`verify-package.ts`（Linux 必需文件/安装器帮助/Windows 静态断言）、`package-connector.sh`、`package-connector-container.sh` 纳入 `connector-ca-trust.sh`（顶层 5 文件）；`verify-package` 的 Linux 安装器生命周期显式传 `--no-trust-system-ca`，避免在 root/CI 环境真实写系统信任。
- 文档：`docs/connector-setup.md`（第 3/4 节、第 5.4 节系统信任、第 5.5 节 `ca` 命令、第 9 节 Windows、错误表、验证）、`docs/connector-container.md`、`docs/connector.md`、`docs/windows-connector-acceptance.md`、`docs/center-install.md`（第 6.3 节）、`docs/deployment.md`、`docs/current.md`、`docs/mcp.md`、`AGENTS.md`、`README.md`、`docs/README.md`、`docs/design/acceptance.md`、`src/connector/README.md`、`tests/connector/README.md` 同步；`docs/acceptance-record.md` 未改。

### 测试与门禁（均退出码 0；worktree `tmp/worktrees/m02-ca-trust`，工具链 `tmp/.toolchain`）
| 命令 | 结果 | 耗时 |
| --- | --- | --- |
| `cd src/connector && npm test` | 273/273 通过（新增 `setup-system-trust.test.ts` 10 项；更新 `setup-helpers`/`setup-ca-tls`/setup 测试辅助与打包测试） | 8.2s |
| `cd src/connector && npm run typecheck` | 通过 | <1s |
| `bash tests/connector/test-ca-trust.sh`（新增） | 75 通过 / 0 失败 | 1s |
| `bash tests/connector/test-control-entry.sh` | 1018 通过 / 0 失败（新增 `ca download`/`ca trust` 宿主侧、中心获取、PTY 交互、容器宿主侧、卸载清理 helper 等） | 29s |
| `bash tests/connector/test-container-install.sh` | 619 通过 / 0 失败（新增宿主信任默认/跳过/安装/已信任/sudo 失败/`--` 映射/互斥/`CONNECTOR_INSTALL_TRUST_CA`） | 10s |
| `bash tests/connector/test-standalone-install.sh` | 486 通过 / 0 失败（新增宿主信任默认/跳过/安装/已信任/sudo 失败/`--` 映射/互斥） | 24s |
| `bash tests/connector/test-global-cli.sh` | 858 通过 / 0 失败（新增 `ca` 帮助/校验/转发/`--json`/`--home` 与 Windows `.ps1` 静态） | 9s |
| `bash tests/connector/test-windows-files.sh` | 117 通过 / 0 失败（新增安装器/CLI `ca`/信任参数静态契约） | <1s |
| `bash tests/connector/test-skill-package.sh` | 全部通过（回归） | 1s |
| `bash scripts/check-docs.sh` | OK（79 Markdown，793 链接；README 87/120，AGENTS 101/180） | 1s |
| `bash scripts/package-connector.sh` | 通过（含 `verify-package` 全生命周期；commit `c306bf9c7`） | ~20s |
| `bash scripts/package-connector-container.sh` | 通过（从提交 `c306bf9c7` 构建镜像与离线包） | ~3min |
| `bash scripts/install-center.sh --help` / `bash -n` 相关脚本 | 通过（中心安装器无独立脚本测试，见未覆盖） | <1s |
| `git -c core.whitespace=cr-at-eol diff --check` | 通过 | <1s |

- 连接器包（提交 `c306bf9c7`）：Linux `feedstock-connector-linux-x86_64.tar.gz` 44,146,291 字节，sha256 `19cbe0ecc86cb433647f6be44529076b6b2f1ebdae56855ee38f468bced65bed`（顶层 5 脚本：`install-connector.sh`/`connector-control.sh`/`connector-cli.sh`/`connector-cli-install.sh`/`connector-ca-trust.sh`）；Windows `feedstock-connector-windows-x64.zip` 33,441,090 字节，sha256 `b94c09d2314aaebdad6be27b1d6fa20a5f3ffdbd28bd24f325afe6fe5a19b6e1`。
- 容器离线包（提交 `c306bf9c7`）：`feedstock-connector-c306bf9c7-linux-amd64.tar.gz` 70,655,962 字节，sha256 `8785d090e403ec58833940a8be0029f9afe73af2b701dba6e2224f14c3b62de6`（镜像 `feedstock-connector:c306bf9c7`）；包内校验 5 个脚本语法与必需文件。
- 新增覆盖要点：Linux 五发行版识别与 bundle/锚文件回退、root/`sudo -n`/交互 `sudo`/无权限/更新失败/安装后复检失败；setup 已信任不提示、交互默认回车安装/回答 n、非交互 `sudo -n`、拒绝/失败继续、`--no-install-system-ca`/`--install-system-ca`/互斥、Windows CurrentUser/管理员本机与摘要；安装器默认/跳过/显式/已信任/sudo 失败/映射/互斥/`CA_TRUST_STATE`；`ca download` 默认/`--out` 嵌套/`--force`/符号链接不写穿/拒绝覆盖实例 CA/未 setup/未知子命令/无连接器运行、中心获取与响应头校验失败/私钥/不可达；`ca trust` 已信任/非 TTY/`--yes` 安装/失败/交互默认回车与 n/中心获取/容器宿主侧；全局 CLI 与 Windows 静态契约。

### 未覆盖 / 未执行（按任务边界）
- 未运行/未修改 `scripts/e2e-installers.sh`、`scripts/e2e-offline-packages.sh`、`scripts/e2e.sh`、`tests/deploy/**`、`tests/e2e/**`、`docs/acceptance-record.md`（任务 03）。
- 未在真实 root 或免密 `sudo` 环境执行系统信任成功安装（自动化使用 fake root 与 fake `openssl`/`sudo`/`install`/`update-*`，不修改宿主 `/etc`/系统信任）；真实 root/`sudo` 与 Windows 证书存储/`certutil` 成功路径需人工补测。
- 无 `pwsh`/Windows PowerShell 可用于语法解析与原生执行；Windows `ca` 命令、安装器信任/交互、`certutil` 与证书存储只做静态断言，需按 [docs/windows-connector-acceptance.md](../../docs/windows-connector-acceptance.md) 实机验收。
- 中心安装器信任流程无独立单元测试（脚本不可 source）；已验证 `bash -n`、`--help` 与代码路径，交互/默认/失败/`CENTER_INSTALL_TRUST_CA` 由任务 03 实栈 e2e 覆盖。
- 容器/独立包安装器的交互式信任提示未用 PTY 驱动（与 `ca trust`/`ca_trust_apply_host` 共用同一 helper；helper 与 `ca trust` 的 PTY 默认是/回答 n 已覆盖）。
- `scripts/seed-demo.py`/`demo.sh` 未改（M01 交接的双连接器 MCP 端口冲突不属于本任务）；`verify-package` 生命周期显式跳过宿主信任（用 shell 测试覆盖信任逻辑）。

### 给任务 03（E2E/验收）的要点
- **宿主信任跳过**：`run_deploy_verification.py` 第 886 行附近仍断言主安装 `CA_TRUST_INSTALLED=0`；非 root 无 sudo 时默认流程会失败并保持 0，但为确定性/避免 root/CI 改写宿主信任，建议给中心安装、连接器独立包/容器安装与覆盖包验证显式传 `--no-trust-system-ca`/`-NoTrustSystemCa`（或 `CENTER_INSTALL_TRUST_CA=0`/`CONNECTOR_INSTALL_TRUST_CA=0`）；另加 `--trust-system-ca` 失败/复检断言或保持人工。
- **测试脚本纳入**：`scripts/e2e-installers.sh` 的连接器测试列表当前不含新增 `tests/connector/test-ca-trust.sh`，请加入；`tests/connector/test-*.sh` 现有 7 个脚本均已通过。
- **中心安装器输出/状态变化**：交互信任提示已从配置问答阶段移到 CA 生成后（非交互不变）；`install.env` 新增 `CA_TRUST_STATE`；`center.sh info`/摘要/`install-info.txt` 的“系统信任”文案改为 已信任/已安装/未安装+手工命令；`--trust-system-ca` 失败不再 fatal（警告+手工命令继续）；`--no-trust-system-ca` 也不安装。`tests/deploy` 若断言这些文本/状态请同步。
- **连接器安装器输出**：无本地 CA/系统信任模式会输出“系统信任 ... 跳过/无本地 CA”；信任安装失败输出“未安装”+手工命令仍退出 0；`--` 后 `--install-system-ca` 会被剥离且容器 setup 日志总会含 `--no-install-system-ca`（现有测试已同步）；`tests/deploy/run_offline_package_verification.py` 若精确匹配 setup 参数/摘要请更新。
- **CLI `ca` 实栈**：可在任务 03 的临时栈用 `feedstock-connector ca download --json`（本地 CA 与中心获取两条）与 `ca trust --yes`（非 root 无 sudo 时应退出 1 并给出手工命令；fake root 或真实 sudo 可验证成功路径）验证 JSON 字段/退出码/`install.env` 状态；容器形态在宿主执行且不调用 Docker。
- **Windows**：安装器 `-TrustSystemCa`/`-NoTrustSystemCa`、`ca download`/`ca trust`、CurrentUser/LocalMachine 根与 `certutil` 已加入 [docs/windows-connector-acceptance.md](../../docs/windows-connector-acceptance.md) 人工清单；Linux 自动化只做静态断言。
- 验收记录中测试数量需按最终 HEAD 刷新（npm 273、shell：ca 75 / control 1018 / container 619 / standalone 486 / global 858 / windows 117 / skill 通过）。
