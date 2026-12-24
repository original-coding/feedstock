Status: done
Type: task
Area: review-fixes
Blocked by: none
Write scope: `src/connector/src/**`、`src/connector/test/**`、`src/connector/windows/**`、`src/connector/scripts/**`、`scripts/connector-control.sh`、`scripts/connector-cli.sh`、`scripts/connector-ca-trust.sh`、`scripts/install-connector.sh`、`scripts/install-connector-standalone.sh`、`scripts/install-center.sh`、`scripts/package-connector*.sh`、`tests/connector/**`、`tests/deploy/**`、`docs/**`、`AGENTS.md`、`README.md`、`spec/mcp/**`、`.scratch/mcp-http-ca-trust/**`

# 04 代码评审修复

## 背景

`integration/mcp-http-ca-trust`（main@bd5140a..c81b2ac）完成后做 Standards/Spec 两轴评审。本任务在单一 fresh implementer 中修复必须项、补测试/文档、重跑门禁并刷新验收记录。

## 必须修复

### A. 安全/自动化测试

1. **测试/打包校验不得真实尝试修改宿主系统信任**：
   - `src/connector/test/setup-ingest-cli.test.ts` 直接 spawn `setup --non-interactive` 未带 `--no-install-system-ca`/fake root；`src/connector/scripts/verify-package.ts` 直接 setup 生命周期也未传（约 616–638）。
   - 全仓库搜索测试/脚本中直接运行 `setup --non-interactive`、`install-connector*.sh`、`install-center.sh` 的地方，凡未显式 `--no-install-system-ca`/`--no-trust-system-ca`/`CONNECTOR_INSTALL_TRUST_CA=0`/`CENTER_INSTALL_TRUST_CA=0`/fake root 的，都要补齐安全参数或测试接缝；并断言未调用真实 `sudo/install/update-*`/certutil 写入宿主。`verify-package.ts` 的包校验/生命周期不得在 root 或免密 sudo 环境写宿主信任。
2. **Windows 帮助文本控制字符**：`src/connector/windows/connector.ps1:1333` 出现 `.\x0ceedstock-deployment-ca.crt`（应为 `.\feedstock-deployment-ca.crt`）；扫描/修正所有 Windows 脚本中的 C0 控制字符；`test-windows-files.sh` 增加控制字符禁令（允许 TAB/CR/LF 等文件格式所需）并断言正确示例，防回归。
3. **`ca trust` 手动命令指向被清理的临时文件**：`connector-control.sh` 从中心取 CA 到 `$CA_TMP_DIR/ca.crt` 后，失败/非 TTY/拒绝路径的 `manual_command` 仍引用该临时路径，而 EXIT trap 会删除它。改为稳定持久路径（如 `<data>/deployment-ca.crt` 或用户可见的导出文件；不修改 `secrets/ca.crt`）或让手动命令指向可复现的 `feedstock-connector ca download --out ...`；补测试验证失败/拒绝/non-TTY 后的手动命令路径在进程退出后仍存在/可执行。
4. **交互确认 EOF 不得按默认“是”安装**：`scripts/connector-ca-trust.sh` `ca_trust_apply_host` 用 `read` 遇 EOF 空串当前按默认是执行安装；区分空回车（默认是）与 EOF/读取失败（取消/跳过并报告），补 fake 测试。

### B. 交互安装/升级与 Windows 安装器

