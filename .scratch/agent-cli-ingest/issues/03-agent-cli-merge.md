Status: done
Type: task
Area: agent-access
Blocked by: 01
Write scope: `src/cmd/feedstock-connector-agent/**`、`src/cmd/feedstock-connector-{ingest,download}/**`（删除）、`src/internal/agentcli/**`、`src/internal/connector/instance/**`、`src/internal/connector/setup/**`（仅提示/命令引用）、`src/internal/connector/mcp/**`（仅 `mcp config` 相关引用与测试如跨包）、`src/internal/agentguide/**`（只读引用）

# 03 合并 agent CLI、工作根与 Go 预检

先读 spec §2.1–§2.2、§3.1–§3.2 与 issue 01。本 issue 交付 `feedstock-connector-agent`、删除旧 agent 入口/直跑模式、实现 work-root、Go 预检与 agent 自身凭据脱敏。打包/安装器（05）与文档（04/06）随后。

## 1. 新命令面

- 新增 `src/cmd/feedstock-connector-agent/main.go`，调用 `agentcli` 的新统一入口（如 `Run(args, stdin, stdout, stderr)`），支持：
  - `guide [--work-root <dir>]`：输出 `agentguide.Text()`；不要求工作根；退出 0。
  - `validate --request <file|-> [--work-root <dir>]`：离线预检；0 通过，1 校验失败，2 用法/读取/JSON 错误；不要求工作根。
  - `ingest --work-root <dir> --request <file|->`：必须工作根；自动预检，失败不提交；成功 stdout 输出既有 ingest result JSON。
  - `download --work-root <dir> --project-id <uuid> --file-id <uuid> --out <file> [--force] [--json]`：必须工作根；无预检；沿用现有行为。
  - `--help` / `-h`、`--version`；未知命令/参数退出 2。
- `--work-root` 解析：`--work-root <dir>` 与 `--work-root=<dir>`；路径必须是非空目录（按实现处理绝对/相对；建议转换绝对并拒绝 NUL/控制字符/非目录），必须能读取 `<root>/connector.json`；读取 `<root>/secrets/pat.txt`。不读取 `install.env`、不读指针、不读 `FEEDSTOCK_CONNECTOR_HOME`、不使用默认安装目录。
- 删除的 flag：`--config`、`--pat`、`--pat-file`、`--home` 及 `FEEDSTOCK_PAT`/`FEEDSTOCK_PAT_FILE`；不提供 skip-preflight。
- 版本：`agentcli.Version` 由构建脚本 `-X` 注入；`--version` 输出 `feedstock-connector-agent <version>`；主 CLI 保持 `feedstock-connector <version>`。构建脚本在 05 更新。

## 2. 工作根加载与容器映射

- 新/改 `src/internal/agentcli`：
  - 删除 `direct.go`、`instance.go` 的指针/install.env 解析（如不再需要）及对应测试；保留配置校验/HTTPS/URL/required 字段逻辑，但改为 work-root 加载。
  - 读取 `<work-root>/connector.json`；PAT 从 `<work-root>/secrets/pat.txt` 读取；CA 从配置的 `ca_cert_file` 读取（相对路径按配置目录解析）。
  - 容器识别：配置中 `ca_cert_file`/`tls_cert_file`/`tls_key_file`/`storage_dir` 任意为 `/data` 或 `/data/...` → 容器形态；把这些路径映射到 `<work-root>/...`（复用/改造 `mapContainerDataPath`）。独立包/Windows/演示 raw serve 的宿主路径保持不变，不触发映射/复制。
  - `ingest` 容器形态：保留 `.ingest-tmp` 语义：只有宿主普通可读源文件被复制到 `<work-root>/.ingest-tmp/task.*`（0700/文件 0600），请求中 `local_disk_path` 改写为 `/data/.ingest-tmp/<task>/<name>`；`/data/...` 保持；独立包/Windows 不复制、不改写；清理任务目录；原请求文件不变。
  - `.ingest-tmp` 归属：不读取 `install.env`。非 root 由宿主用户/容器用户一致保证；root 时按工作根目录的 owner UID/GID 调整复制文件/任务目录归属（移植/改造 `containerTaskOwnership` 为基于工作根 stat 的逻辑），并保留相应测试/说明。不要读取/打印 `install.env`。
  - 保留请求大小/响应大小/超时、HTTPS-only、无代理/重定向、ticket/UUID/hash 校验、下载目标保护/原子写/0600/1GiB、`--out` 校验、`--json` 输出等现有行为。
  - `download` 使用同一 work-root 加载；不依赖 `--home`/指针；输出不含自身凭据（现有 ticket/哈希字段保留）。
