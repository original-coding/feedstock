Status: done
Type: task
Area: deployment
Blocked by: 02
Write scope: `src/connector/src/download.ts`（新增）、`src/connector/src/cli.ts`、`src/connector/src/instance.ts`（如需）、`scripts/connector-control.sh`、`scripts/connector-cli.sh`、`scripts/connector-cli-install.sh`（如需）、`src/connector/windows/connector.ps1`、`src/connector/windows/connector.cmd`、`src/connector/windows/feedstock-connector-cli.ps1`、`src/connector/windows/feedstock-connector-cli.cmd`、`tests/connector/test-global-cli.sh`、`tests/connector/test-control-entry.sh`、`tests/connector/test-container-install.sh`、`tests/connector/test-standalone-install.sh`、`tests/connector/test-windows-files.sh`、`tests/connector/README.md`、`src/connector/test/download*.test.ts`（新增）、`src/connector/test/cli.test.ts`、`.scratch/connector-embedded-mcp/issues/03-cli-download-mcp-config.md`

# 03 全局 CLI `download` 与 `mcp config`

## 背景

按 `.scratch/connector-embedded-mcp/spec.md` §3.2、§3.3：MCP 删除下载工具；下载由宿主机全局 CLI `feedstock-connector download --project-id <uuid> --file-id <uuid> --out <目标文件路径> [--force] [--json]` 完成；全局 CLI 还提供 `feedstock-connector mcp config [--json]` 输出本地 MCP 通用配置描述（URL、Authorization PAT、CA、data_dir、download_command、mcpServers 片段）。

前置：issue 02（容器 ingest 临时目录/移除 `--direct`/锁回退）已合并，`cli.ts`/`connector-control.sh` 基线以合并后为准。T01 并行实现 `/mcp` 端点与 `spec/mcp`；本任务不修改 `spec/mcp`、旧 MCP 删除/文档（T04）、部署 e2e/验收记录（T05）。

先读 spec §3.2/§3.3、issue 01/02 Comments、旧 Go MCP 下载实现 `src/mcp/download.go`/`tools_download.go`/`center.go`（在 T04 删除前参考其中心流程/校验/错误映射；不要依赖它运行）。

## 交付

### 1. 运行时 `download`（TS）

- 在连接器运行时新增内部 `download` 命令（建议独立模块 `src/connector/src/download.ts`，由 `dist/cli.js download` 调用；或在 `cli.ts` 中实现）：
  - 参数：`--config <path>`、`--project-id <uuid>`、`--file-id <uuid>`、`--out <path>`、`--force`、`--json`；`--help`/`-h`；未知参数退出 2；PAT 从配置对应 `<data>/secrets/pat.txt` 读取（或按实例布局推导；不要求 `--pat`；不打印 PAT/凭据/ticket）。
  - 流程：用实例配置/CA/PAT 调中心（详情校验文件属于项目 → `POST /api/v1/files/fetch-ticket`）→ 凭 ticket 直连返回的 `connector_url` 取数（`Authorization: Bearer <ticket>`，不发送 PAT）→ 校验 SHA-256/响应头/大小/状态 → 写入目标路径。
  - 目标路径：`--out` 必填非空文件路径；相对路径按运行时 cwd 解析；父目录不存在时创建；目标为目录失败；目标已存在且非 `--force` 失败；`--force` 仅替换目标文件本身、不写穿符号链接；在目标目录写唯一临时文件、流式 SHA-256、`fsync`、原子重命名；失败清理临时文件、不破坏旧目标；校验失败/中心或连接器错误按既有 problem/`mcp.*`/CLI 错误映射返回合适退出码和中文/可复制下一步。
  - `--json` 输出：`file_id`、`project_id`、`path`、`bytes`、`sha256`、`content_hash`（不要 `saved_path`）；人读输出中文摘要；stdout 仅结果、诊断写 stderr。
  - 要求连接器运行中（ticket 需连接器核销/取数）；连接器未运行/未 setup 给出明确错误与 `feedstock-connector start`/`setup` 下一步。
- 复用现有 CA/HTTPS 校验、problem 清洗、request id、真实连接器取数协议；不新增中心 API；不引入新运行时依赖（Node 内置即可）。

### 2. 全局 CLI / 实例控制入口 `download`

