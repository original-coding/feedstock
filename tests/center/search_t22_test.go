package center

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/reindex"
	"github.com/original-coding/feedstock/src/core/search"
)

// 本文件覆盖 T22 语义召回重构：元数据词法、元数据向量、加权 RRF、查询参数、文件命中与 reindex。

func t22Vec(x float64) []float32 {
	return []float32{float32(x), float32(math.Sqrt(1 - x*x))}
}

func t22Search(t *testing.T, c *Client, q url.Values) search.Page {
	t.Helper()
	res := t05Search(c, q)
	res.ExpectStatus(t, 200)
	return t05DecodeSearch(t, res)
}

// TestT22MetadataLexicalRecall 验证名称/标签/路径元数据词法在 semantic 模式下的召回兜底：
// 即使没有任何向量，FAQ（标签+路径）、项目名/标签、文件路径也应命中；项目级命中不要求匹配文件。
func TestT22MetadataLexicalRecall(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	h.SeedUser("bob", "Bob")
	conn, _ := h.SeedConnector(alice.UserID)
	base := h.Now().Add(-100 * time.Second)

	// 客服常见问题：标签 FAQ、路径 客服/FAQ.md；无任何向量。
	pFAQ := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID,
		Name: "客服常见问题", Summary: "客户服务高频问题与标准应答口径", Tags: []string{"FAQ", "客服", "流程"}, UpdatedAt: base.Add(20 * time.Second)})
	fFAQ := h.SeedFile(SeedFileSpec{ProjectID: pFAQ.ProjectID, Path: "客服/FAQ.md", Summary: "常见问题与标准应答", Classification: "L1", Discoverability: "public", UpdatedAt: base.Add(20 * time.Second)})

	// 项目名/标签命中，文件路径与摘要均不含查询词。
	pRecruit := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID,
		Name: "招聘面试题库", Summary: "各岗位结构化评估与录用建议模板", Tags: []string{"人才", "招聘", "面试"}, UpdatedAt: base.Add(10 * time.Second)})
	_ = h.SeedFile(SeedFileSpec{ProjectID: pRecruit.ProjectID, Path: "文档/说明.md", Summary: "无关文件", Classification: "L1", Discoverability: "public", UpdatedAt: base.Add(10 * time.Second)})

	// 文件路径命中：上线。
	pRelease := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID,
		Name: "研发知识库", Summary: "研发流程与模板", Tags: []string{"研发", "模板"}, UpdatedAt: base.Add(5 * time.Second)})
	fRelease := h.SeedFile(SeedFileSpec{ProjectID: pRelease.ProjectID, Path: "模板/上线检查单.md", Summary: "发布前检查与回滚预案", Classification: "L1", Discoverability: "public", UpdatedAt: base.Add(5 * time.Second)})

	// 隐藏项目含 FAQ，不应泄露。
	pHidden := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID,
		Name: "隐藏FAQ", Summary: "隐藏", Tags: []string{"FAQ"}, Discoverability: "hidden", UpdatedAt: base.Add(50 * time.Second)})
	_ = h.SeedFile(SeedFileSpec{ProjectID: pHidden.ProjectID, Path: "hidden/FAQ.md", Summary: "隐藏", Classification: "L1", Discoverability: "public"})

	bobC := h.UserClient("bob")
	t05SetQueryEmbed(h, []float32{1, 0})

	// FAQ：标签全等 + 路径全等 → semantic 召回；matched_by=keyword（元数据词法）。
	page := t22Search(t, bobC, url.Values{"q": {"FAQ"}, "search_mode": {"semantic"}})
	if fmt.Sprint(t05CardNames(page)) != "[客服常见问题]" {
		t.Fatalf("semantic FAQ names=%v want [客服常见问题]", t05CardNames(page))
	}
	card := t05CardByProject(t, page, pFAQ.ProjectID)
	if card == nil || fmt.Sprint(t05CardPaths(card)) != "[客服/FAQ.md]" || card.MatchedFiles[0].MatchedBy != "keyword" {
		t.Errorf("FAQ card unexpected: %+v", card)
	}
	if strings.Contains(t05Search(bobC, url.Values{"q": {"FAQ"}, "search_mode": {"semantic"}}).Text(), "隐藏FAQ") {
		t.Errorf("hidden project leaked in metadata lexical recall")
	}

	// 文件路径命中：上线 → 研发知识库与 模板/上线检查单.md（keyword）。
	page = t22Search(t, bobC, url.Values{"q": {"上线"}, "search_mode": {"semantic"}})
	card = t05CardByProject(t, page, pRelease.ProjectID)
	if card == nil || fmt.Sprint(t05CardPaths(card)) != "[模板/上线检查单.md]" || card.MatchedFiles[0].MatchedBy != "keyword" {
		t.Errorf("上线 card unexpected: %v %+v", t05CardNames(page), card)
	}
	_ = fFAQ
	_ = fRelease

	// 项目名/标签命中：招聘 → 项目卡片；不要求匹配文件（matched_files 可为空）。
	page = t22Search(t, bobC, url.Values{"q": {"招聘"}, "search_mode": {"semantic"}})
	card = t05CardByProject(t, page, pRecruit.ProjectID)
	if card == nil || len(card.MatchedFiles) != 0 {
		t.Errorf("project name/tag-only match must allow empty matched_files: %+v", card)
	}
}