- 错误与脱敏（重点）：
  - agent 可见的 help/guide/validate/ingest/download 错误不得出现自身 PAT/连接器凭据/CA/私钥、`connector.json`/`secrets` 路径或 `--pat`/`--config`/`--home`/`install.env`/`ca trust` 等；配置/PAT/CA/实例加载失败统一投影为通用“当前实例不可用/需运维处理”类错误（可附 `request_id`/错误类别，但不泄露路径/凭据）。
  - 中心/连接器返回的 `auth.*`、`connector.credential_invalid` 等自身认证类错误也需投影为通用实例不可用，不打印旧 `nextStepForProblem` 中 PAT/凭据/CA 文案；`access.denied`/`auth.forbidden` 等权限类可保留业务化提示（不含自身凭据）。业务校验错误（`validation.failed`、`ingest.*`、业务凭据/敏感信息）保留并给出可操作信息，不得显示匹配内容。
  - `guide`/`--help` 不出现自身凭据；业务凭据治理规则（指南/检查）保留。
  - 实现集中式映射/测试，防止各 loader/transport 路径遗漏。主 CLI 的 `mcp config`/`ca` 运维输出不属于此脱敏范围。

## 3. Go 预检（替代 Python 检查）

- 新增 Go 校验实现（`agentcli/validate.go` 或独立包），按 `.agents/skills/feedstock-data-governance/scripts/check_ingest_request.py` 的规则移植（删除前读取；见 spec §2.2）：
  - 顶层未知字段/类型/`schema_version`、project 字段/长度/名称、tags 数量/长度、files 非空、未知字段、path POSIX/重复/长度、local_disk_path、summary、content_hash 格式、classification L1/L2/未知字段、缺失 classification 提示、hash 与本地文件一致性、请求文本业务凭据/敏感模式（`fspat_`/`fsc_`/PEM/云密钥/GitHub token 等）。
  - 保持检查顺序与错误定位；提示信息不得显示匹配内容；不扫描源文件全文；不调用中心。
  - 空 tags/缺 classification 等非阻断提示的处理按现有 checker（notes vs errors）并在 CLI 输出中区分，不误阻断。
- `validate` 输出可读错误/提示（可加 `--json` 非必需）；退出码 0/1/2；错误不含自身凭据。
- `ingest` 在读取/解析请求后、提交/容器复制前运行同一预检；有错误直接退出（不触达连接器、不复制 `.ingest-tmp`）；成功才继续。`--request -` 同样预检（先读全量请求，限制大小）。
- 旧 Python 检查脚本/测试在 04 删除；本 issue 的 Go 测试须覆盖等价案例。可在 issue 中保留一组 fixture 供 04/06 迁移。

## 4. 删除旧入口与主 CLI 委托

