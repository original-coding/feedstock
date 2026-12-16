package search

import (
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/model"
)

// T22 语义召回重构：8 个信号通道的加权 RRF 多路召回。
//
// 权重关系（公开集/演示集校准；查询参数按组缩放）：
//   - 描述符身份元数据（名称 2.5 / 标签 2.0 / 路径 1.5 / 项目元数据向量 1.5 / 文件元数据向量 1.2）
//     全部高于摘要语义（项目 1.0 / 文件 0.8）；
//   - 通用摘要关键词（0.5）按公开集校准低于摘要语义（避免弱词法压过语义）；
//   - 排序：RRF 分降序 → 精确层次 → updated_at 降序 → project_id/path 升序。
//
// semantic：名称/标签/路径词法 + 元数据向量 + 摘要向量（不含摘要关键词）。
// keyword：名称/标签/路径词法 + 摘要关键词（不调用 embedding）。
// hybrid：全部通道（默认）。

type weightGroup int

const (
	groupLexical weightGroup = iota
	groupMetadata
	groupSemantic
)

type channelID int

const (
	chNameLexical channelID = iota
	chTagLexical
	chPathLexical
	chSummaryKeyword
	chProjectMetaVector
	chFileMetaVector
	chProjectSummaryVector
	chFileSummaryVector
)

type channelSpec struct {
	id     channelID
	base   float64
	group  weightGroup
	entity string // "project" | "file" | "both"
}

var channelSpecs = []channelSpec{
	{chNameLexical, 2.5, groupLexical, "project"},
	{chTagLexical, 2.0, groupLexical, "project"},
	{chPathLexical, 1.5, groupLexical, "file"},
	{chSummaryKeyword, 0.5, groupLexical, "both"},
	{chProjectMetaVector, 1.5, groupMetadata, "project"},
	{chFileMetaVector, 1.2, groupMetadata, "file"},
	{chProjectSummaryVector, 1.0, groupSemantic, "project"},
	{chFileSummaryVector, 0.8, groupSemantic, "file"},
}

type retrievalSettings struct {
	mode          string
	query         string
	queryLower    string
	tokens        []string
	useKeyword    bool
	useSemantic   bool
	rrfK          int
	candidateK    int
	semanticFloor float64
	metadataFloor float64
	lexicalScale  float64
	metadataScale float64
	semanticScale float64
}

func (s retrievalSettings) weight(spec channelSpec) float64 {
	switch spec.group {
	case groupLexical:
		return spec.base * s.lexicalScale
	case groupMetadata:
		return spec.base * s.metadataScale
	default:
		return spec.base * s.semanticScale
	}
}

func (s retrievalSettings) channelEnabled(spec channelSpec) bool {
	switch spec.id {
	case chSummaryKeyword:
		return s.useKeyword
	case chProjectMetaVector, chFileMetaVector, chProjectSummaryVector, chFileSummaryVector:
		return s.useSemantic
	default:
		return true
	}
}

type channelState struct {
	projectRank         map[uuid.UUID]int
	fileRank            map[uuid.UUID]int
	projectBestFileRank map[uuid.UUID]int
	projectTier         map[uuid.UUID]int
	fileTier            map[uuid.UUID]int
	projectBestFileTier map[uuid.UUID]int
}

func newChannelState() *channelState {
	return &channelState{
		projectRank: map[uuid.UUID]int{}, fileRank: map[uuid.UUID]int{},
		projectBestFileRank: map[uuid.UUID]int{}, projectTier: map[uuid.UUID]int{},
		fileTier: map[uuid.UUID]int{}, projectBestFileTier: map[uuid.UUID]int{},
	}
}

type channelCandidate struct {
	projectID uuid.UUID
	fileID    uuid.UUID
	score     float64
	tier      int
	updatedAt time.Time
	name      string
	path      string
}

// retrievalEmbeds 是四类向量（当前查询模型）。
type retrievalEmbeds struct {
	queryVec        []float64
	projectSummary  map[uuid.UUID][]float64
	projectMetadata map[uuid.UUID][]float64
	fileSummary     map[uuid.UUID][]float64
	fileMetadata    map[uuid.UUID][]float64
}

