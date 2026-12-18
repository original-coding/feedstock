Status: done
Type: task
Area: agent-access
Blocked by: none
Write scope: `docs/data-governance.md`, `docs/design/semantic-recall.md`（仅写作规范段与指向）

# 05 数据治理规范文档

## 背景

当前只有 `docs/design/semantic-recall.md` 第 2.2 节“摘要与标签写作规范”，不足以指导数据提供方和 agent 完整准备可检索、可治理的数据；该段还混在检索设计文档中，容易重复维护。需要一份独立的数据治理规范，并与既有业务规则保持一致。

## 范围

新增 `docs/data-governance.md`，至少覆盖：

- 目的、适用范围与与 `docs/current.md` 的关系（冲突时以业务规则为准；规范不新增权限/角色/审批规则）；
- 治理对象：项目/文件描述符、目录与文件选择、原文留在源域的最小披露边界；
- 项目划分、名称、标签、文件路径/命名、目录结构约定；
- 摘要（项目/文件）写作要求：主题、对象、别名/同义说法、典型查询意图、长度、避免测试信息/秘密；
- 密级 L1/L2 与 discoverability public/restricted/hidden 的选择与默认规则（引用现有业务规则，不重定义）；
- 敏感信息、凭据、个人信息、原文样本的排除/脱敏边界和发现后的处理；
- 全量快照接入、文件内容/摘要变更、文件移除/恢复、幂等重试和失败重试的语义；
- 接入前检查清单：hash、路径、密级、摘要、标签、空列表、L3/L4、权限、连接器在线等；
- 接入后验证（检索、访问状态）和评测/复核流程；
- 正反例、反模式和“不确定时找资源所有者确认”的升级路径。

同时把 `docs/design/semantic-recall.md` 第 2.2 节收敛为指向新规范，保留必要的技术性引用即可，保证单一事实源。不要编辑 `docs/README.md`、根 `README.md`、`AGENTS.md` 等共享索引。

## 验收

- 文档可以作为数据提供方和 agent 的独立治理规范使用；所有命令/字段引用与仓库当前实现一致。
- 不引入未经确认的新业务规则；没有把摘要写作或检索排序规则写成权限/审批规则的替代品。
- 没有敏感信息示例、真实凭据或环境专属路径；遵守 `scripts/check-docs.sh` 的当前状态文档约定。
- 新的规范成为唯一写作规范来源，设计文档不再保留重复的长段说明。

## 验证

- 人工按规范走查一个演示项目（如 `招聘面试题库`）的描述符，确认检查清单可执行。
- 更新后运行 `bash scripts/check-docs.sh` 的相关链接/状态检查（共享索引由任务 19 接入，若临时链接失效需在本任务内修复）。


## Comments

- 分支：`t05-datagov`
- 提交：`74b8c23`（`docs: 新增数据治理规范并收敛摘要写作规范指针`）
- 验证结果：
  - `bash scripts/check-docs.sh` 通过（63 个 Markdown、364 条相对链接；README/AGENTS 预算通过）；`git diff --check` 通过。
  - 按第 9 节清单走查 `scripts/seed-demo.py` 的 `招聘面试题库`：从演示定义生成 2 个源文件并组装请求；附录 A 自检脚本（从文档提取）返回 `[OK]`，两文件 `content_hash` 与本地字节一致；`python3 -m jsonschema -i ... spec/schemas/ingest-request.json` 通过；`tests/semantic-recall/queries-demo.json` 中 6 条相关查询的 `expected` 均为 `招聘面试题库`；访问状态（所有者 `owner`；普通用户 L1 `direct`、L2 `requestable`、项目汇总 `partial`）对照 `src/core/policy` 与演示自检断言。未启动/重置开发栈或人工验收环境。
- 关键决策：
  - `docs/data-governance.md` 作为唯一治理与写作规范；明确冲突以 `docs/current.md` 为准，不新增权限、角色或审批；治理复核不替代现有授权/审批。
  - 关键口径与实现对齐：`ingest-request.json` 字段/约束；`content_hash` 为文件原始字节 SHA-256（小写）；`snapshot_hash` 由连接器计算、中心重算（本机请求不含该字段）；`project_max_classification` 首快照固定；接入不能设置/修改 discoverability，新项目/新文件默认 public（含接入到修改前的短暂 public 窗口）；`hidden` 阻断非所有者原文（含管理员与既有效授权）且不是删除；全量快照、移除/恢复、幂等与重试按第 8 节。
  - 接入流程同时覆盖 `setup`（按 spec 6.3：数据所属账户登录、创建/复用连接器与 PAT、CA 指纹核对、部署 CA/已有证书、`0600` 配置与 PAT 文件；具体参数以安装包文档与 `setup --help` 为准，未写死未实现选项名）与 `ingest`/已有凭据路径；明确首次接入必须使用数据/项目所属账户 PAT，不得用管理员或共享服务账号代替。
  - `docs/design/semantic-recall.md` 第 2.2 节收敛为指向 `docs/data-governance.md` 的简短指针与最小技术事实；未改该节之外内容。
- 给 06 的要点：
  - `feedstock-data-governance` skill 以 `docs/data-governance.md` 为单一事实源，按第 9 节清单与第 10 节验证执行；可复用/迁移附录 A 的 `check_ingest_request.py`（只读；不检查项目最高密级、权限、连接器在线）。
  - `setup`/`ingest` 参数不要另造，以连接器包 `--help` 与安装文档为准；skill 必须强调首次接入使用数据所属账户 PAT、连接器归属一致、不得用共享服务账号。
  - 不要将规范长文复制进 SKILL；按需引用/打包。
- 给 10 的要点：
  - 第 2.2 节保持指针；若任务 08/09 改变通道/词法/文本组成，只更新该节最小技术事实，不回填长文。
  - 规范中的检索机制描述尽量保持高层并指向设计/实现/评测文档；若评测脚本选项/命令或默认参数名称在 07/09/10 中变化，请核对 `docs/data-governance.md` 第 10.2 节引用（`--queries`、`--no-sweep`、`--bootstrap`、`--json-out`、`rrf_k` 等）并同步或在任务 19 统一处理。
  - 演示走查引用 `tests/semantic-recall/queries-demo.json` 与 `scripts/seed-demo.py`；请保持引用可用。
- 遗留/风险：
  - `setup`、`ingest` PAT 文件选项与安装包文档由任务 15/16 交付；任务 16/19 需核对最终选项名与安装文档路径，并由任务 19 将 `docs/data-governance.md` 接入共享索引（本任务未改 `docs/README.md` 等共享索引）。
  - 若检索通道/评测命令变化，按给 10 的要点同步；本任务未改检索实现、默认参数或业务规则。
  - 未做 L5 真实业务语料验收；演示走查为合成数据 + 脚本/静态校验，未启动实栈。
