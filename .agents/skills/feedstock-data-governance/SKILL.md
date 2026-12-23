---
name: feedstock-data-governance
description: 为 feedstock 接入或更新数据时使用：盘点并选择文件、编写项目/文件描述符（名称、摘要、标签、路径）、判定密级与 discoverability、排查描述符与请求中的凭据/敏感信息/原文样本、生成并校验含 content_hash 的 ingest-request、确认连接器与 PAT 属于数据所属账户、通过全局 CLI feedstock-connector 提交或更新全量快照、接入后检索验证，以及治理质量复核与提交前检查。不用于检索、申请授权或下载原文（检索与访问申请由本地 MCP 或中心 Web 提供，原文下载由全局 CLI `feedstock-connector download` 完成）。
---

# feedstock 数据治理与接入

本技能给出把数据接入 feedstock、更新全量快照和复核治理质量的执行顺序与完成条件。规则事实源是[数据治理规范](../../../docs/data-governance.md)；权限、审批、密级与取数规则以仓库 `docs/current.md` 为准，请求字段以 [ingest-request schema](../../../spec/schemas/ingest-request.json) 为准。本技能不复制规范长文，细节按指针查阅。

**贯穿全部步骤的硬约束**

- 首次接入必须由数据/项目所属账户完成：使用该账户的 PAT 和属于该账户的连接器；不得用管理员账号、共享服务账号或他人 PAT 代替。
- 每次提交项目的完整当前快照（`files` 非空）；请求中只出现 `schema_version`、`project`、`files` 及其允许字段。
- 描述符视为可公开阅读；凭据、私钥、ticket、未脱敏个人信息、原文样本、内部主机路径和测试/过程信息不进入描述符、请求、日志或报告。
- 权限、密级、审批与可见性由服务端裁决；不要通过改脚本、改请求字段或借用凭据绕过。不确定时按规范第 12 节找资源所有者确认。

## 运行环境与连接器（CLI-only）

本技能只通过 PATH 中的全局 CLI `feedstock-connector` 使用连接器；不读取、不复制、不修改连接器配置、PAT、CA 或实例数据，也不接触这些内容的位置：

- 只使用 `feedstock-connector status --json`、`feedstock-connector start`、`feedstock-connector ingest --request <ingest-request.json>`；其他选项以 `feedstock-connector --help`、`status --help`、`ingest --help` 为准。
- 使用前必须先确认 `feedstock-connector` 在 PATH 中（见第 6 步）；不存在时**停止**，提示用户先安装连接器（使用连接器安装包/安装器）并完成 `setup`。
- 实例未完成 `setup`、CLI 报实例或配置错误、或无法连接实例时**停止**，请用户先安装连接器、完成 `setup` 后再继续；不要自行安装连接器、生成配置、读取或索要 PAT/秘密，也不要绕过 CLI 直接调用连接器内部命令。
- 连接器配置、PAT、CA 与实例数据由 `feedstock-connector` 自行读取和管理；本技能不读取、不复制、不改写、不打印这些内容。

## 资源入口

- [数据治理规范](../../../docs/data-governance.md)：唯一事实源；首次接入按第 3 → 4 → 5 → 7 → 9 → 10.1 节执行。
- [提交前检查清单](references/commit-checklist.md)：提交前逐项执行并记录。
- [校验脚本](scripts/check_ingest_request.py)：只读、离线，校验字段形状、路径/标签/密级、`content_hash` 与本地文件一致性、疑似凭据。
- [示例请求](assets/ingest-request.example.json) 与 [示例说明](assets/README.md)：合成示例，在技能根目录运行校验脚本。
- 连接器命令与当前实例状态以 `feedstock-connector --help`、`feedstock-connector status --json` 为准；协议与实现见仓库 `docs/connector.md`（只读参考，技能不读取连接器配置或秘密）。

## 工作流

按顺序执行；每一步的“完成条件”满足后再进入下一步。更新、复核可跳到对应步骤，但提交前必须完成第 4、5、6 步。

### 1. 盘点并选择文件

