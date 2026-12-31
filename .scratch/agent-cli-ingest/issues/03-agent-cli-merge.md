Status: ready-for-agent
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
