package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/embedclient"
	"github.com/original-coding/feedstock/src/core/model"
	"github.com/original-coding/feedstock/src/core/policy"
	"github.com/original-coding/feedstock/src/core/store"
)

// 接入结果状态（spec/schemas/ingest-result.json）。
const (
	StatusCreated   = "created"
	StatusUpdated   = "updated"
	StatusUnchanged = "unchanged"
)

// Result 是 POST /connector/ingest 的成功响应（spec/schemas/ingest-result.json）。
type Result struct {
	SchemaVersion string    `json:"schema_version"`
	Status        string    `json:"status"`
	ProjectID     uuid.UUID `json:"project_id"`
	SnapshotHash  string    `json:"snapshot_hash"`
}

// Service 处理快照接入。所有写入（项目、文件、版本、嵌入、allow 审计）在同一事务内；
// 失败时回滚并可靠写入 deny 审计。
type Service struct {
	pool     *pgxpool.Pool
	clock    app.Clock
	audit    *audit.Writer
	embedder app.Embedder
	logger   *slog.Logger
}

// NewService 构造接入服务。clock 为 nil 时退化为真实时钟；logger 为 nil 时丢弃日志。
func NewService(pool *pgxpool.Pool, clock app.Clock, auditWriter *audit.Writer, embedder app.Embedder, logger *slog.Logger) *Service {
	if clock == nil {
		clock = app.NewClock(0)
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(discard{}, &slog.HandlerOptions{Level: slog.LevelError}))
	}
	return &Service{pool: pool, clock: clock, audit: auditWriter, embedder: embedder, logger: logger}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// AdvisoryLockKey 返回 (connector_id, project_name) 对应的 PostgreSQL advisory lock key。
// 同一项目接入在事务内以 pg_try_advisory_xact_lock 串行；占用中立即 409 connector.conflict。
func AdvisoryLockKey(connectorID uuid.UUID, projectName string) int64 {
	sum := sha256.Sum256([]byte("feedstock:ingest:" + connectorID.String() + "\x00" + projectName))
	return int64(binary.BigEndian.Uint64(sum[:8]))
}

// projectRow 是接入处理所需的项目行。
type projectRow struct {
	ProjectID                uuid.UUID
	ConnectorID              uuid.UUID
	ProjectName              string
	OwnerID                  uuid.UUID
	Summary                  string
	Tags                     []string
	ProjectMaxClassification string
	Discoverability          string
	CurrentSnapshotHash      *string
	CreatedAt                time.Time
	UpdatedAt                time.Time
}

func (p *projectRow) model() model.Project {
	tags := p.Tags
	if tags == nil {
		tags = []string{}
	}
	return model.Project{
		ProjectID:                p.ProjectID,
		ConnectorID:              p.ConnectorID,
		ProjectName:              p.ProjectName,
		OwnerID:                  p.OwnerID,
		Summary:                  p.Summary,
		Tags:                     tags,
		ProjectMaxClassification: p.ProjectMaxClassification,
		Discoverability:          p.Discoverability,
		CurrentSnapshotHash:      p.CurrentSnapshotHash,
		CreatedAt:                p.CreatedAt,
		UpdatedAt:                p.UpdatedAt,
	}
}

const projectRowSelect = `
SELECT project_id, connector_id, project_name, owner_id, summary, tags,
       project_max_classification, discoverability, current_snapshot_hash, created_at, updated_at
FROM projects`

func scanProjectRow(row pgx.Row) (*projectRow, error) {
	var p projectRow
	if err := row.Scan(&p.ProjectID, &p.ConnectorID, &p.ProjectName, &p.OwnerID, &p.Summary, &p.Tags,
		&p.ProjectMaxClassification, &p.Discoverability, &p.CurrentSnapshotHash, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return nil, err
	}
	p.CreatedAt = p.CreatedAt.UTC()
	p.UpdatedAt = p.UpdatedAt.UTC()
	if p.Tags == nil {
		p.Tags = []string{}
	}
	return &p, nil
}

