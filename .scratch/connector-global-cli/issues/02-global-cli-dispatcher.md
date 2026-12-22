Status: done
Type: task
Area: deployment
Blocked by: none
Write scope: `scripts/connector-cli.sh`、`scripts/connector-cli-install.sh`、`src/connector/windows/feedstock-connector-cli.cmd`、`src/connector/windows/feedstock-connector-cli.ps1`、`tests/connector/test-global-cli.sh`、`tests/connector/README.md`

# 02 全局 CLI dispatcher

## 背景

规划 `.scratch/connector-global-cli/spec.md` 要求连接器安装后提供 PATH 中的全局 CLI `feedstock-connector`。它只做实例选择与命令分发：解析 `--home` / 环境变量 / 当前实例指针 / 默认安装目录，校验目标安装合法，然后调用 `<install-dir>/connector.sh`（Windows 为 `<InstallDir>\connector.cmd`）。SKILL 只调用这个全局 CLI，不接触安装目录、配置或秘密。

先读 `.scratch/connector-global-cli/spec.md` 第 3.1、3.2、3.6、3.7、6（T02）节。与 01 的协调约定见下；01 交付的实例控制入口接受公共命令。

## 交付

### 1. Linux 全局 CLI：`scripts/connector-cli.sh`

交付独立脚本模板（安装器复制到 `/usr/local/bin/feedstock-connector`、`$HOME/.local/bin/feedstock-connector` 或 `--cli-dir` 目录，0755）。模板首部包含所有权 marker：

```text
#!/usr/bin/env bash
# feedstock-connector-managed: v1
```

要求：

- 无参数显示总帮助并退出 0；`--help`、`-h`、`help`、`help <command>`、`<command> --help`、`<command> -h` 全部可用且退出 0；未知命令/参数退出 2；`--version` 输出 `feedstock-connector <version>` 并退出 0。
- 帮助文本中文，包含常用示例与全局参数 `--home <安装目录>`、`--json` 说明，以及每命令独立帮助（`status`、`info`、`setup`、`start`、`stop`、`restart`、`ingest`、`logs`、`use`、`uninstall`）。对 `setup`/`ingest` 的帮助要说明会透传参数；可在有合法实例时补充/转发详细帮助，但无实例时也必须能显示帮助并退出 0。
- 全局参数：
  - `--home <目录>` / `--home=<目录>`：仅本次调用临时选择实例，任何位置（命令前或命令后，除 `help <command>` 的参数外）都支持；不修改当前指针。
  - `--json`：透传给实例控制入口的 `status`/`info`（或其位置按实例入口约定），不修改指针。
  - `--help`/`-h`、`--version`。
- 实例选择顺序严格为：`--home` > `FEEDSTOCK_CONNECTOR_HOME` > 当前指针 > 默认安装目录。
  - 默认安装目录：`$HOME/.local/share/feedstock-connector`。
  - 指针文件：`${XDG_CONFIG_HOME:-$HOME/.config}/feedstock-connector/current`（默认 `~/.config/feedstock-connector/current`）；内容单行绝对路径。
  - 指针安全校验：目录 `0700`、文件 `0600`；拒绝指针文件为符号链接、拒绝相对路径/空内容/多行/包含 NUL；拒绝不存在或非法安装目录。读取指针失败时给出下一步提示（例如重新 `use` 或传 `--home`），不得静默回退到默认目录。
  - 实例合法性校验（与 01/T03/T04/T05 一致）：目标目录含 `install.env`、`INSTALL_FORMAT=1`、`INSTALL_KIND` 为 `container|standalone|windows`，且对应平台实例控制入口存在（Linux `connector.sh`，Windows `connector.cmd`）。缺失/非法 marker 均拒绝并退出 2，给出可复制提示。