先确认数据/项目所属账户、连接器主机和项目范围；更新已有项目时先确认 `owner`、首次绑定的原连接器与当前账号权限（所有者、管理员或项目级 `manage_grants`）。

- 按业务主题、受众和生命周期划分项目；项目名稳定、可被用户直接称呼，改名等价于新项目。
- 纳入需要被发现的业务资料；排除秘密文件、未脱敏个人信息、临时/测试/构建产物、来源不明文件。`files` 必须非空。
- 首次接入前确定项目最高密级：计划含 L2 文件就在首快照包含 L2 文件，因为 `project_max_classification` 首次固定后不能提高。
- 文件路径使用稳定、唯一的相对 POSIX 路径；不把版本/过程词、绝对路径或真实源位置写进 `path`。

完成条件：已列出文件清单、每个文件的密级与受众、项目 `owner`/连接器/是否更新；归属、是否纳入和敏感度等不确定项已按规范第 12 节与资源所有者确认。

### 2. 编写项目与文件描述符

- 项目名：稳定业务主题名。摘要 1–3 句，覆盖主题、对象/范围、别名/同义说法与典型查询意图；标签 2–8 个（本机接入最多 10 个）短别名，并让别名在摘要中自然出现。
- 文件摘要 1–2 句，写清主题、关键对象和典型用途；与 `path` 互补，核心信息放在前 200 个 rune 内。
- 只描述“是什么、覆盖什么、能回答什么问题”；不写测试/过程信息、权限声明、秘密、个人信息、原文样本或关键词堆砌。

完成条件：名称、项目摘要、标签、文件路径、文件摘要齐全；以非所有者视角阅读时，描述符可以安全公开，且能回答“这大概能搜什么问题”。

### 3. 敏感信息、密级与可见性检查

- 扫描项目名、摘要、标签、文件路径、文件摘要与待生成请求：`fspat_`、`fsc_` 等凭据形态、密码、私钥、ticket、未脱敏个人信息、原文样本、内部主机/绝对路径、测试或过程词。
- 选择密级：任何可见用户可直接取原文用 `L1`；需要所有者审批或限定人员/期限用 `L2`。新路径省略密级按 `L2`；已有路径密级不可修改；出现 L3/L4 会整次拒绝。
- 规划 discoverability：接入请求不能设置；新项目/新文件默认 `public`。需要 `restricted`/`hidden` 时，由所有者/管理员在接入后立即更新；不能接受短暂 `public` 窗口的内容，先与所有者确认接入方式。
- 发现秘密或敏感信息已进入描述符/请求/日志：立即停止扩散；凭据先撤销/轮换；按规范第 6.2 节修正描述符、隐藏/移除文件并报告所有者与管理员。

完成条件：描述符与请求中无敏感内容；每个文件有 L1/L2 判定与理由；discoverability 计划明确；已发现的敏感问题已按第 6.2 节处理。

### 4. 生成并校验接入请求

在连接器主机上，对最终源文件字节计算 SHA-256（64 位小写十六进制）；hash 后不再修改文件。

- 按 schema 写请求：`schema_version:"1"`、`project{name,summary,tags}`、`files[{path,local_disk_path,summary,content_hash,classification?}]`；不要加入未知字段。
- `local_disk_path` 位于连接器主机（独立包/Windows 使用绝对路径；容器安装形态由控制入口按当前工作目录解析相对路径，并把宿主普通可读文件复制到任务临时目录、改写请求后提交，不挂载宿主源文件；请求文件也放在连接器主机可读位置），不提交中心；请求中不含 PAT、连接器凭据、私钥或 ticket。
- 运行 `python3 scripts/check_ingest_request.py <request.json>`（在技能根目录可直接运行；相对 `local_disk_path` 按执行命令时的当前工作目录解析，仅用于本地示例自检；真实接入使用连接器主机上的可读路径，独立包/Windows 建议使用绝对路径；示例见 [示例说明](assets/README.md)）。通过时输出 `[OK]` 且退出码 0；失败按提示修正后重跑。
- 可选：本机装有 Python `jsonschema` 时，用 `python3 -m jsonschema -i <request.json> <schema路径>` 按 [ingest-request schema](../../../spec/schemas/ingest-request.json) 再校验结构。

