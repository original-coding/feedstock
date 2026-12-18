Status: ready-for-agent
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