- 实例控制入口转发：
  - Linux：`<install-dir>/connector.sh <command> [args...]`；Windows：`<InstallDir>\connector.cmd <command> [args...]`。
  - 未知命令在全局 CLI 层即可拒绝（退出 2）；命令参数原样转发（含含空格路径、`--` 后 setup 参数、`ingest --request` 等），退出码透传。
  - `use <安装目录>`：校验目标为合法安装，更新当前指针（原子写、目录 0700、文件 0600、拒绝符号链接目标/相对路径）；成功后提示当前实例；失败退出 2 且不修改原指针。`use --help` 可用。
  - `status`/`info` 默认输出由实例入口决定；`--json` 时 stdout 只输出 JSON（全局 CLI 自身不得混入提示）。
  - 全局 `uninstall`/`logs`/`setup`/`ingest` 等透传；全局 CLI 不自行读取配置/PAT，不打印秘密。
- 版本：模板支持安装器替换 `@FEEDSTOCK_CONNECTOR_VERSION@`（或等价占位符）；未替换时至少能读取所选实例 `SOURCE_VERSION`，否则输出 `unknown`；不能因版本读取失败影响 `--help`/命令执行。测试覆盖占位符替换。
- 全局 CLI 自身在任意工作目录可运行；不依赖仓库路径；不要求 root（root 与普通用户均可安装使用）。

### 2. Linux 安装辅助：`scripts/connector-cli-install.sh`

交付可供安装器 `source` 或调用的独立 bash 辅助（需随发布包分发或由安装器内嵌；由 T03/T04 接入，T05 参考其冲突语义）：

- 选择/校验安装目标：
  - root 默认 `/usr/local/bin/feedstock-connector`；普通用户默认 `$HOME/.local/bin/feedstock-connector`；`--cli-dir <目录>` 覆盖（目录不存在则创建；校验绝对/可写）。
- 冲突处理（spec 3.6）：
  - 目标不存在：安装（原子写、chmod 0755）。
  - 目标存在且含本项目 marker：自动更新。
  - 目标存在且无 marker：交互模式询问“清空并替换 / 取消并改用 --cli-dir”（默认否/取消；非 TTY 视为非交互）；非交互失败并提示 `--cli-dir` 与 `--force-cli`；`--force-cli` 显式覆盖未知文件。不静默覆盖未知文件。
  - 提供可测试的纯函数/子命令（如 `check`/`install`），避免依赖 Docker/网络。
- PATH 检测：安装后检查目标目录是否在 `PATH`；不在时打印需要执行的 shell 配置命令（如 `export PATH="<cli-dir>:$PATH"` 与写入 `~/.bashrc`/`~/.profile` 的示例），不自动修改 profile。
- 当前指针更新：安装/升级后原子更新指针到安装目录（不覆盖指向其他实例的指针？安装/升级是当前实例应成为当前指针，按 spec 3.2 安装/升级自动更新当前指针）；仅当目标目录权限/所有权符合要求时；提供 `write_pointer` 辅助。
- 输出：安装成功提示中文，显示 CLI 路径、当前实例、`feedstock-connector status` 下一步；不打印秘密。
- 与 01 的约定：marker 字符串 `# feedstock-connector-managed: v1`；`install.env` 记录 `GLOBAL_CLI_PATH`；卸载安全规则见 01。

### 3. Windows 全局 CLI 模板

- 交付 `src/connector/windows/feedstock-connector-cli.cmd`（CRLF）与 `feedstock-connector-cli.ps1`（CRLF），由 T05 安装为 PATH 目录中的 `feedstock-connector.cmd`（及所需辅助文件；若单 `.cmd` 可自包含则更简单）。
- 支持与 Linux 相同的实例选择顺序：`--home` > `FEEDSTOCK_CONNECTOR_HOME` > `%LOCALAPPDATA%\feedstock-connector\current` > 默认安装目录 `%LOCALAPPDATA%\feedstock-connector`；校验 `install.env`（`INSTALL_FORMAT=1`、`INSTALL_KIND`、`connector.cmd` 存在）；转发到 `<InstallDir>\connector.cmd`；支持 `use <目录>` 更新指针；帮助/版本/退出码与 Linux 一致（中文帮助）。
- 当前指针权限：Windows 使用当前用户 ACL 保护（安装器/T05 负责收紧 ACL 或在文档说明）；拒绝相对路径/非法内容/符号链接（reparse point）。
- 本环境无 PowerShell，做静态断言（marker、CRLF、选项/命令映射、帮助含示例与 `--home`/`--json`、转发引用），Windows 原生执行保留人工验收。

