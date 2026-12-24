// Package policy 是中心唯一的可见性、原文访问与授权管理权限裁决来源。
//
// （目录/检索/接入）与 （授权/ticket）必须复用本包，不得各自另写一套
// 可见性规则。完整 API 与语义见 src/core/policy/README.md。
package policy

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/model"
	"github.com/original-coding/feedstock/src/core/store"
)

// 文件访问状态（FileDetail.access_status / matchedFile.access_status）。
const (
	AccessOwner       = "owner"
	AccessDirect      = "direct"
	AccessGranted     = "granted"
	AccessPending     = "pending"
	AccessRequestable = "requestable"

	// 项目卡片访问汇总（SearchPage.access_summary）。
	SummaryDirect      = "direct"
	SummaryPartial     = "partial"
	SummaryRequestable = "requestable"
)

// GrantResource 是策略评估视角下的一条授权资源。
//
// 约定（与 grant_resources 表一致）：
//   - 项目级授权：ResourceType=project、ResourceID=项目 ID、ProjectID=项目 ID、FileID=nil；
//   - 文件级授权：ResourceType=file、ResourceID=文件 ID、ProjectID=文件所属项目、FileID=文件 ID。
type GrantResource struct {
	ResourceType   string
	ResourceID     uuid.UUID
	ProjectID      uuid.UUID
	FileID         *uuid.UUID
	Classification string
}

// Grant 是策略评估视角下的一条授权（含展开后的资源）。
type Grant struct {
	GrantID          uuid.UUID
	SubjectType      string
	SubjectID        uuid.UUID
	Action           string
	State            string
	ExpiresAt        *time.Time
	PendingExpiresAt *time.Time
	Resources        []GrantResource
}

// UserGrants 是某个用户当前有效的授权集合：
//   - Active：state=active 且未过期（now < expires_at）的授权，展开资源；
//   - Pending：state=pending 且未超过待审批期（now < pending_expires_at）的授权，展开资源。
//
// 资源只包含当前可定位的资源：文件级资源要求文件 present=true；文件被移出快照后
// 不再出现在集合中，重新出现后自动恢复；项目级资源要求项目存在。
type UserGrants struct {
	Active  []Grant
	Pending []Grant
}

// Engine 是策略包的无状态入口，供 app.Deps.Policy 持有；实际裁决请直接调用
// 包级函数（它们不依赖 Engine 实例）。
type Engine struct{}

// NewEngine 返回策略引擎标记实例。
func NewEngine() *Engine { return &Engine{} }

// LoadUserGrants 查询用户个人及其当前所在组的有效/待审批授权，展开 grant_resources。
//
// q 可以是 *pgxpool.Pool 或 pgx.Tx（store.DBTX）；now 由调用方的可注入时钟提供。
// 返回值永不为 nil。
func LoadUserGrants(ctx context.Context, q store.DBTX, userID uuid.UUID, now time.Time) (*UserGrants, error) {
	return (&Engine{}).LoadUserGrants(ctx, q, userID, now)
}

