# 连接器 Go 打包与安装器改造清单

> 状态：梳理完成，待实施（本文件只做设计与清单，不含代码改动）
> 分支：`engineering/binary-delivery`（worktree `.worktrees/engineering-binary-delivery`）
> 任务：`task-12`；参考：[spec.md](spec.md)、[function-matrix.md](function-matrix.md)（尤其 PKG-01～PKG-20、CFG-08～CFG-10、CLI/AGT 域）、[ADR-0015](../docs/adr/0015-connector-binary-delivery.md)、[center-delivery-map.md](center-delivery-map.md)
> 日期：2026-12-30

## 0. 结论摘要

目标交付模型：

1. **三个 Go 二进制承载全部连接器能力**：`feedstock-connector`（服务 + setup + 全局 CLI + 实例控制）、`feedstock-connector-download`、`feedstock-connector-ingest`；不再交付 Node 运行时、可读 JS/TS 源码、`dist/`、`node_modules`、实现文档、测试或构建脚本。
2. **打包彻底脱离 Node/npm**：`scripts/package-connector.sh` 与 `scripts/package-connector-container.sh` 统一调用 `scripts/build-connector-binaries.sh`（task-9 已新增）和 Go 构建/交叉编译；版本唯一来源为 `src/cmd/feedstock-connector/VERSION`，应用版本/发布版本/commit 由 `RELEASE-INFO` 与 `SHA256SUMS` 固化。
3. **包内容最小化**：三二进制、最小 `install-connector` 引导、薄启动/控制模板、最小 `README.md`、`config.example.json`、`RELEASE-INFO`、`SHA256SUMS`；容器包另含 Compose、镜像与 manifest；Windows 包另含必要 `.cmd`/`.ps1` 转发入口、托盘脚本与图标。
4. **复杂逻辑进 Go，脚本只做必要引导**：全局 CLI、实例控制、setup、CA/TLS/系统信任、status/info/start/stop/logs/use/uninstall/mcp config、download/ingest 均由 Go 实现；Linux 安装器只保留参数解析、目录/端口预检、文件 staging、调用 Go 二进制的编排；Windows 保留安装/卸载/托盘等必要 PowerShell 与薄 `.cmd/.ps1` 转发。
5. **容器镜像去 Node**：`docker/connector.Dockerfile` 改为 Go 多阶段构建 + 最小运行镜像（非 root、CA 证书、直接二进制 entrypoint、无 Node/源码/实现文档）；Compose healthcheck 改用 Go 内置健康探测（或等价无 Node 方案）。
6. **旧 Node 安装可升级**：同目录重跑新安装器覆盖基线 Node 安装，停止旧 Node/托盘进程、替换 `app/` 与入口、保留 `data/`（`connector.json`、`secrets/`、`storage/`）、身份/PAT/CA/TLS/指针/CLI 位置；旧 helper 缺失不阻断升级/卸载；`install.env` 既有字段语义保持。
7. **测试与门禁按外部行为重建**：扩展 `scripts/check-connector-package.py` 覆盖包内容、三二进制、`SHA256SUMS`、`RELEASE-INFO`、Node/源码/实现文档禁止项；重写安装器/Windows 静态测试；保留并改造真实部署实栈验证；新增基线 Node→Go 升级验证；删除 Node 单测/打包校验作为门禁。

建议默认决策（可由 lead 调整）：

| 决策 | 建议 | 备注 |
| --- | --- | --- |
| 包版本/元数据 | 统一 `RELEASE-INFO` + `SHA256SUMS`，退役 Node 风格的 `BUILD-INFO.json` | 版本源 `src/cmd/feedstock-connector/VERSION`；应用/发布/项目版本 + commit 贯穿包名、`install.env`、`--version` |
| `src/connector` 目录去留 | 只保留打包资产：`windows/`、`config.example.json`、`README.md`（重写为最小包说明）、新增 `connector.sh`（Linux 控制入口模板）；删除 Node 源码/测试/构建脚本/package 文件 | 避免路径大迁移，同时彻底移除 Node 实现；后续可再迁移到 `packaging/connector/` |
| Linux 控制入口 | `<安装目录>/connector.sh` 为极薄 shell wrapper：设置控制模式 env 后 `exec "$DIR/app/bin/feedstock-connector" "$@"` | 保留 `connector.sh` 入口名、`bash connector.sh` 兼容、`start/restart --timeout` 直调语义；逻辑在 Go |
| Linux 全局 CLI | 直接把 Go `feedstock-connector` 二进制安装到 CLI 目录（不再装 shell 模板）；旧 `# feedstock-connector-managed: v1` 脚本自动识别升级 | ADR-0015：“Linux 直接安装 Go 二进制”；旧 marker 升级/卸载兼容 |
| Windows 全局 CLI | 保留 `feedstock-connector.cmd` + `feedstock-connector-cli.ps1`（薄转发）+ 同目录 `feedstock-connector-cli.exe`（Go 主二进制副本）与两个 agent `.exe` | 保留 `.cmd/.ps1` 入口/编码/marker/PATH 兼容，同时把实例选择与命令逻辑全部下沉 Go；`feedstock-connector-cli.exe` 避免同名 `.exe` 抢占 `.cmd` |
| Windows 控制入口/应用入口 | `connector.cmd`→`connector.ps1`→`app\bin\feedstock-connector.exe`（控制模式）；包根/app `feedstock-connector.cmd/.ps1`→`bin\feedstock-connector.exe` | `.cmd` ASCII+CRLF；含中文 `.ps1` UTF-8 BOM+CRLF；marker 保留 |
| 容器 setup 调用方式 | 默认保留“一次性容器执行 setup”：`docker run --rm --network host --user ... -v data:/data [-it] <image> setup --install-dir /data ...`（镜像 entrypoint 为 Go 二进制） | 保留 `/data` 配置路径与交互 TTY，避免 host-side setup 的路径映射改造；若 task-6 提供容器逻辑路径映射，可改为宿主侧 Go setup（见 §13 待确认） |
| 容器 ingest/download | 宿主侧 Go 工具/全局 CLI 直接执行；保留 `.ingest-tmp`，退役 `.download-tmp` 与一次性容器 ingest/download | 与 function-matrix §1.2 一致；`feedstock-connector-ingest` 已有容器路径映射 Go 实现 |
| 全局 CLI 安装/冲突/PATH/指针 | Linux 由 Go 隐藏子命令（建议 `internal install-cli`）或安装器内联等价逻辑完成；Windows 保留必要 PowerShell 处理 PATH/ACL/快捷方式/注册项，文件/指针优先走 Go 或复用现有 PowerShell 逻辑 | 包内不再携带 `connector-cli*.sh`/`connector-ca-trust.sh` 等 helper 脚本（见 §13 待确认） |
| 系统信任 | 安装器统一向 setup 传 `--no-install-system-ca`，宿主侧调用 Go `ca trust`/信任实现；失败/拒绝给手工命令并继续，显式跳过真正跳过并写状态 | 遵守 CFG-08～CFG-10 已定边界；删除 `connector-ca-trust.sh` |
| 测试策略 | Go 单测覆盖高风险内部（存储/hash、MCP 契约、setup 参数/信任、实例/指针/路径）；旧 Shell 测试改为外部行为/安装器/包内容门禁；真实部署实栈继续覆盖安装/升级/卸载 | 不逐条复刻 Node 单测，按 function-matrix 场景验收 |

---

## 1. 现状基线（需要改变的点）

| 领域 | 现状 | 位置 |
| --- | --- | --- |
| 连接器实现/版本 | 连接器服务、CLI、setup、实例控制以 TypeScript/Node 实现；包版本取自 `src/connector/package.json` | `src/connector/src/*`、`src/connector/package.json` |
| Go 现状 | 已提交 Go 三二进制骨架与部分核心：`serve`、配置、存储、ingest、HTTP server、fetch、heartbeat、agentcli；MCP/setup 进行中；instance/global CLI 尚未落地，`main.go` 只支持 `serve`/`--version`/`--help` | `src/cmd/feedstock-connector*`、`src/internal/connector/*`、`src/internal/agentcli/*` |
| 新增构建/门禁 | 已有 `scripts/build-connector-binaries.sh`（三二进制构建）与 `scripts/check-connector-package.py`（包内容/大小/三二进制门禁）；版本源已改为 `src/cmd/feedstock-connector/VERSION` | task-9/CI 提交；`spec/versioning.md` 已更新 |
| 独立包构建 | `scripts/package-connector.sh` 调 `src/connector` 的 `npm run build` + `package.mjs`（下载官方 Node 运行时、生成 wrapper/cjs/平台包、`verify-package.ts` 校验），依赖 Node/npm、Node 运行时缓存与 npm 源 | `scripts/package-connector.sh:33,80-86,197-219,280-385,427-573`；`src/connector/scripts/package.mjs` |
| 容器包构建 | 取 `src/connector/package.json` 版本；`docker/connector.Dockerfile` 基于 `node:20-slim` 安装 npm 依赖、编译 TS；运行镜像为 Node；入口 `connector-entrypoint.sh` 调 `node dist/cli.js/server.js`；healthcheck 用 `node -e` 做 TCP 探测 | `scripts/package-connector-container.sh:63-67,104-124,132-190`；`docker/connector.Dockerfile:1-41`；`docker/connector-entrypoint.sh`；`docker/connector-compose.yaml` |
| Linux 独立包内容 | 顶层 `install-connector.sh`、`connector-control.sh`、`connector-cli.sh`、`connector-cli-install.sh`、`connector-ca-trust.sh`、两个 agent 二进制、`bin/feedstock-connector` wrapper、`runtime/bin/node`、`dist/`、`docs/`、`README.md`、`config.example.json`、`BUILD-INFO.json` | `package.mjs:55-99,581-700,760-850`；`src/connector/README.md` |
| Linux 容器包内容 | 顶层 5 个脚本（install/control/cli/cli-install/ca-trust）+ 两个 agent 二进制 + compose + 3 份文档 + `RELEASE-INFO` + `images/`；清单由 `scripts/connector-container-package-files.txt` 共享 | `scripts/connector-container-package-files.txt`；`package-connector-container.sh:132-190,202-226` |
| Windows 包内容 | Node 运行时 `runtime/node.exe`、`dist/`、`bin/feedstock-connector.cjs`、包根应用入口 `.cmd/.ps1`、控制入口模板、全局 CLI 模板、托盘、安装/卸载脚本、`docs/`、`README`、`config`、`BUILD-INFO`；模板与安装/卸载/托盘脚本大量直接调用 `node.exe`/`dist/cli.js`/`dist/server.js`/PID 匹配 `node.exe` | `package.mjs:55-99,229-315,760-850`；`src/connector/windows/*` |
| 安装器 | `install-connector.sh`（容器，878 行）与 `install-connector-standalone.sh`（独立包，1128 行）依赖 Node 包布局、`BUILD-INFO` 版本、`connector-control.sh`/`connector-cli*.sh`/`connector-ca-trust.sh` 模板、一次性容器执行 setup/ingest/download、`.download-tmp` | `scripts/install-connector.sh`；`scripts/install-connector-standalone.sh` |
| 全局 CLI/控制入口 | `scripts/connector-cli.sh`（1403 行 shell）、`scripts/connector-control.sh`（3487 行 shell）、`connector-cli-install.sh`（1060 行）、`connector-ca-trust.sh`（486 行）实现全部实例/控制/信任逻辑 | `scripts/connector-*` |
| Windows 脚本 | `connector.ps1` 90KB 使用 Node/dist/cjs；`install-connector-windows.ps1` 80KB、`uninstall-connector-windows.ps1` 33KB、`feedstock-connector-tray.ps1` 15KB、`feedstock-connector-cli.ps1` 55KB 均与 Node 运行期/模板深度耦合 | `src/connector/windows/*` |
| Node 测试/校验 | `src/connector/test/*.test.ts` 作为连接器单测；`verify-package.ts`（1856 行）做包/安装器/Windows 校验；`tests/connector/test-*.sh`（8 个脚本，约 1.1 万行）直接测试 shell 实现与 Node 包布局 | `src/connector/test/`、`src/connector/scripts/verify-package.ts`、`tests/connector/` |
| E2E/开发栈 | `scripts/e2e-backend.sh` 用 npm 构建 `src/connector/dist`；`tests/e2e/*`、`tests/web/run.sh`、`global-setup.cjs`、`scripts/demo-up.sh`、`seed-demo.py` 启动 `node src/connector/dist/server.js`/`node dist/cli.js`；`scripts/lib.sh` 按 `server.js` 识别并清理进程 | `scripts/lib.sh:158-220`；`scripts/e2e-backend.sh:54-73`；`tests/e2e/backend.py`、`e2e_common.py`；`tests/web/run.sh`、`global-setup.cjs`；`scripts/demo-up.sh`、`seed-demo.py` |
| 部署实栈 | `run_deploy_verification.py`/`run_offline_package_verification.py`/`e2e-installers.sh`/`e2e-offline-packages.sh` 断言旧包文件、`BUILD-INFO.json`、Node runtime、`connector-control.sh` 文案、`.download-tmp`、`connector-ca-trust.sh` 安装副本等 | `tests/deploy/*`、`scripts/e2e-installers.sh`、`scripts/e2e-offline-packages.sh` |

---

## 2. 目标交付模型与职责边界

