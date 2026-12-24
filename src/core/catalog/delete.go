package catalog

import (
	"context"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/ingest"
	"github.com/original-coding/feedstock/src/core/model"
	"github.com/original-coding/feedstock/src/core/policy"
)

// DeleteProject 删除项目在中心的目录记录与检索索引（docs/current.md 第 4/5 节）。
//
// 只清理中心侧数据：项目、文件与历史版本、向量、关联授权与 ticket；不调用连接器，
// 不删除连接器上的原始数据。审计事件只追加保留，不随项目删除。
//
// 权限：仅项目所有者或系统管理员；项目管理者（manage_grants）不包含删除权。
// 不可见或不存在返回 404（不泄露存在性），可见但无权返回 403。
// 与接入共用 (connector_id, project_name) advisory lock，串行化删除与接入；删除后同一
// “连接器 + 项目名”可由所有者或管理员重新接入并建立新的项目身份。
func (s *Service) DeleteProject(ctx context.Context, actor *model.User, projectID uuid.UUID) error {
	if actor == nil {
		return apperr.FromCode(apperr.CodeAuthLoginRequired)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.logger.Error("project delete begin tx failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rec, err := loadProjectRecord(ctx, tx, projectID)
	if err != nil {
		s.logger.Error("project delete load project failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	if rec == nil {
		s.auditDeny(ctx, actor, audit.ActionProjectDelete, audit.Resource{
			Type: model.ResourceTypeProject, ID: projectID.String(),
		}, apperr.CodeResourceNotFound)
		return apperr.FromCode(apperr.CodeResourceNotFound)
	}

	// 与接入相同的项目级 advisory xact lock：若接入正在处理则等待，避免删到一半被接入写回。
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, ingest.AdvisoryLockKey(rec.Project.ConnectorID, rec.Project.ProjectName)); err != nil {
		s.logger.Error("project delete advisory lock failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}

	// 持锁后重读并重新校验权限，避免读取后项目被删除/重建或权限变化造成竞态。
	rec, err = loadProjectRecord(ctx, tx, projectID)
	if err != nil {
		s.logger.Error("project delete reload project failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	if rec == nil {
		s.auditDeny(ctx, actor, audit.ActionProjectDelete, audit.Resource{
			Type: model.ResourceTypeProject, ID: projectID.String(),
		}, apperr.CodeResourceNotFound)
		return apperr.FromCode(apperr.CodeResourceNotFound)
	}

	now := app.NowUTC(s.clock)
	grants, err := policy.LoadUserGrants(ctx, tx, actor.UserID, now)
	if err != nil {
		s.logger.Error("project delete load grants failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	if !policy.CanSeeProject(actor, &rec.Project, grants) {
		reason := "not_visible"
		if rec.Project.Discoverability == model.DiscoverabilityHidden {
			reason = "hidden"
		}
		s.auditDeny(ctx, actor, audit.ActionProjectDelete, projectResource(rec), reason)
		return apperr.FromCode(apperr.CodeResourceNotFound)
	}
	if !policy.CanDeleteProject(actor, &rec.Project) {
		s.auditDeny(ctx, actor, audit.ActionProjectDelete, projectResource(rec), apperr.CodeAccessDenied)
		return apperr.FromCode(apperr.CodeAccessDenied)
	}

	// 记录将被清理的授权；只删除因此失去全部资源的授权，跨项目授权保留其余资源。
	rows, err := tx.Query(ctx, `SELECT DISTINCT grant_id FROM grant_resources WHERE project_id = $1`, projectID)
	if err != nil {
		s.logger.Error("project delete load grants failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	var grantIDs []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			s.logger.Error("project delete scan grant failed", "error", err.Error())
			return apperr.FromCode(apperr.CodeInternalError)
		}
		grantIDs = append(grantIDs, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		s.logger.Error("project delete iterate grants failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	rows.Close()

	// 清理该项目的取数 ticket（已签发但未核销的 ticket 随项目失效）。
	if _, err := tx.Exec(ctx, `
DELETE FROM tickets WHERE file_id IN (SELECT file_id FROM files WHERE project_id = $1)`, projectID); err != nil {
		s.logger.Error("project delete tickets failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM grant_resources WHERE project_id = $1`, projectID); err != nil {
		s.logger.Error("project delete grant resources failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	if len(grantIDs) > 0 {
		if _, err := tx.Exec(ctx, `
DELETE FROM grants g
WHERE g.grant_id = ANY($1::uuid[])
  AND NOT EXISTS (SELECT 1 FROM grant_resources gr WHERE gr.grant_id = g.grant_id)`, grantIDs); err != nil {
			s.logger.Error("project delete grants failed", "error", err.Error())
			return apperr.FromCode(apperr.CodeInternalError)
		}
	}

	// 文件、历史版本与四类向量由外键 ON DELETE CASCADE 清理；审计事件不在外键范围内，保留。
	if _, err := tx.Exec(ctx, `DELETE FROM projects WHERE project_id = $1`, projectID); err != nil {
		s.logger.Error("project delete failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	if err := s.auditAllowTx(ctx, tx, actor, audit.ActionProjectDelete, projectResource(rec)); err != nil {
		s.logger.Error("project delete audit failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	if err := tx.Commit(ctx); err != nil {
		s.logger.Error("project delete commit failed", "error", err.Error())
		return apperr.FromCode(apperr.CodeInternalError)
	}
	return nil
}
