# MVP 实施任务图

- spec：`spec.md`
- 实现约定：`notes/implementation.md`（所有 implementer 必读）
- ticket：`tickets/NN-<slug>.md`（一票一文件）
- 集成分支：`integration/mvp-v1`
- worktree：`.worktrees/<NN>-<slug>`，分支 `t<NN>-<slug>`

## 状态约定

- `Status: ready-for-agent`：规格完整，可领取。
- `Status: in-progress`：实现中。
- `Status: done`：完成并合入集成分支（Comments 记录分支、提交、测试结果、遗留）。
- `Blocked by: NN, NN`：所列 ticket 全部 done 且合并后才可开始。

## 阻塞关系

| Ticket | 内容 | Blocked by | Owner |
| --- | --- | --- | --- |
| 01 | 契约补充、生成物与契约测试 | — | T01 implementer |
| 02 | Embedding 推理服务 | — | T02 implementer |
| 03 | 连接器（TypeScript/Node） | — | T03 implementer |
| 04 | 中心基础（账户/鉴权/组/连接器/审计/策略/HTTP） | — | T04 implementer |
| 05 | 中心目录、接入、嵌入索引与检索 | 04 | T05 implementer |
| 06 | 中心授权、审批、ticket 与后台过期 | 04 | T06 implementer |
| 07 | 集成加固与代码评审修复 | 02,03,04,05,06,08,09 | T07 implementer |
| 08 | Web 管理与发现界面 | —（端到端待栈） | T08 implementer |
| 09 | 平台：Compose、证书、本地验证与后端 E2E | —（完整运行待实现合入） | T09 implementer |
| 10 | 验收记录与文档收口 | 07 | T10 implementer |
| 11 | 代码评审复核遗留修复（验收证据/日志扫描/部署细节） | 07, 10 | T11 implementer |
| 12 | 演示环境与示例数据（后台界面演示） | 07, 10 | T12 implementer |
| 13 | 仓库跟踪固定测试 CA（安装一次，长期有效） | 12 | T13 implementer |
| 14 | Windows 演示接入：CA 信任自动化、WSL 连通性检查与错误提示 | 13 | T14 implementer |
| 17 | 独立演示部署：指定目录一键部署、与开发环节解耦 | 14 | T17 implementer |
| 18 | 独立演示单脚本 CLI：help 给出地址/账号，子命令与参数统一 | 17 | T18 implementer |
| 19 | 独立演示 info 子命令：单独输出访问地址与演示账号 | 18 | T19 implementer |
| 20 | 检索修正：项目名称/标签纳入检索文本 + 默认语义阈值校准 0.60 | 19 | T20 implementer |
| 21 | 语义检索召回率评测：查询集 + 评测脚本 + 阈值回调 0.50 | 20 | T21 implementer |
| 22 | 语义召回重构：描述符摘要多向量 + 元数据优先加权 RRF（已实现，main@9ba374a） | 21 | T22 implementer |
| 23 | 组成员添加：可搜索候选用户下拉（名称/用户名/用户 ID，无匹配回退全部；管理员与组 owner 统一） | 22 | T23 implementer |
| 24 | 审计展示：操作者用户名 + 用户组资源组名（查询期补充，不存名称快照） | 23 | T24 implementer |
| 25 | 审计时间精确到秒（`YYYY-MM-DD HH:mm:ss`） | 24 | T25 implementer |
| 26 | 文档入口分层与文档门禁（retro：README 60 行 / AGENTS 独立入口 / check-docs 接入 E2E） | 25 | T26 implementer |
| 27 | 测试验收与前后端迭代 Playbook（可复用方法沉淀） | 26 | T27 implementer |
| 28 | Agent 全流程参与的全栈项目落地方法论（通用、与具体项目无关；取代 T27 的实例版） | 27 | T28 implementer |
| 29 | 审计来源网络信息（TCP 对端 IP/端口，不信任转发头；`network.ip/port`） | 28 | T29 implementer |
| 30 | 审计来源网络仅保留 IP（移除端口采集/存储/展示，不信任转发头） | 29 | T30 implementer |

## 合并规则

- 每个 implementer 在自己的 worktree/分支完成并自测后，交 lead；由 lead 指派 fresh merger subagent 合入 `integration/mvp-v1`（保留历史，不 squash；冲突由 merger 解决并复跑相关测试）。
- 合并后更新本任务图对应 ticket 状态（实现者已在分支更新，随合并进入集成分支）。
- lead 负责维护 frontier：T04 合并后立即启动 T05、T06。