- `scripts/connector-cli.sh`：新增 `download` 命令帮助/参数校验/转发；允许 `--json`（更新 `--json` 仅 status/info 的校验为 status/info/download/mcp config 或相应设计；`--home`/`--` 语义保持一致）；未知命令/参数退出 2；帮助中文。
- `scripts/connector-control.sh`：新增 `download` 子命令与帮助：
  - 独立包：调用 `app/runtime/bin/node app/dist/cli.js download --config <data>/connector.json --project-id ... --file-id ... --out <目标> [--force] [--json]`；目标路径为宿主路径，runtime 直接写。
  - 容器：在 `<data>/.download-tmp/<任务ID>/` 创建宿主临时目录（0700，确保容器 UID 可读写/可写；root 安装 UID=10001 处理），一次性容器运行 `download` 到容器内 `/data/.download-tmp/<任务ID>/...`，宿主机再把结果文件校验/原子复制到 `--out` 目标，清理 `.download-tmp/<任务ID>/`；失败/中断清理；不挂载 agent 目标目录；`--json`/人读输出由控制入口输出最终结果（`path` 为宿主目标路径）。
  - `--home` 由全局 CLI 选择实例；`connector.sh download` 直接调用时也支持参数。
- Windows：`src/connector/windows/connector.ps1` 支持 `download`（直接调用 app node dist/cli.js download 到宿主目标路径；确认/错误/帮助/`--json`）；`feedstock-connector-cli.ps1` 允许并转发 `download`、`--json`；静态断言。
- 更新 `test-global-cli.sh`、`test-control-entry.sh`、`test-container-install.sh`、`test-standalone-install.sh`、`test-windows-files.sh` 覆盖新命令/帮助/转发/参数/`--json`/容器临时目录与宿主复制（stub Docker 断言无 agent 目标目录挂载、含 `.download-tmp` 挂载、清理）、独立包直接落盘、错误/退出码。

### 3. 全局 CLI / 实例控制入口 `mcp config`

- 命令：`feedstock-connector mcp config [--json]`（同时支持 `feedstock-connector mcp --help`/`help mcp`、实例 `connector.sh mcp config`/`connector.cmd mcp config`）。
- 读取实例安装目录：`install.env`、`connector.json`、`data/secrets/pat.txt`、CA 文件（`ca_cert_file` 或 `data/secrets/ca.crt`）；端口取配置/`install.env`（默认 9044）；不要求连接器运行、不要求 Docker/中心在线（容器形态也不启动容器）。
- PAT 缺失/不可读/为空 → 退出 2，中文错误 + 先完成 setup/写入 PAT 的下一步；未安装/未 setup → 退出 2；PAT 存在（即使过期/撤销）→ 输出配置。
- JSON 通用描述（stdout 仅 JSON）至少：
  ```json
  {
    "transport": "streamable-http",
    "url": "https://127.0.0.1:<port>/mcp",
    "headers": {"Authorization": "Bearer <PAT>"},
    "ca_file": "<host path or null>",
    "ca_fingerprint": "<hex or null>",
    "data_dir": "<host data dir>",
    "download_command": "feedstock-connector download --project-id <uuid> --file-id <uuid> --out <path>",
    "mcp_servers": {"feedstock_mcp": {"type": "http", "url": "...", "headers": {"Authorization": "Bearer <PAT>"}}},
    "instructions": "本地 MCP：检索/详情/申请；下载请在本机运行 feedstock-connector download；仅同主机本地使用"
  }
  ```
  （字段名可微调但须在 spec/文档/测试一致；`ca_file` 文件不存在/系统信任模式为 null；`ca_fingerprint` 可计算时输出；PAT 明文输出。）
- 人读输出中文：URL、PAT（标注敏感）、CA 文件/指纹、数据目录、下载命令、`mcpServers` 示例、提示仅本地使用且勿写入日志/仓库。
- Linux `connector.sh`/`connector-cli.sh` 与 Windows `connector.ps1`/`feedstock-connector-cli.ps1` 均支持；Windows 静态测试；更新 `test-global-cli.sh`/`test-control-entry.sh`/`test-windows-files.sh` 覆盖离线/停止、PAT 缺失、未 setup、`--home`、JSON 字段、人读含 PAT、无凭据/私钥泄漏（PAT 按设计输出）。
- `--json` 白名单、帮助/`help mcp`/未知参数退出码与既有 CLI 一致。

