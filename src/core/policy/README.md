# `src/core/policy` — 可见性、原文访问与授权管理权限（T05/T06 复用）

本包是中心**唯一**的可见性/原文访问/管理权限裁决来源。T05（目录、检索、接入）与
T06（授权、审批、ticket）必须调用本包，不得另写一套规则；如现有 API 不够用，在各
自文件内组合调用本包函数，必要时通知 T04/lead 补充。

语义依据：`docs/current.md` 第 3 节、`.scratch/mvp-v1/notes/implementation.md`
3.1/3.2/3.8，以及 `spec/` 契约。

## 1. 数据来源与 `LoadUserGrants`

```go
func LoadUserGrants(ctx context.Context, q store.DBTX, userID uuid.UUID, now time.Time) (*UserGrants, error)
```

- 查询主体：`subject_type='user' AND subject_id=userID`，或
  `subject_type='group' AND subject_id IN (SELECT group_id FROM group_members WHERE user_id=userID)`。
  组授权按**当前**成员关系动态生效；离组立即失效；多组/个人授权取并集。
- 有效（`Active`）：`state='active'` 且 `expires_at IS NOT NULL AND expires_at > now`。
- 待审批（`Pending`）：`state='pending'` 且 `COALESCE(pending_expires_at, expires_at) > now`。
  **T06 写入 pending 授权时必须设置 `pending_expires_at = created_at + GrantPendingTTL`**
  （若同时把 `expires_at` 写成待审批到期时间也可，本包兼容两者）。
- 资源展开：`grant_resources` 全量展开；`grants.Resources` 按 `ordinal` 排序。
  - 项目级资源：`resource_type='project'`、`resource_id=project_id`、`project_id` 必填、`file_id IS NULL`；
  - 文件级资源：`resource_type='file'`、`resource_id=file_id`、`project_id` 必填、`file_id` 填文件 ID。
  - **只返回当前可定位的资源**：文件级资源要求 `files.present=true`（被移出快照的文件不参与
    可见性/访问状态；重新出现在新快照后自动恢复同一 `file_id` 及原授权）；项目级资源要求项目存在。
- 过期记录不返回；策略评估本身不写库（惰性持久化过期由 T06 在授权列表/审批/撤销前完成）。
- `now` 由调用方用 `s.deps.Clock.Now()`（或 `app.NowUTC`）提供。
- `q` 可为 `*pgxpool.Pool` 或 `pgx.Tx`，因此可在事务内复用同一份授权视图。

`app.Deps.Policy`（`*policy.Engine`）提供同签名方法 `LoadUserGrants`；包级函数始终可用。

## 2. 授权集合类型

```go
type GrantResource struct {
    ResourceType   string      // "project" | "file"
    ResourceID     uuid.UUID   // 项目 ID 或文件 ID
    ProjectID      uuid.UUID   // 资源所属项目（项目级与文件级都必须填写）
    FileID         *uuid.UUID  // 仅文件级资源非 nil
    Classification string      // "L1" | "L2"
}
type Grant struct {
    GrantID          uuid.UUID
    SubjectType      string
    SubjectID        uuid.UUID
    Action           string      // view | fetch_raw | manage_grants
    State            string      // active | pending
    ExpiresAt        *time.Time
    PendingExpiresAt *time.Time
    Resources        []GrantResource
}
type UserGrants struct {
    Active  []Grant
    Pending []Grant
}
```

辅助函数（`grants` 传 `ug.Active` 或 `ug.Pending`）：

```go
func HasActiveGrant(grants []Grant, projectID uuid.UUID, fileID *uuid.UUID, actions ...string) bool
func HasPendingGrant(grants []Grant, projectID uuid.UUID, fileID *uuid.UUID, actions ...string) bool
```

- `fileID == nil`：只匹配项目级资源（`resource_type='project'` 且 `resource_id=projectID`）。
- `fileID != nil`：匹配项目级资源（项目级授权覆盖项目下所有文件）或命中该文件的文件级资源。
- `actions` 为空表示任意动作。
- 语义：`fetch_raw` 授权在策略判断中按动作精确匹配（`fetch_raw` 不自动包含 `view` 的授权
  记录；但可见性检查显式接受 `view`/`fetch_raw`/`manage_grants` 三种动作，见下）。
  授权创建/审批时的动作约束（如 `fetch_raw` 仅 L2、`manage_grants` 的 L1 自动生效）由 T06 负责。

