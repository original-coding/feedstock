Status: done
Type: task
Area: deployment
Blocked by: 15
Write scope: `src/connector/scripts/package.mjs`, `src/connector/scripts/verify-package.ts`, `scripts/package-connector.sh`, `src/connector/README.md`, `src/connector/config.example.json`, `src/connector/test/package*`

# 16 连接器 Linux/Windows 自包含安装包

## 背景

连接器目前只构建/验证 Linux tar.gz，Windows 未提供包；安装包需要包含新的 `setup` 命令，并自带 Node 运行时，降低目标机环境要求。需要同时交付 Linux 与 Windows 包并给出可重复的验证方式。

## 范围

- 扩展打包脚本，至少产出：
  - Linux tar.gz：内置 Linux Node 运行时、`serve`/`ingest`/`setup`/`--help`/`--version` 入口、示例配置、README、`BUILD-INFO.json`；
  - Windows zip：内置官方 Windows x64 Node（`node.exe`）、Windows 入口（`.cmd`/PowerShell 或等价）、`dist/`、示例配置、README、构建信息。
- 保证不要求目标机安装 Node/npm；不打包 node_modules、测试、秘密或仓库路径。
- 获取 Windows Node 运行时要校验官方校验和/哈希，支持缓存，重复构建不下载脏文件；在 BUILD-INFO 记录运行时版本/哈希。若工作区无网络，构建脚本应给出明确错误，不能静默省略 Windows 包。
- Windows 入口正确转发 `setup`/`serve`/`ingest`/参数（含带空格路径），退出码与 Linux 一致；Linux wrapper 增加 `setup` 分支。
- 更新 `verify-package.ts`：
  - Linux：解压、`--help`/`--version`、`setup --help`、对 fake 中心启动 serve、心跳、ingest、ticket 取数、停止、日志无 secret（可复用任务 15 的 fake 中心）；
  - Windows：检查归档结构、运行时文件存在/哈希、入口脚本内容和关键路径；无法在 Linux 执行的部分明确跳过并记录。
- 更新 `src/connector/README.md` 与包内 README 的包内容/安装步骤；不修改共享文档索引。
- `scripts/package-connector.sh` 仍要服务现有 E2E/冒烟流程，并新增/保留 Windows 包输出；失败要非零退出。

## 验收

- Linux 包通过完整解压冒烟；Windows 包结构/哈希/入口检查通过，并生成 Windows 人工验收所需的包路径与摘要。
- 两个包都能从解压目录运行 `setup` 入口；包内 `--help` 列出 setup/serve/ingest。
- 不引入额外的目标机运行时依赖；打包过程不打印/写入 PAT、凭据、私钥。
- 现有 `scripts/package-connector.sh --smoke` 仍可用（在对应测试环境）。

## 验证

- 运行 `bash scripts/package-connector.sh`（或等价构建）并记录产物哈希/摘要；如环境允许，运行一次 Linux 包冒烟。Windows 仅做结构/哈希检查，实际运行交任务 18。

## Comments

### 交付信息

- 分支：`t16-connector-packages`
- 实现提交：`646997d`（`feat(connector): 交付 Linux/Windows 自包含安装包与校验`）；本交付记录随后单独提交。
- 改动范围：
  - `src/connector/scripts/package.mjs`（重写：Linux tar.gz + Windows zip；官方 Node LTS `v22.22.2` 下载/校验/缓存/镜像/离线；入口脚本与 BUILD-INFO 生成）
  - `src/connector/scripts/verify-package.ts`（重写：Linux 完整解压冒烟 + 非交互 setup + 生成配置 serve/ingest + ticket 取数；Windows 结构/哈希/入口/launcher 检查与明确跳过项）
  - `scripts/package-connector.sh`（产出双平台包；保留 `--smoke`/`--no-build`/`--help`；不再回退省略 Windows 包；`--no-build` 重新运行 verify）
  - `src/connector/test/package-{runtime,entries,inspect}.test.ts`（新增 11 个用例；不访问网络）
  - `src/connector/README.md`、`tests/connector/README.md`、`docs/connector.md`、`docs/deployment.md`（包内容、setup/serve/ingest 用法、Windows 说明、BUILD-INFO、验证范围与限制）
- 未改：中心/连接器核心实现（`src/connector/src/**`）、`src/connector/config.example.json`（现有字段已与 setup 产物一致，verify 用 `loadConfig` 加载验证）、`scripts/e2e.sh`、共享文档索引、`src/mcp/**`。未触碰开发栈/人工验收环境。

