package center

import (
	"fmt"
	"net/url"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/model"
	"github.com/original-coding/feedstock/src/core/search"
)

// 本文件覆盖混合检索词法与融合优化（任务 08）的 HTTP 集成行为：
// 全半角/大小写/标点/空白归一化、中文无空格与多 token 名称/标签/路径匹配、摘要关键词
// CJK 二元 n-gram 覆盖与 BM25 打分、标签反向包含边界、长查询负例抑制与稳定排序。
// 响应 schema、matched_by、access_summary、分页与过滤语义保持不变。

func seedLexicalCorpus(t *testing.T, h *Harness, alice model.User) (interview, rd, weekly, faq, finance, hidden projectRef) {
	t.Helper()
	conn, _ := h.SeedConnector(alice.UserID)
	base := h.Now().Add(-100 * time.Second)

	mk := func(name, summary string, tags []string, disc string, updated time.Time) projectRef {
		p := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID,
			Name: name, Summary: summary, Tags: tags, Discoverability: disc, UpdatedAt: updated})
		return projectRef{ID: p.ProjectID, Name: name, ConnectorID: conn.ConnectorID}
	}
	addFile := func(p projectRef, path, summary string) {
		h.SeedFile(SeedFileSpec{ProjectID: p.ID, Path: path, Summary: summary, Classification: "L1", Discoverability: "public"})
	}

	interview = mk("招聘面试题库", "各岗位结构化评估与录用建议模板", []string{"招聘", "面试", "人才"}, "public", base.Add(50*time.Second))
	addFile(interview, "面试/题库.md", "产品、运营、研发岗位结构化面试题库与评分要点")

	rd = mk("研发知识库", "研发编码规范、评审流程、上线检查清单与工程实践模板", []string{"研发", "规范", "流程", "模板"}, "public", base.Add(40*time.Second))
	addFile(rd, "规范/编码规范.md", "研发编码规范、目录约定与代码评审要求")
	addFile(rd, "模板/上线检查单.md", "上线前检查清单与回滚预案模板")

	weekly = mk("运营周会", "公司级运营管理周会材料，覆盖收入回款、项目进度与人员安排", []string{"运营", "周会", "收入", "项目", "人员"}, "public", base.Add(30*time.Second))
	addFile(weekly, "收入/周报.md", "本周收入与回款周报，含重点客户回款进度与异常说明")

	faq = mk("客服常见问题", "客服高频问题、标准应答口径与客诉升级流程", []string{"客服", "FAQ", "流程"}, "public", base.Add(20*time.Second))
	addFile(faq, "客服/FAQ.md", "常见客服问题与标准应答口径，含账号、订单与发票场景")

	finance = mk("财务报销指南", "差旅、招待与日常报销流程指引及常见问题说明", []string{"财务", "报销", "流程"}, "public", base.Add(10*time.Second))
	addFile(finance, "财务/常见问题.md", "报销常见问题与票据要求说明")

	hidden = mk("隐藏FAQ", "隐藏的收入回款与招聘面试资料", []string{"FAQ", "招聘", "收入"}, "hidden", base.Add(60*time.Second))
	addFile(hidden, "hidden/FAQ.md", "隐藏招聘面试题库与回款明细")
	return
}

// projectRef 只保存测试断言需要的项目标识。
type projectRef struct {
	ID          uuid.UUID
	Name        string
	ConnectorID uuid.UUID
}

