package center

import (
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/model"
	"github.com/original-coding/feedstock/src/core/search"
)

// 本文件覆盖 检索端点 POST /search：无 q 排序/分页/过滤、keyword/semantic/hybrid、
// matched_by/snippet、access_summary、hidden 不泄露、owner/admin 例外、参数校验与审计。

// catalogSearch 发送检索请求。
func catalogSearch(c *Client, q url.Values) *Result {
	return c.Do("POST", "/api/v1/search?"+q.Encode(), nil, nil)
}

// catalogDecodeSearch 断言 200 并解码 SearchPage。
func catalogDecodeSearch(t *testing.T, res *Result) search.Page {
	t.Helper()
	res.ExpectStatus(t, 200)
	var page search.Page
	res.Decode(t, &page)
	if page.SchemaVersion != "1" {
		t.Errorf("search schema_version=%q want 1", page.SchemaVersion)
	}
	return page
}

func catalogCardNames(page search.Page) []string {
	out := make([]string, 0, len(page.Items))
	for _, c := range page.Items {
		out = append(out, c.ProjectName)
	}
	return out
}

func catalogCardByProject(t *testing.T, page search.Page, projectID uuid.UUID) *search.ProjectCard {
	t.Helper()
	for i := range page.Items {
		if page.Items[i].ProjectID == projectID {
			return &page.Items[i]
		}
	}
	return nil
}

func catalogCardPaths(card *search.ProjectCard) []string {
	out := make([]string, 0, len(card.MatchedFiles))
	for _, f := range card.MatchedFiles {
		out = append(out, f.Path)
	}
	return out
}

func catalogCardFileStatuses(card *search.ProjectCard) map[string]string {
	out := map[string]string{}
	for _, f := range card.MatchedFiles {
		out[f.Path] = f.AccessStatus
	}
	return out
}

func catalogCardMatchedBy(card *search.ProjectCard) map[string]string {
	out := map[string]string{}
	for _, f := range card.MatchedFiles {
		out[f.Path] = f.MatchedBy
	}
	return out
}