5. **Linux 交互式升级误判自身 MCP 端口占用**：`install-connector.sh`、`install-connector-standalone.sh` 在停旧服务前就 `port_in_use 127.0.0.1` 校验 MCP/连接器端口；旧连接器运行时默认 MCP 端口必被占用，交互式升级无法直接确认默认端口（改端口又要求 `--reconfigure`）。修复：升级已有运行实例时先停旧服务或识别本实例端口占用后再预检；交互式升级沿用已保存/默认端口可直接确认；非交互升级保持；补交互/PTY 或等价 shell 测试（覆盖旧服务运行中交互升级默认 MCP 端口不误报、首次安装冲突仍可重输）。
6. **Windows 安装器 MCP/连接器端口推导、记录与预检**：`install-connector-windows.ps1` 在 setup 前计算 `$port/$effectiveMcpPort` 且不传 `--listen-port`、setup 后不回读 `connector.json`；用户 setup 改 listen_port 后写回旧 `CONNECTOR_PORT`、MCP 不再等于 listen+1，且预置 MCP 端口若等于新 listen_port 会导致 setup 失败；也缺端口占用预检/交互可用性校验。修复：安装器显式传 `--listen-port`/`--mcp-port`（或 setup 后回读实际值）并统一 `CONNECTOR_PORT`/`MCP_PORT`/`install.env`；安装前预检两端口可用/不等/范围，交互式冲突允许重输；与 Linux 语义一致；补静态断言（Windows 原生仍人工）。
7. **`--no-install-system-ca`/`--no-trust-system-ca` 跳过语义与文档一致**：当前显式跳过仍先执行检查并可能输出“已信任”，而帮助/文档称“跳过检查”；统一为真正跳过检查/安装并输出“已跳过/未检查”状态（或若选择保留检查则修正全部文档/帮助/测试口径；推荐真正跳过）。覆盖 setup、Linux 安装器、中心安装器、Windows；更新 `install.env` 状态与测试。
8. **`install.env` 信任字段跨平台/文档统一**：`ca trust` 文档称写 `CA_TRUST_STATE`/`CA_TRUST_STORE`，Windows `Invoke-CaTrust` 未写；Windows 安装器写 `CA_TRUST_INSTALLED`/`CA_TRUST_FILE`。统一字段/语义（Linux/Windows 安装器 + `ca trust` + 文档 `docs/connector.md` 字段清单）；实现 Windows `ca trust` 更新 `install.env`（或在文档明确平台差异并同步全部位置）；补静态/脚本断言。

### C. 中心安装器测试与口径

9. **中心安装器信任分支覆盖**：当前实栈仅测 skipped/fake root 已信任/env0；补安全测试覆盖 `--trust-system-ca` 安装成功/失败/无权限、交互默认是、拒绝、`--no-trust-system-ca` 真正跳过；不得真实修改宿主系统信任（用 fake root/PATH/测试接缝或隔离模拟；如需给 `install-center.sh` 增加与 `connector-ca-trust.sh` 等价的安全测试接缝/复用 helper 的边界）。补 `docs/`/`tests/deploy/README` 覆盖说明；相应更新 `tests/deploy/run_deploy_verification.py` 或脚本测试。
10. **`ca trust` 失败/拒绝/manual_command 与文档一致性**：结合 #3/#4/#7/#8 更新 `docs/connector*.md`、Windows 验收清单、`tests/connector/README.md`、`tests/deploy/README.md`、`docs/acceptance-record.md`。
11. **`info --json` 的 `mcp_url`**：M01/M03 已增加该字段；在 `spec.md` §2.1/§5 与 docs 中明确 `info --json` 新增 `mcp_url`（`status --json` 仍 8 字段不变），避免评审口径歧义；保留该字段并测试。
12. **清理/命名（低风险）**：`ca_trust_root` 重命名为不易误解的名称（如 `ca_trust_fs_root`）；重复逻辑（中心/连接器 Linux helper、Windows 信任函数、端口推导）在 Comments 中记录接受理由或做安全的最小抽取；不引入新依赖。

## 验证/门禁

- 逐项补测试并确保安全：不得真实写宿主 `/etc`/证书存储/系统信任；非交互不得等待交互输入。
- `cd src/connector && npm test && npm run typecheck`；全部 `tests/connector/test-*.sh`；`bash scripts/check-docs.sh`；`bash scripts/package-connector.sh`；`bash scripts/package-connector-container.sh`；`bash scripts/e2e-installers.sh`；`bash scripts/e2e-offline-packages.sh --rebuild`；`bash scripts/e2e.sh --with-gates`（顺序执行）；`git -c core.whitespace=cr-at-eol diff --check`。
- 按最终 HEAD 刷新 `docs/acceptance-record.md`（包摘要/测试数/链接数/E2E/未完成项）；Windows 原生/真实 root/免密 sudo 成功路径等人工项如实；不把远端 MCP 等列为待办。
- 收尾：ticket `Status: done` + Comments 逐项对应评审发现/测试/门禁/包摘要/未覆盖项；中文 commit；合并集成分支最新提交并重跑关键检查；不要 push/PR；不删 worktree。