// TestT22MetadataVectorsAndWeights 验证元数据向量通道、加权 RRF 排序与权重查询参数。
func TestT22MetadataVectorsAndWeights(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	h.SeedUser("bob", "Bob")
	conn, _ := h.SeedConnector(alice.UserID)
	base := h.Now().Add(-100 * time.Second)

	// pName：仅名称词法命中（查询“招聘”），无向量。
	pName := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "招聘面试题库", Summary: "无关摘要", Tags: []string{}, UpdatedAt: base.Add(30 * time.Second)})
	_ = h.SeedFile(SeedFileSpec{ProjectID: pName.ProjectID, Path: "p1/a.md", Summary: "无关文件", Classification: "L1", Discoverability: "public"})

	// pMeta：仅项目元数据向量命中（名称/标签、摘要均不含查询词）。
	pMeta := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "内部项目甲", Summary: "无关摘要", Tags: []string{"其他"}, UpdatedAt: base.Add(20 * time.Second)})
	_ = h.SeedFile(SeedFileSpec{ProjectID: pMeta.ProjectID, Path: "p2/a.md", Summary: "无关文件", Classification: "L1", Discoverability: "public"})
	h.t05SeedProjectMetaEmbedding(pMeta.ProjectID, "fake-model", "v1", t22Vec(0.9))

	// pSum：仅摘要向量命中。
	pSum := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "内部项目乙", Summary: "招聘相关内容", Tags: []string{"其他"}, UpdatedAt: base.Add(10 * time.Second)})
	_ = h.SeedFile(SeedFileSpec{ProjectID: pSum.ProjectID, Path: "p3/a.md", Summary: "无关文件", Classification: "L1", Discoverability: "public"})
	h.t05SeedProjectEmbedding(pSum.ProjectID, "fake-model", "v1", t22Vec(0.9))

	bobC := h.UserClient("bob")
	t05SetQueryEmbed(h, []float32{1, 0})

	// semantic：名称（2.5）> 元数据向量（1.5）> 摘要向量（1.0）。
	page := t22Search(t, bobC, url.Values{"q": {"招聘"}, "search_mode": {"semantic"}})
	if fmt.Sprint(t05CardNames(page)) != "[招聘面试题库 内部项目甲 内部项目乙]" {
		t.Fatalf("semantic weights order=%v want [招聘面试题库 内部项目甲 内部项目乙]", t05CardNames(page))
	}
	// 缺省参数显式传入应与默认一致。
	pageDefault := t22Search(t, bobC, url.Values{"q": {"招聘"}, "search_mode": {"semantic"},
		"rrf_k": {"5"}, "candidate_k": {"100"}, "semantic_min_score": {"0.50"}, "metadata_min_score": {"0.58"},
		"lexical_weight": {"1.0"}, "metadata_weight": {"1.0"}, "semantic_weight": {"1.0"}})
	if fmt.Sprint(t05CardNames(pageDefault)) != fmt.Sprint(t05CardNames(page)) {
		t.Errorf("explicit defaults order=%v want %v", t05CardNames(pageDefault), t05CardNames(page))
	}

	// 关闭词法组 → pName 不命中；元数据向量/摘要向量仍在。
	page = t22Search(t, bobC, url.Values{"q": {"招聘"}, "search_mode": {"semantic"}, "lexical_weight": {"0"}})
	if fmt.Sprint(t05CardNames(page)) != "[内部项目甲 内部项目乙]" {
		t.Errorf("lexical_weight=0 names=%v want [内部项目甲 内部项目乙]", t05CardNames(page))
	}
	// 关闭元数据向量组 → pMeta 不命中。
	page = t22Search(t, bobC, url.Values{"q": {"招聘"}, "search_mode": {"semantic"}, "metadata_weight": {"0"}})
	if fmt.Sprint(t05CardNames(page)) != "[招聘面试题库 内部项目乙]" {
		t.Errorf("metadata_weight=0 names=%v want [招聘面试题库 内部项目乙]", t05CardNames(page))
	}
	// 关闭摘要向量组 → pSum 不命中。
	page = t22Search(t, bobC, url.Values{"q": {"招聘"}, "search_mode": {"semantic"}, "semantic_weight": {"0"}})
	if fmt.Sprint(t05CardNames(page)) != "[招聘面试题库 内部项目甲]" {
		t.Errorf("semantic_weight=0 names=%v want [招聘面试题库 内部项目甲]", t05CardNames(page))
	}

	// 元数据向量准入下限：0.9 >= 0.58；提高到 0.95 时 pMeta 不命中。
	page = t22Search(t, bobC, url.Values{"q": {"招聘"}, "search_mode": {"semantic"}, "metadata_min_score": {"0.95"}})
	if fmt.Sprint(t05CardNames(page)) != "[招聘面试题库 内部项目乙]" {
		t.Errorf("metadata_min_score=0.95 names=%v want [招聘面试题库 内部项目乙]", t05CardNames(page))
	}
	// 摘要向量准入下限：0.9；提高到 0.95 时 pSum 不命中。
	page = t22Search(t, bobC, url.Values{"q": {"招聘"}, "search_mode": {"semantic"}, "semantic_min_score": {"0.95"}})
	if fmt.Sprint(t05CardNames(page)) != "[招聘面试题库 内部项目甲]" {
		t.Errorf("semantic_min_score=0.95 names=%v want [招聘面试题库 内部项目甲]", t05CardNames(page))
	}
}

