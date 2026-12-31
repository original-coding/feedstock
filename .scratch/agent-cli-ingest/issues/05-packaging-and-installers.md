Status: done
Type: task
Area: packaging
Blocked by: 03
Write scope: `scripts/build-connector-binaries.sh`、`scripts/package-connector*.sh`、`scripts/connector-container-package-files.txt`、`scripts/install-connector*.sh`、`docker/connector.Dockerfile`、`src/connector/windows/**`、`src/connector/README.md`、`scripts/lib.sh`、`scripts/check-connector-package.py`、`scripts/check-deploy-static.py`（包/二进制/旧命令相关）、`tests/connector/test-{package-content,standalone-install,container-install,windows-files}.sh`、`scripts/package-connector.sh` smoke、`scripts/e2e-installers.sh`（测试列表/包输入路径）、`scripts/e2e-backend.sh`/`scripts/demo-up.sh`（二进制检查）、`scripts/package-skills.sh`（04 删除）

# 05 两二进制打包、安装器与 Windows 资产

先读 spec §2.1、§3.1、§4 与 issue 03。本 issue 让构建/打包/安装/升级/卸载全部只认两个二进制，并保持包内容/安装器/Windows 静态门禁通过。MCP/部署 e2e 的 Python 检查由 06 更新；本 issue 先改包/安装器相关测试与静态门禁。

## 1. 构建与打包

- `scripts/build-connector-binaries.sh`：
  - 只构建 `feedstock-connector` 与 `feedstock-connector-agent`；删除旧两个 cmd 目录/产物；新 agent 二进制注入 `agentcli.Version`（同发布版本）；主二进制仍注入 `main.appCommit`。
  - 输出/帮助/错误/成功摘要/版本说明改两二进制；产物全部成功才移动；Windows `.exe` 后缀；保留 CGO/trimpath/strip 等约束。
- `scripts/package-connector.sh`：
  - `CONNECTOR_PKG_PATHS`/git archive 输入增删：新增 `src/cmd/feedstock-connector-agent`、`src/internal/agentguide`（03/01 创建），删除旧 `src/cmd/feedstock-connector-{download,ingest}`；确保 `src/internal/agentcli` 仍包含。
  - Linux 独立包：两二进制，文件清单由 9→8（核对：`RELEASE-INFO`、`SHA256SUMS`、`install-connector.sh`、`connector.sh`、`README.md`、`config.example.json`、2 二进制；如实际包还含其他必要文件，以测试/清单为准并同步所有位置）；Windows zip 由 20→19（两 exe）。
  - `--smoke` 不再使用 `--config/--pat-file` 直跑：改为准备一个临时工作根目录（`connector.json` + `secrets/pat.txt`，按容器/独立包需要）并调用 `feedstock-connector-agent --work-root <root> validate/ingest`；或改用已安装实例。保持不打印凭据/请求体；确保无旧二进制直接调用。
  - 更新帮助/摘要/校验/文件计数。
- `scripts/package-connector-container.sh`：
  - 宿主两进制；镜像中两二进制可执行；删除旧两二进制；镜像文件清单/构建上下文/检查；容器离线包 12→11 文件；`docker/connector.Dockerfile` 构建/复制两二进制，保留无 Node/无源码/非 root/CA 证书等约束；确认 compose env（02）被复制到包。
  - 不打包独立 SKILL（已经是）；保留旧 `skills` 清理相关逻辑（安装器升级）。
- `scripts/connector-container-package-files.txt`：替换旧两文件为 `feedstock-connector-agent`；核对清单总数。
- `scripts/check-connector-package.py`：
  - `BINARIES`/Linux/Windows/container required 集合、ELF/PE/可执行/版本循环、帮助/README 断言、包大小/文件数、禁止项；9/12/20→8/11/19 与两 exe。
- `scripts/check-deploy-static.py`：
  - 旧二进制/三工具/旧下载命令/三工具 instructions 的静态断言更新为两二进制/五工具/新 guide-root/agent CLI；文件清单 8/11/19；Dockerfile/Windows token/Compose env；`initialize_result.instructions` 不得含旧 PAT/CA/`ca trust`，应含“feedstock 数据接入”/两个新工具；与 01/02 契约对齐。若 06 同时改该文件，前后协调，最终只留一份正确断言。