### 4. 测试：`tests/connector/test-global-cli.sh`

- 在临时目录构造伪造安装（带 `install.env`、`connector.sh` stub、marker 全局 CLI、指针）与模板脚本，覆盖：
  - 无参数/`--help`/`-h`/`help`/`help <command>`/`<command> --help`/`--version` 退出码与输出（中文、含示例、`--home`/`--json`）；未知命令/未知参数退出 2。
  - 实例选择顺序：`--home` 覆盖环境、环境覆盖指针、指针覆盖默认；`--home`/环境不改写指针；`use` 校验并更新指针（0600/0700）；非法指针（符号链接、相对路径、多行、缺失/非法 `INSTALL_FORMAT`/`INSTALL_KIND`、缺失控制入口）被拒绝且提示下一步。
  - 命令参数转发（含空格、`--` 后 setup 参数、`ingest --request`）与退出码透传；`--json` 时 stdout 仅 JSON。
  - 冲突处理：不存在安装；marker 文件更新；未知文件交互询问（可用伪 TTY 或可注入输入路径测试）与非交互拒绝并提示 `--cli-dir`/`--force-cli`；`--force-cli` 覆盖；`--cli-dir` 生效；PATH 不在时提示且不修改 profile。
  - 全局 CLI 卸载安全检查由 01 覆盖，本测试不重复。
- 测试不依赖真实中心/Docker/网络；仅依赖 bash/coreutils。可在仓库根运行 `bash tests/connector/test-global-cli.sh`。
- 更新 `tests/connector/README.md` 增加控制入口/全局 CLI 测试说明（T08 会最终整理）。

## 验收

- 在任意目录通过 PATH 调用全局 CLI 可用（安装器接入后；本任务以模板+测试证明）。
- 实例选择顺序、指针权限、非法指针/`--home`/缺失 marker 拒绝符合 spec。
- 帮助中文且包含示例；帮助退出码 0；未知命令/参数退出码 2。
- 冲突处理符合 spec 3.6/3.7，不静默覆盖未知文件。
- T03/T04/T05 能直接使用本任务模板与安装辅助完成接入；在 Comments 记录模板占位符、辅助函数接口、marker、`GLOBAL_CLI_PATH` 约定与接入要点。

## 验证

- `bash tests/connector/test-global-cli.sh`
- `bash -n scripts/connector-cli.sh scripts/connector-cli-install.sh`
- 对 Windows 模板做静态/CRLF 断言（无 PowerShell 时说明）。
- 在 `Comments` 记录命令签名、帮助/退出码、实例选择与冲突细节、给 T03/T04/T05/T08 的接入要点。

## Comments

### 交付结果（implementer，分支 `t02-global-cli`）

- 分支：`t02-global-cli`。实现提交：`2e9819c`；已合并 `integration/connector-global-cli@ccef6de`（T06/T07 最新改动），合并提交：`7116c56`（ticket 记录在其后的独立提交中）。合并后重跑本任务测试通过。T01 在收尾时尚未合并，dispatcher 测试使用 stub `connector.sh` 验证；未实跑 T01 真实控制入口。
- 关键文件：
  - `scripts/connector-cli.sh`（0755）：Linux 全局 CLI 模板，安装为 `feedstock-connector`。
  - `scripts/connector-cli-install.sh`（0755）：Linux 安装辅助（子命令 + 可 source 函数）。
  - `src/connector/windows/feedstock-connector-cli.cmd`（ASCII + CRLF）与 `src/connector/windows/feedstock-connector-cli.ps1`（UTF-8 BOM + CRLF）：Windows 全局 CLI 模板。
  - `tests/connector/test-global-cli.sh`（0755）：自动化测试；`tests/connector/README.md`：新增测试说明（最小更新，T08 最终整理）。
