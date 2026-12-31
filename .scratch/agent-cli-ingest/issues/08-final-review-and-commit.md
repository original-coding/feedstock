Status: done
Type: task
Area: integration
Blocked by: 07
Write scope: 修复项按所属 issue；`docs/acceptance-record.md`（仅追加本阶段记录）；`.scratch/agent-cli-ingest/**`（状态/Comments）；git 提交

# 08 最终复核、全量门禁、分支提交与收尾

先读 spec §6–§7 与 01–07 的 Comments。本 issue 是最后一道关：复核实现与契约/文档一致，跑全量/分项门禁，记录证据，仅提交/推送功能分支，不动 `main`。

## 1. 代码/契约/文档复核

- 对照 spec §2/§3 逐项检查最终 diff 与工作树：
  - 交付仅两二进制；`feedstock-connector-agent` 命令面/`--work-root`/no direct mode/no old aliases；主 CLI 无 ingest/download；旧 cmd 目录/旧二进制/旧 SKILL/package-skills/test-skill 删除或仅历史引用。
  - 5 工具、guide/root 包络、工作根解析（env/standalone/容器缺失错误）、容器 compose env、initialize instructions 强调 feedstock 数据接入且无自身凭据/CA。
  - 指南唯一源（agentguide）被 MCP/CLI 共用；7 块内容；业务凭据规则保留；无自身凭据泄露。
  - Go 预检等价于旧 Python 规则；ingest 自动阻断；validate/ingest/download 退出码；错误脱敏（auth/credential/config/CA/PAT）与业务错误保留。
  - 安装/升级/卸载/CLI 冲突/旧残留清理/Windows 静态/包文件清单/容器镜像/install.env 保留。
  - 文档/契约/测试/静态门禁一致；不残留旧三工具/三二进制/直跑/旧 SKILL/旧下载命令（历史记录/ADR 历史说明例外）。
- 重点代码审查（可自行/子 agent 做 standards + spec 双轴）：错误/脱敏路径、容器 `/data` 映射/权限、`ingest` 预检顺序/不触达连接器、MCP 本地工具不调用中心/不写业务、工具结果包络、升级清理旧残留、依赖/包大小、无凭据日志。
- 修复发现的问题并补测试；不要将临时混合测试脚本/夹具提交。

## 2. 全量/分项验证

至少执行并记录：

```bash
bash scripts/run.sh go test ./src/internal/... ./src/cmd/... -count=1
bash scripts/contract-check.sh
bash scripts/check-docs.sh
python3 scripts/check-deploy-static.py
bash scripts/package-connector.sh --rebuild
bash scripts/package-connector-container.sh --rebuild
bash tests/connector/test-package-content.sh
bash tests/connector/test-standalone-install.sh
bash tests/connector/test-container-install.sh
bash tests/connector/test-windows-files.sh
bash tests/connector/test-center-ca-trust.sh
bash scripts/e2e-installers.sh
bash scripts/e2e-offline-packages.sh
bash scripts/e2e.sh --with-gates    # 全量；会重置开发栈数据卷，隔离/确认后运行
```

- 全量 `e2e.sh --with-gates` 按仓库约定需在无价值数据/隔离栈运行；若环境不允许，记录未运行原因与已跑分项，不用假结果；如运行，扫描日志/输出中的自身凭据/原文/旧命令残留。
- 确认 07 临时验证已清理；`git status` 不含临时测试资产、旧包/临时交付物（tmp 忽略除外）。
- 人工项（Windows 实机、Linux 真实 root/sudo 系统信任等）按既有验收记录说明，不在本 issue 假称通过；如本次有新增人工验证，记录环境/证据/遗留。

## 3. 记录与收尾

- 在 `docs/acceptance-record.md` 追加本阶段验证结果（当前状态/日期/commit/命令/结果/混合验证摘要/未完成人工项）；不篡改历史记录。
- 更新 `.scratch/agent-cli-ingest/issues/*` 的 `Status`/Comments（完成/证据/遗留）；spec 顶部状态可更新为完成；不留未解释的失败/未运行项。
- 确认文档只描述当前状态；无本计划/issue 过程信息泄漏进用户文档（ADR/验收记录/规划文件除外）。
- 提交：
  - 只提交到 `engineering/binary-delivery`（必要时按 issue 拆 commits）；**不得**提交/推送到 `main`；确认 `git rev-parse main`/`origin/main` 未动。
  - 不添加 `.github/workflows`/CI/签名/自动更新；不把临时混合脚本/旧包/临时凭据/测试夹具提交。
  - 检查 `git diff --check`、未跟踪文件、敏感信息；提交信息中文、范围清晰。
  - 按用户既有要求推送功能分支（`git push origin engineering/binary-delivery`）；不要强制推送/不改写历史；推送前核对远端、分支名、无 CI workflow 权限问题。
  - 人工验收环境：未明确要求时不触碰/不重置 `tmp/acceptance/feedstock-demo`；如用户要求同步，按既有 demo 部署流程在提交后同步并在 Comments/报告记录，注意它会重置数据。
- 最终向用户报告：变更摘要、删除项、关键契约/行为、测试/混合验证证据、未完成人工项、分支/远端状态、残留风险；附文件/计划路径。

## 验收

