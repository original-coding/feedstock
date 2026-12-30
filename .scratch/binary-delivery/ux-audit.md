# Web 与 CLI 交互审计：UUID / 原始 ID 与 setup 交互

> 分支：`engineering/binary-delivery`（worktree `.worktrees/engineering-binary-delivery`）
> 审计快照：`d59059e`（分支工作树 HEAD；setup/全局 CLI 尚为 TypeScript/Shell 实现，download 已有 Go agent 工具与旧 Shell/Node 路径并存）
> 基线：`main` @ `7afe3cb`；最近授权改动 `a1d6504`（个人授权可搜索用户选择器）
> 范围：`web/src` 全部页面/组件/API 客户端、`src/connector/src/setup*.ts` 交互提示、`scripts/connector-cli.sh` / `scripts/connector-control.sh` 用户输入、`docs/web.md` 契约缺口；并核对分支内新 Go agent 下载 CLI（`src/internal/agentcli/download.go`）与 `docs/connector-setup.md` 现状。
> 性质：只读审计，**未改动任何代码或文档**；本文为唯一写入物。
> 依据：`spec/`、`docs/current.md`、`docs/web.md`、`docs/connector-setup.md`、`docs/connector.md`、`docs/mcp.md`、`spec/mcp/`、`a1d6504` diff、现有 Web/连接器测试。

---

## 0. 结论摘要

1. **UUID 输入点共 4 类（均为当前版本确实存在的“要求用户输入 UUID”）**：
   - 授权页「资源 ID」筛选直接输入项目/文件 UUID（`web/src/pages/GrantsPage.tsx:231-241`）；
   - 审计页「操作者 ID」「资源 ID」筛选直接输入 UUID（`web/src/pages/AuditPage.tsx:191-228`）；
   - `setup` 复用已有连接器时必须输入 `connector_id（UUID）`（`src/connector/src/setup.ts:2224,2257`，帮助与错误信息同样以 UUID 为唯一入口）；
   - 人类直接使用 `download` 时必须传 `--project-id <uuid> --file-id <uuid>`（`scripts/connector-cli.sh:275-291,1056-1127`、`scripts/connector-control.sh:2389-2486,3216-3241`，以及新 Go 实现 `src/internal/agentcli/download.go:22-38,309-322`）。
2. **原始 UUID/ID 的主流程展示点比输入点更多**，集中在：授权/待办卡片与主体/资源回退、审计表格与筛选说明、管理页项目/文件/连接器、发现页连接器标签、连接器页、用户组卡片与成员行、用户选择器选项、`ProjectDetailModal` 标题、`GrantCard` 授权 ID 等。
3. **`a1d6504` 只解决了“授权受益人/组成员不需要手工输入 UUID”**：候选人接口已返回完整 `User` 对象，选择器可按姓名/用户名/用户 ID 搜索；但：
   - `/grants/list` 仍只返回资源/主体 ID，**待办/授权列表的普通用户仍回退 UUID**；
   - 选择器每个选项仍直接显示完整 UUID（`UserCombobox.tsx:184-186`），`docs/web.md` 还把“展示 UUID”写成了契约；
   - 授权资源筛选、审计筛选、连接器复用、下载、连接器命名等仍未处理。
   - 因此 **不应回退 `a1d6504` 的候选人接口与选择器**；应在它之上补“服务端读取时名称解析”和“筛选器/技术信息分层”。
4. **最小系统性改法**：
   - **服务端补充只读显示字段**：`Grant`（主体、资源、创建者、申请天数）、`Connector`（名称）、`/search` 与 `/projects/detail`（连接器名称/所有者）、`AuditEvent`（操作者/资源显示名）；全部是**可选、只读、向后兼容增补**，遵循“只对已可见对象补充、不存名称快照、不提供新的枚举能力”。
   - **前端改成选择器/列表**：授权资源筛选（项目/文件选择器）、审计操作者筛选（用户名或候选列表）、`setup` 复用连接器（登录后 `POST /connectors/list` 列表选择）、`download` 人类入口（按项目名/文件路径，ID 保留为高级/agent 入口）。
   - **折叠高级 ID 筛选**：授权与审计的原始 UUID 输入移入可折叠「高级筛选（按 ID）」，主筛选只保留中文业务条件。
   - **`setup` 高级字段默认推导**：首次运行只保留 6 个左右主流程问题；监听地址/端口、MCP 端口、external_ip、public_fetch_origin、extra SAN、local_api_url、storage_dir、software_version、heartbeat_interval_ms、allowed_origins、TLS 自动签发全部静默派生并在摘要展示；已有配置重跑时默认整段沿用；CA 指纹核对与系统信任确认（安全步骤）保留。
   - **技术信息降级**：UUID、SHA-256、事件 ID、请求 ID 收进“技术详情”/复制按钮/tooltip/`--json`；主区域显示名称/路径/用户名；错误与帮助文案不再把 UUID 当作默认操作方式。
5. **API 增补 3 组（详见第 5 节）**：
   - A1 `Grant` 视图增补（`resources[].project_id/project_name/file_path/classification/owner`、`subject.display_name/username`、`created_by`、`requested_days`；响应视图与创建请求分离 schema）；
   - A2 `Connector.name` + `POST /connectors/create` 可选 `{name}` + `/search`/`/projects/detail` 的 `connector_name`/`connector_owner`；
   - A3 `AuditEvent` 显示名增补（`actor.display_name`、`actor.connector_name`、`resource.display_name/project_name/connector_name`）+ 可选 `actor_username` 过滤；
   - 可选非必需：`POST /audit/actors`（可见范围内的操作者候选，用于审计选择器）、`POST /connectors/update`（重命名）。
   - 不需要为授权资源选择器、setup 列表选择、download 名称解析新增中心端点：分别复用 `/search`、`/projects/detail`、`/connectors/list`、`/groups/list`、`/grants/subject-candidates`。
6. **`docs/web.md` 的契约缺口**不仅包括旧 §8.2 的 Grant 缺字段与普通用户 UUID 回退，还包括连接器无名称/无可见连接器信息、原始 ID 在主流程与技术详情之间没有分层规则、审计只补了 username/group_name、高级 ID 筛选位置未定义、E2E 覆盖表仍写“按 UUID 添加”等；且“不擅自扩接口”的表述与本分支“允许向后兼容 API 增补”冲突，需要同批改写。

---

## 1. 分类口径

| 级别 | 含义 | 处理原则 |
| --- | --- | --- |
| **P0 主流程** | 普通用户、资源所有者、审批人、组负责人日常完成“发现 → 申请/审批/下载 → 管理 → 查看待办/授权/审计 → 管理连接器/组”时，必须看到或输入的 ID/协议字段 | 不要求理解或输入 UUID；主区域展示名称/路径/用户名；主筛选使用业务条件或选择器 |
| **P1 高级流程** | 面向管理员、排障、批量/自动化、精确筛选的入口：原始 UUID 输入、高级覆盖参数、深链 URL、`--json`、自动化脚本参数 | 可以保留 UUID，但必须显式标为高级、可折叠/可选，或仅作为选择器背后的值；不阻塞主流程 |
| **P2 仅调试/技术信息** | 支持排障/追溯/配置所必需，但用户不需要理解：连接器 ID、项目/文件 ID、授权 ID、SHA-256、事件/请求 ID、审计原始字段、连接器配置片段、setup 摘要中的技术值 | 收进“技术详情/复制/展开行/tooltip/`--json`”；主区域不铺开；不删除（保留可追溯性与验收字段完整性） |

补充口径：

- **“不要求用户输入”≠“不允许出现”**：深链 `?project_id=&file_id=`、MCP 返回给 agent 的 ID、API 查询参数、配置文件和 `--json` 输出均属于内部/技术传递，不算主流程输入；本文只在“用户可见文本/帮助/错误/表格主列/输入框”维度判定痛点。
- **审计字段完整性是验收项**：`docs/design/acceptance.md` 第 11 项与 `docs/web.md:37` 要求展示全部约定字段；建议把原始 ID/事件 ID/请求 ID 放入**行内可展开的技术详情**（仍可复制、可测试），而不是直接删除字段。若保留列，也应把原始 ID 降为次要视觉层，名称/用户名为主。
- **安全边界**：任何服务端名称补充都只能针对**调用方本来已可见的事件/授权/资源**；不能借增补字段扩大枚举范围（尤其不能把 `/users/list` 开放给普通用户，也不能在授权/审计响应中泄露 hidden 资源名）。详见 5.4。

---

## 2. 审计方法与已核对事实

- 阅读 `web/src/pages/*.tsx`（Auth 页面、Discover、Manage、Todos、Grants、Audit、Pats、Connectors、Users、Groups）、`web/src/components/*.tsx`、`web/src/lib/*.ts`、`web/src/types.ts`；
- 阅读 `src/connector/src/setup.ts`、`setup-center.ts`、`setup-tls.ts` 及 `setup-interactive.test.ts` / `fake-setup-center.ts`；
- 阅读 `scripts/connector-cli.sh`、`scripts/connector-control.sh`，以及分支新增 Go 实现 `src/internal/agentcli/{download,http}.go`、`src/cmd/feedstock-connector-download/main.go`；
- 阅读 `docs/web.md`、`docs/current.md` 相关章节、`docs/connector-setup.md`、`docs/connector.md`、`docs/mcp.md`、`spec/openapi/center-v1.yaml`、`spec/schemas/{search-result,audit-event}.json`、`spec/README.md`、`spec/mcp/`；
- 核对 `git show a1d6504` 的接口/前端/文档/测试改动；核对该提交后分支上 Connector Go 重写进度（setup/全局 CLI 尚未 Go 化，download 已有 Go 实现）；
- 核对现有测试期望（`web/test/*.test.ts`、`tests/web/e2e/04-manage.spec.cjs`、`06-users-groups-audit.spec.cjs`、`src/connector/test/setup-*.test.ts`、`src/internal/agentcli/agentcli_test.go`、`tests/connector/test-*.sh`）。
- 审计期间未运行会改动数据/构建产物的脚本；本任务要求不做代码改动，故未运行 E2E 或构建。

---

## 3. 发现清单

### 3.1 Web 共享展示逻辑（影响多个页面）

| ID | 位置（文件:行） | 现状/证据 | 分类 | 最小改法 |
| --- | --- | --- | --- | --- |
| W-01 | `web/src/components/GrantCard.tsx:78-80` | 每张授权/待办卡片头部固定展示 `授权 ID：<grant_id>`（完整 UUID），`title` 再放一次 | P0 展示（仅调试价值） | 从主卡片头移除；放入卡片折叠的“技术详情/复制 ID”，或仅保留图标+tooltip（`data-grant-id` 已供测试定位）。 |
| W-02 | `web/src/lib/format.ts:295-328`；`web/src/lib/directory.ts:1-8,16-39`；`GrantsPage.tsx:317`、`TodosPage.tsx:116`、`ManagePage.tsx:539` | `resolveUserLabel` 回退 `用户 ${userId}`、`resolveGroupLabel` 回退 `用户组 ${groupId}`；`subjectDisplay` 的 `raw` 也拼 UUID；普通用户（非管理员、无 `manage_grants`）无法解析其他用户/组，主卡片直接显示完整 UUID | P0 展示（核心痛点） | 由 A1 服务端返回 `subject.display_name/username`；前端回退改为“用户（未解析）/用户组（未解析）”，原始 ID 放 `title`/技术详情；`loadDirectoryData` 仅保留给创建授权候选选择。 |
| W-03 | `web/src/lib/resourceIndex.ts:131-161`；`GrantsPage.tsx:388`；`TodosPage.tsx:328,374` | 授权资源无法通过项目详情解析时，显示 `项目 <shortId>（当前不可见）` + 详情 `项目 ID：<完整 UUID>`；文件同理；确认弹窗回退 `r.id`（完整 UUID） | P0 展示（未解析/不可见） | 由 A1 返回可见资源名称/父项目/owner；不可见资源只显示“项目（当前不可见）/文件（当前不可见）”，不显示短 ID；确认弹窗不再回退 `r.id`；原始 ID 进技术详情。 |
| W-04 | `web/src/lib/resourceIndex.ts:1-8,49-108` | 授权/待办每次列表都要 `/search`（page_size=200）+ 可能遍历多个 `/projects/detail` 才能解析资源；`docs/web.md:268` 已承认会触发额外 `project.view` 审计；项目多时还可能解析失败 | P1 实现/审计噪音 | A1 落地后，授权/待办列表不再调用 `loadResourceIndex`；该模块仅服务“发起授权”候选（项目/文件选择），或删除/重命名为 `grantCandidates`。 |
| W-05 | `web/src/lib/format.ts:330-333` | `ownerDisplay` 形如 `显示名（shortId 8）`，当前 `web/src` 内未使用，但保留会诱导后续再次展示短 UUID | P2 遗留 | 删除未用 helper，或改为仅显示名；如确需 ID 放技术详情。 |
| W-06 | `web/src/components/UserCombobox.tsx:35,166-188`；`GrantDialogs.tsx:687-719`；`GroupsPage.tsx:385-407` | 选择器每个候选项同时渲染 `显示名（@用户名）` 与完整 `user_id`（`user-combobox-option-id mono`）；提示文案反复写“按用户 ID 搜索”；`docs/web.md:32,282` 把“显示 UUID”写成契约；E2E `04-manage.spec.cjs:141` 断言选项含 UUID | P0 展示（次要 ID）/ P1 输入提示 | 主标签保留“显示名（@用户名）”；UUID 移到 `title`/技术详情，或仅在输入命中 ID 时显示；placeholder/hint 改为“姓名或用户名（支持粘贴用户 ID）”；允许按 ID 匹配的纯函数保留（向后兼容），但不主动要求。同步改 `docs/web.md` 与 E2E。 |
| W-07 | `web/src/components/GrantDialogs.tsx:511-519,642-652` | 固定资源/已选资源回退 `r.label ?? `${r.ref.type} ${r.ref.id}``；正常路径有 label，但兜底仍会出 UUID | P2 边缘 | 回退改为“项目/文件（未解析）”并带技术详情；固定资源始终传入 label。 |
| W-08 | `web/src/pages/GrantsPage.tsx:363-366` | 页面固定说明“非管理员无法列出全部用户，用户主体可能显示为用户 ID”；这是把契约缺口暴露给普通用户 | P0 文案（缺口已修后应删除） | A1 落地后删除该句或改为“名称按当前可见记录解析”；组授权说明保留。 |