- 验证结果：
  - `bash tests/connector/test-global-cli.sh` → `pass: 649, fail: 0`（无 skip；约 7s；不依赖网络/Docker/中心；伪 TTY 交互用 util-linux `script`，缺失时自动跳过并标注）。
  - `bash -n scripts/connector-cli.sh scripts/connector-cli-install.sh` → 通过。
  - Windows：本环境无 PowerShell；测试对 `.cmd`/`.ps1` 做编码（ASCII、UTF-8 BOM、CRLF 无裸 LF）、marker、中文帮助、实例选择/校验/`use`/转发/退出码映射、无 secrets 的静态断言；Windows 原生执行未实跑，保留人工验收。
  - 手工冒烟：非法 `--home`、未知命令退出 2 且中文提示带下一步；未替换占位符的模板 `--version` 输出 `feedstock-connector unknown`。
- 约定汇总（与 T01/T03/T04/T05 一致）：
  - Marker：Linux 全局 CLI 含精确行 `# feedstock-connector-managed: v1`（第 2 行）；Windows 安装后的 `feedstock-connector.cmd` 含 `rem feedstock-connector-managed: v1`（第 2 行）；`.ps1` 首行 `# feedstock-connector-managed: v1`，并以注释保留 `rem feedstock-connector-managed: v1` 子串。安装辅助仅当模板含 Linux marker 才允许安装。
  - 版本占位符：`@FEEDSTOCK_CONNECTOR_VERSION@`；`connector-cli.sh` 与 Windows `.ps1` 各恰好 1 处（赋值行）；`.cmd` 无占位符。替换后 `--version` 输出 `feedstock-connector <版本>`；未替换时读取所选实例 `install.env` 的 `SOURCE_VERSION`，否则 `unknown`。模板/辅助内“未替换检测”字符串已拆开书写，安装器全局 `sed` 替换不会破坏检测。
  - 实例选择：`--home` > `FEEDSTOCK_CONNECTOR_HOME` > 当前指针 > 默认目录；Linux 默认 `$HOME/.local/share/feedstock-connector`，Windows 默认 `%LOCALAPPDATA%\feedstock-connector`；`--home`/环境变量不改写指针。
  - 指针：Linux `${XDG_CONFIG_HOME:-$HOME/.config}/feedstock-connector/current`（目录 0700、文件 0600、单行绝对路径 + 换行）；Windows `%LOCALAPPDATA%\feedstock-connector\current`（UTF-8 无 BOM、单行绝对路径 + 换行、当前用户 ACL）。Linux 读取时校验目录/文件权限、属主为当前用户、非符号链接、非空、单行、无 NUL/控制字符、绝对路径、目标为规范真实目录；Windows 校验重解析点、NUL/控制字符/多行/相对/`..`、非规范路径。
  - 实例合法性：`install.env` 存在、`INSTALL_FORMAT=1`、`INSTALL_KIND` 为 `container|standalone|windows`、对应平台实例控制入口存在（Linux `<dir>/connector.sh`、Windows `<InstallDir>\connector.cmd`）；缺失/非法退出 2 并给出下一步。Linux 对无执行位的 `connector.sh` 用 `bash` 兜底（校验只要求文件存在；正常安装 0755）。
  - `install.env`：`GLOBAL_CLI_PATH=<已安装 CLI 绝对路径>`（含空格自动双引号，转义规则同 `scripts/install-connector.sh` 的 `env_quote`）；Linux 安装辅助在 `install` 时写入/更新该字段并保留其余内容与权限，T03/T04 无需重复写（先写同值亦可）。
  - 退出码：帮助/版本 0；未知命令/参数/实例校验/`use` 校验失败 2；命令退出码由实例控制入口透传；`use` 目标非法或指针写入失败 2 且不改原指针。
  - 全局参数：`--home <目录>`/`--home=<目录>` 与 `--json` 可在命令前/后（`--home` 对 `--version` 也生效；`help <命令>` 的参数不提取全局参数）；`--` 之后原样透传（供 `setup`/`ingest`）；`--json` 仅 `status`/`info`，其他命令退出 2；`status`/`info` 的 `--json` 追加到控制入口命令后（`connector.sh status --json`）。

