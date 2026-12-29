# 连接器测试说明

连接器的源码、构建与单元测试在 `src/connector/`；全局 CLI、实例控制入口、安装器与 SKILL 包的沙箱/静态测试位于仓库根 `tests/connector/`；真实部署栈验证见 `tests/deploy/README.md`。

## 运行

```sh
cd src/connector
npm install          # 首次（仅 typescript / @types/node / tsx）
npm test             # pretest 先 npm run build；随后跑 test/*.test.ts 全部用例
npm run build
npm run typecheck
npm run package      # 产出 Linux tar.gz 与 Windows zip，下载/校验官方 Node 运行时并执行端到端校验
npm run verify-package   # 重新校验 dist-package/ 下最新 Linux 与 Windows 产物（可用 --linux-only/--windows-only）

# 仓库根：全局 CLI / 实例控制入口 / 安装器 / SKILL 包（不访问网络、不启动真实 Docker/中心，不触碰人工验收环境）
bash tests/connector/test-global-cli.sh
bash tests/connector/test-control-entry.sh
bash tests/connector/test-container-install.sh
bash tests/connector/test-standalone-install.sh
bash tests/connector/test-windows-files.sh
bash tests/connector/test-ca-trust.sh
bash tests/connector/test-center-ca-trust.sh
bash tests/connector/test-skill-package.sh
```

- 单元测试不依赖真实中心、数据库、Docker 或外部网络；只依赖 Node 22 与 `openssl`（生成临时证书）和 Linux 文件系统语义。打包测试只验证运行时选择、校验和解析、镜像/离线逻辑、入口脚本与包内容规则，不访问网络；实际运行时下载/校验由 `npm run package` 执行。
- 每次测试运行会在 `src/connector/tmp/` 或仓库 `tmp/` 创建临时目录（已 gitignore），用例结束清理。
- 非回环来源用例需要主机存在非回环 IPv4；若没有会自动跳过（`t.skip`），其余用例不跳过。
- `tests/connector/test-*.sh` 仅依赖 bash、coreutils、node、python3、openssl 与系统 `tar`/`grep`/`sed`；`test-container-install.sh` 用本地 stub 替代 Docker，`test-standalone-install.sh` 用 stub 连接器/伪运行时。系统信任相关用例使用 `CONNECTOR_CA_TRUST_ROOT`/`CONNECTOR_CA_TRUST_EUID` 临时根与 fake `openssl`/`sudo`/`install`/`update-*`，不读写真实 `/etc`、`/usr` 或系统证书存储，也不会等待交互输入（交互分支由伪 TTY 驱动）。`test-control-entry.sh`、`test-container-install.sh`、`test-standalone-install.sh` 另默认设置空 fake root 并把 `sudo`/`install`/`update-ca-*`/`trust`/`certutil` 守卫放入 PATH：任何用例意外触发真实宿主信任命令都会被拦截并记录，脚本末尾断言守卫日志为空；`test-center-ca-trust.sh` 从 `install-center.sh` 的显式测试接缝提取信任函数，在独立 fake root/PATH 下覆盖中心安装器分支。伪 TTY 交互用例需要 util-linux `script`，缺失时自动跳过并在输出中标注。Windows 原生执行不在 Linux 自动化范围。

## 单元与集成测试（`src/connector/test/`）