## Comments

### 交付摘要（实现提交 `1aa9f0e`，基于 `integration/mcp-http-ca-trust@2f021d6`；分支 `m04-review-fixes`，worktree `tmp/worktrees/m04-review-fixes`）

**逐项修复与测试**

- **A1 自动化测试安全**：
  - `src/connector/test/setup-ingest-cli.test.ts` 的 `setup --non-interactive` 显式传 `--no-install-system-ca` 并指向隔离 fake root，断言输出“已跳过/未检查”、不输出已信任/已安装；`setup-noninteractive`/`setup-auth`/`setup-ca-tls`/`setup-preflight`/`setup-mcp-port` 与 `setup-interactive`（信任提示）分别补 `--no-install-system-ca` 或 fake root 测试接缝。
  - `src/connector/scripts/verify-package.ts`：包校验 setup 生命周期传 `--no-install-system-ca` + fake root 并断言跳过状态；安装器生命周期传 `--no-trust-system-ca` + fake root，断言输出跳过与 `CA_TRUST_STATE=skipped`。
  - `tests/connector/test-control-entry.sh`、`test-container-install.sh`、`test-standalone-install.sh` 默认设置空 fake root（`CONNECTOR_CA_TRUST_ROOT`），并在 PATH 前置 `sudo`/`install`/`update-ca-certificates`/`update-ca-trust`/`trust`/`certutil` 守卫：意外触发真实宿主命令会被拦截并记录，脚本末尾断言守卫日志为空（三个脚本分别 1043 / 635 / 509 项通过，守卫均未命中）。信任专项用例继续使用各自 fake root + fake sudo/update stub。
  - `tests/deploy/run_deploy_verification.py` 的直接 `setup` 补 `--no-install-system-ca`；部署/离线实栈的非交互安装均显式 `--no-trust-system-ca`/`CENTER_INSTALL_TRUST_CA=0`/`CONNECTOR_INSTALL_TRUST_CA=0` 或 fake root。
  - 仓库内其余直接运行 `setup`/安装器/中心安装器处已逐项核对（`package-entries` 为 stub launcher、`test-global-cli` 为 stub 控制入口、`test-skill-package`/`test-windows-files` 为静态/隔离；`tests/deploy` 错误指纹场景在信任检查前失败且已补参数）。

- **A2 Windows 控制字符**：`src/connector/windows/connector.ps1` 帮助示例 `--out .\feedstock-deployment-ca.crt` 修复（唯一 C0 控制字符 0x0c）；`tests/connector/test-windows-files.sh` 对全部 10 个 Windows 脚本增加 TAB/CR/LF 之外 C0 控制字符禁令，并断言帮助示例为完整文件名且无控制字符；`verify-package.ts` 打包校验同样检查 C0 控制字符。

- **A3 `ca trust` 手工命令稳定路径**：Linux 控制入口 `cmd_ca_trust` 从中心获取 CA 后经 `ca_persist_center_ca` 保存到 `<data>/deployment-ca.crt`（原子替换、0644、不覆盖 `secrets/ca.crt`），安装源、`manual_command` 与 `--json ca_file` 均指向该路径；Windows `Get-InstanceCa -PersistCenter` 同样保存到 `<data>\deployment-ca.crt`（`ca download` 仍可只用临时文件）。`test-control-entry.sh` 覆盖中心获取失败/非 TTY 的 `manual_command` 不含临时目录、退出后稳定文件存在且内容一致、重试成功安装；Windows 静态断言覆盖稳定路径与调用点。

