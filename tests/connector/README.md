# 连接器测试说明

连接器已改为 Go 两二进制交付：实现与 Go 单元/集成测试在 `src/cmd/feedstock-connector`、`src/cmd/feedstock-connector-agent`、`src/internal/connector/`、`src/internal/agentcli/`、`src/internal/agentguide/`；打包资产在 `src/connector/`；安装器、包内容、Windows 静态与系统信任的沙箱/静态测试位于仓库根 `tests/connector/`；真实部署栈验证见 [tests/deploy/README.md](../deploy/README.md)。连接器构建、测试与打包不依赖 Node/npm；Node 仅用于 Web/中心构建与 Web 测试。

> 测试脚本与选项以各脚本 `--help`、`scripts/e2e-installers.sh` 的实际清单和脚本输出为准；本说明描述当前目标矩阵。

## 运行

```sh
# 连接器 Go 构建与测试（主测试门禁；不访问真实中心/数据库/Docker/网络）
bash scripts/build-connector-binaries.sh
bash scripts/run.sh go test ./src/internal/connector/... ./src/internal/agentcli/... ./src/internal/agentguide/... ./src/cmd/feedstock-connector/... ./src/cmd/feedstock-connector-agent/... -count=1

# 打包与包内容门禁（产物 → tmp/connector-package/、tmp/connector-container-package/）
bash scripts/package-connector.sh --rebuild
bash scripts/package-connector-container.sh --rebuild
bash tests/connector/test-package-content.sh

# 仓库根：安装器、Windows 静态与中心信任（独立包=真实包+fake 中心；容器=真实 Docker+fake 中心+隔离项目；不触碰开发栈/人工验收环境）
bash tests/connector/test-standalone-install.sh
bash tests/connector/test-container-install.sh
bash tests/connector/test-windows-files.sh
bash tests/connector/test-center-ca-trust.sh
```

> 包内统一只有 `install-connector.sh`（按包内容自动识别独立包/容器包）；`scripts/install-connector-standalone.sh` 仅为仓库内兼容包装（`exec install-connector.sh`）。容器包额外接受 `--project-name`（独立包传入会报错）；其余安装选项通用。

- Go 测试不依赖真实中心、数据库、Docker 或外部网络；使用临时目录、`openssl`/测试证书与 fake HTTPS 中心/连接器，存储与数据均在测试临时目录，结束清理。
- 安装器/静态测试使用隔离 `HOME`/`XDG_CONFIG_HOME`/`XDG_DATA_HOME`/`PATH` 与 fake 中心/命令：`test-standalone-install.sh` 使用从已提交快照构建的真实 Linux 独立包 + 本地 fake 中心 + 隔离安装目录/端口；`test-container-install.sh` 使用真实 Docker（Compose）与本地 fake 中心、独立 Compose 项目/安装目录/端口（缺包或与 HEAD 不一致时自动重建连接器包/镜像，需要 Docker 与 Go 工具链），并在容器内验证 `FEEDSTOCK_CONNECTOR_WORK_ROOT` 注入及 MCP 五工具/指南/宿主工作根；`test-windows-files.sh` 为静态检查；系统信任使用 fake root 与 fake `openssl`/`sudo`/`install`/`update-*`/`certutil`。所有脚本不写真实 `~/.local/bin`、`~/.config/feedstock-connector/current`、`/usr/local/bin`、`/etc` 或系统证书存储，不触碰开发栈或人工验收环境。
- 连接器包缺失或与当前 HEAD 不一致时，`test-standalone-install.sh`/`test-container-install.sh` 会按各自输出提示并调用 `scripts/package-connector.sh`/`scripts/package-connector-container.sh` 重建（从已提交快照）；容器测试需要可用的 Docker daemon 与构建缓存/网络（首次构建镜像），不访问外部中心。`test-container-install.sh` 默认把隔离工作目录放在仓库 `tmp/connector-test-work/`（Docker daemon 需能看到 bind mount 源；可用 `CONNECTOR_TEST_TMPDIR` 覆盖）；`tests/connector/fake_center.py` 为两者共用的本地 fake 中心（Python 3.10+ 与 `cryptography`）。
- `test-package-content.sh` 针对已构建归档（`tmp/connector-package/`、`tmp/connector-container-package/`）运行 `scripts/check-connector-package.py`、`sha256sum -c` 与版本/禁止项断言；无已构建包时按其输出提示先执行打包脚本（至少一个包存在，缺失类型跳过）。
- 伪 TTY 交互用例需要 util-linux `script`，缺失时自动跳过并在输出中标注；Windows 原生执行不在 Linux 自动化范围。
- `scripts/e2e-installers.sh` 在启动临时中心栈前先运行其列出的连接器分项测试，失败即退出且不启动临时栈；完整部署验证见 [tests/deploy/README.md](../deploy/README.md)。

