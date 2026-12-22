Status: ready-for-agent
Type: task
Area: integration
Blocked by: none
Write scope: `scripts/connector-control.sh`、`scripts/connector-cli.sh`、`scripts/install-connector-standalone.sh`（如需）、`src/connector/windows/**`、`src/connector/test/**`、`tests/connector/**`、`docs/**`、`src/connector/README.md`、`tests/connector/README.md`、`.scratch/connector-global-cli/spec.md`、`.scratch/connector-global-cli/issues/10-review-fixes.md`

# 10 代码评审修复

## 背景

`integration/connector-global-cli` 完成 01–09 后，按 `code-review` skill 做 Standards/Spec 两轴评审（fixed point `main@87335bc`，HEAD `916c473`）。评审报告摘要见 `tmp/notes/connector-global-cli/04-code-review.md`（主工作区，已 gitignore）。本任务在单一 fresh implementer 中修复评审发现的硬违规/实现错误/文档不一致，补测试并重跑门禁、刷新验收记录。

先读 `.scratch/connector-global-cli/spec.md`、评审摘要、相关 ticket Comments（01/02/03/05/08/09）与当前实现。

## 必须修复

### A. 安全与行为修复

1. **容器 ingest 路径校验**（`scripts/connector-control.sh` 的 `container_ingest_validate_local_path` 及挂载构造）：
   - 拒绝符号链接/非规范路径绕过：例如 `/home/u/link -> /etc/passwd` 不得被挂载；建议拒绝任何符号链接分量（用 `realpath -e` 或 `readlink -f` 校验 canonical 与原路径一致；或在 canonical 后复核黑名单并拒绝 canonical 不一致）。保持 `/data/...` 已挂载直接使用逻辑（`/data` 或其下真实普通文件；`/data` 本身仍按原语义）。
   - 补齐尾随 `/`：`/data/` 不应提前放行；`/home/u/f.md/` 等非规范化路径应返回用法错误（退出 2），不是“不存在”（退出 1）。
   - 挂载白名单/黑名单、冒号、控制字符、目录、不可读、系统路径等既有规则保留；补测试：符号链接到系统路径/普通文件被拒、尾随 `/` 被拒、`data` 真实路径正常。
2. **Windows PID 归属校验**（`src/connector/windows/connector.ps1`、`install-connector-windows.ps1`、`uninstall-connector-windows.ps1`）：
   - `Stop-ProcessFromPidFile` 在 `Stop-Process` 前核对进程命令行属于本安装（connector：`node.exe` + `server.js` + 本安装 `data\connector.json`；tray：`powershell.exe` + 本安装 tray 脚本/InstallDir），不匹配则只清理陈旧 pid 文件、不杀进程；CIM 不可用时保守不杀。三处一致；补静态断言与文档一致性。
3. **字面 `--` 透传**：
   - `scripts/connector-control.sh` 全局参数扫描必须在遇到 `--` 时停止（`setup -- --json` 等应把 `--json` 作为 setup 参数，而非全局 `--json`）；保留消费首个 `--` 的既有行为；补测试。
   - `src/connector/windows/connector.ps1` 的 `setup`/`ingest` 也消费首个字面 `--`（不传给 `dist/cli.js`，避免 `setup -- --non-interactive` 失败），并正确处理 `--help` 等；补静态断言/说明。
4. **全局 CLI 版本/未知参数**：
   - Linux `scripts/connector-cli.sh` 与 Windows `feedstock-connector-cli.ps1`：`--version --bogus`/`--version extra` 应退出 2；`--version --home <dir>` 两侧一致（Windows 也要尊重 `--home` 并输出该实例版本）；补测试。
5. **卸载不误删其他实例 CLI**：
   - `scripts/connector-control.sh` uninstall 与 `src/connector/windows/uninstall-connector-windows.ps1`：仅当前指针状态为 `self` 时才删除本项目全局 CLI（Windows 含配套 `feedstock-connector-cli.ps1`）及当前指针；`missing`/`invalid`/`other` 保守保留 CLI 与指针并提示用户确认。当前 Linux `missing` 仍删 CLI 需改；Windows 同样。
   - 更新测试（`tests/connector/test-control-entry.sh`、`test-standalone-install.sh`、`test-container-install.sh`、`test-windows-files.sh` 等）与文档（`docs/connector*.md`、`docs/windows-connector-acceptance.md`、`src/connector/README.md`、`tests/connector/README.md`）中相关语义。
6. **Windows 升级沿用旧 CLI 位置**：
   - `install-connector-windows.ps1` 未显式 `-CliDir` 时读取旧 `install.env` 的 `GLOBAL_CLI_PATH`/`CLI_DIR`（仅当旧位置存在且为本项目 marker CLI）并复用，避免旧 CLI/PATH 残留；显式 `-CliDir` 仍以新值为准。补静态断言/文档。

### B. 文档与测试一致性

7. `docs/connector-setup.md`：修正全局 `setup --help` 描述（全局 CLI 提供中文简版帮助；完整选项见 `docs/connector-setup.md` 与包内 `feedstock-connector setup --help`/`--help`），不要声称全局 CLI 委托完整 help。
8. `tests/connector/test-skill-package.sh`：补 SKILL 包“停止/CLI 缺失或未 setup 停止提示”等必需词断言（与 `package-skills.sh`/run-tests 对齐）；如可行说明三处校验分工或最小收敛，避免规则漂移。
9. `connector-control.sh` 容器 `status` fallback `json_escape`：确保控制字符/引号/反斜杠等转义为合法 JSON（或拒绝并在文档说明）；仅影响 Docker 不可用 fallback 路径，保持字段固定/无秘密/退出码不变。
10. `.scratch/connector-global-cli/spec.md`：补一小节“实施补充”，记录容器 ingest 宿主绝对路径只读挂载 + 仅新增挂载时 `--direct` 直接执行 + 跨进程项目锁（`<storage>/locks/<projectKey>` 租约）以及卸载 `missing` 保守保留 CLI 的决策，使 spec 与最终实现一致。
11. `docs/acceptance-record.md`：代码/文档修复后，在最终 HEAD 重跑全部门禁并刷新：check-docs 的 Markdown/链接数（当前记录 801 与实测 797 不符）、连接器测试断言数、包文件数/大小/sha256（独立包 Linux/Windows、容器离线包、中心离线包、SKILL 包）、e2e-installers/e2e-offline 通过数与耗时/扫描结果；`2aa8327` 之后任何包输入变化（含文档/脚本/模板）都要以最终构建为准。未完成项如实保留。

## 验收 / 验证

- 上述每个修复点有对应测试断言或明确代码/文档证据；不弱化既有断言。
- `bash tests/connector/test-control-entry.sh`、`test-global-cli.sh`、`test-container-install.sh`、`test-standalone-install.sh`、`test-windows-files.sh`、`test-skill-package.sh` 全部通过。
- `cd src/connector && npm test && npm run typecheck` 通过。
- `bash scripts/check-docs.sh` 通过；`bash scripts/package-skills.sh` 通过。
- `bash scripts/package-connector.sh`、`bash scripts/e2e-installers.sh`、`bash scripts/e2e-offline-packages.sh` 在当前 HEAD 通过（记录实际输出/耗时；容器镜像/离线包需按当前 HEAD 重建）。
- `git -c core.whitespace=cr-at-eol diff --check` 通过。
- 不引入新秘密/大产物；不触碰人工验收环境；不 push/PR。

## Comments