### 4. 文档/测试交接

- 本任务可更新 `tests/connector/README.md` 测试说明（其余文档由 T04 负责；在 Comments 提供 CLI 帮助/JSON 字段/命令示例给 T04）。
- 确保敏感扫描/日志：`download`/`mcp config` 除按设计输出 PAT（仅 `mcp config`）外不泄漏其他秘密；`download` 输出不含 PAT/凭据/ticket。
- Comments 记录：runtime/CLI 接口、容器下载流程、`mcp config` 字段示例、测试断言数、给 T04/T05 的文档与 e2e 要点、未覆盖项（Windows 原生人工验收；真实容器/独立包下载实栈由 T05 覆盖）。

## 验收

- `feedstock-connector download` 在独立包实栈（或 fake 中心/连接器单测+脚本）正确取数、校验、写目标、覆盖/失败/清理；容器路径按任务临时目录+宿主复制实现（stub 断言+真实由 T05 覆盖）；帮助/退出码/`--json` 正确。
- `feedstock-connector mcp config` 输出符合字段契约、含 PAT/CA/data_dir/download_command/mcp_servers、`--home` 与离线/停止/PAT 缺失/未 setup 行为正确；人读/JSON 可用。
- 旧命令/测试不回归；`tests/connector/test-*.sh`、`npm test`/typecheck 通过。

## 验证

- `cd src/connector && npm test && npm run typecheck`
- `bash tests/connector/test-global-cli.sh`、`bash tests/connector/test-control-entry.sh`、`bash tests/connector/test-container-install.sh`、`bash tests/connector/test-standalone-install.sh`、`bash tests/connector/test-windows-files.sh`
- `bash -n scripts/connector-control.sh scripts/connector-cli.sh scripts/connector-cli-install.sh`
- 可行时用 fake center/真实本地栈跑 `download` 冒烟并记录；`git -c core.whitespace=cr-at-eol diff --check`。
- 在 Comments 记录命令/结果、接口字段、遗留、给 T04/T05 要点。

## Comments

### 实现记录（E03）

分支 `e03-cli-download`（基于 `integration/connector-embedded-mcp@db4d2b3`，已含 E01 `/mcp` 与 E02 容器 ingest 临时目录）。未修改 `spec/mcp/**`、`src/mcp/**`、`src/connector/src/{http,mcp*,ingest,storage}.ts`、`docs/**`、`src/connector/src/instance.ts`（无需）。

#### 1. 运行时 `download`（`src/connector/src/download.ts` + `cli.ts`）

- 入口：`dist/cli.js download --config <data>/connector.json --project-id <uuid> --file-id <uuid> --out <路径> [--force] [--json]`；由 `scripts/connector-control.sh` 调用；全局 CLI 不直接调用运行时。
- 参数：`--config`、`--project-id`、`--file-id`、`--out`（均必填；ID 须为 UUID，规范化为小写）、`--force`、`--json`、`--help/-h`；支持 `--flag=value`；未知参数/位置参数/缺必填/非法 UUID/非法 `--out`（空、NUL、以 `/` 或 `\` 结尾、basename 为 `.`/`..`）→ 退出 2，中文错误 + 下一步；stdout 为空。
- 数据来源：`loadConfig(--config)`；CA 取 `ca_cert_file`（缺失即系统信任）；PAT 固定从 `<dirname(storage_dir)>/secrets/pat.txt` 读取（与 E01 `/mcp` 端点 PAT 解析规则一致；标准布局即 `<data>/secrets/pat.txt`），不读 `FEEDSTOCK_PAT`/`--pat`；PAT 缺失/不可读/为空/内容含空白或控制字符 → 退出 2 + `feedstock-connector setup` 下一步；不打印 PAT/凭据。
- 中心流程（复用旧 MCP 下载语义，不新增中心 API；不引入新依赖，仅 Node 内置 `https`/`fs`/`crypto`）：
  1. `POST /api/v1/projects/detail?project_id=...`（`Authorization: Bearer <PAT>`、`X-Request-Id`、`Accept: application/json`、CA 校验、不跟随重定向、15s 超时、64 MiB 响应上限）；要求 `project_id` 与请求一致且 `files[]` 含 `file_id`，否则 `mcp.center_invalid_response`；文件不在可见列表 → `resource.not_found`（不申请 ticket）。
  2. `POST /api/v1/files/fetch-ticket?file_id=...`；严格校验 `schema_version=1`、`ticket`（32..512、无空白/控制字符）、`file_id` 一致、`file_hash` 64 位小写 hex、`expires_at` RFC3339、`connector_url`（https、无 userinfo/`#`、无既有 `file_id`、追加 `file_id`，≤4096）；不合法 → `mcp.center_invalid_response`（不泄漏 URL）。
  3. 直连 `connector_url`：`POST` + `Authorization: Bearer <ticket>`（PAT 绝不发往连接器）、`Accept: application/octet-stream`、`Accept-Encoding: identity`、`X-Request-Id`、CA 校验/不重定向/30s 空闲超时；非 200 读取 ≤1 MiB problem 并映射；200 预检 `Content-Type=application/octet-stream`、`Content-Encoding` 仅 identity、`X-Feedstock-Content-Hash`（若有且须唯一、合法、等于 ticket `file_hash`）、`Content-Length`（须合法且 ≤1 GiB）。