func loadProject(ctx context.Context, q store.DBTX, connectorID uuid.UUID, projectName string) (*projectRow, error) {
	p, err := scanProjectRow(q.QueryRow(ctx, projectRowSelect+` WHERE connector_id = $1 AND project_name = $2`, connectorID, projectName))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load project: %w", err)
	}
	return p, nil
}

func loadProjectFiles(ctx context.Context, q store.DBTX, projectID uuid.UUID) ([]model.File, error) {
	rows, err := q.Query(ctx, `
SELECT file_id, project_id, path, summary, classification, discoverability, content_hash, present, created_at, updated_at
FROM files WHERE project_id = $1 ORDER BY path`, projectID)
	if err != nil {
		return nil, fmt.Errorf("load project files: %w", err)
	}
	defer rows.Close()
	out := []model.File{}
	for rows.Next() {
		var f model.File
		if err := rows.Scan(&f.FileID, &f.ProjectID, &f.Path, &f.Summary, &f.Classification, &f.Discoverability,
			&f.ContentHash, &f.Present, &f.CreatedAt, &f.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan project file: %w", err)
		}
		f.CreatedAt = f.CreatedAt.UTC()
		f.UpdatedAt = f.UpdatedAt.UTC()
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate project files: %w", err)
	}
	return out, nil
}

func actorUser(actor *model.User) audit.Actor {
	if actor == nil {
		return audit.Actor{Type: model.ActorTypeSystem, ID: "auth"}
	}
	return audit.Actor{Type: model.ActorTypeUser, ID: actor.UserID.String()}
}

// auditFailure 写入 ingest.submit deny 审计（尽力而为 + 重试）。resource 为 project：
// 项目存在时填 project UUID，否则 id 用提交的项目名；connector_id 必填。
func (s *Service) auditFailure(ctx context.Context, actor *model.User, connectorID uuid.UUID, projectName string, projectID *uuid.UUID, reason string) {
	if s.audit == nil {
		return
	}
	if projectID == nil || *projectID == uuid.Nil {
		if projectName != "" {
			var id uuid.UUID
			if err := s.pool.QueryRow(ctx, `SELECT project_id FROM projects WHERE connector_id = $1 AND project_name = $2`, connectorID, projectName).Scan(&id); err == nil {
				projectID = &id
			}
		}
	}
	res := audit.Resource{Type: model.ResourceTypeProject, ConnectorID: connectorID.String()}
	if projectID != nil && *projectID != uuid.Nil {
		res.ID = projectID.String()
		res.ProjectID = projectID.String()
	} else if projectName != "" {
		res.ID = projectName
	}
	s.audit.WriteBestEffort(ctx, audit.Event{
		Actor:    actorUser(actor),
		Action:   audit.ActionIngestSubmit,
		Resource: res,
		Decision: model.DecisionDeny,
		Reason:   reason,
	})
}

func (s *Service) auditAllowTx(ctx context.Context, tx pgx.Tx, actor *model.User, connectorID, projectID uuid.UUID, reason string) error {
	if s.audit == nil {
		return nil
	}
	return s.audit.WriteWith(ctx, tx, audit.Event{
		Actor:  actorUser(actor),
		Action: audit.ActionIngestSubmit,
		Resource: audit.Resource{
			Type:        model.ResourceTypeProject,
			ID:          projectID.String(),
			ConnectorID: connectorID.String(),
			ProjectID:   projectID.String(),
		},
		Decision: model.DecisionAllow,
		Reason:   reason,
	})
}

