# 提交前检查清单

用于 `feedstock-data-governance` 提交前逐项核对与记录。完整规则与反例以[数据治理规范](../../../../docs/data-governance.md)第 9 节为准；本清单是执行形式，不替代规范、连接器或中心校验。在连接器主机、以数据/项目所属账户执行；任一项不能确认时先停下，按规范第 12 节找资源所有者/管理员确认。

## A. 账户、归属与连接器

- [ ] 首次接入：PAT 属于数据/项目所属账户，连接器也属于该账户；未使用管理员账号、共享服务账号或他人 PAT；复用已有连接器时已确认 `setup` 的 owner 校验通过（中心 `/connector/ingest` 不做服务端 owner==PAT 校验）。
- [ ] 更新已有项目：当前账号是所有者、管理员或项目级 `manage_grants`；使用首次绑定的原连接器；文件级管理权未用于替换项目快照。
- [ ] 当前实例已完成 `setup`：`feedstock-connector status --json` 正常返回，`process_state=running` 且 `online=true`（最近 1 分钟有心跳）；`storage_dir` 可写、空间足够；同一项目没有并发接入。
- [ ] `ingest` 在连接器主机本机执行（回环调用）；未通过代理或远程主机调用。
- [ ] 连接器配置、PAT 与 CA 由 `feedstock-connector` 自行读取和管理；本技能不读取、不复制、不打印，也不把它们写进请求 JSON、命令参数、仓库、日志或截图；发现泄露立即撤销/轮换。
- [ ] CLI 不存在或 `status --json` 显示实例未完成 `setup` 时已停止，并请用户先安装连接器、完成 `setup`；未自行安装连接器、生成配置或绕过 CLI。

## B. 文件、路径与完整快照

- [ ] 文件均属同一业务主题与受众；已排除秘密文件、未脱敏个人信息、临时/测试/构建产物、来源不明文件。
- [ ] 本次 `files` 是项目的完整当前快照（非空）；移除文件时保留其余文件；未用空列表清空项目；项目整体下线改用 `hidden`。
- [ ] 每个 `path` 是相对 POSIX 路径：无前导/尾随 `/`、无空段、`.`、`..` 或 NUL；同快照唯一；语义清晰、稳定；未用版本/过程词。
- [ ] 未变文件保持原 `path`；改内容只更新 `content_hash`；未把改名/移动当作更新；确需新文件时按新文件处理并说明理由。
- [ ] `local_disk_path` 位于连接器主机（独立包/Windows 使用绝对路径；容器安装形态按当前工作目录解析相对路径，并由控制入口复制宿主普通可读文件到任务临时目录、改写请求后提交），在连接器主机存在、可读，且指向最终源文件（不提交中心）。

## C. 描述符与敏感信息

- [ ] 项目名稳定、可被用户直接称呼；项目摘要覆盖主题、对象/范围、别名/同义说法与典型查询意图；标签 2–8 个（最多 10 个），短别名同时出现在摘要中。
- [ ] 文件摘要 1–2 句，写清主题、关键对象与典型用途；与路径互补，核心信息在前 200 个 rune 内；多文件摘要可区分。
- [ ] 名称、摘要、标签、路径中不含：凭据、私钥、ticket、未脱敏个人信息、原文样本、内部主机/绝对路径、测试/过程/占位信息、权限说明或关键词堆砌。
- [ ] 已用非所有者视角阅读描述符与 `snippet`，确认可安全公开。
- [ ] 已执行凭据形态扫描（在连接器主机，针对最终请求文件；只打印结论，不打印匹配内容）：

  ```bash
  if grep -qE 'fspat_|fsc_|BEGIN [A-Z ]*PRIVATE KEY' <ingest-request.json>; then
    echo "发现疑似凭据形态：停止提交并按规范第 6.2 节处理"
  else
    echo "未发现凭据形态"
  fi
  ```

  发现疑似凭据时不要提交；按规范第 6.2 节处理（凭据先撤销/轮换，不把匹配值写入 issue、聊天或报告）。

## D. 密级与 discoverability

- [ ] 每个文件已明确 `L1` 或 `L2`，并记录选择理由；无 L3/L4/未知值。
- [ ] 已有路径未试图修改密级；新文件密级不超过项目最高密级；首快照已包含项目未来需要的最高密级文件。
- [ ] 已规划 discoverability：`public` / `restricted` / `hidden` 分别由谁在何时设置；接受新项目/新文件默认 `public` 的短暂窗口，或先与所有者确认接入方式。
- [ ] 接入后需要限制的，由所有者/管理员立即通过 Web 或 `projects/update`、`files/update` 设置；未依赖接入请求设置 discoverability。

## E. 请求结构与校验

- [ ] 请求只含 `schema_version`（字符串 `"1"`）、`project{name,summary,tags}`、`files[{path,local_disk_path,summary,content_hash,classification?}]`；无未知字段。
- [ ] 每个 `content_hash` 是对最终文件字节计算的 64 位小写 SHA-256；hash 后文件未再修改。计算示例：

  ```bash
  # Linux / WSL
  sha256sum "<源目录>/面试/题库.md"
  # macOS（无 sha256sum 时）
  shasum -a 256 "<源目录>/面试/题库.md"
  ```

  ```powershell
  # Windows PowerShell：Get-FileHash 默认大写，转小写
  (Get-FileHash -Algorithm SHA256 "<源目录>\面试\题库.md").Hash.ToLower()
  ```

