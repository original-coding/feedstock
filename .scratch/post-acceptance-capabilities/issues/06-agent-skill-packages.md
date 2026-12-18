Status: ready-for-agent
Type: task
Area: agent-access
Blocked by: 01, 05
Write scope: `.agents/skills/**`, `scripts/package-skills.sh`

# 06 Agent SKILL 资源包与打包

## 背景

除 MCP 外，需要可复用、可分发的 agent 技能资源：一个指导数据治理/接入，一个指导检索/申请/下载。技能必须能被 agent 自主触发，内容可维护，并能打成独立包分发。

## 范围

- 在 `.agents/skills/feedstock-data-governance/` 创建 model-invoked skill：
  - `SKILL.md` 带规范 frontmatter（`name`、`description`；description 写清“准备/更新项目描述符、接入数据、检查治理质量”等触发分支）；
  - 工作流：盘点和选择文件 → 写项目/文件描述符 → 敏感信息与密级检查 → 生成/校验接入请求（含 hash）→ **确认连接器/PAT 属于项目数据所属账户** → 用连接器 setup/ingest 提交 → 用检索结果验证 → 处理失败/更新；不得用共享服务账号代替数据所有者完成首次接入；
  - 引用任务 05 的规范作为单一事实源；不为每个细节在 skill 中重复长文；
  - 提供必要的 assets（如 `ingest-request` 示例）和可通过终端执行的检查/辅助脚本；脚本须跨平台、写明前置条件，不能依赖真实凭据。
- 在 `.agents/skills/feedstock-retrieval/` 创建 model-invoked skill：
  - 工作流：先通过 MCP 检索 → 看项目详情/访问状态 → 需要时申请授权（view/fetch_raw）→ 有权限后下载并校验 hash → 报告来源/时效/访问限制；
  - 引用任务 01 的 MCP 工具契约；不复制工具 schema 全文，必要时给示例；
  - 明确失败/待审批/连接器离线的处理，不绕过服务端权限。
- 新增 `scripts/package-skills.sh`：把 skill 目录打成可分发压缩包（zip/tar.gz），把任务 05 的治理规范复制进数据治理包（若包需要自包含），输出到 `tmp/skill-packages/`，校验包结构与无 secret、无环境专属路径。
- 不修改 `docs/README.md`/`README.md`/`AGENTS.md` 等共享索引；任务 19 接入。

## 验收

- 两个 skill 都有有效 frontmatter、清晰的触发描述、步骤完成条件和按需披露的 references/scripts/assets；agent 不需要读整份仓库就能按步骤执行。
- 数据治理 skill 与任务 05 的规范一致；检索 skill 与任务 01 的工具名/参数一致。
- 包可重复构建，解压后结构完整；示例和脚本不包含真实凭据、原文或本机绝对路径。
- 至少用静态检查/加载检查证明 frontmatter 可被 skill 发现；如有辅助脚本，至少有一个固定输入用例验证其输出符合 `spec/schemas/ingest-request.json` 的形状（不要求实际调用中心）。

## 验证

- 运行 `bash scripts/package-skills.sh`；检查两个压缩包内容；对 skill 的 `SKILL.md` 做 frontmatter/相对链接检查。若运行环境有 agent skill 加载器，完成一次加载冒烟，并记录结果。
