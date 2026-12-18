Status: done
Type: task
Area: integration
Blocked by: 03, 04, 06, 10, 14, 16, 17
Write scope: `README.md`, `AGENTS.md`, `docs/README.md`, `docs/current.md`, `docs/acceptance-record.md`, `docs/deployment.md`, `docs/design/README.md`, `docs/design/acceptance.md`, `spec/README.md`, `docs/backlog.md`

# 19 最终集成、范围文档与门禁

## 背景

三个目标完成实现后，需要把入口、范围、验收和文档统一到当前状态，避免仓库一边说“不含 MCP/SKILL”一边已经交付。还需要在独立环境中跑统一门禁并留下脱敏记录。

## 范围

- 更新共享入口/索引：
  - 根 `README.md`：项目入口、仓库结构、MCP/安装包/数据治理 SKILL 的入口；
  - `AGENTS.md`：范围边界、导航指针、测试命令，移除已不再成立的“不含 MCP/检索 SKILL”等范围描述；
  - `docs/README.md`、`docs/design/README.md`、`spec/README.md`：接入新文档、新 ADR、新契约目录；
  - `docs/current.md`：按项目负责人已确认的范围更新（MCP、检索/治理 SKILL、部署能力）；明确仍未做的 CLI、数据治理 MCP、systemd 服务化等边界；
  - `docs/design/acceptance.md`：补充 MCP/agent 表面和部署安装的验收层级/门禁；
  - `docs/acceptance-record.md`：记录本次验证环境、命令、结果、未完成项（Windows 实机、L5 等），只保留当前结论；
  - `docs/deployment.md`：链接新的中心/连接器安装文档，移除与新安装流程冲突的手工步骤；Windows 状态按任务 18 结果填写；
  - `docs/backlog.md`：按项目负责人确认移除/更新已完成事项（保留仍未做的数据检索 CLI、数据治理 MCP 等）；不擅自扩大其他范围。
- 检查跨工作流一致性：MCP 工具契约、数据治理规范、检索默认参数、部署 CA/证书契约、安装包 README 与实际实现一致；修正共享索引/链接中本任务范围内的遗漏。
- 运行并在 issue 记录结果：
  - `bash scripts/check-docs.sh`
  - `bash scripts/contract-check.sh`（如涉及契约/生成物）
  - `bash tests/center/run.sh -count=1 ./...` 或等价 Go 测试入口
  - 连接器/embedding/Web 相关测试（按本次改动范围；如全量门禁允许）
  - `bash scripts/e2e.sh --with-gates --no-build` 或等价全量验收（使用开发/独立测试环境，绝不指向人工验收环境）
  - MCP/检索/安装器各自的专项验证脚本
- 若门禁失败，定位并修复本任务范围内的文档/索引/集成问题；产品缺陷退回对应任务，不用文档掩盖。
- 不实现新功能、不扩大本规划范围；不把过程历史写入当前状态文档。

## 验收

- 所有共享入口都指向新能力；文档不再声称 MCP/SKILL 不在当前范围（按实际交付），也未完成项准确。
- 所有相关门禁通过；失败项有明确归属和处理。
- `docs/acceptance-record.md` 反映本次实际验证范围；Windows 实机/L5 等未完成项没有被包装成通过。
- 运行时依赖/新增模块均有用途与替代说明；没有新增敏感信息、真实凭据或历史过程叙述。

## 验证

- 运行上述命令并在 issue 记录脱敏摘要与产物路径；复核 `git diff --stat` 确保没有意外改动/秘密。

## Comments

- 2026-12-18 · implementer · 分支 `t19-final-integration`
- 提交：文档/测试集成提交 `f34fd43`（`docs(integration): 收口当前范围、验收与部署安装文档`）；本交付记录随后单独提交；合并 `integration/post-acceptance-capabilities` 后 HEAD 以本分支最新提交为准。

### 交付范围

