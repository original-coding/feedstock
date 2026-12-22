Status: ready-for-agent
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
