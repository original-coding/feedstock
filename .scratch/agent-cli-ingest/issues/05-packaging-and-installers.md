Status: ready-for-agent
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

（实施后追加：包清单/大小、测试结果、旧残留清理、给 06 的 e2e/静态更新要点。）