- 删除 `src/cmd/feedstock-connector-ingest/`、`src/cmd/feedstock-connector-download/`。
- 主 CLI `src/internal/connector/instance`：
  - known commands/help/json allowlist 删除 `ingest`/`download`；`prepareCommand`/`executeCommand`/`delegateAgent`/`findAgentTool`/`agentKindLabel` 与相关参数解析删除；`Options.Download`/`Ingest`/`AgentToolDir`（如不再使用）与测试 stub 清理。
  - 保留 `validateOutputFilePath`（`ca download` 在用）；保留 `mcp config`、`ca`、实例控制/health。
  - `uninstall` 只移除主 CLI 与 `feedstock-connector-agent`；**并清理**旧 `feedstock-connector-download`/`feedstock-connector-ingest` 残留（升级/卸载场景；不提供执行别名）。保留旧 `skills`/`.download-tmp` 清理逻辑（或按当前测试更新）。
  - 更新 `help.go`、`configutil.go`（`download_command`/instructions）、`mcpconfig.go`：下载命令改 `feedstock-connector-agent --work-root <data> download --project-id <uuid> --file-id <uuid> --out <path>`；`mcp config` 说明更新 guide/root 工具、agent CLI 与下载命令；`mcp config` 仍可输出 PAT/CA 诊断字段（运维面）。
  - `setup` 的下一步/帮助文本删除直跑 `--config`/旧二进制示例，改为 agent CLI/guide 入口（无需给 agent 自身凭据）。
  - 更新 `setup` 相关测试/`cli_test.go`/`uninstall_test.go`/`testutil_test.go`；删除旧 `DelegationDownloadIngest`/直跑测试，改为验证主 CLI 不再识别 ingest/download、agent CLI 已安装/卸载清理。
- 更新 MCP 工具描述/`initialize` 中引用旧命令的地方由 01/02 完成；本 issue 可同步 `mcp config` 的引用（跨包测试如涉及请与 02 协调）。

## 5. 测试

- 重写/新增 `src/internal/agentcli/*_test.go`：
  - 命令分发/help/version/未知参数；`--work-root` 必填/可选；旧 flag 被拒绝；无默认实例/指针依赖（隔离 HOME/XDG）。
  - work-root 加载：缺失/不可读配置、缺 PAT/CA、配置字段校验；容器 `/data` 映射/独立包直读；`connector.json` 相对 CA；PAT 文件格式/权限；不读取 install.env。
  - 预检：合法/非法请求、hash 不一致、缺文件、业务凭据模式、字段/路径/标签/密级/未知字段/空 files、提示/错误/退出码；`ingest` 阻断且不触达连接器；`validate` 离线（不访问中心/连接器）。
  - 容器 `.ingest-tmp`：路径分类/改写/复制/清理/失败处理/ownership（root 情形可用 fake 工作根 owner 或单测）；独立包不复制。
  - download：成功/目标存在/force/哈希/中断/输出，work-root 模式；不依赖旧 direct mode。
  - 脱敏：help/guide/errors 不出现自身 PAT/CA/配置/secrets/旧 flag；业务校验错误保留；auth/credential 错误投影为通用；request_id 行为符合现有约定。
  - `--request -` stdin；请求大小限制；`--force`/`--json` 等现有下载 flag。
- 更新 `instance`/`setup` 测试：主 CLI 无 ingest/download；agent 安装/卸载清理；`mcp config` 新 download_command/instructions；setup 下一步文本；`validateOutputFilePath` 仍用于 ca。
- 更新/新增 `cmd/feedstock-connector-agent` 入口测试（如需要）。
- 验证命令见 spec §6.1；重点：
  ```bash
  bash scripts/run.sh go test ./src/internal/agentcli/... ./src/internal/connector/instance/... ./src/internal/connector/setup/... -count=1
  bash scripts/run.sh go test ./src/cmd/feedstock-connector-agent/... -count=1
  ```

## 不做的内容

- 不改打包/安装器/Windows 模板/文件计数（05）；不改 MCP 工具实现（02）；不删 SKILL/文档（04/06）；不改 e2e/deploy Python（06）。
- 不保留旧 `--config/--pat/--home` 直跑/实例模式或旧 agent 二进制别名；旧二进制删除后，旧测试/脚本在 05/06 迁移。

## 验收