```text
开发/CI（仅构建期需要 Go 工具链；连接器打包不再需要 Node/npm）
  scripts/build-connector-binaries.sh
    --goos linux|windows --goarch amd64|arm64 --commit <40hex> --version <release>
    -> feedstock-connector / feedstock-connector-download / feedstock-connector-ingest（CGO_ENABLED=0）
  scripts/package-connector.sh
    git archive <commit> -> 构建快照 -> 三二进制（Linux + Windows）-> 包组装
    -> tmp/connector-package/feedstock-connector-<release>-linux-x86_64.tar.gz
    -> tmp/connector-package/feedstock-connector-<release>-windows-x64.zip
  scripts/package-connector-container.sh
    已提交快照 -> docker build（Go 多阶段）-> images/connector.tar + 宿主三二进制
    -> tmp/connector-container-package/feedstock-connector-<release>-linux-<arch>.tar.gz

目标机（不需要 Node/npm、不需要 Go）
  解压包 -> bash install-connector.sh 或 install-connector-windows.cmd
    -> staging app/：app/bin/ 三二进制 + 必要入口/托盘/Compose
    -> setup：调用 Go 二进制（容器经镜像一次性容器；独立包/Windows 直接执行）
    -> 宿主侧系统信任：调用 Go 实现（或等价宿主流程）
    -> 启动/健康检查：Go 控制入口
    -> 全局 CLI + agent 工具 + 当前指针 + 安装状态
  运行：
    Linux 独立包  app/bin/feedstock-connector serve --config data/connector.json（后台）
    Linux 容器包  docker compose ... up -d（镜像内同一 Go 二进制 serve）
    Windows      托盘/控制入口启动 app\bin\feedstock-connector.exe serve --config data\connector.json
  运维：
    <安装目录>/connector.sh（或 connector.cmd） + 全局 CLI feedstock-connector + agent 工具
```

职责边界（与 function-matrix §1.2/§1.3 对齐）：

| 层 | 保留/负责 | 迁移目标 |
| --- | --- | --- |
| 用户入口名 | `install-connector.sh`、`install-connector-windows.cmd/.ps1`、`<安装目录>/connector.sh`、`<InstallDir>\connector.cmd/.ps1`、`feedstock-connector`、`feedstock-connector-download`、`feedstock-connector-ingest` | 不改名、不改已文档化参数/退出码/JSON 字段语义 |
| Go 二进制 | `serve`、`setup`、全局 CLI 全部命令、实例控制全部命令、`mcp config`、`ca download/trust`、download/ingest 实现、健康探测 | task-5/6/7 产出 + `src/cmd/feedstock-connector/main.go` 分派接线 |
| 安装/引导脚本 | 选项解析、目录/端口/冲突预检、文件 staging/回滚、调用 Go、UNIX/PowerShell 文件/权限/快捷方式/PATH/注册表/托盘等 OS 必需动作 | 删除 Node/旧 helper 依赖；复杂状态判断/实例逻辑/信任逻辑尽量下沉 Go |
| 包内 helper | 仅保留薄 `connector.sh`（Linux 控制模板）与 Windows 必要 `.cmd/.ps1` 转发/安装/卸载/托盘；无 `connector-control.sh`/`connector-cli*.sh`/`connector-ca-trust.sh`/`cjs` | 旧 helper 可在实现期暂留但最终不入包、不入安装目录 |
| 构建/打包 | Go 交叉编译、平台包组装、`RELEASE-INFO`、`SHA256SUMS`、包内容门禁 | 删除 Node 运行时下载、npm 构建、TS 编译、`package.mjs`、`verify-package.ts`、`build-agent-cli.sh` |

---

## 3. 包内容布局

通用约定：

- 顶层目录名：Linux 独立包 `feedstock-connector-<release-version>-linux-x86_64/`、容器包 `feedstock-connector-<release-version>-linux-<arch>/`、Windows `feedstock-connector-<release-version>-windows-x64/`（沿用现有命名/平台标签）。
- 应用版本：`src/cmd/feedstock-connector/VERSION`；发布版本 `<应用版本>-<commit 前 9 位>`；项目版本根 `VERSION`；与 `spec/versioning.md` 一致。
- 三二进制：Linux 文件名无后缀、0755；Windows 为 `.exe`；均 `CGO_ENABLED=0`、`-trimpath -buildvcs=false -s -w`；主二进制注入 `-X main.appCommit=<commit>`，两个 agent 工具注入 `-X github.com/original-coding/feedstock/src/internal/agentcli.Version=<release-version>`。
- `RELEASE-INFO`（统一替代 `BUILD-INFO.json`）：
  ```ini
  name=feedstock-connector
  format=1
  version=<应用版本>
  release_version=<应用版本>-<短 commit>
  project_version=<VERSION>
  commit=<40 位 commit>
  created_at=<UTC ISO8601>
  pattern=standalone|windows|container
  platform=linux-x86_64|windows-x64|linux-amd64|linux-arm64
  # 容器包另有：image=feedstock-connector:<release>
  ```
- `SHA256SUMS`：GNU sha256sum 格式，按相对路径排序；覆盖包内除 `SHA256SUMS` 自身外的所有文件（含二进制、脚本、README、config、`RELEASE-INFO`、容器 `images/*`）；解压目录内 `sha256sum -c SHA256SUMS` 必须全通过；Windows zip 由 Python 校验。
- 最小说明：`README.md` 只含平台安装/升级/卸载、常用命令、MCP 配置入口、数据目录、安全提示；**不含**实现/协议/设计/验收/ADR 文档。完整文档仍在仓库 `docs/connector*.md`。
- `config.example.json`：保留现有 18 字段示例（可随配置字段只做向后兼容增补）；包内可参考，不写秘密。
- 不包含：`runtime/`、`node`/`node.exe`、`dist/`、`*.js/*.mjs/*.cjs/*.ts/*.tsx`、`package.json`/`package-lock.json`/`tsconfig.json`、`node_modules`、`src/`、`tests/`、`skills/`、`docs/`（实现文档）、`connector-control.sh`/`connector-cli*.sh`/`connector-ca-trust.sh`、旧 `BUILD-INFO.json`、秘密/构建机路径/缓存。

### 3.1 Linux 独立包

包内容：

```text
feedstock-connector-<release>-linux-x86_64/
  install-connector.sh        # 安装/升级引导（Linux 独立包版）
  connector.sh                # 实例控制入口薄模板（安装到 <安装目录>/connector.sh）
  feedstock-connector         # Go 主二进制（含 serve/setup/全局 CLI/控制）
  feedstock-connector-download
  feedstock-connector-ingest
  config.example.json
  README.md                   # 最小使用说明
  RELEASE-INFO
  SHA256SUMS
```

安装后布局（保留既有目录名与数据位置）：

```text
<安装目录>/
  app/
    bin/feedstock-connector
    bin/feedstock-connector-download
    bin/feedstock-connector-ingest
  data/                       # connector.json、secrets/、storage/（保留）
  connector.sh                # 0755；薄 wrapper -> app/bin/feedstock-connector（控制模式）
  install.env                 # 0644；保留既有字段语义
  logs/                       # 运行时日志（按需创建）
  .run/                       # 后台 pid（按需创建）
  # 不生成 install-info.txt（沿用独立包现状）
```

- `app/` 不再含 `dist/`、`runtime/`、`docs/`、`config.example.json`、`README.md`、旧脚本；最小说明/示例只在解压包根目录（如需卸载后保留示例，用户自行留存；文档口径统一）。
- 全局 CLI/agent 工具安装在 CLI 目录（默认 root `/usr/local/bin`、普通用户 `$HOME/.local/bin`，`--cli-dir` 覆盖），不依赖 `<安装目录>/app`。
- 控制入口 `connector.sh` 为通用模板，不区分 standalone/container；内容仅定位自身目录并 exec `app/bin/feedstock-connector`，通过内部环境标记进入“实例控制模式”（详见 §4.1）。

### 3.2 Linux 容器离线包

包内容：

```text
feedstock-connector-<release>-linux-<arch>/
  install-connector.sh        # 容器离线包安装/升级引导
  connector.sh                # 实例控制入口薄模板（宿主机控制用）
  feedstock-connector         # 宿主机 Go 二进制（全局 CLI/控制/setup 引导）
  feedstock-connector-download
  feedstock-connector-ingest
  docker/connector-compose.yaml
  config.example.json
  README.md                   # 最小使用说明
  RELEASE-INFO
  SHA256SUMS
  images/
    manifest.env              # IMAGE_FORMAT/ARCH/NAME/FILE（沿用现有键名）
    connector.tar             # docker save 的 Go 连接器镜像
```

镜像内容（`docker/connector.Dockerfile` 目标）：

```text
/app/bin/feedstock-connector
/app/bin/feedstock-connector-download
/app/bin/feedstock-connector-ingest
/etc/ssl/certs/...            # ca-certificates（连接器出站 TLS/中心校验）
# 非 root 用户 10001:10001；无 Node/npm、无源码、无 docs、无 runtime/dist
ENTRYPOINT ["/app/bin/feedstock-connector"]
CMD ["serve", "--config", "/data/connector.json"]
```

- 容器包同时携带三宿主二进制：用于宿主侧全局 CLI/agent 工具、实例控制（status/info/start/stop/logs/...）、host-side ingest/download、ca/mcp config、以及 `docker run image setup` 之外的宿主侧入口；容器镜像内也包含三二进制（function PKG-19）。
- 安装后宿主机布局：

```text
<安装目录>/
  app/
    bin/feedstock-connector
    bin/feedstock-connector-download
    bin/feedstock-connector-ingest
    docker/connector-compose.yaml
  data/                       # 挂载到容器 /data（connector.json、secrets、storage、.ingest-tmp）
  connector.sh                # 0755；薄 wrapper
  connector.env               # 0600；COMPOSE_PROJECT_NAME/CONNECTOR_IMAGE/CONNECTOR_PORT/CONNECTOR_DATA_DIR/CONNECTOR_UID/HOST_GID
  install.env                 # 0644；容器字段（INSTALL_KIND=container、PROJECT_NAME、CONNECTOR_*、HOST_*、GLOBAL_CLI_PATH 等）
  install-info.txt            # 0644（沿用容器安装摘要）
```

- 容器运行时只挂载 `<安装目录>/data:/data`（host 网络、无端口发布、非 root `CONNECTOR_UID:HOST_GID`）；`app/` 不挂载进容器。
- `docker/connector-compose.yaml` 保留：host 网络、无 ports、`restart: unless-stopped`、`stop_grace_period: 30s`、`user`、`volumes`、`command: ["serve","--config","/data/connector.json"]`；healthcheck 改为镜像内 Go 健康探测（见 §4.4/§5.4），删除 `node -e`。
- 容器 setup 默认用一次性容器运行镜像内 Go 二进制（`docker run --rm --network host --user ... -v data:/data [-it] <image> setup --install-dir /data ...`）；`ingest`/`download`/`ca`/`mcp config`/控制命令全部宿主侧 Go 执行，不再进入容器、不再需要 `.download-tmp`。`docker/connector-entrypoint.sh` 删除（entrypoint 即 Go 二进制；`docker run image setup ...` 由参数覆盖 CMD）。

### 3.3 Windows 包

zip 包内容：

```text
feedstock-connector-<release>-windows-x64/
  install-connector-windows.cmd/.ps1    # 安装/更新入口（保留 PowerShell 必要逻辑）
  uninstall-connector-windows.cmd/.ps1  # 卸载入口
  feedstock-connector.cmd/.ps1          # 包根/应用入口（setup/serve/ingest/--help/--version）-> bin\feedstock-connector.exe
  connector.cmd/.ps1                    # 实例控制入口模板 -> app\bin\feedstock-connector.exe
  feedstock-connector-cli.cmd/.ps1      # 全局 CLI 模板（安装到 CLI 目录；.ps1 转发到同目录 helper exe）
  feedstock-connector-tray.cmd/.ps1     # 托盘启动/后台应用
  feedstock-connector.ico
  bin/
    feedstock-connector.exe
    feedstock-connector-download.exe
    feedstock-connector-ingest.exe
  config.example.json
  README.md
  RELEASE-INFO
  SHA256SUMS
```

安装后布局：

```text
<InstallDir>/
  app/
    bin/feedstock-connector.exe
    bin/feedstock-connector-download.exe
    bin/feedstock-connector-ingest.exe
    feedstock-connector.cmd/.ps1   # 可选保留，兼容 app 内直跑；指向同目录 bin\*.exe
    feedstock-connector-tray.cmd/.ps1
    feedstock-connector.ico
  data/                            # connector.json、secrets\、storage\（保留）
  logs\                            # connector/tray 日志与 pid（按需创建）
  connector.cmd/.ps1               # 实例控制入口（指向 app\bin\feedstock-connector.exe）
  uninstall-connector-windows.cmd/.ps1
  install.env                      # UTF-8 BOM + CRLF；既有字段 + 新 helper 记录
  install-info.txt
```

CLI 目录（默认优先 HKCU Path 中可写目录如 `%LOCALAPPDATA%\Microsoft\WindowsApps`，否则 `<InstallDir>\bin` 并追加 HKCU Path，`-CliDir` 覆盖）：

```text
<cli-dir>/
  feedstock-connector.cmd          # ASCII+CRLF；marker；转发到 feedstock-connector-cli.ps1
  feedstock-connector-cli.ps1      # UTF-8 BOM+CRLF；薄转发到 feedstock-connector-cli.exe
  feedstock-connector-cli.exe      # Go 主二进制副本（全局 CLI）
  feedstock-connector-download.exe
  feedstock-connector-ingest.exe
```

