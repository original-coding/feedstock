Status: ready-for-agent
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