| 文件 | 覆盖 |
| --- | --- |
| `canonical.test.ts` | `spec/fixtures/snapshot-hash-v1.json` 两向量（规范化快照、canonical JSON、hash）、标签/文件乱序与请求元数据不影响 hash、UTF-8 字节序排序、JCS 转义/键排序、`projectKey` |
| `config.test.ts` | 配置加载/必填项/默认值/相对路径解析/URL 与端口校验/未知字段/错误不泄露凭据 |
| `validation.test.ts` | 本机接入请求校验顺序与字段约束、路径/项目名/回环判定、中心响应校验 |
| `problem-logger.test.ts` | problem 结构与标题、中心 problem 清洗与透传/回退映射、`X-Request-Id` 解析、Logger JSON lines |
| `storage.test.ts` | 目录布局、blob 原子写/复用/损坏重写/hash 不匹配/源不可读、manifest 不可变、current/pending 原子写、各类 pending 恢复、`writeFileAtomic` 失败清理 |
| `ingest-positive.test.ts` | 创建（独立手写 canonical JSON 对照）、密级继承/默认 L2、L1 项目拒绝更高密级、更新与历史保留、幂等且与顺序/格式/请求 ID 无关、移除/重新出现恢复同一 `file_id`、中心错误透传（409/422/401/403/503）且 `current` 不变、畸形成功响应/快照 hash 不一致不切换、中心断开重试、错误 PAT 透传 |
| `ingest-negative.test.ts` | 非回环拒绝（含伪造 `X-Forwarded-For`/`Forwarded`/`X-Real-IP`）、回环忽略转发头、认证组合、本地校验全表（结构/版本/空列表/L3/L4/字段/路径/标签/重复 path/本地源缺失或不可读/hash 不匹配）、密级变更、校验优先级、`X-Request-Id` 回显/生成、无 CORS 与 404 方法处理 |
| `ingest-concurrency.test.ts` | 同项目处理中 409 立即返回、不同项目并行、中心确认前不切 `current`、失败后锁释放；进程内项目锁不产生 `storage/locks/` 布局 |
| `ingest-recovery.test.ts` | 中心确认后切 `current` 前“崩溃”重启恢复（不重复提交）、启动恢复（submitted/prepared/缺清单/损坏/`tmp` 清理）、并发读者观察原子切换始终一致 |
| `fetch.test.ts` | 成功流式返回完整字节与全部响应头/CORS/`Content-Disposition`、仅一次核销且不回传下载结果、中心拒绝映射（invalid/expired/used/503/凭据）、请求校验、blob 缺失/篡改失败且不返回数据、并发一次性核销、核销响应不匹配/畸形、Range 忽略与无 ZIP/多文件、CORS 预检/允许/不允许来源、更新后仅返回当前版本 |
| `heartbeat.test.ts` | 启动即报与字段/周期、失败日志与重试、期间接入/取数可用、中心宕机恢复 |
| `cli.test.ts` | 包内 CLI 暴露 ingest/download/setup/help/version（不暴露 retrieve/status/mcp）、文件/stdin/`--pat`/`FEEDSTOCK_PAT` 端到端、退出码 0/1/2、错误不泄露 PAT/凭据、`dist/server.js` 进程启动/服务/优雅退出/JSON 日志；`--direct` 不是有效选项并按未知选项拒绝 |
| `download.test.ts` | 运行时 `download` 命令（fake center/connector + 测试 CA 的真实 TLS）：详情校验/ticket/直连取数、SHA-256 与响应头校验、目标已存在/`--force`/目录/符号链接不写穿、相对 `--out` 与父目录创建、临时文件清理与旧目标保留、中心 problem 映射、连接器未运行/响应异常/截断/超限、PAT 缺失/为空/无效/自定义 `storage_dir` 仍读 `<data>/secrets/pat.txt`/PAT 符号链接与悬空/目录/不可读/内部空白、无 PAT/凭据/ticket 输出 |
| `mcp-contract.test.ts` | `spec/mcp/` 机器可读契约与连接器内嵌镜像一致性：三工具与固定顺序（无下载工具）、`server.json`（HTTP 回环端点、Host 白名单、无 TLS/CA、HTTPS `/mcp` 不提供）/`tools.json`/`errors.json` 与示例、协议版本与 `instructions`（含 `ca trust` 提示）、`serverInfo` 跟随连接器版本 |
| `mcp-http-port.test.ts` | 本地 MCP HTTP 端口：`mcp_listen_port` 默认 `listen_port + 1` 推导、自定义端口、仅绑定 loopback、端口被占用启动失败且不降级/HTTPS 监听器关闭、`mcp_listen_port == listen_port` 拒绝、停止时关闭两个监听器 |
| `mcp-auth-local.test.ts` | 本地 HTTP `/mcp` 限制、Host 白名单与 PAT 认证：仅 loopback 绑定、Host 白名单（大小写不敏感/端口精确/缺失/其他/顺序先于方法/Origin/认证）、带 `Origin` 拒绝、非 `POST` 405 + `Allow: POST`、`/mcp/` 与其他路径 404、连接器 HTTPS 端口 `/mcp` 404、MCP 端口不提供 `/v1/*`/`/health`；缺失/错误/空/PAT 文件缺失/含非法字符的 PAT（含 `initialize`/`tools/list`）、`WWW-Authenticate`、PAT 轮换即时生效、自定义 `storage_dir` 时仍读取 `<data>/secrets/pat.txt`、PAT 符号链接（可用/悬空/目录/不可读/内部空白）、端点不调用中心 `/auth/me` |
| `mcp-center.test.ts` | 中心请求 15 秒总超时（慢滴流响应按 deadline 中止并映射 `mcp.center_unreachable`）、`AbortSignal` 取消与预中止、MCP 客户端断开连接取消在途中心请求且端点保持可用、不泄露 PAT/查询值 |
| `mcp-protocol.test.ts` | MCP 协议：`initialize`/`notifications`/`ping`/`tools/list`/`tools/call`、协议版本协商与 `MCP-Protocol-Version`、`Accept`/`Content-Type`/`Content-Encoding`/1 MiB 限制、请求 ID、无 SSE/会话/CORS、未知方法/工具 `-32601`/`-32602`、工具错误 HTTP 200 + `isError:true`、无敏感日志 |
| `mcp-tools.test.ts` | 三工具调用中心与错误映射：search/get_project/request_access 参数归一与校验、输出投影与溯源字段、`request_id` 关联与中心 `request_id` 优先、中心 problem 透传/非法响应/不可达/重定向、`request_access` 先 `/auth/me` 再 `/grants/create`、未知字段与 `manage_grants` 拒绝、无下载工具 |
| `instance-status.test.ts` | `dist/instance.js` 的 `status --json`（8 字段）/`info --json`（含 `mcp_url`）固定字段、`online` 三态（true/false/unknown）、进程状态合并、安装校验与错误退出码、容器 `--data-dir`/`--display-data-dir` 宿主路径映射、无 PAT/凭据/私钥/证书泄漏 |
| `sensitive.test.ts` | 日志、problem、响应头不含 PAT/连接器凭据/ticket/请求体/文件内容/本地路径；请求 ID 注入无效；日志仅元数据 |
| `setup-*.test.ts` | 终端 setup：交互/非交互、登录/改密、PAT/连接器创建与复用、所有权、CA 指纹/系统信任、自动签发/已有证书、预检、PAT 文件与 ingest 优先级、脱敏；`setup-skills.test.ts` 断言 setup 不创建 `<install-dir>/skills` 并移除残留 |
| `setup-system-trust.test.ts` | setup 系统信任：已信任不提示/不执行命令、交互未信任默认是（回车安装）/回答 `n`、非交互默认尝试（`sudo -n`）、拒绝/无权限失败给出手工命令并继续完成配置、`--no-install-system-ca` 真正跳过（即使 CA 已受信任也不检查、输出“已跳过/未检查”）、`--install-system-ca` 显式、互斥参数、Windows CurrentUser/管理员 LocalMachine（fake 证书存储与 `certutil`/PowerShell）、`install.env`/摘要状态与不误报；`setup-helpers.test.ts` 覆盖发行版目标/锚文件/openssl 与锚文件回退/Windows 检查、安装与复检失败分支 |
| `package-runtime.test.ts` | 运行时版本固定、官方 SHASUMS256 解析、镜像解析与离线模式、下载 URL 拼装 |
| `package-entries.test.ts` | Linux wrapper 与 Windows launcher 的行为（setup/serve/ingest 分发、带空格参数、退出码、缺失运行时）；Windows 条目（实例控制入口、全局 CLI 模板、托盘、安装/卸载脚本）内容与编码（ASCII/UTF-8 BOM + CRLF） |
| `package-inspect.test.ts` | 包内容禁止项（`node_modules`、测试、源码、秘密、VCS/临时文件、`skills/`） |