### 给 T03（Linux 容器安装器）/ T04（Linux 独立包安装器）

1. 打包：将 `scripts/connector-cli.sh` 与 `scripts/connector-cli-install.sh` 放进发布包（安装器用 `SOURCE_ROOT` 定位；例如与 `install-connector.sh` 同级或约定子目录，安装器自定）。
2. 安装顺序（重要）：先写好 `<安装目录>/install.env`（含 `INSTALL_FORMAT=1`、`INSTALL_KIND=container|standalone`、`SOURCE_VERSION` 等）并安装 `<安装目录>/connector.sh`（0755），再调用安装辅助；辅助会校验这两者并更新指针。先装 CLI 后写 `install.env` 会以退出 2 拒绝（提示先完成安装）。
3. 调用方式（二选一）：
   - 子命令：`bash "$SOURCE_ROOT/connector-cli-install.sh" install --template "$SOURCE_ROOT/connector-cli.sh" --install-dir "$TARGET" [--version "$SOURCE_VERSION"] [--cli-dir "$CLI_DIR"] [--force-cli] [--non-interactive]`
     - stdout 仅输出已安装 CLI 绝对路径（可 `CLI_PATH="$(...)"` 捕获）；成功提示、PATH 提示与错误写 stderr；退出码：0 成功、2 校验失败、3 未知文件冲突/用户取消、1 写入失败。
   - source：`source "$SOURCE_ROOT/connector-cli-install.sh"`；`connector_cli_install --template ... --install-dir ...`（可带/不带 `install` 子命令）；结果在全局 `CONNECTOR_CLI_PATH`（`CONNECTOR_CLI_TARGET` 同值），stdout 仍输出路径，可直接 `CLI_PATH="$(connector_cli_install ...)"` 捕获并展示 stderr 提示。也支持 `connector_cli_main install ...`。
   - 需要提前算路径：`bash "$SOURCE_ROOT/connector-cli-install.sh" path [--cli-dir "$CLI_DIR"]`（不创建目录/不写入）；source 后也可用 `connector_cli_cmd_path`、`connector_cli_default_dir`。
4. 选项映射：安装器的 `--cli-dir`、`--force-cli`、`--non-interactive` 原样传给辅助；交互模式不要把 stdin 重定向走（辅助以 `[ -t 0 ]` 判断交互；非 TTY 自动按非交互拒绝未知文件）。辅助输出已含“清空并替换 / 取消并改用 --cli-dir”与 `--force-cli` 提示；辅助退出 3/2 时安装器应终止并保留其提示，不要静默继续。
5. 升级：marker 文件自动更新（无需 `--force-cli`）；辅助总是把当前指针更新到本次安装目录（含升级）；`--version` 由安装器传 `SOURCE_VERSION`，省略时辅助读 `install.env` 的 `SOURCE_VERSION`。`GLOBAL_CLI_PATH` 位置不变时旧 CLI 被原地原子替换。
6. PATH 提示由辅助打印（`export PATH=...` 与写入 `~/.bashrc`/`~/.profile` 的示例，不修改 profile）；安装器可继续在自身成功摘要中展示全局 CLI 路径、当前实例与 `feedstock-connector status` 下一步。
7. `install.env` 的 `GLOBAL_CLI_PATH` 由辅助写入；若安装器调用前已写入同值，辅助读回一致时跳过重写。卸载由 01 的 `connector.sh uninstall` 读该字段与 marker 删除本项目 CLI 与指向自身的指针。
8. 发布包校验/文档：T03 在 `package-connector-container.sh` 必含项加入 `connector-cli.sh`、`connector-cli-install.sh`；T04 在 `package.mjs`/`package-connector.sh`/`verify-package.ts` 同样纳入。

### 给 T05（Windows 安装器/卸载器）

