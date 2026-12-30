# 连接器 Go 包构建记录

> 构建时间：2026-12-30（worktree HEAD `ba4a4a1a8` 的已提交快照）
> 命令：`bash scripts/package-connector.sh --platform linux --rebuild --out-dir tmp/connector-package-check`
> 结果：**PASS**

- 产物：`feedstock-connector-0.2.0-ba4a4a1a8-linux-x86_64.tar.gz`
- 压缩大小：8,226,592 bytes（约 7.8 MiB）；sha256 `755d0b101eb201b65d8411d899ce59b46c33dd6fee0d085ea833870df2b6cced`
- 解压后检查：`connector package check passed: 9 files, 19323037 bytes, platform linux`
- 包内文件（顶层目录内）：`feedstock-connector`、`feedstock-connector-download`、`feedstock-connector-ingest`、`connector.sh`、`install-connector.sh`、`config.example.json`、`README.md`、`RELEASE-INFO`、`SHA256SUMS`
- 包内无 Node、`node_modules`、JS/TS 源码、测试、实现文档、`dist/` 或构建脚本；README/安装说明与 `RELEASE-INFO`/`SHA256SUMS` 通过包门禁。
- 三二进制均为 `CGO_ENABLED=0`、静态链接；主二进制包含 serve/setup/CA/全局 CLI/实例控制/health。

基线 Node 包对照：Linux 连接器包约 132 MB（Node 运行时约 120 MB），压缩包约 49 MB。本产物为同功能 Go 三二进制的最小包。

## Windows 包构建

- 命令：`bash scripts/package-connector.sh --platform windows --rebuild --out-dir tmp/connector-package-check-win`
- 结果：**PASS**；`feedstock-connector-0.2.0-6eeab6a5e-windows-x64.zip`，8,459,424 bytes（约 8.1 MiB），sha256 `4eb3e76f68d59bafa4fe57361eaf0694c21dd9c08aacb80715bf8b873e6b7f44`
- 包内容检查：20 files, 20,006,452 bytes；PE/编码/禁止项/SHA256SUMS/RELEASE-INFO 通过，无 Node/JS/源码/实现文档。

## 容器离线包构建

- 命令：`bash scripts/package-connector-container.sh --rebuild --out-dir tmp/connector-container-package-check`
- 结果：**PASS**；`feedstock-connector-0.2.0-6eeab6a5e-linux-amd64.tar.gz`，约 54 MiB（含预构建 Go 连接器镜像），sha256 `a0b8649570dfb1969c7e5b3a7e6f4884352b3c22f6d4a999c5000b854ff16893`
- 包内容检查：12 files, 145,344,331 bytes；包门禁通过；镜像内检查无 Node/npm、非 root、三二进制可执行、CA 证书存在、`--version` 可运行。

## 独立包安装/升级/卸载验证

- 命令（项目 Python 3.12 工具链）：`bash scripts/package-connector.sh --platform linux --rebuild --out-dir tmp/connector-package-check2`，随后 `CONNECTOR_PKG_TAR=<新包> bash tests/connector/test-standalone-install.sh`
- 包版本：`0.2.0-1deb21460`（HEAD 含 Go TTY 修复后的已提交快照）
- 结果：**通过 173 / 失败 0**
- 覆盖：包完整性/受管参数门禁；首次安装与权限；全局 CLI/指针；status/info/mcp config/logs；同目录升级保留 data/、身份、PAT；`--reconfigure` 换端口；CLI 冲突与旧 marker；**旧 Node 同目录布局升级（安全停止旧进程、清理 dist/runtime/旧 helper/skills/.download-tmp、保留 data）**；fake root 系统信任安装/失败继续；卸载保留数据、多实例、`--purge-data`、CLI/指针清理。

## 容器离线包安装器验证

- 命令（项目 Python 3.12 工具链）：`bash tests/connector/test-container-install.sh`（真实 Docker + fake 中心，隔离项目/目录/端口）
- 包版本：`0.2.0-d941acdd0`（HEAD 含容器 setup 暂存输入文件/uid 修复）
- 结果：**通过 100 / 失败 0**
- 覆盖：容器包首次安装（bootstrap one-shot setup 暂存密码文件、`/data` 视图、非 root、host 网络、三二进制/无 Node、健康与在线）、升级保留 data/身份/PAT、`--reconfigure` 换端口、stop/start、卸载保留 data/不删镜像、全局 CLI/指针清理。
