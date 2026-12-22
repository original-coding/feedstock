# feedstock 当前验收记录

> 验收日期：2026-12-18（主体验收）；2026-12-21（Linux 离线安装/更新包与项目工具链补充验证）（Asia/Shanghai）
> 验收基线：主体验收 `03e143a`（含 MCP 表面、检索词法/评测、部署安装与连接器 `setup` 全部实现）、集成收口与评审修复 `3413eda`；Linux 离线安装/更新包与 Windows 托盘交付补充验证 `75141bcf5`
> 自动化验收环境：本地 Compose 栈（https://localhost:8443，项目 `feedstock`）；本轮已重建验收数据。MCP 实栈、部署安装器与检索评测使用独立临时 Compose 项目/端口/数据卷并自清理
> 人工验收环境：项目 `tmp/acceptance/feedstock-demo`（https://localhost:8543），与自动化验收栈隔离；本次未创建或更新
> 人工初步验收：**通过（初步）**（2026-12-18，版本 `main@e4b5eea`，Git tag `manual-acceptance-2026-12-18`）；覆盖核心 API 主链路，详见第 5 节
> 验收对象：检索中心、连接器、Embedding、Web、平台与验收脚本、MCP 表面、检索/数据治理 SKILL、中心 Linux 安装器与离线镜像包、Linux 连接器容器离线包、Windows 连接器托盘安装/更新脚本、部署 CA/连接器证书签发、连接器终端 `setup` 与 Linux/Windows 包
> 验收命令：`bash scripts/e2e.sh --with-gates`（全量）与第 1 节列出的分项专项命令
> 结论：**Linux 范围自动化验收通过**。Windows 连接器实机验收待人工执行、系统信任安装成功路径未在无 root 环境实测、L5 真实业务语料检索验收未完成；真实多机/NAT、CRL/OCSP、systemd/Windows Service 未完成（见第 3 节）。

## 1. 本次结果

| 门禁 / 专项 | 命令 | 结果 |
| --- | --- | --- |
| 全量 E2E + 代码/文档门禁 | `bash scripts/e2e.sh --with-gates` | 全绿（18:43:31–18:47:55，约 4m24s）：后端 E2E 60 passed/0 failed（48.8s）；连接器包构建 + 冒烟 ok（23s）；Web E2E 15 passed/0 failed/0 skipped/0 flaky（81s）；日志敏感扫描 0 命中；文档检查通过；Go 测试全绿；contract-check 通过；embedding 74 passed；web check 74 tests 通过 + build 通过 |
| 契约与生成物 | `bash scripts/contract-check.sh` | 241 passed；SDK 生成物无漂移、TypeScript 类型检查与 Go 编译通过；Go/TS 跨语言快照向量通过（评审修复后复跑） |
| 中心 Go 测试 | `PG_PORT=55439 bash tests/center/run.sh -count=1 ./...` | rc 0；`tests/center` 67.98s，全部包通过 |
| 连接器 | `cd src/connector && npm test`；`npm run typecheck` | 171 passed / 0 failed；typecheck 通过 |
| MCP 离线黑盒 | `bash tests/mcp/run.sh` | 69 tests OK（约 34s）；覆盖契约、stdio/HTTP、四工具、下载安全、认证与敏感信息 |
| MCP 实栈 | `bash scripts/e2e-mcp.sh` | 10/10 通过（约 31s）；真实中心/连接器/PAT/ticket 检索、详情、申请 `pending`、L1 下载校验与 hidden 权限边界；敏感扫描 0 命中（13 条已知秘密、5 个来源）；临时栈 9243/9343,9344 已清理 |
| 部署安装器（Linux） | `bash scripts/e2e-installers.sh` | 20/20 通过（37.1s）；独立项目 `feedstock-eval-17`（9143/9644）自清理；敏感扫描 49 个目标、11 条已知秘密、5 类兜底模式 0 命中；覆盖发布包安装、健康/证书/CA 指纹、`/api/v1/ca`、启用/禁用签发、组织 CA 切换、重跑保留数据、连接器包 `setup`/`serve`/`ingest`/ticket 下载 |
| MCP 打包 | `bash scripts/package-mcp.sh` | linux/amd64、windows/amd64、linux/arm64 三包构建与结构/哈希/契约/秘密检查通过；linux/amd64 fake 中心四工具冒烟通过；Windows 与 arm64 运行期按平台跳过 |
| SKILL 打包 | `bash scripts/package-skills.sh` | 数据治理包（9 文件）与检索包（21 文件）生成并通过结构/链接/秘密/副本一致性校验；辅助脚本固定用例 26/26 通过 |
| 检索质量专项 | 独立临时部署（`feedstock-eval`，8943/9943,9944）运行冻结门禁 + Ecom 离线复跑 | 见第 1.2 节 |
| 文档检查 | `bash scripts/check-docs.sh` | OK（83 个 Markdown，737 条相对链接；README 73/120 行，AGENTS 89/180 行） |
| 差异检查 | `git diff --check` | 通过 |