// TestT22MetadataVectorFloorAndFileChannels 验证元数据向量下限、文件元数据向量/摘要关键词/路径词法
// 与 matched_by（keyword/semantic/both）、项目聚合。
func TestT22MetadataVectorFloorAndFileChannels(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	h.SeedUser("bob", "Bob")
	conn, _ := h.SeedConnector(alice.UserID)
	base := h.Now().Add(-100 * time.Second)

	// pFileMeta：仅文件元数据向量（路径）命中；项目名/标签/摘要/路径词法均不含查询词。
	pFileMeta := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "项目甲", Summary: "无关摘要", Tags: []string{"其他"}, UpdatedAt: base.Add(20 * time.Second)})
	fPathVec := h.SeedFile(SeedFileSpec{ProjectID: pFileMeta.ProjectID, Path: "docs/guide.md", Summary: "无关文件", Classification: "L1", Discoverability: "public", UpdatedAt: base.Add(20 * time.Second)})
	h.t05SeedFileMetaEmbedding(fPathVec.FileID, "fake-model", "v1", t22Vec(0.9))

	// pBoth：文件摘要关键词 + 文件摘要向量（hybrid 下 both）。
	pBoth := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "项目乙", Summary: "无关摘要", Tags: []string{"其他"}, UpdatedAt: base.Add(10 * time.Second)})
	fBoth := h.SeedFile(SeedFileSpec{ProjectID: pBoth.ProjectID, Path: "docs/b.md", Summary: "交付与回款说明", Classification: "L1", Discoverability: "public", UpdatedAt: base.Add(10 * time.Second)})
	h.t05SeedFileEmbedding(fBoth.FileID, "fake-model", "v1", t22Vec(0.9))

	// pLowMeta：文件元数据向量 0.5 < 默认 0.58，默认不命中；调低 metadata_min_score 后命中。
	pLowMeta := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "项目丙", Summary: "无关摘要", Tags: []string{"其他"}, UpdatedAt: base.Add(5 * time.Second)})
	fLowMeta := h.SeedFile(SeedFileSpec{ProjectID: pLowMeta.ProjectID, Path: "docs/low.md", Summary: "无关文件", Classification: "L1", Discoverability: "public", UpdatedAt: base.Add(5 * time.Second)})
	h.t05SeedFileMetaEmbedding(fLowMeta.FileID, "fake-model", "v1", t22Vec(0.5))

	bobC := h.UserClient("bob")
	t05SetQueryEmbed(h, []float32{1, 0})

	// 查询“目标”：pFileMeta 文件元数据向量、pBoth 文件摘要向量；pLowMeta 低于元数据下限。
	page := t22Search(t, bobC, url.Values{"q": {"目标"}, "search_mode": {"semantic"}})
	card := t05CardByProject(t, page, pFileMeta.ProjectID)
	if card == nil || fmt.Sprint(t05CardPaths(card)) != "[docs/guide.md]" || card.MatchedFiles[0].MatchedBy != "semantic" {
		t.Errorf("file metadata vector hit unexpected: %v %+v", t05CardNames(page), card)
	}
	card = t05CardByProject(t, page, pBoth.ProjectID)
	if card == nil || fmt.Sprint(t05CardPaths(card)) != "[docs/b.md]" || card.MatchedFiles[0].MatchedBy != "semantic" {
		t.Errorf("file summary vector hit unexpected: %v %+v", t05CardNames(page), card)
	}
	if c := t05CardByProject(t, page, pLowMeta.ProjectID); c != nil {
		t.Errorf("file meta vector below floor should not match: %+v", c)
	}
	// 调低元数据下限后 pLowMeta 命中。
	page = t22Search(t, bobC, url.Values{"q": {"目标"}, "search_mode": {"semantic"}, "metadata_min_score": {"0.45"}})
	card = t05CardByProject(t, page, pLowMeta.ProjectID)
	if card == nil || fmt.Sprint(t05CardPaths(card)) != "[docs/low.md]" || card.MatchedFiles[0].MatchedBy != "semantic" {
		t.Errorf("lowered metadata floor should match pLowMeta: %v %+v", t05CardNames(page), card)
	}

	// hybrid 查询“回款”：文件摘要关键词 + 文件摘要向量 → pBoth 的 b.md matched_by=both；pFileMeta 不命中。
	page = t22Search(t, bobC, url.Values{"q": {"回款"}, "search_mode": {"hybrid"}})
	card = t05CardByProject(t, page, pBoth.ProjectID)
	if card == nil || fmt.Sprint(t05CardPaths(card)) != "[docs/b.md]" || card.MatchedFiles[0].MatchedBy != "both" {
		t.Errorf("hybrid both unexpected: %v %+v", t05CardNames(page), card)
	}
	// pLowMeta 的向量 0.5 低于元数据准入下限，且无词法命中，回款不应命中。
	if c := t05CardByProject(t, page, pLowMeta.ProjectID); c != nil {
		t.Errorf("below-floor unrelated project matched for 回款: %+v", c)
	}
}