### 3.2 授权与待办页

| ID | 位置 | 现状/证据 | 分类 | 最小改法 |
| --- | --- | --- | --- | --- |
| W-10 | `web/src/pages/GrantsPage.tsx:53-60,156-157,231-241` | 主筛选 5 列中直接包含 `资源 ID（可选）` 文本输入，placeholder `项目或文件 UUID`，提交为 `resource_id`；没有资源选择器；`subject_id` 未暴露 | P0 输入（高级筛选） | 主筛选改为：状态/动作/资源类型/资源选择器/主体（类型+可选对象）；`resource_id`（以及可选 `subject_id`）移入可折叠「高级筛选（按 ID）」；`hasFilters` 同步。 |
| W-11 | `web/src/pages/GrantsPage.tsx:79-101`；`web/src/lib/directory.ts`；`web/src/lib/resourceIndex.ts` | 为显示名称，列表加载依赖 `/grants/subject-candidates`（仅 owner/admin/manage 可调）+ `/groups/members/list` + 多个 `project.view`；普通用户回退 UUID | P0 展示 + P1 实现 | A1 后列表直接用响应字段；`loadDirectoryData` 仅保留给首次创建授权加载候选；不再为显示触发项目详情审计。 |
| W-12 | `web/src/pages/TodosPage.tsx:47-60,71-92,310-312`；`web/src/lib/permissions.ts:134-160` | 待办无法识别“我发起的”（无 `created_by`），只能按 `subjectIsMe`/资源归属归类；“其他与我相关”区和底部说明暴露该限制；`canRevokeGrant` 注释明确说缺创建者 | P0 功能/文案（Grant 响应缺字段） | A1 增加 `created_by` 与 `requested_days`；“我发起的”用 `grant.created_by.user_id === me.user_id`；`canRevokeGrant` 可识别创建者撤回（服务端仍裁决）；删除 `TodosPage.tsx:310-312` 的缺口说明。 |
| W-13 | `web/src/pages/TodosPage.tsx:113-127,317-366,368-390` | `renderCard`/确认弹窗用 `subjectDisplay`、`index.resolve(r).label ?? r.id`；当前普通用户/不可见资源出 UUID | P0 展示 | 随 W-02/W-03 一并处理；审批确认弹窗资源名用服务端/解析名，缺失时“资源（当前不可见）”。 |
| W-14 | `web/src/pages/GrantsPage.tsx:313-361` | 列表每张卡片仍展示 `授权 ID`、主体/资源回退、资源摘要（见 W-01/W-02/W-03） | P0 展示 | 随 W-01~W-03 处理。 |

### 3.3 审计页

| ID | 位置 | 现状/证据 | 分类 | 最小改法 |
| --- | --- | --- | --- | --- |
| W-20 | `web/src/pages/AuditPage.tsx:173-290` | 主筛选直接要求 `操作者 ID（actor_id）`（placeholder `用户/连接器/系统 ID`）与 `资源 ID（resource_id）`（placeholder `资源 UUID / 标识`）；所有筛选标签带协议字段名（`动作（action）`、`资源类型（resource_type）`、`决策（decision）`、`时间从（from）` 等） | P0 输入（高级 ID 筛选）+ P1 技术文案 | 主筛选只留：动作（中文）、决策（中文）、时间范围、每页条数；把 `actor_id`、`resource_type`、`resource_id` 移入可折叠「高级筛选（按 ID/协议字段）」；若 A3 提供 `actor_username`，主筛选可加“操作者用户名”；协议字段名只留在高级区/说明。 |
| W-21 | `web/src/pages/AuditPage.tsx:81-101,364-376` | 资源列固定输出 `ID：<r.id>`、`项目：<project_id>`、`连接器：<connector_id>`（完整 UUID），仅 `group_name`/`path` 有可读值；操作者列即使有 `username` 也始终再显示完整 `actor.id` | P0 展示（原始 ID 占主列） | A3 增加 `actor.display_name/connector_name`、`resource.display_name/project_name/connector_name`；主列显示名称/用户名/组名/路径；原始 ID 收进行内可展开技术详情或 tooltip。 |
| W-22 | `web/src/pages/AuditPage.tsx:350-351,404-409`；`docs/web.md:37`；`tests/web/e2e/06-users-groups-audit.spec.cjs:235-255` | `请求 ID`、`事件 ID` 为固定主列（完整 UUID），E2E 断言 9 列且第 8/9 列非空；`docs/web.md` 要求展示全部约定字段 | P2 调试/追溯信息（但属于验收字段） | 建议保留字段但收进行内技术详情/复制区；如为了“字段完整”验收保留列，则视觉降级为次要（小字、可复制），主列改为名称优先。需同步改 E2E 与 `docs/web.md`。 |
| W-23 | `web/src/pages/AuditPage.tsx:426-431` | 页脚明确写“未找到对应记录时仅展示 ID”和完整字段名清单；当前实现只补了 `actor.username`/`resource.group_name` | P0 文案（补字段后应更新） | A3 落地后改为“名称由服务端对可见事件按当前记录解析；未解析时在技术详情显示 ID”；字段清单可保留为技术说明。 |
| W-24 | `web/src/pages/AuditPage.tsx:148-155`；`web/src/types.ts:266-276` | `hasFilters` 只认 `actor_id`/`resource_id` 等；没有“按操作者用户名”或“按资源选择”的筛选路径；普通用户也不能调用 `/users/list` 做选择器 | P0/P1 输入 | 最小：保留高级 ID 输入并折叠；建议低成本加 `actor_username`（A3）和“从当前可见事件/候选列表选择操作者”（A4 可选 `/audit/actors`）；资源筛选可用可见项目选择器预填 `resource_id`，不可见/已删除资源仍走高级 ID。 |

> 注：`AuditPage.tsx:191-228` 的两个输入框 + `GrantsPage.tsx:236` 的资源 ID 输入框，是 `web/src` 中仅有的三个在 placeholder 中明确写“UUID/ID”的输入点。

### 3.4 数据管理、发现与项目详情

| ID | 位置 | 现状/证据 | 分类 | 最小改法 |
| --- | --- | --- | --- | --- |
| W-30 | `web/src/pages/ManagePage.tsx:650`；`517-531` | 左侧管理树连接器节点显示 `连接器 {shortId(id, 8)}`；排序按 `connector_id`；非本人连接器没有 `conn` 详情（`/connectors/list` 普通用户只返回自己的），因此无名称/所有者 | P0 展示 | A2 让 `/search` 卡片与 `/projects/detail` 返回 `connector_name`/`connector_owner`；树节点显示“名称（所有者）”，重名时在技术详情显示短 ID；排序按名称/创建时间而非 ID（无名称时可回退所有者+创建时间）。 |
| W-31 | `web/src/pages/ManagePage.tsx:805-834,950-980` | 项目详情主 meta 区直接展示：`文件 ID`（完整 UUID）、`内容 SHA-256`（完整 64 hex）、`连接器`（完整 connector UUID）、`项目 ID`（完整 UUID）；所有者/名称本可读 | P0 展示（技术信息铺在主区域） | 把 `连接器` 改为名称+在线状态（所有者），`所有者/更新时间/密级/发现性` 保留；`项目 ID/文件 ID/内容 SHA-256` 收进「技术详情」折叠区或复制按钮；深链/排障仍可取。 |
| W-32 | `web/src/pages/ManagePage.tsx:538-590` | 资源授权迷你列表用 `subjectDisplay`，回退 UUID（`mini-grant-subject` + `title`）；撤销确认与按钮文案可能带 UUID | P0 展示 | A1 后直接用 `grant.subject` 显示名；回退“用户（未解析）”；原始 ID 技术提示；`data-testid` 可按 grant_id 保留。 |
| W-33 | `web/src/pages/ManagePage.tsx:303-333`；`DiscoverPage.tsx:567-573`；`ProjectDetailModal.tsx:79` | URL 深链 `?project_id=&file_id=` 与“在管理页打开/跳转管理”使用 UUID 作为定位参数；URL 栏会显示 UUID；`docs/web.md:30` 记录该能力 | P1 高级/技术 URL | 保留（这是定位参数，不是用户输入；比让用户复制 UUID 更好）。可在文档中明确“深链含 ID 属技术参数”；主流程按钮由系统带入，不要求用户拼写。 |
| W-34 | `web/src/components/ProjectDetailModal.tsx:71-74,97-105,197-200` | 弹窗副标题 `项目 ID：<project_id>`；连接器只显示 `connector_id.slice(0,8)…` + 在线 badge；文件行显示截断 SHA-256 | P0 展示 | 副标题改为“所有者/更新时间/密级”等业务信息或去掉；连接器用 A2 名称+owner；ID/完整 hash 收进技术详情；文件行截断 hash 可留 tooltip。 |
| W-35 | `web/src/pages/DiscoverPage.tsx:241-260,581-589` | 连接器筛选选项标签 `连接器 <shortId 8> · 所有者`（未知连接器为 `（筛选值）`），项目卡片 meta 显示 `shortId(connector_id,8) · 所有者`，`title` 放完整 ID；普通用户看不到他人连接器列表，只能从结果反推 | P0 展示 | A2 提供 `connector_name`/`connector_owner`；筛选选项/卡片显示“连接器名称（所有者）”；没有名称时显示“未命名连接器（所有者）”；不显示 shortId 主文本；未知筛选值显示“未命名连接器（当前筛选）”，ID 留在 URL/技术提示。 |
| W-36 | `web/src/pages/DiscoverPage.tsx:649-652`；`ManagePage.tsx:1036`；`ProjectDetailModal.tsx:199`；`EditModals.tsx:263-267` | 文件卡片/行/编辑弹窗展示截断或完整 `content_hash`（SHA-256）；`EditModals` 只读元信息含完整 hash | P2 调试/技术信息 | 卡片/行可保留截断 hash + tooltip（校验/排障需要）；编辑弹窗完整 hash 可收进“只读技术信息”折叠区；不影响 UUID 主目标，低优先。 |
| W-37 | `web/src/pages/DiscoverPage.tsx:172-173,247-260` | 注释明确 `knownConnectorIds` 是因 `/connectors/list` 只返回自己的连接器而反推他人连接器；`connectorOptions` 缺失时用短 ID | P1 实现约束 | A2 后从结果卡片的 `connector_name/owner` 构建选项即可；`/connectors/list` 仅用于自己的连接器；无需开放全量连接器列表给普通用户。 |