- `docker/connector.Dockerfile`：从新 cmd 构建两二进制并复制到镜像；更新注释/`ARG`/健康检查/入口；文件权限/non-root 不变。

## 2. 安装器 / 升级 / 卸载 / 全局 CLI

- `scripts/install-connector.sh`：
  - 必需包文件/校验列表改为两二进制 + 原文件；`RELEASE-INFO`/`SHA256SUMS`/`install-connector.sh`/`connector.sh`/`config.example.json`/`README.md`。
  - `app/bin/` 安装两二进制；CLI 目录安装 `feedstock-connector` 与 `feedstock-connector-agent`（替换两个旧工具）；冲突/归属/`--version` 检查适配新名（agent `--version` 输出 `feedstock-connector-agent ...`）。
  - 卸载/升级清理旧 `feedstock-connector-download`/`-ingest`（以及旧 `skills`/`.download-tmp` 残留，按现有逻辑保留/更新），不提供旧命令别名；保留 `install.env`/data/身份/PAT/CA/证书，升级不改语义。
  - 帮助/布局/摘要/下一步/验证提示更新；不再打印旧工具/旧 SKILL。
  - `--smoke` 相关调用/目录校验适配。
- `scripts/install-connector-standalone.sh`：仅包装，检查帮助/参数无旧名。
- `scripts/lib.sh`：
  - `connector_built`/sources ready/up-to-date 检查改两二进制，删除旧 cmd/产物检查；`connector_binary` 路径等；确保其他脚本使用。
- `scripts/e2e-installers.sh`：`CONNECTOR_PKG_PATHS` 增删（agentguide/new cmd）；`CONNECTOR_TEST_SCRIPTS` 删除 `test-skill-package.sh`（6→5）；旧二进制/计数/三工具描述更新；其余 e2e 断言由 06 更新。
- `scripts/e2e-backend.sh`、`scripts/demo-up.sh`：三二进制检查改两二进制；错误信息/注释/命令引用；演示连接器仍用主二进制 raw `serve`，不要求安装实例。
- `scripts/package-skills.sh` 已由 04 删除；本 issue 确认无引用。

## 3. Windows 资产

- `src/connector/windows/install-connector-windows.ps1`：
  - `$AgentDownloadName`/`$AgentIngestName` → `feedstock-connector-agent`（或等价新变量）；包必需文件 20→19、app/bin/CLI dir 两 exe；CLI 冲突/归属/版本前缀/复制/清理旧 `feedstock-connector-download`/`-ingest`；保留旧 `skills`/`.download-tmp` 清理与 data/升级语义。
  - 帮助/摘要/路径/错误文本/旧二进制引用更新。
- `src/connector/windows/uninstall-connector-windows.ps1`：只移除主 CLI + agent CLI，并清理旧两工具残留；帮助/描述更新；保留 legacy skills 清理。
- `src/connector/windows/feedstock-connector-cli.ps1`：注释/包装名更新（如它只转发主 CLI，则不动逻辑）。
- `src/connector/windows/feedstock-connector-tray.ps1`：核对无 agent 工具引用/无需改动；托盘仍启动主二进制。
- `src/connector/README.md`：交付二进制/布局/agent 用法/MCP 下载说明更新为两二进制/新工具；不写自身凭据。
- Windows 实机验收仍为人工项；本 issue 至少静态测试通过。

## 4. 包/安装器测试

- `tests/connector/test-package-content.sh`：两二进制；Linux 8/Windows 19/container 11；ELF/PE 循环；帮助/版本/RELEASE-INFO/SHA256SUMS/禁止项/体积阈值；不引用旧名。
- `tests/connector/test-standalone-install.sh`：app/bin 两二进制；CLI 两入口与 `--version`；旧二进制不安装/升级清理；uninstall 移除两入口并清理旧残留；`download_command`/MCP 工具数/instructions 等由 06 或本 issue 更新（至少不因包名/文件数失败）；保留 data/升级/指针/CA 等测试。
- `tests/connector/test-container-install.sh`：app/bin 两二进制、镜像两可执行、compose env `FEEDSTOCK_CONNECTOR_WORK_ROOT`、容器数据路径映射、MCP 工作根/指南（如 02 已覆盖；本 issue 可加环境/文件断言）。
- `tests/connector/test-windows-files.sh`：20→19 文件、两 exe、`--version`/旧名清理/CLI 冲突静态断言；不引用旧两工具。
- `tests/connector/test-center-ca-trust.sh`：原则上不受影响，确认仍通过。
- 删除 `tests/connector/test-skill-package.sh`（04）；`scripts/e2e-installers.sh` 不再运行它。
- 注意 `package-connector.sh` 从 git HEAD 归档；实施时先提交本 issue 的源码/路径改动，再构建/运行包测试；若在未提交工作树上构建会产生旧内容/缺文件。

