Status: ready-for-agent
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