### 3.5 连接器、用户组、用户、个人令牌

| ID | 位置 | 现状/证据 | 分类 | 最小改法 |
| --- | --- | --- | --- | --- |
| W-40 | `web/src/pages/ConnectorsPage.tsx:181-188`；`199` | 连接器卡片标题主身份是 `shortId(connector_id,12)…` + 完整 `connector_id`；所有者 badge 的 `title` 是 `owner.user_id`；无 `name` 概念 | P0 展示（连接器是 UUID 身份） | A2 增加 `Connector.name`；标题显示名称（无名称时“未命名连接器”+所有者/创建时间），`connector_id` 收进复制/技术详情；`title` 不再放 owner UUID。 |
| W-41 | `web/src/pages/ConnectorsPage.tsx:285-327` | 创建/重置凭据弹窗副标题含 `连接器 ID：<uuid>`；配置片段包含 `connector_id` 与凭据（凭据仅显示一次，必须保留）；空态说明“返回 connector_id 与一次性凭据” | P1 必要配置信息（ID 需复制） | 副标题加连接器名称；配置片段保留（可复制）但标注“技术配置，可整体复制”；名称在创建时可选/自动生成；空态改为“创建连接器并获取凭据/名称”，减少“理解 UUID”的叙述。 |
| W-42 | `web/src/pages/ConnectorsPage.tsx:329-348` | 重置/撤销确认文案中用 `<code>{pending.connector.connector_id}</code>` 作为操作对象标识 | P1 高级/确认（应显示名称） | 确认文案改用连接器名称（无名称时“未命名连接器 · 所有者 · 创建时间”），ID 放括号或技术详情；保留不可逆/影响说明。 |
| W-43 | `web/src/pages/ConnectorsPage.tsx:151`；`web/src/pages/ConnectorsPage.tsx:59-72` | “创建连接器”一键调用 `/connectors/create`，未收集名称；空态引导用户复制 `connector_id` 到配置 | P0/P1 交互 | 创建请求支持可选 `name`：Web 可沿用一键创建并自动命名（如“<显示名> 的连接器”），或弹出预填名称的小弹窗；`setup` 自动用主机名命名。保持凭据一次性展示不变。 |
| W-44 | `web/src/pages/GroupsPage.tsx:299-316` | 组卡片 badges 中直接展示 `ID {group_id}`（完整 UUID），所有登录用户可见 | P0 展示 | 从主卡片移除；放 `title`/技术详情/复制；组名+负责人+创建时间已足够定位。 |
| W-45 | `web/src/pages/GroupsPage.tsx:360-383` | 成员行在 `显示名 @用户名` 后直接显示 `member.user_id` 完整 UUID | P0 展示 | 移除主行 UUID；放 tooltip/技术详情；`data-user-id` 保留供测试/操作；按姓名/用户名搜索添加保持不变。 |
| W-46 | `web/src/pages/GroupsPage.tsx:501-505`；`web/src/pages/UsersPage.tsx:374-378` | 编辑用户组弹窗副标题 `组 ID：<uuid>`；编辑用户弹窗副标题 `用户 ID：<uuid>`（均仅管理员） | P2 调试/技术信息 | 从副标题移除，或移到弹窗内“技术信息”；管理员排障可通过 API/技术详情获取，不必占据弹窗标题。 |
| W-47 | `web/src/pages/PatsPage.tsx:311` | 个人令牌创建成功提示中包含原始 `expires_at` ISO 时间（`（${secret.pat.expires_at}）`）；PAT 列表不显示 `pat_id`，无 UUID 输入 | P2 调试 | 可去掉原始 ISO，仅保留本地格式化时间；PAT 页面其余符合要求，无需改。 |
| W-48 | `web/src/pages/LoginPage.tsx`、`ChangePasswordPage.tsx`、`OAuthCallbackPage.tsx` | 登录、改密、PKCE 回调无 UUID/ID 输入或展示；只有用户名/密码/状态 | 通过 | 无需改动。 |
| W-49 | `web/src/components/FileAccessActions.tsx`、`DownloadProvider.tsx`、`lib/download.ts` | 下载按钮/校验流程不要求 UUID；错误 Toast 展示 code/摘要；下载文件名回退可能为 `file-<id>`（`download.ts:109`，仅连接器/路径均缺文件名时） | 通过 / P2 边缘 | 正常路径无 UUID；`file-<id>` 回退可保留为边缘兜底，不必改。 |

### 3.6 `src/connector/src/setup.ts` 交互提示与输出

> 现状：分支 M2 将把 setup 重写为 Go；以下问题应在 Go 实现中一并解决。当前 TS 实现的交互流程被 `docs/connector-setup.md:76-93` 完整记录，测试 `src/connector/test/setup-interactive.test.ts:80` 明确断言“至少 20 个 prompt”。

| ID | 位置（setup.ts 行） | 现状/证据 | 分类 | 最小改法 |
| --- | --- | --- | --- | --- |
| S-01 | `489-501`（help）、`1001-1006`（校验）、`1667,1689-1695`（错误）、`2200-2269`（身份选择）、`2224,2257`（prompt）、`2243,2416,2445`（输出）、`1801`（摘要） | 复用已有连接器必须知道并输入 `connector_id（UUID）`；帮助示例、错误信息、成功输出、摘要都以完整 UUID 指代连接器；交互路径没有列出当前账户的已有连接器 | **P0 输入 + P0 展示** | 认证后调用现有 `POST /connectors/list`（仅当前账户；管理员需过滤 `owner.user_id == actingUser.user_id`），列出连接器（名称/所有者/在线/创建时间/最近心跳），按编号选择；选中后再提示凭据（`fsc_...`）或从文件读；`--connector-id` 保留为高级/自动化参数；帮助/错误/摘要改用连接器名称（无名称时“未命名连接器 · 所有者”），完整 ID 仅在 `connector.json`/技术摘要/`--json`。 |
| S-02 | `1856-1860,1871-1874,1884-1902,1904-1987,1989-2007,2009-2022,2024-2032,2053-2055,2057-2060,2062-2075,2093-2103` | 交互式逐项询问几乎全部配置字段：安装目录、中心 URL、监听地址/端口、MCP 端口、external_ip、public_fetch_origin、extra SAN、local_api_url、storage_dir、software_version、heartbeat_interval_ms、allowed_origins；多数已有默认值，但用户必须一路回车；标签还带内部字段名（`listen_host`、`storage_dir` 等） | **P0 交互负担**（违背 spec“setup 高级字段应默认推导”，`.scratch/binary-delivery/spec.md:32,48`） | 首次交互只问主流程项（建议 6–8 问，见 4.4）；上述字段全部静默派生并在摘要展示，覆盖用参数（`--listen-port` 等）而非提示；仅在派生失败（端口占用/越界）时给出具体参数的重试提示；若保留某个高级问题，统一收进显式“高级配置”分支。 |
| S-03 | `2145-2177,2182-2196` | TLS 默认自动签发，但仍询问“TLS 证书来源”（自动/已有/复用）；选已有证书后再问证书/私钥路径 | P1 高级流程 | 默认自动申请，不提问；仅在显式传 `--tls-cert-file/--tls-key-file` 时走已有证书路径；已有配置中的证书自动复用。 |
| S-04 | `1409-1434,1378,1459,2127` | CA 来源选择（下载/文件/系统）+ 指纹核对 `输入该指纹或 yes` + 系统信任确认 | P1 安全确认（应保留） | 保留指纹核对与系统信任确认（不自动信任、不弱化）；默认下载+复用已有 CA/系统信任状态；指纹提示属于安全步骤，不列为 UUID 痛点。 |
| S-05 | `2271-2341` | PAT 来源选择（登录创建/复用文件/粘贴）+ 文件路径 + 用户名/密码 + 强制改密两次输入 | P0 主流程（必要） | 保留“登录创建（默认）/ 复用已有 PAT 文件”两条主路径；粘贴 PAT 与文件路径作为高级/显式选择；用户名/密码/改密必要。若已有 `secrets/pat.txt` 则默认复用不再提问；登录后自动创建 PAT（默认名 `feedstock-connector-<hostname>`），不必再问 PAT 名称。 |
| S-06 | `776-800`（`promptChoice`）及多处调用 | `promptChoice` 已渲染 `[1]…[n]（默认 1）`，默认值本身可发现；但大量问题叠加后选项编号/默认项（如“复用已有连接器/新建连接器”“复用 PAT/登录创建”）对首次用户仍需逐个理解，且部分问题文案带内部字段名 | P2 文案 | 精简提示数量后统一中文标签与默认值说明；`listen_host`/`storage_dir` 等内部字段名只留在高级/帮助中。 |
| S-07 | 代码顺序：先身份/PAT 选择，后登录/创建 PAT，再校验 owner | 复用连接器的身份选择发生在认证之前，导致只能要 UUID；登录路径虽先校验 owner 再建 PAT（`2380-2384`），但整体顺序仍无法在认证后列出连接器 | P1 实现/顺序 | 调整顺序：中心 URL → CA/系统信任 → 认证（已有 PAT 或登录）→ 列出/选择或新建连接器 → 校验 owner → 创建 PAT（登录路径）→ 自动签发证书 → 写配置/摘要；保证“先校验 owner 再创建 PAT”的既有约束不被破坏。 |
| S-08 | `1801` 摘要、`2243/2416/2445` 输出、`docs/connector-setup.md:236-237` | 摘要/输出以完整 UUID 呈现连接器；`docs/connector-setup.md` 明示“显示新建的 connector_id” | P1 展示/文档 | 摘要显示连接器名称 + 所有者 + “ID 已写入 connector.json”；完整 ID 放“技术信息”或 `--json`；文档同步更新。 |

**setup 高级字段默认推导建议表（详见 4.4）**

| 字段/提示 | 当前行 | 建议 |
| --- | --- | --- |
| 安装目录 | 1858-1859 | 安装器已传 `--install-dir`；直接 `setup` 默认当前目录，不提问 |
| 中心 URL | 1871-1874,921-937 | 保留主流程菜单（默认 localhost/域名/自定义） |
| listen_host | 1884-1886 | 默认 `0.0.0.0`，静默派生；`--listen-host` 覆盖 |
| listen_port | 1888-1902 | 默认平台值（Linux 9044 / Windows 9045），静默派生；冲突时报错并提示 `--listen-port`（或仅在冲突时交互） |
| mcp_listen_port | 1904-1987 | 默认 `listen_port + 1`，静默派生；冲突/占用时错误提示 `--mcp-port`，仅在显式需要时交互 |
| external_ip | 1989-1997 | 默认 `127.0.0.1`，静默派生；`--external-ip` 覆盖 |
| public_fetch_origin | 1999-2007 | 由 external_ip+listen_port 派生；`--public-fetch-origin` 覆盖 |
| extra_sans | 2009-2022 | 默认空，不提问；`--extra-san` 覆盖 |
| local_api_url | 2024-2032 | 由监听地址/端口派生；`--local-api-url` 覆盖 |
| storage_dir | 2053-2055 | 默认 `<install-dir>/storage`；`--storage-dir` 覆盖 |
| software_version | 2057-2060 | 默认发布版本；`--software-version` 覆盖（技术项） |
| heartbeat_interval_ms | 2062-2075 | 默认 15000；`--heartbeat-interval-ms` 覆盖（技术项） |
| allowed_origins | 2087-2103 | 默认从中心证书 SAN 派生；`--allowed-origins` 覆盖；不提问 |
| TLS 来源 | 2138-2197 | 默认自动申请；已有配置证书自动复用；`--tls-cert-file/--tls-key-file` 走已有证书 |
| CA 来源/指纹 | 1378,1409-1470 | 默认下载/复用已有；保留指纹核对与系统信任确认 |
| 连接器身份 | 2199-2269 | 保留“新建（默认）/ 复用已有（列表选择）”；`--connector-id` 高级 |
| PAT 来源/登录 | 2271-2341 | 保留；已有 PAT 文件默认复用；登录后自动建 PAT（默认名）；粘贴/文件路径为显式选项 |
| 强制改密 | 1594-1618 | 保留（安全/必填） |

### 3.7 CLI 与 Shell 用户输入

