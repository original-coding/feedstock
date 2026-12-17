package center

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/app"
)

// 本文件覆盖检索模式：keyword、semantic、hybrid，含 matched_by、snippet、相关度排序、
// 阈值/模型隔离、access_summary 与嵌入失败 503。

// catalogSetQueryEmbed 让 fake embedder 对任意输入返回给定查询向量（仅用于 semantic/hybrid）。
func catalogSetQueryEmbed(h *Harness, queryVec []float32) {
	h.Embedder.SetEmbedFunc(func(ctx context.Context, texts []string) (app.EmbedResult, error) {
		vecs := make([][]float32, len(texts))
		for i := range texts {
			vecs[i] = queryVec
		}
		return app.EmbedResult{ModelID: "fake-model", ModelVersion: "v1", Dimension: len(queryVec), Vectors: vecs}, nil
	})
}

func TestSearchKeywordMode(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	h.SeedUser("bob", "Bob")
	conn, _ := h.SeedConnector(alice.UserID)
	base := h.Now().Add(-100 * time.Second)

	pK1 := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "pK1", Summary: "公司收入周报与回款分析", Tags: []string{"财务"}, UpdatedAt: base.Add(30 * time.Second)})
	fReport := h.SeedFile(SeedFileSpec{ProjectID: pK1.ProjectID, Path: "docs/report.md", Summary: "本周收入与回款明细", Classification: "L2", Discoverability: "public"})
	fPlan := h.SeedFile(SeedFileSpec{ProjectID: pK1.ProjectID, Path: "docs/plan.md", Summary: "下季度项目计划", Classification: "L1", Discoverability: "public"})

	pK2 := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "pK2", Summary: "项目计划与路线图", Tags: []string{"项目"}, UpdatedAt: base.Add(20 * time.Second)})
	fMilestone := h.SeedFile(SeedFileSpec{ProjectID: pK2.ProjectID, Path: "docs/milestone.md", Summary: "里程碑与人员安排", Classification: "L1", Discoverability: "public"})

	pK3 := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "pK3", Summary: "收入与回款专题", Tags: []string{"财务"}, UpdatedAt: base.Add(10 * time.Second)})
	fBoth := h.SeedFile(SeedFileSpec{ProjectID: pK3.ProjectID, Path: "docs/both.md", Summary: "收入回款双命中", Classification: "L1", Discoverability: "public"})

	pK4 := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "pK4", Summary: "Weekly Revenue REPORT", Tags: []string{"weekly"}, UpdatedAt: base.Add(40 * time.Second)})
	fCase := h.SeedFile(SeedFileSpec{ProjectID: pK4.ProjectID, Path: "docs/case.md", Summary: "WEEKLY REPORT and revenue", Classification: "L1", Discoverability: "public"})

	pK5 := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "pK5", Summary: "仅项目摘要含 收入 关键词", Tags: []string{}, UpdatedAt: base.Add(5 * time.Second)})
	fNone := h.SeedFile(SeedFileSpec{ProjectID: pK5.ProjectID, Path: "docs/none.md", Summary: "完全无关内容", Classification: "L1", Discoverability: "public"})

	// 隐藏项目也含关键词 → 不泄露。
	pHidden := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "pK隐藏", Summary: "收入隐藏项目", Discoverability: "hidden", UpdatedAt: base.Add(50 * time.Second)})
	_ = h.SeedFile(SeedFileSpec{ProjectID: pHidden.ProjectID, Path: "hidden.md", Summary: "收入隐藏文件", Classification: "L1", Discoverability: "public"})

	// 长摘要匹配（snippet 截断）。
	pLong := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "p长摘要", Summary: "长摘要项目", UpdatedAt: base.Add(1 * time.Second)})
	longSummary := strings.Repeat("长", 250) + "结尾"
	fLong := h.SeedFile(SeedFileSpec{ProjectID: pLong.ProjectID, Path: "long.md", Summary: longSummary, Classification: "L1", Discoverability: "public"})

	bobC := h.UserClient("bob")
	_ = fReport
	_ = fPlan
	_ = fMilestone
	_ = fBoth
	_ = fCase
	_ = fNone
	_ = fLong

	// ================= q="收入"：项目摘要 + 文件摘要分别匹配；仅项目命中时 matched_files 为空 =================
	page := catalogDecodeSearch(t, catalogSearch(bobC, url.Values{"q": {"收入"}, "search_mode": {"keyword"}}))
	if page.Total != 3 {
		t.Fatalf("keyword 收入 total=%d want 3: %v", page.Total, catalogCardNames(page))
	}
	// 相关度均为 1.0，按 updated_at 倒序：pK1(+30) > pK3(+10) > pK5(+5)。
	if fmt.Sprint(catalogCardNames(page)) != "[pK1 pK3 pK5]" {
		t.Errorf("keyword 收入 order=%v want [pK1 pK3 pK5]", catalogCardNames(page))
	}
	// pK1：仅 report.md 命中；项目摘要也命中；access_summary 用 matched_files（report L2 requestable）。
	cK1 := catalogCardByProject(t, page, pK1.ProjectID)
	if cK1 == nil {
		t.Fatalf("pK1 missing")
	}
	if fmt.Sprint(catalogCardPaths(cK1)) != "[docs/report.md]" {
		t.Errorf("pK1 matched_files=%v want [docs/report.md]", catalogCardPaths(cK1))
	}
	if cK1.MatchedFiles[0].MatchedBy != "keyword" || cK1.MatchedFiles[0].Snippet != "本周收入与回款明细" || cK1.MatchedFiles[0].AccessStatus != "requestable" {
		t.Errorf("pK1 matched file unexpected: %+v", cK1.MatchedFiles[0])
	}
	if cK1.AccessSummary != "requestable" {
		t.Errorf("pK1 access_summary=%q want requestable (matched_files=[report L2])", cK1.AccessSummary)
	}
	if cK1.UpdatedAt.IsZero() || !cK1.UpdatedAt.Equal(base.Add(30*time.Second)) {
		t.Errorf("pK1 updated_at mismatch: %v", cK1.UpdatedAt)
	}
	// pK3：项目与文件均命中；matched_files=[both.md] direct → access_summary=direct。
	cK3 := catalogCardByProject(t, page, pK3.ProjectID)
	if cK3 == nil || fmt.Sprint(catalogCardPaths(cK3)) != "[docs/both.md]" || cK3.AccessSummary != "direct" {
		t.Errorf("pK3 card unexpected: %+v", cK3)
	}
	// pK5：仅项目摘要命中 → matched_files=[]，matched_by 不返回；access_summary 回退到可见文件（direct）。
	cK5 := catalogCardByProject(t, page, pK5.ProjectID)
	if cK5 == nil || len(cK5.MatchedFiles) != 0 || cK5.AccessSummary != "direct" {
		t.Errorf("pK5 card unexpected: matched=%v summary=%q", cK5, cK5.AccessSummary)
	}
	if strings.Contains(catalogSearch(bobC, url.Values{"q": {"收入"}, "search_mode": {"keyword"}}).Text(), `"matched_by"`) && len(cK5.MatchedFiles) != 0 {
		t.Errorf("project-only match must not emit matched_by")
	}
	// 隐藏项目不出现。
	if strings.Contains(catalogSearch(bobC, url.Values{"q": {"收入"}, "search_mode": {"keyword"}}).Text(), "pK隐藏") {
		t.Errorf("hidden project leaked in keyword search")
	}

	// 有 q 的响应字段：matchedFile 严格字段；matched_by/snippet 出现。
	res := catalogSearch(bobC, url.Values{"q": {"收入"}, "search_mode": {"keyword"}})
	var raw struct {
		Items []struct {
			MatchedFiles []json.RawMessage `json:"matched_files"`
		} `json:"items"`
	}
	if err := json.Unmarshal(res.Body, &raw); err != nil {
		t.Fatalf("decode raw keyword page: %v", err)
	}
	catalogAssertKeys(t, raw.Items[0].MatchedFiles[0],
		"file_id", "path", "summary", "content_hash", "classification", "discoverability",
		"snippet", "access_status", "updated_at", "matched_by")

	// ================= 多 token AND：每个 token 必须是子串 =================
	page = catalogDecodeSearch(t, catalogSearch(bobC, url.Values{"q": {"收入 回款"}, "search_mode": {"keyword"}}))
	if fmt.Sprint(catalogCardNames(page)) != "[pK1 pK3]" {
		t.Errorf("keyword multi-token names=%v want [pK1 pK3]", catalogCardNames(page))
	}
	for _, c := range page.Items {
		for _, f := range c.MatchedFiles {
			if f.MatchedBy != "keyword" {
				t.Errorf("keyword mode matched_by=%q want keyword", f.MatchedBy)
			}
		}
	}

	// ================= 大小写不敏感；token 顺序无关 =================
	page = catalogDecodeSearch(t, catalogSearch(bobC, url.Values{"q": {"weekly report"}, "search_mode": {"keyword"}}))
	if fmt.Sprint(catalogCardNames(page)) != "[pK4]" {
		t.Errorf("case-insensitive keyword names=%v want [pK4]", catalogCardNames(page))
	}
	if c := catalogCardByProject(t, page, pK4.ProjectID); c == nil || fmt.Sprint(catalogCardPaths(c)) != "[docs/case.md]" {
		t.Errorf("pK4 matched files unexpected: %+v", c)
	}
	page = catalogDecodeSearch(t, catalogSearch(bobC, url.Values{"q": {"report  WEEKLY"}, "search_mode": {"keyword"}}))
	if fmt.Sprint(catalogCardNames(page)) != "[pK4]" {
		t.Errorf("token order should not matter: %v", catalogCardNames(page))
	}

	// ================= 仅文件摘要命中：项目摘要不命中也要返回，项目相关度=命中文件分 =================
	page = catalogDecodeSearch(t, catalogSearch(bobC, url.Values{"q": {"里程碑"}, "search_mode": {"keyword"}}))
	if fmt.Sprint(catalogCardNames(page)) != "[pK2]" {
		t.Errorf("file-only keyword names=%v want [pK2]", catalogCardNames(page))
	}
	cK2 := catalogCardByProject(t, page, pK2.ProjectID)
	if cK2 == nil || fmt.Sprint(catalogCardPaths(cK2)) != "[docs/milestone.md]" || cK2.MatchedFiles[0].MatchedBy != "keyword" || cK2.AccessSummary != "direct" {
		t.Errorf("pK2 card unexpected: %+v", cK2)
	}

	// ================= snippet：前 200 rune + "…"（上限 2048）=================
	page = catalogDecodeSearch(t, catalogSearch(bobC, url.Values{"q": {"长"}, "search_mode": {"keyword"}}))
	if fmt.Sprint(catalogCardNames(page)) != "[p长摘要]" {
		t.Fatalf("long snippet names=%v want [p长摘要]", catalogCardNames(page))
	}
	cLong := catalogCardByProject(t, page, pLong.ProjectID)
	if cLong == nil || len(cLong.MatchedFiles) != 1 {
		t.Fatalf("pLong matched files unexpected: %+v", cLong)
	}
	snip := cLong.MatchedFiles[0].Snippet
	if runes := []rune(snip); len(runes) != 201 || !strings.HasSuffix(snip, "…") || !strings.HasPrefix(snip, strings.Repeat("长", 200)) {
		t.Errorf("snippet must be first 200 runes + …; len=%d suffix=%q", utf8.RuneCountInString(snip), snip[len(snip)-3:])
	}
	if cLong.MatchedFiles[0].Summary != longSummary {
		t.Errorf("summary field must remain full summary")
	}

	// ================= 过滤与 q 组合（AND）=================
	checkNames := func(q url.Values, want ...string) {
		t.Helper()
		pg := catalogDecodeSearch(t, catalogSearch(bobC, q))
		got := catalogCardNames(pg)
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("search %v names=%v want %v", q, got, want)
		}
	}
	checkNames(url.Values{"q": {"收入"}, "search_mode": {"keyword"}, "tag": {"财务"}}, "pK1", "pK3")
	checkNames(url.Values{"q": {"收入"}, "search_mode": {"keyword"}, "project_name": {"pK5"}}, "pK5")
	checkNames(url.Values{"q": {"收入"}, "search_mode": {"keyword"}, "path": {"report"}}, "pK1")
	checkNames(url.Values{"q": {"收入"}, "search_mode": {"keyword"}, "connector_id": {uuid.New().String()}})
	checkNames(url.Values{"q": {"收入"}, "search_mode": {"keyword"}, "updated_from": {base.Add(10 * time.Second).Format(time.RFC3339)}}, "pK1", "pK3")
	// access_status 过滤：有 q 时考虑 matched_files（docs/current.md 第 7 节）。
	// pK1 matched report L2 → requestable；pK3 matched both.md L1 → direct；pK5 matched_files 为空 → 不匹配。
	checkNames(url.Values{"q": {"收入"}, "search_mode": {"keyword"}, "access_status": {"requestable"}}, "pK1")
	checkNames(url.Values{"q": {"收入"}, "search_mode": {"keyword"}, "access_status": {"direct"}}, "pK3")

	// ================= q 为空白 → 视为无 q；不调用 embedding；忽略 search_mode =================
	beforeCalls := h.Embedder.CallCount()
	page = catalogDecodeSearch(t, catalogSearch(bobC, url.Values{"q": {"   "}, "search_mode": {"semantic"}}))
	if page.Total != 5 { // bob 可见公共项目 pK1..pK5；pK隐藏/长摘要? 长摘要也是公共 → 共 6？见下断言
		// bob 可见：pK1,pK2,pK3,pK4,pK5,p长摘要（6 个公共项目）。
		if page.Total != 6 {
			t.Errorf("blank q must behave as no-q: total=%d want 6", page.Total)
		}
	}
	if strings.Contains(catalogSearch(bobC, url.Values{"q": {"   "}}).Text(), `"matched_by"`) {
		t.Errorf("blank q must not emit matched_by")
	}
	if h.Embedder.CallCount() != beforeCalls {
		t.Errorf("blank q must not call embedding; calls=%d want %d", h.Embedder.CallCount(), beforeCalls)
	}

	// ================= keyword 模式不调用 embedding（即使 embedder 不可用也成功）=================
	if h.Embedder.CallCount() != 0 {
		t.Errorf("keyword mode must not call embedder; calls=%d", h.Embedder.CallCount())
	}
	h.Embedder.SetEmbedFunc(func(ctx context.Context, texts []string) (app.EmbedResult, error) {
		return app.EmbedResult{}, fmt.Errorf("%w: down", app.ErrEmbeddingUnavailable)
	})
	page = catalogDecodeSearch(t, catalogSearch(bobC, url.Values{"q": {"收入"}, "search_mode": {"keyword"}}))
	if page.Total != 3 {
		t.Errorf("keyword must succeed when embedder is down; total=%d", page.Total)
	}
	// hybrid/semantic 在 embedder 不可用时 503（不静默降级为 keyword）。
	res = catalogSearch(bobC, url.Values{"q": {"收入"}, "search_mode": {"hybrid"}})
	res.ExpectProblem(t, 503, "service.unavailable")
	res = catalogSearch(bobC, url.Values{"q": {"收入"}, "search_mode": {"semantic"}})
	res.ExpectProblem(t, 503, "service.unavailable")
	if !catalogHasAudit(h.catalogAudits("search.execute"), "deny", "service.unavailable", "") {
		t.Errorf("embedding failure must write search.execute deny audit")
	}

	// 无 q + embedder 不可用 + search_mode=semantic：忽略 mode，不调用 embedding，200。
	callsAfterFailures := h.Embedder.CallCount()
	page = catalogDecodeSearch(t, catalogSearch(bobC, url.Values{"search_mode": {"semantic"}}))
	if page.Total != 6 {
		t.Errorf("no-q semantic-mode search total=%d want 6", page.Total)
	}
	if h.Embedder.CallCount() != callsAfterFailures {
		t.Errorf("no-q search must not call embedder; calls=%d want %d", h.Embedder.CallCount(), callsAfterFailures)
	}
}