- `feedstock-connector-agent` 命令面/工作根/容器映射/预检/下载/脱敏全部符合 spec §2、§3；`feedstock-connector` 无 ingest/download 且保留运维面；旧入口/直跑代码/参数删除。
- `ingest` 自动预检阻断、不触达连接器；容器 `.ingest-tmp`/独立包直读回归通过；自身凭据不出现在 help/guide/errors/工具结果；业务凭据检查保留。
- Go agent/instance/setup 测试通过；主 CLI `mcp config`/setup 文案更新；uninstall 清理旧工具/旧残留。
- 在 Comments 记录命令/测试结果、错误投影规则、旧入口清理清单、给 05/06 的迁移要点（直跑依赖、包 smoke、e2e）。

## Comments

（实施后追加：命令面、脱敏规则、测试结果、给下游的迁移要点。）

- 实施结果：新增唯一 agent CLI 二进制 `feedstock-connector-agent`（`src/cmd/feedstock-connector-agent/main.go` → `agentcli.Run(args, stdin, stdout, stderr)`），命令面为 `guide` / `validate` / `ingest` / `download` + `--help|-h` / `--version` / `help [命令]`；删除 `feedstock-connector-ingest`、`feedstock-connector-download` 两个 cmd 入口及主 CLI 的 `ingest`/`download` 子命令、委托与 agent 工具发现；`src/internal/agentcli` 不再有 `--config`/`--pat`/`--pat-file`/`--home`、直跑/实例模式、指针/`install.env`/`FEEDSTOCK_CONNECTOR_HOME`/默认安装目录逻辑。
- 命令面与退出码：
  - `guide [--work-root <dir>]`：原样输出 `agentguide.Text()`（与 MCP `feedstock_get_ingest_guide` 同源），退出 0；`--work-root` 可选且不读取实例（仅做非空/控制字符语法校验）。
  - `validate --request <file|-> [--work-root <dir>]`：只读离线预检；0 通过 / 1 校验失败 / 2 用法、读取、UTF-8/JSON 错误或提供的 `--work-root` 不可用。
  - `ingest --work-root <dir> --request <file|->`：`--work-root` 必填；先解析工作根，再运行与 validate 相同的预检；预检/请求错误退出 1 且不创建 `.ingest-tmp`、不调用连接器；成功 stdout 输出既有 ingest result JSON。
  - `download --work-root <dir> --project-id <uuid> --file-id <uuid> --out <path> [--force] [--json]`：`--work-root` 必填；无预检；沿用目标保护/原子写/0600/1GiB/SHA-256/ticket 校验与 `--json` 输出。
  - `--work-root` 支持 `<dir>` 与 `=<dir>`，可置于命令前或命令后（如 `feedstock-connector-agent --work-root <data> ingest ...`）；重复/空/含 NUL 或控制字符退出 2；`--help`/`-h`、`--version`（`feedstock-connector-agent <version>`）；未知命令/参数/位置参数/旧 flag 均退出 2，错误不回显被拒参数（旧 flag 名不会出现在输出中）；无运维命令、无 skip-preflight、无环境变量凭据覆盖。