完成条件：校验脚本退出码 0；[提交前检查清单](references/commit-checklist.md) 已逐项确认；请求是完整当前快照，且 hash 对应最终文件。

### 5. 确认连接器、PAT 归属与在线

- 首次接入：连接器与 PAT 均须属于数据/项目所属账户。由用户以该账户完成 `feedstock-connector setup`，创建或复用连接器、PAT 与 TLS 配置；`setup` 复用已有连接器时会强制校验其 owner 与登录账户一致，不一致即拒绝继续。不得用管理员/共享服务账号/他人 PAT 首次接入；直接调用 API/`ingest` 同样使用数据/项目所属账户的 PAT，不提供跨账户代接入。
- 当前限制：中心 `/connector/ingest` 不额外做服务端“连接器 owner == PAT 所属用户”校验；首次接入的 owner 归属由上述流程与 `setup` 校验保证。接入后核对项目 `owner`，不符合时停止后续治理并按规范第 12 节确认归属。
- 更新已有项目：所有者、管理员或项目级 `manage_grants` 可重新接入；必须使用首次绑定的原连接器；管理员代为更新不转移 owner；文件级 `manage_grants` 不能替换项目快照。
- 连接器配置、PAT 与 CA 由 `feedstock-connector` 自行读取和管理；本技能不读取、不复制、不打印这些内容，也不把它们写进命令参数、请求 JSON、日志或报告。
- 连接器已启动且 `feedstock-connector status --json` 显示 `online=true`（最近 1 分钟有心跳）；中心可达且 TLS 可信；`storage_dir` 可写；同一项目不并发接入；`ingest` 在连接器主机本机执行。

完成条件：已确认 PAT 所属账户与连接器 owner 正确、当前账号有更新权限、连接器在线、TLS 与请求秘密检查通过。

### 6. 用连接器提交或更新

本技能不安装连接器、不生成配置、不运行 `setup`。先确认 `feedstock-connector` 在 PATH 中（Linux/macOS/WSL 用 `command -v feedstock-connector`，Windows PowerShell 用 `Get-Command feedstock-connector`）；不存在时**停止**，提示用户先安装连接器并完成 `setup`。

```bash
command -v feedstock-connector          # 不存在则停止，提示用户先安装连接器并完成 setup
feedstock-connector status --json
feedstock-connector start               # 仅当 process_state 不是 running 时执行
feedstock-connector ingest --request <ingest-request.json>
```

- `status --json`：只检查 `install_kind`、`process_state`（`running|stopped|unknown`）与 `online`（`true|false|unknown`）等状态字段；`online=true` 表示最近 1 分钟有心跳。输出中的路径类字段不记录、不展示、不写入报告。
- 若 `status` 失败（CLI 报实例无效、未完成 `setup` 或配置不可用）：**停止**，把 CLI 的错误与下一步提示转告用户，请用户先安装连接器并完成 `setup`；不要自行查找配置、PAT 或 CA，也不要绕过 CLI。
- 若 `process_state` 不是 `running`：执行 `feedstock-connector start`，然后有限轮询 `feedstock-connector status --json`（例如每 2 秒一次，最多约 30 秒），直到 `process_state=running` 且 `online=true`；仍不可用则停止，把 CLI 输出与下一步提示转告用户，不要自行重启宿主服务或读取配置。
- 实例就绪后执行 `feedstock-connector ingest --request <ingest-request.json>`；请求文件放在连接器主机可读位置，`local_disk_path` 使用连接器主机上的路径（独立包/Windows 为绝对路径；容器安装形态按当前工作目录解析并由控制入口复制到任务临时目录、改写请求后提交）。
- 只使用 CLI 的 `status`/`start`/`ingest` 公共命令；不要指定配置文件，不要传入 PAT、连接器凭据、私钥或任何文件位置，不要直接运行连接器内部命令，也不要自行写连接器配置。
- 读取 stdout 单行结果：`status`（`created`/`updated`/`unchanged`）、`project_id`、`snapshot_hash`。首次接入应为 `created`，项目 `owner` 即当前 PAT 用户；`unchanged` 不是错误；`updated` 核对是否符合预期。
- 退出码 `1` 时读取 stderr 的 problem 的 `code`、`errors`、`request_id`，按第 8 步与规范第 8.2 节处理；退出码 `2` 为用法、实例或配置问题，按 CLI 给出的错误和下一步命令处理；不要把 problem 原文或凭据贴到公开 issue。
- 需要 `restricted`/`hidden` 时，接入成功后立即由所有者/管理员通过 Web 或更新接口设置，不依赖接入请求。

