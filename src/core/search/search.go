// Package search 实现中心检索：可见性过滤、精确条件 AND 过滤、无 q 的更新时间排序、
// keyword/semantic/hybrid 匹配（项目检索文本[名称+标签+摘要] + 当前可见文件摘要）、相关度排序、分页、
// matched_files/snippet/matched_by、access_summary 与 search.execute 审计。
//
// 语义依据 docs/design/semantic-recall.md；可见性、访问状态与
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

// Options 是检索服务的系统默认参数（查询参数可逐次覆盖）。
type Options struct {
	SemanticMinScore float64 // 摘要向量通道准入下限
	MetadataMinScore float64 // 元数据向量通道准入下限
	RRFK             int     // RRF 平滑常数
	CandidateK       int     // 每通道候选深度与融合池上限
	LexicalWeight    float64 // 词法组默认缩放
	MetadataWeight   float64 // 元数据向量组默认缩放
	SemanticWeight   float64 // 摘要向量组默认缩放
}

// Params 是已由 HTTP 层完成语法校验的检索参数。新增可选检索参数：
// 缺省（nil）时使用 Service 的系统默认值；仅影响本次请求。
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

	// 查询时参数（nil = 系统默认）。
	TopK             *int
	CandidateK       *int
	RRFK             *int
	SemanticMinScore *float64
	MetadataMinScore *float64
	LexicalWeight    *float64
	MetadataWeight   *float64
	SemanticWeight   *float64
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
	ProjectID                uuid.UUID      `json:"project_id"`
	ConnectorID              uuid.UUID      `json:"connector_id"`
	ConnectorOnline          bool           `json:"connector_online"`
	ConnectorName            *string        `json:"connector_name,omitempty"`
	ConnectorOwner           *model.UserRef `json:"connector_owner,omitempty"`
	ProjectName              string         `json:"project_name"`
	ProjectSummary           string         `json:"project_summary"`
	Tags                     []string       `json:"tags"`
	ProjectMaxClassification string         `json:"project_max_classification"`
	Owner                    model.UserRef  `json:"owner"`
	UpdatedAt                time.Time      `json:"updated_at"`
	MatchedFiles             []MatchedFile  `json:"matched_files"`
	AccessSummary            string         `json:"access_summary"`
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
	pool         *pgxpool.Pool
	clock        app.Clock
	audit        *audit.Writer
	embedder     app.Embedder
	opts         Options
	offlineAfter time.Duration
	logger       *slog.Logger
}

// NewService 构造检索服务；opts 为检索服务系统默认参数（Config 中读取）。
func NewService(pool *pgxpool.Pool, clock app.Clock, auditWriter *audit.Writer, embedder app.Embedder, opts Options, offlineAfter time.Duration, logger *slog.Logger) *Service {
	if clock == nil {
		clock = app.NewClock(0)
	}
	if offlineAfter <= 0 {
		offlineAfter = app.DefaultConnectorOfflineAfter
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(discard{}, &slog.HandlerOptions{Level: slog.LevelError}))
	}
	if opts.RRFK <= 0 {
		opts.RRFK = app.DefaultRRFK
	}
	if opts.CandidateK <= 0 {
		opts.CandidateK = app.DefaultCandidateK
	}
	return &Service{
		pool: pool, clock: clock, audit: auditWriter, embedder: embedder,
		opts: opts, offlineAfter: offlineAfter, logger: logger,
	}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

type searchProject struct {
	Project            model.Project
	OwnerDisplayName   string
	ConnectorOnline    bool
	ConnectorName      *string
	ConnectorOwnerID   uuid.UUID
	ConnectorOwnerName string
}

type scoredFile struct {
	file      model.File
	score     float64
	matchedBy string
	exactTier int
}