- 新增 `feedstock-connector-cli.exe`（Go 主二进制副本，非 PATH 同名 `.exe`）：避免 `feedstock-connector.exe` 抢占 `feedstock-connector.cmd`，同时让 `.cmd/.ps1` 保持薄入口与 marker。`install.env` 记录 `GLOBAL_CLI_PATH`、`GLOBAL_CLI_HELPER`，新增 `GLOBAL_CLI_BINARY`（旧安装缺失该字段时升级补写）。
- `app\` 不包含 `runtime\`、`dist\`、`bin\feedstock-connector.cjs`、`docs\`、`README.md`、`config.example.json`、`skills\`（沿用 Windows 验收口径并统一到 Linux 形态）。
- 不注册 Windows Service；托盘继续 PowerShell/WinForms，但启动/停止/复制 MCP 信息等通过 Go 二进制完成，停止进程时按新 Go 进程命令行/pid 核对归属，并兼容基线 Node 进程的 `node.exe + server.js + 配置路径` 匹配（迁移期）。

### 3.4 包边界矩阵（三形态）

| 项 | Linux 独立包 | Linux 容器包 | Windows 包 |
| --- | --- | --- | --- |
| 三二进制 | 顶层（Linux ELF） | 顶层宿主二进制 + 镜像内 `/app/bin` | `bin/*.exe` |
| 安装入口 | `install-connector.sh` | `install-connector.sh` | `install-connector-windows.cmd/.ps1` |
| 控制入口模板 | `connector.sh` | `connector.sh` | `connector.cmd/.ps1` |
| 最小说明/示例 | `README.md`、`config.example.json` | 同左 | 同左 |
| 元数据/完整性 | `RELEASE-INFO`、`SHA256SUMS` | 同左 + `images/manifest.env`、`images/connector.tar` | 同左 |
| 托盘/图标 | 无 | 无 | `feedstock-connector-tray.*`、`.ico` |
| 实现文档 | 无 | 无 | 无 |
| Node/JS/源码/测试/构建脚本 | 无 | 无（含镜像内） | 无 |
| 秘密/构建机路径 | 无 | 无 | 无 |

---

## 4. 安装器与 Go 主二进制调用设计

### 4.1 Go 主二进制需要提供的命令/模式（与 task-6/7/接线对齐）

`src/cmd/feedstock-connector/main.go` 当前仅 `serve`/版本/帮助；打包与安装器依赖以下分派（task-6/7 提供包，需接线；建议 lead 明确由谁修改 `main.go`，tasks 6/7 写范围目前不含包外文件）：

| 入口/模式 | 调用者 | 行为/契约 |
| --- | --- | --- |
| `serve --config <path>` | 独立包后台、容器镜像、Windows 托盘 | 现有 Go `serve`；启动 HTTPS + MCP，优雅退出；日志 JSON lines |
| `setup ...` | 独立包/Windows 安装器直调；容器一次性容器 | 支持 CFG-01/02/03 参数（`--install-dir`、`--listen-port`、`--mcp-port`、`--no-install-system-ca`、`--non-interactive`、`--ca-*`、`--username/--password-file`、`--pat-file`、`--connector-id/--connector-credential`、`--extra-san`、`--public-fetch-origin` 等）；写 `/data` 或 host data 路径；不启动服务；交互 TTY/退出码 130 |
| 全局 CLI 模式（无控制 env） | 用户/脚本/agent 委托 | 实例选择 `--home` > `FEEDSTOCK_CONNECTOR_HOME` > 指针 > 默认；命令：`status`、`info`、`start`、`stop`、`restart`、`logs`、`setup`、`ingest`、`download`、`mcp config`、`ca download/trust`、`use`、`uninstall`、`help`、`--version`；全局 `start/stop/restart` 不接受额外参数；`--json` 白名单、`--` 透传、`--client` 互斥等按 function-matrix CLI/CFG 域 |
| 控制模式（`FEEDSTOCK_CONNECTOR_CONTROL_DIR=<安装目录>`） | `<安装目录>/connector.sh`、Windows `connector.cmd/.ps1` | 固定该实例（不接受 `--home`）；命令面同全局公共命令；直接调用 `start`/`restart` 支持 `--timeout <秒>`；`setup` 拒绝入口管理参数；`uninstall` 按确认/`--purge-data`/`--yes`/指针归属清理；容器形态通过 Docker Compose；独立包通过 pid/日志；Windows 托盘/进程归属 |
| `ca download` / `ca trust` | 用户、安装器宿主信任 | 离线读取 `<data>/secrets/ca.crt`；缺失时从中心获取并校验 TLS + `X-Feedstock-CA-SHA256`；`ca trust` 支持 Linux 五发行版/Windows 根、交互/`--yes`/非交互、复检、手工命令、`install.env` 状态；安装器映射 `--trust-system-ca`/`--no-trust-system-ca`/auto |
| `mcp config [--client|--json]` | 用户/托盘/测试 | Go 离线读取配置/PAT/CA/端口；容器 `/data` 映射为宿主路径；无 Node |
| `download`/`ingest` | 用户/控制入口/agent 工具 | 统一入口委托同一 Go 实现；agent 工具为独立二进制；容器 ingest 保留 `.ingest-tmp` 复制/改写/清理；download 宿主直连、无 `.download-tmp`；`--home` 与容器路径映射 |
| `health --config <path>`（建议新增，供 Compose/等待就绪） | 容器 healthcheck、控制入口、安装器 | 内部/诊断子命令：加载配置，短超时探测 HTTPS 与 MCP 回环监听（不新增 HTTP `/health` 契约，不调用中心）；退出 0/1；日志不泄露秘密。若 Go 不提供，需等价的非 Node 健康探测方案 |
| `internal install-cli`（建议新增，隐藏） | Linux 安装器 | 选择 CLI 目录（root/普通用户/`--cli-dir`）、冲突/旧 marker 判定、原子复制主 CLI+agent 工具、写指针/PATH 提示、更新 `GLOBAL_CLI_PATH`；供独立包/容器安装器共用。若不做，安装器内联等价逻辑，但不得恢复包内外部 helper 脚本 |
| `internal trust-host`（可选） | 安装器 | 若公共 `ca trust` 的非交互/跳过/状态语义不足以匹配安装器流程，暴露与 `ca trust` 同实现的宿主信任入口，供安装器按 `auto|yes|no` 调用并保证“失败继续、显式跳过真正跳过、写状态” |
| 未安装直跑参数（建议保留） | `package-connector.sh --smoke`、手工排障、E2E | function-matrix §1.3 #8 建议保留 `serve --config` 与 `ingest/download --config/--pat/--pat-file`；当前 Go agentcli 只支持 `--home`，若保留直跑需补齐参数/环境变量；否则 smoke 改用已安装布局或 `--home` |

约定：
- 两个 agent 工具共用 `agentcli.Version`（发布版本）；主二进制版本由 `VERSION`+`appCommit` 派生；`--version` 输出发布版本。
- 控制模式 env 仅由控制 wrapper 设置，不暴露为文档化参数；全局 CLI 不设置该 env，且不把 `--home` 传给控制入口。
- 全部命令保持退出码 0/1/2（setup 中断 130）、JSON 字段与输出脱敏约定（function-matrix CLI-18/ERR/SEC 域）。

### 4.2 Linux 独立包安装器（改 `scripts/install-connector-standalone.sh`）

保留外部选项/交互约定（`--install-dir`、`--port`、`--mcp-port`、`--trust-system-ca`/`--no-trust-system-ca`、`--reconfigure`、`--non-interactive`、`--cli-dir`、`--force-cli`、`--` setup 参数及环境变量）。删除：`connector-ca-trust.sh` sourcing、Node/runtime 校验、`BUILD-INFO` 读取（改 `RELEASE-INFO`）、`dist/runtime/bin` staging、`connector-cli-install.sh`/模板复制、直接 `node dist/cli.js` 调 setup/ingest/download。

目标流程：

1. 读取/校验 `RELEASE-INFO`（app/release/project/commit）；校验包必需文件与 `SHA256SUMS`（可调用 `sha256sum -c` 或复用 Go/门禁校验）。
2. 参数/端口/目录预检；识别已有安装与形态；沿用已有 CLI 目录、端口、`INSTALLED_AT`、数据；做全局 CLI 冲突预检（Go `internal install-cli --check` 或内联）。
3. 若已有安装：**先停止旧服务**（优先调用旧 `<inst>/connector.sh stop`，兼容基线 Node 脚本；失败时按 pid + 命令行归属核验后 TERM/KILL：旧 Node 匹配 `node ... app/dist/server.js --config <data>/connector.json`，新 Go 匹配 `feedstock-connector serve --config <data>/connector.json`）。
4. 原子 staging `app/`：仅复制包内 `bin/` 三二进制到 `app/bin/`（0755）；不复制 README/config/docs；切换 `app/`；保留 `data/`；清理旧残留（`skills`、`connector-ca-trust.sh`、旧 `app/dist|runtime|docs`、旧 `.download-tmp`、旧 pid 残留、临时目录）。
5. 写入/复制 `connector.sh`（薄模板，0755）；写 `install.env`（保留字段：`INSTALL_FORMAT=1`、`INSTALL_KIND=standalone`、`INSTALL_DIR`、`APP_DIR`、`DATA_DIR`、`CONNECTOR_DATA_DIR`、`CONNECTOR_PORT`、`MCP_PORT`、`SOURCE_*`、`INSTALLED_AT`、`UPDATED_AT`、`GLOBAL_CLI_PATH`；可增 helper 字段）。
6. 安装/更新全局 CLI 与 agent 工具、写指针：调用 Go `internal install-cli` 或安装器内联等价逻辑（root/普通用户默认目录、`--cli-dir`、`--force-cli`、旧 marker 自动更新、未知文件冲突退出 3、符号链接不写穿、PATH 提示、指针 0700/0600）。
7. 首次安装 / `--reconfigure` / 缺少 `connector.json`：直接执行
   ```bash
   "$TARGET/app/bin/feedstock-connector" setup \
     --install-dir "$DATA_DIR" --listen-port "$EFFECTIVE_PORT" --mcp-port "$EFFECTIVE_MCP_PORT" \
     --no-install-system-ca [--non-interactive] [...SETUP_ARGS]
   ```
   （交互 TTY 由 Go 处理；写入后 Go 重新加载校验；失败不启动服务。）
8. 宿主系统信任：按 `effective_trust` 映射：
   - `no`（`--no-trust-system-ca`）：调用 Go 信任入口的 skip 模式或写 `CA_TRUST_STATE=skipped`/`CA_TRUST_STORE` 并输出“已跳过/未检查”；
   - `yes`（`--trust-system-ca`）：调用 Go 信任入口（`--yes`，不询问确认）；
   - `auto`：交互 TTY 走 Go 交互确认（默认是/EOF 取消）；非交互调用 Go 尝试安装（仅 root/`sudo -n`），失败/拒绝不阻塞安装并输出手工命令；统一由 Go 写状态与手工命令。
   - 升级且 `secrets/ca.crt` 存在时同样处理（除非显式跳过）。
9. 启动并等待：`"$TARGET/connector.sh" start --timeout 30`（Go 控制入口；后台 `serve`、pid `.run/connector.pid`、日志 `logs/connector.{out,err}.log`、端口就绪）；首次/升级是否自动启动沿用现有行为；失败保留安装现场并提示 `logs`。
10. 输出摘要（安装/数据目录、版本/commit、端口、MCP 地址、CLI 路径、控制入口）；不打印秘密。`--reconfigure` 变更端口/MCP 端口沿用现有校验（未 `--reconfigure` 拒绝）。

### 4.3 Linux 容器包安装器（改 `scripts/install-connector.sh`）

保留外部选项/交互约定（`--install-dir`、`--project-name`、`--port`、`--mcp-port`、`--trust-system-ca`/`--no-trust-system-ca`、`--cli-dir`、`--force-cli`、`--reconfigure`、`--non-interactive`、`--` setup 参数、环境变量）。删除：Node/helper 文件检查与复制、`node dist/cli.js` 一次性容器、`.download-tmp` 路径、`connector-ca-trust.sh` sourcing/安装、`connector-cli*.sh` 模板安装、`docs` 复制。

目标流程：

1. 校验 `images/manifest.env`、镜像文件、架构、`RELEASE-INFO`、`SHA256SUMS`、必需文件（`install-connector.sh`、`connector.sh`、三宿主二进制、`docker/connector-compose.yaml`、`config.example.json`、`README.md`）。
2. 参数/项目/端口/网络预检；读取旧 install.env/connector.env；沿用项目/网络/端口/CLI 目录；全局 CLI 冲突预检。
3. 若已有安装：先停旧服务（旧 `<inst>/connector.sh stop`；或旧 `connector.env` + 旧 compose `down`；基线 Node 容器同样通过旧 compose/旧控制入口停止）；保留 `data/`。
4. `docker load` 镜像（同架构已有镜像可复用），retag 为 `<project>-connector:<release>`；校验镜像架构。
5. staging `app/`：复制三宿主二进制到 `app/bin/`、`docker/connector-compose.yaml`；写 `connector.sh`；写 `connector.env`（`COMPOSE_PROJECT_NAME`、`CONNECTOR_IMAGE`、`CONNECTOR_PORT`、`CONNECTOR_DATA_DIR`、`CONNECTOR_UID`、`HOST_GID`，0600）与 `install.env`（容器字段 + `GLOBAL_CLI_PATH`）；清理旧 helper/文档/skills/临时目录。
6. 首次/`--reconfigure`/缺少配置：**先确保镜像已加载**，再以一次性容器运行 Go setup（数据目录挂载 `/data`）：
   ```bash
   docker run --rm --network host --user "$CONNECTOR_UID:$HOST_GID" -v "$DATA_DIR:/data" [-it] \
     "$CONNECTOR_IMAGE" setup --install-dir /data --listen-port "$PORT" --mcp-port "$MCP" \
     --no-install-system-ca [--non-interactive] [...SETUP_ARGS]
   ```
   - 镜像 entrypoint 为 Go 二进制，无 Node/入口脚本；交互 TTY 保持；配置内路径为 `/data/...`；先 `compose down` 停旧服务。
   - 备选（若 task-6 支持容器逻辑路径映射）：宿主侧 `app/bin/feedstock-connector setup --install-dir "$DATA_DIR" --container-data-dir /data ...`，彻底去掉一次性容器；见 §13。
7. 宿主侧系统信任：同独立包，通过 Go 信任实现（`--home "$TARGET"` 或 internal 入口；读宿主 `<data>/secrets/ca.crt`，更新 `install.env`）；失败继续。
8. 启动并等待：`"$TARGET/connector.sh" start --timeout 60`（Go 控制入口执行 compose up，等待健康；或 compose up + 健康探测）；容器 healthcheck 由 Go `health` 提供。
9. 全局 CLI + 两 agent 工具 + 指针：Go `internal install-cli` 或内联；安装宿主侧 agent 工具（不依赖 Docker/Node）；容器 `ingest` 走宿主 Go（`.ingest-tmp`）。
10. 摘要输出（安装/数据目录、端口、MCP、CLI、控制入口、镜像）；不打印秘密；`install-info.txt` 保留容器形态。

说明：
- `connector.sh`/全局 CLI 的 `status`/`info`/`start`/`stop`/`restart`/`logs`/`mcp config`/`ca`/`uninstall` 使用宿主 Go 二进制与 Docker Compose；Docker 不可用时按 CLI-19 降级（`status --json` 仍输出、`info`/`mcp config`/`ca` 离线可用）。
- 容器 `download` 不再使用 `.download-tmp`：`feedstock-connector-download` 在宿主直连连接器取数并写 `--out`；`connector.sh download` 委托同一 Go 实现。旧 `.download-tmp` 残留由升级/启动清理。
- 容器 `ingest` 不挂载宿主源文件；宿主工具复制到 `<data>/.ingest-tmp/<任务>/` 并改写为 `/data/...`，清理/陈旧/权限规则保持（ING-10）。`setup`/`start` 清理陈旧 `.ingest-tmp` 的行为保留（由 Go 实现）。
- 不自动移除本机已加载镜像；卸载仅 `compose down` 不删卷。

### 4.4 Windows 安装器、转发与托盘

**`.cmd/.ps1` 转发链**（所有 `.cmd` 保持 ASCII+CRLF、`.ps1` 保持 UTF-8 BOM+CRLF；marker `rem/# feedstock-connector-managed: v1` 保留于本项目文件）：

| 入口 | 位置 | 目标 | 说明 |
| --- | --- | --- | --- |
| `install-connector-windows.cmd` → `.ps1` | 包根 | 安装/更新脚本 | 保留 PowerShell 必要逻辑（目录/端口/文件/PATH/快捷方式/注册项/托盘） |
| `uninstall-connector-windows.cmd` → `.ps1` | 包根/安装目录 | 卸载脚本 | 保留确认/`-Yes`/`-PurgeData`/归属清理/自删除提示 |
| `feedstock-connector.cmd` → `.ps1` | 包根/app | `bin\feedstock-connector.exe`（或 `app\bin\...`） | 包内/安装后直跑 `setup`/`serve`/`ingest`/`--help`/`--version`；转发全部参数与退出码 |
| `connector.cmd` → `.ps1` | 包根模板/安装目录根 | `app\bin\feedstock-connector.exe` | 设置 `FEEDSTOCK_CONNECTOR_CONTROL_DIR=$PSScriptRoot`，进入控制模式；支持 `start/restart --timeout`；`uninstall` 委托卸载脚本或 Go（保留自删除安全） |
| `feedstock-connector-cli.cmd` → `.ps1` | 包根模板/CLI 目录 | `feedstock-connector-cli.exe`（同目录 helper） | 全局 CLI；`.ps1` 仅定位 helper exe 并转发 `@args`、返回 `$LASTEXITCODE`；无实例逻辑 |
| `feedstock-connector-tray.cmd` → `.ps1` | 包根/app | 托盘脚本 | 启动 `app\bin\feedstock-connector.exe serve --config ...`；菜单调用 Go 二进制（status/mcp config 等）；不调用 Node |
| `feedstock-connector-cli.exe`、agent `.exe` | CLI 目录 | Go 二进制 | 由安装器从包 `bin\` 复制/重命名；所有权按 `--version`/`install.env`/marker 判定 |

**Windows 安装流程**（改 `src/connector/windows/install-connector-windows.ps1`）：

1. 解析参数（保持 `-InstallDir`、`-CliDir`、`-ListenPort`、`-McpPort`、`-ForceCli`、`-AutoStart`/`-NoAutoStart`、`-Start`、`-Reconfigure`、`-TrustSystemCa`/`-NoTrustSystemCa`、`-NoPrompt`、`-Status`、`-SetupArgs`）；读取 `RELEASE-INFO` 版本/commit（不再读 `BUILD-INFO.json`），校验包内必需文件与 `SHA256SUMS`。
2. 校验目录/`install.env`/指针/端口/形态；已有安装先停止旧服务：
   - 旧 `<InstallDir>\connector.cmd stop`（兼容基线 Node 脚本），随后/失败时按 pid + CIM 命令行核对：旧 Node 匹配 `node.exe` + `server.js` + 本安装 `data\connector.json`；旧托盘匹配 `powershell.exe` + 本安装 tray 脚本/InstallDir；不匹配只清陈旧 pid、不误杀；CIM 不可用保守不杀。
3. staging `app\`：复制 `bin\*.exe`、app 入口/tray/icon；替换旧 `runtime\`、`dist\`、`bin\feedstock-connector.cjs`、旧 `app\docs` 等；清理 `<InstallDir>\skills`、`data\skills`、旧 helper/临时残留；保留 `data\`。
4. 写入 `connector.cmd/.ps1`、卸载脚本（覆盖为当前版本）、`install.env`（UTF-8 BOM+CRLF）、`install-info.txt`；保留/更新 `INSTALLED_AT`、`CONTROL_ENTRY`、`GLOBAL_CLI_HELPER`、`CLI_DIR`、`PATH_ENTRY_ADDED`、`CA_TRUST_*` 等字段；新增 `GLOBAL_CLI_BINARY`。
5. 首次/`-Reconfigure`/缺配置：直接调用
   ```powershell
   & "$InstallDir\app\bin\feedstock-connector.exe" setup --install-dir "$DataDir" `
       --listen-port $port --mcp-port $mcpPort --no-install-system-ca [--non-interactive] @SetupArgs
   ```
   （`-McpPort`/`MCP_PORT` 默认 `listen_port+1`；拒绝 `-SetupArgs` 中的管理参数；setup 后回读 `connector.json` 校准端口。）
6. 宿主系统信任：将 `-TrustSystemCa`/`-NoTrustSystemCa`/`-SetupArgs` 中的 `--install-system-ca`/`--no-install-system-ca` 映射为 Go 信任入口调用；Windows CurrentUser/LocalMachine 根、`certutil`、交互确认/`--yes`/非交互、复检、手工命令与 `CA_TRUST_STATE`/`CA_TRUST_STORE` 由 Go/统一实现；失败/拒绝继续安装。
7. 安装全局 CLI：`.cmd/.ps1` + `feedstock-connector-cli.exe` + 两 agent `.exe` 到 CLI 目录；执行冲突/旧 marker/PATH 处理、指针写入与 `icacls` 收紧 ACL（保留必要 PowerShell；具体实例选择/命令逻辑在 Go）。
8. 快捷方式、卸载注册项、PATH 项、自启；按 `-Start`/`-AutoStart`/`-NoAutoStart` 启动托盘/服务并等待就绪（Go 控制/托盘）。
9. 摘要输出（目录、版本、端口、MCP、CLI、托盘、信任状态）；不打印秘密。

**Windows 卸载**：保留 `uninstall-connector-windows.ps1` 的确认/`-Yes`/`-PurgeData`/归属清理/自删除提示；先停托盘/连接器（调用 Go 控制 `stop` 或 pid/CIM 核对，兼容基线 Node 进程）；清理 `app\`、日志、`connector.cmd/.ps1`、`install.env`、`install-info.txt`、卸载脚本自身、快捷方式/注册项；按指针归属清理 CLI 目录的 `.cmd/.ps1`、`feedstock-connector-cli.exe`、两 agent `.exe`（兼容旧安装无 helper exe）、PATH 项与指针；默认保留 `data\`；`--purge-data` 前校验数据目录位于安装目录内；self-delete 占用时提示手动删除。全局 CLI `uninstall` 与 `connector.cmd uninstall` 行为一致（委托同一实现）。

**Windows 托盘**：保留 PowerShell/WinForms 托盘（品牌图标、菜单、单实例、无控制台窗口、自启快捷方式）；启动连接器改为 `app\bin\feedstock-connector.exe serve --config data\connector.json`，退出/重启/Status/Copy MCP info 调用 Go 二进制或控制入口；PID/日志与进程归属按新 Go 进程核对；不调用 Node。

### 4.5 全局 CLI 安装、所有权与多实例

**Linux**：
- 安装：将包顶层 `feedstock-connector` 复制到 CLI 目录，agent 工具同目录；原子写 + 0755；`install.env` 记录 `GLOBAL_CLI_PATH`。
- 冲突：目标不存在 → 安装；目标是本项目旧 shell CLI（`# feedstock-connector-managed: v1`）或本项目 Go 二进制（如 `--version` 识别/历史记录/同路径）→ 升级替换；未知同名文件 → 交互确认默认取消，非交互拒绝并提示 `--cli-dir`/`--force-cli`（沿用退出码 3 语义）；目录/符号链接不写穿；`--force-cli` 只替换目标本身。
- 指针：`${XDG_CONFIG_HOME:-~/.config}/feedstock-connector/current`，目录 0700、文件 0600，原子写/校验同 CLI-04；`use` 校验后更新；`--home`/env 不改指针。
- PATH 提示：不自动修改 profile。
- 卸载：仅当指针为 self 时删除本项目 CLI/agent/指针；校验目标归属（旧 marker 或 Go 二进制归属/记录路径），未知/缺失/其他指针保守保留并提示；多实例不误删。

**Windows**：
- 安装位置/冲突/PATH 规则沿用 PKG-16；新增 `feedstock-connector-cli.exe`；旧 `.cmd/.ps1` marker 自动升级；未知同名文件交互默认取消/非交互拒绝/`-ForceCli`；目录/重解析点不写穿；PATH 保留值类型与顺序、不用 `setx`。
- 指针 `%LOCALAPPDATA%\feedstock-connector\current` 当前用户 ACL/重解析点校验；Go/PowerShell 均可实现，需保持 CLI-04 语义。
- 卸载按归属清理 `.cmd`、`.ps1`、helper exe、agent exes、PATH 项、指针；仅 pointer self；旧安装缺少 helper 字段时不误删/不失败。

**Agent 工具**：两二进制安装到全局 CLI 同目录；`feedstock-connector` 的 `download`/`ingest` 委托同一实现（内部函数或同目录二进制），保持 `--home` 与实例解析一致；容器形态宿主侧执行、路径映射到宿主数据目录；无 Node/Docker/shell 依赖。

### 4.6 系统信任边界

- 安装器**始终向 setup 传 `--no-install-system-ca`**，宿主侧统一处理（容器内不检查/不提示/不安装）；独立包/Windows 首次与升级同规则；升级且 `secrets/ca.crt` 存在也处理（除非显式跳过）。
- 具体检查/确认/安装/复检/手工命令/状态写入由 Go setup 信任实现承担（task-6 已覆盖 Linux 五发行版 + Windows 根）；删除 `connector-ca-trust.sh` 与 PowerShell 中重复的 certutil 实现（保留必要调用/PATH 处理）。
- 安装器调用映射建议：
  - `--no-trust-system-ca`/`CONNECTOR_INSTALL_TRUST_CA=0`/`-NoTrustSystemCa` → 真正跳过（不读 bundle/证书存储），Go 以跳过模式/安装器写 `CA_TRUST_STATE=skipped`、`CA_TRUST_STORE`、手工命令。
  - `--trust-system-ca`/`CONNECTOR_INSTALL_TRUST_CA=1`/`-TrustSystemCa` → Go 强制安装（不再确认；非交互 root/`sudo -n`/certutil）。
  - auto：TTY 让 Go 交互确认（默认是、空回车=是、EOF 取消）；非交互让 Go 尝试安装；失败/拒绝/无权限 → 警告+手工命令并继续安装，退出码不变，不误报已安装/已信任。
- 旧 `CA_TRUST_STATE`/`CA_TRUST_STORE` 字段语义保持；旧安装字段兼容；不修改浏览器 NSS。

---

## 5. 打包脚本与镜像构建改造

### 5.1 二进制构建（`scripts/build-connector-binaries.sh`，task-9 已提供）

- 保留现有参数/行为：`--out-dir`、`--goos linux|windows`、`--goarch amd64|arm64`、`--version`、`--commit`；`CGO_ENABLED=0`、`-trimpath`、`-buildvcs=false`、`-s -w`；主二进制 `main.appCommit`，agent 工具 `agentcli.Version`；三产物全成功才落盘。
- 打包脚本必须**在已提交快照中构建**（或对快照执行 build 脚本），避免把工作区未提交改动/脏 VCS 状态带入交付物：`git archive "$COMMIT"` 导出源码到临时目录，临时目录内复制/调用 `scripts/build-connector-binaries.sh`（ROOT 为快照根）或直接以快照路径作为 `--commit`/source；`build-connector-binaries.sh` 默认从当前源码目录构建，直接在工作区调用会包含未提交代码，需在打包脚本中规避。
- 版本/commit 由打包脚本解析后显式传入，保证 `--version`、`RELEASE-INFO`、`install.env`、包名一致；`src/cmd/feedstock-connector/VERSION` 是唯一应用版本源，不再读 `package.json`。
- 校验：Linux 产物为静态 ELF（`file`/`ldd` 无 Node/动态运行库依赖，可执行）；Windows 产物为 PE（MZ/PE 头，`.exe`）；`--help`/`--version` 可执行（Linux）；agent 工具同版本。可复用 `scripts/check-connector-package.py` 或独立校验。

### 5.2 `scripts/package-connector.sh` 重写（Linux 独立包 + Windows zip）

- 删除：Node/npm 依赖、`src/connector` npm build、`package.mjs`/`verify-package.ts` 调用、Node 运行时下载/校验/缓存（`FEEDSTOCK_NODE_*`、`NODE_DIST_MIRROR`、`SHASUMS256`）、`dist-package/`、`BUILD-INFO`、Node runtime 字段；`--no-build` 的旧语义（复用 `dist-package`）取消或改为复用兼容包（建议移除，保留默认复用 + `--rebuild`）。
- 保留：`--platform all|linux|windows`、`--rebuild`、`--smoke`、`--out-dir`、默认复用规则（改为基于 `RELEASE-INFO.commit` + 相关输入路径无差异/无未提交改动）、产物路径 `tmp/connector-package/`、`package-info.txt` 字段（`platform_selection`、`app_version`、`release_version`、`project_version`、`commit`、tar/windows 路径/大小/sha256/校验摘要、smoke 摘要）。
- 新流程：
  1. 解析 `REF=HEAD`/commit、应用/发布/项目版本；导出已提交快照。
  2. 对快照运行 `build-connector-binaries.sh`：Linux `--goos linux --goarch amd64`、Windows `--goos windows --goarch amd64`（平台选择时只建所选平台）。
  3. 组装 staging：Linux 独立包按 §3.1；Windows zip 按 §3.3（复制/规范化 Windows 模板：`.cmd` ASCII+CRLF、含中文 `.ps1` UTF-8 BOM+CRLF、`.ico` 字节原样）。
  4. 写 `RELEASE-INFO`；生成 `SHA256SUMS`（排序、相对路径，排除自身）；放入包内；生成 tar.gz（0755 保留）与 zip（顶层目录唯一）。
  5. 校验：扩展后的 `check-connector-package.py`（包内容/禁止项/三二进制/SHA256SUMS/RELEASE-INFO/大小），Linux 包解压 `sha256sum -c`、三二进制 `--help`/`--version`、安装器 `--help`；Windows 包静态 PE/编码/必需条目/无 Node/无实现文档。
  6. 可选 `--smoke`：解压 Linux 包，启动包内 `feedstock-connector serve --config <smoke cfg>`；用包内 agent 工具/已安装布局提交一次 `unchanged` 接入；验证在线/停止/日志脱敏（需适配 Go agent CLI 的 `--home`/直跑参数；见 §4.1）。
  7. `package-info.txt` 输出（不含秘密）；保留默认复用判断，输入路径改为 Go 相关路径。
- 输出大小/完整性：记录新包尺寸/哈希；门禁阈值按实测更新，防止 Node/源码回流。

### 5.3 `scripts/package-connector-container.sh` 重写

- 删除：`src/connector/package.json` 版本读取（改 `VERSION`）、Node 镜像构建参数、`NODE_IMAGE`/`NPM_REGISTRY*` 构建参数、`src/connector` 源码上下文、`build-agent-cli.sh` 调用、旧 helper 复制、`docs/*` 复制、`BUILD-INFO`。
- 保留：`--ref`、`--out-dir`、`--rebuild`、按当前主机架构构建（`linux/amd64`/`linux/arm64`）、当前版本已有包/镜像复用、`docker save`、`images/manifest.env` 键名（`IMAGE_FORMAT`、`IMAGE_ARCH`、`IMAGE_CONNECTOR_NAME`、`IMAGE_CONNECTOR_FILE`）、`RELEASE-INFO`（`pattern=container`、`image`、`platform`）、`package-info.txt`（`mode=container-offline-image`、`contents` 按新清单更新、`image_tar_sha256` 等）、`scripts/connector-container-package-files.txt` 精确校验、禁止项扫描、`--help`/语法校验。
- 新流程：
  1. 提交快照导出到 `$WORK/build-src`（`.dockerignore`、`go.mod`、`go.sum`、`src/cmd/feedstock-connector*`、`src/internal`、`src/connector`、`docker/connector.Dockerfile`、`VERSION`、`scripts/build-connector-binaries.sh` 等 Dockerfile/构建需要文件）。
  2. `docker build` 多阶段 Go 镜像（见 §5.4）：`--build-arg APP_COMMIT=<commit>`、`APP_VERSION=<release>`、Go 下载/代理参数；产出 `feedstock-connector:<release>`；校验镜像架构。
  3. 从快照构建 Linux 宿主三二进制（`build-connector-binaries.sh --goos linux --goarch "$ARCH" --version "$VERSION" --commit "$COMMIT"`）放入包顶层。
  4. 从快照抽取新包文件：`scripts/install-connector.sh`、`connector.sh`、`docker/connector-compose.yaml`、`config.example.json`、`README.md`（来源 `src/connector/README.md`）；不抽取 docs/旧 helper。
  5. `docker save` 到 `images/connector.tar`；写 `images/manifest.env`、`RELEASE-INFO`；组装顶层目录 `feedstock-connector-<release>-linux-<arch>/`；生成 `SHA256SUMS`。
  6. 校验：`connector-container-package-files.txt` 与包内文件精确一致；`check-connector-package.py`（无 Node/JS/源码/实现文档/旧 helper，三二进制存在，SHA/RELEASE-INFO）；`install-connector.sh --help` 与 `bash -n`；可选 `docker run --rm --network none <image> --version` 与镜像内无 Node/非 root 检查。
- `scripts/connector-container-package-files.txt` 更新为 §3.2 精确清单（含 `connector.sh`、三宿主二进制、`README.md`、`config.example.json`、`RELEASE-INFO`、`SHA256SUMS`、compose、images）；同步 `scripts/check-deploy-static.py` 与 `tests/deploy/run_offline_package_verification.py` 的必需项断言。

### 5.4 镜像与 Compose（`docker/connector.Dockerfile`、`docker/connector-compose.yaml`、删除 `connector-entrypoint.sh`）

`docker/connector.Dockerfile` 目标形态：

```dockerfile
ARG BUILD_IMAGE=debian:bookworm-slim
ARG RUNTIME_IMAGE=debian:bookworm-slim
ARG GO_DOWNLOAD_URL=https://golang.google.cn/dl/go1.23.6.linux-amd64.tar.gz
ARG GOPROXY=https://goproxy.cn,direct
ARG GOSUMDB=off
ARG APP_COMMIT=unknown
ARG APP_VERSION=unknown

FROM ${BUILD_IMAGE} AS build
# apt 安装 ca-certificates/curl；下载/解压 Go；COPY go.mod go.sum；go mod download；
# COPY src/ ./src/；分别构建三二进制（CGO_ENABLED=0、-trimpath、-buildvcs=false、-s -w；
# 主二进制 -X main.appCommit；agent 工具 -X ...agentcli.Version=$APP_VERSION）到 /out/

FROM ${RUNTIME_IMAGE} AS runtime
# apt 安装 ca-certificates；创建 feedstock(10001)；mkdir /app/bin /data；chown
COPY --from=build /out/feedstock-connector /app/bin/feedstock-connector
COPY --from=build /out/feedstock-connector-download /app/bin/
COPY --from=build /out/feedstock-connector-ingest /app/bin/
RUN chmod 0755 /app/bin/*; chown -R feedstock:feedstock /app
USER 10001:10001
WORKDIR /app
EXPOSE 9443
ENTRYPOINT ["/app/bin/feedstock-connector"]
CMD ["serve", "--config", "/data/connector.json"]
```

- 不安装 Node/npm；不复制 `src/connector` 源码、docs、tests、runtime、dist；无 `connector-entrypoint.sh`；运行镜像仅三二进制 + CA + 最小 OS（保留 shell 便于排障可选；healthcheck 不依赖 shell）；非 root；`/data` 数据目录；中心 CA/系统 CA 可用（出站 TLS 校验证书链）。
- 若目标镜像希望更小，可由 `build-connector-binaries.sh` 宿主构建后以 `scratch`/distroless 复制二进制 + CA bundle；但需健康探测二进制、无 shell 运维、root/nonroot UID 与 Compose `user` 映射验证；**默认推荐 `debian:bookworm-slim`**（与中心一致、本机已有、排障方便）。
- 构建参数从 Node/npm 改为 Go 下载/代理 + `APP_COMMIT`/`APP_VERSION`；`package-connector-container.sh` 同步传参；`docs/deployment.md` 更新构建变量表。
- `docker/connector-compose.yaml`：
  - 保持 host 网络、无 ports、`user: "${CONNECTOR_UID}:${HOST_GID}"`、`volumes: ${CONNECTOR_DATA_DIR}:/data`、`restart: unless-stopped`、`stop_grace_period: 30s`；
  - `command: ["serve","--config","/data/connector.json"]`；
  - healthcheck 改为 `["CMD", "/app/bin/feedstock-connector", "health", "--config", "/data/connector.json"]`（依赖 §4.1 健康探测；若最终不做该子命令，可用镜像内 Go 二进制其它非 Node 探测方式，但不能恢复 `node -e`）；
  - 不挂载 `app/`、不发布端口、不把秘密写入 compose/env 文件以外位置。
- 容器包 `prepare data`：数据目录属主/权限、root 安装 UID 映射、`connector.env` 0600 保持现状；`.ingest-tmp` 由宿主工具写入并 chown/权限规则保持。

### 5.5 `src/connector` 清理与打包资产归属

| 路径/资产 | 目标处理 |
| --- | --- |
| `src/connector/src/**`、`src/connector/test/**` | 删除（M0/M2 移除 Node 实现；旧测试不逐条移植，关键高风险由 Go 单测/场景测试覆盖） |
| `src/connector/scripts/package.mjs`、`verify-package.ts`、`gen-version.mjs` | 删除；打包/校验由 shell/Python/Go 脚本替代 |
| `src/connector/package.json`、`package-lock.json`、`tsconfig.json`、`.gitignore` | 删除/更新；版本源迁移到 `src/cmd/feedstock-connector/VERSION` |
| `src/connector/windows/**` | 保留为 Windows 打包资产源；重写为薄转发/调用 Go 二进制；新增静态 `feedstock-connector.cmd/.ps1`；保留 `.ico`、托盘/安装/卸载脚本（去 Node） |
| `src/connector/config.example.json` | 保留为包内配置示例源（字段与当前配置契约保持一致） |
| `src/connector/README.md` | 重写为最小包 README（安装/命令/配置/卸载/安全提示），不再描述 TypeScript/Node/构建细节 |
| 新增 `src/connector/connector.sh` | Linux 实例控制入口薄模板（被独立包/容器包安装为 `<安装目录>/connector.sh`） |
| `scripts/build-agent-cli.sh` | 由 `build-connector-binaries.sh` 取代；迁移完成后删除（检查无引用） |
| `scripts/connector-control.sh`、`connector-cli.sh`、`connector-cli-install.sh`、`connector-ca-trust.sh` | 逻辑迁入 Go 后删除；最终包与安装目录不含；测试同步重写 |
| `docker/connector-entrypoint.sh` | 删除（Go binary entrypoint） |

---

## 6. 升级、卸载与基线 Node 迁移

### 6.1 升级（三形态）

保留行为（PKG-05/08/12、CLI/CFG 域）：
- 同目录重跑安装器：保留 `data/`（`connector.json`、`secrets/`、`storage/`）、连接器身份/PAT/凭据/TLS/CA、`data/` 外不写无关文件；默认不重跑 setup；`--reconfigure`/`-Reconfigure` 才重跑（setup 默认沿用已有配置）；变更端口需 `--reconfigure`（除非显式新值规则保持）。
- `install.env`：更新 `SOURCE_VERSION`/`SOURCE_APP_VERSION`/`SOURCE_COMMIT`，保留 `INSTALLED_AT`；保留 `GLOBAL_CLI_PATH`（未显式 `--cli-dir` 时沿用）、Windows `CLI_DIR`/`PATH_ENTRY_ADDED`/`CONTROL_ENTRY`/`GLOBAL_CLI_HELPER`（并补 `GLOBAL_CLI_BINARY`）、`CA_TRUST_*`；旧字段可读取。
- 全局 CLI/agent 工具随升级替换；指针保持/更新；旧 marker 脚本自动替换；旧安装目录中已删除 helper 不导致升级失败。
- 容器：加载新镜像并 retag；替换 compose/app/connector.env；保留 data；`compose up -d` 重建容器；旧镜像不自动删除；同版本升级行为保持。
- 独立包：替换 `app/`；旧后台进程安全停止后启动新 Go 进程；pid/日志路径保持（`.run/connector.pid`、`logs/connector.{out,err}.log`）。
- Windows：替换 `app\`/入口/卸载脚本；保留 data/日志；升级前托盘在运行则恢复（保持现有 `-Start/-AutoStart` 语义）；快捷方式/注册项名称保持。

升级前旧服务停止：
- 优先调用旧安装目录控制入口 `stop`（旧 Node 脚本在 `app/runtime` 尚未替换前可用；新 Go 控制入口同命令）。
- 备用：按 pid 文件 + 命令行归属核对后 TERM/KILL；必须避免误杀无关进程（编辑器/tail 等仅命令行含路径的进程）；CIM 不可用时 Windows 保守不杀。
- 旧 Node 进程匹配（迁移期）：Linux `node .../dist/server.js --config <data>/connector.json`（以及旧 `dist/cli.js` 一次性任务退出）；Windows `node.exe` + `server.js` + 本安装配置路径；托盘 `powershell.exe` + 本安装 tray 脚本/InstallDir。新 Go 进程匹配：`feedstock-connector serve --config <data>/connector.json`（Linux/Windows）；托盘进程仍按 PowerShell 脚本/InstallDir。纯 Go 稳定后可按 function-matrix §1.3 #6 移除旧 Node 匹配。
- 容器：旧 compose down（使用旧 `connector.env`/旧 compose），再替换文件/镜像；旧控制入口/旧 `connector.sh` 如存在优先 `stop`。

### 6.2 卸载（保留现有语义）

- 交互确认默认否；非交互未 `--yes` 退出 2 且不修改；`--purge-data` 交互仍询问、非交互需配合 `--yes`；`--yes` 跳过确认。
- 停止服务（Go 控制；兼容旧 Node 进程）；容器 `compose down --remove-orphans` 不删卷/不删镜像；独立包停 pid；Windows 停托盘/连接器（CIM 归属核对）。
- 删除：`app/`、`connector.sh`/`connector.cmd/.ps1`、日志/`.run`/`.docker-config`、`connector.env`、`install.env`、`install-info.txt`、Windows 卸载脚本自身、旧 helper（`connector-ca-trust.sh` 等）、旧 skills、临时残留；数据目录仅 `--purge-data` 且校验在安装目录内；符号链接只 unlink。
- 全局 CLI/agent/指针：仅当前指针指向本安装（self）时删除本项目 CLI（Linux 二进制/旧 marker；Windows `.cmd/.ps1`+helper exe+agent exes）与指针；指针 missing/other/invalid 保守保留并提示；多实例安全；Windows 额外清理归属匹配的快捷方式/注册项/PATH 项；自删除占用提示手动删除。

### 6.3 基线 Node → Go 迁移

迁移不变量：
- `data/` 原样保留、直接可读：`connector.json` 全部 18 字段（含 `external_ip`、`extra_sans`，相对路径按配置目录解析）、`secrets/`（PAT、CA、TLS 证书/私钥、权限）、`storage/`（`blobs/`、`manifests/`、`current/`、`pending/`、`tmp/` 恢复语义）；不迁移/不回填；连接器 ID/凭据/项目/快照 hash 语义不变。
- 旧 `install.env` 可读（`INSTALL_FORMAT`、`INSTALL_KIND`、`INSTALL_DIR`、端口、`GLOBAL_CLI_PATH`、Windows 字段、`CA_TRUST_*`）；旧指针、旧 `GLOBAL_CLI_PATH`、旧 CLI 位置可继续使用；旧 helper 缺失不阻断新安装/升级/卸载。
- 旧 Node 进程安全停止；旧 pid/命令行模式不误杀无关进程；升级后新 Go 进程运行；旧文件清理（`runtime/`、`dist/`、`bin/feedstock-connector.cjs`、旧 helper、旧 docs、skills、`.download-tmp`、旧包装）。
- 升级后可继续：`status/info/start/stop/restart/logs/use/mcp config/download/ingest/ca`、中心在线、已有项目检索/取数/更新（幂等/版本递进）、`center` 侧无变更。
- CA/TLS：继续使用 `secrets/ca.crt`、`tls.crt/key`；系统信任状态按 `install.env` 与检查结果处理，不重复提示/不误报；`ca trust` 可用。

迁移验证设计（新增，建议 release gate）：
- 脚本：`tests/deploy/run_connector_baseline_migration.py` + `scripts/e2e-connector-migration.sh`（或并入现有 deploy 验证的独立阶段）；使用独立工作目录、Compose 项目、端口与安装目录，**不触碰** `tmp/baseline`、`tmp/acceptance/feedstock-demo`、开发栈。
- 基线产物来源（二选一，脚本自动检测/明确报错）：
  1. 从冻结基线 `main@7afe3cb` 用 `git archive` 临时构建旧 Node 包（旧 `package-connector.sh`/`package-connector-container.sh` 与官方 Node 运行时缓存；需要 Node/npm 与 cache；可仅在发布/迁移门禁运行，缺失时清晰跳过或非零提示）；
  2. 预置/缓存旧 Node 包或旧安装布局 fixture（记录于 `tmp/` 或环境变量；不提交二进制到仓库）。
- 用例：
  1. **Linux 独立包**：旧 Node 包安装（临时中心/fake 中心 + `--no-trust-system-ca`）→ 运行旧服务并完成一次接入/检索/取数（建立项目与数据）→ 记录 `data/` 哈希与身份/凭据/PAT/CA/TLS/指针/CLI → 用新 Go 独立包同目录重跑安装器 → 断言旧 Node 进程停止、`app/` 无 Node/dist/helper、`data/` 内容/身份不变、`install.env` 版本更新且 `INSTALLED_AT` 保留、CLI/指针更新、新服务在线、已有项目检索/取数/更新（`unchanged`/递增）正常、`status/info/mcp config/download/ingest/ca` 正常、旧 helper 缺失可卸载；再卸载验证数据保留。
  2. **Linux 容器包**：旧 Node 容器包安装（独立项目/端口）→ 新 Go 容器包同目录升级 → 旧容器/旧镜像替换、data 保留、身份/在线/取数正常、旧 `.download-tmp` 残留清理、`.ingest-tmp` 仍工作、新 Go 镜像无 Node。
  3. **Windows**：Linux 上做静态/旧布局/旧 marker 升级模拟（安装目录 fixture + 旧 `.cmd/.ps1`/旧 helper/旧 `GLOBAL_CLI_HELPER`）与 PowerShell 静态断言；真实 Node→Go 升级列入 `docs/windows-connector-acceptance.md` 人工清单（升级保留 data、旧托盘/Node 进程停止、旧 helper 清理、CLI/PATH/指针/卸载）。
- 失败语义：旧服务停止失败/端口占用/备份失败应中止且保留旧安装可回滚；升级中断后可重跑安装器完成；数据目录校验失败不删除 data。

---

## 7. 需要删除的 Node 打包代码 / 测试 / 文档引用

**打包/构建代码**
- `src/connector/scripts/package.mjs`、`verify-package.ts`、`gen-version.mjs`。
- `src/connector/package.json`、`package-lock.json`、`tsconfig.json`（及 Node 专属 `.gitignore` 可清理）；版本读取全部迁到 `src/cmd/feedstock-connector/VERSION`。
- `scripts/build-agent-cli.sh`（由 `build-connector-binaries.sh` 取代；迁移完成后无引用即删）。
- `scripts/connector-control.sh`、`connector-cli.sh`、`connector-cli-install.sh`、`connector-ca-trust.sh`（逻辑进 Go 后删除；包/安装目录不再带入）。
- `docker/connector-entrypoint.sh`。
- Node 运行时下载/缓存：`FEEDSTOCK_NODE_VERSION`、`FEEDSTOCK_NODE_MIRROR`、`NODE_DIST_MIRROR`、`FEEDSTOCK_NODE_OFFLINE`、`FEEDSTOCK_NODE_CACHE_DIR`、`src/connector/tmp/node-runtime-cache/` 在连接器打包脚本中的全部引用；`NODE_IMAGE`/`NPM_REGISTRY*` 在连接器 Dockerfile/打包脚本中的引用（保留 Web/演示中需要的 Node 工具链引用，注意区分）。
- `BUILD-INFO.json` 及 Node runtime 字段（`node_version`/`node_binary`/`runtime`）在连接器包/测试/文档中的引用；改用 `RELEASE-INFO`+`SHA256SUMS`。

**测试**
- `src/connector/test/**`（Node 单测全部删除；关键契约由 Go 单测/场景测试覆盖：canonical/存储/ingest/server/MCP/setup/instance/agentcli）。
- `tests/connector/test-ca-trust.sh`（旧 shell 信任库；改由 Go setup 信任测试 + 安装器信任测试覆盖）。
- `tests/connector/test-global-cli.sh`、`tests/connector/test-control-entry.sh`（旧 shell 内部实现测试；改由 Go instance 单测 + 精简的外部 CLI/安装器沙箱测试覆盖）。
- `tests/connector/test-container-install.sh`、`test-standalone-install.sh`：重写为针对新包/Go 二进制/新安装器的外部行为测试（不是简单保留旧脚本）；删除 Node runtime/Node 包布局/helper/一次性容器/`.download-tmp` 断言。
- `tests/connector/test-windows-files.sh`：重写以检查新包布局、薄 `.cmd/.ps1` 转发、编码/marker、helper exe、安装/卸载/托盘去 Node 化、旧 marker 兼容；不再检查 `dist`/`runtime`/`cjs`/Node 启动。
- `tests/connector/test-center-ca-trust.sh`、`test-skill-package.sh`：保留（必要时随安装/包边界更新断言）。
- `tests/deploy/run_deploy_verification.py`、`run_offline_package_verification.py`、`deploy_helpers.py`、`tests/deploy/README.md`：删除 Node 运行时/`BUILD-INFO`/旧 helper/`.download-tmp`/源码包相关断言；更新包结构/编码/安装与升级验证。
- E2E/Web/Demo 中 Node 连接器进程与构建：`scripts/lib.sh` 的 `connector_built`/`is_e2e_connector_pid`/`stop_e2e_connector`；`scripts/e2e-backend.sh`；`tests/e2e/backend.py`、`e2e_common.py`（`cli_ingest`、服务启动/进程/产物检查）；`tests/web/run.sh`、`global-setup.cjs`（状态连接器/第二连接器启动与清理）；`scripts/demo-up.sh`、`seed-demo.py`、`scripts/demo.sh`/`demo-down.sh`（若引用 `dist/server.js`/`NODE_IMAGE`）；改为 Go 二进制/Go 镜像。
- `scripts/contract-check.sh` 已指向 Go 测试；更新 `spec/README.md`/`spec/mcp/README.md` 中旧 `npm test`/`src/connector/test` 描述。

**文档**
- `src/connector/README.md`：重写最小包说明（非 Node 实现文档）。
- `docs/connector.md`、`docs/connector-setup.md`、`docs/connector-container.md`：代码/运行时/包内容/构建/测试/命令实现描述全部改为 Go 三二进制、最小包、宿主侧 ingest/download、去 Node/helper/一次性容器（除 setup 可选）；保留外部命令/参数/JSON/错误语义。
- `docs/design/windows-connector-tray.md`、`docs/windows-connector-acceptance.md`：目录布局、托盘/进程/CLI helper、包内容、安装/卸载/升级、Node→Go 迁移与人工清单。
- `docs/deployment.md`：构建/打包/测试/镜像/工具链/排障/命令清单/演示中的连接器 Node 路径与包布局。
- `docs/current.md`、`README.md`、`AGENTS.md`、`docs/README.md`、`docs/design/README.md`、`docs/design/systems/connector.md`、`docs/design/systems/platform.md`、`docs/design/acceptance.md`、`docs/acceptance-record.md`：运行态/包布局/测试命令/范围边界同步（保留“连接器 Go 三二进制、无 Node/源码”）。
- `docs/mcp.md`、`spec/mcp/README.md`、`spec/versioning.md`、`spec/README.md`：测试入口、元数据（`RELEASE-INFO`/`SHA256SUMS` 取代连接器 `BUILD-INFO`）、运行时描述。
- `tests/connector/README.md`、`tests/deploy/README.md`：测试矩阵/命令/包清单/Node 缓存说明重写。
- `docs/adr/0001`、`docs/adr/0014` 作为历史 ADR 不改写；`docs/adr/0015` 保留并可在实施后补充交付物细节。

---

## 8. 测试与门禁

### 8.1 包内容 / SHA256SUMS / 三二进制门禁（扩展 `scripts/check-connector-package.py`）

现状：已检查禁止路径/名称/后缀、实现文档、大小、`--require-binaries`（三二进制存在）。目标增强（建议直接扩展现有脚本，包脚本与 CI 共用）：

- 参数：`--dir|--archive`、`--platform linux|windows|container`（或自动识别）、`--require-binaries`、`--require-sha256sums`、`--max-bytes`。
- 必需文件：
  - Linux 独立包：`install-connector.sh`、`connector.sh`、三二进制、`config.example.json`、`README.md`、`RELEASE-INFO`、`SHA256SUMS`。
  - 容器包：上述 + `docker/connector-compose.yaml`、`images/manifest.env`、`images/connector.tar`。
  - Windows：`install-connector-windows.cmd/.ps1`、`uninstall-connector-windows.cmd/.ps1`、`feedstock-connector.cmd/.ps1`、`connector.cmd/.ps1`、`feedstock-connector-cli.cmd/.ps1`、`feedstock-connector-tray.cmd/.ps1`、`feedstock-connector.ico`、`bin/*.exe` 三二进制、`config.example.json`、`README.md`、`RELEASE-INFO`、`SHA256SUMS`。
- 禁止项：
  - Node/运行时：`node`、`node.exe`、`runtime/`、`runtime/LICENSE`、`bin/feedstock-connector.cjs`、`dist/`、`*.js/*.mjs/*.cjs/*.ts/*.tsx`、`node_modules/`、`package*.json`、`tsconfig.json`、`BUILD-INFO.json`。
  - 源码/测试/构建：`src/`、`tests/`、`test/`、`*.test.*`、`*.log`、`node_modules`、`.git`、`tmp/`。
  - 实现文档：`docs/`（包内不应出现任何实现文档；`README.md` 最小说明允许；旧禁止列表可收紧为禁止整个 `docs/`）。
  - 旧 helper/脚本：`connector-control.sh`、`connector-cli.sh`、`connector-cli-install.sh`、`connector-ca-trust.sh`、`install-connector-standalone.sh`（包内只能有一级 `install-connector.sh`）。
  - 秘密/构建机路径：PAT/凭据/私钥 PEM/证书内容标记、`/home/`、`C:\...` 构建路径、`skills/`。
  - 容器镜像由 `docker save` 产生，禁止项只扫包顶层/文本文件；镜像内容由 Docker 运行检查（无 Node、非 root、三二进制、CA、`/data`）覆盖。
- `SHA256SUMS` 校验：存在、格式（`<64hex>  <path>`）、路径安全/无重复/无绝对路径、覆盖集合 = 包内除自身外全部文件（不允许遗漏/多余）、逐文件哈希匹配；Windows zip 内路径按相对路径；容器含 `images/connector.tar`。
- `RELEASE-INFO` 校验：字段齐全、`release_version=<version>-<commit[:9]>`、commit 40 位、`pattern`/`platform` 匹配、容器 `image` 与 manifest 一致。
- 三二进制校验：Linux `--help`/`--version` 可运行且版本匹配（若在 Linux 上打包）；ELF/非脚本；`file`/`readelf` 检查静态/无解释器；Windows 检查 `MZ`/`PE` 头与最小体积，`.exe` 命名；agent 工具 `--version`；镜像内对应路径存在。
- Windows 编码/入口：`.cmd` ASCII+CRLF；含中文 `.ps1` UTF-8 BOM+CRLF；无 C0 控制字符；marker/占位符/转发目标；无 Node/cjs/dist。
- 包大小阈值：`--max-bytes` 按平台设合理上限（测量后设定，防止 Node/运行时/大文件回流；独立包预计 ~30–60 MB、容器包按镜像+宿主二进制 ~70–120 MB、Windows ~30–50 MB，以实测为准）。

### 8.2 Go 测试（替代 Node 单测作为主门禁）

- 保留/扩展：`src/internal/connector/config`、`storage`、`ingest`、`server`、`heartbeat` 等已有 Go 单测；补充契约/快照 hash 向量（`src/core/canonical` 或连接器 canonical 包）与本地 MCP/HTTP 的 Go 测试（task-5）、setup/CA/信任/参数/路径/权限 Go 测试（task-6）、instance/CLI/指针/多实例/容器/进程/卸载 Go 测试（task-7）、agentcli 现有测试。
- 新 Go 测试重点：`main` 命令分派/退出码/控制模式 env/help/version、`health` 探测、`internal install-cli`/信任入口（若采用）、容器路径映射、旧配置 18 字段兼容、旧 `install.env`/指针/Windows 字段兼容、旧 Node 进程识别（纯函数测试）、`SHA256SUMS`/RELEASE 解析（可 Python/shell）。
- 门禁接入：`scripts/e2e.sh --with-gates` 目前只跑中心 Go 测试；增加 `go test ./src/internal/connector/... ./src/internal/agentcli/... ./src/cmd/feedstock-connector/...`（或 `tests/connector/run.sh` 包装）；`scripts/contract-check.sh` 已含 Go 测试；不再把 `src/connector npm test` 作为门禁。

### 8.3 安装器/Windows 静态与沙箱测试

- `test-windows-files.sh` 重写：新 zip 必需/禁止项、三 `.exe` PE 检查、`.cmd/.ps1` 编码与转发链、helper exe/agent 安装与清理、安装/卸载脚本参数/路径/冲突/指针/PATH/旧 marker 兼容、托盘去 Node、旧 Node 进程匹配字符串（迁移期）、无秘密/无 Node/无实现文档。
- `test-container-install.sh` / `test-standalone-install.sh` 重写（或替换为 Python/Bash 外部行为测试）：使用 `build-connector-binaries.sh` 产物或已构建包 + stub Docker/信任命令 + fake 中心（或真实临时中心），验证：帮助/参数/退出码、首次安装布局/权限/`install.env`/指针/全局 CLI、setup 参数与宿主信任映射、启动/健康、升级保留 data、旧 Node 布局/helper 升级停止与清理、卸载确认/`--purge-data`/归属、容器 `.ingest-tmp`/无 `.download-tmp`、敏感扫描。可保留文件名以承接现有命令/文档，但内容以新实现为准。
- `test-ca-trust.sh`/`test-global-cli.sh`/`test-control-entry.sh` 删除后，对应覆盖转由 Go 单测（task-6/7）+ 上述安装器/部署实栈测试承担；不再测试 shell 内部函数/变量/文案。
- `test-center-ca-trust.sh`（中心）与 `test-skill-package.sh` 保留。
- 新 `test-package-content.sh`（或由 `check-connector-package.py` + package scripts 覆盖）：对 `tmp/connector-package`、`tmp/connector-container-package` 归档执行内容/SHA/三二进制/编码/版本断言；`scripts/e2e.sh`/`e2e-installers.sh` 调用。
- 新基线迁移测试：§6.3；可做独立脚本/发布门禁，不强制塞入每次快速 e2e。

### 8.4 真实部署实栈与 E2E

- `scripts/e2e-installers.sh`：输入改为新 Go 连接器包（去掉 Node 缓存要求）；`CONNECTOR_PKG_PATHS` 更新为 Go 源/脚本/Windows 模板/配置/README/build 脚本；包兼容读取 `RELEASE-INFO`；先跑更新后的连接器分项测试（替换旧 8 个列表）；真实中心 + 连接器安装/升级/卸载、MCP、download、ca、L2 等保留。
- `scripts/e2e-offline-packages.sh` / `run_offline_package_verification.py`：连接器容器包新清单/新安装流程（宿主侧 ingest/download，无 `.download-tmp`；setup 一次性容器需镜像 entrypoint/healthcheck 适配）；增加镜像无 Node/非 root/三二进制检查；保留 `.ingest-tmp`、升级保留 data、卸载等场景。
- `tests/deploy/run_deploy_verification.py`：适配新 Linux/Windows 包结构/版本源/无 Node；`--center-package` 等中心逻辑由 task-8 处理；连接器部分删除旧 helper/BUILD-INFO/Node 断言，增加新包/安装/升级/旧 Node 迁移（可分工）。
- `scripts/e2e.sh`：`connector-package` 步骤改检查 Go 源/构建脚本（不再看 `src/connector/package.json`）；`--smoke` 适配 Go 包；Web E2E 连接器启动改 Go 二进制。
- 后端 E2E / Web E2E / Demo：
  - `scripts/lib.sh`：`connector_built` 改为 Go 二进制存在（`tmp/connector-binaries/feedstock-connector` 或构建脚本）；`start/stop` 进程匹配改 Go 命令行（保留 `--config` 精确匹配、避免误杀）；`scripts/e2e-backend.sh` 用 `build-connector-binaries.sh` 而非 npm。
  - `tests/e2e/backend.py`/`e2e_common.py`：连接器启动用 Go 二进制 `serve --config`；CLI ingest 用 Go `feedstock-connector-ingest`（`--home`/直跑参数）；进程检查/清理/日志改为 Go；移除 `dist`/`node` 引用。
  - `tests/web/run.sh`、`global-setup.cjs`、`global-teardown.cjs`：状态连接器/第二连接器启动改 Go 二进制；`FEEDSTOCK_CONNECTOR_SERVER` 指向 Go 可执行文件；日志/退出/清理适配。
  - `scripts/demo-up.sh`、`seed-demo.py`、`scripts/demo.sh`/`demo-down.sh`：停止用 Node 镜像构建连接器；改为构建 Go 二进制/轻量镜像并用其启动演示连接器；`NODE_IMAGE` 只保留给真正需要 Node 的 Web/工具链；演示部署文档同步。

### 8.5 文档/静态门禁

- `scripts/check-deploy-static.py`：更新 `check_package_manifest` 必需项（三二进制/connector.sh/README/config/SHA256SUMS/新清单）；新增连接器包/脚本检查：
  - `package-connector*.sh`/`Dockerfile`/`connector-compose.yaml`/Windows 模板不含 Node 运行时、npm、`package.mjs`、`verify-package`、`dist/server.js`、`cjs`、`node -e`；
  - `scripts/connector-container-package-files.txt` 与新布局一致；
  - 三二进制构建脚本存在且被打包脚本引用；
  - `docker/connector.Dockerfile` 运行阶段无 Node、非 root、CA、直接二进制 entrypoint、健康检查非 Node；
  - 旧 helper/Node 构建引用扫描（`package.mjs`/`verify-package.ts`/`runtime/bin/node`/`NODE_IMAGE` in connector packaging/tests/docs）；
  - 注意与 task-8 对 `tests/deploy`/`check-deploy-static.py` 的改动协调，避免合并冲突。
- `scripts/check-docs.sh`：更新文档后通过（相对链接、README ≤120/AGENTS ≤180 行、历史信息规则）；`src/connector/README.md` 仍为入口链接目标。
- `scripts/contract-check.sh`：已改为 Go 测试；更新 `spec/README`/`spec/mcp/README` 文本；保留 `CONTRACT_SKIP_IMPL` 机制。
- 全仓旧引用扫描（建议加门禁或人工核查）：`src/connector/dist`、`runtime/bin/node`、`runtime/node.exe`、`dist/server.js`、`dist/cli.js`、`dist/instance.js`、`bin/feedstock-connector.cjs`、`package.mjs`、`verify-package`、`BUILD-INFO.json`、`connector-control.sh`、`connector-ca-trust.sh`、`connector-cli*.sh`、`download-tmp`、`node -e`、`NODE_IMAGE`（仅限连接器相关上下文）、`npm run package`；允许保留：Web/SDK/Playwright 的 Node 工具链引用、历史 ADR/验收记录中的基线描述、基线与旧 Node 兼容代码中的受控匹配字符串。

---

## 9. 文档更新点

| 文件 | 更新内容 |
| --- | --- |
| `src/connector/README.md` | 重写为最小包 README：三平台包内容、安装/升级/卸载、常用命令、MCP 配置、数据目录、安全提示；删除 Node/TypeScript/运行时/构建说明 |
| `docs/connector.md` | 实现/运行/打包/测试/目录布局/全局 CLI/实例控制/容器命令/Windows 命令全部改为 Go 三二进制与最小包；删除 `bin/feedstock-connector` wrapper、Node 运行时、`dist/`、`BUILD-INFO`、`package.mjs`/`verify-package`、旧 helper 描述；保留 API/CLI/配置/存储/错误/安全契约 |
| `docs/connector-setup.md` | setup 由 Go 实现；产物/路径/Windows 路径与 ACL 描述；删除 Node crypto/`dist/cli.js`/Node 路径逻辑；CA/TLS/信任流程保留外部行为；入口改为 Go 二进制/薄 wrapper |
| `docs/connector-container.md` | 新容器包内容/镜像/Compose/healthcheck/宿主三二进制；宿主侧 ingest/download（无 `.download-tmp`）、`.ingest-tmp` 保留；setup 一次性容器/备选；旧 helper 清理；升级/卸载 |
| `docs/design/windows-connector-tray.md` | 新 Windows 包/安装目录/CLI helper exe/薄转发/托盘使用 Go 二进制/进程匹配（新 Go + 迁移期旧 Node）；移除 Node/dist/cjs |
| `docs/windows-connector-acceptance.md` | 新包内容/编码/三 exe/wrapper 转发；Node→Go 升级与旧 helper 清理；托盘/进程匹配；保留人工验收清单与未验证项 |
| `docs/deployment.md` | 连接器构建/打包/测试/镜像/环境变量/故障排查/演示：去 Node 运行时与 npm；`build-connector-binaries.sh`；新测试命令；Node 仍是 Web/SDK 工具链依赖；镜像/包布局；基线迁移 |
| `docs/current.md` | 部署与安装条目同步：连接器 Go 三二进制、无 Node/可读源码、最小包；其余业务边界不变 |
| `README.md`、`AGENTS.md`、`docs/README.md` | 命令与导航：连接器测试改 Go + 新安装器/包门禁；删除 `cd src/connector && npm test` 等旧门禁；范围边界同步；保持入口预算 |
| `docs/design/README.md`、`docs/design/systems/connector.md`、`docs/design/systems/platform.md`、`docs/design/acceptance.md` | 连接器运行时/交付/包布局/验收方式改为 Go 三二进制与最小包；删除 TypeScript/Node/内置 Node 运行时描述 |
| `docs/acceptance-record.md` | 复跑命令与包说明更新（Go 构建/新测试/基线迁移）；历史验收记录按最终验收结果更新，不保留旧命令 |
| `docs/mcp.md`、`spec/mcp/README.md`、`spec/README.md` | MCP 测试位置/命令（Go 测试替代 `src/connector/test/mcp*.test.ts`）；下载/CLI 描述；`spec` 中旧 `npm test` 引用 |
| `spec/versioning.md` | 连接器发布元数据：`RELEASE-INFO`+`SHA256SUMS` 替代 `BUILD-INFO.json`；版本唯一来源已更新 |
| `tests/connector/README.md`、`tests/deploy/README.md` | 测试矩阵/命令/包内容/Node 缓存说明/迁移门禁全部重写 |
| `docs/acceptance-record.md` 中基线/NAT 等记录 | 保留真实历史证据；不将其作为新包结构依据 |

---

## 10. 实施顺序（含依赖与协调）

> 依赖：task-5（MCP）、task-6（setup/CA/信任）、task-7（instance/全局 CLI/控制）产出并接入 `main.go`；task-8（中心）正在改 `scripts/e2e-installers.sh`、`tests/deploy/*`、`scripts/check-deploy-static.py` 与 docs，连接器实施前先对齐/避免写范围冲突。**建议 lead 明确 `src/cmd/feedstock-connector/main.go` 分派接线负责人（现 tasks 6/7 不含包外文件）。**

**Phase 0：决策与接口锁定**
- 确认 §13 待确认项（容器 setup、健康探测、Windows helper exe、Linux 全局 CLI 安装 helper、agent 直跑参数、`BUILD-INFO` 退役、基线迁移门禁级别）。
- 与 task-6/7/lead 锁定 Go 主二进制命令表、控制模式 env、`health`、`install-cli`/信任入口、退出码/JSON 契约；锁定 `RELEASE-INFO`/`SHA256SUMS` 格式和包清单。
- 确认基线迁移测试的基线包获取方式（旧包构建/缓存/fixture）。

**Phase 1：Go 主二进制接线与能力补齐（依赖 tasks 5/6/7）**
- 接入 `src/cmd/feedstock-connector/main.go`：`serve`、`setup`、全局 CLI、控制模式、`ca download/trust`、`mcp config`、`download/ingest` 委托、`use`/`uninstall` 等；增加 `health`（及 `internal install-cli`/信任入口，若采用）。
- 补齐 agent 直跑参数（若决定保留）；确认容器路径映射、旧 Node 配置/进程识别函数、Windows 进程/托盘管理边界。
- 验证：`go test ./src/internal/connector/... ./src/internal/agentcli/... ./src/cmd/feedstock-connector/...`；用新二进制手工跑 `setup`/`serve`/控制命令（fake/真实临时中心）。

**Phase 2：打包与 Windows 资产**
- 清理 `src/connector`（保留/重写 assets；新增 `connector.sh`、`feedstock-connector.cmd/.ps1`）；重写 Windows 薄 wrapper/tray/安装/卸载脚本；删除 Node 源码/测试/脚本/package 文件、`build-agent-cli.sh`、旧 shell helper（或在 Phase 3/4 尾声删除，先完成替换）。
- 重写 `package-connector.sh`、`package-connector-container.sh`、`docker/connector.Dockerfile`、`connector-compose.yaml`；删除 `connector-entrypoint.sh`；更新 `connector-container-package-files.txt`。
- 扩展 `scripts/check-connector-package.py`；更新包脚本使用；构建两平台/容器包并验证内容/SHA/三二进制/无 Node/镜像非 root/无 Node。
- 验证：`bash scripts/build-connector-binaries.sh`、`bash scripts/package-connector.sh --rebuild`、`bash scripts/package-connector-container.sh --rebuild`、`python3 scripts/check-connector-package.py ...`、`sha256sum -c`、`docker run` 镜像检查。

**Phase 3：Linux 安装器与全局 CLI/控制入口**
- 重写 `install-connector-standalone.sh`、`install-connector.sh`（新包布局、Go 调用、去 Node/helper/一次性 ingest/download、setup/信任/启动编排）；安装目录 `app/bin`、`connector.sh` 薄模板、旧文件清理、旧 Node 停止。
- 实现/接入 Linux 全局 CLI/指针（Go 或安装器内联）；删除 `connector-cli*.sh`/`connector-control.sh`/`connector-ca-trust.sh` 依赖；包不再携带。
- 重写/替换安装器测试；验证首次安装/升级/卸载、容器/独立包、旧 marker、fake/真实中心。

**Phase 4：Windows 安装器/托盘/卸载与静态门禁**
- 完成 Windows 安装/卸载/托盘薄脚本与 Go 调用；CLI helper exe/指针/PATH/ACL/快捷方式/注册项；旧 Node 进程停止与旧 helper 清理。
- 重写 `tests/connector/test-windows-files.sh`；静态验证新 zip/转发/编码/无 Node/无秘密。
- 验证（Linux 静态）+ 更新 Windows 人工验收清单。

**Phase 5：开发/验收栈与文档、基线迁移、全量门禁**
- 更新 `scripts/lib.sh`、`e2e-backend.sh`、`e2e.sh`、`tests/e2e`、`tests/web`、`demo-up.sh`/`seed-demo.py`/`demo.sh` 到 Go 二进制。
- 更新 `e2e-installers.sh`/`e2e-offline-packages.sh`/`tests/deploy/*` 与 `check-deploy-static.py`/`check-docs.py`。
- 新增并运行基线 Node→Go 迁移验证（§6.3）；更新全部文档；全仓旧引用扫描。
- 全量：`bash scripts/e2e.sh --with-gates`、`bash scripts/e2e-installers.sh`、`bash scripts/e2e-offline-packages.sh --rebuild`、迁移门禁；清理临时产物。

---

## 11. 风险与缓解

| # | 风险 | 影响 | 缓解/验证 |
| --- | --- | --- | --- |
| 1 | Go 主二进制尚未接线完整（tasks 6/7 只写包内，`main.go` 仍只有 serve） | 安装器/打包/测试无法运行真实命令 | Phase 0 明确接线 owner，优先接通 `main.go`；以外部命令矩阵冒烟为准 |
| 2 | 包内仍夹带 Node/JS/源码/实现文档或旧 helper | 违反 ADR/交付边界，体积与可读源码暴露 | 扩展 `check-connector-package.py` + `check-deploy-static.py` + 旧引用扫描；包脚本强制调用门禁；镜像无 Node 断言 |
| 3 | `SHA256SUMS`/`RELEASE-INFO` 生成顺序或集合错误 | 校验失败/包不可复现 | 固定“先写内容→生成 RELEASE-INFO→生成 SHA256SUMS（排除自身）→打包”；解压后 `sha256sum -c`；测试覆盖遗漏/多余/篡改 |
| 4 | Windows 薄转发/helper exe 方案与旧 marker/卸载/ PATH 行为冲突 | Windows 升级/卸载误删或命令找不到 | 保留 `.cmd/.ps1` 入口/marker；`feedstock-connector-cli.exe` 不占用 PATH 同名；旧 marker/helper 兼容测试；人工验收清单更新 |
| 5 | Linux 全局 CLI 从 shell 脚本变为 Go 二进制，旧 marker/未知文件冲突/多实例卸载回归 | 覆盖用户文件或误删/残留 | 明确旧 marker 识别与退出码 3 冲突语义；指针 self/other 保护；升级/卸载沙箱测试；保留旧脚本升级路径 |
| 6 | 容器 setup 仍走一次性容器，但镜像 entrypoint/参数/交互 TTY 变化 | 容器首次安装/重配失败 | 镜像 entrypoint 直接 Go 二进制；`docker run -it` 交互验证；若改用宿主侧 setup 必须实现 `/data` 路径映射并测试 |
| 7 | 宿主侧容器 ingest/download 与旧 `.ingest-tmp`/`.download-tmp` 语义差异 | 容器接入/下载回归 | 保留 `.ingest-tmp` 行为/清理/权限；明确退役 `.download-tmp`；真实容器实栈验证；更新文档/验收 |
| 8 | 旧 Node 安装升级时进程未停/误杀/文件占用 | 端口冲突、升级中断、误杀无关进程 | 升级前调用旧控制入口停止；pid+命令行精确归属核对；CIM 不可用保守；失败回滚保留旧安装；基线迁移实测 |
| 9 | 旧 `install.env`/`connector.json`/`storage` 兼容缺口 | 升级后身份/数据丢失或无法启动 | Go 读取 18 字段/旧字段；基线迁移测试对比 data 哈希/身份/项目检索取数；不迁移/不回填 |
| 10 | 删除 Node 源码/测试后 E2E/Web/Demo/部署门禁仍引用 `dist/server.js`/npm | 门禁红、开发栈不可用 | 同步改造 `lib.sh`/`e2e-backend`/`e2e`/`tests/e2e`/`tests/web`/`demo`/`tests/deploy`；全局 grep 门禁 |
| 11 | 打包脚本从工作区构建带入未提交改动 | 包内容与 commit 不一致 | 打包脚本统一 `git archive "$COMMIT"` 快照 + `--commit/--version` 注入；兼容复用读取 RELEASE-INFO commit + 输入路径检查 |
| 12 | 基线迁移测试依赖旧 Node 运行时缓存/旧包，CI 不稳定 | 迁移门禁无法执行/耗时 | 预置缓存/旧包 fixture 或明确环境变量；普通 e2e 与发布/迁移门禁分层；无法取得时清晰报错/跳过不伪造通过 |
| 13 | Windows 无法在 Linux 自动化中验证原生行为 | 回归漏检 | 保留静态/编码/转发/PE/结构门禁 + 人工实机清单；明确区分已验证与未验证项 |
| 14 | 与 task-8/其他 agent 写范围重叠（e2e/deploy/check-deploy-static/docs） | 合并冲突/覆盖 | Phase 0 协调分阶段；连接器改动尽量集中在包/安装器/连接器测试；中心改动由 task-8 先落，再合连接器部分 |
| 15 | 包体积阈值/校验过严或过松 | 合法构建被拦/Node 回流 | 实测后设定阈值；区分独立包/容器包/Windows；门禁输出文件数与大小便于诊断 |
| 16 | 旧 Shell/PowerShell 测试删除后覆盖下降 | 安装/升级/卸载边界回归 | Go 单测保留高风险逻辑；部署实栈覆盖真实安装/升级/卸载/MCP/下载；精简沙箱测试保留参数/冲突/权限/路径场景 |

---

## 12. 必须保留的行为（回归清单）

**协议/运行**
- 连接器 HTTPS API（`/v1/projects/ingest`、`/v1/files/content`）、本地 MCP（独立回环端口、`POST /mcp`、Host 白名单、PAT、三工具、协议版本/错误语义）、配置 18 字段与校验、存储布局/hash/恢复语义、心跳、错误码/request_id/CORS/下载校验、安全边界与脱敏全部不变。
- 版本/发布：`--version` 输出发布版本；MCP `serverInfo.version` 跟随应用版本；包名/`RELEASE-INFO`/`install.env`/`SOURCE_*` 一致。

**安装/运维入口**
- `install-connector.sh`、`install-connector-windows.cmd/.ps1`、`<安装目录>/connector.sh`、`<InstallDir>\connector.cmd/.ps1`、全局 CLI `feedstock-connector`、agent 工具名/参数/退出码/JSON 字段保持。
- 安装选项/环境变量/交互流程（除已决定移除的 Node 构建/一致化措辞）：目录/端口/MCP 端口/信任/CLI/PATH/`--reconfigure`/`-Reconfigure`/`-SetupArgs`/`-Status` 等行为保持；升级保留 data/身份/CA/密钥/初始配置；卸载默认保留数据。
- 全局 CLI 实例选择（`--home` > env > 指针 > 默认）、`use`、`--json` 白名单、`--` 透传、`--client`、退出码 0/1/2（setup 130）；控制入口直调 `start/restart --timeout`；多实例/指针归属/符号链接/权限/Windows ACL 安全。
- 系统信任默认行为/显式开关/状态字段/手工命令/不修改 NSS；CA download/trust 行为/字段/稳定副本/无秘密输出。
- 容器：host 网络、无发布端口、非 root、`/data` 持久化、`connector.env` 0600、`.ingest-tmp`、卸载不删卷/镜像；独立包：pid/日志/无 systemd；Windows：托盘/快捷方式/注册项/PATH/指针 ACL/无 Service/自删除提示。
- 基线 Node 安装可升级：data/身份/存储保留，旧 Node/托盘进程安全停止，旧 helper 缺失不阻断，旧 CLI/指针/字段兼容。

**工程/测试**
- 打包产物可追溯（commit/版本/架构）、`SHA256SUMS` 可校验、`package-info.txt` 字段兼容部署测试、`--platform`/`--rebuild`/默认复用语义（按新实现更新路径）；`scripts/check-connector-package.py` 作为包门禁。
- 开发/验收：`dev-up`/`e2e-backend`/`e2e`/Web E2E/demo/e2e-installers/e2e-offline-packages 可用；测试隔离（不触碰人工验收环境/真实宿主信任）；日志敏感扫描继续通过。
- 文档：外部契约/命令/边界准确；README/AGENTS 入口预算；链接检查；`spec` 与实现/测试同步。

---

## 13. 待确认决策（建议默认）

1. **`main.go` 接线归属**：tasks 5/6/7 写范围不含 `src/cmd/feedstock-connector/main.go`；建议 lead 指派接线任务（或允许 task-7 修改 main）以统一分派、控制模式、`health`、exit code。**阻塞 Phase 1 及安装器验证。**
2. **容器 setup 方式**：默认保留一次性容器运行镜像内 Go 二进制（`docker run ... image setup --install-dir /data`），保留 `/data` 路径与 TTY，无需 setup 路径映射；备选为宿主侧 Go setup + 容器逻辑路径映射（需 task-6 增补参数）。建议默认前者。
3. **健康探测**：建议 Go 主二进制提供 `health --config <path>`（不新增 HTTP `/health` 契约），供 Compose healthcheck/安装器/控制入口使用；若不同意，需要等价非 Node 方案（不能恢复 `node -e`）。
4. **全局 CLI 安装/冲突/PATH/指针实现位置**：建议 Linux 由 Go `internal install-cli`（或 instance 包导出）承担，Windows 保留必要 PowerShell 处理 PATH/ACL/快捷方式/注册项、文件/指针尽量走 Go；若不做 hidden 命令，安装器可内联逻辑，但最终包不得再带外部 helper 脚本。需确认退出口/返回码（冲突退出 3 等）。
5. **Windows 全局 CLI 形态**：建议保留 `.cmd/.ps1` 入口 marker + 同目录 `feedstock-connector-cli.exe` helper（本方案）；备选是直接安装 `feedstock-connector.exe` 到 CLI 目录并退役 `.cmd/.ps1`（更简单但改变 PATH 解析/旧 acceptance）。需 lead 确认。
6. **`BUILD-INFO.json`**：建议退役，统一 `RELEASE-INFO` + `SHA256SUMS`；若下游工具（历史部署脚本）仍读取 `BUILD-INFO`，可保留最小兼容字段（不含 Node runtime）作为过渡，但需同步文档/测试并避免长期双源。
7. **agent 工具未安装直跑参数**：function-matrix §1.3 #8 建议保留 `ingest/download --config/--pat/--pat-file`（当前 Go 仅 `--home`）；建议补齐，以支持 `package-connector.sh --smoke`、后端 E2E CLI 场景与手工排障；若不做，需把 smoke/E2E 改为已安装布局。
8. **连接器旧 shell 测试去留**：建议删除 `test-ca-trust.sh`/`test-global-cli.sh`/`test-control-entry.sh`，重写 `test-container-install.sh`/`test-standalone-install.sh`/`test-windows-files.sh`，覆盖转由 Go 单测 + 新包门禁 + 部署实栈；若要求保留脚本名/部分用例，需明确哪些旧断言仍为契约（按 function-matrix，不应逐条复刻）。
9. **`src/connector` 资产目录**：建议保留 `src/connector/{windows,config.example.json,README.md,connector.sh}` 作为打包资产，删除 Node 其余部分；是否迁移为独立 `packaging/connector/` 路径可后续决定（会影响文档/测试/路径清单）。
10. **基线迁移门禁级别**：建议作为发布/迁移门禁（独立脚本，需旧包/Node 缓存），不阻塞每次快速 e2e；明确缺失旧包时是失败还是清晰跳过（发布门禁应失败，日常可为 skip）。Windows Node→Go 升级保留人工验收项。
11. **包体积阈值**：待新包实测后确定 `check-connector-package.py --max-bytes` 分平台上限，避免 Node 回流的同时不误杀。
12. **是否保留 `package-connector.sh --no-build`**：建议移除（无 npm 构建可跳过）或转为复用已有兼容包；`. --smoke` 保留并适配 Go。需与文档/测试/`e2e-installers --no-build` 对齐。

---

## 附：验收命令（实施后）

```bash
# Go 构建与单测
bash scripts/build-connector-binaries.sh --goos linux --goarch amd64
bash scripts/build-connector-binaries.sh --goos windows --goarch amd64
bash scripts/run.sh go test ./src/internal/connector/... ./src/internal/agentcli/... ./src/cmd/feedstock-connector/... -count=1

# 打包与包门禁
bash scripts/package-connector.sh --rebuild
bash scripts/package-connector-container.sh --rebuild
python3 scripts/check-connector-package.py --archive tmp/connector-package/feedstock-connector-*-linux-x86_64.tar.gz --require-binaries --require-sha256sums
python3 scripts/check-connector-package.py --archive tmp/connector-package/feedstock-connector-*-windows-x64.zip --require-binaries --require-sha256sums
python3 scripts/check-connector-package.py --archive tmp/connector-container-package/feedstock-connector-*-linux-*.tar.gz --require-binaries --require-sha256sums
mkdir -p /tmp/conn-pkg
tar -xzf tmp/connector-package/feedstock-connector-*-linux-x86_64.tar.gz -C /tmp/conn-pkg
( cd /tmp/conn-pkg/feedstock-connector-* && sha256sum -c SHA256SUMS )

# 镜像内容（无 Node/非 root/三二进制/CA）
docker run --rm --entrypoint sh feedstock-connector:<release> -c \
  '! command -v node; ! command -v npm; test -x /app/bin/feedstock-connector; test -x /app/bin/feedstock-connector-download; test -x /app/bin/feedstock-connector-ingest; test -s /etc/ssl/certs/ca-certificates.crt; test "$(id -u)" != 0'

# 连接器测试/静态门禁
bash tests/connector/test-windows-files.sh
bash tests/connector/test-container-install.sh
bash tests/connector/test-standalone-install.sh
bash tests/connector/test-center-ca-trust.sh
bash tests/connector/test-skill-package.sh
bash scripts/e2e-installers.sh
bash scripts/e2e-offline-packages.sh --rebuild

# 基线 Node→Go 迁移（发布/迁移门禁；按需）
bash scripts/e2e-connector-migration.sh

# 全量门禁
bash scripts/check-docs.sh
python3 scripts/check-deploy-static.py
bash scripts/contract-check.sh
bash scripts/e2e.sh --with-gates
```