func TestSearchLexicalNormalizationAndMultiToken(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	h.SeedUser("bob", "Bob")
	interview, rd, weekly, faq, _, hidden := seedLexicalCorpus(t, h, alice)
	bobC := h.UserClient("bob")

	searchKeyword := func(q string) search.Page {
		t.Helper()
		return recallSearch(t, bobC, url.Values{"q": {q}, "search_mode": {"keyword"}})
	}
	names := func(page search.Page) []string { return catalogCardNames(page) }

	// 多 token 名称/标签全包含：空格与标点都不能割裂“招聘 面试”。
	for _, q := range []string{"招聘 面试", "招聘、面试"} {
		page := searchKeyword(q)
		if got := fmt.Sprint(names(page)); got != "[招聘面试题库]" {
			t.Errorf("q=%q names=%v want [招聘面试题库]", q, got)
		}
		card := catalogCardByProject(t, page, interview.ID)
		if card == nil || len(card.MatchedFiles) != 0 {
			t.Errorf("q=%q project-level multi-token hit must allow empty matched_files: %+v", q, card)
		}
	}

	// 多 token 有未覆盖项时不命中（避免“招聘”与“财务”被拆开后各自命中）。
	if page := searchKeyword("招聘 财务"); page.Total != 0 {
		t.Errorf("multi-token all-containment violated: %v", names(page))
	}

	// 中文无空格 + 标点/空格：编码 规范 命中路径、项目摘要与文件摘要。
	for _, q := range []string{"编码 规范", "规范 编码"} {
		page := searchKeyword(q)
		if got := fmt.Sprint(names(page)); got != "[研发知识库]" {
			t.Errorf("q=%q names=%v want [研发知识库]", q, got)
		}
		card := catalogCardByProject(t, page, rd.ID)
		if card == nil || fmt.Sprint(catalogCardPaths(card)) != "[规范/编码规范.md]" {
			t.Errorf("q=%q matched_files=%v want [规范/编码规范.md]", q, catalogCardPaths(card))
		}
		if card != nil && card.MatchedFiles[0].MatchedBy != "keyword" {
			t.Errorf("q=%q matched_by=%q want keyword", q, card.MatchedFiles[0].MatchedBy)
		}
	}

	// 中文无空格命中斜杠路径与文件摘要（收入周报 → 收入/周报.md）。
	page := searchKeyword("收入周报")
	if got := fmt.Sprint(names(page)); got != "[运营周会]" {
		t.Errorf("收入周报 names=%v want [运营周会]", got)
	}
	card := catalogCardByProject(t, page, weekly.ID)
	if card == nil || fmt.Sprint(catalogCardPaths(card)) != "[收入/周报.md]" || card.MatchedFiles[0].MatchedBy != "keyword" {
		t.Errorf("收入周报 matched files unexpected: %+v", card)
	}
	if card != nil && card.AccessSummary != "direct" {
		t.Errorf("收入周报 access_summary=%q want direct", card.AccessSummary)
	}

	// 多 token 摘要全包含：收入 回款 命中项目与文件摘要。
	page = searchKeyword("收入 回款")
	if got := fmt.Sprint(names(page)); got != "[运营周会]" {
		t.Errorf("收入 回款 names=%v want [运营周会]", got)
	}
	card = catalogCardByProject(t, page, weekly.ID)
	if card == nil || fmt.Sprint(catalogCardPaths(card)) != "[收入/周报.md]" {
		t.Errorf("收入 回款 matched files=%v want [收入/周报.md]", catalogCardPaths(card))
	}

	// 全半角/大小写统一：全角 FAQ 经标签与路径命中客服常见问题。
	page = searchKeyword("ＦＡＱ")
	if got := fmt.Sprint(names(page)); got != "[客服常见问题]" {
		t.Errorf("全角 FAQ names=%v want [客服常见问题]", got)
	}
	card = catalogCardByProject(t, page, faq.ID)
	if card == nil || fmt.Sprint(catalogCardPaths(card)) != "[客服/FAQ.md]" || card.MatchedFiles[0].MatchedBy != "keyword" {
		t.Errorf("全角 FAQ matched files unexpected: %+v", card)
	}

	// 大小写混合与半角：faq 与 FAQ 等价。
	if got := fmt.Sprint(names(searchKeyword("faq"))); got != "[客服常见问题]" {
		t.Errorf("faq names=%v want [客服常见问题]", got)
	}

	// 隐藏项目不因词法/模糊匹配泄露。
	for _, q := range []string{"隐藏", "招聘", "收入 回款", "ＦＡＱ", "本周回款情况"} {
		pg := searchKeyword(q)
		if c := catalogCardByProject(t, pg, hidden.ID); c != nil {
			t.Errorf("q=%q leaked hidden project: %+v", q, c)
		}
		for _, n := range names(pg) {
			if n == "隐藏FAQ" {
				t.Errorf("q=%q leaked hidden project in names=%v", q, names(pg))
			}
		}
	}

	// keyword 模式不调用 embedding（包含模糊覆盖查询）。
	if calls := h.Embedder.CallCount(); calls != 0 {
		t.Errorf("keyword mode must not call embedding; calls=%d", calls)
	}
}