- **A4 交互 EOF**：`connector-ca-trust.sh` `ca_trust_apply_host` 区分空回车（默认是）与 EOF/读取失败（`declined` + “未读取到确认输入（EOF 或读取失败），已取消安装”）；控制入口 `ca trust`、中心安装器、Windows 安装器 `Invoke-HostSystemTrust`、Windows `ca trust` 同步；setup TS 的 `promptLine`/`promptSecretLine` 在 EOF 时取消退出 2。`test-ca-trust.sh`（`/dev/null`）、`test-center-ca-trust.sh`（`/dev/null`）、`test-control-entry.sh`（伪 TTY Ctrl-D）与 `test-windows-files.sh` 静态断言覆盖。

- **B5 Linux 交互升级端口**：`install-connector.sh`、`install-connector-standalone.sh` 在已有安装交互升级时，沿用已保存/默认 MCP 端口直接确认（该端口由本实例旧服务占用，停服后释放），不再误报“已被占用”；首次安装遇到真实占用仍提示重输。`test-container-install.sh` 以占用监听 + 伪 TTY 覆盖旧实例升级与首次冲突重输；`test-standalone-install.sh` 以真实运行中旧服务 + 伪 TTY 覆盖两类场景。

- **B6 Windows 安装器端口**：`install-connector-windows.ps1` 新增 `-ListenPort`；HTTPS/MCP 两端口先校验范围/不等/可用（`Test-PortAvailable`：`Get-NetTCPConnection` + `TcpListener`），交互式询问并允许冲突重输，非交互/显式冲突明确报错；显式向 setup 传 `--listen-port`/`--mcp-port`，setup 后回读 `connector.json` 校准 `CONNECTOR_PORT`/`MCP_PORT`/`install.env`；`-SetupArgs` 中 `--listen-port`/`--mcp-port` 由安装器管理并拒绝。`test-windows-files.sh` 与 `verify-package.ts` 静态断言覆盖；Windows 原生执行仍按验收清单人工。

- **B7 显式跳过语义**：setup、Linux helper/安装器、中心安装器、Windows 安装器均改为真正跳过系统信任检查与安装（不读系统 bundle/证书存储、不调用 openssl），输出“已跳过（未检查系统信任…）”，`CA_TRUST_STATE=skipped`，不误报已信任/已安装，仍保留手工命令；即使 CA 实际已受信任，`--no-install-system-ca`/`--no-trust-system-ca` 也报告 skipped（`setup-system-trust.test.ts`、`test-ca-trust.sh`、`test-center-ca-trust.sh` 覆盖）。`ca trust` 无跳过模式，行为不变。

- **B8 `install.env` 信任字段统一**：统一为 `CA_TRUST_STATE`（`trusted|installed|skipped|missing|declined|not_installed`）+ `CA_TRUST_STORE`（实际/目标信任库或锚文件路径），覆盖 Linux 容器/独立包、中心安装器、Windows 安装器、Linux/Windows `ca trust`；不再写 `CA_TRUST_INSTALLED`/`CA_TRUST_FILE`。中心 `center.sh info`、install-info、Windows `install-info`/摘要改用统一字段；Windows `ca trust` 通过 `Update-InstallEnvTrust` 原子更新 `install.env`（成功/失败/取消均写）。`verify-package.ts`、`test-windows-files.sh`、`test-center-ca-trust.sh`、`tests/deploy` 与文档字段清单同步。

- **C9 中心安装器信任分支**：`install-center.sh` 增加 `# --- center trust test seam begin/end ---` 显式测试接缝；新增 `tests/connector/test-center-ca-trust.sh`（72 项）提取信任函数并在 fake root/PATH 下覆盖 `--trust-system-ca` 非 root `sudo -n` 成功/失败/无权限、root 直装、交互默认回车/拒绝/EOF、`--no-trust-system-ca` 不调用 openssl/sudo 且不误报已信任、CA 缺失、状态/字段映射；不读写真实宿主信任。真实安装流程的跳过/fake root 已信任/组织 CA `CENTER_INSTALL_TRUST_CA=0` 继续由 `tests/deploy/run_deploy_verification.py` 覆盖；`e2e-installers.sh` 纳入该脚本（8 个连接器测试）；`tests/connector/README.md`、`tests/deploy/README.md`、`docs/center-install.md` 同步。