- 共享入口与索引：`README.md`（项目入口、仓库结构加入 MCP/安装包/SKILL、快速开始、文档导航、当前状态与未完成项）、`AGENTS.md`（导航指针、测试命令、范围边界与未完成项）、`docs/README.md`、`docs/design/README.md`、`spec/README.md`（`spec/mcp/`、`/api/v1/ca`、`POST /connectors/certificate/issue`、错误码/审计动作/schema、MCP 测试入口）。
- 范围与业务规则：`docs/current.md` 纳入 MCP 表面、检索/数据治理 SKILL、中心 Linux 安装器与部署 CA/连接器证书签发、连接器 `setup` 与 Linux/Windows 包；明确仍不提供检索 CLI、数据治理 MCP、systemd/Windows Service、CRL/OCSP、L3/L4、备份恢复、SSO/MFA、默认 LLM 重排/查询改写/新 embedding、L5；检索说明对齐确定性归一化/多 token 覆盖/CJK 二元 n-gram/BM25 与保持默认参数；补充证书签发审计；不改变权限/审批/取数规则与 owner 归属规则。
- 验收与部署：`docs/design/acceptance.md` 增补 MCP/agent 表面、检索质量（demo/challenge/holdout/Ecom 冻结门禁）、部署安装的验收层级/命令/门禁与链接；`docs/acceptance-record.md` 重写为当前自动化验收记录（环境、命令、脱敏摘要、未完成项）；`docs/deployment.md` 链接中心安装/连接器配置/连接器说明与 Windows 清单，补充部署 CA/证书签发、`CONNECTOR_*`/`CENTER_EXTRA_SAN_*`/`FEEDSTOCK_CA_*`/`CONNECTOR_CA_*_HOST_FILE` 环境变量表，移除与新 `setup` 流程冲突的手工配置步骤，§8.4 增加 MCP/安装器/SKILL/中心/连接器打包与检索评测分项，§13 按实际更新 Windows/证书/语义召回/范围外口径；`docs/backlog.md` 移除已完成 MCP/SKILL 候选项，保留检索 CLI、数据治理 MCP、L5 与后续评估方向，更新生产部署与网络条目。
- 跨工作流一致性：新增 `docs/windows-connector-acceptance.md`（待人工执行清单，不宣称通过）；修正 `docs/design/systems/{contract,platform,connector,center,web}.md` 与 ADR 0001/0002/0004/0007/0011 中 MCP、部署 CA/证书签发、连接器终端 setup、Linux/Windows 包、混合检索等过时表述；补齐 `docs/mcp.md`、`docs/connector-setup.md`、`docs/connector.md`、`docs/data-governance.md`、`spec/README.md` 等跨文档链接；清理 `tests/{mcp,deploy,semantic-recall}/README.md`、查询集描述、测试注释中的过程性任务引用。
- 测试对齐：`tests/e2e/backend.py` 6.4 的 `matched_by` 断言同步 ADR-0012 路径词法行为（见“失败与修复”）；未修改产品实现、默认参数、响应字段或权限语义。
- 运行时依赖：本次未新增运行时依赖或模块；仅文档、测试断言/数据描述与注释变更。

### 门禁命令、退出码、耗时与脱敏结果

