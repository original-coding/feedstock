package catalog

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/embedclient"
	"github.com/original-coding/feedstock/src/core/model"
	"github.com/original-coding/feedstock/src/core/policy"
)

// UpdateProject 修改项目摘要、标签与 discoverability。
//
// 权限边界（notes 3.8）：
//   - owner/admin 可改全部三项；
//   - 有效项目级 manage_grants 可改 project_summary/tags，不可改 discoverability（403）；
//   - 不可见 → 404；可见但无权 → 403；均写 project.update deny 审计。
//
// 按字段重嵌入（T22）：摘要变化只重算并替换项目摘要向量（project_embeddings，文本=新摘要）；
// 标签变化只重算并替换项目元数据向量（project_meta_embeddings，文本=名称+排序标签）；两者同时
// 变化时用一次批量嵌入（摘要在前、元数据在后）分别替换。嵌入失败 503 且不写入任何变更。
// 成功写 project.update allow 审计（与业务写入同事务）。返回更新后的 ProjectDetail。
func (s *Service) UpdateProject(ctx context.Context, actor *model.User, projectID uuid.UUID, patch ProjectPatch) (*ProjectDetail, error) {
	if actor == nil {
		return nil, apperr.FromCode(apperr.CodeAuthLoginRequired)
	}
	if aerr := ValidateProjectPatch(patch); aerr != nil {
		s.auditProjectUpdateFailure(ctx, actor, projectID, apperr.CodeValidationFailed)
		return nil, aerr
	}

	rec, err := loadProjectRecord(ctx, s.pool, projectID)
	if err != nil {
		s.logger.Error("catalog load project failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if rec == nil {
		s.auditDeny(ctx, actor, audit.ActionProjectUpdate, audit.Resource{
			Type: model.ResourceTypeProject, ID: projectID.String(),
		}, apperr.CodeResourceNotFound)
		return nil, apperr.FromCode(apperr.CodeResourceNotFound)
	}

	grants, err := policy.LoadUserGrants(ctx, s.pool, actor.UserID, s.clock.Now())
	if err != nil {
		s.logger.Error("catalog load grants failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if !policy.CanSeeProject(actor, &rec.Project, grants) {
		reason := "not_visible"
		if rec.Project.Discoverability == model.DiscoverabilityHidden {
			reason = "hidden"
		}
		s.auditDeny(ctx, actor, audit.ActionProjectUpdate, projectResource(rec), reason)
		return nil, apperr.FromCode(apperr.CodeResourceNotFound)
	}
	if !policy.CanUpdateProject(actor, &rec.Project, grants) {
		s.auditDeny(ctx, actor, audit.ActionProjectUpdate, projectResource(rec), apperr.CodeAccessDenied)
		return nil, apperr.FromCode(apperr.CodeAccessDenied)
	}
	if patch.Discoverability != nil && !policy.CanChangeProjectDiscoverability(actor, &rec.Project) {
		s.auditDeny(ctx, actor, audit.ActionProjectUpdate, projectResource(rec), apperr.CodeAccessDenied)
		return nil, apperr.FromCode(apperr.CodeAccessDenied)
	}

	newSummary := rec.Project.Summary
	if patch.ProjectSummary != nil {
		newSummary = *patch.ProjectSummary
	}
	newTags := rec.Project.Tags
	if patch.Tags != nil {
		newTags = sortedTags(*patch.Tags)
	}
	newDisc := rec.Project.Discoverability
	if patch.Discoverability != nil {
		newDisc = *patch.Discoverability
	}
	summaryChanged := newSummary != rec.Project.Summary
	tagsChanged := patch.Tags != nil && !slices.Equal(newTags, rec.Project.Tags)
	discChanged := newDisc != rec.Project.Discoverability
	changed := summaryChanged || tagsChanged || discChanged
	now := app.NowUTC(s.clock)

	// 按压字段重嵌入（T22）：摘要向量只由摘要生成，元数据向量只由名称+排序标签生成。
	// 两者同时变化时用一次 EmbedBatched（摘要在前、元数据在后），按索引映射；失败 503 且不落库。
	var summaryRes, metaRes *app.EmbedResult
	if summaryChanged || tagsChanged {
		texts := make([]string, 0, 2)
		summaryIdx, metaIdx := -1, -1
		if summaryChanged {
			summaryIdx = len(texts)
			texts = append(texts, newSummary)
		}
		if tagsChanged {
			metaIdx = len(texts)
			texts = append(texts, model.ProjectMetadataText(rec.Project.ProjectName, newTags))
		}
		res, err := embedclient.EmbedBatched(ctx, s.embedder, texts)
		if err != nil {
			s.logger.Warn("project embedding failed", "error", err.Error())
			s.auditDeny(ctx, actor, audit.ActionProjectUpdate, projectResource(rec), apperr.CodeServiceUnavailable)
			return nil, fmt.Errorf("%w: project embedding failed", app.ErrEmbeddingUnavailable)
		}
		single := func(idx int) *app.EmbedResult {
			return &app.EmbedResult{
				ModelID:      res.ModelID,
				ModelVersion: res.ModelVersion,
				Dimension:    res.Dimension,
				Vectors:      [][]float32{res.Vectors[idx]},
			}
		}
		if summaryIdx >= 0 {
			summaryRes = single(summaryIdx)
		}
		if metaIdx >= 0 {
			metaRes = single(metaIdx)
		}
	}

	if changed {
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			s.logger.Error("project update begin tx failed", "error", err.Error())
			s.auditDeny(ctx, actor, audit.ActionProjectUpdate, projectResource(rec), apperr.CodeInternalError)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		defer func() { _ = tx.Rollback(ctx) }()

		if _, err := tx.Exec(ctx, `
UPDATE projects SET summary = $2, tags = $3, discoverability = $4, updated_at = $5
WHERE project_id = $1`, projectID, newSummary, newTags, newDisc, now); err != nil {
			s.logger.Error("project update failed", "error", err.Error())
			s.auditDeny(ctx, actor, audit.ActionProjectUpdate, projectResource(rec), apperr.CodeInternalError)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		if summaryChanged && summaryRes != nil {
			if err := replaceProjectEmbedding(ctx, tx, projectID, *summaryRes, now); err != nil {
				s.logger.Error("project embedding update failed", "error", err.Error())
				s.auditDeny(ctx, actor, audit.ActionProjectUpdate, projectResource(rec), apperr.CodeInternalError)
				return nil, apperr.FromCode(apperr.CodeInternalError)
			}
		}
		if tagsChanged && metaRes != nil {
			if err := replaceProjectMetaEmbedding(ctx, tx, projectID, *metaRes, now); err != nil {
				s.logger.Error("project meta embedding update failed", "error", err.Error())
				s.auditDeny(ctx, actor, audit.ActionProjectUpdate, projectResource(rec), apperr.CodeInternalError)
				return nil, apperr.FromCode(apperr.CodeInternalError)
			}
		}
		if err := s.auditAllowTx(ctx, tx, actor, audit.ActionProjectUpdate, projectResource(rec)); err != nil {
			s.logger.Error("project update audit failed", "error", err.Error())
			s.auditDeny(ctx, actor, audit.ActionProjectUpdate, projectResource(rec), apperr.CodeInternalError)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		if err := tx.Commit(ctx); err != nil {
			s.logger.Error("project update commit failed", "error", err.Error())
			s.auditDeny(ctx, actor, audit.ActionProjectUpdate, projectResource(rec), apperr.CodeInternalError)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		rec.Project.Summary = newSummary
		rec.Project.Tags = newTags
		rec.Project.Discoverability = newDisc
		rec.Project.UpdatedAt = now
	} else {
		// 无实际变更：仍记录成功 allow 审计。
		s.auditAllow(ctx, actor, audit.ActionProjectUpdate, projectResource(rec))
	}

	files, err := loadProjectFiles(ctx, s.pool, projectID)
	if err != nil {
		s.logger.Error("catalog load files failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	online, err := s.connectorOnline(ctx, s.pool, rec.Project.ConnectorID)
	if err != nil {
		s.logger.Error("catalog connector online check failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	visible := visiblePresentFiles(actor, rec, files, grants)
	return buildProjectDetail(rec, visible, actor, grants, online), nil
}

// UpdateFile 修改文件摘要或 discoverability。
//
// 权限边界（notes 3.8）：
//   - owner/admin 可改 summary 与 discoverability；
//   - 有效项目级/文件级 manage_grants 可改 summary，不可改 discoverability（403）；
//   - 文件不存在/已移出快照/不可见 → 404；可见但无权 → 403；均写 file.update deny 审计。
//
// 按字段重嵌入（T22）：摘要实际变化时只重算并替换文件摘要向量（file_embeddings，文本=新摘要）才落库；
// 文件路径不变，文件元数据向量（file_meta_embeddings）不动。嵌入失败 503 且不写入任何变更。
// 成功写 file.update allow 审计（与业务写入同事务）。返回更新后的 FileDetail。
func (s *Service) UpdateFile(ctx context.Context, actor *model.User, fileID uuid.UUID, patch FilePatch) (*FileDetail, error) {
	if actor == nil {
		return nil, apperr.FromCode(apperr.CodeAuthLoginRequired)
	}
	if aerr := ValidateFilePatch(patch); aerr != nil {
		s.auditFileUpdateFailure(ctx, actor, fileID, apperr.CodeValidationFailed)
		return nil, aerr
	}

	file, err := loadFile(ctx, s.pool, fileID)
	if err != nil {
		s.logger.Error("catalog load file failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if file == nil {
		s.auditDeny(ctx, actor, audit.ActionFileUpdate, audit.Resource{
			Type: model.ResourceTypeFile, ID: fileID.String(),
		}, apperr.CodeResourceNotFound)
		return nil, apperr.FromCode(apperr.CodeResourceNotFound)
	}
	rec, err := loadProjectRecord(ctx, s.pool, file.ProjectID)
	if err != nil {
		s.logger.Error("catalog load project failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if rec == nil {
		s.auditDeny(ctx, actor, audit.ActionFileUpdate, audit.Resource{
			Type: model.ResourceTypeFile, ID: fileID.String(), Path: file.Path, ProjectID: file.ProjectID.String(),
		}, apperr.CodeResourceNotFound)
		return nil, apperr.FromCode(apperr.CodeResourceNotFound)
	}

	grants, err := policy.LoadUserGrants(ctx, s.pool, actor.UserID, s.clock.Now())
	if err != nil {
		s.logger.Error("catalog load grants failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if !policy.CanSeeFile(actor, &rec.Project, file, grants) {
		reason := "not_visible"
		switch {
		case !file.Present:
			reason = "not_present"
		case rec.Project.Discoverability == model.DiscoverabilityHidden || file.Discoverability == model.DiscoverabilityHidden:
			reason = "hidden"
		}
		s.auditDeny(ctx, actor, audit.ActionFileUpdate, fileResource(rec, file), reason)
		return nil, apperr.FromCode(apperr.CodeResourceNotFound)
	}
	if !policy.CanUpdateFile(actor, &rec.Project, file, grants) {
		s.auditDeny(ctx, actor, audit.ActionFileUpdate, fileResource(rec, file), apperr.CodeAccessDenied)
		return nil, apperr.FromCode(apperr.CodeAccessDenied)
	}
	if patch.Discoverability != nil && !policy.CanChangeFileDiscoverability(actor, &rec.Project) {
		s.auditDeny(ctx, actor, audit.ActionFileUpdate, fileResource(rec, file), apperr.CodeAccessDenied)
		return nil, apperr.FromCode(apperr.CodeAccessDenied)
	}

	newSummary := file.Summary
	if patch.Summary != nil {
		newSummary = *patch.Summary
	}
	newDisc := file.Discoverability
	if patch.Discoverability != nil {
		newDisc = *patch.Discoverability
	}
	summaryChanged := newSummary != file.Summary
	discChanged := newDisc != file.Discoverability
	changed := summaryChanged || discChanged
	now := app.NowUTC(s.clock)

	// 仅摘要变化时重算文件摘要向量；路径不变，文件元数据向量不重算、不替换。
	var embedRes *app.EmbedResult
	if summaryChanged {
		res, err := embedSummary(ctx, s.embedder, newSummary)
		if err != nil {
			s.logger.Warn("file summary embedding failed", "error", err.Error())
			s.auditDeny(ctx, actor, audit.ActionFileUpdate, fileResource(rec, file), apperr.CodeServiceUnavailable)
			return nil, fmt.Errorf("%w: file summary embedding failed", app.ErrEmbeddingUnavailable)
		}
		embedRes = &res
	}

	if changed {
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			s.logger.Error("file update begin tx failed", "error", err.Error())
			s.auditDeny(ctx, actor, audit.ActionFileUpdate, fileResource(rec, file), apperr.CodeInternalError)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		defer func() { _ = tx.Rollback(ctx) }()

		if _, err := tx.Exec(ctx, `
UPDATE files SET summary = $2, discoverability = $3, updated_at = $4
WHERE file_id = $1`, fileID, newSummary, newDisc, now); err != nil {
			s.logger.Error("file update failed", "error", err.Error())
			s.auditDeny(ctx, actor, audit.ActionFileUpdate, fileResource(rec, file), apperr.CodeInternalError)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		if summaryChanged && embedRes != nil {
			if err := replaceFileEmbedding(ctx, tx, fileID, *embedRes, now); err != nil {
				s.logger.Error("file embedding update failed", "error", err.Error())
				s.auditDeny(ctx, actor, audit.ActionFileUpdate, fileResource(rec, file), apperr.CodeInternalError)
				return nil, apperr.FromCode(apperr.CodeInternalError)
			}
		}
		if err := s.auditAllowTx(ctx, tx, actor, audit.ActionFileUpdate, fileResource(rec, file)); err != nil {
			s.logger.Error("file update audit failed", "error", err.Error())
			s.auditDeny(ctx, actor, audit.ActionFileUpdate, fileResource(rec, file), apperr.CodeInternalError)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		if err := tx.Commit(ctx); err != nil {
			s.logger.Error("file update commit failed", "error", err.Error())
			s.auditDeny(ctx, actor, audit.ActionFileUpdate, fileResource(rec, file), apperr.CodeInternalError)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		file.Summary = newSummary
		file.Discoverability = newDisc
		file.UpdatedAt = now
	} else {
		s.auditAllow(ctx, actor, audit.ActionFileUpdate, fileResource(rec, file))
	}

	detail := buildFileDetail(actor, &rec.Project, file, grants)
	return &detail, nil
}

// ---------------- 审计辅助 ----------------

func (s *Service) auditAllow(ctx context.Context, actor *model.User, action string, res audit.Resource) {
	if s.audit == nil {
		return
	}
	s.audit.WriteBestEffort(ctx, audit.Event{
		Actor: actorUser(actor), Action: action, Resource: res,
		Decision: model.DecisionAllow, Reason: "ok",
	})
}

func (s *Service) auditAllowTx(ctx context.Context, tx pgx.Tx, actor *model.User, action string, res audit.Resource) error {
	if s.audit == nil {
		return nil
	}
	return s.audit.WriteWith(ctx, tx, audit.Event{
		Actor: actorUser(actor), Action: action, Resource: res,
		Decision: model.DecisionAllow, Reason: "ok",
	})
}

// auditProjectUpdateFailure 在字段校验失败时尽力解析项目资源并写 deny 审计。
func (s *Service) auditProjectUpdateFailure(ctx context.Context, actor *model.User, projectID uuid.UUID, reason string) {
	res := audit.Resource{Type: model.ResourceTypeProject, ID: projectID.String()}
	if rec, err := loadProjectRecord(ctx, s.pool, projectID); err == nil && rec != nil {
		res = projectResource(rec)
	}
	s.auditDeny(ctx, actor, audit.ActionProjectUpdate, res, reason)
}

// auditFileUpdateFailure 在字段校验失败时尽力解析文件/项目资源并写 deny 审计。
func (s *Service) auditFileUpdateFailure(ctx context.Context, actor *model.User, fileID uuid.UUID, reason string) {
	res := audit.Resource{Type: model.ResourceTypeFile, ID: fileID.String()}
	if f, err := loadFile(ctx, s.pool, fileID); err == nil && f != nil {
		if rec, err := loadProjectRecord(ctx, s.pool, f.ProjectID); err == nil && rec != nil {
			res = fileResource(rec, f)
		} else {
			res.Path = f.Path
			res.ProjectID = f.ProjectID.String()
		}
	}
	s.auditDeny(ctx, actor, audit.ActionFileUpdate, res, reason)
}

// ---------------- 嵌入持久化辅助 ----------------

// replaceProjectEmbedding 用当前模型摘要向量替换项目摘要嵌入（删除旧模型行，保持“当前模型一条”）。
func replaceProjectEmbedding(ctx context.Context, tx pgx.Tx, projectID uuid.UUID, res app.EmbedResult, now time.Time) error {
	vec := res.Vectors[0]
	if _, err := tx.Exec(ctx, `DELETE FROM project_embeddings WHERE project_id = $1`, projectID); err != nil {
		return fmt.Errorf("clear project embedding: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO project_embeddings (project_id, model_id, model_version, dimension, embedding, updated_at)
VALUES ($1, $2, $3, $4, $5::vector, $6)`,
		projectID, res.ModelID, res.ModelVersion, res.Dimension, vectorLiteral(vec), now); err != nil {
		return fmt.Errorf("insert project embedding: %w", err)
	}
	return nil
}

// replaceProjectMetaEmbedding 用当前模型元数据向量替换项目元数据嵌入（删除旧模型行，保持“当前模型一条”）。
func replaceProjectMetaEmbedding(ctx context.Context, tx pgx.Tx, projectID uuid.UUID, res app.EmbedResult, now time.Time) error {
	vec := res.Vectors[0]
	if _, err := tx.Exec(ctx, `DELETE FROM project_meta_embeddings WHERE project_id = $1`, projectID); err != nil {
		return fmt.Errorf("clear project meta embedding: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO project_meta_embeddings (project_id, model_id, model_version, dimension, embedding, updated_at)
VALUES ($1, $2, $3, $4, $5::vector, $6)`,
		projectID, res.ModelID, res.ModelVersion, res.Dimension, vectorLiteral(vec), now); err != nil {
		return fmt.Errorf("insert project meta embedding: %w", err)
	}
	return nil
}

// replaceFileEmbedding 用当前模型摘要向量替换文件摘要嵌入。
func replaceFileEmbedding(ctx context.Context, tx pgx.Tx, fileID uuid.UUID, res app.EmbedResult, now time.Time) error {
	vec := res.Vectors[0]
	if _, err := tx.Exec(ctx, `DELETE FROM file_embeddings WHERE file_id = $1`, fileID); err != nil {
		return fmt.Errorf("clear file embedding: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO file_embeddings (file_id, model_id, model_version, dimension, embedding, updated_at)
VALUES ($1, $2, $3, $4, $5::vector, $6)`,
		fileID, res.ModelID, res.ModelVersion, res.Dimension, vectorLiteral(vec), now); err != nil {
		return fmt.Errorf("insert file embedding: %w", err)
	}
	return nil
}

// vectorLiteral 将向量格式化为 pgvector 文本字面量（"[x,y,...]"）。
func vectorLiteral(v []float32) string {
	var b strings.Builder
	b.WriteByte('[')
	for i, x := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(x), 'g', -1, 32))
	}
	b.WriteByte(']')
	return b.String()
}