### 命令与产物

```sh
source /home/lightning/work/feedstock/tmp/toolchain/env.sh
cd src/connector && npm test && npm run typecheck
cd <repo> && bash scripts/package-connector.sh            # 构建 + 打包 + verify + 解压检查
cd <repo> && bash scripts/package-connector.sh --no-build # 复用 dist-package 产物并重跑 verify
cd src/connector && npm run verify-package                # 默认校验最新 Linux+Windows 产物（缺一失败）
```

产物（`tmp/connector-package/` 与 `src/connector/dist-package/`，均 gitignore；下面为本次构建，`BUILD-INFO` 中 commit=`646997dac6c5dfd0379729fa55ddef43a08989f0`）：

| 平台 | 产物 | 大小（字节） | SHA-256 |
| --- | --- | --- | --- |
| Linux x64 | `tmp/connector-package/feedstock-connector-linux-x86_64.tar.gz`（源：`src/connector/dist-package/feedstock-connector-0.1.0-linux-x64.tar.gz`） | 43996331 | `2089c4ee710fd025c38161307d4295b7af8703cc9137ebb356a2c1c3e4eb2ace` |
| Windows x64 | `tmp/connector-package/feedstock-connector-windows-x64.zip`（源：`src/connector/dist-package/feedstock-connector-0.1.0-windows-x64.zip`） | 33295934 | `0cd432c681ed9e76f253728439261dee8f6fc09795b88d2a153b26bf773189b2` |

- 内置运行时：官方 Node LTS `v22.22.2`。Linux 归档 `node-v22.22.2-linux-x64.tar.gz` 的官方 SHA-256 `978978a6…e62a3`，包内 `runtime/bin/node` SHA-256 `81925c09…4e90`；Windows 归档 `node-v22.22.2-win-x64.zip` 的官方 SHA-256 `7c93e9d9…c57c`，包内 `runtime/node.exe` SHA-256 `ae1a5051…0dd3`。`BUILD-INFO.json` 记录了完整哈希与包内全部文件哈希（Linux 27 个文件、Windows 29 个文件）。
- 运行时下载缓存于 `src/connector/tmp/node-runtime-cache/v22.22.2/`（`SHASUMS256.txt` 与两个官方归档；重复构建均显示 `cached (sha256 verified)`）。`BUILD-INFO` 不记录构建机绝对路径；包内无 `node_modules`、测试、源码、秘密或仓库路径。
- 入口：Linux `bin/feedstock-connector`（`--help` 列出 setup/serve/ingest；显式 `serve`/`setup|ingest` 分支）；Windows 根目录 `feedstock-connector.cmd`、`feedstock-connector.ps1` + `bin/feedstock-connector.cjs`（`serve` → `dist/server.js`，其余 → `dist/cli.js`，原样转发 `%*`/`@args` 与退出码）。

### 验证结果

- `npm test` → **171 passed / 0 failed**（既有 160 + 新增打包 11）；`npm run typecheck` 通过；`git diff --check` 通过。
- `bash scripts/package-connector.sh` 实跑通过（`BUILD_RC=0`，含 `npm run package` 内 verify、`--no-build` 复用校验亦通过）。
- `npm run verify-package` 无参实跑通过：自动发现 Linux tar.gz + Windows zip 并校验，最终 `verify: PASS`：
  - **Linux 完整冒烟**：解压与包内容/禁止项/宿主路径/私钥扫描；`--help`（含 setup/serve/ingest）、`--version`、`setup --help`、`serve --help`、`ingest --help`、未知命令/非法 setup 选项退出码 2、带空格路径配置读取退出码 2；对 fake setup 中心执行非交互 `setup`（安装目录与 PAT 路径含空格）→ 生成 `connector.json`/`secrets/*`（0600、不含 PAT）且不启动服务；用生成配置 `serve` → 心跳 → 包内 CLI `--pat-file` `ingest` → SIGTERM 优雅停止 → JSON 日志与 stderr 无 secret；另一 fake 中心完成 `ingest` created + unchanged、ticket 核销与流式取数（字节/hash/CORS）、停止与日志脱敏。
  - **Windows 结构/哈希/入口**：zip 完整性与安全路径、顶层目录、必需条目、禁止项；`BUILD-INFO` 文件/运行时哈希；`runtime/node.exe` PE 头校验；与缓存官方归档的校验和链（归档 SHA-256 匹配 `SHASUMS256.txt`，`node.exe` 匹配官方归档成员）；`.cmd`/`.ps1` 关键路径与转发内容；`node --check` launcher；launcher 用宿主 Node 交叉验证 `--help`/`--version`/`setup --help`/`serve --help`/`ingest --help`、未知命令与非法选项退出码 2、带空格配置路径读取；与 Linux 包共享的 `dist/`、`docs/`、`README.md`、`config.example.json` 逐文件哈希一致（24 个文件）。
  - **Windows 明确跳过项（不计为通过）**：`feedstock-connector.cmd` 实机执行、`feedstock-connector.ps1` 实机执行、`runtime/node.exe` 实机执行、Windows 证书存储/系统信任（`certutil`）、交互式 `setup` TTY 与 Windows 路径/ACL 行为。输出中逐项 `SKIPPED` 并声明 `Windows native execution is NOT verified by this run`。