| 门禁 | 命令 | 退出码 | 耗时 | 结果（脱敏） |
| --- | --- | --- | --- | --- |
| 全量 E2E + 代码/文档门禁 | `bash scripts/e2e.sh --with-gates` | 0 | 约 4m24s（18:43:31–18:47:55） | 全绿：reset 2s；dev-up 10s；后端 E2E 60 passed/0 failed（48.8s）；连接器打包+冒烟 23s；Web E2E 15 passed/0 failed/0 skipped/0 flaky（81s）；日志扫描 0 命中；docs-check 通过；Go 测试全绿；contract-check 全绿；embedding 74 passed；web check 74 tests + build 通过 |
| 文档检查（最终） | `bash scripts/check-docs.sh` | 0 | <1s | OK（83 个 Markdown，743 条相对链接；README 73/120 行，AGENTS 89/180 行） |
| 差异检查 | `git diff --check` | 0 | <1s | 通过；diff 秘密形态扫描 0 命中 |
| 契约/生成物/向量 | `bash scripts/contract-check.sh` | 0 | 约 30s | Python 契约测试 239 passed（7.73s）；SDK 生成物无漂移/编译通过；Go/TS 跨语言快照向量通过 |
| 中心 Go 测试 | `PG_PORT=55439 bash tests/center/run.sh -count=1 ./...` | 0 | `tests/center` 67.98s | 全部包通过（e2e 内复跑 `tests/center` 64.18s） |
| 连接器测试 | `cd src/connector && npm test && npm run typecheck` | 0 | 约 15s | 171 passed / 0 failed；typecheck 通过 |
| MCP 离线黑盒 | `bash tests/mcp/run.sh` | 0 | 33.91s | 69 tests OK；覆盖契约/stdio/HTTP/四工具/下载安全/认证/敏感信息 |
| MCP 实栈 | `bash scripts/e2e-mcp.sh` | 0 | 约 31s | 10/10 通过；真实中心/连接器/PAT/ticket；检索/详情/申请 pending/L1 下载 SHA-256/hidden 安全拒绝；敏感扫描 0 命中（已知秘密 13 条、来源 5 个）；临时栈与产物已清理 |
| 部署安装器（Linux） | `bash scripts/e2e-installers.sh` | 0 | 37.1s | 20/20 通过（run_id `183cc9f9`）；敏感扫描 49 目标/11 已知秘密/5 类模式 0 命中；独立项目 `feedstock-eval-17` 自清理；开发栈与人工验收栈保持健康 |
| MCP 打包 | `bash scripts/package-mcp.sh` | 0 | 约 2m | linux-amd64、windows-amd64、linux-arm64 三包结构/哈希/契约/秘密检查通过；linux-amd64 fake 中心四工具冒烟通过；Windows/arm64 运行期按平台跳过 |
| SKILL 打包 | `bash scripts/package-skills.sh` | 0 | <5s | 数据治理 9 文件、检索 21 文件；结构/链接/秘密/副本一致；辅助脚本固定用例 26/26 |
| 连接器打包 | 由 `e2e-installers.sh` 与全量 `e2e.sh`（`--smoke`）覆盖 | 0 | 见上 | Linux 包完整冒烟通过；Windows 包仅结构/哈希/入口与 launcher 交叉检查 |
| 检索冻结门禁 | 独立临时部署 `feedstock-eval`（8943/9943,9944，`HEAD@03e143a99`）运行三集 × semantic/hybrid | 0 | 约 1m | demo `1.0/2`、challenge `1.0/8`、holdout `1.0/7` + `--bootstrap 1000` 全部 PASS；指标与 `docs/semantic-recall.md` 当前基线逐项一致 |
| 公开集 Ecom | `PYTHONPATH=tmp/public-bench/pylibs python3 scripts/public-recall-eval.py --data-dir tmp/public-bench/ecom --no-download --embed-url http://<临时 embedding>:8080 --grid` | 0 | 约 1m | 校准 RRF：R@5 0.668、R@10 0.767、R@100 0.916、nDCG@10 0.5819，未回退；临时部署/报告/镜像已清理，端口空闲 |

检索专项明细：

- 三集指标（semantic / hybrid）：demo R@1 98.2%、R@5 100%、MRR 0.9881/0.9911、nDCG@10 0.9876/0.9891、反例 1/4；challenge R@1 72.4%/74.1%、R@3 96.6%/98.3%、R@5 100%、MRR 0.8411/0.8540、nDCG@10 0.8769/0.8843、反例 8/10（36）；holdout R@1 89.7%、R@3 94.9%、R@5 100%、MRR 0.9274、nDCG@10 0.9452、反例 7/10（19）；holdout bootstrap 95% CI：MRR 0.8547–0.9829、nDCG@10 0.8903–0.9872。
- 本次未改检索实现、默认参数、查询集内容（仅清理查询集描述中的过程性任务引用，查询文本/期望未变）；临时栈清理后未触碰人工验收环境，开发栈仅由全量 E2E 按自动化验收用途重置。

### 失败与修复

