// Package search 实现中心检索：可见性过滤、精确条件 AND 过滤、无 q 的更新时间排序、
// keyword/semantic/hybrid 匹配（项目检索文本[名称+标签+摘要] + 当前可见文件摘要）、相关度排序、分页、
// matched_files/snippet/matched_by、access_summary 与 search.execute 审计。
//
// 语义依据 .scratch/mvp-v1/notes/implementation.md 3.2/3.3；可见性、访问状态与
// access_summary 全部复用 src/core/policy；嵌入通过 app.Embedder（批量 ≤64）；
// 失败不静默降级（embedding 不可用 → 503 service.unavailable）。
package search

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/connectors"
	"github.com/original-coding/feedstock/src/core/embedclient"
	"github.com/original-coding/feedstock/src/core/model"
	"github.com/original-coding/feedstock/src/core/policy"
)

// 检索模式与分页常量。
const (
	ModeHybrid   = "hybrid"
	ModeKeyword  = "keyword"
	ModeSemantic = "semantic"

	DefaultPageSize = 20
	MaxPageSize     = 200

	// snippetRunes 是 matched file 摘要片段的最大 rune 数（超出加 "…"）。
	snippetRunes = 200
)

// 匹配来源（matched_by）。
const (
	MatchedByKeyword  = "keyword"
	MatchedBySemantic = "semantic"
	MatchedByBoth     = "both"
)

// 相关度权重（notes 3.3）：keyword 命中 1.0；both = 1.0 + 余弦 + 0.5。
const (
	keywordScore = 1.0
	bothBonus    = 0.5
)

// Params 是已由 HTTP 层完成语法校验的检索参数。
type Params struct {
	Query          string
	SearchMode     string // hybrid（默认）| keyword | semantic
	ConnectorID    *uuid.UUID
	Tags           []string
	Classification string
	ProjectName    *string
	Path           *string
	UpdatedFrom    *time.Time
	UpdatedTo      *time.Time
	AccessStatus   string
	Page           int
	PageSize       int
}

// MatchedFile 是项目卡片中的命中文件（spec search-result.json $defs.matchedFile）。
type MatchedFile struct {
	FileID          uuid.UUID `json:"file_id"`
	Path            string    `json:"path"`
	Summary         string    `json:"summary"`
	ContentHash     string    `json:"content_hash"`
	Classification  string    `json:"classification"`
	Discoverability string    `json:"discoverability"`
	Snippet         string    `json:"snippet,omitempty"`
	AccessStatus    string    `json:"access_status"`
	UpdatedAt       time.Time `json:"updated_at"`
	MatchedBy       string    `json:"matched_by,omitempty"`
}

// ProjectCard 是检索结果中的项目卡片（spec search-result.json $defs.projectCard）。
type ProjectCard struct {
	ProjectID                uuid.UUID     `json:"project_id"`
	ConnectorID              uuid.UUID     `json:"connector_id"`
	ConnectorOnline          bool          `json:"connector_online"`
	ProjectName              string        `json:"project_name"`
	ProjectSummary           string        `json:"project_summary"`
	Tags                     []string      `json:"tags"`
	ProjectMaxClassification string        `json:"project_max_classification"`
	Owner                    model.UserRef `json:"owner"`
	UpdatedAt                time.Time     `json:"updated_at"`
	MatchedFiles             []MatchedFile `json:"matched_files"`
	AccessSummary            string        `json:"access_summary"`
}

// Page 是 POST /search 的响应（spec SearchPage）。
type Page struct {
	SchemaVersion string        `json:"schema_version"`
	Items         []ProjectCard `json:"items"`
	Page          int           `json:"page"`
	PageSize      int           `json:"page_size"`
	Total         int           `json:"total"`
}

// Service 执行检索。
type Service struct {
	pool             *pgxpool.Pool
	clock            app.Clock
	audit            *audit.Writer
	embedder         app.Embedder
	semanticMinScore float64
	offlineAfter     time.Duration
	logger           *slog.Logger
}