| ID | 位置 | 现状/证据 | 分类 | 最小改法 |
| --- | --- | --- | --- | --- |
| C-01 | `scripts/connector-cli.sh:81,100,275-291,1056-1127`；`scripts/connector-control.sh:1858,2389-2486,2977,3216-3241` | 全局 CLI 与实例控制入口的 `download` 都强制 `--project-id <uuid> --file-id <uuid>`；帮助/示例/错误文案反复强调 UUID；无项目名/路径入口；用户必须先从 Web/MCP 复制两个 UUID | **P0 输入（人类直接下载）**；Agent 经 MCP 取 ID 时不要求用户理解 UUID | 增加人类友好的名称入口（建议 `--project-name <项目名>` + `--file-path <路径>`，可选 `--connector-name`；或 `--project`/`--path`），由工具用已有 `/search`（`project_name` 精确匹配 + 可选 `connector_id` 过滤）与 `/projects/detail` 解析为 ID；保留 `--project-id/--file-id` 为高级/向后兼容/自动化；同名跨连接器或同项目多文件歧义时列出候选（名称/所有者/路径）并报用法错误；帮助/错误把名称示例放前面。 |
| C-02 | `src/internal/agentcli/download.go:22-38,82-97,309-322,425`；`src/internal/agentcli/http.go:147`；`src/connector/src/download.ts:43-53,309-322`（旧 Node 路径） | 分支新 Go 下载工具同样只有 UUID 参数；`RunDownload` 严格要求 UUID；成功输出打印 `项目 ID`/`文件 ID`；`resource.not_found` 的下一步提示引导核对 `--project-id/--file-id`；旧 Node 实现同构 | **P0 输入（人类）+ P1 技术输出** | 在 Go agentcli 实现名称解析与歧义处理（shell 校验同步放行新参数）；成功人类输出优先显示项目名/文件路径（ID 保留在 `--json` 或次要技术行）；错误提示改为“核对项目名/文件路径，或从 MCP 结果复制 ID”；若 Go 实现是唯一 agent 工具，旧 Node download 随 Node 移除同步淘汰或保持参数一致。 |
| C-03 | `scripts/connector-control.sh:2566,2606,2629-2638`；`scripts/connector-cli.sh:1390` 等透传 | 控制入口把 `--project-id/--file-id` 传给运行时；容器下载人类输出/JSON 均含 UUID；`--json` 字段属自动化契约 | P1 技术输出 | 保留 `--json` 的 `project_id/file_id`（自动化/溯源需要）；人类输出去掉或降级 ID；名称解析在共享下载工具完成，控制入口仅做参数校验/透传。 |
| C-04 | `scripts/connector-control.sh:3149`；`docs/connector-setup.md:104,133,139`；`setup.ts:498` | setup 帮助把 `--connector-id <uuid>` 列为常用参数，复用连接器示例只给 UUID；无“选择已有连接器”说明 | P1/P0 文档与帮助 | 帮助按“常用（新建/登录/选择已有）”与“高级（`--connector-id` 等）”分组；文档给出“登录后列表选择复用”的交互示例，UUID 示例放高级/自动化小节。 |
| C-05 | `scripts/connector-control.sh:2284-2302,2797-2812`；`connector-cli.sh` uninstall | 交互仅 CA 系统信任确认与卸载/清数据确认（y/n），不涉及 UUID；`use`/`--home` 用安装目录；`ingest` 用请求 JSON 的项目名/路径；`status/info/mcp config` 不要求 UUID 输入 | 通过 | 保留。卸载/CA 确认属于安全确认，不纳入 UUID 精简。 |
| C-06 | `scripts/connector-control.sh:1858`（`mcp config` 的 `download_cmd`） | 生成的 MCP 配置/说明中下载命令模板为 `--project-id <uuid> --file-id <uuid>`；`download_command` 字段可能被客户端展示给用户 | P1 文案/契约 | 若新增名称参数，更新 `download_command`/instructions 示例（如 `--project-name <项目名> --file-path <路径>`，并标注 ID 可从 MCP 结果复制）；需同批改 `spec/mcp/` 与 `docs/mcp.md`。 |
| C-07 | `scripts/connector-control.sh:2977`；`scripts/connector-cli.sh:81,100` | 总帮助“常用示例”直接以 UUID 命令作为下载唯一示例 | P1 文案 | 名称示例优先，ID 示例放“高级/自动化”说明。 |

### 3.8 已核对无需改动 / 可保留为高级或调试的点

- **登录/改密/OAuth 回调**：`web/src/pages/{Login,ChangePassword,OAuthCallback}Page.tsx` 无 UUID/ID 输入或展示。
- **PAT 页**：列表不显示 `pat_id`；除 W-47 的原始 ISO 时间外无需改动。
- **下载流程内部**：`files/fetch-ticket?file_id=`、连接器 `?file_id=` 针对 HTTP 校验、中心 `file_id=...` 是浏览器/连接器之间的技术参数，用户不可见；`download.ts` 只在连接器与路径都缺文件名时回退 `file-<id>`，属边缘兜底。
- **深链与 URL 参数**：`/manage?project_id=&file_id=`、`/discover?...connector_id=...`、API 查询参数是定位/可分享 URL；保留为高级/技术入口，不要求用户拼写。
- **`data-*` 属性**：如 `data-grant-id`、`data-connector-id`、`data-project-id`、`data-user-id`、`data-testid` 是测试/自动化定位，不是用户可见文本；UI 调整时应保留。
- **连接器配置片段**：`ConnectorsPage.tsx:312-325` 与 `connector.json` 必须包含 `connector_id`；这是配置技术字段，保留一键复制即可，不要求理解。
- **审计 `event_id`/`request_id`**：属于追溯/排障技术字段；建议降级到技术详情，但不得删除（验收“字段完整”）。
- **MCP 工具入参**：`feedstock_get_project`/`feedstock_request_access` 的 `project_id`/`file_id` 由 agent 从检索结果传入，用户不输入；`spec/mcp/` 的 UUID 示例保留。仅当 download CLI 新增名称参数时，更新 MCP 说明/示例中的下载推荐命令。
- **CA 指纹输入**：`setup.ts:1378,1459` 要求输入 CA SHA-256 指纹或 `yes` 是信任引导安全步骤，不属于 UUID 主流程痛点；保留。
- **`use`/`uninstall`/`ca`/`status`/`logs`/`mcp config`**：不涉及 UUID 输入（`ingest` 请求使用项目名/路径）。

---

## 4. 最小改法设计

### 4.1 服务端补充名称解析（核心）

原则：

1. **只读、可选、按可见范围补充**：在既有响应上增加可选字段；不改变现有字段语义/必填项；不保存名称快照，查询时按当前用户/组/项目/连接器记录解析（沿用 `audit.go` 的 `actor.username`/`resource.group_name` 先例）。
2. **补充不等于扩大枚举**：不把 `/users/list` 开放给普通用户；授权/审计只对**调用方本来可见的授权/事件**补充名称；资源名称仅在资源对调用方可见时返回，hidden/已删除资源只保留已有 ID，不泄露名称/父项目。
3. **响应视图与请求模型分离**：`Grant.resources`/`Grant.subject` 使用响应视图 schema（可带可选显示字段），`GrantCreateRequest.resources`/`subject` 继续用只含 `type`/`id` 的请求 schema，避免客户端提交显示字段。
4. **服务端仍是权限裁决者**：前端用补充字段做展示与按钮提示，权限最终由服务端判定；`canRevokeGrant`/`canApproveGrant` 可使用补充的 `owner`/`project_id`/`created_by`，但缺失时必须保守降级（维持现有行为）。

**建议响应字段（详见第 5 节 API 增补）**

- **`Grant`（`/grants/list` 以及 `/grants/create|approve|reject|revoke` 的响应）**
  - `resources[]`：`project_id`、`project_name`、`file_path`、`classification`、`owner`（全部可选，资源对调用方可见时返回）；
  - `subject`：`display_name`（user.display_name 或 group.name）、`username`（仅 user）；
  - 顶层：`created_by`（`UserRef`）、`requested_days`（整数）。
  - 效果：待办/授权/管理迷你列表不再依赖 `/grants/subject-candidates`、`/groups/members/list`、`/search`+`/projects/detail` 二次解析；普通用户不再回退 UUID；消除 `project.view` 审计噪音；待办可准确区分“我发起的”（`created_by`）；按申请期限显示（`requested_days`）。
- **`Connector.name` + 检索/项目详情连接器信息**
  - `Connector.name?: string`；`POST /connectors/create` 可选 body `{name?}`；
  - `/search` `projectCard` 与 `/projects/detail` 增加 `connector_name?`、`connector_owner?`。
  - 效果：连接器页、管理树、发现页筛选与卡片、项目详情、`ProjectDetailModal`、setup 复用列表都能以名称+所有者显示；普通用户无需列举他人连接器；无名称旧连接器使用“未命名连接器（所有者）”回退。
- **`AuditEvent` 显示名**
  - `actor.display_name?`（user）、`actor.connector_name?`（connector）；
  - `resource.display_name?`（通用可读标签）、`resource.project_name?`、`resource.connector_name?`；保留既有 `actor.username`、`resource.group_name`、`resource.path`。
  - 效果：审计表主列显示用户名/姓名、组名、项目名、文件路径、连接器名；原始 ID 进入技术详情；普通用户/owner 同样可用，不依赖 `/users/list`。
- **`Audit` 可选筛选**：`actor_username`（按用户名过滤，人类可读）；保留 `actor_id`/`resource_id` 作为高级。

### 4.2 选择器 / 列表

| 场景 | 最小实现 | 依赖/API | 说明 |
| --- | --- | --- | --- |
| 授权资源筛选 | 主筛选加“资源选择器”：先选可见项目（来自 `/search`），资源类型为文件时再选项目下文件（来自 `/projects/detail`），内部写入 `resource_id` + `resource_type`；原始 ID 输入移入“高级筛选” | 现有 `/search`、`/projects/detail`；无需新端点 | 项目 >200 或资源不可见时仍可用高级 ID；选中后展示“项目名/项目名 · 路径”，不回显 UUID。 |
| 授权主体筛选 | 可选加“主体选择器”：用户候选用 `/grants/subject-candidates`（有权限时），组用 `/groups/list`；内部写 `subject_id`；普通用户无候选时只保留高级 ID | 现有接口 | 当前 UI 只有 `subject_type`，没有 `subject_id` 输入；最小可只折叠资源 ID 并保留主体类型；若加选择器，普通用户不会误入枚举。 |
| 审计操作者筛选 | 主筛选可加“操作者用户名”（`actor_username`）文本或候选下拉；候选来源可选 `POST /audit/actors`（可见范围内去重，P1 可选）；否则从当前可见事件/已知用户名输入 | A3 可选 `actor_username`；A4 可选 | 不开放 `/users/list`；原始 `actor_id` 保留在高级筛选。 |
| 审计资源筛选 | 可见项目选择器预填 `resource_id` + `resource_type`；已删除/不可见资源走高级 ID | 现有 `/search` | 审计范围包含已删除项目（审计保留），因此高级 ID 必须保留。 |
| `setup` 复用连接器 | 认证后调用 `POST /connectors/list`，列出当前账户连接器（名称、所有者、在线、创建时间、最近心跳），按编号选择；选中后要求凭据（文件或隐藏输入）；管理员也仅展示/选择自己所有的连接器 | 现有 `/connectors/list`；A2 名称 | 无名称时显示“未命名连接器 · 所有者 · 创建于 …”；`--connector-id` 保留高级/自动化；需新增 `SetupCenterClient.listConnectors` 与 fake 中心支持。 |
| `download` 人类入口 | 新增 `--project-name` + `--file-path`（可选 `--connector-name`）；用 `/search`（`project_name` 精确匹配、可选 connector 过滤）与 `/projects/detail` 解析；歧义时列候选并失败；`--project-id/--file-id` 保留 | 现有 `/search`、`/projects/detail`；A2 连接器名称可选 | Agent 仍可用 ID（来自 MCP 结果），不需要用户理解 UUID；解析在共享下载工具内做（Go agentcli；旧 Node 同步或淘汰）。 |
| 连接器创建/命名 | 创建时可带可选名称：Web 默认自动名（如 `<display_name> 的连接器`），或弹窗预填可改；`setup` 自动名 `<hostname>`；无名称旧连接器回退显示 | A2 `Connector.name` | 避免为起名强制多一步；后续可加 `POST /connectors/update`（可选）。 |
| 用户选择器 | 保留 `a1d6504` 的搜索/选择与按 ID 匹配能力；主标签仅“显示名（@用户名）”；UUID 放 tooltip/技术详情/仅在按 ID 搜索命中时显示 | 现有 candidate 接口 | 不要求用户输入 UUID；输入 ID 仍可作为高级匹配方式。 |