func TestSearchNoQuerySortingPaginationFilters(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	bob := h.SeedUser("bob", "Bob")
	carol := h.SeedUser("carol", "Carol")
	conn1, _ := h.SeedConnector(alice.UserID)
	conn2, _ := h.SeedConnector(alice.UserID)
	base := h.Now().Add(-100 * time.Second)

	mk := func(connID uuid.UUID, name string, tags []string, disc string, updated time.Time) model.Project {
		return h.SeedProject(SeedProjectSpec{ConnectorID: connID, OwnerID: alice.UserID, Name: name, Summary: name + " 摘要", Tags: tags, Discoverability: disc, UpdatedAt: updated})
	}
	pA := mk(conn1.ConnectorID, "pA", []string{"x", "y"}, "public", base.Add(10*time.Second))
	pB := mk(conn1.ConnectorID, "pB", []string{"y"}, "public", base.Add(20*time.Second))
	pC := mk(conn2.ConnectorID, "pC", []string{"x", "x"}, "public", base.Add(25*time.Second))
	pD := mk(conn1.ConnectorID, "pD", []string{"x"}, "public", base.Add(25*time.Second))
	pR := mk(conn1.ConnectorID, "pR", []string{"x"}, "restricted", base.Add(30*time.Second))
	pH := mk(conn1.ConnectorID, "pH", []string{}, "hidden", base.Add(40*time.Second))
	pAH := mk(conn1.ConnectorID, "pAH", []string{}, "public", base.Add(5*time.Second))
	pE := mk(conn1.ConnectorID, "pE", []string{}, "public", base.Add(1*time.Second))

	seedFile := func(p model.Project, path, class, disc string) model.File {
		return h.SeedFile(SeedFileSpec{ProjectID: p.ProjectID, Path: path, Summary: path + " 摘要", Classification: class, Discoverability: disc})
	}
	a1 := seedFile(pA, "docs/a1.md", "L1", "public")
	a2 := seedFile(pA, "docs/a2.md", "L2", "public")
	b1 := seedFile(pB, "docs/b1.md", "L2", "public")
	bh := seedFile(pB, "hidden/bh.md", "L1", "hidden")
	_ = seedFile(pC, "c1.md", "L1", "public")
	d1 := seedFile(pD, "d1.md", "L1", "public")
	d2 := seedFile(pD, "d2.md", "L2", "public")
	_ = seedFile(pR, "r1.md", "L1", "public")
	_ = seedFile(pR, "rh.md", "L1", "hidden")
	_ = seedFile(pH, "h1.md", "L1", "public")
	_ = seedFile(pAH, "ah1.md", "L1", "hidden")
	absent := false
	_ = h.SeedFile(SeedFileSpec{ProjectID: pE.ProjectID, Path: "e.md", Summary: "已移除", Classification: "L1", Discoverability: "public", Present: &absent})
	_ = a1

	// bob：a2 有效 fetch_raw（granted）；b1 待审批 fetch_raw（pending）。
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: bob.UserID, Action: "fetch_raw", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: pA.ProjectID, FileID: &a2.FileID}}})
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: bob.UserID, Action: "fetch_raw", State: "pending",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: pB.ProjectID, FileID: &b1.FileID}}})
	// carol：pR 项目级 view 授权。
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: carol.UserID, Action: "view", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: pR.ProjectID}}})
	_ = bh
	_ = d1
	_ = d2

	h.TouchConnector(conn1.ConnectorID, h.Now())
	h.TouchConnector(conn2.ConnectorID, h.Now())

	aliceC := h.UserClient("alice")
	bobC := h.UserClient("bob")
	carolC := h.UserClient("carol")

	// ================= bob 无 q：只返回有可见文件的可见项目，updated_at 倒序、project_id 升序 =================
	res := catalogSearch(bobC, url.Values{})
	page := catalogDecodeSearch(t, res)
	if page.Page != 1 || page.PageSize != 20 || page.Total != 4 || len(page.Items) != 4 {
		t.Fatalf("bob search page meta unexpected: page=%d page_size=%d total=%d items=%d", page.Page, page.PageSize, page.Total, len(page.Items))
	}
	// pC/pD 同 updated_at，按 project_id 升序。
	tie := []uuid.UUID{pC.ProjectID, pD.ProjectID}
	sort.Slice(tie, func(i, j int) bool { return tie[i].String() < tie[j].String() })
	tieNames := map[uuid.UUID]string{pC.ProjectID: "pC", pD.ProjectID: "pD"}
	wantOrder := []string{tieNames[tie[0]], tieNames[tie[1]], "pB", "pA"}
	if fmt.Sprint(catalogCardNames(page)) != fmt.Sprint(wantOrder) {
		t.Errorf("bob no-q order=%v want %v", catalogCardNames(page), wantOrder)
	}

	// 项目卡片字段与 access_summary。
	cardA := catalogCardByProject(t, page, pA.ProjectID)
	if cardA == nil {
		t.Fatalf("pA not in bob results")
	}
	if cardA.AccessSummary != "direct" || len(cardA.MatchedFiles) != 0 {
		t.Errorf("pA summary/matched unexpected: summary=%q matched=%v", cardA.AccessSummary, catalogCardPaths(cardA))
	}
	if cardA.ProjectSummary != "pA 摘要" || fmt.Sprint(cardA.Tags) != "[x y]" || cardA.ProjectMaxClassification != "L2" {
		t.Errorf("pA card fields mismatch: %+v", cardA)
	}
	if cardA.Owner.UserID != alice.UserID || cardA.Owner.DisplayName != "Alice" || cardA.ConnectorID != conn1.ConnectorID || !cardA.ConnectorOnline {
		t.Errorf("pA card owner/connector mismatch: %+v", cardA)
	}
	if !cardA.UpdatedAt.Equal(base.Add(10 * time.Second)) {
		t.Errorf("pA updated_at=%v want %v", cardA.UpdatedAt, base.Add(10*time.Second))
	}
	if cardB := catalogCardByProject(t, page, pB.ProjectID); cardB == nil || cardB.AccessSummary != "requestable" {
		t.Errorf("pB access_summary=%v want requestable (pending not accessible)", cardB)
	}
	if cardC := catalogCardByProject(t, page, pC.ProjectID); cardC == nil || cardC.AccessSummary != "direct" {
		t.Errorf("pC access_summary=%v want direct", cardC)
	}
	if cardD := catalogCardByProject(t, page, pD.ProjectID); cardD == nil || cardD.AccessSummary != "partial" {
		t.Errorf("pD access_summary=%v want partial", cardD)
	}

	// 无 q：matched_files 为 []、不返回 matched_by；字段严格符合 schema。
	var raw struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(res.Body, &raw); err != nil {
		t.Fatalf("decode raw search page: %v", err)
	}
	catalogAssertKeys(t, res.Body, "schema_version", "items", "page", "page_size", "total")
	catalogAssertKeys(t, raw.Items[0],
		"project_id", "connector_id", "connector_online", "connector_owner", "project_name", "project_summary", "tags",
		"project_max_classification", "owner", "updated_at", "matched_files", "access_summary")
	if strings.Contains(res.Text(), `"matched_by"`) {
		t.Errorf("no-q response must not include matched_by: %s", res.Text())
	}
	if strings.Contains(res.Text(), `"snippet"`) {
		t.Errorf("no-q response must not include snippet: %s", res.Text())
	}
	if !strings.Contains(res.Text(), `"matched_files":[]`) {
		t.Errorf("no-q matched_files must be []: %s", res.Text())
	}

	// accepted; matched_files 不返回 hidden/absent（pB 的 hidden 文件不在卡片）。
	if strings.Contains(res.Text(), "hidden/bh.md") || strings.Contains(res.Text(), "ah1.md") {
		t.Errorf("bob no-q response leaked hidden file paths")
	}

	// ================= 分页 =================
	p1 := catalogDecodeSearch(t, catalogSearch(bobC, url.Values{"page": {"1"}, "page_size": {"2"}}))
	if p1.Total != 4 || len(p1.Items) != 2 || p1.Page != 1 || p1.PageSize != 2 {
		t.Errorf("page1 meta unexpected: %+v", p1)
	}
	if fmt.Sprint(catalogCardNames(p1)) != fmt.Sprint(wantOrder[:2]) {
		t.Errorf("page1 names=%v want %v", catalogCardNames(p1), wantOrder[:2])
	}
	p2 := catalogDecodeSearch(t, catalogSearch(bobC, url.Values{"page": {"2"}, "page_size": {"2"}}))
	if p2.Total != 4 || len(p2.Items) != 2 || p2.Page != 2 {
		t.Errorf("page2 meta unexpected: %+v", p2)
	}
	if fmt.Sprint(catalogCardNames(p2)) != fmt.Sprint(wantOrder[2:]) {
		t.Errorf("page2 names=%v want %v", catalogCardNames(p2), wantOrder[2:])
	}
	p3 := catalogDecodeSearch(t, catalogSearch(bobC, url.Values{"page": {"3"}, "page_size": {"2"}}))
	if p3.Total != 4 || p3.Items == nil || len(p3.Items) != 0 {
		t.Errorf("page3 must be empty non-nil items: %+v", p3)
	}
	if !strings.Contains(catalogSearch(bobC, url.Values{"page": {"3"}, "page_size": {"2"}}).Text(), `"items":[]`) {
		t.Errorf("empty page items must serialize as []")
	}

	// ================= 精确过滤（AND；在可见性之后）=================
	type filterCase struct {
		name string
		q    url.Values
		want []string // 项目名集合；nil 表示空结果
		// skip 用于不校验顺序的场景
	}
	// 辅助：把项目名转成 uuid 集合比较（顺序按 updated_at 规则）。
	names := []string{}
	checkSet := func(t *testing.T, c *Client, q url.Values, want ...string) search.Page {
		t.Helper()
		pg := catalogDecodeSearch(t, catalogSearch(c, q))
		got := catalogCardNames(pg)
		wantCopy := append([]string(nil), want...)
		sort.Strings(got)
		sort.Strings(wantCopy)
		if fmt.Sprint(got) != fmt.Sprint(wantCopy) {
			t.Errorf("search %v: got %v want %v", q, catalogCardNames(pg), want)
		}
		return pg
	}
	_ = filterCase{}
	_ = names

	// connector_id
	pg := checkSet(t, bobC, url.Values{"connector_id": {conn2.ConnectorID.String()}}, "pC")
	if pg.Total != 1 {
		t.Errorf("connector filter total=%d want 1", pg.Total)
	}
	checkSet(t, bobC, url.Values{"connector_id": {conn1.ConnectorID.String()}}, "pA", "pB", "pD")

	// tag（含重复计数）
	checkSet(t, bobC, url.Values{"tag": {"x"}}, "pA", "pC", "pD")
	checkSet(t, bobC, url.Values{"tag": {"y"}}, "pA", "pB")
	checkSet(t, bobC, url.Values{"tag": {"x", "y"}}, "pA")
	checkSet(t, bobC, url.Values{"tag": {"x", "x"}}, "pC")
	checkSet(t, bobC, url.Values{"tag": {"x", "x", "x"}})

	// classification（存在一个可见文件该密级）
	checkSet(t, bobC, url.Values{"classification": {"L1"}}, "pA", "pC", "pD") // pB 的 L1 文件 hidden
	checkSet(t, bobC, url.Values{"classification": {"L2"}}, "pA", "pB", "pD")
	// pE 只有已移除文件 → 没有可见文件，不满足 classification 过滤；owner 的 pAH hidden L1 算可见。
	checkSet(t, aliceC, url.Values{"classification": {"L1"}}, "pA", "pB", "pC", "pD", "pR", "pH", "pAH")

	// project_name 精确
	checkSet(t, bobC, url.Values{"project_name": {"pC"}}, "pC")
	checkSet(t, bobC, url.Values{"project_name": {"P"}})
	checkSet(t, bobC, url.Values{"project_name": {"pC "}})

	// path 为可见文件路径子串（大小写敏感）
	checkSet(t, bobC, url.Values{"path": {"docs/a"}}, "pA")
	checkSet(t, bobC, url.Values{"path": {"A"}})
	checkSet(t, bobC, url.Values{"path": {"bh"}}) // hidden 文件路径不参与
	checkSet(t, aliceC, url.Values{"path": {"bh"}}, "pB")
	checkSet(t, bobC, url.Values{"path": {"c1"}}, "pC")

	// updated_from/to 闭区间
	checkSet(t, bobC, url.Values{"updated_from": {base.Add(20 * time.Second).Format(time.RFC3339)}}, "pB", "pC", "pD")
	checkSet(t, bobC, url.Values{"updated_to": {base.Add(20 * time.Second).Format(time.RFC3339)}}, "pA", "pB")
	checkSet(t, bobC, url.Values{
		"updated_from": {base.Add(20 * time.Second).Format(time.RFC3339)},
		"updated_to":   {base.Add(20 * time.Second).Format(time.RFC3339)},
	}, "pB")

	// access_status（无 q：考虑可见文件）
	checkSet(t, bobC, url.Values{"access_status": {"direct"}}, "pA", "pC", "pD")
	checkSet(t, bobC, url.Values{"access_status": {"granted"}}, "pA")
	checkSet(t, bobC, url.Values{"access_status": {"pending"}}, "pB")
	checkSet(t, bobC, url.Values{"access_status": {"requestable"}}, "pD")
	checkSet(t, bobC, url.Values{"access_status": {"owner"}})
	// pE 无可考虑文件 → 不满足 access_status 过滤。
	checkSet(t, aliceC, url.Values{"access_status": {"owner"}}, "pA", "pB", "pC", "pD", "pR", "pH", "pAH")

	// AND 组合
	checkSet(t, bobC, url.Values{
		"connector_id":   {conn1.ConnectorID.String()},
		"tag":            {"x"},
		"classification": {"L1"},
		"access_status":  {"direct"},
	}, "pA", "pD")
	checkSet(t, bobC, url.Values{
		"connector_id":   {conn1.ConnectorID.String()},
		"tag":            {"x"},
		"classification": {"L1"},
		"access_status":  {"direct"},
		"project_name":   {"pA"},
	}, "pA")
	checkSet(t, bobC, url.Values{"connector_id": {conn2.ConnectorID.String()}, "tag": {"y"}})

	// ================= 可见性：hidden / restricted / 无可见文件 / owner-admin 例外 =================
	if c := catalogCardByProject(t, page, pR.ProjectID); c != nil {
		t.Errorf("bob must not see restricted project pR")
	}
	if c := catalogCardByProject(t, page, pH.ProjectID); c != nil {
		t.Errorf("bob must not see hidden project pH")
	}
	if c := catalogCardByProject(t, page, pAH.ProjectID); c != nil {
		t.Errorf("bob must not see project with no visible files pAH")
	}
	if c := catalogCardByProject(t, page, pE.ProjectID); c != nil {
		t.Errorf("bob must not see project with all files removed pE")
	}

	// carol：restricted 项目通过项目级 view 授权可见，hidden 文件仍不出现；pH 仍不可见。
	carolPage := catalogDecodeSearch(t, catalogSearch(carolC, url.Values{}))
	carolNames := catalogCardNames(carolPage)
	sort.Strings(carolNames)
	if fmt.Sprint(carolNames) != fmt.Sprint([]string{"pA", "pB", "pC", "pD", "pR"}) {
		t.Errorf("carol visible projects=%v want [pA pB pC pD pR]", carolNames)
	}
	if cR := catalogCardByProject(t, carolPage, pR.ProjectID); cR == nil || cR.AccessSummary != "direct" || len(cR.MatchedFiles) != 0 {
		t.Errorf("carol pR card unexpected: %+v", cR)
	}
	if strings.Contains(catalogSearch(carolC, url.Values{}).Text(), "rh.md") {
		t.Errorf("carol response leaked hidden file rh.md in restricted project")
	}

	// alice（owner）：可见全部含 hidden 项目与已清空项目；connector_online 反映心跳。
	alicePage := catalogDecodeSearch(t, catalogSearch(aliceC, url.Values{}))
	if alicePage.Total != 8 {
		t.Errorf("alice total=%d want 8 (all projects incl hidden/empty)", alicePage.Total)
	}
	aliceNames := catalogCardNames(alicePage)
	// pH(+40) > pR(+30) > pC/pD(+25 tie) > pB(+20) > pA(+10) > pAH(+5) > pE(+1)
	if len(aliceNames) != 8 || aliceNames[0] != "pH" || aliceNames[1] != "pR" || aliceNames[len(aliceNames)-2] != "pAH" || aliceNames[len(aliceNames)-1] != "pE" {
		t.Errorf("alice order unexpected: %v", aliceNames)
	}
	if cE := catalogCardByProject(t, alicePage, pE.ProjectID); cE == nil || cE.AccessSummary != "requestable" || len(cE.MatchedFiles) != 0 {
		t.Errorf("owner cleared project card unexpected: %+v", cE)
	}
	if cAH := catalogCardByProject(t, alicePage, pAH.ProjectID); cAH == nil || cAH.AccessSummary != "direct" {
		t.Errorf("owner all-hidden project card unexpected: %+v", cAH)
	}
	if cH := catalogCardByProject(t, alicePage, pH.ProjectID); cH == nil || cH.AccessSummary != "direct" {
		t.Errorf("owner hidden project card unexpected: %+v", cH)
	}

	// admin（非 owner）：可见 hidden 项目与 hidden 文件（与 owner 相同的项目集合）。
	adminC := h.AdminClient()
	adminPage := catalogDecodeSearch(t, catalogSearch(adminC, url.Values{}))
	if adminPage.Total != 8 {
		t.Errorf("admin total=%d want 8", adminPage.Total)
	}

	// 连接器离线：推进 61s 后 connector_online=false。
	h.Advance(61 * time.Second)
	offlinePage := catalogDecodeSearch(t, catalogSearch(bobC, url.Values{}))
	for _, c := range offlinePage.Items {
		if c.ConnectorOnline {
			t.Errorf("project %s connector_online=true after 61s offline boundary", c.ProjectName)
		}
	}
}

// 关键词/语义/hybrid 测试见后续文件（search_modes_test.go）与参数校验（search_validation_test.go）。
var _ = app.ErrEmbeddingUnavailable