// NewService 构造检索服务。semanticMinScore 为余弦相似度命中阈值（Config.SemanticMinScore）。
func NewService(pool *pgxpool.Pool, clock app.Clock, auditWriter *audit.Writer, embedder app.Embedder, semanticMinScore float64, offlineAfter time.Duration, logger *slog.Logger) *Service {
	if clock == nil {
		clock = app.NewClock(0)
	}
	if offlineAfter <= 0 {
		offlineAfter = app.DefaultConnectorOfflineAfter
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(discard{}, &slog.HandlerOptions{Level: slog.LevelError}))
	}
	return &Service{
		pool: pool, clock: clock, audit: auditWriter, embedder: embedder,
		semanticMinScore: semanticMinScore, offlineAfter: offlineAfter, logger: logger,
	}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

type searchProject struct {
	Project          model.Project
	OwnerDisplayName string
	ConnectorOnline  bool
}

type scoredFile struct {
	file      model.File
	score     float64
	matchedBy string
}

type resultEntry struct {
	card      ProjectCard
	relevance float64
	updatedAt time.Time
	projectID uuid.UUID
}

func actorUser(actor *model.User) audit.Actor {
	if actor == nil {
		return audit.Actor{Type: model.ActorTypeSystem, ID: "auth"}
	}
	return audit.Actor{Type: model.ActorTypeUser, ID: actor.UserID.String()}
}

func (s *Service) auditSearch(ctx context.Context, actor *model.User, decision, reason string) {
	if s.audit == nil {
		return
	}
	s.audit.WriteBestEffort(ctx, audit.Event{
		Actor:    actorUser(actor),
		Action:   audit.ActionSearchExecute,
		Resource: audit.Resource{Type: "catalog"},
		Decision: decision,
		Reason:   reason,
	})
}

