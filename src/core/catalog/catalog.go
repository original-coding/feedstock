// Package catalog 实现中心目录面的项目详情与项目/文件描述符更新（摘要、标签、
// discoverability），并负责摘要变更时的重嵌入、权限边界与审计。
//
// 可见性/访问状态/更新权限全部复用 src/core/policy；错误使用 src/core/apperr；
// 审计写入 src/core/audit；嵌入通过 app.Embedder（批量 ≤64，失败映射 503）。
package catalog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/connectors"
	"github.com/original-coding/feedstock/src/core/embedclient"
	"github.com/original-coding/feedstock/src/core/model"
	"github.com/original-coding/feedstock/src/core/policy"
	"github.com/original-coding/feedstock/src/core/store"
)

// 字段上限（与 OpenAPI ProjectPatch/FilePatch 及 ingest 约束一致；长度按 Unicode 码点计）。
const (
	MaxSummary = 4096
	MaxTags    = 128
	MaxTagLen  = 64
)

// FileDetail 是项目详情中的文件描述符（spec FileDetail；access_status 必填）。
type FileDetail struct {
	FileID          uuid.UUID `json:"file_id"`
	Path            string    `json:"path"`
	Summary         string    `json:"summary"`
	ContentHash     string    `json:"content_hash"`
	Classification  string    `json:"classification"`
	Discoverability string    `json:"discoverability"`
	AccessStatus    string    `json:"access_status"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// ProjectDetail 是 POST /projects/detail 与 /projects/update 的响应（spec ProjectDetail）。
type ProjectDetail struct {
	ProjectID                uuid.UUID      `json:"project_id"`
	ConnectorID              uuid.UUID      `json:"connector_id"`
	ConnectorName            *string        `json:"connector_name,omitempty"`
	ConnectorOwner           *model.UserRef `json:"connector_owner,omitempty"`
	ProjectName              string         `json:"project_name"`
	ProjectSummary           string         `json:"project_summary"`
	Tags                     []string       `json:"tags"`
	ProjectMaxClassification string         `json:"project_max_classification"`
	Owner                    model.UserRef  `json:"owner"`
	Discoverability          string         `json:"discoverability"`
	UpdatedAt                time.Time      `json:"updated_at"`
	ConnectorOnline          bool           `json:"connector_online"`
	Files                    []FileDetail   `json:"files"`
}

// ProjectPatch 是 /projects/update 的可选字段（nil 表示未提供）。
type ProjectPatch struct {
	ProjectSummary  *string
	Tags            *[]string
	Discoverability *string
}

// FilePatch 是 /files/update 的可选字段（nil 表示未提供）。
type FilePatch struct {
	Summary         *string
	Discoverability *string
}

// IsEmpty 返回 patch 是否未提供任何字段。
func (p ProjectPatch) IsEmpty() bool {
	return p.ProjectSummary == nil && p.Tags == nil && p.Discoverability == nil
}

// IsEmpty 返回 patch 是否未提供任何字段。
func (p FilePatch) IsEmpty() bool {
	return p.Summary == nil && p.Discoverability == nil
}

// ValidateProjectPatch 校验项目 patch 的字段约束（unknown 字段由 HTTP 层严格解码拒绝）。
// 字段错误路径与 OpenAPI 字段名一致：project_summary、tags、tags[i]、discoverability。
func ValidateProjectPatch(p ProjectPatch) *apperr.Error {
	if p.IsEmpty() {
		return apperr.Validation(apperr.FieldError{Field: "body", Message: "at least one field is required"})
	}
	var fields []apperr.FieldError
	if p.ProjectSummary != nil && !validSummary(*p.ProjectSummary) {
		fields = append(fields, apperr.FieldError{Field: "project_summary", Message: fmt.Sprintf("must be 1..%d characters and must not contain NUL", MaxSummary)})
	}
	if p.Tags != nil {
		tags := *p.Tags
		if len(tags) > MaxTags {
			fields = append(fields, apperr.FieldError{Field: "tags", Message: fmt.Sprintf("must contain at most %d tags", MaxTags)})
		}
		for i, tag := range tags {
			if !validTag(tag) {
				fields = append(fields, apperr.FieldError{Field: fmt.Sprintf("tags[%d]", i), Message: fmt.Sprintf("must be 1..%d characters and must not contain NUL", MaxTagLen)})
			}
		}
	}
	if p.Discoverability != nil && !validDiscoverability(*p.Discoverability) {
		fields = append(fields, apperr.FieldError{Field: "discoverability", Message: "must be one of public, restricted, hidden"})
	}
	if len(fields) > 0 {
		return apperr.Validation(fields...)
	}
	return nil
}

// ValidateFilePatch 校验文件 patch 的字段约束（unknown 字段由 HTTP 层严格解码拒绝）。
func ValidateFilePatch(p FilePatch) *apperr.Error {
	if p.IsEmpty() {
		return apperr.Validation(apperr.FieldError{Field: "body", Message: "at least one field is required"})
	}
	var fields []apperr.FieldError
	if p.Summary != nil && !validSummary(*p.Summary) {
		fields = append(fields, apperr.FieldError{Field: "summary", Message: fmt.Sprintf("must be 1..%d characters and must not contain NUL", MaxSummary)})
	}
	if p.Discoverability != nil && !validDiscoverability(*p.Discoverability) {
		fields = append(fields, apperr.FieldError{Field: "discoverability", Message: "must be one of public, restricted, hidden"})
	}
	if len(fields) > 0 {
		return apperr.Validation(fields...)
	}
	return nil
}

func validSummary(s string) bool {
	// PostgreSQL text 不接受 NUL 字节；schema 未单独约束 summary 的 NUL，这里显式拒绝，
	// 避免写入阶段 500。
	if s == "" || strings.ContainsRune(s, 0) {
		return false
	}
	return utf8.RuneCountInString(s) <= MaxSummary
}

func validTag(tag string) bool {
	if tag == "" || strings.ContainsRune(tag, 0) {
		return false
	}
	return utf8.RuneCountInString(tag) <= MaxTagLen
}

func validDiscoverability(v string) bool {
	switch v {
	case model.DiscoverabilityPublic, model.DiscoverabilityRestricted, model.DiscoverabilityHidden:
		return true
	default:
		return false
	}
}

func sortedTags(tags []string) []string {
	out := make([]string, len(tags))
	copy(out, tags)
	// UTF-8 字节序升序；保留重复。
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// Service 提供目录详情与描述符更新。
type Service struct {
	pool         *pgxpool.Pool
	clock        app.Clock
	audit        *audit.Writer
	embedder     app.Embedder
	offlineAfter time.Duration
	logger       *slog.Logger
}

// NewService 构造目录服务。offlineAfter ≤0 时使用 app.DefaultConnectorOfflineAfter。
func NewService(pool *pgxpool.Pool, clock app.Clock, auditWriter *audit.Writer, embedder app.Embedder, offlineAfter time.Duration, logger *slog.Logger) *Service {
	if clock == nil {
		clock = app.NewClock(0)
	}
	if offlineAfter <= 0 {
		offlineAfter = app.DefaultConnectorOfflineAfter
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(discard{}, &slog.HandlerOptions{Level: slog.LevelError}))
	}
	return &Service{pool: pool, clock: clock, audit: auditWriter, embedder: embedder, offlineAfter: offlineAfter, logger: logger}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// projectRecord 是项目行 + owner 显示名 + 所属连接器名称/所有者（查询时按当前记录解析）。
type projectRecord struct {
	Project            model.Project
	OwnerDisplayName   string
	ConnectorName      *string
	ConnectorOwnerID   uuid.UUID
	ConnectorOwnerName string
}

const projectSelect = `
SELECT p.project_id, p.connector_id, p.project_name, p.owner_id, u.display_name, p.summary, p.tags,
       p.project_max_classification, p.discoverability, p.current_snapshot_hash, p.created_at, p.updated_at,
       c.name, c.owner_id, cu.display_name
FROM projects p
JOIN users u ON u.user_id = p.owner_id
JOIN connectors c ON c.connector_id = p.connector_id
JOIN users cu ON cu.user_id = c.owner_id`

func scanProjectRecord(row pgx.Row) (*projectRecord, error) {
	var rec projectRecord
	p := &rec.Project
	if err := row.Scan(&p.ProjectID, &p.ConnectorID, &p.ProjectName, &p.OwnerID, &rec.OwnerDisplayName,
		&p.Summary, &p.Tags, &p.ProjectMaxClassification, &p.Discoverability, &p.CurrentSnapshotHash,
		&p.CreatedAt, &p.UpdatedAt, &rec.ConnectorName, &rec.ConnectorOwnerID, &rec.ConnectorOwnerName); err != nil {
		return nil, err
	}
	p.CreatedAt = p.CreatedAt.UTC()
	p.UpdatedAt = p.UpdatedAt.UTC()
	if p.Tags == nil {
		p.Tags = []string{}
	}
	return &rec, nil
}

func loadProjectRecord(ctx context.Context, q store.DBTX, projectID uuid.UUID) (*projectRecord, error) {
	rec, err := scanProjectRecord(q.QueryRow(ctx, projectSelect+` WHERE p.project_id = $1`, projectID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load project: %w", err)
	}
	return rec, nil
}

const fileSelect = `
SELECT file_id, project_id, path, summary, classification, discoverability, content_hash, present, created_at, updated_at
FROM files`

func scanFile(row pgx.Row) (*model.File, error) {
	var f model.File
	if err := row.Scan(&f.FileID, &f.ProjectID, &f.Path, &f.Summary, &f.Classification, &f.Discoverability,
		&f.ContentHash, &f.Present, &f.CreatedAt, &f.UpdatedAt); err != nil {
		return nil, err
	}
	f.CreatedAt = f.CreatedAt.UTC()
	f.UpdatedAt = f.UpdatedAt.UTC()
	return &f, nil
}

func loadFile(ctx context.Context, q store.DBTX, fileID uuid.UUID) (*model.File, error) {
	f, err := scanFile(q.QueryRow(ctx, fileSelect+` WHERE file_id = $1`, fileID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load file: %w", err)
	}
	return f, nil
}

func loadProjectFiles(ctx context.Context, q store.DBTX, projectID uuid.UUID) ([]model.File, error) {
	rows, err := q.Query(ctx, fileSelect+` WHERE project_id = $1 ORDER BY path`, projectID)
	if err != nil {
		return nil, fmt.Errorf("load project files: %w", err)
	}
	defer rows.Close()
	out := []model.File{}
	for rows.Next() {
		f, err := scanFile(rows)
		if err != nil {
			return nil, fmt.Errorf("scan project file: %w", err)
		}
		out = append(out, *f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate project files: %w", err)
	}
	return out, nil
}

func (s *Service) connectorOnline(ctx context.Context, q store.DBTX, connectorID uuid.UUID) (bool, error) {
	var credHash *string
	var lastSeen *time.Time
	err := q.QueryRow(ctx, `SELECT credential_hash, last_seen_at FROM connectors WHERE connector_id = $1`, connectorID).Scan(&credHash, &lastSeen)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load connector: %w", err)
	}
	c := model.Connector{CredentialHash: credHash, LastSeenAt: lastSeen}
	return connectors.Online(&c, s.clock.Now(), s.offlineAfter), nil
}

func actorUser(actor *model.User) audit.Actor {
	if actor == nil {
		return audit.Actor{Type: model.ActorTypeSystem, ID: "auth"}
	}
	return audit.Actor{Type: model.ActorTypeUser, ID: actor.UserID.String()}
}

func (s *Service) auditDeny(ctx context.Context, actor *model.User, action string, res audit.Resource, reason string) {
	if s.audit == nil {
		return
	}
	s.audit.WriteBestEffort(ctx, audit.Event{
		Actor:    actorUser(actor),
		Action:   action,
		Resource: res,
		Decision: model.DecisionDeny,
		Reason:   reason,
	})
}

func projectResource(rec *projectRecord) audit.Resource {
	return audit.Resource{
		Type:        model.ResourceTypeProject,
		ID:          rec.Project.ProjectID.String(),
		ConnectorID: rec.Project.ConnectorID.String(),
		ProjectID:   rec.Project.ProjectID.String(),
	}
}

func fileResource(rec *projectRecord, file *model.File) audit.Resource {
	return audit.Resource{
		Type:        model.ResourceTypeFile,
		ID:          file.FileID.String(),
		ConnectorID: rec.Project.ConnectorID.String(),
		ProjectID:   rec.Project.ProjectID.String(),
		Path:        file.Path,
	}
}

// visiblePresentFiles 返回调用者可见的当前快照文件（owner/admin 含 hidden；其他仅 fileVisible），
// 按 path 的 UTF-8 字节序升序。
func visiblePresentFiles(actor *model.User, rec *projectRecord, files []model.File, grants *policy.UserGrants) []model.File {
	out := make([]model.File, 0, len(files))
	for i := range files {
		f := files[i]
		if !f.Present {
			continue
		}
		if policy.CanSeeFile(actor, &rec.Project, &f, grants) {
			out = append(out, f)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// ProjectDetail 返回项目详情：项目不存在或对调用者不可见 → 404（非 owner/admin
// 还要求至少一个可见的当前快照文件，见 docs/current.md 第 3 节“检索/管理页可见”）；返回可见文件
// （owner/admin 含 hidden；其他用户仅 fileVisible；移除文件永不返回）。
// 审计：成功写 project.view allow + 每个可见文件 file.view allow；不可见但存在写
// project.view deny；不存在不写审计。
func (s *Service) ProjectDetail(ctx context.Context, actor *model.User, projectID uuid.UUID) (*ProjectDetail, error) {
	if actor == nil {
		return nil, apperr.FromCode(apperr.CodeAuthLoginRequired)
	}
	rec, err := loadProjectRecord(ctx, s.pool, projectID)
	if err != nil {
		s.logger.Error("catalog load project failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if rec == nil {
		return nil, apperr.FromCode(apperr.CodeResourceNotFound)
	}
	grants, err := policy.LoadUserGrants(ctx, s.pool, actor.UserID, s.clock.Now())
	if err != nil {
		s.logger.Error("catalog load grants failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	files, err := loadProjectFiles(ctx, s.pool, projectID)
	if err != nil {
		s.logger.Error("catalog load files failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}

	visible := visiblePresentFiles(actor, rec, files, grants)
	ownerAdmin := policy.IsOwner(actor, &rec.Project) || policy.IsAdmin(actor)
	if !policy.CanSeeProject(actor, &rec.Project, grants) || (!ownerAdmin && len(visible) == 0) {
		reason := "not_visible"
		switch {
		case rec.Project.Discoverability == model.DiscoverabilityHidden:
			reason = "hidden"
		case policy.CanSeeProject(actor, &rec.Project, grants):
			// 项目本身可见，但调用者没有可见的当前快照文件（无可见文件项目对非
			// owner/admin 按“检索/管理页可见”规则返回 404，避免泄露隐藏/已移除文件）。
			reason = "no_visible_files"
		}
		s.auditDeny(ctx, actor, audit.ActionProjectView, projectResource(rec), reason)
		return nil, apperr.FromCode(apperr.CodeResourceNotFound)
	}

	online, err := s.connectorOnline(ctx, s.pool, rec.Project.ConnectorID)
	if err != nil {
		s.logger.Error("catalog connector online check failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	detail := buildProjectDetail(rec, visible, actor, grants, online)

	// 成功审计：project.view + 每个可见文件 file.view（尽力写入，不阻塞响应）。
	if s.audit != nil {
		s.audit.WriteBestEffort(ctx, audit.Event{
			Actor: actorUser(actor), Action: audit.ActionProjectView, Resource: projectResource(rec),
			Decision: model.DecisionAllow, Reason: "ok",
		})
		for i := range visible {
			f := visible[i]
			s.audit.WriteBestEffort(ctx, audit.Event{
				Actor: actorUser(actor), Action: audit.ActionFileView, Resource: fileResource(rec, &f),
				Decision: model.DecisionAllow, Reason: "ok",
			})
		}
	}
	return detail, nil
}

func buildProjectDetail(rec *projectRecord, visible []model.File, actor *model.User, grants *policy.UserGrants, connectorOnline bool) *ProjectDetail {
	tags := rec.Project.Tags
	if tags == nil {
		tags = []string{}
	}
	files := make([]FileDetail, 0, len(visible))
	for i := range visible {
		f := visible[i]
		files = append(files, FileDetail{
			FileID:          f.FileID,
			Path:            f.Path,
			Summary:         f.Summary,
			ContentHash:     f.ContentHash,
			Classification:  f.Classification,
			Discoverability: f.Discoverability,
			AccessStatus:    policy.FileAccessStatus(actor, &rec.Project, &f, grants),
			UpdatedAt:       f.UpdatedAt,
		})
	}
	detail := &ProjectDetail{
		ProjectID:                rec.Project.ProjectID,
		ConnectorID:              rec.Project.ConnectorID,
		ProjectName:              rec.Project.ProjectName,
		ProjectSummary:           rec.Project.Summary,
		Tags:                     tags,
		ProjectMaxClassification: rec.Project.ProjectMaxClassification,
		Owner:                    model.UserRef{UserID: rec.Project.OwnerID, DisplayName: rec.OwnerDisplayName},
		Discoverability:          rec.Project.Discoverability,
		UpdatedAt:                rec.Project.UpdatedAt,
		ConnectorOnline:          connectorOnline,
		Files:                    files,
	}
	// 连接器名称/所有者按当前记录补充；连接器未命名时省略 connector_name。
	if rec.ConnectorName != nil && *rec.ConnectorName != "" {
		detail.ConnectorName = rec.ConnectorName
	}
	if rec.ConnectorOwnerID != uuid.Nil {
		detail.ConnectorOwner = &model.UserRef{UserID: rec.ConnectorOwnerID, DisplayName: rec.ConnectorOwnerName}
	}
	return detail
}

// buildFileDetail 将文件模型转为 FileDetail（access_status 由 policy 计算）。
func buildFileDetail(actor *model.User, project *model.Project, file *model.File, grants *policy.UserGrants) FileDetail {
	return FileDetail{
		FileID:          file.FileID,
		Path:            file.Path,
		Summary:         file.Summary,
		ContentHash:     file.ContentHash,
		Classification:  file.Classification,
		Discoverability: file.Discoverability,
		AccessStatus:    policy.FileAccessStatus(actor, project, file, grants),
		UpdatedAt:       file.UpdatedAt,
	}
}

// embedSummary 通过 embedclient 嵌入单条摘要（批量 ≤64；失败统一为 ErrEmbeddingUnavailable）。
func embedSummary(ctx context.Context, embedder app.Embedder, text string) (app.EmbedResult, error) {
	return embedclient.EmbedBatched(ctx, embedder, []string{text})
}