- **C10 文档/验收记录**：`docs/connector.md`、`connector-setup.md`、`connector-container.md`、`center-install.md`、`windows-connector-acceptance.md`、`current.md`、`deployment.md`、`AGENTS.md`、`tests/connector/README.md`、`tests/deploy/README.md`、`spec.md`、`docs/acceptance-record.md` 同步当前行为（skip/EOF、稳定 CA 路径、统一字段、Windows 端口/回读、`info --json` `mcp_url`、新增测试与守卫、包/门禁摘要）；`check-docs.sh` 通过。

- **C11 `info --json` 的 `mcp_url`**：保留字段；`spec.md` §2.1/§5 与 docs 明确 `info --json` 为 9 字段（第 9 字段 `mcp_url`，不可推导时为 `null`）、`status --json` 仍 8 字段；现有 `instance-status.test.ts`、`test-control-entry.sh`、`test-container-install.sh` 与部署实栈断言继续覆盖。

- **C12 命名/重复**：`ca_trust_root` 重命名为 `ca_trust_fs_root`。重复实现接受理由：① 中心安装器为独立单文件发布包（源码/离线包只携带 `install-center.sh`/`gen-certs.sh`/`docker`），锚文件名为 `<project>-deploy-ca.crt` 且流程含中心专属状态，抽取共享库会改动发布包组织与多处文件清单；以显式测试接缝 + `test-center-ca-trust.sh` 覆盖行为。② TS `setup-tls.ts` 属于连接器运行时（直接 setup），bash helper 属于安装器/控制入口；执行环境、依赖与错误文案不同，共享会引入跨语言运行时或重复逻辑，二者由各自单测覆盖同一语义。③ Windows 安装器与控制入口是两个独立脚本（安装器负责升级/安装、`connector.ps1` 需离线独立工作），Windows 信任函数与 `install.env` 更新各保留一份，由 `test-windows-files.sh` 静态契约覆盖。④ 端口推导分布在 Linux 安装器、Windows 安装器、TS setup、控制入口；各自需离线/无依赖解析与交互语义，本轮只做安全最小修复（B5/B6）并分别以 shell/TS/静态测试覆盖，不引入共享依赖。

**门禁（实现提交 `1aa9f0e`；均为退出码 0）**

| 命令 | 结果 | 耗时 |
| --- | --- | --- |
| `cd src/connector && npm test` | 274/274 通过，0 fail / 0 skipped（首次与 `contract-check` 并行时出现随机端口占用抖动，单独重跑与 `contract-check` 重跑均通过） | 约 8s |
| `cd src/connector && npm run typecheck` | 通过 | 1s |
| `bash tests/connector/test-ca-trust.sh` | 86 通过 / 0 失败 | 1s |
| `bash tests/connector/test-center-ca-trust.sh` | 72 通过 / 0 失败 | 1s |
| `bash tests/connector/test-control-entry.sh` | 1043 通过 / 0 失败（含宿主信任守卫） | 27s |
| `bash tests/connector/test-global-cli.sh` | 858 通过 / 0 失败 | 8s |
| `bash tests/connector/test-container-install.sh` | 635 通过 / 0 失败（含守卫） | 11s |
| `bash tests/connector/test-standalone-install.sh` | 509 通过 / 0 失败（含守卫） | 27s |
| `bash tests/connector/test-windows-files.sh` | 135 通过 / 0 失败 | 1s |
| `bash tests/connector/test-skill-package.sh` | 全部通过 | 2s |
| `cd web && npm run check` | 通过 | 约 4s |
| `bash scripts/check-docs.sh` | OK（79 Markdown、794 链接；README 87/120、AGENTS 102/180） | <1s |
| `bash scripts/package-skills.sh` | 9 文件、53,080 字节、sha256 `24a3ae2b…`（未改 data-governance，回归） | <1s |
| `bash scripts/package-connector.sh` | 通过（含 `verify-package` 全生命周期/C0/字段/端口断言） | 约 25s |
| `bash scripts/package-connector-container.sh --rebuild` | 通过（镜像 `feedstock-connector:1aa9f0ed2`） | 约 30s |
| `bash scripts/e2e-installers.sh` | 29/29 通过（8 个连接器测试）；验证 81.8s、总 164s；敏感扫描 167 目标/16 秘密/5 模式 → 0 命中；端口 9143/9644/9645 空闲 | 164s |
| `bash scripts/e2e-offline-packages.sh --rebuild` | 通过；敏感扫描 85 目标/15 秘密/5 模式 → 0 命中；端口 9153/9654/9665 空闲 | 189s |
| `bash scripts/e2e.sh --with-gates` | 全绿（reset 1s/dev-up 16s/后端 60/60 49s/连接器包+smoke 25s/Web 80s/日志扫描 0 命中/docs/Go 70s/contract 21s/embedding 3s/web check 4s） | 270s |
| `bash scripts/contract-check.sh` | 通过（274 tests；首次随机端口抖动重跑通过） | 21s |
| `git -c core.whitespace=cr-at-eol diff --check` | 通过 | <1s |