1. **全量 E2E 首跑失败于后端 6.4**：`semantic` 模式查询 `收入周报` 命中 `收入/周报.md` 时 `matched_by` 期望 `semantic`、实际 `both`（`AssertionError: semantic matched_by`）。定位：`tests/center/search_hybrid_lexical_test.go` 已覆盖 `收入周报` 按忽略分隔符路径词法命中 `收入/周报.md`，`docs/current.md` 与 ADR-0012 明确 semantic 模式启用名称/标签/路径词法，因此路径词法 + 向量同时命中即 `both`；属 E2E 断言未随词法优化更新，非产品缺陷。修复：仅调整 `tests/e2e/backend.py` 6.4 期望为 `{semantic, both}` 并更新说明；`bash scripts/e2e-backend.sh --fresh` 重跑 60 passed/0 failed；随后全量 `bash scripts/e2e.sh --with-gates` 全绿。
2. **契约文档测试失败**：首次 `bash scripts/contract-check.sh` 失败 1 项（`test_spec_readme_documents_health_embedding_and_request_id` 要求 `spec/README.md` 含 `embedding-request.json`/`embedding-response.json`/`embedding-health.json`）。原因：`spec/README.md` 表格改写时未保留精确文件名；修复后重跑 239 passed。
3. 其余门禁未出现产品缺陷；未用文档或脚本放宽产品断言。

### 未完成项（未包装为通过）

- Windows 连接器实机验收待人工执行（任务 18 文件未修改）；Windows 包仅做结构/哈希/入口与 launcher 交叉检查，未实机运行 `.cmd`/`.ps1`/`node.exe`、`setup`、证书存储、`serve`/`ingest`/取数；人工清单见 `docs/windows-connector-acceptance.md`，未完成前不写“Windows 已验证”。
- 系统信任安装成功路径（root/免密 sudo）未在当前环境实测；仅验证非 root 失败/提示路径。
- L5 真实业务语料检索验收未完成；演示/挑战/留出集与 Ecom 公开集不构成领域验收。
- 真实多机/NAT 取数、反向代理/TLS 终止、CRL/OCSP、部署 CA 轮换、Edge/浏览器人工信任、systemd/Windows Service 未完成；组织 CA 无 CA 私钥路径仅在安装器层覆盖。
- MCP：Windows 实机运行/证书/ACL 未验证；共享 HTTP 下载目录不做多租户隔离；仅支持 `2025-11-25`/`2025-06-18`，不支持 `2026-07-28`。
- 当前版本不包含：数据检索 CLI、数据治理 MCP、L3/L4、SSO/MFA、字段级脱敏、项目 ZIP/断点续传/HTTP Range、取数回执、备份恢复、登录失败锁定、连接器 IP 白名单、数据删除、默认 LLM 重排/查询改写/新 embedding 模型、系统配置 API/界面。

### 产物路径

- 本次分项日志：`tmp/logs/t19/{center-tests,contract-check,e2e-backend-rerun,e2e-mcp,e2e,package-mcp,retrieval-deploy,retrieval-ecom,retrieval-gates}.log`。
- 全量 E2E：`tmp/logs/e2e-run/*`、`tmp/e2e/*`、`tmp/connector-package/*`（Linux/Windows 包与 `package-info.txt`）。
- 其他：`tmp/mcp-package/*`（三平台 MCP 包与冒烟摘要）、`tmp/skill-packages/*`、`tmp/deploy-e2e/*`、`.browser-tmp/out/*`；检索评测报告随临时部署目录 `tmp/eval` 清理；中心发布包在安装器验证工作目录内构建并随清理移除。
- 产物均不入库；含一次性凭据/夹具的 `0600` 文件不外传。
- 关键包摘要（随构建时间戳变化，以 `package-info.txt`/`BUILD-INFO.json` 为准）：连接器 linux `7edf3c72…`（43,996,440 B）、windows `791eeedc…`（33,296,122 B）；MCP linux-amd64 `9bc92910…`、windows-amd64 `70f78e3d…`、linux-arm64 `f06970f9…`；SKILL governance `3c3e5495…`、retrieval `b08d0feb…`；中心发布包（安装器验证时）`5223ccf0…`。

### 给 lead 的最终报告要点