// 语义/混合：维度 2 的单位向量；查询 [1,0] 时 cosine = 向量第一分量。
func TestSearchSemanticAndHybridModes(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	h.SeedUser("bob", "Bob")
	conn, _ := h.SeedConnector(alice.UserID)
	base := h.Now().Add(-100 * time.Second)

	// 向量：cos([1,0], [x,y]) = x（提前归一化）。
	v := func(x float64) []float32 { return []float32{float32(x), float32(math.Sqrt(1 - x*x))} }

	// pSemHigh：项目 0.8、hi.md 0.9、low.md 0.3（低于阈值）。
	pSemHigh := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "pSemHigh", Summary: "语义高相似项目", UpdatedAt: base.Add(30 * time.Second)})
	fHi := h.SeedFile(SeedFileSpec{ProjectID: pSemHigh.ProjectID, Path: "hi.md", Summary: "高相似文件", Classification: "L1", Discoverability: "public"})
	fLow := h.SeedFile(SeedFileSpec{ProjectID: pSemHigh.ProjectID, Path: "low.md", Summary: "低相似文件", Classification: "L1", Discoverability: "public"})
	h.catalogSeedProjectEmbedding(pSemHigh.ProjectID, "fake-model", "v1", v(0.8))
	h.catalogSeedFileEmbedding(fHi.FileID, "fake-model", "v1", v(0.9))
	h.catalogSeedFileEmbedding(fLow.FileID, "fake-model", "v1", v(0.3))

	// pProjOnly：仅项目摘要语义命中（0.7）；文件不命中。
	pProjOnly := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "pProjOnly", Summary: "项目摘要语义命中", UpdatedAt: base.Add(20 * time.Second)})
	fNone := h.SeedFile(SeedFileSpec{ProjectID: pProjOnly.ProjectID, Path: "none.md", Summary: "无关文件", Classification: "L1", Discoverability: "public"})
	h.catalogSeedProjectEmbedding(pProjOnly.ProjectID, "fake-model", "v1", v(0.7))
	h.catalogSeedFileEmbedding(fNone.FileID, "fake-model", "v1", v(0))

	// pKeywordOnly：无有效语义（0），但关键词命中。
	pKeywordOnly := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "pKeywordOnly", Summary: "回款关键词命中项目", UpdatedAt: base.Add(10 * time.Second)})
	fKw := h.SeedFile(SeedFileSpec{ProjectID: pKeywordOnly.ProjectID, Path: "kw.md", Summary: "回款说明", Classification: "L1", Discoverability: "public"})
	h.catalogSeedProjectEmbedding(pKeywordOnly.ProjectID, "fake-model", "v1", v(0))
	h.catalogSeedFileEmbedding(fKw.FileID, "fake-model", "v1", v(0))

	// pHybridBoth：关键词 + 语义都命中；文件覆盖 both/keyword/semantic 三种 matched_by。
	pHybrid := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "pHybrid", Summary: "回款专题", UpdatedAt: base.Add(40 * time.Second)})
	fBoth := h.SeedFile(SeedFileSpec{ProjectID: pHybrid.ProjectID, Path: "a-both.md", Summary: "回款回款", Classification: "L1", Discoverability: "public"})
	fKwOnly := h.SeedFile(SeedFileSpec{ProjectID: pHybrid.ProjectID, Path: "b-kwonly.md", Summary: "回款说明", Classification: "L1", Discoverability: "public"})
	fSemOnly := h.SeedFile(SeedFileSpec{ProjectID: pHybrid.ProjectID, Path: "c-semonly.md", Summary: "账务说明", Classification: "L1", Discoverability: "public"})
	fNoMatch := h.SeedFile(SeedFileSpec{ProjectID: pHybrid.ProjectID, Path: "d-nomatch.md", Summary: "无关", Classification: "L1", Discoverability: "public"})
	h.catalogSeedProjectEmbedding(pHybrid.ProjectID, "fake-model", "v1", v(0.6))
	h.catalogSeedFileEmbedding(fBoth.FileID, "fake-model", "v1", v(0.8))
	h.catalogSeedFileEmbedding(fKwOnly.FileID, "fake-model", "v1", v(0))
	h.catalogSeedFileEmbedding(fSemOnly.FileID, "fake-model", "v1", v(0.6))
	h.catalogSeedFileEmbedding(fNoMatch.FileID, "fake-model", "v1", v(0))

	// 低于阈值、其他模型、错误维度、无嵌入：semantic 都不应命中。
	pLow := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "pLow", Summary: "低相似项目", UpdatedAt: base.Add(1 * time.Second)})
	fLow2 := h.SeedFile(SeedFileSpec{ProjectID: pLow.ProjectID, Path: "low2.md", Summary: "低相似", Classification: "L1", Discoverability: "public"})
	h.catalogSeedProjectEmbedding(pLow.ProjectID, "fake-model", "v1", v(0.4))
	h.catalogSeedFileEmbedding(fLow2.FileID, "fake-model", "v1", v(0.2))

	pOtherModel := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "pOtherModel", Summary: "其他模型项目", UpdatedAt: base.Add(2 * time.Second)})
	_ = h.SeedFile(SeedFileSpec{ProjectID: pOtherModel.ProjectID, Path: "om.md", Summary: "其他模型文件", Classification: "L1", Discoverability: "public"})
	h.catalogSeedProjectEmbedding(pOtherModel.ProjectID, "other-model", "v1", []float32{1, 0})

	pOtherVersion := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "pOtherVersion", Summary: "其他版本项目", UpdatedAt: base.Add(2 * time.Second)})
	_ = h.SeedFile(SeedFileSpec{ProjectID: pOtherVersion.ProjectID, Path: "ov.md", Summary: "其他版本文件", Classification: "L1", Discoverability: "public"})
	h.catalogSeedProjectEmbedding(pOtherVersion.ProjectID, "fake-model", "v2", []float32{1, 0})

	pWrongDim := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "pWrongDim", Summary: "错误维度项目", UpdatedAt: base.Add(2 * time.Second)})
	_ = h.SeedFile(SeedFileSpec{ProjectID: pWrongDim.ProjectID, Path: "wd.md", Summary: "错误维度文件", Classification: "L1", Discoverability: "public"})
	h.catalogSeedProjectEmbedding(pWrongDim.ProjectID, "fake-model", "v1", []float32{1, 0, 0, 0})

	pNoEmbed := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "pNoEmbed", Summary: "无嵌入项目", UpdatedAt: base.Add(2 * time.Second)})
	_ = h.SeedFile(SeedFileSpec{ProjectID: pNoEmbed.ProjectID, Path: "ne.md", Summary: "无嵌入文件", Classification: "L1", Discoverability: "public"})

	_ = fLow
	_ = fNoMatch

	bobC := h.UserClient("bob")
	catalogSetQueryEmbed(h, []float32{1, 0})

	// ================= semantic 模式 =================
	page := catalogDecodeSearch(t, catalogSearch(bobC, url.Values{"q": {"回款"}, "search_mode": {"semantic"}}))
	wantSemOrder := []string{"pSemHigh", "pHybrid", "pProjOnly"}
	if fmt.Sprint(catalogCardNames(page)) != fmt.Sprint(wantSemOrder) {
		t.Fatalf("semantic order=%v want %v", catalogCardNames(page), wantSemOrder)
	}
	if h.Embedder.CallCount() != 1 || fmt.Sprint(h.Embedder.LastTexts) != "[回款]" {
		t.Errorf("semantic search must embed query once: calls=%d texts=%v", h.Embedder.CallCount(), h.Embedder.LastTexts)
	}
	cHigh := catalogCardByProject(t, page, pSemHigh.ProjectID)
	if cHigh == nil || fmt.Sprint(catalogCardPaths(cHigh)) != "[hi.md]" {
		t.Fatalf("pSemHigh matched=%v want [hi.md]", catalogCardPaths(cHigh))
	}
	// pSemHigh 项目 0.8、hi.md 0.9 → 项目相关度=max=0.9 > pHybrid 0.8 > pProjOnly 0.7。
	if cHigh.MatchedFiles[0].MatchedBy != "semantic" || cHigh.MatchedFiles[0].AccessStatus != "direct" || cHigh.AccessSummary != "direct" {
		t.Errorf("pSemHigh matched file unexpected: %+v", cHigh.MatchedFiles[0])
	}
	if cHigh.MatchedFiles[0].Snippet != "高相似文件" {
		t.Errorf("semantic matched snippet=%q", cHigh.MatchedFiles[0].Snippet)
	}
	cHybrid := catalogCardByProject(t, page, pHybrid.ProjectID)
	if cHybrid == nil || fmt.Sprint(catalogCardPaths(cHybrid)) != "[a-both.md c-semonly.md]" {
		t.Errorf("pHybrid semantic matched=%v want [a-both.md c-semonly.md]", catalogCardPaths(cHybrid))
	}
	if mb := catalogCardMatchedBy(cHybrid); mb["a-both.md"] != "semantic" || mb["c-semonly.md"] != "semantic" {
		t.Errorf("pHybrid semantic matched_by=%v want all semantic", mb)
	}
	cProj := catalogCardByProject(t, page, pProjOnly.ProjectID)
	if cProj == nil || len(cProj.MatchedFiles) != 0 || cProj.AccessSummary != "direct" {
		t.Errorf("pProjOnly card unexpected: matched=%v summary=%q", cProj, cProj.AccessSummary)
	}
	// 其他模型/版本/错误维度/无嵌入/低相似均不出现。
	semText := catalogSearch(bobC, url.Values{"q": {"回款"}, "search_mode": {"semantic"}}).Text()
	for _, leak := range []string{"pLow", "pOtherModel", "pOtherVersion", "pWrongDim", "pNoEmbed"} {
		if strings.Contains(semText, `"`+leak+`"`) {
			t.Errorf("semantic search leaked/incorrectly matched %s", leak)
		}
	}

	// ================= hybrid 模式 =================
	callsBefore := h.Embedder.CallCount()
	page = catalogDecodeSearch(t, catalogSearch(bobC, url.Values{"q": {"回款"}, "search_mode": {"hybrid"}}))
	// ：摘要语义（项目 1.0 / 文件 0.8）权重高于摘要关键词（0.5）；pSemHigh/pProjOnly 排在仅关键词的 pKeywordOnly 前。
	wantHybridOrder := []string{"pHybrid", "pSemHigh", "pProjOnly", "pKeywordOnly"}
	if fmt.Sprint(catalogCardNames(page)) != fmt.Sprint(wantHybridOrder) {
		t.Fatalf("hybrid order=%v want %v", catalogCardNames(page), wantHybridOrder)
	}
	if h.Embedder.CallCount() != callsBefore+1 {
		t.Errorf("hybrid search must embed query once: calls=%d want %d", h.Embedder.CallCount(), callsBefore+1)
	}
	cHybrid = catalogCardByProject(t, page, pHybrid.ProjectID)
	if cHybrid == nil {
		t.Fatalf("pHybrid missing in hybrid")
	}
	// ：文件摘要向量（0.8）权重大于摘要关键词（0.5），故 c-semonly.md 排在仅关键词的 b-kwonly.md 前。
	if fmt.Sprint(catalogCardPaths(cHybrid)) != "[a-both.md c-semonly.md b-kwonly.md]" {
		t.Errorf("hybrid matched_files order=%v want RRF desc [a-both.md c-semonly.md b-kwonly.md]", catalogCardPaths(cHybrid))
	}
	mb := catalogCardMatchedBy(cHybrid)
	if mb["a-both.md"] != "both" || mb["b-kwonly.md"] != "keyword" || mb["c-semonly.md"] != "semantic" {
		t.Errorf("hybrid matched_by=%v want both/keyword/semantic", mb)
	}
	cKw := catalogCardByProject(t, page, pKeywordOnly.ProjectID)
	if cKw == nil || fmt.Sprint(catalogCardPaths(cKw)) != "[kw.md]" || catalogCardMatchedBy(cKw)["kw.md"] != "keyword" {
		t.Errorf("pKeywordOnly hybrid card unexpected: %+v", cKw)
	}
	cHigh = catalogCardByProject(t, page, pSemHigh.ProjectID)
	if cHigh == nil || fmt.Sprint(catalogCardPaths(cHigh)) != "[hi.md]" || catalogCardMatchedBy(cHigh)["hi.md"] != "semantic" {
		t.Errorf("pSemHigh hybrid card unexpected: %+v", cHigh)
	}
	cProj = catalogCardByProject(t, page, pProjOnly.ProjectID)
	if cProj == nil || len(cProj.MatchedFiles) != 0 {
		t.Errorf("pProjOnly hybrid card unexpected: %+v", cProj)
	}

	// ================= keyword 模式（同一数据集）：只 keyword 命中 =================
	callsBefore = h.Embedder.CallCount()
	page = catalogDecodeSearch(t, catalogSearch(bobC, url.Values{"q": {"回款"}, "search_mode": {"keyword"}}))
	// relevant 均 1.0；updated_at 倒序：pHybrid(+40) > pKeywordOnly(+10)。
	if fmt.Sprint(catalogCardNames(page)) != "[pHybrid pKeywordOnly]" {
		t.Fatalf("keyword order=%v want [pHybrid pKeywordOnly]", catalogCardNames(page))
	}
	if h.Embedder.CallCount() != callsBefore {
		t.Errorf("keyword must not embed; calls=%d want %d", h.Embedder.CallCount(), callsBefore)
	}
	cHybrid = catalogCardByProject(t, page, pHybrid.ProjectID)
	if cHybrid == nil || fmt.Sprint(catalogCardPaths(cHybrid)) != "[a-both.md b-kwonly.md]" {
		t.Errorf("keyword pHybrid matched=%v want [a-both.md b-kwonly.md]", catalogCardPaths(cHybrid))
	}
	if mb := catalogCardMatchedBy(cHybrid); mb["a-both.md"] != "keyword" || mb["b-kwonly.md"] != "keyword" {
		t.Errorf("keyword matched_by=%v want keyword only", mb)
	}

	// ================= 语义阈值边界（Config.SemanticMinScore=0.5，>= 视为命中）=================
	hb := NewHarnessWithConfig(t, func(cfg *app.Config) { cfg.SemanticMinScore = 0.5 })
	aliceB := hb.SeedUser("alice", "Alice")
	connB, _ := hb.SeedConnector(aliceB.UserID)
	pBound := hb.SeedProject(SeedProjectSpec{ConnectorID: connB.ConnectorID, OwnerID: aliceB.UserID, Name: "pBoundary", Summary: "边界项目"})
	fEq := hb.SeedFile(SeedFileSpec{ProjectID: pBound.ProjectID, Path: "eq.md", Summary: "恰好阈值", Classification: "L1", Discoverability: "public"})
	fAbove := hb.SeedFile(SeedFileSpec{ProjectID: pBound.ProjectID, Path: "above.md", Summary: "高于阈值", Classification: "L1", Discoverability: "public"})
	fBelow := hb.SeedFile(SeedFileSpec{ProjectID: pBound.ProjectID, Path: "below.md", Summary: "低于阈值", Classification: "L1", Discoverability: "public"})
	hb.catalogSeedProjectEmbedding(pBound.ProjectID, "fake-model", "v1", []float32{0, 1})
	hb.catalogSeedFileEmbedding(fEq.FileID, "fake-model", "v1", []float32{0.5, float32(math.Sqrt(0.75))})
	hb.catalogSeedFileEmbedding(fAbove.FileID, "fake-model", "v1", []float32{0.6, 0.8})
	hb.catalogSeedFileEmbedding(fBelow.FileID, "fake-model", "v1", []float32{0.49, float32(math.Sqrt(1 - 0.49*0.49))})
	hb.Advance(time.Second)
	catalogSetQueryEmbed(hb, []float32{1, 0})
	aliceBC := hb.UserClient("alice")
	pageB := catalogDecodeSearch(t, catalogSearch(aliceBC, url.Values{"q": {"边界"}, "search_mode": {"semantic"}}))
	if pageB.Total != 1 {
		t.Fatalf("boundary search total=%d want 1", pageB.Total)
	}
	cardB := catalogCardByProject(t, pageB, pBound.ProjectID)
	if cardB == nil || fmt.Sprint(catalogCardPaths(cardB)) != "[above.md eq.md]" {
		t.Errorf("boundary matched files=%v want [above.md eq.md] (>= threshold includes equality)", catalogCardPaths(cardB))
	}
}