## Go 测试覆盖（`src/internal/...`）

| 包 / 文件 | 覆盖 |
| --- | --- |
| `src/internal/connector/config` | `connector.json` 加载/必填项/默认值（含 `mcp_listen_port = listen_port + 1`）/相对路径解析/URL 与端口校验/未知字段/错误不泄露凭据 |
| `src/internal/connector/ingest` | 本机接入校验顺序与字段约束、路径/项目名/回环判定；快照构建、blob 写入与校验、manifest/current/pending 流程、密级继承/变更、中心提交与结果校验、失败不切 `current` |
| `src/internal/connector/storage` | 内容寻址布局、blob 原子写/复用/损坏重写/hash 不匹配/源不可读、manifest 不可变、current/pending 原子写、崩溃恢复、临时文件清理 |
| `src/internal/connector/server` | HTTPS 服务路由与处理器：接入/取数/心跳/错误映射/CORS/请求 ID/日志脱敏；`/mcp` 在 HTTPS 端口为 `404` |
| `src/internal/connector/mcp` | `spec/mcp/` 契约一致（五工具与固定顺序：3 中心工具 + 只读 `feedstock_get_ingest_guide`/`feedstock_get_ingest_work_root`、无下载工具/治理写操作、`server.json`/`tools.json`/`errors.json`/示例、协议版本与 `instructions`、本地工具最小包络与 `mcp.work_root_unavailable`）；工作根解析矩阵（`FEEDSTOCK_CONNECTOR_WORK_ROOT`/非 `/data` 数据目录/容器 `/data` 无 env 不返回 `/data`）；本地工具不调用中心、仍受 PAT 与 loopback/Host/Origin 认证；HTTP 回环限制、Host 白名单（存在但为空/非法/其他 Host → `403`；HTTP/1.1 缺失/重复 Host 由 Go HTTP 服务器协议层 `400` 拒绝）、loopback、Origin、方法/媒体类型/大小、PAT 认证与轮换、三中心工具调用中心与错误映射、15 秒超时/断连取消、无敏感日志；默认/自定义 `mcp_listen_port` 与端口占用启动失败 |
| `src/internal/agentguide` | `guide.md` 与嵌入文本逐字节一致、7 块结构、必需关键词、行数/字节预算、禁止自身凭据/旧参数/旧二进制 pattern；`guide` 文本唯一来源（MCP 与 CLI 共用） |
| `src/internal/connector/setup` | 终端 setup：交互/非交互、登录/改密、PAT/连接器创建与复用、所有权（含管理员复用被拒）、CA 指纹/已有 CA/系统信任、自动签发/已有证书、预检、PAT 文件、摘要与脱敏、安装器引导模式参数 |
| `src/internal/connector/instance` | 全局 CLI/实例控制：帮助/版本/退出码、实例选择顺序（`--home` > `FEEDSTOCK_CONNECTOR_HOME` > 指针 > 默认）、指针权限与非法指针、`use`、`status --json` 8 字段/`info --json` 9 字段/`online` 三态、`start`/`stop`/`restart`/`logs`、`setup` 参数管理与引导模式、`mcp config`（`--client`/`--json`、端口推导、`/data` 映射、新 `download_command`/`instructions`、PAT 缺失/非法/互斥）、`ca download`/`ca trust`（本地/中心获取、`--out`/`--force`/`--yes`/`--json`、退出码、稳定副本、系统信任 fake 分支）、主 CLI 不再提供 `ingest`/`download`、卸载（默认保留数据、交互确认、`--purge-data`、多实例/指针/CLI 保护、旧 agent 工具/`skills` 残留清理、外部数据目录拒绝）、Windows 模板静态契约 |
| `src/internal/agentcli` | `feedstock-connector-agent`：`guide`/`validate`/`ingest`/`download` 命令面与 `--help`/`--version`/退出码；仅 `--work-root` 选择实例（不读 `install.env`/指针/`FEEDSTOCK_CONNECTOR_HOME`/`FEEDSTOCK_PAT*`，无默认实例、无直跑模式，拒绝 `--config`/`--pat`/`--pat-file`/`--home`）；`guide`/`validate` 可选工作根、`ingest`/`download` 必填；Go 预检（字段/路径/标签/密级、`content_hash` 与本地文件一致性、业务凭据/敏感信息模式、`/data` 隔离与容器映射规则）；容器 `.ingest-tmp` 复制/清理与归属；下载目标路径/覆盖/原子写/哈希校验/失败清理、1 GiB 上限、错误与输出脱敏；退出码 0/1/2 |
| `src/cmd/feedstock-connector`、`src/cmd/feedstock-connector-agent` | 两个二进制入口、`health --config` 探测与退出码、版本/commit 注入与发布版本（主 `feedstock-connector <版本>`、agent `feedstock-connector-agent <版本>`）；`__setup`/引导模式接线 |

