package search

import (
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/model"
)

// 语义召回重构：8 个信号通道的加权 RRF 多路召回。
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
	query         queryInfo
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
	q := settings.query

	rankProjects := func(ch channelID, cands []channelCandidate, lexical bool) {
		st := states[ch]
		if st == nil || len(cands) == 0 {
			return
		}
		sort.SliceStable(cands, func(i, j int) bool {
			a, b := cands[i], cands[j]
			if a.tier != b.tier {
				return a.tier > b.tier
			}
			if a.score != b.score {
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
			if a.tier != b.tier {
				return a.tier > b.tier
			}
			if a.score != b.score {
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
	// ---- 词法：摘要关键词（keyword/hybrid）：CJK n-gram 覆盖 + BM25 ----
	if st := states[chSummaryKeyword]; st != nil {
		projDocs := make([]summaryDoc, len(projects))
		for i := range projects {
			p := &projects[i].Project
			fields := make([]string, 0, len(p.Tags)+2)
			fields = append(fields, p.ProjectName)
			fields = append(fields, p.Tags...)
			fields = append(fields, p.Summary)
			projDocs[i] = newSummaryDoc(fields...)
		}
		projScorer := newSummaryScorer(settings.query, projDocs)
		projCands := make([]channelCandidate, 0, len(projects))
		for i := range projects {
			if tier, score, ok := projScorer.match(projDocs[i]); ok {
				p := &projects[i].Project
				projCands = append(projCands, channelCandidate{projectID: p.ProjectID, score: score, tier: tier, updatedAt: p.UpdatedAt, name: p.ProjectName})
			}
		}
		rankProjects(chSummaryKeyword, projCands, true)

		fileCands := make([]channelCandidate, 0)
		fileDocs := make([]summaryDoc, 0)
		fileMeta := make([]channelCandidate, 0)
		for _, pid := range sortedProjectIDs(visibleFiles) {
			files := visibleFiles[pid]
			for i := range files {
				f := &files[i]
				fileDocs = append(fileDocs, newSummaryDoc(f.Summary))
				fileMeta = append(fileMeta, channelCandidate{projectID: pid, fileID: f.FileID, updatedAt: f.UpdatedAt, path: f.Path})
			}
		}
		fileScorer := newSummaryScorer(settings.query, fileDocs)
		for i := range fileDocs {
			if tier, score, ok := fileScorer.match(fileDocs[i]); ok {
				c := fileMeta[i]
				c.tier = tier
				c.score = score
				fileCands = append(fileCands, c)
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

// sortedProjectIDs 返回可见文件映射的确定性项目顺序（避免依赖 map 迭代顺序）。
func sortedProjectIDs(files map[uuid.UUID][]model.File) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(files))
	for pid := range files {
		ids = append(ids, pid)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	return ids
}