- 目录与文件名（关键）：仓库模板为 `feedstock-connector-cli.cmd` / `feedstock-connector-cli.ps1`（避免与包根应用启动器 `feedstock-connector.cmd` 冲突）。安装映射：
  - `feedstock-connector-cli.cmd` → `<cli-dir>\feedstock-connector.cmd`（PATH 中的命令名）；
  - `feedstock-connector-cli.ps1` → `<cli-dir>\feedstock-connector-cli.ps1`（固定辅助名；`.cmd` 用 `%~dp0feedstock-connector-cli.ps1` 定位，必须同目录；不要改名为 `feedstock-connector.ps1`）。
- 编码：`.cmd` 仅 ASCII + CRLF；`.ps1` UTF-8 BOM + CRLF（PowerShell 5.1 中文帮助需要 BOM）；复制时保持字节不变。`.cmd` 含 `rem feedstock-connector-managed: v1`（所有权判定以安装后的 `feedstock-connector.cmd` 为准）；`.ps1` 首行 `# feedstock-connector-managed: v1`，注释含 `rem feedstock-connector-managed: v1` 子串（便于统一 marker 检查）。
- 版本占位符：`.ps1` 中 `$script:Version = '@FEEDSTOCK_CONNECTOR_VERSION@'` 一处（替换为 `SOURCE_VERSION`）；`.cmd` 无占位符。`.ps1` 的未替换检测字符串已拆开，全局替换安全。
- 冲突语义（与 Linux 辅助一致，供 `-CliDir`/`-ForceCli` 实现参考）：
  - 目标不存在：安装（临时文件 + `Move-Item -Force` 原子替换；覆盖未知文件前需确认或 `-ForceCli`）；
  - marker 文件：自动更新；
  - 未知同名文件：交互询问“清空并替换 / 取消并改用 -CliDir”（默认取消）；非交互拒绝并提示 `-CliDir` 与 `-ForceCli`；`-ForceCli` 显式覆盖；不静默覆盖；
  - 符号链接/重解析点：按未知文件处理，`-ForceCli` 只替换链接本身、不写穿目标；目标为目录时拒绝（即使 `-ForceCli`）。可参考 `scripts/connector-cli-install.sh` 的 `connector_cli_target_state` 与提示文案。
- 指针：`%LOCALAPPDATA%\feedstock-connector\current`，UTF-8 无 BOM，内容为规范绝对安装目录 + 换行；拒绝重解析点/相对/多行/NUL/非法安装。`.ps1` 的 `use` 写指针后 best-effort 执行 `icacls /inheritance:r /grant:r "<当前用户>:(OI)(CI)F"`；安装器/T05 写指针时也应收紧 ACL。默认安装目录与 `current` 同目录（`%LOCALAPPDATA%\feedstock-connector`），非空目录检测需允许 `current`。
- `install.env`：记录 `INSTALL_KIND=windows` 与 `GLOBAL_CLI_PATH=<...\feedstock-connector.cmd>`；卸载清理全局 CLI 时同目录配套 `feedstock-connector-cli.ps1` 一并按 marker/配套关系删除（01 约定只识别 `GLOBAL_CLI_PATH`；如需额外字段请与 T01 对齐并写 `Comments`）。
- 帮助/中文：帮助、错误与下一步提示均来自 `.ps1`（中文）；`.cmd` 仅英文转发/缺失错误。
- 本环境无 PowerShell/Windows：`.ps1` 逻辑仅经静态检查、未实机执行；请在 `docs/windows-connector-acceptance.md` 人工验收项覆盖：`feedstock-connector --help`/`--version`/`use`/`status --json`/参数转发/退出码、BOM 中文显示、指针 ACL、`-CliDir`/`-ForceCli` 冲突、卸载清理与数据保留。

### 给 T08（测试与文档）