- 目标路径与原子写：`--out` 相对路径按进程 cwd 解析为绝对路径；目标为目录（含 `--force`）→ 退出 1 `download.target_is_directory`；目标已存在（普通文件或符号链接，含悬空链接）且未 `--force` → 退出 1 `download.target_exists`（在联系中心前即失败）；非普通文件/非符号链接 → 退出 1 `download.target_not_regular`。父目录在下载成功后 `mkdir -p` 创建；在目标同目录以 `O_EXCL` 新建 `0600` 唯一临时文件 `.feedstock-download-<32hex>.tmp`，流式写入并同步计算 SHA-256（总字节 ≤1 GiB）；校验 `Content-Length` 与实际字节、SHA-256 与 ticket `file_hash`；`fsync` + `chmod 0600` + 关闭后再次校验目标前置条件，再 `rename` 原子替换（POSIX `rename` 替换符号链接本身，不写穿）；任何失败关闭 fd、删除临时文件、保留旧目标；重命名后 `--json`/人读输出。
- 错误映射：中心/连接器合法 RFC 9457 problem 透传 `code` + 安全 message（detail 优先、去控制字符、≤512 码点）+ `request_id`，并给中文下一步（如 `auth.token_invalid` → setup；`connector.offline` → `feedstock-connector start`）；非 problem/非法响应 → `mcp.center_invalid_response`/`mcp.connector_invalid_response`；网络/TLS 失败 → `mcp.center_unreachable`/`mcp.connector_unreachable`（未运行提示 `feedstock-connector start`）；本地失败使用 `mcp.download_too_large`、`mcp.download_incomplete`、`mcp.download_hash_mismatch`、`mcp.download_write_failed` 或 `download.target_*`。退出码：0 成功；1 运行期/目标/中心/连接器/校验/写入/未运行；2 用法/配置/PAT/CA；stdout 仅结果，诊断写 stderr；不打印 PAT、连接器凭据、ticket、connector_url、原文。
- 输出：`--json` 为单行 JSON，字段精确为 `file_id`、`project_id`、`path`（最终宿主绝对目标路径）、`bytes`、`sha256`、`content_hash`（后两者相等，不用 `saved_path`）；人读为中文摘要（`已下载文件到：…` + 项目/文件 ID、大小、SHA-256）。
- `cli.ts`：`--help` 增列 `download`；顶层帮助/说明更新；`download --help` 输出中文/英文混合运行时用法；不再把 `download` 视为未知命令；`mcp` 仍不是运行时命令。

#### 2. 全局 CLI 与实例控制入口