// TestT22ModeSemantics 验证 semantic 不含摘要关键词、keyword 不调 embedding、hybrid 含全部。
func TestT22ModeSemantics(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	h.SeedUser("bob", "Bob")
	conn, _ := h.SeedConnector(alice.UserID)
	base := h.Now().Add(-100 * time.Second)

	// 仅摘要含“代码评审”，名称/标签/路径均不含；无向量。
	p := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID,
		Name: "研发知识库", Summary: "代码评审流程与规范要求", Tags: []string{"研发", "流程"}, UpdatedAt: base.Add(10 * time.Second)})
	_ = h.SeedFile(SeedFileSpec{ProjectID: p.ProjectID, Path: "docs/readme.md", Summary: "研发说明", Classification: "L1", Discoverability: "public"})
	bobC := h.UserClient("bob")
	t05SetQueryEmbed(h, []float32{1, 0})

	// semantic：无元数据词法/向量命中 → 空。
	page := t22Search(t, bobC, url.Values{"q": {"代码评审"}, "search_mode": {"semantic"}})
	if page.Total != 0 {
		t.Errorf("semantic must not keyword-match summaries; got %v", t05CardNames(page))
	}
	// keyword：摘要关键词命中，且不调用 embedding。
	callsBefore := h.Embedder.CallCount()
	page = t22Search(t, bobC, url.Values{"q": {"代码评审"}, "search_mode": {"keyword"}})
	if fmt.Sprint(t05CardNames(page)) != "[研发知识库]" {
		t.Errorf("keyword summary match names=%v want [研发知识库]", t05CardNames(page))
	}
	if h.Embedder.CallCount() != callsBefore {
		t.Errorf("keyword must not call embedding: calls=%d want %d", h.Embedder.CallCount(), callsBefore)
	}
	// hybrid：关键词命中。
	page = t22Search(t, bobC, url.Values{"q": {"代码评审"}, "search_mode": {"hybrid"}})
	if fmt.Sprint(t05CardNames(page)) != "[研发知识库]" {
		t.Errorf("hybrid summary keyword names=%v want [研发知识库]", t05CardNames(page))
	}

	// semantic 中元数据词法仍可用（与 mode 无关）；名称命中“研发” → 研发知识库。
	page = t22Search(t, bobC, url.Values{"q": {"研发"}, "search_mode": {"semantic"}})
	if fmt.Sprint(t05CardNames(page)) != "[研发知识库]" {
		t.Errorf("semantic metadata lexical names=%v want [研发知识库]", t05CardNames(page))
	}
}