- 运行：`bash tests/connector/test-global-cli.sh`（仓库根；bash/coreutils；伪 TTY 需 util-linux `script`，缺失自动跳过；约 7s；当前 649 断言全过）。本任务未改 `scripts/e2e-installers.sh` 等 e2e 入口，建议 T08 按需纳入。
- 文档要点：命令面（`status/info/setup/start/stop/restart/ingest/logs/use/uninstall/help/--version`）、`--home`/`FEEDSTOCK_CONNECTOR_HOME`/指针/默认目录优先级、`--home` 与 `--json` 任意位置（`--` 后透传）、`--home` 对 `--version` 也生效、`help <命令>` 不解析全局参数；退出码（帮助/版本 0、未知/校验 2、转发透传）；指针权限与安全校验；`--cli-dir`/`--force-cli`/`--non-interactive`、PATH 提示不改 profile、安装/升级自动更新指针、`GLOBAL_CLI_PATH`、marker；Windows 命令名/编码/安装映射与人工验收项。
- `git diff --check` 注意：`.cmd`/`.ps1` 按要求为 CRLF，默认 `core.whitespace` 会把 CR 报为 trailing whitespace；请用 `git -c core.whitespace=cr-at-eol diff --check`，或由 T08/lead 决定在 `.gitattributes` 为 `*.cmd`/`*.ps1` 设置 `text eol=crlf`（本任务未改 `.gitattributes`；除 CRLF 外无空白问题；T05 的 Windows 文件同理）。
- 覆盖对照：spec 验收清单中 Linux 可自动验证项（帮助/版本/退出码、实例选择、指针/符号链接/相对路径/非法 marker、冲突交互/非交互/`--force-cli`、PATH 提示、`--json` 纯净、转发与退出码透传、Windows 静态）已覆盖；`status --json` 字段/`online`/无秘密、`start/stop/restart` 不删数据、`uninstall` 实际清理与“不误删其他实例 CLI/指针”由 T01 测试与 T03/T04/T08 实栈覆盖，本测试不重复。
- 现有 `src/connector/test/package-entries.test.ts` 的 Windows ASCII 断言列表未包含新模板（T05 打包/静态测试时按上述编码约定加入；`.cmd` ASCII、`.ps1` BOM+CRLF+中文）。

### 遗留 / 风险

1. T01 收尾时未合并：dispatcher 以 stub `connector.sh` 验证；与真实 `connector.sh status --json`/`info --json`/`start` 等的联调由 T01 合并后 T03/T04/T08 实栈验证。接口按 01/02 约定（`status [--json]`、`info [--json]`、公共命令、`connector.sh` 0755）。
2. Windows 原生执行未实跑（无 PowerShell/Windows）：`.cmd`→`.ps1` 调用、`-File` 参数传给 `$args`、`& $control @forward` 对 `.cmd` 的含空格参数引用、`icacls` ACL 效果、PowerShell 5.1 中文显示需人工验收；静态断言不能替代实机。
3. 升级时若 `--cli-dir` 位置变化：辅助会安装新位置并更新 `GLOBAL_CLI_PATH`/指针，但不会自动删除旧位置的 marker CLI；卸载按 `GLOBAL_CLI_PATH` 删除新位置。建议安装器保持稳定 `--cli-dir`；如需迁移，后续在安装器中按旧 `GLOBAL_CLI_PATH`（仅 marker 匹配）清理。
4. `--home`/`FEEDSTOCK_CONNECTOR_HOME` 允许相对路径（按当前目录解析，Linux/Windows 一致）；`use` 与指针内容仍强制规范绝对路径。若后续要求 `--home` 也拒绝相对路径，需同步调整测试与文档（当前 spec 未要求）。
5. Linux 对 `connector.sh` 只要求文件存在（与 spec 3.5“控制入口存在”一致），无执行位时用 `bash` 兜底；正常安装 0755。若后续要求拒绝无执行位，可收紧校验并更新提示。
6. 指针校验要求目录 0700/文件 0600 且属主为当前用户；按“不做多用户共享”处理，root 与普通用户各自指针；跨用户属主会被拒绝。
7. 辅助只更新 `install.env` 的 `GLOBAL_CLI_PATH`，保留其余字段；指针写入成功后不触碰其他安装文件。
8. 伪 TTY 交互用例依赖 util-linux `script`；无 `script` 环境跳过交互分支（非交互、`--force-cli`、`check`、冲突提示等仍覆盖）。