> 覆盖项随测试演进；以 `go test` 输出与各测试文件为准。

## 安装器、包内容与静态测试（`tests/connector/`）

| 脚本 | 重点覆盖 |
| --- | --- |
| `test-standalone-install.sh` | 使用从已提交快照构建的真实 Linux 独立包 + 本地 fake 中心（`tests/connector/fake_center.py`）与隔离 `HOME`/`XDG`/安装目录/端口：参数与包完整性预检、首次安装布局/权限/全局 CLI 与 `feedstock-connector-agent`/指针、`status`/`info`/`mcp config`/`logs`、`--mcp-port`/`MCP_PORT` 与升级保留、`--reconfigure` 换端口与未 `--reconfigure` 变更端口拒绝、升级保留 `data/` 与身份/PAT/证书/CA 并清理旧版 agent 工具残留、CLI/agent CLI 冲突/旧 marker/`--force-cli`/`--cli-dir`、旧 Node 布局同目录升级与旧进程停止、宿主系统信任（真正跳过/已信任/安装/失败继续/`install.env` 状态，fake root/命令）、agent CLI 帮助/版本与 `--work-root` 参数边界（下载/接入业务闭环由 Go 单测与部署实栈覆盖）、卸载（默认保留数据/多实例保护/`--purge-data`/移除两入口与旧残留）、无旧 helper/Node/旧二进制/`skills/` 残留 |
| `test-container-install.sh` | 使用已构建容器离线包（缺省或与 HEAD 不一致时自动重建）+ 真实 Docker + 本地 fake 中心，隔离 Compose 项目/`HOME`/`XDG`/安装目录/端口：首次安装（一次性容器 bootstrap setup、`app/bin` 两二进制与无旧二进制、Compose、`connector.env` 0600、`data` 挂载到 `/data`、非 root、host 网络、`FEEDSTOCK_CONNECTOR_WORK_ROOT` 注入、MCP 五工具/`initialize.instructions`/指南/宿主工作根、`install.env`/`install-info.txt`、全局 CLI 与 agent CLI/指针、`status`/`info`/`mcp config`/`logs`）、升级保留 `data/` 与 agent CLI（复用镜像）、`--reconfigure` 换端口重建容器、未 `--reconfigure` 变更端口拒绝、`stop`/`start`、卸载（`compose down`/不删卷/不删镜像/保留 `data/`/CLI 归属清理/移除 agent CLI 与旧残留）、无旧 helper/Node/旧二进制/`skills/` 残留 |
| `test-windows-files.sh` | Windows 包资产静态检查（Linux 上执行，不运行 Windows 原生）：`src/connector/windows` 薄转发入口/控制入口/安装器/卸载器/托盘脚本/README/config 必需文件；`.cmd`（ASCII + CRLF）与含中文 `.ps1`（UTF-8 BOM + CRLF）编码、C0 控制字符与括号平衡；marker/转发链（`connector.cmd/.ps1`→`app\bin\feedstock-connector.exe` + 控制入口 env、包根入口→`bin\feedstock-connector.exe`、CLI `.cmd/.ps1`→`feedstock-connector-cli.exe`、托盘/安装/卸载入口）；安装器（bootstrap setup、宿主 `ca trust`、CLI helper exe/`feedstock-connector-agent.exe`/PATH/指针 ACL/快捷方式/注册项、`-ListenPort`/`-McpPort`、旧 Node 进程匹配、旧 agent 工具清理与卸载入口）；卸载器（确认/`-Yes`/`-PurgeData`/临时副本/helper 与旧 agent 工具清理）；托盘（WinForms 菜单、Go 二进制 serve、`connector.pid`、`mcp config --client`、单实例）；去 Node 运行期/源码/实现文档/旧 helper/`skills/`/旧二进制/秘密/构建机路径；若已有构建好的 Windows zip，额外校验 19 文件/两 `.exe` 与禁止项 |
| `test-package-content.sh` | 对已构建 `tmp/connector-package/`（Linux 独立包、Windows zip）与 `tmp/connector-container-package/` 归档调用 `scripts/check-connector-package.py --require-binaries --require-sha256sums`；解压后 `sha256sum -c SHA256SUMS`；校验两二进制（ELF/PE：`feedstock-connector`、`feedstock-connector-agent`）、`RELEASE-INFO`（版本/commit/模式/平台一致）、`SHA256SUMS` 覆盖完整、包内容精确（Linux 独立包 8 文件 / 容器包 11 文件 / Windows zip 19 文件；容器清单与 `scripts/connector-container-package-files.txt` 一致）与禁止项（Node、JS/TS、`dist/`、`docs/`、旧 helper、`skills/`、旧 agent 工具、秘密、构建机路径）、体积上限；可用 `CONNECTOR_PKG_TAR`/`CONNECTOR_PKG_ZIP`/`CONNECTOR_CONTAINER_TAR` 覆盖归档；至少一个包存在，缺失类型提示并跳过 |
| `test-center-ca-trust.sh` | 中心安装器信任分支（从 `install-center.sh` 的显式测试接缝提取信任函数 + fake root/PATH）：`--trust-system-ca` 非 root `sudo -n` 成功/失败/无权限、root 直装、交互默认回车/拒绝/EOF、`--no-trust-system-ca` 真正跳过（不调用 openssl/sudo、不误报已信任）、CA 缺失、`CA_TRUST_STATE`/`CA_TRUST_STORE` 映射；不触碰宿主信任 |