## 5. 验证

```bash
bash scripts/build-connector-binaries.sh
bash scripts/package-connector.sh --rebuild
bash scripts/package-connector-container.sh --rebuild
bash tests/connector/test-package-content.sh
bash tests/connector/test-standalone-install.sh
bash tests/connector/test-container-install.sh
bash tests/connector/test-windows-files.sh
bash tests/connector/test-center-ca-trust.sh
python3 scripts/check-connector-package.py --archive <linux tar> ...
python3 scripts/check-deploy-static.py
```

- 旧包/旧镜像可能被复用；用 `--rebuild`/清理旧 `tmp/connector-package*`、`tmp/connector-container-package*` 后再验证；不要误用旧包。
- 在 Comments 记录包文件数/大小、安装/升级/卸载/旧残留清理、Windows 静态、`--smoke` 结果、静态门禁剩余（交 06 的 e2e 项）。

## 验收

- 交付物只含两二进制；包清单/镜像/安装器/Windows 资产/卸载清理/版本/冲突逻辑与新命令面一致；旧两工具不安装/不执行，但升级/卸载清理旧残留。
- 所有本 issue 包/安装器/静态测试通过；无旧名/三工具/三二进制/SKILL 打包引用（历史记录除外）。
- `install.env`/data/身份/PAT/CA/证书/升级语义不变；容器 env 注入生效；文档/完整 e2e 由 06 收尾。

## Comments

- 实施结果：连接器构建/打包/镜像/安装/升级/卸载/Windows 资产/包门禁全部改为两二进制（`feedstock-connector`、`feedstock-connector-agent`）；独立 SKILL 与旧 agent 工具不再安装/打包/执行，仅在升级/卸载时按“本项目生成”识别清理旧残留。分支 `agent-cli/05-packaging-and-installers`，提交：`68f6180`（打包/安装器/Windows/测试两二进制迁移）、`bb1c67b`（容器 MCP 指南路径断言修正）、`35e777a`（e2e 安装器说明 agent CLI 用法）；最终 HEAD 为 ticket 提交（仅 `.scratch` 变更）。包构建自代码/包输入提交 `35e777a`（发布版本 `0.2.0-35e777a02`，镜像 `feedstock-connector:0.2.0-35e777a02`）。
- 构建与打包：
  - `scripts/build-connector-binaries.sh`：只构建两二进制；agent 注入 `agentcli.Version`（同发布版本），主二进制注入 `main.appCommit`；Windows `.exe`；CGO=0/trimpath/strip/buildvcs=false 保持；两产物全部成功后才移入输出目录。
  - `scripts/package-connector.sh`：`CONNECTOR_PKG_PATHS`/git archive 增 `src/cmd/feedstock-connector-agent`、`src/internal/agentguide`，删旧 cmd；Linux 独立包 **8 文件**、Windows zip **19 文件**（两 exe）；`--smoke` 改为准备临时工作根（`connector.json` + `secrets/pat.txt`，0700/0600）并调用 `feedstock-connector-agent --work-root <root> validate/ingest --request`，不再使用 `--config/--pat-file/FEEDSTOCK_PAT*` 直跑；输出/日志不打印凭据/请求体，输出含敏感模式时直接失败。
  - `scripts/package-connector-container.sh` + `docker/connector.Dockerfile` + `scripts/connector-container-package-files.txt`：镜像构建并校验两二进制（`--version` 两者均校验），无 Node/npm/源码/非 root/CA 证书保持；宿主两二进制；容器离线包 **11 文件**；Compose 注入 `FEEDSTOCK_CONNECTOR_WORK_ROOT=${CONNECTOR_DATA_DIR}` 保持在包内。
  - `scripts/check-connector-package.py`：两二进制/两 exe 循环、ELF/PE/可执行/版本/帮助、README/安装器/Windows 脚本断言、禁止项与默认体积上限；新增精确文件数要求 `8/11/19` 与“未预期文件”拒绝，旧二进制/旧工具路径不再被接受。
