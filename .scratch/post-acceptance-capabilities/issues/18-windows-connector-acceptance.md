Status: ready-for-human
Type: task
Area: deployment
Blocked by: 16
Write scope: `docs/windows-connector-acceptance.md`（可选，或只在 issue 记录）

# 18 Windows 连接器安装与配置人工验收

## 背景

连接器要求至少支持 Linux 和 Windows，但当前开发环境是 Linux，无法在自动化流程中真实运行 Windows 包、Windows 证书存储和 `.cmd`/PowerShell 入口。没有这一步就不能宣称 Windows 已验证。

## 范围

在一台不预装 Node 的 Windows 机器上，使用任务 16 产出的 zip 包完成并记录：

- 解压、`feedstock-connector.cmd --help`/`--version`/`setup --help` 在带空格路径下正常运行；
- `setup` 交互流程：中心 URL、从中心 CA 下载接口获取部署 CA 并核对指纹/导入当前用户根证书、**用连接器所属数据源账户的用户名/密码登录**（含强制改密场景如有）、创建/复用 PAT 和连接器、端口、storage、SAN/public_fetch_url；在中心核对 connector owner 为该账户；确认密码/凭据/PAT 不出现在终端输出；配置和秘密文件权限/存放位置合理；
- 中心可看到连接器 online；使用包内 `ingest` 提交一个夹具项目；中心检索到项目；请求 ticket 后下载并校验 SHA-256；
- 若启用了 Windows 证书重签/轮换或组织 CA 模式，验证相应路径；检查 Windows 信任存储命令失败时的提示；
- 停止服务、保存脱敏日志；确认没有残留后台进程或明文 secret；
- 将 Windows 版本、包哈希、命令、结果和失败项写入 issue；如发现缺陷，回到 15/16 修复后重验。

## 验收

- 上述关键路径全部通过；如未通过，给出明确失败点和复现信息，不标记通过。
- 没有 Node 预装依赖；配置写入后未经修改即可启动；日志/终端无 secret。
- 记录 Windows 实际验证版本和环境，后续文档只能在该验证完成后写“Windows 已验证”。

## 验证

- 人工按清单执行，保留包哈希与脱敏结果；本任务通常需要真实 Windows 环境，当前 Linux 环境无法代办。

## Comments

- 2026-12-18：本任务为 `ready-for-human`，当前 Linux 自动化环境无法执行 Windows 实机流程，因此保持 `Status: ready-for-human`，不标记为完成。
- 已就绪的输入：Windows 自包含连接器包（`tmp/connector-package/feedstock-connector-windows-x64.zip`；结构与哈希以 `package-info.txt`/`BUILD-INFO.json` 为准）以及人工验收清单 [docs/windows-connector-acceptance.md](../../../docs/windows-connector-acceptance.md)。Linux 自动化已验证包结构、运行时哈希、入口脚本与 launcher 转发逻辑；未在 Windows 上执行。
- 待人工执行：在不预装 Node 的 Windows 机器上按清单完成安装、`setup`（CA 指纹核对/系统信任、数据源账户登录、PAT/连接器、证书签发）、`serve`、`ingest`、ticket 下载与 SHA-256 校验，并记录 Windows 版本、包哈希、命令、结果与失败项；发现缺陷时回到对应实现修复后复验。
- 完成前，产品文档与验收记录不得写“Windows 已验证”；[docs/acceptance-record.md](../../../docs/acceptance-record.md) 已将 Windows 实机列为本轮未完成项。
