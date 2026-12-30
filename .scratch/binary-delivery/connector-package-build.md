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