全量门禁还覆盖：Go 测试（`tests/center/run.sh`，临时 PG 端口 55439）、契约生成物无漂移与跨语言快照向量、Embedding 真实模型测试、Web 类型检查/单测/构建、文档链接与入口预算。

评审修复后复核（未改业务行为，仅契约/文档/测试与 CA 错误文案）：`bash scripts/contract-check.sh` 241 passed、`PG_PORT=55439 bash tests/center/run.sh -count=1 ./...` 全部通过、证书相关 Go 测试通过、`bash scripts/check-docs.sh` 通过、`bash scripts/package-skills.sh` 通过。

### 1.1 本次产物摘要

| 产物 | 大小 / 摘要 |
| --- | --- |
| 连接器 Linux 包 `tmp/connector-package/feedstock-connector-linux-x86_64.tar.gz` | 43,996,440 字节；sha256 `7edf3c72cff8064b594446608b45f503932d55ec4ac024f87cd811601d09e3ef`；包内 Node v22.22.2 |
| 连接器 Windows 包 `tmp/connector-package/feedstock-connector-windows-x64.zip` | 33,296,122 字节；sha256 `791eeedc1c7228189c28608f49a08ac74dbb1cb65e29b7259912b46bd81fcb28`；仅结构/哈希/入口检查 |
| MCP 包（`tmp/mcp-package/`） | linux-amd64：2,844,040 字节 / sha256 `9bc929106850410ddb56f4316dd3ec012839af8735fb1860bd1bdd620abdaa41`；windows-amd64：2,923,234 字节 / `70f78e3d0ae3e1beb0ead0b23fc50afb72f6142c45ede38ada2f38b3724fc912`；linux-arm64：2,610,379 字节 / `f06970f91e44b7c0a2203fcba325a0271436a162eb5cd3dd23b94854cebdded5` |
| 中心发布包（安装器验证时由 `scripts/package-center.sh` 构建） | 5,890,247 字节；sha256 `5223ccf04583d6b58167c862edb59f4bc795184134fbf428879de8dde519ec6b` |
| SKILL 包（`tmp/skill-packages/`） | `feedstock-data-governance.zip` 50,603 字节 / `3c3e5495390fa9b4d97dda5d537251369a3f5572544c7bc89e0ff3e15b511fa6`；`feedstock-retrieval.zip` 51,384 字节 / `b08d0febf8914c34bb3303ded22083460d41477ab7aec633eb3e17c272d19d58` |

> 连接器、中心与 MCP 包哈希随归档时间戳和构建 commit 变化，复跑后以 `tmp/connector-package/package-info.txt`、`tmp/center-package/package-info.txt`、`tmp/mcp-package/package-info.txt` 与各包 `BUILD-INFO.json` 为准。

### 1.3 Linux 离线安装/更新包与 Windows 托盘交付专项（2026-12-21）

> 基线：`75141bcf5`（Linux 离线镜像中心包、连接器 Linux 容器包、中心 `data/` 持久化目录、连接器容器 setup/ingest、Windows 托盘后台应用与安装/更新脚本）。
> 环境：Ubuntu 22.04（WSL2），Docker 29.7.2 / Compose v5.5.0；使用独立临时项目/端口/目录，结束后清理；不触碰开发栈与人工验收环境。