// buildChannelStates 对可见且已通过精确过滤的项目/文件计算 8 个通道名次。
// topK 为每通道候选深度；向量通道只接受 cosine >= 对应下限的候选；词法命中无下限。
func buildChannelStates(projects []searchProject, visibleFiles map[uuid.UUID][]model.File, settings retrievalSettings, embeds retrievalEmbeds) map[channelID]*channelState {
	states := map[channelID]*channelState{}
	for _, spec := range channelSpecs {
		if settings.channelEnabled(spec) {
			states[spec.id] = newChannelState()
		}
	}
	topK := settings.candidateK
	if topK < 1 {
		topK = 1
	}
	q := settings.queryLower

	rankProjects := func(ch channelID, cands []channelCandidate, lexical bool) {
		st := states[ch]
		if st == nil || len(cands) == 0 {
			return
		}
		sort.SliceStable(cands, func(i, j int) bool {
			a, b := cands[i], cands[j]
			if lexical && a.tier != b.tier {
				return a.tier > b.tier
			}
			if !lexical && a.score != b.score {
				return a.score > b.score
			}
			if !a.updatedAt.Equal(b.updatedAt) {
				return a.updatedAt.After(b.updatedAt)
			}
			if a.projectID != b.projectID {
				return a.projectID.String() < b.projectID.String()
			}
			return a.name < b.name
		})
		limit := topK
		if len(cands) < limit {
			limit = len(cands)
		}
		for i := 0; i < limit; i++ {
			c := cands[i]
			st.projectRank[c.projectID] = i + 1
			if lexical && c.tier > 0 {
				st.projectTier[c.projectID] = c.tier
			}
		}
	}

	rankFiles := func(ch channelID, cands []channelCandidate, lexical bool) {
		st := states[ch]
		if st == nil || len(cands) == 0 {
			return
		}
		sort.SliceStable(cands, func(i, j int) bool {
			a, b := cands[i], cands[j]
			if lexical && a.tier != b.tier {
				return a.tier > b.tier
			}
			if !lexical && a.score != b.score {
				return a.score > b.score
			}
			if !a.updatedAt.Equal(b.updatedAt) {
				return a.updatedAt.After(b.updatedAt)
			}
			if a.projectID != b.projectID {
				return a.projectID.String() < b.projectID.String()
			}
			return a.path < b.path
		})
		limit := topK
		if len(cands) < limit {
			limit = len(cands)
		}
		for i := 0; i < limit; i++ {
			c := cands[i]
			st.fileRank[c.fileID] = i + 1
			if lexical && c.tier > 0 {
				st.fileTier[c.fileID] = c.tier
			}
			best, ok := st.projectBestFileRank[c.projectID]
			if !ok || i+1 < best {
				st.projectBestFileRank[c.projectID] = i + 1
			}
			if lexical && c.tier > st.projectBestFileTier[c.projectID] {
				st.projectBestFileTier[c.projectID] = c.tier
			}
		}
	}

	// ---- 词法：项目名称 / 标签 ----
	if st := states[chNameLexical]; st != nil {
		cands := make([]channelCandidate, 0, len(projects))
		for i := range projects {
			p := &projects[i].Project
			if tier := nameMatchTier(q, p.ProjectName); tier > 0 {
				cands = append(cands, channelCandidate{projectID: p.ProjectID, tier: tier, updatedAt: p.UpdatedAt, name: p.ProjectName})
			}
		}
		rankProjects(chNameLexical, cands, true)
	}
	if st := states[chTagLexical]; st != nil {
		cands := make([]channelCandidate, 0, len(projects))
		for i := range projects {
			p := &projects[i].Project
			if tier := tagMatchTier(q, p.Tags); tier > 0 {
				cands = append(cands, channelCandidate{projectID: p.ProjectID, tier: tier, updatedAt: p.UpdatedAt, name: p.ProjectName})
			}
		}
		rankProjects(chTagLexical, cands, true)
	}
	// ---- 词法：文件路径 ----
	if st := states[chPathLexical]; st != nil {
		cands := make([]channelCandidate, 0)
		for pid, files := range visibleFiles {
			for i := range files {
				f := &files[i]
				if tier := pathMatchTier(q, f.Path); tier > 0 {
					cands = append(cands, channelCandidate{projectID: pid, fileID: f.FileID, tier: tier, updatedAt: f.UpdatedAt, path: f.Path})
				}
			}
		}
		rankFiles(chPathLexical, cands, true)
	}
	// ---- 词法：摘要关键词（keyword/hybrid）----
	if st := states[chSummaryKeyword]; st != nil {
		projCands := make([]channelCandidate, 0)
		for i := range projects {
			p := &projects[i].Project
			if keywordMatch(settings.tokens, model.ProjectSearchText(p.ProjectName, p.Summary, p.Tags)) {
				projCands = append(projCands, channelCandidate{projectID: p.ProjectID, tier: 1, updatedAt: p.UpdatedAt, name: p.ProjectName})
			}
		}
		rankProjects(chSummaryKeyword, projCands, true)
		fileCands := make([]channelCandidate, 0)
		for pid, files := range visibleFiles {
			for i := range files {
				f := &files[i]
				if keywordMatch(settings.tokens, f.Summary) {
					fileCands = append(fileCands, channelCandidate{projectID: pid, fileID: f.FileID, tier: 1, updatedAt: f.UpdatedAt, path: f.Path})
				}
			}
		}
		rankFiles(chSummaryKeyword, fileCands, true)
	}

	// ---- 向量通道：元数据向量 / 摘要向量 ----
	if settings.useSemantic {
		vecProject := func(ch channelID, embedsMap map[uuid.UUID][]float64, floor float64) {
			if states[ch] == nil {
				return
			}
			cands := make([]channelCandidate, 0, len(projects))
			for i := range projects {
				p := &projects[i].Project
				if sim, ok := similarity(embedsMap[p.ProjectID], embeds.queryVec); ok && sim >= floor {
					cands = append(cands, channelCandidate{projectID: p.ProjectID, score: sim, updatedAt: p.UpdatedAt, name: p.ProjectName})
				}
			}
			rankProjects(ch, cands, false)
		}
		vecFile := func(ch channelID, embedsMap map[uuid.UUID][]float64, floor float64) {
			if states[ch] == nil {
				return
			}
			cands := make([]channelCandidate, 0)
			for pid, files := range visibleFiles {
				for i := range files {
					f := &files[i]
					if sim, ok := similarity(embedsMap[f.FileID], embeds.queryVec); ok && sim >= floor {
						cands = append(cands, channelCandidate{projectID: pid, fileID: f.FileID, score: sim, updatedAt: f.UpdatedAt, path: f.Path})
					}
				}
			}
			rankFiles(ch, cands, false)
		}
		vecProject(chProjectMetaVector, embeds.projectMetadata, settings.metadataFloor)
		vecFile(chFileMetaVector, embeds.fileMetadata, settings.metadataFloor)
		vecProject(chProjectSummaryVector, embeds.projectSummary, settings.semanticFloor)
		vecFile(chFileSummaryVector, embeds.fileSummary, settings.semanticFloor)
	}
	return states
}