- 失败/离线路径实跑：`FEEDSTOCK_NODE_OFFLINE=1` + 空缓存 → 退出码 1，明确报缺少 `SHASUMS256.txt` 且不产出任何包；离线 + 损坏的缓存 Linux 归档 → 校验不匹配后丢弃并退出码 1，不静默使用脏文件、不省略 Windows 包。
- `bash scripts/check-docs.sh`：77 个 Markdown / 491 条相对链接；唯一问题为既有 `src/mcp/stdio_test.go:312: 出现此前状态描述`（不在本任务范围，未改 `src/mcp`）；本任务新增/修改文档与链接本身通过。
- 未实跑 `--smoke`（需要开发 E2E 栈，按任务要求不触碰开发栈/人工验收环境）；该分支保留原有逻辑与变量，仅包入口/运行时来源更新，建议在任务 17 或全量 `e2e.sh` 中覆盖。

### 给后续任务的包路径与用法

- **17（Linux 真实部署验证）**：用 `tmp/connector-package/feedstock-connector-linux-x86_64.tar.gz`（sha256 见上）。解压后：

  ```sh
  <pkg>/bin/feedstock-connector --help
  <pkg>/bin/feedstock-connector setup --non-interactive \
    --install-dir "$WORK/connector" --center-url "https://localhost:${CENTER_PORT}" \
    --ca-fingerprint "$CA_SHA256" --username alice --password-file "$SECRETS/center-password" \
    --listen-host 127.0.0.1 --listen-port 9443 \
    --public-fetch-url "https://localhost:9443/v1/files/content"
  <pkg>/bin/feedstock-connector serve --config "$WORK/connector/connector.json"
  <pkg>/bin/feedstock-connector ingest --config "$WORK/connector/connector.json" \
    --request "$WORK/request.json" --pat-file "$WORK/connector/secrets/pat.txt"
  ```

  参数含义、CA 指纹、已有证书/组织 CA、系统信任与同机/跨设备 SAN 限制见 `docs/connector-setup.md`；`setup` 不自动启动服务。若需保留本次构建产物，避免在验证前重跑打包（重跑会更新 `BUILD-INFO` 时间戳与产物哈希）。
- **18（Windows 连接器人工验收）**：用 `tmp/connector-package/feedstock-connector-windows-x64.zip`（sha256 `0cd432c681ed9e76f253728439261dee8f6fc09795b88d2a153b26bf773189b2`）。在未安装 Node 的 Windows x64 上解压到带空格路径，依次验证 `.\feedstock-connector.cmd --help`/`--version`/`setup --help`、`.\feedstock-connector.cmd setup`（交互、CA 指纹核对、数据源账户登录/改密、创建/复用 PAT 与连接器、证书/系统信任）、`serve`（中心 online）、`ingest --pat-file`、取票下载与 SHA-256 校验、停止与日志脱敏；并复核 `.ps1` 入口与 `cmd` 下 `Ctrl+C` 停止表现（`.cmd` 可能提示是否终止批处理，以服务实际优雅退出为准，需人工确认）。结构检查未覆盖的项见上；未完成实机验证前不要写“Windows 已验证”。
- **19（最终集成/文档）**：已同步 `src/connector/README.md`、`tests/connector/README.md`、`docs/connector.md`（§1/§6.2/§7/§9/§10）与 `docs/deployment.md`（§7/§13）；`config.example.json` 未改（字段已与 setup 产物一致，verify 已加载验证）。`scripts/e2e.sh` 的汇总行仍只提取 `^(tar|smoke):`，Windows 包信息在 `package-info.txt` 的 `windows_zip`/`windows_sha256` 中；如需在 E2E 汇总显示 Windows 包，可在 19 调整该 grep。`check-docs` 仍需处理既有 `src/mcp/stdio_test.go:312` 问题。`docs/connector.md` 中 `docs/` 参考副本的跨文档链接指向仓库文档，包内未全部附带（README 已说明）。