// Ingest 处理一次快照提交。actor 为提交用户（由用户 PAT/JWT 认证），conn 为连接器凭据
// 确定的连接器。
//
// 校验顺序（docs/catalog-search.md）：校验/重算 hash → 权限 → 项目锁 → 幂等 → 密级规则 → 嵌入 →
// 同一事务写入项目/文件/版本/嵌入与 allow 审计。任一步失败都保留上一版快照不变并写
// deny 审计。
func (s *Service) Ingest(ctx context.Context, actor *model.User, conn *model.Connector, input *ManifestInput) (*Result, error) {
	if actor == nil {
		return nil, apperr.FromCode(apperr.CodeAuthLoginRequired)
	}
	if conn == nil {
		return nil, apperr.FromCode(apperr.CodeConnectorCredentialInvalid)
	}
	connectorID := conn.ConnectorID

	// 审计失败时用于 resource 的项目名（项目不存在时 id 用项目名；长度受控、去掉 NUL，
	// 避免把任意畸形输入原样写入审计）。
	auditName := auditProjectName(input)

	// ---- 1-6：纯校验 + 重算快照 hash ----
	manifest, aerr := ValidateManifest(input)
	if aerr != nil {
		s.auditFailure(ctx, actor, connectorID, auditName, nil, aerr.Code)
		return nil, aerr
	}

	now := app.NowUTC(s.clock)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.logger.Error("ingest begin tx failed", "request_id", audit.RequestID(ctx), "error", err.Error())
		s.auditFailure(ctx, actor, connectorID, auditName, nil, apperr.CodeInternalError)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rollbackAndFail := func(projectID *uuid.UUID, reason string, _ error, pubErr error) (*Result, error) {
		_ = tx.Rollback(ctx)
		s.auditFailure(ctx, actor, connectorID, auditName, projectID, reason)
		return nil, pubErr
	}

	// ---- 7：权限（已有项目：owner/admin 或有效项目级 manage_grants 且非 hidden）---
	existing, err := loadProject(ctx, tx, connectorID, manifest.Project.Name)
	if err != nil {
		s.logger.Error("ingest load project failed", "request_id", audit.RequestID(ctx), "error", err.Error())
		return rollbackAndFail(nil, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
	}
	if existing != nil {
		allowed, err := s.checkExistingPermission(ctx, tx, actor, existing, now)
		if err != nil {
			s.logger.Error("ingest load grants failed", "request_id", audit.RequestID(ctx), "error", err.Error())
			return rollbackAndFail(&existing.ProjectID, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
		}
		if !allowed {
			return rollbackAndFail(&existing.ProjectID, apperr.CodeAccessDenied, nil, apperr.FromCode(apperr.CodeAccessDenied))
		}
	}

	// ---- 8：advisory xact lock；占用中立即 409 connector.conflict ----
	lockKey := AdvisoryLockKey(connectorID, manifest.Project.Name)
	var locked bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, lockKey).Scan(&locked); err != nil {
		s.logger.Error("ingest advisory lock failed", "request_id", audit.RequestID(ctx), "error", err.Error())
		return rollbackAndFail(nil, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
	}
	if !locked {
		var pid *uuid.UUID
		if existing != nil {
			pid = &existing.ProjectID
		}
		return rollbackAndFail(pid, apperr.CodeConnectorConflict, nil, apperr.FromCode(apperr.CodeConnectorConflict))
	}

	// 持锁后重读并再次校验权限：避免“读取时项目不存在 / 权限已变”与并发接入竞态。
	existing, err = loadProject(ctx, tx, connectorID, manifest.Project.Name)
	if err != nil {
		s.logger.Error("ingest reload project failed", "request_id", audit.RequestID(ctx), "error", err.Error())
		return rollbackAndFail(nil, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
	}
	if existing != nil {
		allowed, err := s.checkExistingPermission(ctx, tx, actor, existing, now)
		if err != nil {
			s.logger.Error("ingest reload grants failed", "request_id", audit.RequestID(ctx), "error", err.Error())
			return rollbackAndFail(&existing.ProjectID, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
		}
		if !allowed {
			return rollbackAndFail(&existing.ProjectID, apperr.CodeAccessDenied, nil, apperr.FromCode(apperr.CodeAccessDenied))
		}
	}

	// ---- 9：幂等 unchanged（不更新、不重新嵌入、不产生新版本）----
	if existing != nil && existing.CurrentSnapshotHash != nil && *existing.CurrentSnapshotHash == manifest.SnapshotHash {
		if err := s.auditAllowTx(ctx, tx, actor, connectorID, existing.ProjectID, StatusUnchanged); err != nil {
			s.logger.Error("ingest audit unchanged failed", "request_id", audit.RequestID(ctx), "error", err.Error())
			return rollbackAndFail(&existing.ProjectID, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
		}
		if err := tx.Commit(ctx); err != nil {
			s.logger.Error("ingest commit unchanged failed", "request_id", audit.RequestID(ctx), "error", err.Error())
			return rollbackAndFail(&existing.ProjectID, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
		}
		return &Result{SchemaVersion: "1", Status: StatusUnchanged, ProjectID: existing.ProjectID, SnapshotHash: manifest.SnapshotHash}, nil
	}

	// ---- 10：密级规则 ----
	var existingFiles []model.File
	existingByPath := map[string]*model.File{}
	if existing != nil {
		existingFiles, err = loadProjectFiles(ctx, tx, existing.ProjectID)
		if err != nil {
			s.logger.Error("ingest load files failed", "request_id", audit.RequestID(ctx), "error", err.Error())
			return rollbackAndFail(&existing.ProjectID, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
		}
		for i := range existingFiles {
			existingByPath[existingFiles[i].Path] = &existingFiles[i]
		}

		// 10a. 既有文件（含曾移除）密级变更 → 整次失败。
		var changeFields []apperr.FieldError
		for i, f := range manifest.Files {
			if ef, ok := existingByPath[f.Path]; ok && ef.Classification != f.Classification {
				changeFields = append(changeFields, apperr.FieldError{
					Field:   fmt.Sprintf("files[%d].classification", i),
					Message: fmt.Sprintf("cannot change classification from %s to %s", ef.Classification, f.Classification),
				})
			}
		}
		if len(changeFields) > 0 {
			cerr := &apperr.Error{
				Code:   apperr.CodeIngestClassificationChange,
				Detail: "An existing file cannot change its classification.",
				Fields: changeFields,
				Status: apperr.HTTPStatus(apperr.CodeIngestClassificationChange),
			}
			return rollbackAndFail(&existing.ProjectID, apperr.CodeIngestClassificationChange, nil, cerr)
		}

		// 10b. 新文件密级高于项目最高密级 → 整次失败。
		maxRank := classificationRank(existing.ProjectMaxClassification)
		var highFields []apperr.FieldError
		for i, f := range manifest.Files {
			if _, ok := existingByPath[f.Path]; ok {
				continue
			}
			if classificationRank(f.Classification) > maxRank {
				highFields = append(highFields, apperr.FieldError{
					Field:   fmt.Sprintf("files[%d].classification", i),
					Message: fmt.Sprintf("classification %s exceeds project maximum %s", f.Classification, existing.ProjectMaxClassification),
				})
			}
		}
		if len(highFields) > 0 {
			return rollbackAndFail(&existing.ProjectID, apperr.CodeIngestUnsupportedClass, nil, UnsupportedClassificationError(highFields...))
		}
	}

	// 项目最高密级：新项目取本次快照最高密级；已有项目固定不变。
	projectMax := ""
	if existing != nil {
		projectMax = existing.ProjectMaxClassification
	} else {
		for _, f := range manifest.Files {
			if classificationRank(f.Classification) > classificationRank(projectMax) {
				projectMax = f.Classification
			}
		}
	}

	// ---- 11：嵌入（摘要向量 + 元数据向量；≤64/批；失败 503 且不切快照）----
	// 文本顺序固定为：[项目摘要, 项目元数据（名称+排序标签）, 各文件摘要（按 Canonical.Files 顺序）...,
	// 各文件路径（同顺序）...]；摘要向量与元数据向量分别落 project_embeddings / project_meta_embeddings
	// 与 file_embeddings / file_meta_embeddings。
	canonicalFiles := manifest.Canonical.Files
	nFiles := len(canonicalFiles)
	texts := make([]string, 0, 2+2*nFiles)
	texts = append(texts, manifest.Project.Summary)
	texts = append(texts, model.ProjectMetadataText(manifest.Project.Name, manifest.Project.Tags))
	for _, cf := range canonicalFiles {
		texts = append(texts, cf.Summary)
	}
	for _, cf := range canonicalFiles {
		texts = append(texts, model.FileMetadataText(cf.Path))
	}
	embedRes, err := embedclient.EmbedBatched(ctx, s.embedder, texts)
	if err != nil {
		s.logger.Warn("ingest embedding failed", "request_id", audit.RequestID(ctx), "error", err.Error())
		var pid *uuid.UUID
		if existing != nil {
			pid = &existing.ProjectID
		}
		return rollbackAndFail(pid, apperr.CodeServiceUnavailable, err,
			fmt.Errorf("%w: ingest embedding failed", app.ErrEmbeddingUnavailable))
	}
	projectSummaryVec := embedRes.Vectors[0]
	projectMetaVec := embedRes.Vectors[1]
	fileSummaryVecs := make(map[string][]float32, nFiles)
	fileMetaVecs := make(map[string][]float32, nFiles)
	for j, cf := range canonicalFiles {
		fileSummaryVecs[cf.Path] = embedRes.Vectors[2+j]
		fileMetaVecs[cf.Path] = embedRes.Vectors[2+nFiles+j]
	}

	// ---- 12：同一事务写入项目、文件、版本、嵌入与 allow 审计 ----
	status := StatusUpdated
	var projectID uuid.UUID
	if existing == nil {
		status = StatusCreated
		projectID = uuid.New()
		if _, err := tx.Exec(ctx, `
INSERT INTO projects (project_id, connector_id, project_name, owner_id, summary, tags,
                      project_max_classification, discoverability, current_snapshot_hash, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $10)`,
			projectID, connectorID, manifest.Project.Name, actor.UserID, manifest.Project.Summary, manifest.Project.Tags,
			projectMax, model.DiscoverabilityPublic, manifest.SnapshotHash, now); err != nil {
			s.logger.Error("ingest insert project failed", "request_id", audit.RequestID(ctx), "error", err.Error())
			return rollbackAndFail(nil, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
		}
	} else {
		projectID = existing.ProjectID
		if _, err := tx.Exec(ctx, `
UPDATE projects SET summary = $2, tags = $3, current_snapshot_hash = $4, updated_at = $5
WHERE project_id = $1`,
			projectID, manifest.Project.Summary, manifest.Project.Tags, manifest.SnapshotHash, now); err != nil {
			s.logger.Error("ingest update project failed", "request_id", audit.RequestID(ctx), "error", err.Error())
			return rollbackAndFail(&projectID, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
		}
	}

	// canonical files 已按 path 排序；逐个 upsert 并维护 file_versions。
	fileIDs := make(map[string]uuid.UUID, len(manifest.Canonical.Files))
	inSnapshot := make(map[string]bool, len(manifest.Canonical.Files))
	for _, cf := range manifest.Canonical.Files {
		inSnapshot[cf.Path] = true
		ef := existingByPath[cf.Path]
		if ef == nil {
			fileID := uuid.New()
			fileIDs[cf.Path] = fileID
			if _, err := tx.Exec(ctx, `
INSERT INTO files (file_id, project_id, path, summary, classification, discoverability, content_hash, present, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, true, $8, $8)`,
				fileID, projectID, cf.Path, cf.Summary, cf.Classification, model.DiscoverabilityPublic, cf.ContentHash, now); err != nil {
				s.logger.Error("ingest insert file failed", "request_id", audit.RequestID(ctx), "error", err.Error())
				return rollbackAndFail(&projectID, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
			}
			if _, err := tx.Exec(ctx, `
INSERT INTO file_versions (version_id, file_id, content_hash, summary, created_at)
VALUES ($1, $2, $3, $4, $5)`, uuid.New(), fileID, cf.ContentHash, cf.Summary, now); err != nil {
				s.logger.Error("ingest insert file version failed", "request_id", audit.RequestID(ctx), "error", err.Error())
				return rollbackAndFail(&projectID, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
			}
			continue
		}

		fileIDs[cf.Path] = ef.FileID
		versionChanged := ef.ContentHash != cf.ContentHash
		summaryChanged := ef.Summary != cf.Summary
		updatedAt := ef.UpdatedAt
		if versionChanged || summaryChanged || !ef.Present {
			updatedAt = now
		}
		if _, err := tx.Exec(ctx, `
UPDATE files SET content_hash = $2, summary = $3, present = true, updated_at = $4
WHERE file_id = $1`, ef.FileID, cf.ContentHash, cf.Summary, updatedAt); err != nil {
			s.logger.Error("ingest update file failed", "request_id", audit.RequestID(ctx), "error", err.Error())
			return rollbackAndFail(&projectID, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
		}
		if versionChanged || summaryChanged {
			if _, err := tx.Exec(ctx, `
INSERT INTO file_versions (version_id, file_id, content_hash, summary, created_at)
VALUES ($1, $2, $3, $4, $5)`, uuid.New(), ef.FileID, cf.ContentHash, cf.Summary, now); err != nil {
				s.logger.Error("ingest insert file version failed", "request_id", audit.RequestID(ctx), "error", err.Error())
				return rollbackAndFail(&projectID, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
			}
		}
	}

	// 不在当前快照中的旧文件只隐藏（present=false），保留密级/discoverability/授权/版本/向量。
	paths := make([]string, 0, len(manifest.Canonical.Files))
	for _, cf := range manifest.Canonical.Files {
		paths = append(paths, cf.Path)
	}
	if _, err := tx.Exec(ctx, `
UPDATE files SET present = false
WHERE project_id = $1 AND present = true AND path <> ALL($2::text[])`, projectID, paths); err != nil {
		s.logger.Error("ingest hide removed files failed", "request_id", audit.RequestID(ctx), "error", err.Error())
		return rollbackAndFail(&projectID, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
	}

	// 嵌入索引：摘要向量与元数据向量分表存储；项目与本次快照每个文件在每类表各一条
	// 当前模型向量（先删该项目/文件的旧模型行再插入）；不在快照中的移除文件保留旧向量（含元数据向量）。
	if _, err := tx.Exec(ctx, `DELETE FROM project_embeddings WHERE project_id = $1`, projectID); err != nil {
		s.logger.Error("ingest clear project embedding failed", "request_id", audit.RequestID(ctx), "error", err.Error())
		return rollbackAndFail(&projectID, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO project_embeddings (project_id, model_id, model_version, dimension, embedding, updated_at)
VALUES ($1, $2, $3, $4, $5::vector, $6)`,
		projectID, embedRes.ModelID, embedRes.ModelVersion, embedRes.Dimension, vectorLiteral(projectSummaryVec), now); err != nil {
		s.logger.Error("ingest insert project embedding failed", "request_id", audit.RequestID(ctx), "error", err.Error())
		return rollbackAndFail(&projectID, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
	}
	if _, err := tx.Exec(ctx, `DELETE FROM project_meta_embeddings WHERE project_id = $1`, projectID); err != nil {
		s.logger.Error("ingest clear project meta embedding failed", "request_id", audit.RequestID(ctx), "error", err.Error())
		return rollbackAndFail(&projectID, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO project_meta_embeddings (project_id, model_id, model_version, dimension, embedding, updated_at)
VALUES ($1, $2, $3, $4, $5::vector, $6)`,
		projectID, embedRes.ModelID, embedRes.ModelVersion, embedRes.Dimension, vectorLiteral(projectMetaVec), now); err != nil {
		s.logger.Error("ingest insert project meta embedding failed", "request_id", audit.RequestID(ctx), "error", err.Error())
		return rollbackAndFail(&projectID, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
	}
	for _, cf := range canonicalFiles {
		fileID := fileIDs[cf.Path]
		if _, err := tx.Exec(ctx, `DELETE FROM file_embeddings WHERE file_id = $1`, fileID); err != nil {
			s.logger.Error("ingest clear file embedding failed", "request_id", audit.RequestID(ctx), "error", err.Error())
			return rollbackAndFail(&projectID, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO file_embeddings (file_id, model_id, model_version, dimension, embedding, updated_at)
VALUES ($1, $2, $3, $4, $5::vector, $6)`,
			fileID, embedRes.ModelID, embedRes.ModelVersion, embedRes.Dimension, vectorLiteral(fileSummaryVecs[cf.Path]), now); err != nil {
			s.logger.Error("ingest insert file embedding failed", "request_id", audit.RequestID(ctx), "error", err.Error())
			return rollbackAndFail(&projectID, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
		}
		if _, err := tx.Exec(ctx, `DELETE FROM file_meta_embeddings WHERE file_id = $1`, fileID); err != nil {
			s.logger.Error("ingest clear file meta embedding failed", "request_id", audit.RequestID(ctx), "error", err.Error())
			return rollbackAndFail(&projectID, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO file_meta_embeddings (file_id, model_id, model_version, dimension, embedding, updated_at)
VALUES ($1, $2, $3, $4, $5::vector, $6)`,
			fileID, embedRes.ModelID, embedRes.ModelVersion, embedRes.Dimension, vectorLiteral(fileMetaVecs[cf.Path]), now); err != nil {
			s.logger.Error("ingest insert file meta embedding failed", "request_id", audit.RequestID(ctx), "error", err.Error())
			return rollbackAndFail(&projectID, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
		}
	}

	if err := s.auditAllowTx(ctx, tx, actor, connectorID, projectID, status); err != nil {
		s.logger.Error("ingest audit allow failed", "request_id", audit.RequestID(ctx), "error", err.Error())
		return rollbackAndFail(&projectID, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
	}
	if err := tx.Commit(ctx); err != nil {
		s.logger.Error("ingest commit failed", "request_id", audit.RequestID(ctx), "error", err.Error())
		return rollbackAndFail(&projectID, apperr.CodeInternalError, err, apperr.FromCode(apperr.CodeInternalError))
	}
	return &Result{SchemaVersion: "1", Status: status, ProjectID: projectID, SnapshotHash: manifest.SnapshotHash}, nil
}

// auditProjectName 提取用于审计 resource 的项目名：去掉 NUL 并限制在项目名上限内；
// 不要求名称满足全部字段约束（校验失败时仍可用于定位 resource）。
func auditProjectName(input *ManifestInput) string {
	if input == nil || input.Project == nil || input.Project.Name == nil {
		return ""
	}
	name := strings.ReplaceAll(*input.Project.Name, "\x00", "")
	if name == "" {
		return ""
	}
	if utf8.RuneCountInString(name) > MaxProjectName {
		name = string([]rune(name)[:MaxProjectName])
	}
	return name
}

// checkExistingPermission 校验对已有项目的接入权限：owner/admin，或有效项目级
// manage_grants 且项目非 hidden（policy.CanManageProjectGrants）。管理员/管理者代为
// 接入不改变 owner。
func (s *Service) checkExistingPermission(ctx context.Context, tx pgx.Tx, actor *model.User, existing *projectRow, now time.Time) (bool, error) {
	grants, err := policy.LoadUserGrants(ctx, tx, actor.UserID, now)
	if err != nil {
		return false, err
	}
	project := existing.model()
	return policy.CanManageProjectGrants(actor, &project, grants), nil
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