- 所有相关门禁通过或未运行项有明确原因；07 临时验证通过且清理；无临时测试资产/旧包/凭据入库。
- 工作树干净（除用户要求的验收环境/临时产物）；功能分支已提交/推送；`main` 未动。
- 验收记录/issue 状态与证据一致；文档当前状态无旧模型残留（历史例外）。

## Comments

## Comments

- **收尾提交**：包含本记录与工单状态的提交（基线 `c28d0d8`；其前为 01–07 合并与代码审查修复）。实现代码/测试基线为 `c28d0d8`（`merge: 合入代码审查修复`）；本提交仅追加 `docs/acceptance-record.md`、`spec` 状态与工单状态/Comments。
- **合并与复核**：01–07 全部合入 `engineering/binary-delivery`（`46683ed`）；对 `2b1b71d..46683ed` 做 Standards/Spec 双轴审查，Spec 无实质缺口；Standards 硬发现（E2E 工作根 `connector-data` 路径、`spec/mcp` 工作根环境变量/永不返回 `/data` 规则、agent CLI 配置校验复用 `config.Parse`、卸载 `<data>/skills` 文档口径）已由 fresh implementer 修复并合入（`c28d0d8`）；判断项（参数循环/数据组合/测试断言去重）记录为可选后续重构，未扩围。
- **门禁结果**（Linux 本机：Docker 29.7.2 / Compose v5.5.0 / OpenSSL 3.0.2 / Go 1.23.6 / Python 3.12 / Chrome；`git rev-parse main` = `origin/main` = `7afe3cb`，未动）：
  - `bash scripts/e2e.sh --with-gates` → **exit 0 全绿**：reset → dev-up → 后端 E2E **63/0**（32.8s）→ 连接器包构建/解压/临时工作根 `validate`+`ingest` 冒烟通过 → Web E2E **16/0**（288s）→ 日志敏感扫描 0 命中 → docs（80 Markdown/893 链接；README 91/120、AGENTS 100/180）、部署静态、Go 集成（`tests/center` 等）、contract-check（254 契约测试+向量）、embedding pytest（69 passed / 5 skipped：真实模型未缓存用例按设计跳过）、Web check（90 单测+typecheck+build）全部通过。
  - `bash scripts/e2e-installers.sh --center-port 9143 --connector-port 9647` → **exit 0**：5 个连接器分项脚本（中心 CA 信任/独立包/容器安装器/Windows 静态/包内容）通过；部署验证 **30/0**；敏感扫描 188 目标/16 已知秘密/5 类模式 0 命中；清理无残留、开发/人工验收/基线栈健康。默认 9644–9646 被本机其他进程占用，故用非保留端口 9647（MCP 9648）。
  - `bash scripts/e2e-offline-packages.sh` → **exit 0**：容器离线包 11 文件、`FEEDSTOCK_CONNECTOR_WORK_ROOT`/工作根（非 `/data`）、混合 `/data`+宿主路径 `ingest`/`.ingest-tmp`、MCP 5 工具/本地包络、agent `download`、CA、敏感扫描 102 目标与 agent 输出 21 段 0 命中；清理完成。
  - 包：Linux 独立包 **8 文件 / 5,844,499 B**、Windows zip **19 文件 / 6,009,615 B**、容器离线包 **11 文件 / 49,332,102 B**；`RELEASE-INFO` 记录 `0.2.0-c28d0d84a`/commit `c28d0d84ad01cc92169f94e4c6448aacea2a6f80`。
  - 其他：`go test ./src/internal/... ./src/cmd/...`、contract-check、check-docs、check-deploy-static、`git -c core.whitespace=cr-at-eol diff --check 2b1b71d..HEAD` 均通过。
- **临时混合验证**：ticket 07 已通过并清理（同机独立包+容器、同临时中心；MCP guide/root → 宿主机 agent CLI `validate`/`ingest` → MCP search/get；容器根为宿主数据目录而非 `/data`；缺 env 返回 `mcp.work_root_unavailable`；业务凭据/无效工作根脱敏符合预期）；临时脚本/夹具/日志未提交。
- **验收环境处理**：全量 E2E 按设计重置开发栈 `feedstock`；重置前确认其为上一阶段自动化 E2E 遗留测试数据并已备份至 `tmp/backup-pree2e-20261231/`（gitignored）；人工验收环境 `tmp/acceptance/feedstock-demo` 与基线栈未触碰；07 临时中心/实例/端口已清理。
- **未完成/人工项**：Windows 两二进制包实机安装/CA 信任/接入/取数及托盘/全局 CLI PATH/指针 ACL/卸载/旧 Node 同目录升级；Linux 真实 root/免密 sudo 系统信任成功路径；L5 真实业务语料检索验收；embedding 真实模型用例因缓存未命中跳过（核心逻辑由既有测试覆盖）；其余见 `docs/acceptance-record.md` 第 3 节。
- **分支/远端**：仅提交/推送 `engineering/binary-delivery`；`main`/`origin/main` 未动；无 `.github`/CI/签名/自动更新改动；不强推。
- **环境备注**：开发栈 `tmp/compose.env` 沿用上一阶段 `APP_COMMIT` 元数据（仅影响 `center --version` 显示），不影响当前源码构建/测试与离线包（包均使用当前 HEAD 提交）。