- 包清单/大小（`35e777a` 构建，`--rebuild`，旧包已清理）：
  - Linux 独立包：8 文件；解压内容 13,755,077 B；tar.gz 5,833,212 B，sha256 `4f2f28b3322d2c73bd3ea63d52d02269f8259196e2dbb21e1f2df0972a6d8a78`。
  - Windows 包：19 文件；解压内容 14,251,930 B；zip 6,009,617 B，sha256 `a393bcaa9401278dd95d66047051590e3460094afe774f99e541dd02140445fe`；两 exe 为 PE/MZ 且均 ≥1 MiB。
  - 容器离线包：11 文件（8 个 Linux 文件 + `docker/connector-compose.yaml` + `images/manifest.env` + `images/connector.tar`）；内容 128,621,093 B；tar.gz 49,311,245 B，sha256 `e8f87e23ae8fa81e761b5dd1c1eeeb1f93ef5243b77230c32c8cef0e481852dd`；`images/connector.tar` sha256 `c49c75b22d577bc524d0b405a669279f8af6465006b756d0ebaf41665c1bc6db`。
- 安装器/升级/卸载/旧残留（真实独立包/容器包 + fake 中心，隔离 HOME/XDG/端口/项目）：
  - `scripts/install-connector.sh`：必需包文件/校验为两二进制；`app/bin` 安装两二进制；CLI 目录安装 `feedstock-connector` + `feedstock-connector-agent`；冲突/归属/`--version`（agent 前缀 `feedstock-connector-agent `）适配；新增 `cleanup_legacy_cli_tools` 仅清理 `--version` 可确认属于本项目的旧 `feedstock-connector-download`/`-ingest`（不删未知文件/目录/符号链接、不提供旧别名、日志不打印旧工具名）；保留 `install.env`/data/身份/PAT/CA/证书/升级语义与旧 `skills`/`download-tmp` 清理；帮助/布局/摘要/下一步/安装信息更新为 agent CLI（`--work-root`）且不再宣传旧工具/SKILL 或全局 CLI ingest/download。
  - `tests/connector/test-standalone-install.sh`：**通过 191，失败 0**。覆盖首次布局（app/bin 两二进制、CLI 两入口与 `--version`、旧二进制不存在）、`mcp config --json` 新 `download_command`/instructions、MCP 五工具/initialize.instructions/guide/work_root（独立包返回 `<install>/data`）、升级保留 data/身份/PAT/INSTALLED_AT 并清理旧 agent 工具残留、`--reconfigure`、旧 Node 布局升级（停止旧进程、清理 skills/.download-tmp/旧 helper/旧 agent 工具、安装 agent CLI）、宿主系统信任 fake root、卸载（移除两入口/不残留旧工具；多实例共享 CLI/agent 保留，指针非 self 不清 CLI；`--purge-data`）。
  - `tests/connector/test-container-install.sh`：**通过 114，失败 0**。覆盖 app/bin 两二进制、镜像内两可执行/无旧二进制/无 Node/npm/CA、非 root、host 网络、data 挂载 `/data`、容器环境变量 `FEEDSTOCK_CONNECTOR_WORK_ROOT=<install>/data`、MCP 五工具/instructions/guide 且 `feedstock_get_ingest_work_root` 返回宿主数据目录（非 `/data`）、`mcp config` 路径映射、升级保留 data/、`--reconfigure` 重建容器、卸载 compose down/保留镜像/data/两入口清理。
  - `scripts/lib.sh`：`connector_built`/`connector_sources_ready`/`connector_binaries_up_to_date` 改两二进制与两 cmd 目录（含 `agentguide`）；`scripts/e2e-backend.sh`、`scripts/demo-up.sh` 三二进制检查/错误信息/注释改两二进制；`scripts/e2e-installers.sh` 包输入路径增删、`CONNECTOR_TEST_SCRIPTS` 6→5（移除 `test-skill-package.sh`）、说明改两二进制/五工具/agent CLI。
  - `tests/connector/test-package-content.sh`：**通过 36，失败 0**（Linux 8/Windows 19/容器 11、SHA256SUMS、两二进制 `--version/--help`、两 exe PE、容器 Compose env、体积阈值、README 与禁止项/旧二进制二次断言）。
  - `tests/connector/test-center-ca-trust.sh`：**通过 72 / 失败 0**（未受影响）。
