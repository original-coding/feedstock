# T10 验收记录与文档收口

> Status: ready-for-agent
> Blocked by: 07
> Branch: `t10-acceptance-docs`（worktree `.worktrees/10-acceptance-docs`，从**集成分支当前 tip**创建）
> 写入范围：`docs/acceptance-record.md`、`README.md`（命令与入口）、`docs/design/worktrees.md`（记录实际分支/worktree 模式）、`docs/design/acceptance.md`（如需补充验收范围说明）、`docs/current.md` 不改；`AGENTS.md`（即 README）命令区更新。不改业务实现。

## 背景与指针

- 事实源：`docs/current.md`、`docs/design/acceptance.md`、`spec/`、`notes/implementation.md`、各 ticket Comments、`scripts/e2e.sh` 输出、`scripts/contract-check.sh` 输出、`code-review` 结果。
- 目标：让用户能按文档在本机复现验收，并清楚本次验收做了什么、没做什么。

## 交付物

1. `docs/acceptance-record.md`：
   - 日期/版本或提交、环境（Linux/WSL、Docker/Compose、Go/Node/Python/模型版本）、夹具标识（合成数据）、本次运行范围（全量验收）。
   - 命令与结果摘要（通过/失败数、耗时；不贴秘密/原文/凭据）。
   - 按 `docs/design/acceptance.md` 4.1 与 `docs/current.md` 章节逐项列出证据（检索、取数、越权审计、账户管理、组/矩阵、资源模型、接入、连接器、发现、授权审批、管理界面、审计、主链路、Web 关键流程、日志扫描、连接器打包）。
   - 未完成/延后项：真实业务语料验收（L5 领域验收未完成）、Windows/macOS 连接器验证、Edge 人工验收、备份恢复/登录锁定等范围外项；说明不宣称领域检索验收通过。
   - 复现步骤：`bash scripts/e2e.sh` 等。
2. `README.md`（AGENTS.md 指向它）更新“命令与验证”：
   - 本地验收：`scripts/dev-up.sh`、`scripts/e2e.sh`、`scripts/e2e-backend.sh`、`scripts/contract-check.sh`、`go test ./...`、连接器/embedding/Web 测试、`scripts/dev-down.sh`；前置环境与 `tmp/toolchain/env.sh`（若仅本机开发环境需要）说明；镜像/代理参数；文档索引（deployment/connector/embedding/web/acceptance-record）。
   - 更新“目标布局”为实际落地结构（如 `src/cmd/center`、`src/surfaces/http`、`src/embedding`、`web/`、`docker/`、`scripts/`、`tests/`）；保持与原布局一致或说明调整。
3. `docs/design/worktrees.md`：记录本次实际采用的集成分支 + 每 ticket worktree/PR-less 合并方式，清理后更新“当前已创建的 worktree”状态（不再声称 6 个系统 worktree 都在使用）；保留规则说明。
4. 如实现文档分散，补 `docs/README`/索引链接（deployment、connector、embedding、web、acceptance-record、embedding-eval）。
5. Comments：分支/提交、文档检查结果、验收记录摘要、任何例外。

## 验收

- 文档与实际命令、路径、配置一致（逐条命令可复制执行；至少由 T10 实际复跑 `scripts/e2e.sh` 或引用 T07 刚跑过的结果并确认无漂移）。
- 验收记录覆盖 `acceptance.md` 4.1 全部条目与未完成项声明。
- README 的命令区可让新环境按步骤跑起来；不包含秘密。

## 完成后

- 更新 ticket `Status: done`；lead 汇总最终交付。