func TestSearchLexicalFuzzyCoverageAndNegativeSuppression(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	h.SeedUser("bob", "Bob")
	interview, _, weekly, _, finance, _ := seedLexicalCorpus(t, h, alice)
	bobC := h.UserClient("bob")

	searchKeyword := func(q string) search.Page {
		t.Helper()
		return recallSearch(t, bobC, url.Values{"q": {q}, "search_mode": {"keyword"}})
	}

	// 自然语言长查询：本周回款情况 → 本周收入与回款周报（文件摘要 CJK 二元组覆盖）。
	page := searchKeyword("本周回款情况")
	if fmt.Sprint(catalogCardNames(page)) != "[运营周会]" {
		t.Fatalf("本周回款情况 names=%v want [运营周会]", catalogCardNames(page))
	}
	card := catalogCardByProject(t, page, weekly.ID)
	if card == nil || fmt.Sprint(catalogCardPaths(card)) != "[收入/周报.md]" {
		t.Fatalf("本周回款情况 matched files=%v want [收入/周报.md]", catalogCardPaths(card))
	}
	if card.MatchedFiles[0].MatchedBy != "keyword" {
		t.Errorf("fuzzy file hit matched_by=%q want keyword", card.MatchedFiles[0].MatchedBy)
	}

	// 自然语言前缀+后缀覆盖：数据质量怎么检查 → 数据治理类摘要（此处用研发知识库无数据；改为财务常见问题场景）。
	// 用“差旅报销标准”验证多词覆盖：财务报销指南。
	page = searchKeyword("差旅报销标准")
	if card := catalogCardByProject(t, page, finance.ID); card == nil {
		t.Errorf("差旅报销标准 should match 财务报销指南; got %v", catalogCardNames(page))
	}

	// 负例抑制：仅共享“常见问题”后缀的财务报销指南不应被“客服常见问题”召回。
	page = searchKeyword("客服常见问题")
	if fmt.Sprint(catalogCardNames(page)) != "[客服常见问题]" {
		t.Errorf("客服常见问题 names=%v want [客服常见问题] only (no 财务报销指南)", catalogCardNames(page))
	}
	if c := catalogCardByProject(t, page, finance.ID); c != nil {
		t.Errorf("suffix-only fuzzy match leaked 财务报销指南: %+v", c)
	}

	// 无关查询不误召回（含较长自然语言与中英混合）。
	for _, q := range []string{"员工食堂菜单", "量子纠缠火星殖民xyz", "区块链挖矿指南", "员工数据看板"} {
		if page := searchKeyword(q); page.Total != 0 {
			t.Errorf("negative q=%q matched %v", q, catalogCardNames(page))
		}
	}

	// 空/空白/纯标点查询：空白等同无 q（仍然校验模式）；纯标点 keyword 无结果。
	blank := catalogDecodeSearch(t, catalogSearch(bobC, url.Values{"q": {"   "}, "search_mode": {"semantic"}}))
	if blank.Total != 5 {
		t.Errorf("blank q total=%d want 5 visible projects", blank.Total)
	}
	if page := searchKeyword("、、、"); page.Total != 0 {
		t.Errorf("punctuation-only q must match nothing: %v", catalogCardNames(page))
	}

	// access_status 过滤仍按 matched_files 判定：fuzzy 命中文件为 L1 public/direct。
	page = recallSearch(t, bobC, url.Values{"q": {"本周回款情况"}, "search_mode": {"keyword"}, "access_status": {"direct"}})
	if fmt.Sprint(catalogCardNames(page)) != "[运营周会]" {
		t.Errorf("access_status=direct names=%v want [运营周会]", catalogCardNames(page))
	}
	page = recallSearch(t, bobC, url.Values{"q": {"本周回款情况"}, "search_mode": {"keyword"}, "access_status": {"requestable"}})
	if page.Total != 0 {
		t.Errorf("access_status=requestable should exclude direct fuzzy file hit: %v", catalogCardNames(page))
	}

	// 长查询不通过标签反向包含命中；短关键词保留既有反向包含（招聘数据 → 招聘标签）。
	pTag := h.SeedProject(SeedProjectSpec{ConnectorID: interview.ConnectorID, OwnerID: alice.UserID,
		Name: "标签反向测试", Summary: "结构化评估模板", Tags: []string{"招聘"}, UpdatedAt: h.Now().Add(-200 * time.Second)})
	_ = h.SeedFile(SeedFileSpec{ProjectID: pTag.ProjectID, Path: "tag/a.md", Summary: "无关文件", Classification: "L1", Discoverability: "public"})

	short := searchKeyword("招聘数据")
	if c := catalogCardByProject(t, short, pTag.ProjectID); c == nil {
		t.Errorf("short keyword 招聘数据 should reverse-contain tag 招聘; got %v", catalogCardNames(short))
	}
	long := searchKeyword("招聘数据分析与可视化报告")
	if c := catalogCardByProject(t, long, pTag.ProjectID); c != nil {
		t.Errorf("long query must not reverse-contain tag 招聘: %+v", c)
	}
	if c := catalogCardByProject(t, long, weekly.ID); c != nil {
		t.Errorf("long query must not leak 运营周会: %+v", c)
	}
}