// TestSearchAfterIngestAndPatch 验证接入写入的嵌入、patch 重嵌入与检索读取端到端一致。
func TestSearchAfterIngestAndPatch(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	h.SeedUser("bob", "Bob")
	conn, cred := h.SeedConnector(alice.UserID)
	aliceC := h.UserClient("alice")
	bobC := h.UserClient("bob")

	// 文本含“收入”→ [1,0]；否则 [0,1]。查询 q="收入" 也映射为 [1,0]。
	h.Embedder.SetEmbedFunc(func(ctx context.Context, texts []string) (app.EmbedResult, error) {
		vecs := make([][]float32, len(texts))
		for i, text := range texts {
			if strings.Contains(text, "收入") {
				vecs[i] = []float32{1, 0}
			} else {
				vecs[i] = []float32{0, 1}
			}
		}
		return app.EmbedResult{ModelID: "fake-model", ModelVersion: "v1", Dimension: 2, Vectors: vecs}, nil
	})

	m := catalogManifest(t, "端到端项目", "收入周报", []string{"财务"}, []map[string]any{
		catalogFile("a.md", "收入明细", "L1"),
	})
	r := catalogMustIngest(t, aliceC, cred, m, "created")
	proj := h.catalogProjectByKey(conn.ConnectorID, "端到端项目")
	if proj == nil || proj.ProjectID != r.ProjectID {
		t.Fatalf("project not created")
	}

	// 接入后：hybrid 检索 q="收入" → 项目与文件都 keyword + semantic 命中（both）。
	page := catalogDecodeSearch(t, catalogSearch(bobC, url.Values{"q": {"收入"}, "search_mode": {"hybrid"}}))
	if fmt.Sprint(catalogCardNames(page)) != "[端到端项目]" {
		t.Fatalf("search after ingest names=%v want [端到端项目]", catalogCardNames(page))
	}
	card := catalogCardByProject(t, page, proj.ProjectID)
	if card == nil || fmt.Sprint(catalogCardPaths(card)) != "[a.md]" {
		t.Fatalf("matched files=%v want [a.md]", catalogCardPaths(card))
	}
	if card.MatchedFiles[0].MatchedBy != "both" {
		t.Errorf("matched_by=%q want both (keyword and semantic)", card.MatchedFiles[0].MatchedBy)
	}
	if card.AccessSummary != "direct" {
		t.Errorf("access_summary=%q want direct", card.AccessSummary)
	}

	// patch 项目与文件摘要为不含“收入”的文本 → 重嵌入为 [0,1]。
	pid := proj.ProjectID.String()
	aliceC.PostJSON("/api/v1/projects/update?project_id="+pid, map[string]any{"project_summary": "项目计划"}).ExpectStatus(t, 200)
	f := h.catalogFileByPath(proj.ProjectID, "a.md")
	aliceC.PostJSON("/api/v1/files/update?file_id="+f.FileID.String(), map[string]any{"summary": "项目计划明细"}).ExpectStatus(t, 200)

	// semantic 与 keyword 均不再命中“收入”；无 q 仍返回项目。
	page = catalogDecodeSearch(t, catalogSearch(bobC, url.Values{"q": {"收入"}, "search_mode": {"semantic"}}))
	if page.Total != 0 {
		t.Errorf("semantic search after patch total=%d want 0", page.Total)
	}
	page = catalogDecodeSearch(t, catalogSearch(bobC, url.Values{"q": {"收入"}, "search_mode": {"keyword"}}))
	if page.Total != 0 {
		t.Errorf("keyword search after patch total=%d want 0", page.Total)
	}
	page = catalogDecodeSearch(t, catalogSearch(bobC, url.Values{}))
	if page.Total != 1 || catalogCardNames(page)[0] != "端到端项目" {
		t.Errorf("no-q search after patch unexpected: %v", catalogCardNames(page))
	}

	// patch 摘要回“收入”文本 → 重嵌入后可再次语义/关键词命中。
	aliceC.PostJSON("/api/v1/projects/update?project_id="+pid, map[string]any{"project_summary": "收入周报"}).ExpectStatus(t, 200)
	aliceC.PostJSON("/api/v1/files/update?file_id="+f.FileID.String(), map[string]any{"summary": "收入明细"}).ExpectStatus(t, 200)
	page = catalogDecodeSearch(t, catalogSearch(bobC, url.Values{"q": {"收入"}, "search_mode": {"semantic"}}))
	if page.Total != 1 {
		t.Fatalf("semantic search after re-patch total=%d want 1", page.Total)
	}
	card = catalogCardByProject(t, page, proj.ProjectID)
	if card == nil || fmt.Sprint(catalogCardPaths(card)) != "[a.md]" || card.MatchedFiles[0].MatchedBy != "semantic" {
		t.Errorf("semantic card after re-patch unexpected: %+v", card)
	}

	// patch 项目 hidden → bob 检索不再出现；owner 仍可见。
	aliceC.PostJSON("/api/v1/projects/update?project_id="+pid, map[string]any{"discoverability": "hidden"}).ExpectStatus(t, 200)
	if pg := catalogDecodeSearch(t, catalogSearch(bobC, url.Values{})); pg.Total != 0 {
		t.Errorf("hidden project still visible to bob in search: %v", catalogCardNames(pg))
	}
	if pg := catalogDecodeSearch(t, catalogSearch(aliceC, url.Values{})); pg.Total != 1 {
		t.Errorf("hidden project not visible to owner in search: total=%d", pg.Total)
	}
}