// ---------------- 词法匹配 ----------------

func normalizeQuery(q string) string {
	return strings.ToLower(strings.TrimSpace(q))
}

// nameMatchTier：精确名称（2）> 查询是名称子串（1）；空查询/仅名称是长查询子串不命中。
// 注意：不做“名称包含于长查询”的双向匹配，避免自然语言长查询因包含短名称/标签而误召回
// （自然语言查询由元数据向量、摘要关键词与摘要向量通道负责）。
func nameMatchTier(qLower, name string) int {
	n := strings.ToLower(strings.TrimSpace(name))
	if qLower == "" || n == "" {
		return 0
	}
	if qLower == n {
		return 2
	}
	if strings.Contains(n, qLower) {
		return 1
	}
	return 0
}

// tagMatchTier：标签全等（2）> 查询是标签子串（1）；对短关键词查询（≤8 rune，无空白）
// 额外允许“查询包含标签”（1），以覆盖“招聘数据”“收入周报”这类标签+限定词查询。
// 长自然语言查询不做反向包含，避免长查询因包含短标签而误召回（交给向量/摘要关键词通道）。
func tagMatchTier(qLower string, tags []string) int {
	if qLower == "" {
		return 0
	}
	shortKeyword := len([]rune(qLower)) <= 8 && !strings.ContainsAny(qLower, " \t\n\r")
	best := 0
	for _, raw := range tags {
		t := strings.ToLower(strings.TrimSpace(raw))
		if t == "" {
			continue
		}
		if qLower == t {
			return 2
		}
		if strings.Contains(t, qLower) {
			best = 1
			continue
		}
		if shortKeyword && len([]rune(t)) >= 2 && strings.Contains(qLower, t) {
			best = 1
		}
	}
	return best
}

// pathMatchTier：整路径/文件名/去扩展名文件名/目录分段全等（2）> 子串（1）。
func pathMatchTier(qLower, path string) int {
	if qLower == "" || path == "" {
		return 0
	}
	p := strings.ToLower(path)
	base := p
	if idx := strings.LastIndex(p, "/"); idx >= 0 {
		base = p[idx+1:]
	}
	stem := base
	if dot := strings.LastIndex(base, "."); dot > 0 {
		stem = base[:dot]
	}
	if qLower == p || qLower == base || qLower == stem {
		return 2
	}
	for _, seg := range strings.Split(p, "/") {
		if seg != "" && qLower == seg {
			return 2
		}
	}
	if strings.Contains(p, qLower) || strings.Contains(base, qLower) || strings.Contains(stem, qLower) {
		return 1
	}
	for _, seg := range strings.Split(p, "/") {
		if seg != "" && strings.Contains(seg, qLower) {
			return 1
		}
	}
	return 0
}
