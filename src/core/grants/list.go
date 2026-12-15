package grants

import (
	"context"
	"fmt"
	"strings"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/model"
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

const listGrantSelect = `
SELECT g.grant_id, g.subject_type, g.subject_id, g.action, g.state, g.purpose, g.created_by,
       g.requested_days, g.pending_expires_at, g.expires_at, g.decided_at, g.decided_by,
       du.display_name, g.created_at, g.updated_at
FROM grants g
LEFT JOIN users du ON du.user_id = g.decided_by`

// List 实现 POST /grants/list：先惰性持久化到期授权（并写 grant.expire 审计），再按
// 调用方权限范围与过滤条件（全部 AND）返回授权；按 created_at 倒序、grant_id 倒序。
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
		cond := "EXISTS (SELECT 1 FROM grant_resources fr WHERE fr.grant_id = g.grant_id"
		if filter.ResourceType != "" {
			args = append(args, filter.ResourceType)
			cond += fmt.Sprintf(" AND fr.resource_type = $%d", len(args))
		}
		if filter.ResourceID != nil {
			args = append(args, *filter.ResourceID)
			cond += fmt.Sprintf(" AND fr.resource_id = $%d", len(args))
		}
		cond += ")"
		where = append(where, cond)
	}
	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}
	query := listGrantSelect + whereSQL + ` ORDER BY g.created_at DESC, g.grant_id DESC`

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		s.logError("list grants query failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	records := []*grantRecord{}
	for rows.Next() {
		g := &grantRecord{}
		var decidedByName *string
		if err := rows.Scan(
			&g.GrantID, &g.SubjectType, &g.SubjectID, &g.Action, &g.State, &g.Purpose, &g.CreatedBy,
			&g.RequestedDays, &g.PendingExpiresAt, &g.ExpiresAt, &g.DecidedAt, &g.DecidedBy,
			&decidedByName, &g.CreatedAt, &g.UpdatedAt,
		); err != nil {
			rows.Close()
			s.logError("scan grant row failed", err)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		g.DecidedByName = decidedByName
		g.CreatedAt = g.CreatedAt.UTC()
		g.UpdatedAt = g.UpdatedAt.UTC()
		g.PendingExpiresAt = utcPtr(g.PendingExpiresAt)
		g.ExpiresAt = utcPtr(g.ExpiresAt)
		g.DecidedAt = utcPtr(g.DecidedAt)
		records = append(records, g)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		s.logError("iterate grants failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	rows.Close()

	// 关闭结果集后再加载资源，避免在持有连接池连接时再取第二条连接。
	out := make([]Grant, 0, len(records))
	for _, g := range records {
		resRows, err := s.pool.Query(ctx, `
SELECT resource_type, resource_id FROM grant_resources
WHERE grant_id = $1 ORDER BY ordinal, resource_type, resource_id`, g.GrantID)
		if err != nil {
			s.logError("list grant resources failed", err)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		for resRows.Next() {
			var ref ResourceRef
			if err := resRows.Scan(&ref.Type, &ref.ID); err != nil {
				resRows.Close()
				s.logError("scan grant resource failed", err)
				return nil, apperr.FromCode(apperr.CodeInternalError)
			}
			g.Resources = append(g.Resources, resolvedResource{Ref: ref})
		}
		if err := resRows.Err(); err != nil {
			resRows.Close()
			s.logError("iterate grant resources failed", err)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		resRows.Close()
		out = append(out, *g.apiGrant())
	}
	return out, nil
}