| 验证项 | 命令 | 结果 |
| --- | --- | --- |
| 离线安装/更新包全流程 | `bash scripts/e2e-offline-packages.sh` | 通过：构建中心离线包与连接器容器包 → 安装中心（离线镜像、自签 CA、启用签发）→ 创建 alice → 容器化连接器 setup（自动签发、host 网络）→ online、ingest、检索、ticket、下载 hash → 同目录升级并验证中心/连接器 `data/` 保留；约 2 分钟；临时栈/镜像/目录已清理 |
| 现有安装器回归 | `bash scripts/e2e-installers.sh` | 20/20 通过，42.0s；中心 `data/postgres`、`data/center` 持久化目录、中心重跑/组织 CA 切换数据保留、连接器包 setup/serve/ingest/ticket、敏感扫描 49 目标 0 命中；开发栈/人工验收栈保持运行健康 |
| 连接器单元测试/类型 | `cd src/connector && npm test`；`npm run typecheck` | 172 passed / 0 failed；typecheck 通过；含 Node 20 证书日期字段兼容回退与 Windows 托盘/安装脚本结构测试 |
| 连接器包与 Windows 托盘结构 | `bash scripts/package-connector.sh` | Linux 包完整冒烟 PASS；Windows 包 34 文件归档结构/哈希/PE 运行时/入口、托盘与安装/更新脚本内容及 CRLF 检查 PASS；原生 Windows 执行与 WinForms 托盘标记 SKIPPED，待人工验收 |
| 文档检查 | `bash scripts/check-docs.sh` | OK（85 个 Markdown，792 条相对链接；README 75/120 行，AGENTS 92/180 行） |
| Ubuntu 22.04 基础容器全流程 | `ubuntu:22.04` 容器（共享宿主 Docker socket、`--network host`）内运行 `bash scripts/e2e-offline-packages.sh` | 通过：容器内构建离线包 → 安装中心 → 创建 alice → 容器化连接器 setup/online/ingest/检索/ticket/下载 hash → 同目录升级并验证 `data/` 保留；临时栈、镜像与目录已清理 |

**产物**：构建的临时包由验证脚本清理，不在仓库保留；复跑以 `scripts/e2e-offline-packages.sh` 与 `tmp/connector-container-package/package-info.txt`、`tmp/center-package-offline/package-info.txt` 为准。

### 1.4 项目工具链与干净 Ubuntu 22.04 验证（2026-12-21）

> 目的：验证跨设备迁移到干净的 Ubuntu 22.04 后，用统一脚本准备项目内工具链，并把 Docker/curl/git 等系统依赖安装到系统，随后可以直接开发、构建和打包。
> 环境：`ubuntu:22.04` 容器；宿主 Docker socket 挂载；系统依赖由 `--full` 通过 apt 安装；连接器/Web 测试与打包用非 root 用户执行（root 会绕过文件权限类测试）。完整 Compose 开发栈/Web E2E 未在该容器内运行：Compose 的 bind mount 路径属于宿主而不是容器，需在真实 Ubuntu 22.04 主机执行。