type resultEntry struct {
	card      ProjectCard
	relevance float64
	exactTier int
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

// Search 执行检索并返回分页结果。q 未提供或 trim 后为空时忽略 search_mode 与检索参数，
// 按 updated_at 倒序、project_id 升序；有 q 时按 多路加权 RRF 相关度降序、精确层次、
// updated_at 倒序、project_id 升序。分页与候选上限见 Params / Options。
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
	if params.TopK != nil {
		if *params.TopK < 1 || *params.TopK > MaxPageSize {
			return nil, apperr.Validation(apperr.FieldError{Field: "top_k", Message: "must be between 1 and 200"})
		}
		if params.Page > 1 {
			return nil, apperr.Validation(apperr.FieldError{Field: "top_k", Message: "cannot be combined with page > 1"})
		}
		page = 1
		pageSize = *params.TopK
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

	// ：解析/校验本次检索参数（缺省取系统默认）。
	settings, fieldErrs := s.resolveRetrieval(mode, q, hasQuery, params)
	if len(fieldErrs) > 0 {
		return nil, apperr.Validation(fieldErrs...)
	}

	now := s.clock.Now()
	grants, err := policy.LoadUserGrants(ctx, s.pool, actor.UserID, now)
	if err != nil {
		s.logger.Error("search load grants failed", "error", err.Error())
		s.auditSearch(ctx, actor, model.DecisionDeny, apperr.CodeInternalError)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}

	// 有 q 且模式需要语义时，先取查询向量并加载四类向量；失败直接 503（不静默降级、不关键字兜底）。
	var embeds retrievalEmbeds
	if settings.useSemantic {
		res, err := embedclient.EmbedBatched(ctx, s.embedder, []string{q})
		if err != nil {
			s.logger.Warn("search embedding failed", "error", err.Error())
			s.auditSearch(ctx, actor, model.DecisionDeny, apperr.CodeServiceUnavailable)
			return nil, fmt.Errorf("%w: search embedding failed", app.ErrEmbeddingUnavailable)
		}
		queryVec := make([]float64, len(res.Vectors[0]))
		for i, v := range res.Vectors[0] {
			queryVec[i] = float64(v)
		}
		embeds.queryVec = queryVec
		load := func(table, idCol string) (map[uuid.UUID][]float64, error) {
			return s.loadEmbeddings(ctx, `SELECT `+idCol+`, embedding::text FROM `+table+` WHERE model_id = $1 AND model_version = $2`, res.ModelID, res.ModelVersion, res.Dimension)
		}
		if embeds.projectSummary, err = load("project_embeddings", "project_id"); err != nil {
			s.logger.Error("search load project embeddings failed", "error", err.Error())
			s.auditSearch(ctx, actor, model.DecisionDeny, apperr.CodeInternalError)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		if embeds.projectMetadata, err = load("project_meta_embeddings", "project_id"); err != nil {
			s.logger.Error("search load project metadata embeddings failed", "error", err.Error())
			s.auditSearch(ctx, actor, model.DecisionDeny, apperr.CodeInternalError)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		if embeds.fileSummary, err = load("file_embeddings", "file_id"); err != nil {
			s.logger.Error("search load file embeddings failed", "error", err.Error())
			s.auditSearch(ctx, actor, model.DecisionDeny, apperr.CodeInternalError)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		if embeds.fileMetadata, err = load("file_meta_embeddings", "file_id"); err != nil {
			s.logger.Error("search load file metadata embeddings failed", "error", err.Error())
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

	requiredTags := map[string]int{}
	for _, tag := range params.Tags {
		requiredTags[tag]++
	}

	// 可见性 + 精确条件（AND）过滤；有 q 时 access_status 在匹配后按 matched_files 判定。
	visibleProjects := make([]searchProject, 0, len(projects))
	visibleFiles := make(map[uuid.UUID][]model.File, len(projects))
	for i := range projects {
		sp := projects[i]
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
		visibleProjects = append(visibleProjects, sp)
		visibleFiles[project.ProjectID] = visible
	}

	// ---------------- 无 q：按更新时间排序的目录浏览 ----------------
	if !hasQuery {
		results := make([]resultEntry, 0, len(visibleProjects))
		for i := range visibleProjects {
			sp := &visibleProjects[i]
			project := &sp.Project
			visible := visibleFiles[project.ProjectID]
			if params.AccessStatus != "" && !anyFileAccessStatus(actor, project, visible, grants, params.AccessStatus) {
				continue
			}
			summary := policy.AccessSummary(actor, project, visible, grants)
			card := buildCard(sp, nil, summary, actor, grants)
			results = append(results, resultEntry{card: card, updatedAt: project.UpdatedAt, projectID: project.ProjectID})
		}
		sort.SliceStable(results, func(i, j int) bool {
			if !results[i].updatedAt.Equal(results[j].updatedAt) {
				return results[i].updatedAt.After(results[j].updatedAt)
			}
			return results[i].projectID.String() < results[j].projectID.String()
		})
		return s.finishPage(ctx, actor, mode, false, results, page, pageSize), nil
	}

	// ---------------- 有 q：8 通道加权 RRF ----------------
	states := buildChannelStates(visibleProjects, visibleFiles, settings, embeds)
	results := make([]resultEntry, 0, len(visibleProjects))
	for i := range visibleProjects {
		sp := &visibleProjects[i]
		project := &sp.Project
		pid := project.ProjectID

		// 文件级通道：路径词法、摘要关键词、文件元数据向量、文件摘要向量。
		scored := make([]scoredFile, 0)
		for j := range visibleFiles[pid] {
			f := visibleFiles[pid][j]
			fScore := 0.0
			kwHit, semHit := false, false
			exactTier := 0
			addFile := func(ch channelID, lexical bool) {
				st := states[ch]
				if st == nil {
					return
				}
				r := st.fileRank[f.FileID]
				if r == 0 {
					return
				}
				fScore += settings.weight(channelSpecByID(ch)) / float64(settings.rrfK+r)
				if lexical {
					kwHit = true
					if st.fileTier[f.FileID] > exactTier {
						exactTier = st.fileTier[f.FileID]
					}
				} else {
					semHit = true
				}
			}
			addFile(chPathLexical, true)
			addFile(chSummaryKeyword, true)
			addFile(chFileMetaVector, false)
			addFile(chFileSummaryVector, false)
			if fScore > 0 {
				matchedBy := MatchedBySemantic
				switch {
				case kwHit && semHit:
					matchedBy = MatchedByBoth
				case kwHit:
					matchedBy = MatchedByKeyword
				}
				scored = append(scored, scoredFile{file: f, score: fScore, matchedBy: matchedBy, exactTier: exactTier})
			}
		}
		sort.SliceStable(scored, func(a, b int) bool {
			if scored[a].score != scored[b].score {
				return scored[a].score > scored[b].score
			}
			if scored[a].exactTier != scored[b].exactTier {
				return scored[a].exactTier > scored[b].exactTier
			}
			if !scored[a].file.UpdatedAt.Equal(scored[b].file.UpdatedAt) {
				return scored[a].file.UpdatedAt.After(scored[b].file.UpdatedAt)
			}
			return scored[a].file.Path < scored[b].file.Path
		})

		// 项目级融合：每通道取“项目自身或任一文件”的最佳名次。
		projectScore := 0.0
		projectTier := 0
		for _, spec := range channelSpecs {
			st := states[spec.id]
			if st == nil {
				continue
			}
			rank := 0
			if r := st.projectRank[pid]; r > 0 {
				rank = r
				if st.projectTier[pid] > projectTier {
					projectTier = st.projectTier[pid]
				}
			}
			if r := st.projectBestFileRank[pid]; r > 0 && (rank == 0 || r < rank) {
				rank = r
			}
			if st.projectBestFileTier[pid] > projectTier {
				projectTier = st.projectBestFileTier[pid]
			}
			if rank > 0 {
				projectScore += settings.weight(spec) / float64(settings.rrfK+rank)
			}
		}
		if projectScore <= 0 && len(scored) == 0 {
			continue
		}

		// access_status 过滤：有 q 时按 matched_files 考虑（保持既有语义）。
		matchedModels := make([]model.File, 0, len(scored))
		for k := range scored {
			matchedModels = append(matchedModels, scored[k].file)
		}
		if params.AccessStatus != "" && !anyFileAccessStatus(actor, project, matchedModels, grants, params.AccessStatus) {
			continue
		}

		summaryFiles := visibleFiles[pid]
		if len(matchedModels) > 0 {
			summaryFiles = matchedModels
		}
		summary := policy.AccessSummary(actor, project, summaryFiles, grants)
		card := buildCard(sp, scored, summary, actor, grants)
		results = append(results, resultEntry{card: card, relevance: projectScore, exactTier: projectTier, updatedAt: project.UpdatedAt, projectID: pid})
	}

	sort.SliceStable(results, func(i, j int) bool {
		if results[i].relevance != results[j].relevance {
			return results[i].relevance > results[j].relevance
		}
		if results[i].exactTier != results[j].exactTier {
			return results[i].exactTier > results[j].exactTier
		}
		if !results[i].updatedAt.Equal(results[j].updatedAt) {
			return results[i].updatedAt.After(results[j].updatedAt)
		}
		return results[i].projectID.String() < results[j].projectID.String()
	})
	// 融合池上限（候选深度）：candidateK 同时限制每通道候选与最终融合候选数。
	if len(results) > settings.candidateK {
		results = results[:settings.candidateK]
	}
	return s.finishPage(ctx, actor, mode, true, results, page, pageSize), nil
}

// channelSpecByID 返回通道定义（权重/分组）。
func channelSpecByID(id channelID) channelSpec {
	for _, spec := range channelSpecs {
		if spec.id == id {
			return spec
		}
	}
	return channelSpec{id: id}
}

// resolveRetrieval 合并系统默认与查询时参数并校验范围。
func (s *Service) resolveRetrieval(mode, q string, hasQuery bool, params Params) (retrievalSettings, []apperr.FieldError) {
	r := retrievalSettings{
		mode: mode, query: newQueryInfo(q),
		useKeyword:  hasQuery && (mode == ModeKeyword || mode == ModeHybrid),
		useSemantic: hasQuery && (mode == ModeSemantic || mode == ModeHybrid),
		rrfK:        s.opts.RRFK, candidateK: s.opts.CandidateK,
		semanticFloor: s.opts.SemanticMinScore, metadataFloor: s.opts.MetadataMinScore,
		lexicalScale: s.opts.LexicalWeight, metadataScale: s.opts.MetadataWeight, semanticScale: s.opts.SemanticWeight,
	}
	if r.rrfK <= 0 {
		r.rrfK = app.DefaultRRFK
	}
	if r.candidateK <= 0 {
		r.candidateK = app.DefaultCandidateK
	}
	fields := []apperr.FieldError{}
	if params.RRFK != nil {
		r.rrfK = *params.RRFK
	}
	if r.rrfK < 1 || r.rrfK > 1000 {
		fields = append(fields, apperr.FieldError{Field: "rrf_k", Message: "must be between 1 and 1000"})
	}
	if params.CandidateK != nil {
		r.candidateK = *params.CandidateK
	}
	if r.candidateK < 1 || r.candidateK > 500 {
		fields = append(fields, apperr.FieldError{Field: "candidate_k", Message: "must be between 1 and 500"})
	}
	if params.SemanticMinScore != nil {
		r.semanticFloor = *params.SemanticMinScore
	}
	if r.semanticFloor < 0 || r.semanticFloor > 1 {
		fields = append(fields, apperr.FieldError{Field: "semantic_min_score", Message: "must be between 0 and 1"})
	}
	if params.MetadataMinScore != nil {
		r.metadataFloor = *params.MetadataMinScore
	}
	if r.metadataFloor < 0 || r.metadataFloor > 1 {
		fields = append(fields, apperr.FieldError{Field: "metadata_min_score", Message: "must be between 0 and 1"})
	}
	if params.LexicalWeight != nil {
		r.lexicalScale = *params.LexicalWeight
	}
	if r.lexicalScale < 0 || r.lexicalScale > 5 {
		fields = append(fields, apperr.FieldError{Field: "lexical_weight", Message: "must be between 0 and 5"})
	}
	if params.MetadataWeight != nil {
		r.metadataScale = *params.MetadataWeight
	}
	if r.metadataScale < 0 || r.metadataScale > 5 {
		fields = append(fields, apperr.FieldError{Field: "metadata_weight", Message: "must be between 0 and 5"})
	}
	if params.SemanticWeight != nil {
		r.semanticScale = *params.SemanticWeight
	}
	if r.semanticScale < 0 || r.semanticScale > 5 {
		fields = append(fields, apperr.FieldError{Field: "semantic_weight", Message: "must be between 0 and 5"})
	}
	return r, fields
}

// finishPage 负责审计、分页切片与响应组装。
func (s *Service) finishPage(ctx context.Context, actor *model.User, mode string, hasQuery bool, results []resultEntry, page, pageSize int) *Page {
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
	return &Page{SchemaVersion: "1", Items: items, Page: page, PageSize: pageSize, Total: total}
}

// ---------------- 数据加载 ----------------

const searchProjectSelect = `
SELECT p.project_id, p.connector_id, p.project_name, p.owner_id, u.display_name, p.summary, p.tags,
       p.project_max_classification, p.discoverability, p.created_at, p.updated_at,
       c.credential_hash, c.last_seen_at, c.name, c.owner_id, cu.display_name
FROM projects p
JOIN users u ON u.user_id = p.owner_id
JOIN connectors c ON c.connector_id = p.connector_id
JOIN users cu ON cu.user_id = c.owner_id`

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
			&credHash, &lastSeen, &sp.ConnectorName, &sp.ConnectorOwnerID, &sp.ConnectorOwnerName); err != nil {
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
	card := ProjectCard{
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
	// 连接器名称/所有者按当前记录补充；连接器未命名时省略 connector_name。
	if sp.ConnectorName != nil && *sp.ConnectorName != "" {
		card.ConnectorName = sp.ConnectorName
	}
	if sp.ConnectorOwnerID != uuid.Nil {
		card.ConnectorOwner = &model.UserRef{UserID: sp.ConnectorOwnerID, DisplayName: sp.ConnectorOwnerName}
	}
	return card
}