**包摘要（commit `1aa9f0e`）**

- 连接器 Linux 独立包：43 文件、44,148,836 字节、sha256 `d0be62114a47c14b2429f143177fb40204aadbab8fafe7bd36ea9e0a0285d872`（`e2e.sh` 内最终重建；`e2e-installers.sh` 使用同 commit 的 `e683a4be…`）。
- 连接器 Windows 包：50 文件、33,444,889 字节、sha256 `cd4c96d5db10be9c21574888a0fe08bc0e1769f3f568210ea3c20e64bf3b5afd`（`e2e-installers` 使用 `b2d4a692…`；Windows 原生仍人工）。
- 中心源码发布包：`e2e-installers.sh` 现场构建，sha256 `4657bdbf…`（验证后清理）。
- 中心离线包：390,990,981 字节、sha256 `dbc0c01c…`（`center_tar_sha256=a2dae240…`、`embedding_tar_sha256=deb31340…`）。
- 连接器容器离线包：12 文件、70,665,022 字节、sha256 `322cd426…`（`image_tar_sha256=7a4881bd…`）。

**未覆盖 / 人工项（如实）**

- Windows 原生安装/升级/托盘/全局 CLI PATH/指针 ACL/卸载、`-ListenPort`/`-McpPort` 交互预检/回读、`ca download`/`ca trust`、稳定 `deployment-ca.crt`、EOF 取消、CurrentUser/LocalMachine 根与 `certutil`、`install.env` 更新仍为静态断言 + 人工验收清单（无 pwsh/Windows）。
- Linux 真实 root/免密 sudo 写入系统信任成功路径、交互式 sudo 密码输入仍留目标主机人工；自动化以 fake root、fake UID、fake 命令与守卫验证已信任/失败/无权限/跳过/EOF/手工命令。
- 中心安装器 `--trust-system-ca` 成功/失败/无权限/交互/EOF 由隔离信任函数单测覆盖；真实安装流程仍只跑跳过、fake root 已信任与组织 CA env0（未在实栈执行 `--trust-system-ca` 写入真实/fake root 的完整安装）。
- 语义召回冻结门禁/公开集评测未重跑（本轮未改检索/embedding）；人工验收环境 `feedstock-demo` 未更新；远端 MCP/远端文件系统/远端下载交付不属于设计，不列为待办。

**集成节点复跑（合并提交 `b54a88f`）**：`cd src/connector && npm test` 274/274、`npm run typecheck` 通过、`bash scripts/check-docs.sh` OK、`git -c core.whitespace=cr-at-eol diff --check` 通过；`bash scripts/e2e-installers.sh` 通过（8 个连接器脚本；29/29 用例，验证 74.9s；连接器包 Linux `dcba4ef6…` / Windows `78f0aaf8…`、中心发布包 `30c2f5ec…`；敏感扫描 167 目标 → 0 命中；端口空闲）。