// TestT22QueryParamsAndLimits 验证 top_k / candidate_k / rrf_k 行为与新增参数校验。
func TestT22QueryParamsAndLimits(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	conn, _ := h.SeedConnector(alice.UserID)
	aliceC := h.UserClient("alice")
	base := h.Now().Add(-100 * time.Second)

	// 多个仅名称命中“目标”的项目，用于验证 candidate_k 融合上限与 top_k 最终条数。
	for i := 0; i < 5; i++ {
		p := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID,
			Name: fmt.Sprintf("目标项目%d", i), Summary: "无关摘要", UpdatedAt: base.Add(time.Duration(i) * time.Second)})
		_ = h.SeedFile(SeedFileSpec{ProjectID: p.ProjectID, Path: fmt.Sprintf("docs/%d.md", i), Summary: "无关文件", Classification: "L1", Discoverability: "public"})
	}

	// 默认：全部命中（5 个），RRF 名次按名称通道（无 exact，均子串；更新晚者先 → 目标项目4..0）。
	page := t22Search(t, aliceC, url.Values{"q": {"目标"}, "search_mode": {"keyword"}})
	if page.Total != 5 || len(page.Items) != 5 {
		t.Fatalf("default total=%d items=%d want 5/5", page.Total, len(page.Items))
	}
	// top_k=2：只返回 2 条，page_size=2、page=1，Total 仍为融合候选数（5）。
	page = t22Search(t, aliceC, url.Values{"q": {"目标"}, "search_mode": {"keyword"}, "top_k": {"2"}})
	if len(page.Items) != 2 || page.PageSize != 2 || page.Page != 1 || page.Total != 5 {
		t.Errorf("top_k=2 page=%d page_size=%d items=%d total=%d want page=1 size=2 items=2 total=5", page.Page, page.PageSize, len(page.Items), page.Total)
	}
	// candidate_k=2：每通道及融合池最多 2 条 → Total=2。
	page = t22Search(t, aliceC, url.Values{"q": {"目标"}, "search_mode": {"keyword"}, "candidate_k": {"2"}})
	if page.Total != 2 || len(page.Items) != 2 {
		t.Errorf("candidate_k=2 total=%d items=%d want 2/2", page.Total, len(page.Items))
	}
	// rrf_k 合法可传（结果仍完整）。
	page = t22Search(t, aliceC, url.Values{"q": {"目标"}, "search_mode": {"keyword"}, "rrf_k": {"60"}})
	if page.Total != 5 {
		t.Errorf("rrf_k=60 total=%d want 5", page.Total)
	}

	// 非法参数 → 422 validation.failed 且报对应字段。
	bad := []struct {
		name  string
		q     url.Values
		field string
	}{
		{"top_k zero", url.Values{"top_k": {"0"}}, "top_k"},
		{"top_k too large", url.Values{"top_k": {"201"}}, "top_k"},
		{"candidate_k zero", url.Values{"candidate_k": {"0"}}, "candidate_k"},
		{"candidate_k too large", url.Values{"candidate_k": {"501"}}, "candidate_k"},
		{"rrf_k zero", url.Values{"rrf_k": {"0"}}, "rrf_k"},
		{"rrf_k too large", url.Values{"rrf_k": {"1001"}}, "rrf_k"},
		{"semantic_min_score too large", url.Values{"semantic_min_score": {"1.1"}}, "semantic_min_score"},
		{"semantic_min_score negative", url.Values{"semantic_min_score": {"-0.1"}}, "semantic_min_score"},
		{"semantic_min_score non-number", url.Values{"semantic_min_score": {"abc"}}, "semantic_min_score"},
		{"metadata_min_score too large", url.Values{"metadata_min_score": {"1.5"}}, "metadata_min_score"},
		{"lexical_weight too large", url.Values{"lexical_weight": {"5.1"}}, "lexical_weight"},
		{"lexical_weight negative", url.Values{"lexical_weight": {"-1"}}, "lexical_weight"},
		{"metadata_weight non-number", url.Values{"metadata_weight": {"x"}}, "metadata_weight"},
		{"semantic_weight too large", url.Values{"semantic_weight": {"6"}}, "semantic_weight"},
		{"top_k with page_size", url.Values{"top_k": {"2"}, "page_size": {"10"}}, "top_k"},
		{"top_k with page>1", url.Values{"top_k": {"2"}, "page": {"2"}}, "top_k"},
	}
	for _, tc := range bad {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			res := t05Search(aliceC, tc.q)
			res.ExpectProblem(t, 422, "validation.failed")
			if fields := t05ProblemFields(t, res); !t05HasField(fields, tc.field) {
				t.Errorf("errors fields=%v missing %q", fields, tc.field)
			}
		})
	}
	// top_k 与 page=1 可同用；page=2 分页仍可用。
	if res := t05Search(aliceC, url.Values{"q": {"目标"}, "search_mode": {"keyword"}, "top_k": {"2"}, "page": {"1"}}); res.Status != http.StatusOK {
		t.Errorf("top_k with page=1 status=%d want 200", res.Status)
	}
	page = t22Search(t, aliceC, url.Values{"q": {"目标"}, "search_mode": {"keyword"}, "page": {"2"}, "page_size": {"2"}})
	if len(page.Items) != 2 || page.Total != 5 || page.Page != 2 {
		t.Errorf("pagination page2 unexpected: %+v", page)
	}
}