## 全局 CLI、控制入口与安装器测试（`tests/connector/`）

| 脚本 | 重点覆盖 |
| --- | --- |
| `test-global-cli.sh` | `scripts/connector-cli.sh` 全局 dispatcher：无参数/`--help`/`-h`/`help`/`help <命令>`/`<命令> --help`/`--version` 的退出码与中文输出（含示例、`--home`、`--json`）、`--version --home` 与 `--version` 未知/多余参数退出 2、未知命令/参数退出 2；实例选择顺序 `--home` > `FEEDSTOCK_CONNECTOR_HOME` > 当前实例指针 > 默认安装目录；`--home`/环境变量不改写指针；指针权限（目录 0700、文件 0600）与非法指针（符号链接、相对路径、多行、空内容、NUL、非规范路径、非法安装）拒绝且给出下一步；`use` 校验/原子更新指针；参数转发（含空格、`--` 后 setup 参数、`ingest --request`、`download`、`mcp config`、`ca download`/`ca trust`）、退出码透传与 `--json` stdout 纯净；`download`/`mcp config`/`ca` 帮助、参数校验（未知参数/缺必填/非法 UUID/子命令/`--out` 缺值/位置参数）、`--json` 白名单与 `--home` 转发；`mcp config --client` 转发、`--client` 与 `--json` 互斥、`--client` 不被当作全局参数；`ca` 按子命令校验并透传 `--out`/`--force`/`--yes`/`--json`。也覆盖 `scripts/connector-cli-install.sh`：root/普通用户默认位置与 `--cli-dir`、目标不存在/本项目 marker 自动更新/未知同名文件冲突（伪 TTY 交互询问、非交互拒绝、`--force-cli`、符号链接不写穿）、PATH 提示（不修改 profile）、版本占位符替换、`GLOBAL_CLI_PATH` 写入与指针更新；并对 Windows `feedstock-connector-cli.cmd`/`.ps1` 做编码、marker、中文帮助、实例选择/校验/`use`/转发/退出码、download/mcp config/ca 静态断言 |
| `test-control-entry.sh` | `scripts/connector-control.sh` 实例控制入口（stub Docker/app/CLI）：`help` 与子命令帮助/退出码、standalone 与 container 的 `status`/`info` JSON（固定字段、`online` 三态、无秘密）、`start`/`stop`/`restart` 保留 `data/`、`logs`、`setup`/`ingest` 参数与 TTY 约束、容器 `ingest` 复制到 `.ingest-tmp`/改写请求/无宿主源文件挂载/清理与陈旧清理、`uninstall`（默认保留/`--purge-data`/交互询问是否清除数据默认否/非交互拒绝/指针指向其他/指针缺失保守保留/非 marker CLI/默认探测/外部 data 拒绝/符号链接/残留目录）、`setup`/`ingest` 的字面 `--` 与 `--help`、`mcp config`（离线/停止可用；`--client` stdout 仅顶层 `mcpServers`、`feedstock_mcp` 仅 `url`/`headers` 无 `type` 的可粘贴完整 JSON、`--home`/环境变量选实例、PAT 缺失/空/无效/未 setup 退出 2 且 stdout 空、`--client` 与 `--json` 互斥、非 loopback 提示只写 stderr；`--json` 字段 `mcpServers` 无 `type`/CA 指纹/端口优先级/PAT 缺失或空或无效、容器 `/data` 映射且不调用 Docker；人读无 `type` 示例与 `--client` 提示、敏感提示）、`download`（standalone 转发/相对目标/覆盖与目录前置检查/未运行与 PAT 缺失；容器 `.download-tmp/<任务>/payload` 任务目录、仅挂载 data、无目标目录挂载、宿主 SHA-256 校验与原子复制、失败/哈希不符/无 payload 清理、TERM 中断清理、陈旧 `.download-tmp` 清理、root 安装 chown、`--json` 宿主 path）、`ca download`/`ca trust`（默认/`--out` 嵌套目录/`--json` 字段与顺序/已存在与 `--force`/符号链接不写穿/拒绝覆盖实例 CA/未 setup/未知子命令/无连接器运行、本地 CA 优先、中心获取与 `X-Feedstock-CA-SHA256` 校验/缺失或不一致/私钥响应/中心失败、中心获取保存 `<data>/deployment-ca.crt` 稳定副本且失败/非 TTY 手工命令在退出后可用、已信任 `already_trusted`/非 TTY 未 `--yes` 退出 2/`--yes` `sudo -n` 安装/失败退出 1/`install.env` 状态、伪 TTY 默认回车安装/`n` 取消/EOF 取消、容器宿主侧执行且不调用 Docker）、容器 Docker fallback（含引号/反斜杠/控制字符 JSON 转义）与 `center_url` 脱敏、Windows `connector.cmd`/`connector.ps1` 静态契约（BOM/CRLF/命令映射/无 Service/无秘密/PID 归属核对/字面 `--` 透传/download、mcp config 与 ca 映射） |
| `test-container-install.sh` | `scripts/install-connector.sh` 容器安装器与 `scripts/package-connector-container.sh`：`--help`/相对 `--cli-dir`、首次安装布局/`install.env`/指针/全局 CLI、PATH 调用与 `status --json`/`info --json`/`--help`/`start`/`stop`/`restart`/`logs`/未知命令、升级保留 `data/` 与 `INSTALLED_AT`、残留 `skills/` 清理、`--reconfigure`、同目录形态切换拒绝、非交互冲突退出 3/`--force-cli`/`--cli-dir` 含空格、伪 TTY 交互冲突取消/确认、`ingest` 复制宿主普通文件到 `.ingest-tmp/<任务>/` 并改写请求/唯一文件名/去重/含空格与冒号路径/`/data` 兼容/stdin 请求/全局 CLI `--home` 转发、无宿主源文件挂载且无 `--direct`、缺失/不可读/目录/符号链接/尾随 `/`/`..`/控制字符/非法 JSON 拒绝、磁盘不足与复制失败/容器失败清理、`--mcp-port`/`MCP_PORT`/交互询问/两端口预检/升级保留/未 `--reconfigure` 变更 MCP 端口拒绝、旧实例占用默认端口时交互式升级不误报且首次安装冲突可重输、`mcp config` 离线（不调用 Docker）/`--client` 可粘贴 JSON（HTTP URL）/`--json` 字段 `mcpServers`/`info` 的 `mcp_url`/容器 `/data` 映射/`--home`/PAT 缺失、容器 `download`（`.download-tmp/<任务>/payload`、仅挂载 data、宿主校验与原子复制、覆盖/目录/失败/哈希不符/未运行/PAT 缺失清理、`--json` 宿主 path）、宿主系统信任（首装无本地 CA 记录 `missing`、`--no-trust-system-ca`/`CONNECTOR_INSTALL_TRUST_CA=0` 跳过、`--trust-system-ca` 安装与复检、已信任不调用 sudo、`sudo -n` 失败警告+手工命令继续、`-- --install-system-ca` 映射与剥离、互斥参数、`CA_TRUST_STATE`/`CA_TRUST_STORE`）、卸载默认保留数据/交互询问是否清除数据/`--purge-data`/非交互确认/其他实例指针与 CLI 保护、敏感模式扫描 |
| `test-standalone-install.sh` | `scripts/install-connector-standalone.sh` 独立包安装器：帮助/参数/受管 setup 参数/非空目录/形态切换/符号链接拒绝、首次安装布局/`install.env`/setup 参数（含 `--mcp-port`）/`MCP_PORT`/两端口预检/交互 MCP 端口/全局 CLI/指针/PATH 提示、`start`/`stop`/`restart` 与 pid/日志、旧服务占用默认 MCP 端口时交互式升级不误报且首次安装冲突可重输、`mcp config`（离线/停止可用、`--client` 可粘贴 JSON、`--json` 字段 `mcpServers`、CA 路径与指纹、PAT 缺失、`--client` 与 `--json` 互斥）、`download`（转发运行时、宿主目标/权限、相对/已存在/`--force`/目录、停止时提示 start）、升级保数据与残留目录清理、未 `--reconfigure` 变更端口或 MCP 端口拒绝、`--reconfigure` 换端口与 MCP 端口、升级保留 `MCP_PORT`、宿主系统信任（首装无本地 CA 记录 `missing`、`--no-trust-system-ca` 跳过、`--trust-system-ca` 安装/复检/记录、已信任不调用 sudo、`sudo -n` 失败警告+手工命令继续、`--reconfigure -- --install-system-ca` 映射与剥离、互斥参数）、卸载保留数据与 `--purge-data`、未知 CLI 冲突非交互拒绝/`--force-cli`/`--cli-dir` 含空格/默认 `~/.local/bin`、交互确认与冲突取消（伪 TTY）、setup/启动失败与恢复、打包产物顶层文件/BUILD-INFO 哈希/Windows 包不含 Linux 条目 |
| `test-windows-files.sh` | Windows 包模板/安装器/卸载器静态测试：`.cmd`（ASCII + CRLF）与含中文 `.ps1`（UTF-8 BOM + CRLF）编码、全局 CLI 与控制入口的 marker/占位符/命令转发；`download`/`mcp config`/`ca` 的帮助、参数校验、`--json` 白名单、控制入口调用 `dist/cli.js download` 与离线 `mcp config --client`/`--json` 输出（顶层 `mcpServers`、仅 `url`（HTTP 回环）/`headers`、无 `type`/无 `mcp_servers`、无 listen_host 提示）；`ca download`/`ca trust`（`CurrentUser\Root`/`LocalMachine\Root`、`certutil -user`/管理员本机、交互确认默认是、EOF/读取失败取消、中心获取保存稳定 `deployment-ca.crt`、复检、更新 `install.env` 的 `CA_TRUST_STATE`/`CA_TRUST_STORE`、`--json` 字段、退出码）；安装器 `-CliDir`/`-ListenPort`/`-McpPort`/`-ForceCli`/`-TrustSystemCa`/`-NoTrustSystemCa`、两端口显式传递/setup 后回读校准/占用预检/交互重输、`MCP_PORT`/`CONNECTOR_INSTALL_TRUST_CA`/`--no-install-system-ca`/setup 传参、`CA_TRUST_STATE`/`CA_TRUST_STORE` 统一字段与真正跳过语义、C0 控制字符禁令与帮助示例、PATH 选择与回退、HKCU `Path` 保留类型、冲突处理、指针安全/ACL、`install.env` 字段（含 `CA_TRUST_*`）、无 SKILL、卸载注册项/快捷方式；安装器升级未传 `-CliDir` 时沿用旧 marker CLI 位置；卸载器 `-Yes`/`-PurgeData`/交互确认并询问是否清除数据（默认否）、默认保留数据、仅指针 `self` 时清 CLI/指针/PATH（缺失/无效/其他保留并提示）、归属核对、残留 skills 清理；三个 PowerShell 脚本停进程前按 pid 命令行核对归属（CIM 不可用保守不杀）；打包配置与无秘密 |
| `test-ca-trust.sh` | `scripts/connector-ca-trust.sh` 系统信任辅助库：Debian/Ubuntu、RHEL/Fedora、SUSE、Arch、Alpine 的 bundle/锚目录/更新命令识别；`openssl verify` 已信任/未信任、openssl 或 bundle 不可用时锚文件回退、未知发行版、CA 缺失/无效；root、`sudo -n`、交互 `sudo`、无权限失败、更新失败、安装后复检失败；`ca_trust_apply_host` 已信任不提示、非交互尝试、交互默认回车安装/回答 `n`/EOF 取消、显式 yes、`--no-trust-system-ca` 真正跳过（即使已受信任也不检查）、缺 CA/无效 CA；`install.env` 状态记录与 `action→state` 映射（fake root/PATH，不修改宿主信任） |
| `test-center-ca-trust.sh` | 中心安装器信任分支（提取 `install-center.sh` 信任函数 + fake root/PATH）：`--trust-system-ca` 非 root `sudo -n` 安装成功/失败/无权限、root 直装、交互默认回车安装/回答 `n`/EOF 取消、`--no-trust-system-ca` 真正跳过（不调用 openssl/sudo、不误报已信任）、CA 缺失、`CA_TRUST_STATE`/`CA_TRUST_STORE` 映射与旧字段不再写入；不触碰宿主信任 |
| `test-skill-package.sh` | `scripts/package-skills.sh` 与 SKILL 独立包：只生成 `feedstock-data-governance-<release-version>.zip`（`--format tar.gz` 时对应归档）、清理残留旧产物、包内 10 文件清单、无检索技能/无连接器程序/配置/安装路径/凭据、CLI-only 内容与停止/未 setup 停止提示、三处必需词收敛校验（`package-skills.sh`/`run-tests.py`/本测试）、frontmatter/行数/schema 一致性、包内校验脚本与固定用例、`--format tar.gz` |