- 任务 19 文档/索引/范围/验收/部署收口完成；共享入口已全部指向 MCP、SKILL、中心安装器、连接器 `setup` 与部署 CA/证书签发，未完成项如实标注；未改产品实现与默认参数。
- 所有要求门禁在 Linux 自动化范围通过（全量 E2E 全绿 + MCP/安装器/打包/检索专项）；首次全量失败的 6.4 为过期测试断言，已按 ADR-0012 对齐并记录，请 lead 确认接受该测试改动。
- 需 lead 跟进：Windows 连接器实机人工验收（任务 18）；root/免密 sudo 主机补测系统信任成功路径；L5 真实语料到位后按 `docs/semantic-recall.md` 重标定；人工验收环境本次未更新（如需更新按 `docs/demo-deploy.md` 执行）；`tmp/acceptance/feedstock-demo` 全程未触碰。

## 代码评审修复

- 2026-12-18 · implementer · 分支 `t20-review-fixes`（评审修复提交见本分支最新提交）
- 范围：仅修复集成分支代码评审发现（Standards 与 Spec）；不改变业务权限、审批、审计语义、默认检索参数与既有业务规则；未触碰人工验收环境与任务 18 状态/结论。

### 修复项与文件

1. **重复 SAN 错误字段契约对齐**：`spec/errors.md` 将 `duplicate` 的 `field` 由整体 `subject_alt_names` 修订为逐项 `subject_alt_names[i]`（`message` 指向首次出现的索引），并区分 `too_many`/空数组；同步 `spec/openapi/center-v1.yaml` 422 描述、`spec/schemas/connector-certificate-request.json` 描述、SDK 生成物（`src/sdk/ts/center.d.ts`、`src/sdk/go/center/types.gen.go`）；新增契约夹具与断言 `tests/contract/fixtures/positive/problem/connector-certificate-validation-duplicate.json`、`tests/contract/test_connector_certificate_contract.py`。实现与既有 Go 测试未改（本就逐项定位）。
2. **叶证书签名算法 profile 与 Ed25519 CA**：保留 Ed25519 CA 支持；`docs/adr/0011-deployment-ca-and-connector-enrollment.md` 明确 RSA/ECDSA 使用 SHA-256（`SHA256WithRSA`/`ECDSAWithSHA256`）、Ed25519 使用 `PureEd25519`；ADR 配置表、`docs/deployment.md`、`docs/center-install.md` 明确 CA 私钥支持未加密 RSA/ECDSA/Ed25519；`src/core/connectors/cert/ca.go` 私钥类型错误文案同步；新增 `newEd25519CertTestCA`、`TestConnectorCertificateEd25519CA` 与不支持私钥类型错误文案测试（断言不泄露密钥内容）。
3. **非交互信任引导例外统一**：`spec/auth.md`、ADR 0011 决策 6 与 §5.2 明确非交互必须显式提供期望指纹、CA 文件，或显式选择已配置的系统信任库（`--ca-source system`，先以系统信任根校验中心 TLS，再经已验证 TLS 获取 `/api/v1/ca`）；不提供静默默认或跳过校验开关，并补充系统信任库模式说明；与 `docs/connector-setup.md` 一致。
4. **版本契约补 MCP 表面与证书端点**：`spec/versioning.md` 增加 MCP 协议修订（`2025-11-25` 默认 / `2025-06-18`，不支持 `2026-07-28` 无握手修订）、服务版本 `0.1.0` 与工具列表固定策略、`/api/v1/ca` 与证书签发端点、`schema_version`、错误码/字段码与 `connector.certificate_issue` 审计动作的版本说明；`spec/README.md` 同步 MCP 版本与证书请求/响应 `schema_version`。
5. **连接器归属与首次接入口径**：`docs/data-governance.md` §7.1 由“尽量一致”改为明确要求（连接器所属账户与数据/项目所属账户一致；`setup` 复用强制 owner 校验；直接 API/`ingest` 同样使用所有者账户、不提供跨账户代接入；既有项目更新规则按 `docs/current.md` 不变），并如实记录中心 `/connector/ingest` 不额外做服务端 owner==PAT 校验的当前限制；`docs/connector-setup.md`、数据治理 SKILL 与 `docs/acceptance-record.md` §3 同步记录已知限制，不写成服务端已强制。
6. **EcomRetrieval 验证边界**：`docs/acceptance-record.md` §1.2/§3、`docs/semantic-recall.md`、`tests/semantic-recall/README.md`、`docs/design/{README,semantic-recall,acceptance}.md` 明确 Ecom 复跑使用既有离线脚本、不经过中心 Go 新词法/摘要关键词实现、仅标题无描述符摘要/元数据通道；“未回退”只证明默认参数/离线校准与既有基线一致，新代码对 Ecom 的直接影响未做 live 重测，列为剩余风险；原数字保留。
7. **标准/文档卫生**：清理 `tests/mcp/README.md`、`tests/deploy/README.md` 的任务性表述、`docs/deployment.md` 的“本轮”过程表述，以及 `docs/embedding*.md` 的历史分支名；复核 `docs/current.md`、`AGENTS.md`、`README.md`、`docs/README.md`、`docs/design/README.md`、`spec/README.md` 的发现性与链接；`docs/adr/0011`、`docs/deployment.md` 等无遗留任务号/旧方案/“三平台包”表述。