// TestT22RequestParamsUnaffectedByNoQ 验证无 q 时检索参数被忽略、仍按更新时间排序。
func TestT22RequestParamsUnaffectedByNoQ(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	conn, _ := h.SeedConnector(alice.UserID)
	aliceC := h.UserClient("alice")
	base := h.Now().Add(-100 * time.Second)
	pOld := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "老项目", Summary: "s", UpdatedAt: base})
	pNew := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "新项目", Summary: "s", UpdatedAt: base.Add(time.Second)})
	_ = h.SeedFile(SeedFileSpec{ProjectID: pOld.ProjectID, Path: "a.md", Summary: "s", Classification: "L1", Discoverability: "public"})
	_ = h.SeedFile(SeedFileSpec{ProjectID: pNew.ProjectID, Path: "b.md", Summary: "s", Classification: "L1", Discoverability: "public"})
	page := t22Search(t, aliceC, url.Values{"lexical_weight": {"0"}, "semantic_weight": {"0"}, "metadata_weight": {"0"}, "candidate_k": {"1"}, "rrf_k": {"2"}})
	if page.Total != 2 {
		t.Fatalf("no-q total=%d want 2", page.Total)
	}
	if fmt.Sprint(t05CardNames(page)) != "[新项目 老项目]" {
		t.Errorf("no-q order=%v want [新项目 老项目]", t05CardNames(page))
	}
}