- 这些测试都在仓库 `tmp/` 下创建隔离安装目录、`HOME`/`XDG_*`、fake 中心与（容器测试的）独立 Compose 项目/端口，不触碰真实 `~/.local/bin`、`~/.config/feedstock-connector`、`/usr/local/bin`、开发栈或人工验收环境；系统信任相关用例使用 fake root 与 fake 命令，不读写真实 `/etc`、`/usr` 或系统证书存储。
- 用例数量随实现演进；以各脚本输出为准。运行安装器测试时不要与 `scripts/e2e-installers.sh`、`scripts/e2e-offline-packages.sh` 的临时栈并行占用同一端口。

## 手动验证与打包

```sh
bash scripts/build-connector-binaries.sh        # 两二进制 → tmp/connector-binaries/
bash scripts/package-connector.sh               # Linux 独立包 / Windows zip → tmp/connector-package/（+ package-info.txt）
bash scripts/package-connector-container.sh     # 连接器 Linux 容器离线包 → tmp/connector-container-package/（+ package-info.txt）
python3 scripts/check-connector-package.py --archive tmp/connector-package/feedstock-connector-<release>-linux-x86_64.tar.gz --require-binaries --require-sha256sums
python3 scripts/check-connector-package.py --archive tmp/connector-package/feedstock-connector-<release>-windows-x64.zip --require-binaries --require-sha256sums
python3 scripts/check-connector-package.py --archive tmp/connector-container-package/feedstock-connector-<release>-linux-<arch>.tar.gz --require-binaries --require-sha256sums
# 解压后校验：cd <解压顶层目录> && sha256sum -c SHA256SUMS
```

- `scripts/package-connector.sh` 支持 `--platform <all|linux|windows>`、`--rebuild`、`--smoke`、`--out-dir`；默认按 `RELEASE-INFO.commit` 与输入无差异复用已有产物，`--rebuild` 强制重建；`--smoke` 额外用解压后的 Linux 包启动连接器并对现有开发栈做一次真实接入冒烟。
- `scripts/package-connector-container.sh` 支持 `--ref <git-ref>`、`--out-dir`、`--rebuild`；校验收包内容门禁、清单一致、`sha256sum -c`、安装器帮助与镜像内无 Node/非 root/两二进制/CA 证书。
- Windows 实机验收（含 Go 两二进制包的安装/CA 信任/接入/取数主链路复验、托盘、全局 CLI PATH/指针 ACL、agent CLI 与 `--work-root`、旧 Node 同目录升级、本地 `/mcp` 5 工具/`mcp config`/agent `download`/`ca`、系统信任）见 [docs/windows-connector-acceptance.md](../../docs/windows-connector-acceptance.md)；本目录的 Linux 静态/沙箱测试不替代实机验收。
- 真实部署、安装/升级/卸载、本地 MCP/下载与敏感扫描见 `scripts/e2e-installers.sh`、`scripts/e2e-offline-packages.sh` 与 [tests/deploy/README.md](../deploy/README.md)。