### 4.3 折叠高级 ID 筛选

**授权页（`GrantsPage.tsx`）**

- 主筛选区：状态、动作、资源类型、资源选择器、主体类型（可选主体选择器）；文案全部中文业务标签。
- 可折叠区「高级筛选（按 ID）」：`资源 ID`（保留 `data-testid="grant-filter-resource-id"`）、`主体 ID`（新增可选，API 已支持 `subject_id`）。
- 折叠默认关闭；当 `applied.resource_id` / `applied.subject_id` 有值（例如从旧链接/复制筛选）时自动展开并在摘要提示“正在按资源 ID 筛选”；提供“清除 ID 条件”。
- `hasFilters`、空态、重置逻辑覆盖高级条件；若高级 ID 与选择器同时存在，以显式高级值为准或提交时提示冲突（最小：选择器修改会清空对应高级 ID，反之亦然）。
- CSS：新增轻量 `.advanced-filters`/`<details>` 样式，不引入 UI 库。

**审计页（`AuditPage.tsx`）**

- 主筛选区：动作（中文）、决策（中文）、时间范围、每页条数；（可选操作者用户名）。
- 可折叠区「高级筛选（按 ID/协议字段）」：`actor_id`、`resource_type`、`resource_id`；标签可带协议名，避免技术字段出现在主区；保留 `data-testid="audit-actor-id"`、`audit-resource-id`、`audit-resource-type`。
- 折叠默认关闭；有高级条件时自动展开并提示；重置清空全部。
- 若本轮不做操作者选择器：至少有“用户名”文本过滤（A3）或保留高级 ID；审计页原本偏技术，折叠即可满足 spec“审计高级 ID 筛选可折叠”。

**其他**

- 不在 URL 中新增 UUID 筛选参数（现有 URL 只存业务筛选；保持现状）。
- 前端辅助函数：`format.ts` 的 `resolveUserLabel`/`resolveGroupLabel` 不再拼 UUID；`subjectDisplay` 的 `raw` 仅用于 `title`/技术详情；`resourceIndex.ts` 的回退与详情同样去 UUID。

### 4.4 `setup` 精简与默认推导

**目标**：首次交互约 6–8 个主问题；高级字段静默派生并在摘要展示；已有配置重跑默认整段沿用；所有高级值都有对应 CLI 参数覆盖；不弱化 CA 信任安全步骤。

**建议首次交互顺序**：

1. **中心 URL**：默认 `localhost` / `center.feedstock.internal` / 自定义（保留现有菜单；已有配置时默认沿用且可直接回车）。
2. **部署 CA 信任**：默认下载/复用已有；核对指纹；系统信任确认（默认是）；不跳过/不自动信任。
3. **认证**：已有 PAT（文件/粘贴，默认仅文件存在时）或“登录创建新 PAT”；需要时输入用户名/密码；强制改密。
4. **连接器身份**：新建（默认，自动名 `<hostname>`）或“选择已有连接器”（`/connectors/list` 列表）；选中已有后提示凭据（`--connector-credential-file` 或隐藏输入）；校验 owner。
5. **（登录路径）创建 PAT**：自动使用默认名 `feedstock-connector-<hostname>`，不再询问；输出 PAT 文件位置。
6. **证书与配置**：自动申请 TLS、派生全部网络/存储/来源参数、写 `connector.json`；输出摘要。
7. **历史配置重跑**：若安装目录存在有效 `connector.json` + 记录，默认全部沿用（含连接器身份、PAT、CA、TLS、网络/存储），只展示摘要/询问是否修改；修改通过显式参数或高级入口。

**建议保留/删除的提示**：

- 保留：中心 URL（首次）、CA 指纹核对、系统信任确认、用户名/密码、强制改密两次、连接器身份（新建/选择已有）、复用凭据输入（如未从文件提供）、PAT 来源（登录创建/已有文件）。
- 静默派生：安装目录（未传时 cwd）、listen_host、listen_port、mcp_listen_port、external_ip、public_fetch_origin、extra_sans、local_api_url、storage_dir、software_version、heartbeat_interval_ms、allowed_origins、TLS 自动签发、已有 CA/证书复用。
- 仅在异常时提示：派生端口占用/冲突/越界时给出 `--listen-port` / `--mcp-port` 的具体提示（可交互重试，但不是常规问卷）；derive 失败不要落到“逐项回车”的默认问法。
- 高级覆盖入口：保留全部现有标志（`--listen-host/--listen-port/--mcp-port/--external-ip/--public-fetch-origin/--extra-san/--local-api-url/--storage-dir/--software-version/--heartbeat-interval-ms/--allowed-origins/--tls-cert-file/--tls-key-file/--connector-id` 等）；帮助分组为“常用参数”和“高级/覆盖参数”。
- 非交互：继续按现有规则派生；复用只走 `--connector-id`（可选 `--connector-name`）；缺必需输入直接失败并给出对应参数提示；不改变 CA 指纹失败语义。
- 测试：`setup-interactive.test.ts` 的“至少 20 prompts”及具体答案序列需重写为“主问题 + 派生值断言 + 异常端口重试”；`fake-setup-center.ts` 增加 `/connectors/list` 与连接器 `name`；`setup-noninteractive.test.ts` 增加名称/列表相关覆盖；`tests/connector/test-global-cli.sh`/`test-control-entry.sh` 中 setup 帮助断言同步。

### 4.5 技术信息降级与文案

- **卡片/列表主区域**：只放名称、路径、用户名、状态、业务时间；`授权 ID`、`项目 ID`、`文件 ID`、`连接器 ID`、`用户/组 ID` 移入折叠技术详情或 tooltip/复制按钮。
- **详情页**：`ManagePage` 项目/文件 meta 的技术字段统一收进“技术详情”（含 ID、完整 SHA-256、深链 ID）；`ProjectDetailModal` 副标题去项目 UUID；文件 hash 截断保留 tooltip。
- **连接器页**：名称为主；ID 可复制；配置片段保留但标注为技术配置；确认弹窗用名称。
- **组/用户管理**：组卡片去组 UUID；成员行去 user_id；编辑弹窗副标题去 ID（或放技术详情）。
- **错误/帮助文案**：
  - setup 帮助/错误/摘要不再用 UUID 指代连接器；
  - download 帮助/错误优先名称/路径，ID 标高级/可从 MCP 结果复制；
  - `GrantsPage.tsx:363-366`、`TodosPage.tsx:310-312`、`AuditPage.tsx:426-431` 中“可能显示为用户 ID/仅展示 ID/缺创建者”等缺口说明在相应 API 实现后删除或改为“技术详情可查看原始 ID”。
- **验收保持**：`docs/design/acceptance.md` 的审计字段完整、E2E 9 列/请求事件 ID 断言通过“可展开技术详情”或“次要列”方式保留；测试更新为“主列名称 + 技术详情含 ID”。

---

## 5. API 增补清单（只向后兼容，spec 先行）

> 变更顺序：`spec/`（OpenAPI/JSON Schema/README）→ `src/core` → 表面 → SDK 生成物 → 契约测试/示例 → 文档 → Web/CLI。所有响应新增字段均为**可选**；不删除/改名现有字段；不改变请求必填项；错误码不新增（除非校验失败沿用 `422 validation.failed`）。

### 5.1 A1：`Grant` 响应名称解析与创建者/期限字段

**涉及端点**：`POST /grants/list`（主目标）；`POST /grants/create|approve|reject|revoke` 的 `Grant` 响应同 schema，建议一并补充（或明确仅 list 补充，但同 schema 下建议一致）。

**建议响应 schema**（在 `spec/openapi/center-v1.yaml` 新增/调整组件；保留 `ResourceRef`/`SubjectRef` 作为请求模型）：

```yaml
GrantResource:            # 用于 Grant.resources
  type: object
  additionalProperties: false
  required: [type, id]
  properties:
    type: { type: string, enum: [project, file] }
    id: { type: string, format: uuid }
    project_id: { type: string, format: uuid }   # 可选；file 的所属项目；project 等于 id
    project_name: { type: string, minLength: 1, maxLength: 200 }  # 可选；资源对调用方可见时
    file_path: { type: string, minLength: 1, maxLength: 4096 }    # 可选；仅 file 且可见
    classification: { type: string, enum: [L1, L2] }              # 可选；资源可见时
    owner: { $ref: '#/components/schemas/UserRef' }               # 可选；资源可见时

GrantSubject:             # 用于 Grant.subject
  type: object
  additionalProperties: false
  required: [type, id]
  properties:
    type: { type: string, enum: [user, group] }
    id: { type: string, format: uuid }
    display_name: { type: string, minLength: 1 }  # user.display_name 或 group.name
    username: { type: string, minLength: 1, maxLength: 64 } # 仅 user

Grant:                    # 现有 required 不变；新增可选字段
  # ... 现有属性 ...
  resources: { type: array, items: { $ref: '#/components/schemas/GrantResource' } }
  subject: { $ref: '#/components/schemas/GrantSubject' }
  created_by: { $ref: '#/components/schemas/UserRef' }   # 可选；发起人
  requested_days: { type: integer, minimum: 1, maximum: 3650 } # 可选
```

- **向后兼容性**：仅新增可选属性；旧客户端忽略未知字段即可；`GrantCreateRequest.resources` 仍引用 `ResourceRef`、`subject` 仍引用 `SubjectRef`，请求体不变。SDK 生成类型为结构超集，属增补。
- **可见性/隐私规则（必须写入 spec/README 与 docs/current.md）**：
  - 仅对调用方本来可见的授权补充；不改变 `/grants/list` 范围（`grantScopeSQL`）。
  - `resources[].project_id/project_name/file_path/classification/owner` 仅在调用方可查看该资源（owner/admin/可见/有效授权）时返回；hidden/已删除/不可见资源只保留 `type/id`，不返回父项目/名称/owner/密级，避免借授权响应探测隐藏资源。
  - `subject.display_name/username` 仅对可见授权补充；不提供按名称搜索用户或枚举全部用户的能力（`/grants/subject-candidates` 的权限边界不变）。
  - `created_by` 暴露发起人 ID/显示名给授权参与者（用于区分“我发起的”与审批/受益关系）；与现有 `decided_by` 同级，需在业务规则中确认可接受。
- **实现落点**：`src/core/grants/grants.go`（响应类型）、`list.go`（当前只查 `resource_type, resource_id`，需按项目/文件/owner 补齐；可批量 join/分批查询，避免 N+1）、`create.go`/`state.go` 的响应组装；`src/surfaces/http/grants_handlers.go` 无需新参数；如列表加载资源上下文，注意不可见资源过滤与性能。
- **前端使用**：`types.ts`、`GrantsPage/TodosPage/ManagePage/GrantCard/GrantDialogs`、`resourceIndex.ts`（列表不再调用）、`directory.ts`（仅创建候选）、`format.ts`（回退去 UUID）、`permissions.ts`（`canRevokeGrant` 可用 `created_by`，`isResourceOwner` 可用 `owner`/`project_id`，缺失保守降级）。
- **契约/测试/文档**：`spec/openapi/center-v1.yaml`、`spec/README.md` 第 8 节、`docs/current.md`（Grant 响应说明/撤销/待办）、`docs/web.md` §2/§8.2、SDK 生成物、`tests/contract/`（schema/OpenAPI/SDK 漂移）、Go 测试（可见/隐藏资源、普通用户/组受益人、创建者、请求天数）、Web 单测/E2E。

### 5.2 A2：连接器名称与项目卡片/详情连接器显示信息

**端点与字段**：

| 端点 | 增补 | 说明 |
| --- | --- | --- |
| `POST /connectors/create` | 可选请求体 `{ "name": string }`（新 `ConnectorCreateRequest`，`additionalProperties:false`，`name` 去空白后 1..128，禁控制字符；空 body 仍接受） | 旧客户端无 body 行为不变；非法 name → `422 validation.failed`；响应 `connector.name` 回显 |
| `Connector`（`/connectors/list`、`/connectors/detail`、创建响应） | `name?: string` | 旧连接器无名称时省略；UI 回退“未命名连接器（所有者）”；不要求唯一 |
| `POST /search` 的 `projectCard` | `connector_name?: string`、`connector_owner?: UserRef` | 仅返回调用方可见项目所属连接器信息；`search-result.json` `additionalProperties:false` 需显式加属性；无名称省略 `connector_name`；`connector_owner` 可选（仅名称也可，owner 可由 `project.owner` 近似，但显式更准确） |
| `POST /projects/detail` 的 `ProjectDetail` | `connector_name?: string`、`connector_owner?: UserRef` | 同上；供管理页/详情弹窗显示连接器名称与所有者 |