- `scripts/connector-cli.sh`：`download`/`mcp` 加入已知命令与帮助（`help download`/`help mcp`/`<cmd> --help`，含示例、`--home`、`--json`）；`--json` 白名单扩为 `status|info|download|mcp`（`mcp` 仅 `config`）；`download` 在全局 CLI 层校验必填/未知参数/位置参数/非法 UUID/非法 `--out`（退出 2）；`mcp` 要求恰好 `config`，未知子命令/多余参数退出 2；`forward_to_control` 对 `download`/`mcp` 追加 `--json` 并保留 `--home` 只选实例、`--` 语义不变。
- `scripts/connector-control.sh`（新增约 615 行；保留 E02 ingest 实现与 trap 结构，trap 扩展为同时清理 `.ingest-tmp` 与 `.download-tmp`）：
  - `download` 子命令/帮助；参数解析与校验（与运行时一致的前置校验）；`--json` 白名单加入 `download`/`mcp`；`--home`/`--json` 位置任意。
  - 独立包：`require_standalone_cli` → 配置/PAT 检查 → 目标前置检查 → 进程运行检查（`standalone_process_state`，否则退出 1 + `feedstock-connector start`）→ `node app/dist/cli.js download --config <data>/connector.json ... --out <宿主绝对目标> [--force] [--json]`，运行时直接写宿主目标并原样输出结果；相对 `--out` 由控制入口按当前 cwd 解析为绝对路径后传给运行时。
  - 容器：配置/PAT/目标检查 → `require_container_runtime` → 容器运行检查（`container_state`，否则退出 1 + start）→ 在 `<data>/.download-tmp/` 创建 `task.XXXXXXXX`（根/任务目录 `0700`，`.owner-pid` `0600`；root 安装 `HOST_UID=0 && CONNECTOR_UID!=0` 时 `chown CONNECTOR_UID:HOST_GID` 根、任务目录与 `.owner-pid`）→ 一次性容器 `run --rm --pull=never --network host --user UID:GID -v <data>:/data <image> download --config /data/connector.json --project-id ... --file-id ... --out /data/.download-tmp/<task>/payload --json`（不挂载 `--out` 目标目录/文件；不传 `--force`/`--direct`）→ 解析运行时单行 JSON 的 `sha256`/`bytes` → 校验宿主可见 `payload` 为普通文件且 SHA-256/大小与运行时一致 → 在宿主目标目录 `mktemp .feedstock-download.XXXXXX` + `cp` + `chmod 0600` + `sync -f` + 复核 SHA-256/大小 + 再次目标前置检查 + `mv -fT` 原子替换（`-T` 保证符号链接目标只替换链接本身，不写穿；下载期间目标变为目录/文件时按规则失败并保留旧目标）→ 输出宿主 `path` 的 JSON（单行，六字段）或中文摘要（不含容器临时路径）；成功/失败/中断由 trap 清理任务目录与宿主临时文件；`.download-tmp` 空根保留。
  - 陈旧清理：`cleanup_stale_download_tmp` 与 E02 `.ingest-tmp` 完全同策略（遍历一级条目；`.owner-pid` 存活则保留；mtime ≥ 1h 删除；只触碰 `.download-tmp`）；在容器 `start`/`setup` 启动前调用。
  - `mcp config`：离线读取 `install.env`、`connector.json`、`data/secrets/pat.txt`、CA（**不调用 Docker/不启动容器/不访问中心**）；`mcp` 子命令校验（无/未知子命令/多余参数退出 2）、`--json`/`--home`/帮助；无 `install.env` 由 `require_valid_install` 退出 2；配置缺失 → `setup` 下一步；PAT 缺失/不可读/空/含空白或控制字符 → 退出 2 + setup（不泄露 PAT 内容）；端口优先 config `listen_port`，回退 `install.env CONNECTOR_PORT`，默认 9044；URL `https://127.0.0.1:<port>/mcp`；CA `ca_cert_file` 映射 `/data`/`/data/...` 到宿主 `<data>`（相对路径按 data 目录），文件存在可读则输出宿主路径并计算首张证书 DER 的 SHA-256 指纹（否则 `null`）；`data_dir` 输出宿主路径（容器内 `/data` 在 human 与 `instructions` 说明）；`download_command` 固定示例；`instructions` 说明检索/详情/申请走 MCP、下载走 CLI、仅同主机本地使用；`--json` 字段精确为 `transport`、`url`、`headers`（`Authorization: Bearer <PAT>`）、`ca_file`、`ca_fingerprint`、`data_dir`、`download_command`、`mcp_servers`（`feedstock_mcp`：`type:http`、`url`、`headers`）、`instructions`；人读中文含 URL、PAT（标注敏感）、CA 文件/指纹、数据目录、下载命令、`mcpServers` 示例、仅本地/勿写日志仓库提示；PAT 按设计明文输出，不输出连接器凭据/私钥/证书 PEM。
