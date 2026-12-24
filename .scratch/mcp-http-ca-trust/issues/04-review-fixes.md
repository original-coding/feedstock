Status: ready-for-agent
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