- **向后兼容性**：`Connector` 新增可选字段；创建端点新增**可选** body，旧空 body 调用仍成功；`/search`、`/projects/detail` 增加可选字段，旧客户端忽略；`spec/schemas/search-result.json` 为 `additionalProperties:false`，同批放宽/加字段。
- **实现落点**：`src/core/model/model.go`（`Connector.Name *string` 或 `string` + nullable 处理）、新迁移 `src/core/migrations/0003_connector_name.sql`（`name` 可空列；同步 `migrations.go`）、`src/core/connectors/connectors.go`（Create 接收 name、List/Get 扫描）、`src/core/search/search.go`（已 join connectors，取 name/owner 填充卡片）、`src/core/catalog`（ProjectDetail 组装）、`src/surfaces/http/connectors_routes.go`（可选 body 解码、校验）、`src/surfaces/http/search_handlers.go`/catalog handler（响应字段）。无名称旧行回退显示，不做回填（发布前兼容策略允许；若要求统一默认名，可在迁移给默认值，但会增加一次性展示语义）。
- **前端使用**：`ConnectorsPage.tsx`（名称/创建/确认/技术详情）、`DiscoverPage.tsx`（连接器筛选/卡片）、`ManagePage.tsx`（树分组/详情）、`ProjectDetailModal.tsx`、`api.ts`（`createConnector(name?)`）、`types.ts`；`docs/web.md` §2/§8.2。
- **其他消费者**：`setup` 创建连接器时传名称（如 `hostname`），复用列表读名称；`src/connector/src/setup-center.ts` 的 `CenterConnector`/`createConnector` 解析扩展；Go 重写后的 setup 同规则。
- **可选（非本轮必需）**：`POST /connectors/update?connector_id=`（重命名/改标）用于给旧连接器补名称；不要求。

### 5.3 A3：审计查询显示名增补与操作者用户名筛选

**端点**：`POST /audit/query`；共享 schema `spec/schemas/audit-event.json`（`additionalProperties:false` 需显式加字段）。

**建议响应字段**（全部可选；按查询时当前记录解析，不存快照）：

```jsonc
{
  "actor": {
    "type": "user", "id": "...", "username": "...",      // 现有
    "display_name": "张三",                              // 新增：user.display_name
    "connector_name": "财务连接器"                        // 新增：connector actor 的名称（连接器未命名时省略）
  },
  "resource": {
    "type": "project", "id": "...", "project_id": "...", "connector_id": "...", "path": "...",
    "group_name": "运营组",                              // 现有
    "display_name": "2026 年度经营分析",                  // 新增：通用可读标签（项目名/文件名/用户名/组名/连接器名/PAT 名）
    "project_name": "2026 年度经营分析",                  // 新增：project/file 资源可见时
    "connector_name": "财务连接器"                        // 新增：connector/project/file 资源可见时
  }
}
```

- **语义建议**：`resource.display_name` 为 best-effort 通用标签：user → 显示名；group → 组名；project → 项目名；file → `project_name / path`（或至少 path）；connector → 连接器名；pat → PAT 名称；grant/ticket 等其他资源类型可省略或后续补充。`group_name` 保留兼容，`display_name` 可同时填组名。
- **可见性/隐私规则**：仅对 `audit/query` 已经返回的可见事件补充；不改变审计范围 SQL。资源名称仅当调用方按当前策略可查看该资源时返回（hidden/已删除资源不泄露名称/父项目；若事件本身可见但资源不可见，只保留现有 ID 字段）。`actor.display_name` 与既有 `actor.username` 同一范围；不对外开放用户枚举。
- **筛选增补**：`POST /audit/query` 增加可选查询参数 `actor_username`（`string`，按当前用户记录精确匹配 username，去空白；大小写规则在 spec 明确）；`actor_id`、`resource_id` 保留（高级/自动化）。`resource_type` 保持现有自由字符串枚举；是否新增 `resource_name` 不做（名称过滤会与可见性/索引耦合，最小不增）。
- **实现落点**：`src/core/audit/audit.go`（当前 join `users`+`groups`，扩展 join `projects`/`files`/`connectors`/`pats` 或按结果批量解析；`AuditEvent` 扫描/组装；`actor_username` 过滤条件）、`src/core/model/model.go`（`AuditActor`/`AuditResource` 新字段）、查询参数解析（`audit_routes.go`/handler）、测试。
- **前端使用**：`types.ts`（AuditEvent/AuditFilters）、`AuditPage.tsx`（主列名称优先、技术详情原始 ID、`actor_username` 输入/可选选择器）；`docs/web.md:37,§8.2`、`docs/current.md:204`、`spec/README.md` 第 8 节。
- **可选 A4（非最小必需）**：`POST /audit/actors`（只读、按可见审计范围去重，返回 `{type,id,username?,display_name?,connector_name?}`）用于审计操作者下拉选择器；不提供该端点时用 `actor_username` + 高级 ID 即可满足“主流程不要求 UUID”。是否做由 lead/产品定。

### 5.4 名称解析的安全/隐私约束（三组增补共同适用）

1. **不做全量枚举**：所有名称补充绑定到“已可见的授权/事件/项目”；不改变 `/users/list`、`/grants/subject-candidates`、`/groups/members/candidates` 的权限边界；不新增按姓名列全部用户的接口。
2. **hidden/已删除资源**：授权/审计中不可见资源只保留原有 ID，不返回项目名/路径/owner/连接器名/组名之外的新名称；避免通过增补字段探测隐藏资源存在性或名称。
3. **不存名称快照**：名称在查询时读取当前记录，用户改显示名、组改名、项目改名后新查询即反映；旧事件不回溯改写。
4. **不用于授权裁决**：`owner`/`created_by` 等仅辅助前端展示；服务端仍按原策略裁决，客户端不得因名称缺失/存在放宽判断（缺失时保守降级）。
5. **日志/错误**：新增字段只出现在响应；日志不打印名称/ID/凭据；错误仍按 problem 规则。
6. **契约测试**：正例覆盖名称存在；负例覆盖不可见资源不返回名称、未授权用户不能列全部用户；schema `additionalProperties:false` 同步。

### 5.5 可选/不建议项

- **不建议**：为“避免 UUID”而放宽 `/users/list`、`/connectors/list` 或新增按姓名枚举全部用户的接口；为方便而把 `connector_id` 从 `connector.json` 移除；改变 `/search` 现有按 `connector_id` 过滤的语义；让 setup 自动信任 CA 或跳过指纹；删除审计原始字段。
- **可另行评估（非本轮最小）**：`POST /connectors/update` 重命名；`POST /audit/actors` 操作者候选；`Grant` 分页（`/grants/list` 仍返回数组，文档已列为限制）；`pending_expires_at` 显式区分待批截止与授权到期。
- **MCP/CLI 契约**：若 download 增加名称参数，`spec/mcp/README.md`、`spec/mcp/tools.json`（description）、`spec/mcp/server.json` 的 instructions、`spec/mcp/examples/initialize.result.json`、`docs/mcp.md`、`docs/connector.md` 需同批更新；不改变 MCP 三个工具及其输入参数（仍为 `project_id`/`file_id`，由 agent 使用）。这不是中心 HTTP API 变更，但属于对外契约变更，仍需 spec 先行与 `contract-check`。

---

## 6. 需修改文件清单

> 仅列与本次交互/ID 去 UUID 相关的改动面；具体实现可按“先 spec/后端，再 Web/setup/CLI，再测试/文档”分批。写范围严格限制在各自 issue 的 write scope。

### 6.1 前端（`web/`）

- 契约/类型与 API：`web/src/types.ts`、`web/src/lib/api.ts`（`createConnector(name?)`；如引入 `/audit/actors` 加封装；Grant/Connector/AuditEvent 类型）。
- 展示/解析辅助：`web/src/lib/format.ts`、`web/src/lib/directory.ts`、`web/src/lib/resourceIndex.ts`、`web/src/lib/userPicker.ts`（仅文案/UUID 展示策略，匹配逻辑可保留）、`web/src/lib/permissions.ts`（可选：使用 `created_by`/`owner`/`project_id`，缺失保守回退）。
- 页面：`web/src/pages/GrantsPage.tsx`、`TodosPage.tsx`、`AuditPage.tsx`、`ManagePage.tsx`、`DiscoverPage.tsx`、`GroupsPage.tsx`、`UsersPage.tsx`、`ConnectorsPage.tsx`、`PatsPage.tsx`（仅 W-47 小改，可选）。
- 组件：`web/src/components/GrantCard.tsx`、`GrantDialogs.tsx`、`ProjectDetailModal.tsx`、`EditModals.tsx`、`UserCombobox.tsx`、`ui.tsx`（如需通用折叠/技术详情组件）、`styles.css`（高级筛选、技术详情、折叠样式）。
- Web 单测：`web/test/format.test.ts`、`directory.test.ts`、`permissions.test.ts`、`userPicker.test.ts`（按需）、`api.test.ts`（如新增方法/字段）。
- Web E2E：`tests/web/e2e/04-manage.spec.cjs`（选择器 UUID 断言）、`06-users-groups-audit.spec.cjs`（组/成员 UUID、审计 9 列/原始 ID 断言、过滤交互）、`02-pat-connectors.spec.cjs`（连接器名称/创建流程如变）、`03-discover.spec.cjs`/`05-grant-download.spec.cjs`（连接器标签/名称断言如变）；`tests/web/helpers/` 如选择器交互辅助变化。
- 构建/验证：`web/dist` 由构建生成；改 `web/` 后按 `docs/web.md:5.2` 重新构建并由中心提供；`web/src/lib/resourceIndex.ts` 简并后检查 `tests/web` 相关等待/网络。

### 6.2 `setup`（当前 TS；M2 将 Go 重写）

- `src/connector/src/setup.ts`（主流程提示精简、默认派生、`connectors/list` 选择、输出/摘要/错误文案、帮助分组、顺序调整）。
- `src/connector/src/setup-center.ts`（`listConnectors`、`CenterConnector.name`、`createConnector` 可选 name、协议解析）。
- `src/connector/test/helpers/fake-setup-center.ts`（新增 `/connectors/list`、name 字段、选择器测试数据）。
- `src/connector/test/setup-interactive.test.ts`（重写答案序列/提示断言）、`setup-noninteractive.test.ts`、`setup-auth.test.ts`、`setup-ca-tls.test.ts`（如顺序/输出变化）。
- `docs/connector-setup.md`（§3 交互流程、§4 非交互、§6 所有权、§7 摘要/输出与 `--connector-id` 定位）。
- M2 Go 重写目标：`src/cmd/feedstock-connector`（尚未实现）与 `src/internal/connector/*`；需把上述交互要求作为 Go setup 验收口径，不建议照搬 TS 的 20+ 提示流程。
- 相关安装器/控制入口：`scripts/install-connector*.sh`、`scripts/connector-control.sh` 的 setup 透传/帮助（如新增/调整输出）；`tests/connector/test-*.sh` 的 setup 帮助/流程断言。

### 6.3 CLI / 脚本 / download

- `scripts/connector-cli.sh`（download 参数校验/帮助/错误；setup 帮助如联动）。
- `scripts/connector-control.sh`（`parse_download_args`、`print_help_download`、`cmd_download_*` 人类输出、`mcp config` 的 `download_command` 模板、setup 帮助）。
- 新 Go agent CLI：`src/internal/agentcli/download.go`（名称/路径解析、歧义处理、输出）、`src/internal/agentcli/http.go`（`nextStepForProblem` 文案）、`src/internal/agentcli/agentcli_test.go`（新参数/歧义/ID 兼容/输出断言）、`src/cmd/feedstock-connector-download/main.go`（入口无需逻辑变更）。
- 旧 Node（若过渡期保留）：`src/connector/src/download.ts`、`src/connector/src/cli.ts`；与 Go 实现保持参数/输出一致或在移除 Node 时一并删除。
- 文档/契约：`docs/connector.md`（全局 CLI/download 参数与输出）、`docs/mcp.md`（§7 下载闭环、示例）、`spec/mcp/README.md`、`spec/mcp/tools.json`（description）、`spec/mcp/server.json`（instructions）、`spec/mcp/examples/initialize.result.json`；`docs/connector-setup.md` 中 download 示例。
- 测试：`tests/connector/test-global-cli.sh`、`test-control-entry.sh`、`test-container-install.sh`、`test-standalone-install.sh`、`test-windows-files.sh`（帮助/参数校验/输出/透传断言）。