- [ ] 运行[校验脚本](../scripts/check_ingest_request.py)并退出码 0（需 Python 3.8+，仅标准库，只读不联网）：

  ```bash
  python3 scripts/check_ingest_request.py <ingest-request.json>
  ```

  - `local_disk_path` 应使用连接器主机上的可读路径；独立包/Windows 建议使用绝对路径，示例中的相对路径仅用于技能根目录自检。容器安装形态由控制入口按当前工作目录解析相对路径，并复制宿主普通可读文件到任务临时目录、改写请求后提交。
  - 固定示例回归（在技能根目录执行）：`python3 scripts/check_ingest_request.py assets/ingest-request.example.json`。
  - 脚本不检查项目历史密级、归属权限、连接器在线与 discoverability，仍需人工确认。

- [ ] 可选结构复核：本机有 Python `jsonschema` 时，用[ingest-request schema](../../../../spec/schemas/ingest-request.json)（包内为 `references/ingest-request.schema.json`）再校验：

  ```bash
  python3 -m jsonschema -i <ingest-request.json> <ingest-request.schema.json路径>
  ```

- [ ] 请求文件、终端输出与生成的报告中没有 PAT、连接器凭据、私钥、ticket 或原文。

## F. 提交与结果

- [ ] 首次接入已由用户以数据所属账户完成 `feedstock-connector setup`（或已有可用连接器配置）；`setup` 未打印/保存用户密码。
- [ ] 先确认 PATH 中有 `feedstock-connector`，再按顺序执行（不指定配置文件，不传入 PAT、连接器凭据或文件位置）：

  ```bash
  command -v feedstock-connector          # 不存在则停止，并请用户先安装连接器、完成 setup
  feedstock-connector status --json
  feedstock-connector start               # 仅当 process_state 不是 running 时执行
  feedstock-connector ingest --request <ingest-request.json>
  ```

  - `status --json` 只读取 `process_state`/`online` 等状态字段；路径类字段不记录、不展示、不写入报告。
  - 若 CLI 报实例未完成 `setup`、配置不可用或用法错误，停止并请用户先安装连接器、完成 `setup`；不绕过 CLI，不直接运行连接器内部命令。

- [ ] 退出码 `0`；stdout 单行结果含 `status`、`project_id`、`snapshot_hash`。首次接入为 `created`；`unchanged` 视为成功；`updated` 符合预期。
- [ ] 已核对 `owner` 为数据/项目所属账户；不是预期 owner 时停止后续治理并按规范第 12 节确认归属。
- [ ] 需要 `restricted`/`hidden` 的，接入后已由所有者/管理员立即更新并复核生效。

## G. 接入后验证

- [ ] 项目详情：`owner`、`project_max_classification`、`connector_online`、文件列表、`classification`、`discoverability`、`access_status` 符合预期。
- [ ] 检索：项目名、每个标签/别名、2–4 个典型用户意图、至少一个路径/文件名查询能命中；1–2 个无关反例未命中或排序合理。
- [ ] 访问状态（非所有者视角）：`public` + L1 为 `direct`；`public` + L2 无授权为 `requestable`；`restricted` 无授权不可见；`hidden` 不可见且不能取数；连接器离线时项目可检索但不能取数。
- [ ] 非所有者视角复核卡片、详情与 `snippet` 无敏感内容；发现后按规范第 6.2 节处理。

## H. 常见失败与处理

| 现象 | 处理 |
| --- | --- |
| `status: "unchanged"` | 成功：快照与当前版本一致；如预期应有变化，检查内容/摘要/标签/路径是否真的改变。 |
| `status: "updated"` 但预期是 `created` | 项目名已存在或被复用；核对项目身份与 owner，不要假设是新项目。 |
| `409 connector.conflict` | 同项目正在处理：等 `Retry-After`（约 1 秒）后原样重试；不并发提交。 |
| `503 service.unavailable`、网络中断/超时 | 检查中心、网络、证书、连接器后原样重试同一请求；不要改成部分快照。 |
| `422 validation.failed`、`ingest.invalid_snapshot`、`ingest.empty_files`、`ingest.unsupported_classification`、`ingest.classification_change`、`ingest.hash_mismatch`、`version.unsupported` | 不要盲目重试：按 `errors` 修正文件、hash、路径、标签、密级或结构后重新提交完整快照。 |
| `401`（PAT/连接器凭据无效或过期） | 确认使用数据所属账户的有效 PAT 与正确连接器凭据；不借用他人 PAT，不把凭据贴到 issue。 |
| `403 access.denied` | 不是所有者/管理员/有效项目级管理者，或 hidden 项目限制：核对归属权限并请所有者/管理员处理；不绕过。 |
| `409 connector.offline` | 先确认 `feedstock-connector status --json` 显示 `online=true`（未运行则 `feedstock-connector start`）并等待心跳在线，再重试；CLI 不存在或实例未完成 `setup` 时停止，并请用户先安装连接器、完成 `setup`。 |
| 退出码 `2` | 用法、实例或 CLI 问题：按 CLI 给出的错误与下一步命令处理；CLI 不存在或实例未完成 `setup` 时停止，并请用户先安装连接器、完成 `setup`。 |

完整错误表见规范第 8.2 节。清单无法解释的异常：保留 `request_id`、错误码与脱敏现象，找资源所有者或管理员；不要粘贴原始请求体、凭据或原文。