// LoadUserGrants 是 Engine 上的等价方法，便于通过 Deps.Policy 调用。
func (e *Engine) LoadUserGrants(ctx context.Context, q store.DBTX, userID uuid.UUID, now time.Time) (*UserGrants, error) {
	const query = `
SELECT g.grant_id, g.subject_type, g.subject_id, g.action, g.state,
       g.expires_at, g.pending_expires_at,
       gr.resource_type, gr.resource_id, gr.project_id, gr.file_id, gr.classification
FROM grants g
JOIN grant_resources gr ON gr.grant_id = g.grant_id
LEFT JOIN files f ON gr.resource_type = 'file' AND f.file_id = gr.resource_id
LEFT JOIN projects p ON p.project_id = gr.project_id
WHERE (
        (g.subject_type = 'user' AND g.subject_id = $1)
     OR (g.subject_type = 'group' AND g.subject_id IN (SELECT group_id FROM group_members WHERE user_id = $1))
      )
  AND (
        (g.state = 'active' AND g.expires_at IS NOT NULL AND g.expires_at > $2)
     OR (g.state = 'pending' AND COALESCE(g.pending_expires_at, g.expires_at) IS NOT NULL
         AND COALESCE(g.pending_expires_at, g.expires_at) > $2)
      )
  AND (
        (gr.resource_type = 'project' AND p.project_id IS NOT NULL)
     OR (gr.resource_type = 'file' AND f.present = true)
      )
ORDER BY g.grant_id, gr.ordinal, gr.resource_type, gr.resource_id
`
	rows, err := q.Query(ctx, query, userID, now.UTC())
	if err != nil {
		return nil, fmt.Errorf("load user grants: %w", err)
	}
	defer rows.Close()

	out := &UserGrants{Active: []Grant{}, Pending: []Grant{}}
	activeIdx := map[uuid.UUID]int{}
	pendingIdx := map[uuid.UUID]int{}

	for rows.Next() {
		var (
			g          Grant
			expiresAt  *time.Time
			pendingExp *time.Time
			r          GrantResource
			fileID     *uuid.UUID
		)
		if err := rows.Scan(
			&g.GrantID, &g.SubjectType, &g.SubjectID, &g.Action, &g.State,
			&expiresAt, &pendingExp,
			&r.ResourceType, &r.ResourceID, &r.ProjectID, &fileID, &r.Classification,
		); err != nil {
			return nil, fmt.Errorf("scan user grants: %w", err)
		}
		g.ExpiresAt = expiresAt
		g.PendingExpiresAt = pendingExp
		r.FileID = fileID

		if g.State == model.GrantStateActive {
			idx, ok := activeIdx[g.GrantID]
			if !ok {
				g.Resources = []GrantResource{r}
				out.Active = append(out.Active, g)
				activeIdx[g.GrantID] = len(out.Active) - 1
				continue
			}
			out.Active[idx].Resources = append(out.Active[idx].Resources, r)
			continue
		}
		idx, ok := pendingIdx[g.GrantID]
		if !ok {
			g.Resources = []GrantResource{r}
			out.Pending = append(out.Pending, g)
			pendingIdx[g.GrantID] = len(out.Pending) - 1
			continue
		}
		out.Pending[idx].Resources = append(out.Pending[idx].Resources, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate user grants: %w", err)
	}
	return out, nil
}

// IsAdmin 返回用户是否为系统管理员。nil 安全。
func IsAdmin(user *model.User) bool {
	return user != nil && user.IsAdmin
}

// IsOwner 返回用户是否为项目所有者。nil 安全。
func IsOwner(user *model.User, project *model.Project) bool {
	return user != nil && project != nil && user.UserID == project.OwnerID
}

func activeGrants(grants *UserGrants) []Grant {
	if grants == nil {
		return nil
	}
	return grants.Active
}

func pendingGrants(grants *UserGrants) []Grant {
	if grants == nil {
		return nil
	}
	return grants.Pending
}

// actionAllowed 判断动作是否在允许集合中；actions 为空表示任意动作。
func actionAllowed(action string, actions []string) bool {
	if len(actions) == 0 {
		return true
	}
	for _, a := range actions {
		if a == action {
			return true
		}
	}
	return false
}

// resourceMatches 判断一条资源是否命中 projectID/fileID。
//   - fileID == nil：只匹配项目级资源（ResourceID==projectID 且 ResourceType==project）；
//   - fileID != nil：匹配项目级资源（项目级授权覆盖项目下所有文件）或命中的文件级资源。
func resourceMatches(r GrantResource, projectID uuid.UUID, fileID *uuid.UUID) bool {
	if r.ProjectID != projectID {
		return false
	}
	switch r.ResourceType {
	case model.ResourceTypeProject:
		return r.ResourceID == projectID
	case model.ResourceTypeFile:
		if fileID == nil {
			return false
		}
		if r.ResourceID == *fileID {
			return true
		}
		return r.FileID != nil && *r.FileID == *fileID
	default:
		return false
	}
}

// HasActiveGrant 判断 grants 中是否存在命中 (projectID, fileID) 且动作在 actions 中的
// 有效授权。grants 通常为 UserGrants.Active。fileID 为 nil 时只匹配项目级授权。
func HasActiveGrant(grants []Grant, projectID uuid.UUID, fileID *uuid.UUID, actions ...string) bool {
	for _, g := range grants {
		if !actionAllowed(g.Action, actions) {
			continue
		}
		for _, r := range g.Resources {
			if resourceMatches(r, projectID, fileID) {
				return true
			}
		}
	}
	return false
}

// HasPendingGrant 判断 grants 中是否存在命中 (projectID, fileID) 且动作在 actions 中的
// 待审批授权。grants 通常为 UserGrants.Pending。fileID 为 nil 时只匹配项目级授权。
func HasPendingGrant(grants []Grant, projectID uuid.UUID, fileID *uuid.UUID, actions ...string) bool {
	for _, g := range grants {
		if !actionAllowed(g.Action, actions) {
			continue
		}
		for _, r := range g.Resources {
			if resourceMatches(r, projectID, fileID) {
				return true
			}
		}
	}
	return false
}

// CanSeeProject 判断项目对调用者是否可见（项目描述符/管理页入口）。
//
// 规则（docs/current.md 第 3 节）：
//  1. owner/admin → true（含 hidden）；
//  2. 项目 hidden → false；
//  3. 项目 public → true；
//  4. 项目 restricted → 存在命中该项目的有效授权（任意动作；项目级，或项目内任一
//     当前 present 文件的文件级授权）。
//
// 注意：普通用户最终在管理/检索页看到项目还要求至少一个 fileVisible（由 组合
// CanSeeProject 与 CanSeeFile 判定）；owner/admin 不受此限制。
func CanSeeProject(user *model.User, project *model.Project, grants *UserGrants) bool {
	if user == nil || project == nil {
		return false
	}
	if IsOwner(user, project) || IsAdmin(user) {
		return true
	}
	switch project.Discoverability {
	case model.DiscoverabilityHidden:
		return false
	case model.DiscoverabilityPublic:
		return true
	case model.DiscoverabilityRestricted:
		for _, g := range activeGrants(grants) {
			for _, r := range g.Resources {
				if r.ProjectID == project.ProjectID || (r.ResourceType == model.ResourceTypeProject && r.ResourceID == project.ProjectID) {
					return true
				}
			}
		}
		return false
	default:
		return false
	}
}

// CanSeeFile 判断文件（描述符）对调用者是否可见。
//
// 规则（docs/current.md 第 3 节 fileVisible）：
//  1. 文件 present=false → false（owner/admin 也不再列出/可见）；
//  2. owner/admin → true（含 hidden）；
//  3. 项目或文件 discoverability=hidden → false；
//  4. 项目与文件都为 public → true；
//  5. 否则（项目或文件为 restricted）→ 存在命中该文件的有效授权，动作
//     view/fetch_raw/manage_grants（文件级或项目级）→ true；否则 false。
func CanSeeFile(user *model.User, project *model.Project, file *model.File, grants *UserGrants) bool {
	if user == nil || project == nil || file == nil {
		return false
	}
	if file.ProjectID != project.ProjectID {
		return false
	}
	if !file.Present {
		return false
	}
	if IsOwner(user, project) || IsAdmin(user) {
		return true
	}
	if project.Discoverability == model.DiscoverabilityHidden || file.Discoverability == model.DiscoverabilityHidden {
		return false
	}
	if project.Discoverability == model.DiscoverabilityPublic && file.Discoverability == model.DiscoverabilityPublic {
		return true
	}
	return HasActiveGrant(activeGrants(grants), project.ProjectID, &file.FileID,
		model.ActionView, model.ActionFetchRaw, model.ActionManageGrants)
}

// hiddenForNonOwner 判断文件是否因 hidden 对调用者阻断原文（非 owner 一律阻断，含 admin
// 与持有效授权者；owner 不受限）。docs/current.md 3.4：hidden 对任何密级都阻断非所有者
// 访问和取数；owner/admin 可查看描述符，但 admin 没有默认原文权限。
func hiddenForNonOwner(user *model.User, project *model.Project, file *model.File) bool {
	if IsOwner(user, project) {
		return false
	}
	return project.Discoverability == model.DiscoverabilityHidden || file.Discoverability == model.DiscoverabilityHidden
}

// CanFetchRaw 判断调用者是否可以获取文件原文。
//
// 规则（docs/current.md 3.4）：
//   - 先通过可见性检查（不可见一律 false）；
//   - owner 可取任意自己的文件（含 L2、hidden）；
//   - 非 owner：项目或文件 hidden → 一律 false（含 admin 与持有效 fetch_raw 授权者）；
//   - L1：通过可见性检查且非 hidden 即可取（admin 非 owner 可取可见的 L1）；
//   - L2：仅 owner 或存在命中该文件的有效 fetch_raw 授权（文件级或项目级）；
//     admin 不因管理员身份获得 L2 原文权限。
func CanFetchRaw(user *model.User, project *model.Project, file *model.File, grants *UserGrants) bool {
	if user == nil || project == nil || file == nil {
		return false
	}
	if !CanSeeFile(user, project, file, grants) {
		return false
	}
	if IsOwner(user, project) {
		return true
	}
	if hiddenForNonOwner(user, project, file) {
		return false
	}
	if file.Classification == model.ClassificationL1 {
		return true
	}
	return HasActiveGrant(activeGrants(grants), project.ProjectID, &file.FileID, model.ActionFetchRaw)
}

// FileAccessStatus 计算调用者对单个文件的访问状态（docs/current.md 3.4）：
//
//	owner > direct(L1 且可见且非 hidden 的非 owner) > granted(有效 fetch_raw 且非 hidden)
//	      > pending(待审批 fetch_raw 且非 hidden) > requestable
//
// 非 owner 对 hidden 文件（含 admin 可见的 hidden 描述符、持有效授权的非 owner）一律返回
// requestable，不得给出 direct/granted（原文被 hidden 阻断）。
func FileAccessStatus(user *model.User, project *model.Project, file *model.File, grants *UserGrants) string {
	if user == nil || project == nil || file == nil {
		return AccessRequestable
	}
	if IsOwner(user, project) {
		return AccessOwner
	}
	if hiddenForNonOwner(user, project, file) {
		return AccessRequestable
	}
	if file.Classification == model.ClassificationL1 && CanSeeFile(user, project, file, grants) {
		return AccessDirect
	}
	if HasActiveGrant(activeGrants(grants), project.ProjectID, &file.FileID, model.ActionFetchRaw) {
		return AccessGranted
	}
	if HasPendingGrant(pendingGrants(grants), project.ProjectID, &file.FileID, model.ActionFetchRaw) {
		return AccessPending
	}
	return AccessRequestable
}

// AccessSummary 计算项目卡片的访问状态汇总（docs/current.md 第 3/7 节）。
//
// files 是“考虑中的文件集合”：有 q 时为匹配到的可见文件，无 q 时为调用者可见的
// present 文件；由调用方过滤可见性后传入。集合为空 → requestable；全部状态属于
// {owner,direct,granted} → direct；至少一个属于 → partial；否则 requestable。
func AccessSummary(user *model.User, project *model.Project, files []model.File, grants *UserGrants) string {
	if user == nil || project == nil || len(files) == 0 {
		return SummaryRequestable
	}
	accessible := 0
	for i := range files {
		switch FileAccessStatus(user, project, &files[i], grants) {
		case AccessOwner, AccessDirect, AccessGranted:
			accessible++
		}
	}
	if accessible == 0 {
		return SummaryRequestable
	}
	if accessible == len(files) {
		return SummaryDirect
	}
	return SummaryPartial
}

// CanManageProjectGrants 判断调用者是否可以管理项目级授权（主动发起/审批/撤销普通
// 授权）。owner/admin 总是可以；有效项目级 manage_grants 持有者可以，但 hidden 项目
// 仍只允许 owner/admin（docs/current.md 第 3 节）。
func CanManageProjectGrants(user *model.User, project *model.Project, grants *UserGrants) bool {
	if user == nil || project == nil {
		return false
	}
	if IsOwner(user, project) || IsAdmin(user) {
		return true
	}
	if project.Discoverability == model.DiscoverabilityHidden {
		return false
	}
	return HasActiveGrant(activeGrants(grants), project.ProjectID, nil, model.ActionManageGrants)
}

// CanManageFileGrants 判断调用者是否可以管理文件级授权。owner/admin 总是可以；
// 有效项目级 manage_grants 或命中该文件的有效文件级 manage_grants 可以；hidden 项目
// 或 hidden 文件仍只允许 owner/admin。
func CanManageFileGrants(user *model.User, project *model.Project, file *model.File, grants *UserGrants) bool {
	if user == nil || project == nil || file == nil {
		return false
	}
	if file.ProjectID != project.ProjectID {
		return false
	}
	if IsOwner(user, project) || IsAdmin(user) {
		return true
	}
	if project.Discoverability == model.DiscoverabilityHidden || file.Discoverability == model.DiscoverabilityHidden {
		return false
	}
	return HasActiveGrant(activeGrants(grants), project.ProjectID, &file.FileID, model.ActionManageGrants)
}

// CanUpdateProject 判断调用者是否可以更新项目内容（project_summary / tags）。
// owner/admin 可以；有效项目级 manage_grants 可以（hidden 项目除外）。
// 修改 discoverability 仅限 owner/admin，见 CanChangeProjectDiscoverability。
func CanUpdateProject(user *model.User, project *model.Project, grants *UserGrants) bool {
	if user == nil || project == nil {
		return false
	}
	if IsOwner(user, project) || IsAdmin(user) {
		return true
	}
	if project.Discoverability == model.DiscoverabilityHidden {
		return false
	}
	return HasActiveGrant(activeGrants(grants), project.ProjectID, nil, model.ActionManageGrants)
}

// CanDeleteProject 判断调用者是否可以删除项目在中心的目录记录与检索索引：
// 仅项目 owner 或系统管理员；manage_grants 不包含删除权。删除不触及连接器原始数据。
func CanDeleteProject(user *model.User, project *model.Project) bool {
	return user != nil && project != nil && (IsOwner(user, project) || IsAdmin(user))
}

// CanUpdateFile 判断调用者是否可以更新文件摘要（files/update 的 summary）。
//
// 规则（docs/current.md 4/8.4）：仅 owner/admin 或有效**项目级** manage_grants 可以；
// 文件级 manage_grants 只能管理该文件授权，不能修改文件摘要（hidden 项目/文件除外，且
// 已移出快照的文件对所有人不可更新）。修改 discoverability 仅限 owner/admin。
func CanUpdateFile(user *model.User, project *model.Project, file *model.File, grants *UserGrants) bool {
	if user == nil || project == nil || file == nil {
		return false
	}
	if file.ProjectID != project.ProjectID || !file.Present {
		return false
	}
	if IsOwner(user, project) || IsAdmin(user) {
		return true
	}
	if project.Discoverability == model.DiscoverabilityHidden || file.Discoverability == model.DiscoverabilityHidden {
		return false
	}
	return HasActiveGrant(activeGrants(grants), project.ProjectID, nil, model.ActionManageGrants)
}

// CanChangeProjectDiscoverability 判断调用者是否可以修改项目 discoverability：
// 仅项目 owner 或系统管理员（docs/current.md / 3.3：管理权不能改 discoverability）。
func CanChangeProjectDiscoverability(user *model.User, project *model.Project) bool {
	return IsOwner(user, project) || IsAdmin(user)
}

// CanChangeFileDiscoverability 判断调用者是否可以修改文件 discoverability：
// 仅项目 owner 或系统管理员（管理权不能改 discoverability）。
func CanChangeFileDiscoverability(user *model.User, project *model.Project) bool {
	return IsOwner(user, project) || IsAdmin(user)
}