> 手工构造 `Grant`（仅单元测试）时，视为资源均 present，且调用方负责只传入属于该用户的
> 授权（主体/组成员匹配由 `LoadUserGrants` 完成）；生产路径请始终使用 `LoadUserGrants`
> 的结果。

## 3. 裁决函数（全部 nil 安全；`grants` 可为 nil，等价空集合）

### 3.1 可见性

```go
func IsAdmin(user *model.User) bool
func IsOwner(user *model.User, project *model.Project) bool
func CanSeeProject(user *model.User, project *model.Project, grants *UserGrants) bool
func CanSeeFile(user *model.User, project *model.Project, file *model.File, grants *UserGrants) bool
```

- `CanSeeProject`：owner/admin → true（含 hidden）；项目 hidden → false；public → true；
  restricted → 存在命中该项目的有效授权（任意动作；项目级，或项目内任一 present 文件的
  文件级授权）。
  **检索/管理页可见**：owner/admin 可见其可见项目；其他用户仅当 `CanSeeProject && 至少一个
  fileVisible` 时项目才出现（T05 自行组合 `CanSeeFile`）。
- `CanSeeFile`：`present=false` → false（owner/admin 也不再列出/可见）；owner/admin → true
  （含 hidden）；项目或文件 hidden → false；项目与文件都 public → true；否则存在命中该
  文件的有效授权（动作 `view`/`fetch_raw`/`manage_grants`，文件级或项目级）→ true。
- 不可见资源一律映射 `404 resource.not_found`（不泄露存在性）；可见但动作不允许映射
  `403 access.denied`（HTTP 层/T05/T06 负责）。

### 3.2 原文访问与访问状态

```go
func CanFetchRaw(user *model.User, project *model.Project, file *model.File, grants *UserGrants) bool
func FileAccessStatus(user *model.User, project *model.Project, file *model.File, grants *UserGrants) string
func AccessSummary(user *model.User, project *model.Project, files []model.File, grants *UserGrants) string
```

- `CanFetchRaw`：先过 `CanSeeFile`（不可见 → false）；owner → true；**非 owner 且项目或文件
  hidden → false（含 admin 与持有效 `fetch_raw` 授权者；`docs/current.md` 3.4、T07 A1）**；
  非 hidden 时 L1 → true（可见即可取；admin 非 owner 可取可见的非 hidden L1）；L2 → 仅 owner
  或有效 `fetch_raw` 授权（文件级或项目级）；**admin 不因管理员身份获得 L2 原文**。
  hidden 对非 owner 阻断原文（即使描述符对 admin 可见、或旧授权仍保留）；恢复可见后旧授权
  重新生效；owner 始终可取自己的 hidden 文件。
- `FileAccessStatus` 顺序：`owner` → **非 owner 且项目/文件 hidden → `requestable`** → `direct`
  （非 owner、非 hidden、`classification='L1'` 且文件对调用者可见）→ `granted`（非 hidden，
  存在命中该文件的有效 `fetch_raw`）→ `pending`（非 hidden，存在命中该文件、未超过待审批期
  的 `fetch_raw`）→ `requestable`。常量：`AccessOwner/AccessDirect/AccessGranted/
  AccessPending/AccessRequestable`。对 hidden 非 owner（含 admin 可见的 hidden 描述符与持
  授权者）不得返回 `direct`/`granted`。
- `AccessSummary`：`files` 为“考虑中的文件集合”（有 q 时为匹配到的可见文件，无 q 时为调用者
  可见的 present 文件），由调用方过滤可见性后传入。空集合 → `requestable`；全部状态 ∈
  {owner,direct,granted} → `direct`；至少一个 ∈ → `partial`；否则 `requestable`。
  常量：`SummaryDirect/SummaryPartial/SummaryRequestable`。

### 3.3 管理与更新