// TestSearchKeywordMatchesProjectNameAndTags 验证项目名称与标签参与关键词检索
// （与项目向量文本口径一致：名称+标签+摘要）；仅项目文本命中时 matched_files 为空。
func TestSearchKeywordMatchesProjectNameAndTags(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	h.SeedUser("bob", "Bob")
	conn, _ := h.SeedConnector(alice.UserID)
	base := h.Now().Add(-100 * time.Second)

	// 摘要不含“招聘”，名称与标签含“招聘”；摘要含“面试”，文件摘要含“面试”。
	p := h.SeedProject(SeedProjectSpec{
		ConnectorID: conn.ConnectorID, OwnerID: alice.UserID,
		Name: "招聘面试题库", Summary: "各岗位结构化题库、评估表与录用建议模板", Tags: []string{"招聘", "面试", "人才"},
		UpdatedAt: base.Add(10 * time.Second),
	})
	f := h.SeedFile(SeedFileSpec{ProjectID: p.ProjectID, Path: "面试/题库.md", Summary: "结构化面试题与评分要点", Classification: "L1", Discoverability: "public"})

	bobC := h.UserClient("bob")

	// “招聘”仅在项目名称/标签中 → 应命中项目，matched_files 为空。
	page := catalogDecodeSearch(t, catalogSearch(bobC, url.Values{"q": {"招聘"}, "search_mode": {"keyword"}}))
	if fmt.Sprint(catalogCardNames(page)) != "[招聘面试题库]" {
		t.Fatalf("keyword 招聘 should match project name/tag; got %v", catalogCardNames(page))
	}
	card := catalogCardByProject(t, page, p.ProjectID)
	if card == nil || len(card.MatchedFiles) != 0 {
		t.Errorf("project-name/tag-only match must return empty matched_files; got %+v", card)
	}

	// “面试”同时命中项目与文件摘要 → matched_files 含文件，matched_by=keyword。
	page = catalogDecodeSearch(t, catalogSearch(bobC, url.Values{"q": {"面试"}, "search_mode": {"keyword"}}))
	card = catalogCardByProject(t, page, p.ProjectID)
	if card == nil || fmt.Sprint(catalogCardPaths(card)) != "[面试/题库.md]" || card.MatchedFiles[0].MatchedBy != "keyword" {
		t.Errorf("keyword 面试 matched files unexpected: %+v", card)
	}
	_ = f
}