### 6.4 后端与契约（spec 先行）

- `spec/openapi/center-v1.yaml`：A1（GrantResource/GrantSubject/Grant 字段）、A2（Connector.name、ConnectorCreateRequest、Search projectCard、ProjectDetail）、A3（audit query `actor_username`，若做 `/audit/actors` 加路径）；`spec/schemas/search-result.json`、`spec/schemas/audit-event.json`；`spec/README.md` 第 8 节；`docs/current.md`（Grant 响应/审计显示/授权主体显示/目录枚举边界）；`docs/web.md`（§2/§6.5/§8.1/§8.2）。
- SDK：重新生成 `src/sdk/ts/center.d.ts`、`src/sdk/go/center/types.gen.go`（`src/sdk/README.md` 流程）；确保 `scripts/contract-check.sh` 通过。
- 核心/表面：
  - Grants：`src/core/grants/{grants,list,create,state}.go`、相应测试；
  - Connectors：`src/core/model/model.go`、`src/core/migrations/0003_*.sql`+`migrations.go`、`src/core/connectors/connectors.go`、`src/surfaces/http/connectors_routes.go`；
  - Search/Project：`src/core/search/search.go`、`src/core/catalog/*`（ProjectDetail 组装）、`src/surfaces/http/search_handlers.go`、`catalog_handlers.go`；
  - Audit：`src/core/audit/audit.go`、`src/surfaces/http/audit_routes.go`、测试；
  - 若做 `/audit/actors`：新增 handler/route/spec/测试。
- 契约/集成测试：`tests/contract/test_openapi_contract.py`、`test_json_schemas.py`、`test_sdk_artifacts.py`、`test_contract_docs.py`、`tests/contract/fixtures/*`（Search/Audit/Grant 示例如受影响）；`tests/center/*`（grants/connectors/search/audit）；`tests/web/global-setup.cjs`（如测试数据需连接器名称/记录）。
- 文档：`docs/web.md`（重点，见 7.1）、`docs/current.md`、`docs/connector-setup.md`、`docs/connector.md`、`docs/mcp.md`、`spec/README.md`、`spec/mcp/*`、`docs/acceptance-record.md`（若影响验收证据，按实际运行更新，不预写通过）。

---

## 7. `docs/web.md` 契约缺口与需同步修订

### 7.1 现有表述中的缺口/过时点

| 位置 | 现状 | 问题/应如何更新 |
| --- | --- | --- |
| `docs/web.md:32` | `/grants` 行写“个人受益人使用可搜索用户选择器（按姓名/用户名/用户 ID 匹配，展示显示名（@用户名）与 UUID）” | 该行仍把 UUID 展示作为契约，并把 `resource_id` 列为页面过滤；A1 后应更新为“按姓名/用户名（可选 ID）搜索；主标签显示名（@用户名），UUID 收进技术提示/按需显示”；筛选列改为“业务条件 + 资源选择器；高级 ID 折叠”。 |
| `docs/web.md:36` | `/groups` 行已写“可搜索输入框…；非负责人仅见组名/负责人” | 基本正确；应与 `docs/web.md:236` 的“按 UUID 添加”统一；明确成员行/组卡不再展示 UUID 主文本（W-44/W-45）。 |
| `docs/web.md:37` | `/audit` 行写“过滤（action/actor_id/resource_type/resource_id/decision/from/to）”“展示全部约定字段（…操作者用户名 + ID…请求 ID、事件 ID）” | 主筛选改为业务条件 + 高级折叠；原始 ID 降级到技术详情；A3 后补充显示名字段；保留“全部约定字段仍可查看/复制”。 |
| `docs/web.md:236` | E2E 覆盖表“组 owner 管理成员（移除/按 UUID 添加）” | 与 `a1d6504` 后的可搜索选择器及本次目标不符；改为“按姓名/用户名添加（可选按 ID 搜索）”。 |
| `docs/web.md:268` | §8.1 “待办/授权资源解析…`/grants/list` 只返回资源 ID…触发 `project.view` 审计” | A1 落地后改写为“服务端返回可见资源名称/owner；列表不再二次解析；不可见资源显示为不可见占位”；旧限制保留为“不可见资源信息仍受可见性限制”。 |
| `docs/web.md:275` | 标题“### 8.2 契约缺口（不擅自扩接口）” | 与本分支“允许向后兼容 API 增补”冲突；改为“已知限制与已确认增补”或分“已增补/仍缺口”，按 `spec/README.md` 记录 A1–A3。 |
| `docs/web.md:277-280` | §8.2.1 Grant 缺创建者、项目 ID、申请期限；普通用户主体回退 UUID；缺创建者导致待办归类不全 | A1 落地后更新为已解决项及字段语义/可见性规则；若保留分页/全量授权限制，移到“仍有限制”。 |
| `docs/web.md:281` | §8.2.2 Connector 无凭据状态字段 | 仍存在（本轮不解决则保留）；若 A2 只加 `name`，不要把 name 写成凭据状态；可在同节新增“连接器原本无名称，A2 增加可选 `name`；旧连接器回退未命名”。 |
| `docs/web.md:282` | §8.2.3 目录枚举边界；输入框显示显示名（@用户名）与 UUID | 更新 UUID 展示策略；说明服务端授权/审计名称补充不改变枚举边界（不开放 `/users/list` 给普通用户）；普通用户不能列全部用户仍成立，但可在可见待办/授权中看到参与者名称。 |
| `docs/web.md:30` | `/manage` 支持 `?project_id=&file_id=` 深链 | 保留；补充“深链含技术 ID 属高级/技术入口，主流程通过页面操作”；说明管理页 ID/hash 收进技术详情。 |
| `docs/web.md:29` | `/discover` 过滤含 connector；卡片含连接器 | 补充连接器名称/所有者显示；不再以 shortId 为主标签。 |
| `docs/web.md:34` | `/connectors` 行“列表…创建（凭据只显示一次）” | 补充连接器名称/创建可选名称/确认用名称；凭据/配置片段保留为技术步骤。 |
| `docs/web.md:2-4,6.2,6.5,6.6` | 状态“已实现并验收（2026-12-17，15 passed）”、`src/connector/dist/server.js`、旧测试数据/通过证据 | 本轮改动后必须重新运行 Web 检查/E2E 后再更新证据；旧“15 passed”不能作为新验收结论。Node 路径相关描述按分支 M2 进展同步（不属本次 UUID 审计范围，但会与 `docs/web.md` 同批过时）。 |

### 7.2 需要新增写入 `docs/web.md` 的契约缺口/规则

1. **连接器人读名称缺失**：`Connector` 仅有 UUID；管理页、发现页、连接器页、项目详情、setup 复用与 `download` 都只能以 UUID/短 ID 指代连接器；普通用户还不能列出他人连接器。A2 增加可选 `name` + 项目卡片/详情 `connector_name/connector_owner`；旧连接器回退“未命名连接器（所有者）”；setup 新建默认命名 `<hostname>`。
2. **授权响应缺资源/主体显示信息**：`/grants/list` 只返回资源/主体 ID；前端二次解析导致普通用户 UUID 回退、额外 `project.view` 审计、项目 >200 时解析失败。A1 补充 `GrantResource`/`GrantSubject`/`created_by`/`requested_days`，并明确不可见资源不泄露名称。
3. **授权资源筛选与审计筛选直接要 UUID**：`GrantsPage` 的 `resource_id` 主输入、`AuditPage` 的 `actor_id`/`resource_id` 主输入；协议字段名暴露在筛选标签。规则：主流程使用业务条件/选择器；原始 ID 仅在可折叠高级筛选/技术详情；保留 `actor_id`/`resource_id` 兼容。
4. **原始 ID 展示没有分层规则**：GrantCard 授权 ID、Manage 项目/文件/连接器 ID + SHA-256、Groups 组 ID/成员 user_id、Audit 原始 actor/resource/request/event ID、Connectors ID、ProjectDetailModal 项目 ID、选择器选项 UUID。规则：主区域展示名称/路径/用户名；ID/hash 收进技术详情/复制/tooltip；`docs/design/acceptance.md` 的审计字段完整性通过技术详情保留。
5. **审计显示名仅覆盖 username/group_name**：project/connector/user 等资源仍只有 ID；A3 增补 `actor.display_name`/`actor.connector_name`、`resource.display_name/project_name/connector_name`；仅可见事件补充、不存快照；`docs/current.md:204` 与 `audit-event.json` 同批更新。
6. **setup 交互与 `docs/web.md` 的关系**：`docs/web.md` 只覆盖 Web；setup 的交互规范在 `docs/connector-setup.md:76-93`，当前逐项提示与 spec“高级字段应默认推导”不符；本审计建议的 setup 主问题/派生表需写入 `docs/connector-setup.md` 与 `docs/connector.md` 的相应章节；`docs/web.md` 可在 §8.2 以“非 Web 表面”引用。
7. **CLI/MCP 下载闭环**：Web 侧 `files/fetch-ticket?file_id=` 属内部技术流程；人类 CLI 的 UUID 输入痛点记录在 `docs/connector.md`/`docs/mcp.md`；如新增名称参数，需更新 `spec/mcp/*` 并保持 MCP 工具输入不变（agent 用 ID）。
8. **可见性/隐私规则需写入契约**：任何名称增补“仅对已可见对象”；不得通过增补实现用户/连接器/隐藏资源枚举；`subject.display_name` 对授权参与者可见的边界；审计资源名对不可见资源省略。
9. **验收口径**：新增验收场景（普通用户待办/授权显示姓名；hidden 资源不泄露名称；授权资源选择器不输入 UUID；审计主列名称+技术详情 ID；setup 列表复用；download 按名称/路径；连接器名称）并更新 `docs/web.md` §6.5 对照与 §6.6 实际运行证据。
10. **可选增补的决策记录**：`POST /audit/actors`、`POST /connectors/update`、`actor_username` 是否本轮做；不做时在 §8.2 记为仍有限制；做了在 `spec/README.md` §8 与 `docs/web.md` 同步。

---

## 8. 测试与验收影响

### 8.1 现有断言必然受影响

- **Web E2E**：
  - `tests/web/e2e/04-manage.spec.cjs:136-141`：断言授权用户选项含 `bob.user_id`；UUID 降级后需改为断言显示名（@用户名），如保留 ID 匹配测试可验证输入 `bob.user_id` 仍能选中但不要求展示 UUID。
  - `tests/web/e2e/06-users-groups-audit.spec.cjs:149,171-174`：组 owner 目前用 `fill(bob.user_id)` 按 ID 匹配添加成员；名称搜索为主后建议改为按显示名/用户名搜索，并保留一条“按 ID 搜索仍可用”的可选断言。
  - `tests/web/e2e/06-users-groups-audit.spec.cjs:235-255`：审计表头 9 列、第 8/9 列（请求 ID/事件 ID）非空、行文本含 `adminUserId`；若 ID 收进技术详情/行展开，需改断言为“展开后含 ID”或保留隐藏文本/次要列；不能简单删除字段。
  - `tests/web/e2e/06-users-groups-audit.spec.cjs:269-278,326,340`：组名展示、行文本含 `bob.user_id`/`alice.user_id`；改为断言操作者用户名/显示名与资源名，原始 ID 在技术详情。
  - `tests/web/e2e/02-pat-connectors.spec.cjs`：连接器卡片主要用 `data-connector-id` 定位，标题/确认文案变化通常不破坏；如创建流程加名称弹窗，需更新步骤。
  - `tests/web/e2e/03-discover.spec.cjs`/`05-grant-download.spec.cjs`：连接器筛选/卡片标签变为名称后，若断言 shortId 需更新；建议保留 `data-*` 定位。