// TestT22ReindexRebuildsVectors 验证 center reindex 按当前摘要/标签/路径重建四类向量。
func TestT22ReindexRebuildsVectors(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	conn, cred := h.SeedConnector(alice.UserID)
	aliceC := h.UserClient("alice")
	h.Embedder.SetEmbedFunc(func(ctx context.Context, texts []string) (app.EmbedResult, error) {
		vecs := make([][]float32, len(texts))
		for i, text := range texts {
			// 用文本长度生成区分度（仅测试用），便于确认按字段重建。
			n := float64((len([]rune(text))%7)+1) / 8.0
			vecs[i] = t22Vec(n)
		}
		return app.EmbedResult{ModelID: "fake-model", ModelVersion: "v1", Dimension: 2, Vectors: vecs}, nil
	})
	m := t05Manifest(t, "重建项目", "重建摘要", []string{"标签B", "标签A"}, []map[string]any{
		t05File("x/a.md", "文件摘要A", "L1"),
		t05File("x/b.md", "文件摘要B", "L1"),
	})
	t05MustIngest(t, aliceC, cred, m, "created")
	proj := h.t05ProjectByKey(conn.ConnectorID, "重建项目")
	if proj == nil {
		t.Fatalf("project missing")
	}

	// 模拟旧库：清空四类向量（或至少元数据/摘要），reindex 应全部重建。
	for _, table := range []string{"project_embeddings", "project_meta_embeddings", "file_embeddings", "file_meta_embeddings"} {
		if _, err := h.Pool.Exec(context.Background(), "DELETE FROM "+table); err != nil {
			t.Fatalf("clear %s: %v", table, err)
		}
	}
	res, err := reindex.Run(context.Background(), h.Pool, h.Embedder, nil)
	if err != nil {
		t.Fatalf("reindex.Run: %v", err)
	}
	if res.Projects != 1 || res.Files != 2 {
		t.Errorf("reindex result projects=%d files=%d want 1/2", res.Projects, res.Files)
	}
	counts := map[string]int{
		"project_embeddings":      1,
		"project_meta_embeddings": 1,
		"file_embeddings":         2,
		"file_meta_embeddings":    2,
	}
	for table, want := range counts {
		var got int
		if err := h.Pool.QueryRow(context.Background(), "SELECT count(*) FROM "+table).Scan(&got); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if got != want {
			t.Errorf("%s rows=%d want %d", table, got, want)
		}
	}
	// 文件元数据向量来自 path：用 fake 向量按长度可区分 x/a.md 与 x/b.md（同长度同向量，仅验证存在且维度一致）。
	var dim int
	if err := h.Pool.QueryRow(context.Background(), `SELECT dimension FROM file_meta_embeddings WHERE file_id = (SELECT file_id FROM files WHERE path='x/a.md')`).Scan(&dim); err != nil {
		t.Fatalf("query file meta dim: %v", err)
	}
	if dim != 2 {
		t.Errorf("file meta dimension=%d want 2", dim)
	}
	// 幂等：重跑不产生重复行/错误。
	if _, err := reindex.Run(context.Background(), h.Pool, h.Embedder, nil); err != nil {
		t.Fatalf("reindex rerun: %v", err)
	}
	for table, want := range counts {
		var got int
		if err := h.Pool.QueryRow(context.Background(), "SELECT count(*) FROM "+table).Scan(&got); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if got != want {
			t.Errorf("after rerun %s rows=%d want %d", table, got, want)
		}
	}
}