```go
func CanManageProjectGrants(user *model.User, project *model.Project, grants *UserGrants) bool
func CanManageFileGrants(user *model.User, project *model.Project, file *model.File, grants *UserGrants) bool
func CanUpdateProject(user *model.User, project *model.Project, grants *UserGrants) bool
func CanUpdateFile(user *model.User, project *model.Project, file *model.File, grants *UserGrants) bool
func CanChangeProjectDiscoverability(user *model.User, project *model.Project) bool
func CanChangeFileDiscoverability(user *model.User, project *model.Project) bool
```

- `CanManageProjectGrants`：owner/admin；或有效**项目级** `manage_grants`（hidden 项目除外）。
  用于管理项目整体的普通授权（T06 的主动发起/审批/撤销范围判定）；注意 T06 规则中
  “管理者不能转授/强制撤销 `manage_grants`”“审批/受益人等更细约束”仍由 T06 在本函数之上组合。
- `CanManageFileGrants`：owner/admin；或有效项目级 `manage_grants`；或命中该文件的有效
  文件级 `manage_grants`（hidden 项目/文件除外）。
- `CanUpdateProject`：owner/admin，或有效项目级 `manage_grants`（hidden 除外）→ 可改
  `project_summary` / `tags`。**discoverability 只能由 `CanChangeProjectDiscoverability`
  （owner/admin）修改**；T05 在 handler 中同时检查两项，并给出 403 审计。
- `CanUpdateFile`：owner/admin，或有效**项目级** `manage_grants`（hidden 除外）→ 可改
  `summary`；**文件级 `manage_grants` 只能管理该文件授权，不能修改文件摘要（T07 A2、
  `docs/current.md` 8.4）**；`present=false` 的文件对所有人返回 false（不可见）。
  discoverability 仅 `CanChangeFileDiscoverability`（owner/admin）可改。
- 管理权持有者不能修改密级、所有者、资源身份或 discoverability（T05/T06 保证请求 schema
  不提供这些字段；discoverability 用上面的 CanChange* 判定）。
- 组授权 `manage_grants`：成员可管理普通授权（`CanManage*` 返回 true），但 T06 必须禁止
  成员创建/转授 `manage_grants`（“组授权 manage_grants 的成员可管理普通授权，但不能创建
  manage_grants”）。
- `CanUpdateProject` / `CanUpdateFile` 不检查 `grant_resources` 中资源的 present 状态：
  `CanManageFileGrants` 对已移除文件仍按授权返回 true（授权记录保留，T06 若从资源解析入口
  已做 404 则无影响）；文件更新请用 `CanUpdateFile`（要求 present）。

## 4. T05/T06 推荐用法

```go
ug, err := s.loadGrants(ctx, user) // 内部：policy.LoadUserGrants(ctx, s.deps.Pool, user.UserID, s.deps.Clock.Now())
// 或 policy.LoadUserGrants(ctx, s.deps.Pool, user.UserID, s.deps.Clock.Now())

visible := policy.CanSeeProject(user, project, ug)
fileVisible := policy.CanSeeFile(user, project, file, ug)
status := policy.FileAccessStatus(user, project, file, ug)
canFetch := policy.CanFetchRaw(user, project, file, ug)
summary := policy.AccessSummary(user, project, visibleFiles, ug)
```

HTTP 层 `Server` 提供 `s.loadGrants(ctx, user)`（见 `src/surfaces/http/helpers.go`）。

## 5. 与 notes/契约的偏差/说明

- `CanSeeProject` 的规则 4 中“任一 present 文件”由 `LoadUserGrants` 过滤 absent 文件资源
  保证；因此 `CanSeeProject` 不需要额外文件列表参数（与 ticket 签名一致）。
- admin 对 hidden L1 的原文访问：T07 A1 起以 `docs/current.md` 3.4 为准——hidden 对任何密级都
  阻断非所有者取数；admin 仍可查看 hidden 描述符（检索/详情），但不能取原文（含 L1、含持有
  有效授权）；owner 仍可取自己的 hidden 文件。`FileAccessStatus` 对 hidden 非 owner 统一返回
  `requestable`。
- `HasActiveGrant/HasPendingGrant` 对 `fileID != nil` 会匹配项目级授权；若调用方只想要文件级
  授权（例如 T06 判断“文件级 manage_grants”），请遍历 `grant.Resources` 自行限定
  `ResourceType=="file"`——`CanManageFileGrants` 已按“项目级或文件级”正确实现，无需额外判断。