- 工作根加载与容器映射：
  - 工作根 = 含 `connector.json` 与 `secrets/pat.txt` 的宿主数据目录；仅由 `--work-root` 选择，不读 `install.env`、当前实例指针、`FEEDSTOCK_CONNECTOR_HOME`、默认安装目录或 `FEEDSTOCK_PAT*`；测试用隔离 HOME/XDG + 诱饵 `install.env`/指针/默认目录/env 验证。
  - 配置校验保留必需字段、listen_port、center_url/local_api_url 必须 https（无 userinfo/主机名）等；相对 `ca_cert_file` 按工作根解析；`local_api_url` 缺省为 `https://127.0.0.1:<listen_port>`；PAT 从 `<root>/secrets/pat.txt` 读取（格式/大小/空白/控制字符校验）；CA 从配置路径读取。
  - 容器形态**仅**由配置中 `ca_cert_file`/`tls_cert_file`/`tls_key_file`/`storage_dir` 任一为 `/data` 或 `/data/...` 判定；四者中的 `/data` 路径映射到 `<work-root>/...`（越界拒绝），宿主绝对/相对路径保持不变。独立包/Windows/演示 raw serve 不触发映射或复制。
  - 容器 `ingest`：保留 `.ingest-tmp` 语义——仅把宿主普通可读源文件复制到 `<work-root>/.ingest-tmp/task.*/`（目录 0700、文件 0600、`.owner-pid`），请求中这些路径改写为 `/data/.ingest-tmp/<task>/<name>`；`/data/...` 保持；原请求文件不变；完成后（含连接器报错路径）清理任务目录。
  - `.ingest-tmp` 归属：不读 `install.env`。非 root 依赖宿主用户与容器用户一致、不 chown；root 时按工作根目录 owner UID/GID chown `.ingest-tmp`、任务目录、`.owner-pid` 与复制文件（`ownership_unix.go`/`ownership_windows.go`；单测用 fake euid/chown 记录验证）。Windows 无 chown。
- Go 预检（替代 Python checker，规则等价迁移）：
  - 在 JSON 解析前扫描请求原文（`fspat_…`、`fsc_…`、PEM 私钥、`AKIA`/`ASIA`、`gh[pousr]_…`；错误仅提示类别、不显示匹配内容；标签措辞改为“数据源令牌形态”等，避免 agent 面出现自身凭据词）。
  - 顶层/project/files 未知字段（排序）、`schema_version:"1"`、project 名称/摘要/标签（≤10；空 tags 提示不阻断）、files 非空、POSIX 相对路径/重复/长度、local_disk_path、summary、content_hash 小写 64 位、classification 仅 L1/L2（缺失提示不阻断）、hash 与本地源文件 SHA-256 一致性；notes（`[INFO]`）与 errors（`[FAIL]`）分离；不扫源文件全文、不调用中心/连接器。
  - 路径解析与容器视图：相对路径按 cwd；宿主绝对路径原样；`/data`、`/data/...` 仅在已知容器工作根时映射到 `<work-root>/...` 后核对 hash。`ingest` 必须先解析工作根（因此无效工作根优先返回通用实例不可用/退出 2；工作根有效而请求无效则退出 1、不复制、不触达连接器）；`validate` 提供 `--work-root` 时仅读配置（不读 PAT/CA、不联网）以识别容器形态并映射，未提供时对 `/data` 路径**不猜测、不误报缺失**：给 `[INFO]` 非阻断提示、`[OK]` 中明确“N 个容器视图路径未离线核对（接入时会核对）”，仍退出 0；独立包工作根不对 `/data` 映射（按宿主路径，缺失即报错）。`/data` 路径 hash 在工作根可用时必核对，不一致退出 1。
  - 所有错误消息不回显原始请求内容（未知字段/路径/重复值经 `safeDisplay` 与最终 redactor 处理），匹配到的敏感内容不会出现在 stdout/stderr。
