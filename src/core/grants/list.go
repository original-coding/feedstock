package grants

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/model"
	"github.com/original-coding/feedstock/src/core/policy"
)

// grantScopeSQL 是授权列表的非管理员可见范围（$1=调用者 user_id，$2=now）：
//   - 创建者、审批人；
//   - 受益人（user 本人或当前组成员）；
//   - 资源 owner；
//   - 资源有效 manage_grants 持有者（个人或当前组；hidden 资源不予显示，与 policy 管理权一致）。
const grantScopeSQL = `(
    g.created_by = $1
    OR g.decided_by = $1
    OR (g.subject_type = 'user' AND g.subject_id = $1)
    OR (g.subject_type = 'group' AND g.subject_id IN (
        SELECT gm2.group_id FROM group_members gm2 WHERE gm2.user_id = $1))
    OR EXISTS (
        SELECT 1 FROM grant_resources gr
        JOIN projects p ON p.project_id = gr.project_id
        WHERE gr.grant_id = g.grant_id AND p.owner_id = $1)
    OR EXISTS (
        SELECT 1 FROM grant_resources gr
        JOIN projects p ON p.project_id = gr.project_id
        LEFT JOIN files f ON f.file_id = gr.file_id
        WHERE gr.grant_id = g.grant_id
          AND p.discoverability <> 'hidden'
          AND (gr.resource_type <> 'file' OR (f.present = true AND f.discoverability <> 'hidden'))
          AND (
            EXISTS (
                SELECT 1 FROM grants mg
                JOIN grant_resources mgr ON mgr.grant_id = mg.grant_id
                WHERE mg.subject_type = 'user' AND mg.subject_id = $1
                  AND mg.action = 'manage_grants' AND mg.state = 'active'
                  AND mg.expires_at IS NOT NULL AND mg.expires_at > $2
                  AND (
                    (mgr.resource_type = 'project' AND (
                        (gr.resource_type = 'project' AND mgr.resource_id = gr.resource_id)
                        OR (gr.resource_type = 'file' AND mgr.resource_id = gr.project_id)
                    ))
                    OR (mgr.resource_type = 'file' AND gr.resource_type = 'file' AND mgr.resource_id = gr.resource_id)
                  )
            )
            OR EXISTS (
                SELECT 1 FROM grants mg
                JOIN grant_resources mgr ON mgr.grant_id = mg.grant_id
                JOIN group_members gm ON gm.group_id = mg.subject_id AND gm.user_id = $1
                WHERE mg.subject_type = 'group'
                  AND mg.action = 'manage_grants' AND mg.state = 'active'
                  AND mg.expires_at IS NOT NULL AND mg.expires_at > $2
                  AND (
                    (mgr.resource_type = 'project' AND (
                        (gr.resource_type = 'project' AND mgr.resource_id = gr.resource_id)
                        OR (gr.resource_type = 'file' AND mgr.resource_id = gr.project_id)
                    ))
                    OR (mgr.resource_type = 'file' AND gr.resource_type = 'file' AND mgr.resource_id = gr.resource_id)
                  )
            )
          )
    )
)`