| 验证项 | 命令 | 结果 |
| --- | --- | --- |
| 系统依赖（全量列表） | `bash scripts/setup-env.sh --full` | 通过 apt 安装 `ca-certificates`、`curl`、`git`、`python3`、`openssl`、`tar`、`gzip`、`docker.io`（29.1.3）、`docker-compose-v2`（2.40.3）；Docker CLI 可访问宿主 daemon |
| 项目工具链（默认列表，随 `--full` 一并验证） | `bash scripts/setup-env.sh --full`；`bash scripts/setup-env.sh --check` | Go 1.23.6、Node 22.22.2、npm 10.9.7、uv 0.11.15、Python 3.12.13 位于 `tmp/.toolchain`；`--check` 通过；项目工具不写入系统目录 |
| Go 构建 | `bash scripts/run.sh go build ./...` | 通过 |
| 连接器 | `npm ci`；`bash scripts/run.sh npm test` | 172 passed / 0 failed；权限相关用例在非 root 用户下通过 |
| Web | `npm ci`；`bash scripts/run.sh npm run check` | 74 passed；Vite build 通过 |
| 连接器自包含包 | `bash scripts/package-connector.sh` | Linux 完整冒烟、Windows 结构/哈希/入口/CRLF 检查通过；Windows 原生执行跳过 |
| 连接器容器离线包 | `bash scripts/package-connector-container.sh` | 镜像与离线包生成成功 |
| 中心离线包 | `bash scripts/package-center-offline.sh` | center/embedding 镜像构建、镜像保存与离线包生成成功 |

**说明**：`setup-env.sh` 默认只准备项目内 Go/Node/uv/Python；`--full` 才把缺失的系统依赖安装到系统（Ubuntu `apt`），不会把系统依赖放进项目目录。系统依赖仅在对应命令缺失时安装；命令存在但不可用时只报告并保留现有安装，不覆盖 Docker CE/Desktop 等，Compose 仅对 Ubuntu `docker.io` 补装。Docker/curl/git 等默认假定存在；非 root 使用 Docker 时需按主机方式加入 Docker 组。容器验证中的非 root 用户与 Docker socket 组属于验证环境适配，不代表另一个项目内安装步骤。

### 1.2 检索质量专项

- 查询集与冻结门禁见 [tests/semantic-recall/README.md](../tests/semantic-recall/README.md)；指标定义、参数与公开集见 [docs/semantic-recall.md](semantic-recall.md)。
- 本次在独立临时部署（`tmp/eval/feedstock-eval`，Compose 项目 `feedstock-eval`，端口 8943/9943,9944；版本 `HEAD@03e143a99`）上复跑演示/挑战/留出三集 × semantic/hybrid 冻结门禁，并用离线脚本复跑 EcomRetrieval；结果与当前基线逐项一致，均 PASS：

| 查询集 / 模式 | R@1 | R@3 | R@5 / strict@5 | MRR | nDCG@10 | 反例（命中/总返回） | 门禁 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| demo / semantic | 98.2% | 100% | 100% / 100% | 0.9881 | 0.9876 | 1/4（1） | `1.0/2` PASS |
| demo / hybrid | 98.2% | 100% | 100% / 100% | 0.9911 | 0.9891 | 1/4（1） | `1.0/2` PASS |
| challenge / semantic | 72.4% | 96.6% | 100% / 100% | 0.8411 | 0.8769 | 8/10（36） | `1.0/8` PASS |
| challenge / hybrid | 74.1% | 98.3% | 100% / 100% | 0.8540 | 0.8843 | 8/10（36） | `1.0/8` PASS |
| holdout / semantic | 89.7% | 94.9% | 100% / 100% | 0.9274 | 0.9452 | 7/10（19） | `1.0/7` + bootstrap PASS |
| holdout / hybrid | 89.7% | 94.9% | 100% / 100% | 0.9274 | 0.9452 | 7/10（19） | `1.0/7` + bootstrap PASS |

- 留出集 bootstrap（1000 次，seed=42）95% CI：Recall@5 100%–100%、strict@5 100%–100%、MRR 0.8547–0.9829、nDCG@10 0.8903–0.9872、候选 R@100 100%–100%。
- 公开集 EcomRetrieval（既有离线脚本 `scripts/public-recall-eval.py`，100,902 标题 / 1,000 查询，读取既有缓存向量）：校准 RRF（BM25 0.5 / dense 1.0，k=5）R@5 0.668、R@10 0.767、R@100 0.916、nDCG@10 0.5819，与既有基线逐项一致、未回退；dense/BM25 基线分别为 0.650/0.732/0.892/0.5686 与 0.511/0.583/0.807/0.4402。Ecom 复跑使用既有离线脚本，不经过中心 Go 新词法/摘要关键词实现，且只有商品标题、无描述符摘要/元数据通道；因此“未回退”只证明默认参数、向量与既有离线校准和基线一致，**新代码对 Ecom 的直接影响未做 live 重测**，不能表述为“新代码已在公开集验证不回退”。
- 临时部署、报告与临时镜像已清理（`demo.sh down --volumes --purge`；端口 8943/9943/9944 空闲）；人工验收环境未触碰。
- 以上为 12 项目合成演示语料 + 公开标题集结论，**不构成 L5 真实业务语料领域验收**。

