package grants

import (
	"context"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/model"
)

// SubjectCandidates 返回可作为授权受益人的候选用户（启用、非调用者本人），按 username、
// user_id 升序。仅资源所有者、系统管理员或有效 manage_grants 持有者可查询；其他登录用户
// 返回 403 access.denied（docs/current.md 8.1）。只读查询，不写审计。
func (s *Service) SubjectCandidates(ctx context.Context, actor *model.User) ([]model.User, *apperr.Error) {
	if actor == nil {
		return nil, apperr.FromCode(apperr.CodeAuthLoginRequired)
	}
	if !actor.IsAdmin {
		now := app.NowUTC(s.clock)
		var allowed bool
		err := s.pool.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM projects WHERE owner_id = $1)
    OR EXISTS (
        SELECT 1 FROM grants g
        WHERE g.action = 'manage_grants'
          AND g.state = 'active'
          AND g.expires_at IS NOT NULL
          AND g.expires_at > $2
          AND (
              (g.subject_type = 'user' AND g.subject_id = $1)
              OR (g.subject_type = 'group' AND EXISTS (
                  SELECT 1 FROM group_members gm
                  WHERE gm.group_id = g.subject_id AND gm.user_id = $1
              ))
          )
    )`, actor.UserID, now).Scan(&allowed)
		if err != nil {
			s.logError("grant subject candidate capability lookup failed", err)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		if !allowed {
			return nil, apperr.FromCode(apperr.CodeAccessDenied)
		}
	}

	rows, err := s.pool.Query(ctx, `
SELECT user_id, username, display_name, is_admin, enabled, created_at
FROM users
WHERE enabled = true AND user_id <> $1
ORDER BY username ASC, user_id ASC`, actor.UserID)
	if err != nil {
		s.logError("list grant subject candidates failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	defer rows.Close()
	out := []model.User{}
	for rows.Next() {
		var u model.User
		if err := rows.Scan(&u.UserID, &u.Username, &u.DisplayName, &u.IsAdmin, &u.Enabled, &u.CreatedAt); err != nil {
			s.logError("scan grant subject candidate failed", err)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		u.CreatedAt = u.CreatedAt.UTC()
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		s.logError("iterate grant subject candidates failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	return out, nil
}