- **Web 单测**：`web/test/format.test.ts:143-155` 断言未知用户回退 `用户 u2`、`用户组 g2`；`web/test/directory.test.ts` 若 `loadDirectoryData` 仅保留创建候选需调整；`web/test/permissions.test.ts` 若 `GrantView` 增加 `created_by`/`owner`/`project_id` 并调整撤销/审批判断需补用例；`web/test/userPicker.test.ts` 按 ID 匹配保留，不受展示降级影响。
- **setup 测试**：`src/connector/test/setup-interactive.test.ts:80` 断言“至少 20 个 prompt”，`86-90` 校验具体提示片段；`137-218` 复用连接器流程需改为列表选择 + 凭据；`403-477` MCP 端口冲突重试需改为派生/异常提示；`fake-setup-center.ts` 需支持 `/connectors/list` 和名称。`setup-noninteractive.test.ts` 中 `--connector-id` 保留，增补名称/列表覆盖；`setup-auth.test.ts`/`setup-ca-tls.test.ts` 如顺序变动需调整。
- **下载/CLI 测试**：`src/internal/agentcli/agentcli_test.go:210,240` 及 `tests/connector/test-global-cli.sh`/`test-control-entry.sh`/`test-container-install.sh` 断言 UUID 帮助/错误；新增名称参数后保留 ID 用例并加名称解析/歧义用例；`src/connector/test/download.test.ts` 如旧 Node 保留需同步。
- **契约测试**：`tests/contract/test_openapi_contract.py`、`test_json_schemas.py`、`test_sdk_artifacts.py`、`test_contract_docs.py` 及 fixtures；`scripts/contract-check.sh` 必须通过。
- **文档门禁**：`scripts/check-docs.sh`（链接/入口预算）；`docs/web.md` 更新时注意行号引用与链接；`docs/connector-setup.md` 交互描述同步。

### 8.2 建议新增/强化的验收用例

1. 普通用户（非 owner、非管理员、非 `manage_grants`）作为组受益人查看待办/授权/管理迷你列表：主体显示姓名/组名，不出现 `用户 <uuid>`；资源可见时显示项目/文件名称；不可见资源显示“当前不可见”占位。
2. 隐藏/已删除资源：授权/审计响应不返回名称/父项目/owner（或按 5.4 规则省略）；不能借增补字段探测隐藏资源。
3. 授权筛选：主流程仅用项目/文件选择器即可筛选出目标授权；高级 UUID 输入可折叠且仍可用；重置正确清除。
4. 审计：普通用户/owner 能看到可见事件的 `actor.username` 与新增显示名/资源名；主列无原始 UUID；技术详情可复制 actor/resource/event/request ID；`actor_username`（若做）过滤生效；范围仍按服务端。
5. 待办分类：`created_by` 正确归类“我发起的待审批申请”；`requested_days` 展示；组受益人/管理者场景与旧行为兼容。
6. 连接器名称：新建带名称/默认名；列表/详情/搜索/项目详情显示名称+所有者；旧未命名连接器回退“未命名连接器（所有者）”；普通用户看不到他人 `/connectors/list` 仍成立。
7. setup：首次交互主问题数量与派生值摘要；复用已有连接器通过列表选择（不再问 UUID），凭据仍必须；owner 校验仍有效；管理员不能选择他人连接器；已有配置重跑不逐项询问；CA 指纹/系统信任安全步骤保持；非交互 `--connector-id` 兼容。
8. download：人类按项目名+文件路径下载成功；ID 参数仍可用；歧义错误列出候选；`--json` 字段保持；MCP/agent 路径用 ID 不受影响；容器/独立/Windows 输出一致。
9. 用户选择器：主标签名称（@用户名）；按姓名/用户名可选；按 ID 搜索仍可用（高级）；UUID 不占主视觉。
10. Web 构建/类型检查/单测、Playwright 真实栈 E2E、`scripts/contract-check.sh`、相关 Go 测试、`scripts/check-docs.sh`；按各分项 README 运行。

---

## 9. 风险、取舍与开放问题

1. **姓名补充的隐私边界**：`subject.display_name` 对组受益人/管理者可见，`created_by` 对参与者可见，连接器 `name/owner` 对可见项目用户可见，审计资源名对可见事件调用方可见。需要 lead/产品确认：是否所有可见授权参与者都可见对方姓名；建议按“仅可见对象”原则执行并在 `docs/current.md` 写明。若更保守：`subject` 仅对 owner/admin/manage/创建者/本人显示姓名，组受益人只显示组名或“申请人（已提交）”——需权衡审批 UX。
2. **连接器名称模型**：新增 `name` 需迁移；旧连接器无名称时回退显示。若不想加 DB 字段，可退化为“所有者 + 创建时间 + 在线”的可读标签（setup 列表可选，但同所有者多连接器辨识度差）；推荐 `name`。
3. **setup 顺序调整**：认证后才能列出连接器，而 CA 信任要在认证前完成（TLS 校验）；因此顺序为“中心 URL → CA/系统信任 → 认证 → 连接器选择/创建 → PAT 创建/证书签发”。注意避免先创建 PAT 再因 owner 校验失败留下副作用（建议先验证选择的连接器 owner，再创建 PAT；但证书签发又需要 PAT/登录会话，使用登录会话可先验证，再用新建 PAT 或会话签发——需在实现时理清）。
4. **连接器名称与 `--connector-name` 歧义**：名称不唯一；`download --project-name` 跨连接器可能重名、同项目多文件一定多路径。必须定义“唯一匹配才继续，否则列候选并退出 2”；保留 ID 作为确定性入口。
5. **`Grant` 资源解析性能与实现成本**：`/grants/list` 当前对资源只做 ID 查询；补名称/owner 需要 join projects/files/users 或二次批量查询，避免 N+1；`created_by` 需要 join users；注意列表无分页（已有限制）与大数据量。审计新增 join 也需注意索引与范围过滤顺序（先 scope 再 join/解析）。
6. **`additionalProperties:false` 与兼容性**：`search-result.json`、`audit-event.json`、OpenAPI Grant/Connector 均严格；所有增补必须同批改 schema+SDK+fixtures+contract tests；旧 JSON 客户端若自行做严格校验，新增字段可能被拒——按本仓库“可向后兼容增补”策略接受，但需在 `spec/README.md`/`docs/web.md` 明确。
7. **`a1d6504` 的 UUID 展示决策**：该提交明确写“展示显示名（@用户名）与 UUID”；本轮若改为“UUID 收进 tooltip/按需”，需要与产品确认是否仍保留 UUID 可见（支持/排障可能希望可复制）。建议：保留按 ID 搜索与可复制技术信息，但主标签不再显示 UUID；这样既满足“不需要理解 UUID”，也不丢失排障能力。
8. **审计字段完整性验收**：将原始 ID/事件 ID/请求 ID 收进技术详情，必须保证 `docs/design/acceptance.md` 与旧 E2E 的“字段完整/9 列”解释一致；需要更新验收表与测试，不能以“隐藏即完成”掩盖字段缺失。
9. **范围与并发**：本分支同时进行 Go 连接器重写（setup/全局 CLI 尚未落地）与中心交付改造；本审计针对当前快照（TS setup、Shell 全局 CLI、Go download 并存）。实现时应避免在即将删除的 Node/Shell 上做过度改造；建议把 setup/CLI 交互目标写成 Go 实现验收口径，同时保持过渡期兼容。
10. **非目标提醒**：本审计不改变 MCP 三工具输入、不新增检索/下载权限、不开放用户/连接器全量枚举、不做 Web 视觉改版；仅调整 ID 展示/输入、setup 交互与必要的只读名称增补。

---

## 10. 附：证据索引（关键文件/行）

- 授权/待办：`web/src/pages/GrantsPage.tsx:53-60,79-101,156-157,231-241,313-366,388`；`TodosPage.tsx:47-60,71-92,113-127,310-312,328,374`；`GrantCard.tsx:78-80`；`GrantDialogs.tsx:511-519,642-652,687-719`；`lib/format.ts:295-333`；`lib/directory.ts:1-39`；`lib/resourceIndex.ts:49-161`；`lib/permissions.ts:134-160`。
- 审计：`web/src/pages/AuditPage.tsx:81-101,148-155,173-290,350-375,392-409,426-431`；`web/src/types.ts:187-228,265-276`。
- 管理/发现/详情：`web/src/pages/ManagePage.tsx:303-333,517-590,650,805-834,950-980,1036`；`DiscoverPage.tsx:172-173,241-260,581-589,649-652`；`ProjectDetailModal.tsx:71-74,97-105,197-200`；`EditModals.tsx:263-267`。
- 连接器/组/用户/令牌：`ConnectorsPage.tsx:59-72,151,181-188,199,285-348`；`GroupsPage.tsx:299-316,360-383,501-505`；`UsersPage.tsx:374-378`；`PatsPage.tsx:311`；`UserCombobox.tsx:35,166-188`。
- setup：`src/connector/src/setup.ts:489-501,1001-1006,1378,1409-1470,1594-1618,1667,1689-1695,1801,1854-2075,2093-2103,2125-2196,2199-2269,2271-2341,2416,2445`；`src/connector/src/setup-center.ts:360-472`；`src/connector/test/setup-interactive.test.ts:37-135,137-218,403-477`；`src/connector/test/helpers/fake-setup-center.ts`；`docs/connector-setup.md:76-93,104,133,139,236-237`。
- CLI/脚本：`scripts/connector-cli.sh:55-130,275-291,1056-1127`；`scripts/connector-control.sh:1858,2284-2302,2389-2486,2566,2606,2629-2638,2797-2812,2977,3149,3216-3241`；`src/internal/agentcli/download.go:22-38,82-97,309-322,425`；`src/internal/agentcli/http.go:147`；`docs/mcp.md:18,83,99,300-309`；`spec/mcp/README.md:20,377`；`spec/mcp/server.json:46`。
- 契约/文档：`docs/web.md:29-37,236,266-286`；`docs/current.md:43,147,204`；`spec/README.md` 第 8 节；`spec/openapi/center-v1.yaml:612-668,861-1040,1039-1155,1244-1356,1836-1898,2038-2160`；`spec/schemas/search-result.json`；`spec/schemas/audit-event.json`。
- 测试：`web/test/format.test.ts:143-155`；`tests/web/e2e/04-manage.spec.cjs:136-141`；`tests/web/e2e/06-users-groups-audit.spec.cjs:149-174,206-278,326,340`；`src/internal/agentcli/agentcli_test.go:210,240`；`tests/contract/*`。
- 最近改动：`a1d6504`（`src/core/grants/subject_candidates.go`、`src/surfaces/http/grants_handlers.go`、`web/src/components/UserCombobox.tsx`、`web/src/components/GrantDialogs.tsx`、`web/src/lib/directory.ts`、`docs/web.md`、`spec/README.md`、`web/test/directory.test.ts`、`tests/web/e2e/04-manage.spec.cjs`）。

---

## 11. 建议实施拆分（供 lead 建 issue 参考）

1. **契约与后端名称增补**：A1 Grant 视图 + A2 Connector.name/搜索连接器信息 + A3 Audit 显示名；同步 spec/SDK/契约测试/docs/current；Go 单测覆盖可见性/隐藏资源。
2. **Web 选择器与折叠筛选**：`GrantsPage` 资源选择器 + 高级折叠；`AuditPage` 高级折叠 + 名称主列/技术详情；`TodosPage` 使用 A1 字段；`ConnectorsPage`/`DiscoverPage`/`ManagePage`/`ProjectDetailModal` 使用 A2；`GroupsPage`/`UsersPage` ID 降级；`UserCombobox` UUID 降级；`GrantCard` 去 ID。
3. **setup 交互重构**：先 TS 参考实现或直接纳入 Go setup 重写；列表选择复用、主问题精简/派生、摘要/帮助/错误文案、fake 中心与测试重写、`docs/connector-setup.md`。
4. **download/CLI 名称入口**：Go agentcli 解析 + shell 参数校验/帮助/输出；MCP/CLI 文档契约更新；测试。
5. **Web E2E 与文档收尾**：更新受影响 E2E（04/06 等），新增验收用例；重跑真实栈并更新 `docs/web.md` §6.5/6.6 证据；`scripts/check-docs.sh`/`contract-check.sh`/相关 Go/连接器门禁。

---

*本文只做审计与方案建议，未修改任何代码；实际实现时如需求/接口命名与本方案不同，请以 spec 先行评审为准，并保持“仅对可见对象补充名称、不扩大枚举、原始 ID 仍可在技术详情获取”的底线。*