- 自身凭据脱敏（集中投影）：
  - `redactor`：加载工作根后登记自身 PAT、连接器凭据、CA PEM 内容与工作根/`connector.json`/`secrets` 路径；始终登记 `connector.json`、`install.env`、`secrets/pat.txt`、`FEEDSTOCK_PAT*`、`--pat`/`--pat-file`/`--config`/`--home`、`ca trust`、`ca_cert_file`、`tls.key` 等禁用词与业务凭据形态；`printFailure`、`[INFO]`/`[FAIL]`、下载目标错误等所有 agent 可见输出统一经过它（不以 help-only 过滤代替）。
  - 实例/配置/PAT/CA/工作根加载失败统一投影为“当前实例不可用，请交由运维处理。”退出 2（不出现路径/凭据/配置名）。
  - 中心/连接器 problem 响应：`auth.*`（除 `auth.forbidden`）、`connector.credential_invalid`/`connector.credential*`/`connector.unauthorized`/`connector.auth_failed`/`connector.token_invalid` 投影为通用实例不可用（保留原 code 作为错误类别 + `request_id`，不输出 detail）；`access.denied`、`auth.forbidden`、`resource.not_found`、`validation.failed`、`ingest.*`、`connector.offline`、`ticket.*` 等业务错误保留可操作提示；非 problem 响应体/传输错误不原样回显；所有 detail 再经 redactor 清洗；`request_id` 行为保留（下载与 ingest 均透传/校验响应头，非法 id 不回显）。
  - 帮助/指南/校验/成功输出经测试断言不含自身凭据、CA/私钥、配置/secrets 路径、旧 flag、旧二进制名、`FEEDSTOCK_PAT*`、`ca trust`，也不含独立 `PAT`/`CA` 字样；业务凭据治理提示保留但无匹配内容。
- 主 CLI / setup / uninstall 同步：
  - `instance`：`ingest`/`download` 从 known commands、`--json` allowlist、help、prepare/execute 中移除；删除 `validateDownloadArgs`、`delegateAgent`、`findAgentTool`、`agentKindLabel`、`isExecutableFile`、`Options.Download/Ingest/AgentToolDir`、`AgentFunc`；保留 `validateOutputFilePath`（`ca download` 仍用）、`mcp config`、`ca`、实例控制/health/serve/setup。`help ingest`/`help download`/直接调用均退出 2“未知命令”。
  - `help.go`：总帮助/示例/说明与各命令 `--json` 文案移除 ingest/download，新增 agent CLI 指引；总帮助示例给出 `feedstock-connector-agent --work-root <data> ingest|download ...`。
  - `configutil.go`：`download_command = "feedstock-connector-agent --work-root <data> download --project-id <uuid> --file-id <uuid> --out <path>"`；instructions 更新为 MCP guide/root 工具 + agent CLI（guide/validate/ingest/download）+ 新下载命令；`mcp config` 仍输出 PAT/CA 诊断字段。
  - `setup`：摘要 PAT 行改为“由 agent CLI 从工作根读取，无需传入命令行”；“下一步”删除旧 `--config ... --pat-file` 直跑示例，改为 `feedstock-connector-agent --work-root "<数据目录>" guide/validate/ingest/download`；`setupUsage` 同步；`instance` setup 简明帮助 `--json` 文案同步。
  - `uninstall`：CLI 目录移除 `feedstock-connector-agent`，并按“本项目生成”识别清理旧 `feedstock-connector-download`/`feedstock-connector-ingest` 残留（主 CLI 缺失时也会清理；不提供执行别名，非本项目文件保留）；保留/继续清理 `<install>/skills`、`<data>/.download-tmp`，并在数据目录位于安装目录内时一并清理 `.ingest-tmp`；实现拆为 `removeAgentTools`/`removeEmptyCLIDir`。
- 删除/新增文件：
  - 删除：`src/cmd/feedstock-connector-ingest/`、`src/cmd/feedstock-connector-download/`、`src/internal/agentcli/{config,direct,env,instance,pointer_perm_unix,pointer_perm_windows,direct_test,agentcli_test}.go`、`instance/testutil_test.go` 中 old agent stub（`writeAgentStub`）。
  - 新增：`src/cmd/feedstock-connector-agent/main.go`、`src/internal/agentcli/{agentcli,redact,secrets,workroot,validate,ownership_unix,ownership_windows}.go` 及测试 `{commands,workroot,validate,ingest,download,container,desensitize,ownership_unix,testhelpers}_test.go`、`src/internal/connector/setup/agent_text_test.go`。
  - 修改：`src/internal/agentcli/{download,ingest,http,errors}.go`、`src/internal/connector/instance/{api,cli,cli_test,configutil,help,setup,testutil_test,uninstall,uninstall_test}.go`、`src/internal/connector/setup/{args,setup}.go`。