完成条件：退出码 0；`status`、`project_id` 符合预期；项目 owner 正确；discoverability 已按计划处理，或已确认后续由谁处理。

### 7. 用检索结果验证

接入成功只表示快照已保存，还要验证“能被找到”和“访问状态符合预期”：

- 查看项目详情（Web、`POST /api/v1/projects/detail`，或已配置 MCP 时用 `feedstock_get_project`）：核对 `owner`、`project_max_classification`、`connector_online`、文件列表、`classification`、`discoverability`、`access_status`。
- 用项目名、每个标签/别名、2–4 个典型用户意图、至少一个路径/文件名查询，以及 1–2 个无关反例查询验证命中与排序；项目级命中时 `matched_files` 为空是正常现象。
- 以非所有者视角核对访问状态：`public` + L1 为 `direct`；`public` + L2 无授权为 `requestable`；`restricted` 无授权不可见；`hidden` 不可见且不能取数；连接器离线时项目可检索但不能取数。
- 以非所有者视角复核卡片、详情与 `snippet`，确认摘要/标签/路径无秘密、个人信息或原文样本。

完成条件：项目 owner 正确；名称/标签/典型意图与反例结果符合预期；访问状态与密级/discoverability 计划一致；描述符复核通过。未命中时先核对描述符覆盖，不要为单条查询堆关键词或私改检索默认参数。

### 8. 失败处理、后续更新与复核

- 实例/CLI 问题：`feedstock-connector` 不存在、实例未完成 `setup`、配置不可用或 CLI 返回用法/实例错误时停止，按 CLI 给出的错误和下一步命令处理，请用户先安装连接器并完成 `setup`；不要自行查找配置、PAT 或 CA，也不要直接调用连接器内部命令。
- 幂等与重试：`unchanged` 视为成功；`409 connector.conflict` 等 `Retry-After` 后原样重试；`503`、网络中断或超时后原样重试同一请求（快照 hash 负责幂等）；`422` 类（`validation.failed`、`ingest.*`、`version.unsupported`）不要盲目重试，修正后重新提交完整快照；`401` 确认使用数据所属账户的有效 PAT 与正确连接器凭据，不借用他人 PAT；`403` 核对归属与权限；`409 connector.offline` 先恢复连接器并等待在线。完整对照见规范第 8.2 节。
- 更新：每次提交完整当前文件列表；保留未变文件的 `path`；修改内容更新 `content_hash`；移除文件即从完整快照省略（只隐藏，不删除历史与授权）；恢复文件重新加入同一 `path`；改项目摘要/标签或文件摘要可走更新接口或完整快照；改名/移动等价于新文件；不能原地修改已有文件密级或项目最高密级，需要变化时按规范第 5.1 节另建项目并隐藏原文件；项目整体下线用 `hidden`，不能提交空快照。
- 复核：按规范第 10.3 节在首次接入后、重要变更后与定期复核描述符、密级、discoverability、授权与检索质量；需要新密级/新角色/新审批/删除/字段级脱敏等当前不支持能力时，按规范第 12 节找项目负责人，不在技能、脚本或请求中自行实现。

完成条件：失败已按错误码归类并修正；更新/复核后重新执行第 7 步验证；需要升级的事项已交给资源所有者/项目负责人并留下脱敏结论。