- 帮助/退出码：`download`/`mcp` 加入控制入口总帮助、命令列表、`help` 主题、`--help` 主题、`--json` 白名单；`--json` 仅允许 `status|info|download|mcp config`；错误中文 + 下一步。

#### 3. Windows 模板（静态契约；原生实机未执行）

- `src/connector/windows/connector.ps1`：新增 `Invoke-Download` 与 `Invoke-McpConfig`；`download`/`mcp` 加入帮助/命令列表/分发/`--json` 白名单；`Invoke-Download` 解析 `--project-id/--file-id/--out/--force`（未知参数/非 UUID/目录/已存在无 `--force` 等与 Linux 对齐；相对 `--out` 解析为宿主绝对路径；运行中检查；调用 `app/runtime/node.exe app/dist/cli.js download --config <data>\connector.json ... --out <宿主目标> [--force] [--json]`）；`Invoke-McpConfig` 离线读 `install.env`/`connector.json`/PAT/CA（`/data` 路径映射、首张证书 SHA-256 指纹、`ConvertTo-Json -Depth 8` 输出同字段、人读敏感提示、PAT 缺失/空/非法退出 2）；PEM 标记运行时拼接，模板无 `BEGIN CERTIFICATE` 字面量。
- `src/connector/windows/feedstock-connector-cli.ps1`：`KnownCommands` 加 `download`/`mcp`；帮助/示例/`--json` 文案；`Test-DownloadArgs`/`Test-McpArgs`；`--json` 白名单扩为 `status|info|download|mcp`；对 `download`/`mcp` 自动追加 `--json` 转发；`--home`/`--` 语义不变。
- `connector.cmd`/`feedstock-connector-cli.cmd` 无需改动（仅转发 ps1）。

#### 4. 测试与结果（worktree `tmp/worktrees/e03-cli-download`）

- `src/connector/test/download.test.ts`（新增 11 用例；fake center + 真实连接器栈 + 测试 CA 的真实 TLS，spawn `dist/cli.js download`）：成功（详情/取票/连接器核销取数/SHA/原子落盘/0600/无临时文件/无 PAT、凭据、ticket/中心仅收 PAT、ticket 仅连接器→中心核销）；人读；相对 `--out` + 父目录；`--help`/缺参/未知参数/非法 UUID/非法 `--out`/缺配置；目标已存在/`--force`/目录/符号链接不写穿；ticket 哈希不符（旧目标保留 + 临时清理 + 不写新目标）；中心 problem 映射（`access.denied`/`connector.offline`/非法 ticket 响应不泄漏 URL）；文件不属于项目 → `resource.not_found` 不取票；连接器未运行 → `mcp.connector_unreachable` + start 提示；PAT 缺失/空/无效 → 退出 2 且不触网；自建 fake connector（TLS）覆盖 Content-Type、响应头 hash、流式 SHA 不符、截断（Content-Length 不符）、超 1 GiB、失败清理。
- `src/connector/test/cli.test.ts`：CLI surface 更新为 `ingest` + 内部 `download`（`mcp` 仍非运行时命令），帮助/未知命令断言更新。
- `tests/connector/test-global-cli.sh`（757 pass）：新增 `download`/`mcp config` 帮助、参数校验、转发、`--json`（前置/后置/`=` 形式）、`--home`、`--json` 白名单、Windows 静态断言。
- `tests/connector/test-control-entry.sh`（745 pass）：新增 `mcp config`（帮助、单独/容器离线不调用 Docker、字段/URL/CA 指纹/端口优先级/`/data` 映射/`--home`/PAT 缺失/空/无效/缺配置/人读敏感提示）与 `download`（standalone 转发/相对目标/覆盖/目录/参数/停止/PAT 缺失/缺配置/全局 CLI `--home`；容器 `.download-tmp` 任务目录与权限、仅挂载 data、无目标目录/文件挂载、宿主校验复制、`--json` 宿主路径、人读、`--force`/符号链接不写穿/目录/目标已存在、容器失败退出码透传、哈希不符、无 payload、未运行、PAT 缺失、缺配置、非法 `--out`、TERM 中断清理、陈旧 `.download-tmp` 清理、root 安装 chown）；Windows 静态断言补 download/mcp。
- `tests/connector/test-container-install.sh`（497 pass）：新增 `download --help`、`mcp config`（不调用 Docker、字段、`--home`、PAT 缺失）、容器 `download`（`.download-tmp` 任务目录/仅挂载 data/宿主校验复制/清理/权限/覆盖/目录/失败退出码/哈希不符/未运行/PAT 缺失/人读）。
- `tests/connector/test-standalone-install.sh`（318 pass）：新增 `mcp config`（运行中/停止离线、字段、CA 路径、非 PEM CA 指纹 null、PAT 缺失）、`download`（运行时转发/宿主目标/0600/相对与绝对/已存在/`--force`/目录/停止提示/缺 PAT）。
- `tests/connector/test-windows-files.sh`（107 pass）：新增 download/mcp config 的 Windows 控制入口/全局 CLI 静态断言（帮助、映射、`--json` 白名单、敏感提示、无秘密/PEM 字面量）。
- `tests/connector/test-skill-package.sh`：通过（无回归）。
- 其他：`cd src/connector && npm test` → **239 tests / 239 pass**；`npm run typecheck` 通过；`bash -n scripts/connector-control.sh scripts/connector-cli.sh scripts/connector-cli-install.sh` 通过；`bash scripts/check-docs.sh` OK；`git -c core.whitespace=cr-at-eol diff --check` 通过；`tests/connector/README.md` 最小更新（download/mcp config 覆盖说明；未重写文档其余部分）。
- 手工冒烟：用临时安装目录 + openssl CA 验证 `connector.sh mcp config --json/人读/缺 PAT/缺配置`、容器 `/data` CA 映射与指纹；`download` 的完整 HTTP/TLS 闭环由 `download.test.ts`（真实连接器 `dist/server.js` + fake center + 测试 CA）覆盖。