- `scripts/e2e-installers.sh` 在启动临时中心栈前运行其内列出的 8 个连接器测试脚本（`test-ca-trust.sh`、`test-center-ca-trust.sh`、`test-control-entry.sh`、`test-global-cli.sh`、`test-container-install.sh`、`test-standalone-install.sh`、`test-windows-files.sh`、`test-skill-package.sh`），失败即退出 1 且不启动临时栈；真实安装/升级/卸载、全局 CLI、本地 HTTP `/mcp`、`mcp config`、`download`、`ca download`/`ca trust` 与容器 `.ingest-tmp`/`.download-tmp` 链路由 `e2e-installers.sh`/`e2e-offline-packages.sh` 继续验证（见 [tests/deploy/README.md](../deploy/README.md)）。
- 这些测试都在仓库 `tmp/` 下创建隔离的安装目录、`HOME`/`XDG_CONFIG_HOME`/`PATH` 与 stub，不触碰真实 `~/.local/bin`、`~/.config/feedstock-connector`、`/usr/local/bin`、开发栈或人工验收环境。
- 用例数量随实现演进；以各脚本输出为准。运行单测与安装器测试时不要与 `scripts/e2e-installers.sh`、`scripts/e2e-offline-packages.sh` 的临时栈并行占用同一端口。