// resourceFilterCondition 构造资源过滤条件（不改变权限可见范围，仅与范围条件 AND）：
//   - 仅 resource_type：按资源类型匹配（project/file）；
//   - resource_type=file + resource_id：仅按文件资源 ID 匹配（不按所属项目）；
//   - resource_type=project + resource_id：匹配项目级授权（resource_id=项目）以及该项目下的
//     文件级授权（project_id=项目），即“按项目筛选”包含该项目内文件级授权；
//   - 仅 resource_id（未指定 resource_type）：按 resource_id 或 project_id 匹配（同样包含
//     该项目下的文件级授权）。
func resourceFilterCondition(filter ListFilter, args []any) (string, []any) {
	cond := "EXISTS (SELECT 1 FROM grant_resources fr WHERE fr.grant_id = g.grant_id"
	switch {
	case filter.ResourceType == model.ResourceTypeProject && filter.ResourceID != nil:
		args = append(args, *filter.ResourceID)
		idx := len(args)
		cond += fmt.Sprintf(" AND (fr.project_id = $%d OR (fr.resource_type = 'project' AND fr.resource_id = $%d))", idx, idx)
	case filter.ResourceType == model.ResourceTypeFile && filter.ResourceID != nil:
		args = append(args, *filter.ResourceID)
		cond += fmt.Sprintf(" AND fr.resource_type = 'file' AND fr.resource_id = $%d", len(args))
	default:
		if filter.ResourceType != "" {
			args = append(args, filter.ResourceType)
			cond += fmt.Sprintf(" AND fr.resource_type = $%d", len(args))
		}
		if filter.ResourceID != nil {
			args = append(args, *filter.ResourceID)
			idx := len(args)
			cond += fmt.Sprintf(" AND (fr.resource_id = $%d OR fr.project_id = $%d)", idx, idx)
		}
	}
	return cond + ")", args
}

// List 实现 POST /grants/list：先惰性持久化到期授权（并写 grant.expire 审计），再按
// 调用方权限范围与过滤条件（全部 AND）返回授权；按 created_at 倒序、grant_id 倒序。
// 资源/受益人/创建者名称在查询时按当前记录解析；资源名称仅对调用方当前可查看的资源返回。
// 按项目筛选（resource_type=project 或仅 resource_id）包含该项目下的文件级授权。
func (s *Service) List(ctx context.Context, actor *model.User, filter ListFilter) ([]Grant, *apperr.Error) {
	if actor == nil {
		return nil, apperr.FromCode(apperr.CodeAuthLoginRequired)
	}
	if _, err := s.ExpireDue(ctx); err != nil {
		s.logError("expire due grants before list failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}

	now := app.NowUTC(s.clock)
	args := []any{}
	where := []string{}
	if !actor.IsAdmin {
		args = append(args, actor.UserID, now)
		where = append(where, grantScopeSQL)
	}
	add := func(cond string, val any) {
		args = append(args, val)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if filter.State != "" {
		add("g.state = $%d", filter.State)
	}
	if filter.Action != "" {
		add("g.action = $%d", filter.Action)
	}
	if filter.SubjectType != "" {
		add("g.subject_type = $%d", filter.SubjectType)
	}
	if filter.SubjectID != nil {
		add("g.subject_id = $%d", *filter.SubjectID)
	}
	if filter.ResourceType != "" || filter.ResourceID != nil {
		var cond string
		cond, args = resourceFilterCondition(filter, args)
		where = append(where, cond)
	}
	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}
	query := grantRecordSelect + whereSQL + ` ORDER BY g.created_at DESC, g.grant_id DESC`

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		s.logError("list grants query failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	records := []*grantRecord{}
	for rows.Next() {
		g, err := scanGrantRecord(rows)
		if err != nil {
			rows.Close()
			s.logError("scan grant row failed", err)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		records = append(records, g)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		s.logError("iterate grants failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	rows.Close()

	// 关闭结果集后再批量加载资源，避免在持有连接池连接时再取第二条连接；同时加载
	// 调用方当前有效授权，用于判定资源名称是否可见（policy 复用）。
	grantIDs := make([]uuid.UUID, 0, len(records))
	for _, g := range records {
		grantIDs = append(grantIDs, g.GrantID)
	}
	resources, err := loadGrantResources(ctx, s.pool, grantIDs)
	if err != nil {
		s.logError("list grant resources failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	ug, err := policy.LoadUserGrants(ctx, s.pool, actor.UserID, now)
	if err != nil {
		s.logError("list grants load actor grants failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	out := make([]Grant, 0, len(records))
	for _, g := range records {
		g.Resources = resources[g.GrantID]
		out = append(out, *g.apiGrant(actor, ug))
	}
	return out, nil
}