#### 5. 给 T04（旧 MCP 退役与文档）的要点

- 需在 `docs/connector.md`/`docs/connector-container.md`/`docs/connector-setup.md`/`docs/mcp.md`/`docs/deployment.md`/`docs/windows-connector-acceptance.md` 补齐当前命令与行为：
  - `feedstock-connector download --project-id <uuid> --file-id <uuid> --out <路径> [--force] [--json]`：必填/退出码（0/1/2）、目标规则（目录/已存在/`--force` 只替换目标不写穿符号链接、相对路径按 cwd、父目录自动创建）、`--json` 六字段（`file_id`、`project_id`、`path`、`bytes`、`sha256`、`content_hash`，无 `saved_path`）、人读中文摘要、需要连接器运行、容器走 `<data>/.download-tmp/<任务ID>/payload` + 宿主校验/原子复制/清理（不挂载目标目录）、陈旧 `.download-tmp` 清理、`start`/`setup` 清理。
  - `feedstock-connector mcp config [--json]`：离线/停止可用（不要求 Docker/中心；容器形态不启动容器）；JSON 字段与示例（`transport`、`url`、`headers`、`ca_file`、`ca_fingerprint`、`data_dir`、`download_command`、`mcp_servers`、`instructions`）；PAT 来自 `<data>/secrets/pat.txt`、按设计明文输出（注明敏感、勿写日志/仓库）；PAT 缺失/空/无效/未 setup 退出 2 与 setup 下一步；`--home`；端口优先级 config `listen_port` > `install.env CONNECTOR_PORT` > 9044；CA 宿主路径映射与指纹；仅同主机本地使用；`--json` 白名单扩为 status/info/download/mcp config。
  - 帮助/文档提示：`download` 需要运行中连接器（`start`）；`mcp config` 输出敏感 PAT；`listen_host` 仅绑定非 loopback 时 `/mcp` 本地不可用（E01 已有）。
- 删除/改写旧 MCP 下载描述（`feedstock_download_file`、MCP 下载到下载目录等）时，以本任务运行时/CLI 行为为准；不要恢复旧 `mcp.download_*` 为 MCP 契约错误码（它们仅作为 CLI 内部错误码出现在 stderr）。
- `tests/connector/README.md` 已最小更新，可按 T04/T05 口径重写。