func TestSearchLexicalBM25OrderingAndStableSort(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	conn, _ := h.SeedConnector(alice.UserID)
	aliceC := h.UserClient("alice")
	base := h.Now().Add(-100 * time.Second)

	// 仅摘要关键词通道：pTwo 词频更高但更新时间更早；BM25 词频饱和应使其排在前面。
	pOne := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID,
		Name: "项目甲", Summary: "回款说明", UpdatedAt: base.Add(20 * time.Second)})
	pTwo := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID,
		Name: "项目乙", Summary: "回款回款说明", UpdatedAt: base.Add(10 * time.Second)})
	_ = h.SeedFile(SeedFileSpec{ProjectID: pOne.ProjectID, Path: "a.md", Summary: "无关文件", Classification: "L1", Discoverability: "public"})
	_ = h.SeedFile(SeedFileSpec{ProjectID: pTwo.ProjectID, Path: "b.md", Summary: "无关文件", Classification: "L1", Discoverability: "public"})

	page := recallSearch(t, aliceC, url.Values{"q": {"回款"}, "search_mode": {"keyword"}})
	if fmt.Sprint(catalogCardNames(page)) != "[项目乙 项目甲]" {
		t.Errorf("BM25 project order=%v want [项目乙 项目甲] (tf2 before tf1 despite older updated_at)", catalogCardNames(page))
	}

	// 文件级 BM25：更高词频文件排在前面，且 matched_files 顺序稳定（独立查询“对账”避免与项目排序互相影响）。
	pFiles := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID,
		Name: "项目丙", Summary: "无关摘要", UpdatedAt: base.Add(5 * time.Second)})
	fNew := h.SeedFile(SeedFileSpec{ProjectID: pFiles.ProjectID, Path: "docs/new.md", Summary: "对账说明", Classification: "L1", Discoverability: "public", UpdatedAt: base.Add(15 * time.Second)})
	fOld := h.SeedFile(SeedFileSpec{ProjectID: pFiles.ProjectID, Path: "docs/old.md", Summary: "对账对账", Classification: "L1", Discoverability: "public", UpdatedAt: base.Add(5 * time.Second)})
	_ = fNew
	_ = fOld
	page = recallSearch(t, aliceC, url.Values{"q": {"对账"}, "search_mode": {"keyword"}})
	card := catalogCardByProject(t, page, pFiles.ProjectID)
	if card == nil || fmt.Sprint(catalogCardPaths(card)) != "[docs/old.md docs/new.md]" {
		t.Errorf("BM25 file order=%v want [docs/old.md docs/new.md] (tf2 before newer tf1)", catalogCardPaths(card))
	}

	// 相同词频/相同更新时间：按 project_id 升序稳定，不随请求或 map 顺序变化。
	var same []projectRef
	for i := 0; i < 4; i++ {
		p := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID,
			Name: fmt.Sprintf("目标项目%d", i), Summary: "无关摘要", UpdatedAt: base.Add(30 * time.Second)})
		_ = h.SeedFile(SeedFileSpec{ProjectID: p.ProjectID, Path: fmt.Sprintf("target/%d.md", i), Summary: "无关文件", Classification: "L1", Discoverability: "public", UpdatedAt: base.Add(30 * time.Second)})
		same = append(same, projectRef{ID: p.ProjectID, Name: p.ProjectName})
	}
	sort.Slice(same, func(i, j int) bool { return same[i].ID.String() < same[j].ID.String() })
	want := "[" + same[0].Name + " " + same[1].Name + " " + same[2].Name + " " + same[3].Name + "]"
	var first string
	for i := 0; i < 5; i++ {
		pg := recallSearch(t, aliceC, url.Values{"q": {"目标"}, "search_mode": {"keyword"}})
		got := fmt.Sprint(catalogCardNames(pg))
		if got != want {
			t.Fatalf("stable tie order run %d=%v want %v", i, got, want)
		}
		if i == 0 {
			first = got
		} else if got != first {
			t.Fatalf("nondeterministic order: run %d=%v first=%v", i, got, first)
		}
	}
}