### 验证命令与结果

- `bash scripts/contract-check.sh` → 通过：Python 契约 241 passed；SDK 生成物无漂移、TS 类型检查与 Go 编译通过；Go/TS 跨语言快照向量通过（连接器 171 passed / 0 failed）。
- `PG_PORT=55439 bash tests/center/run.sh -count=1 ./tests/center/ -run 'Certificate'` → 通过；`go test ./src/core/connectors/... -count=1` → 通过；`PG_PORT=55439 bash tests/center/run.sh -count=1 ./...` → 全部包通过（`tests/center` 64.113s）。
- `gofmt -l` 对改动的 Go 文件无输出；`bash scripts/check-docs.sh` → OK（83 个 Markdown，755 条相对链接；README 73/120，AGENTS 89/180）；`bash scripts/package-skills.sh` → 两个 SKILL 包校验通过（26/26 固定用例）；`git diff --check` → 通过。
- 未运行全量 `scripts/e2e.sh --with-gates`：本次无业务行为/环境变化，仅 CA 私钥类型错误文案、契约、测试与文档变更；已运行契约、Go、文档与 SKILL 打包门禁；人工验收环境未触碰。

### 判断项（C8）与保留理由

- `scripts/install-center.sh` 与 `scripts/gen-certs.sh` 的 SAN 校验重复：二者分别校验“允许签发域名后缀/CIDR”与“额外 SAN 主机名/IP”，语义与入口不同且各自用于独立脚本/发布包执行；抽公共 bash 库会改动安装器/发布包组织与独立运行方式，收益不足以覆盖稳定门禁的回归风险。保留现状。
- `scripts/package-mcp.sh` 内嵌 fake 中心/连接器与 `tests/mcp/harness.py` 重复：前者针对解包后的发布二进制做自包含冒烟，后者是离线黑盒测试矩阵（含完整协议/安全断言）；共享需把测试 harness 提升为发布脚本依赖并调整打包范围，风险大于收益。保留现状。
- 上述判断项均有现有门禁/测试间接覆盖（`scripts/e2e-installers.sh`、`tests/mcp/run.sh`、`scripts/package-mcp.sh` 冒烟），本次不做大规模重构。

### 剩余风险

- EcomRetrieval 新代码直接影响未做 live 重测（既有离线脚本不经过中心 Go 新词法；Ecom 无元数据通道），已列入 `docs/acceptance-record.md` §3。
- 中心 `/connector/ingest` 不额外做服务端“连接器 owner == PAT 所属用户”校验，依赖流程与 `setup` owner 校验；已列入 `docs/acceptance-record.md` §3 与规范/SKILL。
- 原有未完成项不变：Windows 连接器实机验收（任务 18，未改其状态/结论）、系统信任成功路径、L5 真实语料、真实多机/NAT、CRL/OCSP、systemd/Windows Service 等。
- 未修改业务权限、审批、审计语义、默认检索参数或既有业务规则；唯一运行时文案变化为 CA 私钥类型错误提示。

### 合并与复测

- 已执行 `git merge integration/post-acceptance-capabilities --no-edit` 合入集成分支新增提交（任务 18 issue 记录）；合并后在合并结果上复跑 `bash scripts/check-docs.sh`、`bash scripts/contract-check.sh` 与 `git diff --check`。