#### 6. 给 T05（e2e/验收）的要点

- 实栈（独立包 + 容器）：用 MCP `feedstock_search_projects`/`feedstock_get_project` 得到的 `project_id`/`file_id`，运行 `feedstock-connector download --project-id ... --file-id ... --out <临时目标> --json`，校验 JSON 六字段、宿主目标内容/字节/SHA-256 等于源文件；`--force` 覆盖、无 `--force` 已存在失败并保留旧目标、目标为目录失败；容器形态确认只在 `<data>/.download-tmp/<任务>/payload` 取数、仅挂载 data、无 agent 目标目录挂载、成功后 `.download-tmp` 清空、陈旧残留由 `start`/`setup` 清理；停止连接器后 `download` 退出 1 且提示 `feedstock-connector start`。
- `mcp config --json` 实栈：字段/URL（实际 `CONNECTOR_PORT`，容器宿主映射）/PAT（等于 `data/secrets/pat.txt`）/`ca_file`（容器 `/data` 映射）/`ca_fingerprint`（独立计算一致）/`data_dir`/`download_command`/`mcp_servers`/`instructions`；`--home` 多实例；PAT 缺失/未 setup 退出 2；离线（停连接器/停 Docker）仍可输出；容器形态不调用 Docker。敏感扫描：`mcp config` 输出含 PAT 按设计，勿将整段输出当作泄漏；`download` 输出/日志/连接器日志不得含 PAT、凭据、ticket。
- 包/镜像：`download` 依赖镜像内 `dist/cli.js`（随包构建）；容器离线包/镜像需在当前 HEAD 重新构建后验证；`connector-control.sh` 需 GNU coreutils（`sha256sum`、`readlink -m`、`stat -c`、`mv -T`、`sync -f`、`base64`），Linux 安装包已具备。
- `scripts/e2e-installers.sh`/`tests/deploy/**` 现有测试若对 `--help`/命令面或敏感扫描有断言，需纳入 `download`/`mcp config`；`tests/connector/` 各脚本已覆盖大量 stub 断言，e2e 重点放真实安装/中心/连接器/CLI/MCP 闭环。

#### 7. 未覆盖项与说明

- Windows 原生执行未在本环境验证（无 PowerShell/pwsh）：`connector.ps1`/`feedstock-connector-cli.ps1` 仅做静态断言（编码/CRLF/BOM、帮助、命令映射、参数校验、`--json` 白名单、无秘密/PEM 字面量）；真实 Windows 实机由人工验收/T05 记录。
- 真实容器/独立包实栈的 `download`/`mcp config`（真实中心、真实镜像/连接器）未在本任务运行（由 T05 覆盖）；本任务的容器/独立包路径使用 stub Docker/CLI 验证控制入口与运行时约定，运行时 HTTP/TLS 闭环由 `download.test.ts` 真实连接器覆盖。
- 未单测：中心不可达/超时/64 MiB 限制、`Content-Encoding` 非 identity、重复 `X-Feedstock-Content-Hash` 头、`Content-Disposition`（CLI 不依赖文件名）、目标为非普通文件（FIFO 等）；运行时对这些分支有实现与通用映射，但未逐一构造用例。
- `sync -f` 为 best-effort（不可用时忽略）；文件系统级掉电持久性未做专项测试。
- 容器 `download` 的 `payload` 由容器 UID 创建，宿主 root 安装依赖 root 读取；非 root 安装宿主与容器 UID 相同；未在真实 root 安装实跑（用 fake `chown` 验证调用与权限位/任务目录 0700）。
- 若未来允许自定义 `storage_dir` 偏离 `<data>/storage`：运行时 PAT 按 `dirname(storage_dir)/secrets/pat.txt`（与 MCP 一致），控制入口预检按 `<data>/secrets/pat.txt`；当前 setup/安装布局固定一致，未支持自定义差异。
- 已按约定仅改本任务写范围；`src/connector/src/instance.ts` 无需修改（`mcp config` 全在控制入口/Windows PS 实现，容器形态无需宿主 Node）；`spec/mcp/**`、`docs/**`、旧 MCP 删除与 e2e/验收记录留待 T04/T05。