### 遗留 / 风险

- **Windows 原生执行未验证**：Linux 自动化只验证归档结构、哈希/官方校验和链、入口脚本内容、PE 头与 launcher 转发（宿主 Node）；`.cmd`/`.ps1`、`node.exe`、`certutil` 系统信任、交互式 `setup` 与 Windows 路径/ACL 需任务 18 实机确认。
- **Windows `Ctrl+C` 停止**：launcher 忽略父进程 `SIGINT` 并等待子服务优雅退出；`.cmd` 在收到 Ctrl+C 时可能提示“终止批处理操作吗”，实际是否提示/退出码需在 Windows 人工验收记录。
- **首次构建依赖网络**：需访问 nodejs.org（或 `FEEDSTOCK_NODE_MIRROR` 指定镜像）获取 `SHASUMS256.txt` 与运行时归档；缓存完整时可用 `FEEDSTOCK_NODE_OFFLINE=1` 离线构建；缓存不完整/损坏时非零失败（已实跑）。
- **`--smoke` 未在本任务实跑**：避免触碰开发栈；其逻辑保持原样，建议由任务 17/全量 E2E 覆盖。
- **产物哈希随构建变化**：`built_at`/归档时间戳会导致重跑打包后 sha256 变化；用于 18/19 的产物与哈希以本记录为准（或重新构建后更新记录）。
- **Node 版本固定**：默认 `v22.22.2` 写在 `package.mjs`；如需升级同步更新 `RUNTIME_VERSION`、运行时校验测试与文档。`FEEDSTOCK_NODE_VERSION` 覆盖时 verify 需在相同环境变量下运行。
- **构建主机限制**：`package.mjs` 仅支持在 Linux x64 上构建/校验 Linux x64 与 Windows x64 包；`python3` 用于创建/检查 zip，`git` 缺失时 `commit` 记为 `unknown`。
- **未改共享索引与 `scripts/e2e.sh`**：任务 19 统一收口；`check-docs` 的既有 `src/mcp` 问题不在本任务写入范围。

### 合并后复测（integration/post-acceptance-capabilities）

- 已合并 `integration/post-acceptance-capabilities`（`e0f0ffb`，含任务 04 MCP 打包与 `src/mcp/stdio_test.go` 注释修正），合并提交 `d2ec706`；无冲突，未改动本任务写入范围内文件（合入内容仅为 `docs/mcp.md`、`scripts/package-mcp.sh`、`src/mcp/README.md`、`src/mcp/stdio_test.go` 与任务 04 issue）。
- 合并后 `cd src/connector && npm test` → **171 passed / 0 failed**；`npm run typecheck` 通过；`git diff --check` 通过。
- 合并后 `bash scripts/check-docs.sh` → **OK（79 个 Markdown，568 条相对链接）**；集成分支中 `src/mcp/stdio_test.go` 注释修正后，建包阶段存在的既有文档门禁问题已消失。
- 合并后 `bash scripts/package-connector.sh --no-build` → 通过（Linux 完整冒烟 + Windows 结构/哈希/入口 + cross 一致性 + 解压入口检查）；产物与哈希保持不变：
  - Linux `2089c4ee710fd025c38161307d4295b7af8703cc9137ebb356a2c1c3e4eb2ace`（43996331 字节）
  - Windows `0cd432c681ed9e76f253728439261dee8f6fc09795b88d2a153b26bf773189b2`（33295934 字节）
- `BUILD-INFO.json` 的 `commit` 为打包实现提交 `646997dac6c5dfd0379729fa55ddef43a08989f0`；合并提交未改动包内任何文件（合入的 MCP 文件不进入连接器包），产物继续保持有效。
- 随后集成分支再合入任务 14（`16529d5`：`docs/center-install.md`、`scripts/install-center.sh`、`scripts/package-center.sh`、任务 14 issue），与本任务写入范围无交集；再次合并提交 `311fa84`，无冲突。合并后复测：`npm test` → **171 passed / 0 failed**；`git diff --check` 通过；`bash scripts/check-docs.sh` → **OK（80 个 Markdown，580 条相对链接）**；`bash scripts/package-connector.sh --no-build` → 通过（Linux 冒烟 + Windows 结构/哈希/入口 + cross 一致性），产物与上述 Linux/Windows 哈希保持一致。