## 手动验证与打包

```sh
cd src/connector
npm run package
# 产物：dist-package/feedstock-connector-<release-version>-linux-x64.tar.gz 与 feedstock-connector-<release-version>-windows-x64.zip
# 解压后可直接验证包内应用入口：
dist-package/verify-linux/feedstock-connector-<release-version>-linux-x64/bin/feedstock-connector --version
```

- 打包验证（`scripts/verify-package.ts`）自行生成临时证书、启动 fake HTTPS 中心：Linux 包完成 `--help`/`--version`/`setup --help`、顶层安装器/控制入口/全局 CLI 模板检查、独立包安装器全生命周期（布局、`install.env`、全局 CLI、指针、`status`/`info`、启停、升级保留数据、卸载）、非交互 `setup`、`serve`/心跳/`ingest`、ticket 核销取数、停止与日志脱敏，并断言包内无 `skills/`；Windows 包检查归档结构、运行时/文件哈希、官方校验和链、脚本内容与编码，并用宿主 Node 交叉验证 launcher 转发；Windows 原生执行标记跳过。`download`、`mcp config` 与本地 `/mcp` 不在此脚本中单独调用，分别由 `download.test.ts`、`tests/connector/test-*.sh` 与部署实栈覆盖。
- 仓库根 `bash scripts/package-connector.sh` 另产出 `tmp/connector-package/` 摘要，支持 `--platform <all|linux|windows>`、`--rebuild` 与 `--smoke`；默认在目标平台包与当前状态一致时复用并跳过构建；`scripts/package-connector-container.sh` 产出容器离线包；`scripts/e2e-installers.sh`、`scripts/e2e-offline-packages.sh` 在独立项目/端口执行真实安装/升级/卸载与 `ingest`，详见 [tests/deploy/README.md](../deploy/README.md)。
- Windows 实机验收（含 `ca download`/`ca trust` 与 CurrentUser/LocalMachine 根）、真实多机/NAT、Linux 真实 root/免密 sudo 的系统信任成功路径等人工项见 [docs/windows-connector-acceptance.md](../../docs/windows-connector-acceptance.md)；本目录的 Linux 静态/沙箱测试不替代实机验收。