## 2. 当前验收范围

- 账号、登录、强制改密、个人访问令牌、用户组与访问控制。
- 连接器申请、凭据、状态上报、离线判定与取数。
- 项目快照接入、幂等、失败回滚、原子切换、密级与可见性规则。
- 精确过滤、关键词检索、语义检索与混合检索；中文词法归一化、名称/标签/路径多 token 覆盖、摘要关键词 CJK 二元 n-gram + BM25；当前语义仅覆盖中文。
- 访问申请、审批、授权、撤销、过期、批量授权与授权管理权。
- 一次性取数凭证的签发、核销、直连连接器下载与完整性校验。
- Web 管理台、待办、授权、连接器、用户组、个人令牌与审计页面。
- 审计记录、来源网络、日志脱敏与敏感信息扫描。
- MCP 表面：stdio/HTTP、四工具、服务端裁决、最小披露、直连下载与 hash 校验；不提供治理 MCP。
- 检索与数据治理 SKILL：包结构、frontmatter、工作流引用与辅助校验脚本。
- 中心 Linux 安装器与发布包、自签部署 CA/组织 CA、连接器证书自动签发、CA 指纹与系统信任提示、禁用签发拒绝、重跑保留数据。
- 连接器终端 `setup`（交互/非交互、所有权、CA 指纹核对、自动签发/已有证书、PAT 文件）与 Linux/Windows 自包含包、`serve`/`ingest`/ticket 取数；Windows 托盘/安装更新脚本的归档结构、CLI/托盘/安装脚本内容与 CRLF（原生 WinForms/PowerShell 执行待人工验收）。
- Docker Compose 本地栈、独立演示部署和本地验收脚本。

## 3. 当前未完成项

- **Windows 连接器实机验收**：Windows 包已完成结构/哈希/入口脚本、托盘/安装更新脚本内容与 CRLF 检查及宿主 Node 交叉验证，但未在真实 Windows 上执行 `.cmd`/`.ps1`、WinForms 托盘、安装/更新/启动项、`node.exe`、`setup`（含系统信任）、`serve`/`ingest`/取数与 `Ctrl+C` 停止；按 [docs/windows-connector-acceptance.md](windows-connector-acceptance.md) 人工验收完成前不写“Windows 已验证”。
- **系统信任安装成功路径**：`--install-system-ca` 与中心安装器的 `--trust-system-ca` 在非 root/无免密 sudo 环境只验证了失败/提示路径；成功写入系统信任需在具备权限的主机补测。组织 CA 仅提供 CA 证书时的预签中心证书路径由安装器验证覆盖。
- **L5 真实业务语料检索验收**：尚未使用真实业务语料完成检索质量验收；合成演示/挑战/留出集与 Ecom 公开集不能冒充领域验收通过；真实语料到位后需按 [docs/semantic-recall.md](semantic-recall.md) 重新划分 dev/holdout 并标定默认参数。
- **新代码在 Ecom 公开集的直接验证缺口**：EcomRetrieval 复跑使用既有离线脚本（自带字符 bigram BM25 与缓存向量），不经过中心 Go 新词法/摘要关键词实现，且 Ecom 仅商品标题、无描述符摘要/元数据通道；“未回退”只证明默认参数与既有离线校准一致，**新代码对 Ecom 的直接影响未做 live 重测**，列为剩余风险。新词法收益证据来自三套演示语料查询集的 `keyword`/`hybrid` 对照；真实语料到位后按 L5 重新评测。
- **首次接入归属的服务端校验缺口**：`setup` 复用已有连接器时强制校验 owner 与登录账户一致，但中心 `POST /api/v1/connector/ingest` 只校验连接器凭据与有效用户身份，不额外做服务端“连接器 owner == PAT 所属用户”校验；首次接入的项目 owner 归属由流程与 `setup` 约束保证（既有业务规则不改），需按 [docs/data-governance.md](data-governance.md) 第 7.1 节核对项目 `owner`。
- **真实环境与生产事项**：跨设备真实多机/NAT 取数、浏览器/Edge 人工证书信任、反向代理/TLS 终止、CRL/OCSP、部署 CA 轮换、systemd/Windows Service 未完成。
- **Windows 连接器托盘/后台应用**：托盘后台应用、安装/更新脚本与可选登录自启已随 Windows 包提供，Linux 自动化仅检查结构与 CRLF；真实 Windows 的托盘生命周期、安装/更新保留 `data\`、启动项与 ACL 待按人工验收清单执行。Windows Service/无人登录服务化仍不提供。
- **MCP 边界**：Windows 上的 MCP 实机运行/证书/ACL 未验证；共享 HTTP 下载目录不做多租户隔离；仅支持初始化握手时代修订（`2025-11-25`/`2025-06-18`），不支持 `2026-07-28`。
- **当前版本不包含**：数据检索 CLI、数据治理 MCP、L3/L4 密级、SSO/MFA、字段级脱敏、项目 ZIP、断点续传、HTTP Range、取数回执、备份恢复、登录失败锁定、连接器 IP 白名单、数据删除、默认 LLM 重排/查询改写/新 embedding 模型、系统配置 API/界面。

## 4. 复跑方式

```bash
# 全量验收：会重置开发栈数据卷与 tmp/e2e；不影响人工验收环境
bash scripts/e2e.sh --with-gates