- 验证命令与结果（本分支）：
  - `bash scripts/run.sh go test ./src/internal/agentcli/... ./src/internal/connector/instance/... ./src/internal/connector/setup/... ./src/cmd/feedstock-connector/... ./src/cmd/feedstock-connector-agent/... -count=1`：通过（agentcli/instance/setup ok；两个 cmd 无测试文件）。
  - `bash scripts/run.sh go test ./src/internal/agentguide/... -count=1`：通过。
  - `bash scripts/run.sh go vet` 上述包（linux 与 GOOS=windows）：通过；`gofmt -l` 变更 Go 文件：无输出；`GOOS=windows GOARCH=amd64 go build` 上述包：通过；`go build ./...`：通过。
  - 手工烟测：`agent --help`/`guide`/`--version` 输出检查无禁用自身信息；主 CLI `--help` 无 ingest/download 命令、`feedstock-connector ingest` 退出 2“未知命令”、`mcp --help` 指向新 agent CLI。
  - 预期/延后：`../connector/mcp` 旧测试已由 02 更新（合并集成 tip 后复跑通过）；`scripts/contract-check.sh`、打包/安装器/e2e/docs/静态门禁由 05/06 更新，本 issue 未运行（`build-connector-binaries.sh` 等仍引用旧二进制名，05 负责）；未改 `src/internal/connector/mcp/**`、`.agents/skills/**`、`docs/**`、`scripts/**`、`tests/**`、`spec/**`。
- 给 05 的迁移要点：
  - 构建/打包只认 `feedstock-connector` 与 `feedstock-connector-agent`；agent 版本注入仍为 `-X github.com/original-coding/feedstock/src/internal/agentcli.Version=<version>`；删除对 `feedstock-connector-ingest`/`feedstock-connector-download` cmd 目录的引用。
  - 安装器应把 `feedstock-connector-agent` 安装到与主 CLI 同目录；升级/卸载清理旧 `feedstock-connector-download`/`-ingest` 与旧 `skills`/`.download-tmp` 残留（`instance/uninstall.go` 已处理安装目录内 CLI 目录与数据目录内的旧工具/临时目录，安装器脚本仍按自己逻辑清理）。
  - package smoke / `--smoke` 与任何直接调用旧二进制的脚本改用 `--work-root` 夹具（`<data>/connector.json` + `secrets/pat.txt`），不能再用 `--config/--pat-file/FEEDSTOCK_PAT*`。
- 给 06 的迁移要点：
  - e2e/backend/demo/deploy 的 agent 调用全部改 `feedstock-connector-agent --work-root <data> ...`；容器场景的 `run_offline_package_verification.py` 等夹具注意：混合请求（`/data/...` + 宿主路径）现在会由 `ingest` 先解析容器工作根、在预检中把 `/data/...` 映射到 `<work-root>/...` 核对 hash，再只复制宿主路径到 `.ingest-tmp`；`/data` 路径保持不变。若夹具用 `/data/...` 且只跑 `validate`，必须传与 `ingest` 相同的 `--work-root`（否则只给非阻断提示、不核对 hash）。
  - 旧 `--config`/`--pat`/`--pat-file`/`--home`/`FEEDSTOCK_PAT*` 直跑模式、旧二进制、`feedstock-connector ingest|download`、旧 MCP instructions/命令引用均需清理；`mcp config` 的 `download_command`/`instructions` 已是新 agent CLI 文本。
  - 文档需同步：agent CLI 仅 `guide/validate/ingest/download` + `--work-root`；主 CLI 无 ingest/download；uninstall 清理旧残留；`validate` 的 `/data` 预检规则与 `--work-root` 可选语义；`docs/data-governance.md` 的旧 Python checker/SKILL/旧工具引用由 04/06 处理。
