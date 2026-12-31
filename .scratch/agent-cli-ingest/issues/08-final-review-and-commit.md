Status: ready-for-agent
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

（实施后追加：最终 commit、门禁结果、混合验证摘要、人工项、分支/远端、验收环境处理、遗留。）