// Search 执行检索并返回分页结果。q 未提供或 trim 后为空时忽略 search_mode，按
// updated_at 倒序、project_id 升序；有 q 时按相关度降序、updated_at 倒序、project_id 升序。
func (s *Service) Search(ctx context.Context, actor *model.User, params Params) (*Page, error) {
	if actor == nil {
		return nil, apperr.FromCode(apperr.CodeAuthLoginRequired)
	}
	page := params.Page
	if page < 1 {
		page = 1
	}
	pageSize := params.PageSize
	if pageSize <= 0 {
		pageSize = DefaultPageSize
	}
	if pageSize > MaxPageSize {
		pageSize = MaxPageSize
	}

	mode := params.SearchMode
	if mode == "" {
		mode = ModeHybrid
	}
	switch mode {
	case ModeHybrid, ModeKeyword, ModeSemantic:
	default:
		return nil, apperr.Validation(apperr.FieldError{Field: "search_mode", Message: "must be one of hybrid, keyword, semantic"})
	}
	q := strings.TrimSpace(params.Query)
	hasQuery := q != ""

	now := s.clock.Now()
	grants, err := policy.LoadUserGrants(ctx, s.pool, actor.UserID, now)
	if err != nil {
		s.logger.Error("search load grants failed", "error", err.Error())
		s.auditSearch(ctx, actor, model.DecisionDeny, apperr.CodeInternalError)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}

	// 有 q 且模式需要语义时，先取查询向量；失败直接 503（不静默降级、不关键字兜底）。
	var (
		queryVec    []float64
		projectEmb  map[uuid.UUID][]float64
		fileEmb     map[uuid.UUID][]float64
		useSemantic bool
		useKeyword  bool
	)
	if hasQuery {
		useKeyword = mode == ModeKeyword || mode == ModeHybrid
		useSemantic = mode == ModeSemantic || mode == ModeHybrid
	}
	if useSemantic {
		res, err := embedclient.EmbedBatched(ctx, s.embedder, []string{q})
		if err != nil {
			s.logger.Warn("search embedding failed", "error", err.Error())
			s.auditSearch(ctx, actor, model.DecisionDeny, apperr.CodeServiceUnavailable)
			return nil, fmt.Errorf("%w: search embedding failed", app.ErrEmbeddingUnavailable)
		}
		queryVec = make([]float64, len(res.Vectors[0]))
		for i, v := range res.Vectors[0] {
			queryVec[i] = float64(v)
		}
		projectEmb, err = s.loadEmbeddings(ctx, `SELECT project_id, embedding::text FROM project_embeddings WHERE model_id = $1 AND model_version = $2`, res.ModelID, res.ModelVersion, res.Dimension)
		if err != nil {
			s.logger.Error("search load project embeddings failed", "error", err.Error())
			s.auditSearch(ctx, actor, model.DecisionDeny, apperr.CodeInternalError)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		fileEmb, err = s.loadEmbeddings(ctx, `SELECT file_id, embedding::text FROM file_embeddings WHERE model_id = $1 AND model_version = $2`, res.ModelID, res.ModelVersion, res.Dimension)
		if err != nil {
			s.logger.Error("search load file embeddings failed", "error", err.Error())
			s.auditSearch(ctx, actor, model.DecisionDeny, apperr.CodeInternalError)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
	}
	projects, err := s.loadProjects(ctx, now)
	if err != nil {
		s.logger.Error("search load projects failed", "error", err.Error())
		s.auditSearch(ctx, actor, model.DecisionDeny, apperr.CodeInternalError)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	filesByProject, err := s.loadPresentFiles(ctx)
	if err != nil {
		s.logger.Error("search load files failed", "error", err.Error())
		s.auditSearch(ctx, actor, model.DecisionDeny, apperr.CodeInternalError)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}

	tokens := []string{}
	if useKeyword {
		tokens = keywordTokens(q)
	}
	requiredTags := map[string]int{}
	for _, tag := range params.Tags {
		requiredTags[tag]++
	}

	results := make([]resultEntry, 0, len(projects))
	for i := range projects {
		sp := &projects[i]
		project := &sp.Project

		if !policy.CanSeeProject(actor, project, grants) {
			continue
		}
		allFiles := filesByProject[project.ProjectID]
		visible := make([]model.File, 0, len(allFiles))
		for j := range allFiles {
			f := allFiles[j]
			if policy.CanSeeFile(actor, project, &f, grants) {
				visible = append(visible, f)
			}
		}
		ownerAdmin := policy.IsOwner(actor, project) || policy.IsAdmin(actor)
		// 无可见文件的项目对非 owner/admin 不返回。
		if !ownerAdmin && len(visible) == 0 {
			continue
		}

		// ---- 精确条件（AND；可见性过滤之后）----
		if params.ConnectorID != nil && project.ConnectorID != *params.ConnectorID {
			continue
		}
		if !hasAllTags(project.Tags, requiredTags) {
			continue
		}
		if params.ProjectName != nil && project.ProjectName != *params.ProjectName {
			continue
		}
		if params.Classification != "" && !anyFileClassification(visible, params.Classification) {
			continue
		}
		if params.Path != nil && !anyFilePathContains(visible, *params.Path) {
			continue
		}
		if params.UpdatedFrom != nil && project.UpdatedAt.Before(*params.UpdatedFrom) {
			continue
		}
		if params.UpdatedTo != nil && project.UpdatedAt.After(*params.UpdatedTo) {
			continue
		}

		if !hasQuery {
			considered := visible
			if params.AccessStatus != "" && !anyFileAccessStatus(actor, project, considered, grants, params.AccessStatus) {
				continue
			}
			summary := policy.AccessSummary(actor, project, considered, grants)
			card := buildCard(sp, nil, summary, actor, grants)
			results = append(results, resultEntry{card: card, updatedAt: project.UpdatedAt, projectID: project.ProjectID})
			continue
		}

		// ---- 有 q：keyword / semantic / hybrid ----
		projectMatched, projectScore := false, 0.0
		// 项目名称与标签与摘要一起参与关键词匹配（与项目向量的检索文本口径一致）。
		projectText := model.ProjectSearchText(project.ProjectName, project.Summary, project.Tags)
		if useKeyword && keywordMatch(tokens, projectText) {
			projectMatched = true
			projectScore = keywordScore
		}
		if useSemantic {
			if sim, ok := similarity(projectEmb[project.ProjectID], queryVec); ok && sim >= s.semanticMinScore {
				if mode == ModeHybrid && projectMatched {
					projectScore = keywordScore + sim + bothBonus
				} else {
					projectScore = sim
				}
				projectMatched = true
			}
		}

		scored := make([]scoredFile, 0, len(visible))
		for j := range visible {
			f := visible[j]
			kw := false
			if useKeyword {
				kw = keywordMatch(tokens, f.Summary)
			}
			sem := false
			sim := 0.0
			if useSemantic {
				if v, ok := similarity(fileEmb[f.FileID], queryVec); ok && v >= s.semanticMinScore {
					sem = true
					sim = v
				}
			}
			switch {
			case mode == ModeKeyword:
				if kw {
					scored = append(scored, scoredFile{file: f, score: keywordScore, matchedBy: MatchedByKeyword})
				}
			case mode == ModeSemantic:
				if sem {
					scored = append(scored, scoredFile{file: f, score: sim, matchedBy: MatchedBySemantic})
				}
			default: // hybrid
				switch {
				case kw && sem:
					scored = append(scored, scoredFile{file: f, score: keywordScore + sim + bothBonus, matchedBy: MatchedByBoth})
				case kw:
					scored = append(scored, scoredFile{file: f, score: keywordScore, matchedBy: MatchedByKeyword})
				case sem:
					scored = append(scored, scoredFile{file: f, score: sim, matchedBy: MatchedBySemantic})
				}
			}
		}
		if !projectMatched && len(scored) == 0 {
			continue
		}
		sort.SliceStable(scored, func(a, b int) bool {
			if scored[a].score != scored[b].score {
				return scored[a].score > scored[b].score
			}
			return scored[a].file.Path < scored[b].file.Path
		})

		// access_status 过滤：有 q 时按 matched_files 考虑（notes 3.3）。
		matchedModels := make([]model.File, 0, len(scored))
		for k := range scored {
			matchedModels = append(matchedModels, scored[k].file)
		}
		if params.AccessStatus != "" && !anyFileAccessStatus(actor, project, matchedModels, grants, params.AccessStatus) {
			continue
		}

		relevance := projectScore
		if len(scored) > 0 && scored[0].score > relevance {
			relevance = scored[0].score
		}

		// access_summary：考虑中的文件集合 = 有 q 且 matched_files 非空时用 matched_files，
		// 否则用调用者可见的 present 文件（notes 3.2）。
		summaryFiles := visible
		if len(matchedModels) > 0 {
			summaryFiles = matchedModels
		}
		summary := policy.AccessSummary(actor, project, summaryFiles, grants)
		card := buildCard(sp, scored, summary, actor, grants)
		results = append(results, resultEntry{card: card, relevance: relevance, updatedAt: project.UpdatedAt, projectID: project.ProjectID})
	}

	// ---- 排序 ----
	sort.SliceStable(results, func(i, j int) bool {
		if hasQuery && results[i].relevance != results[j].relevance {
			return results[i].relevance > results[j].relevance
		}
		if !results[i].updatedAt.Equal(results[j].updatedAt) {
			return results[i].updatedAt.After(results[j].updatedAt)
		}
		return results[i].projectID.String() < results[j].projectID.String()
	})

	total := len(results)
	// 避免 (page-1)*pageSize 在超大 page 下整数溢出：仅当页起始行确实落在总数内才相乘。
	start := total
	if page-1 <= total/pageSize {
		start = (page - 1) * pageSize
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	items := make([]ProjectCard, 0, end-start)
	for i := start; i < end; i++ {
		items = append(items, results[i].card)
	}

	reason := "ok"
	if hasQuery {
		reason = mode
	}
	s.auditSearch(ctx, actor, model.DecisionAllow, reason)

	return &Page{
		SchemaVersion: "1",
		Items:         items,
		Page:          page,
		PageSize:      pageSize,
		Total:         total,
	}, nil
}

// ---------------- 数据加载 ----------------

const searchProjectSelect = `
SELECT p.project_id, p.connector_id, p.project_name, p.owner_id, u.display_name, p.summary, p.tags,
       p.project_max_classification, p.discoverability, p.created_at, p.updated_at,
       c.credential_hash, c.last_seen_at
FROM projects p
JOIN users u ON u.user_id = p.owner_id
JOIN connectors c ON c.connector_id = p.connector_id`

func (s *Service) loadProjects(ctx context.Context, now time.Time) ([]searchProject, error) {
	rows, err := s.pool.Query(ctx, searchProjectSelect+` ORDER BY p.updated_at DESC, p.project_id ASC`)
	if err != nil {
		return nil, fmt.Errorf("query projects: %w", err)
	}
	defer rows.Close()
	out := []searchProject{}
	for rows.Next() {
		var (
			sp       searchProject
			p        = &sp.Project
			credHash *string
			lastSeen *time.Time
		)
		if err := rows.Scan(&p.ProjectID, &p.ConnectorID, &p.ProjectName, &p.OwnerID, &sp.OwnerDisplayName,
			&p.Summary, &p.Tags, &p.ProjectMaxClassification, &p.Discoverability, &p.CreatedAt, &p.UpdatedAt,
			&credHash, &lastSeen); err != nil {
			return nil, fmt.Errorf("scan project: %w", err)
		}
		p.CreatedAt = p.CreatedAt.UTC()
		p.UpdatedAt = p.UpdatedAt.UTC()
		if p.Tags == nil {
			p.Tags = []string{}
		}
		c := model.Connector{CredentialHash: credHash, LastSeenAt: lastSeen}
		sp.ConnectorOnline = connectors.Online(&c, now, s.offlineAfter)
		out = append(out, sp)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate projects: %w", err)
	}
	return out, nil
}

func (s *Service) loadPresentFiles(ctx context.Context) (map[uuid.UUID][]model.File, error) {
	rows, err := s.pool.Query(ctx, `
SELECT file_id, project_id, path, summary, classification, discoverability, content_hash, updated_at
FROM files WHERE present = true ORDER BY project_id, path`)
	if err != nil {
		return nil, fmt.Errorf("query files: %w", err)
	}
	defer rows.Close()
	out := map[uuid.UUID][]model.File{}
	for rows.Next() {
		var f model.File
		if err := rows.Scan(&f.FileID, &f.ProjectID, &f.Path, &f.Summary, &f.Classification,
			&f.Discoverability, &f.ContentHash, &f.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan file: %w", err)
		}
		f.Present = true
		f.UpdatedAt = f.UpdatedAt.UTC()
		out[f.ProjectID] = append(out[f.ProjectID], f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate files: %w", err)
	}
	return out, nil
}

// loadEmbeddings 读取指定模型的向量并按 dimension 过滤（不同维度/模型不比较）。
func (s *Service) loadEmbeddings(ctx context.Context, query, modelID, modelVersion string, dimension int) (map[uuid.UUID][]float64, error) {
	rows, err := s.pool.Query(ctx, query, modelID, modelVersion)
	if err != nil {
		return nil, fmt.Errorf("query embeddings: %w", err)
	}
	defer rows.Close()
	out := map[uuid.UUID][]float64{}
	for rows.Next() {
		var id uuid.UUID
		var text string
		if err := rows.Scan(&id, &text); err != nil {
			return nil, fmt.Errorf("scan embedding: %w", err)
		}
		vec, err := parseVector(text)
		if err != nil || len(vec) != dimension {
			// 维度不符或无法解析的旧行不参与比较（不混用不同模型/维度向量）。
			s.logger.Warn("search skipped incompatible embedding", "dimension_mismatch", err == nil)
			continue
		}
		out[id] = vec
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate embeddings: %w", err)
	}
	return out, nil
}

func parseVector(text string) ([]float64, error) {
	s := strings.TrimSpace(text)
	if len(s) < 2 || s[0] != '[' || s[len(s)-1] != ']' {
		return nil, errors.New("invalid vector literal")
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" {
		return []float64{}, nil
	}
	parts := strings.Split(inner, ",")
	out := make([]float64, len(parts))
	for i, part := range parts {
		v, err := strconv.ParseFloat(strings.TrimSpace(part), 64)
		if err != nil {
			return nil, err
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, errors.New("non-finite vector value")
		}
		out[i] = v
	}
	return out, nil
}

// similarity 返回余弦相似度；任一向量缺失/维度不符/零向量返回 false。
func similarity(a, b []float64) (float64, bool) {
	if len(a) == 0 || len(a) != len(b) {
		return 0, false
	}
	var dot, na, nb float64
	for i := range a {
		dot += a[i] * b[i]
		na += a[i] * a[i]
		nb += b[i] * b[i]
	}
	if na <= 0 || nb <= 0 {
		return 0, false
	}
	sim := dot / (math.Sqrt(na) * math.Sqrt(nb))
	if math.IsNaN(sim) || math.IsInf(sim, 0) {
		return 0, false
	}
	return sim, true
}

// ---------------- 匹配与过滤辅助 ----------------

// keywordTokens 按空白切分并转小写（全小写 token）。
func keywordTokens(q string) []string {
	fields := strings.Fields(strings.ToLower(q))
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

// keywordMatch 判断每个 token 是否都是文本的小写子串；空 token 集不命中。
func keywordMatch(tokens []string, text string) bool {
	if len(tokens) == 0 {
		return false
	}
	lower := strings.ToLower(text)
	for _, tok := range tokens {
		if !strings.Contains(lower, tok) {
			return false
		}
	}
	return true
}

func hasAllTags(projectTags []string, required map[string]int) bool {
	if len(required) == 0 {
		return true
	}
	have := make(map[string]int, len(projectTags))
	for _, t := range projectTags {
		have[t]++
	}
	for tag, need := range required {
		if have[tag] < need {
			return false
		}
	}
	return true
}

func anyFileClassification(files []model.File, classification string) bool {
	for i := range files {
		if files[i].Classification == classification {
			return true
		}
	}
	return false
}

func anyFilePathContains(files []model.File, sub string) bool {
	for i := range files {
		if strings.Contains(files[i].Path, sub) {
			return true
		}
	}
	return false
}

func anyFileAccessStatus(actor *model.User, project *model.Project, files []model.File, grants *policy.UserGrants, status string) bool {
	for i := range files {
		if policy.FileAccessStatus(actor, project, &files[i], grants) == status {
			return true
		}
	}
	return false
}

func snippet(summary string) string {
	runes := []rune(summary)
	if len(runes) <= snippetRunes {
		return summary
	}
	return string(runes[:snippetRunes]) + "…"
}

func buildCard(sp *searchProject, matched []scoredFile, accessSummary string, actor *model.User, grants *policy.UserGrants) ProjectCard {
	tags := sp.Project.Tags
	if tags == nil {
		tags = []string{}
	}
	matchedFiles := make([]MatchedFile, 0, len(matched))
	for i := range matched {
		sf := matched[i]
		f := sf.file
		matchedFiles = append(matchedFiles, MatchedFile{
			FileID:          f.FileID,
			Path:            f.Path,
			Summary:         f.Summary,
			ContentHash:     f.ContentHash,
			Classification:  f.Classification,
			Discoverability: f.Discoverability,
			Snippet:         snippet(f.Summary),
			AccessStatus:    policy.FileAccessStatus(actor, &sp.Project, &f, grants),
			UpdatedAt:       f.UpdatedAt,
			MatchedBy:       sf.matchedBy,
		})
	}
	return ProjectCard{
		ProjectID:                sp.Project.ProjectID,
		ConnectorID:              sp.Project.ConnectorID,
		ConnectorOnline:          sp.ConnectorOnline,
		ProjectName:              sp.Project.ProjectName,
		ProjectSummary:           sp.Project.Summary,
		Tags:                     tags,
		ProjectMaxClassification: sp.Project.ProjectMaxClassification,
		Owner:                    model.UserRef{UserID: sp.Project.OwnerID, DisplayName: sp.OwnerDisplayName},
		UpdatedAt:                sp.Project.UpdatedAt,
		MatchedFiles:             matchedFiles,
		AccessSummary:            accessSummary,
	}
}
