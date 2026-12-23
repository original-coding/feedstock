Status: ready-for-agent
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