# 分项门禁（独立环境/端口，默认自清理）
bash scripts/check-docs.sh
bash scripts/contract-check.sh
PG_PORT=55439 bash tests/center/run.sh -count=1 ./...   # 或 bash tests/center/run.sh
cd src/connector && npm test && npm run typecheck
bash tests/mcp/run.sh
bash scripts/e2e-mcp.sh
bash scripts/e2e-installers.sh
bash scripts/package-mcp.sh
bash scripts/package-skills.sh
bash scripts/package-connector.sh
```

检索冻结门禁与公开集复跑命令见 [docs/semantic-recall.md](semantic-recall.md) 第 5.4 节与 [tests/semantic-recall/README.md](../tests/semantic-recall/README.md) 第 5 节（使用独立临时演示部署）。

验收产物位于 `tmp/logs/t19/`（本次集成分项日志）、`tmp/logs/e2e-run/`、`tmp/e2e/`、`tmp/connector-package/`、`tmp/mcp-package/`、`tmp/skill-packages/`、`tmp/deploy-e2e/`、`.browser-tmp/out/`；中心发布包在安装器验证工作目录内构建并在结束后随临时目录清理；检索评测报告与临时部署在复跑后清理。其中可能包含一次性凭据与夹具，权限为 0600，不提交、不外传。复跑前先关闭旧的演示连接器，避免占用测试端口。

## 5. 人工初步验收

- 日期：2026-12-18。
- 版本：`main@e4b5eea`（Git tag：`manual-acceptance-2026-12-18`）。
- 环境：人工验收环境 `tmp/acceptance/feedstock-demo`（https://localhost:8543），基于 API 进行；本次集成未创建或更新该环境。
- 结果：**通过（初步）**。
- 覆盖链路：数据接入、项目/文件检索、所有者取数下载与 SHA-256 校验、取数凭证一次性校验、非所有者 L1/L2 权限边界、L2 申请与所有者批准、授权后取数、撤销授权后旧 ticket 与新 ticket 均被拒绝、连接器本地存储目录与 manifest 检查。
- 范围说明：这是 API 版本核心链路的人工初步验收，不等同于 L5 真实业务语料验收，也不覆盖 Windows 实机、MCP 实栈或中心安装器；第 3 节未完成项仍然有效。