- Windows 资产（Linux 静态，无 Windows 实机）：
  - `install-connector-windows.ps1`：包必需 19 文件、`bineedstock-connector.exe` + `bineedstock-connector-agent.exe`；CLI 目标增加 agent（冲突/归属/版本前缀 `feedstock-connector-agent `）；`Update-App` 复制两 exe；安装后 `Remove-LegacyCliTools` 仅清理版本前缀匹配的旧两工具；保留旧 `skills`/`.download-tmp` 清理与 data/升级/托盘/快捷方式/注册项语义；摘要/安装信息/下一步展示 `feedstock-connector-agent --work-root <data>`，去除“两个 agent 工具/全局 ingest”。
  - `uninstall-connector-windows.ps1`：兜底清理 helper、agent CLI 与旧两工具（`Test-ManagedAgentTool` 只删可确认属于本项目的文件）；保留 Go 卸载主流程与旧 skills 清理；帮助/描述更新。`feedstock-connector-cli.ps1` 仅更新注释；`feedstock-connector-tray.ps1` 核对无 agent 工具引用、仍启动主二进制，未改。
  - `src/connector/README.md`：两二进制/布局/agent CLI 用法/MCP 5 工具与 `download` 说明/旧残留清理/安全提示更新；不写自身凭据。
  - `tests/connector/test-windows-files.sh`：**通过 494，失败 0**（19 文件/两 exe、安装器 agent 目标与旧工具仅清理、卸载器兜底、README 新模型、zip 归档 PE/条目/禁止项、旧变量与旧 `bin\` 路径拒绝）。
- 静态门禁：
  - `python3 scripts/check-deploy-static.py`：**OK**（MCP 五工具/instructions 无自身凭据/旧命令、spec 与内嵌契约/示例一致、`configutil.go` agent 下载命令、包文件数 8/11/19、Dockerfile 两二进制、Compose work-root env、Windows/安装器/README 两二进制与旧残留清理）。未再断言 `tests/deploy/**` 的新五工具/新 agent CLI 内容（避免越过 06 范围）；保留“不得硬编码旧统一入口下载命令”检查，06 更新后可在该脚本补增量断言。
  - `--smoke`：已改为临时 work-root 夹具并做手工等价校验（临时工作根 + `feedstock-connector-agent --work-root ... validate` 退出 0；无效工作根 `ingest` 退出 2 仅输出“当前实例不可用”，不含路径/凭据；`guide` 含“feedstock 数据接入”）；**未在本工作树运行 `package-connector.sh --smoke`**：其依赖本工作树 `tmp/e2e/{e2e-state.json,connector.json}` 并会停止/占用共享开发栈连接器端口 9443，按隔离要求未触碰开发栈/人工验收栈/基线栈。留给 06/08 在隔离 E2E 栈执行并记录。
- 未运行/延后项（交 06/08）：
  - `bash scripts/e2e-installers.sh`、`bash scripts/e2e-offline-packages.sh`：本 issue 的 5 个连接器分项测试已逐一通过；其余 Python 部署验证（`tests/deploy/**`、`tests/e2e/**`）仍按旧三二进制/三工具/旧 agent 直跑参数断言，属 06 范围，运行会先失败于旧断言，故延后至 06 更新后执行。
  - `scripts/seed-demo.py`（仍写“Go 三二进制”等，属 06 范围）；`tests/deploy/{deploy_helpers.py,mcp_checks.py,run_deploy_verification.py,run_offline_package_verification.py}`、`tests/e2e/backend.py`、`tests/connector/README.md`、`tests/deploy/README.md`、`docs/**` 按 06 更新。
  - Windows 实机安装/升级/卸载/托盘/CA 仍为人工项；本 issue 仅完成 Linux 静态/包门禁与结构校验。
- 工作树：已合并 `engineering/binary-delivery`（提交时 tip `da57a8f`，`git merge --no-edit` 为 up to date）；未提交到 `main`/集成分支、未推送。
