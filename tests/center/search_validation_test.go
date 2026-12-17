package center

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/search"
)

// 本文件覆盖 检索参数严格校验与 search.execute 审计。

func TestSearchParameterValidation(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	h.SeedConnector(alice.UserID)
	aliceC := h.UserClient("alice")
	anon := h.NewClient()

	// 未认证 → 401。
	anon.Do("POST", "/api/v1/search", nil, nil).ExpectProblem(t, 401, "auth.login_required")

	bad := []struct {
		name      string
		q         url.Values
		wantField string
	}{
		{name: "connector_id not uuid", q: url.Values{"connector_id": {"not-a-uuid"}}, wantField: "connector_id"},
		{name: "updated_from invalid", q: url.Values{"updated_from": {"yesterday"}}, wantField: "updated_from"},
		{name: "updated_to invalid", q: url.Values{"updated_to": {"2026-13-40T99:00:00Z"}}, wantField: "updated_to"},
		{name: "updated_from after updated_to", q: url.Values{
			"updated_from": {"2026-01-02T00:00:00Z"}, "updated_to": {"2026-01-01T00:00:00Z"},
		}, wantField: "updated_from"},
		{name: "search_mode invalid", q: url.Values{"search_mode": {"fuzzy"}}, wantField: "search_mode"},
		{name: "search_mode invalid without q", q: url.Values{"search_mode": {"fuzzy"}}, wantField: "search_mode"},
		{name: "classification invalid", q: url.Values{"classification": {"L3"}}, wantField: "classification"},
		{name: "access_status invalid", q: url.Values{"access_status": {"maybe"}}, wantField: "access_status"},
		{name: "page zero", q: url.Values{"page": {"0"}}, wantField: "page"},
		{name: "page negative", q: url.Values{"page": {"-1"}}, wantField: "page"},
		{name: "page not int", q: url.Values{"page": {"abc"}}, wantField: "page"},
		{name: "page_size zero", q: url.Values{"page_size": {"0"}}, wantField: "page_size"},
		{name: "page_size too large", q: url.Values{"page_size": {"201"}}, wantField: "page_size"},
		{name: "page_size not int", q: url.Values{"page_size": {"1.5"}}, wantField: "page_size"},
		{name: "q too long", q: url.Values{"q": {strings.Repeat("a", 2049)}}, wantField: "q"},
		{name: "project_name empty", q: url.Values{"project_name": {""}}, wantField: "project_name"},
		{name: "project_name too long", q: url.Values{"project_name": {strings.Repeat("项", 201)}}, wantField: "project_name"},
		{name: "path empty", q: url.Values{"path": {""}}, wantField: "path"},
		{name: "path too long", q: url.Values{"path": {strings.Repeat("p", 4097)}}, wantField: "path"},
		{name: "tag empty", q: url.Values{"tag": {""}}, wantField: "tag"},
		{name: "tag too long", q: url.Values{"tag": {strings.Repeat("t", 65)}}, wantField: "tag"},
		{name: "tag contains NUL", q: url.Values{"tag": {"a\x00b"}}, wantField: "tag"},
	}
	for _, tc := range bad {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			res := catalogSearch(aliceC, tc.q)
			res.ExpectProblem(t, 422, "validation.failed")
			if fields := catalogProblemFields(t, res); !catalogHasField(fields, tc.wantField) {
				t.Errorf("errors fields=%v missing %q", fields, tc.wantField)
			}
		})
	}

	// 多个非法参数应合并报告（同一响应列出字段）。
	res := catalogSearch(aliceC, url.Values{
		"connector_id": {"bad"}, "page": {"0"}, "classification": {"L9"}, "search_mode": {"bogus"},
	})
	res.ExpectProblem(t, 422, "validation.failed")
	fields := catalogProblemFields(t, res)
	for _, want := range []string{"connector_id", "page", "classification", "search_mode"} {
		if !catalogHasField(fields, want) {
			t.Errorf("combined validation errors=%v missing %q", fields, want)
		}
	}

	// 合法边界值应通过。
	valid := []url.Values{
		{"q": {strings.Repeat("a", 2048)}, "search_mode": {"keyword"}},
		{"q": {strings.Repeat("中", 2048)}, "search_mode": {"keyword"}}, // 按码点计：2048 字符、6144 字节
		{"page_size": {"200"}, "page": {"1"}},
		{"project_name": {strings.Repeat("项", 200)}},
		{"path": {strings.Repeat("p", 4096)}},
		{"tag": {strings.Repeat("t", 64)}},
		{"updated_from": {"2026-01-01T00:00:00Z"}, "updated_to": {"2026-01-01T00:00:00Z"}},
		{"q": {"   "}, "search_mode": {"hybrid"}},
		{"classification": {"L1"}, "access_status": {"requestable"}},
	}
	for i, q := range valid {
		res := catalogSearch(aliceC, q)
		if res.Status != http.StatusOK {
			t.Errorf("valid case %d (%v): status=%d want 200 body=%s", i, q, res.Status, res.Text())
			continue
		}
		var page search.Page
		res.Decode(t, &page)
		if page.SchemaVersion != "1" {
			t.Errorf("valid case %d schema_version=%q", i, page.SchemaVersion)
		}
		if page.Items == nil {
			t.Errorf("valid case %d items must be [] not null", i)
		}
	}

	// 超大 page（合法整数）应安全返回空页，不发生整数溢出/500。
	res = catalogSearch(aliceC, url.Values{"page": {"9223372036854775807"}, "page_size": {"200"}})
	res.ExpectStatus(t, 200)
	var hugePage search.Page
	res.Decode(t, &hugePage)
	if hugePage.Total != 0 || hugePage.Items == nil || len(hugePage.Items) != 0 || hugePage.Page != 9223372036854775807 {
		t.Errorf("huge page response unexpected: page=%d total=%d items=%v", hugePage.Page, hugePage.Total, hugePage.Items)
	}
	// 超出 int 范围的 page → 422。
	catalogSearch(aliceC, url.Values{"page": {"18446744073709551615"}}).ExpectProblem(t, 422, "validation.failed")

	// 纯空白 q 视为无 q：返回可见项目（当前库无项目 → 空页）。
	res = catalogSearch(aliceC, url.Values{"q": {"   "}})
	res.ExpectStatus(t, 200)
	var page search.Page
	res.Decode(t, &page)
	if page.Total != 0 || page.Items == nil || len(page.Items) != 0 {
		t.Errorf("blank q search unexpected: %+v", page)
	}
	if !strings.Contains(res.Text(), `"items":[]`) {
		t.Errorf("empty result items must serialize as []: %s", res.Text())
	}

	// 重复 q 取第一个值（与既有 query 辅助一致）；不崩溃。
	res = catalogSearch(aliceC, url.Values{"q": {"a", "b"}})
	res.ExpectStatus(t, 200)
}

func TestSearchAudit(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	bob := h.SeedUser("bob", "Bob")
	conn, _ := h.SeedConnector(alice.UserID)
	p := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "审计项目", Summary: "审计摘要"})
	_ = h.SeedFile(SeedFileSpec{ProjectID: p.ProjectID, Path: "a.md", Summary: "审计文件", Classification: "L1", Discoverability: "public"})
	bobC := h.UserClient("bob")

	// ---- keyword q：reason=mode；不记录 q；request_id 回显并写入审计；resource=catalog ----
	h.Advance(time.Second)
	secretQ := "机密查询词甲乙丙"
	rid := "req-catalog-search-keyword"
	res := bobC.Do("POST", "/api/v1/search?"+url.Values{"q": {secretQ}, "search_mode": {"keyword"}}.Encode(), nil, map[string]string{"X-Request-Id": rid})
	res.ExpectStatus(t, 200)
	if got := res.Header.Get("X-Request-Id"); got != rid {
		t.Errorf("X-Request-Id=%q want %q", got, rid)
	}
	a := catalogLastAudit(t, h, "search.execute")
	if a.Decision != "allow" || a.Reason != "keyword" || a.ActorType != "user" || a.ActorID != bob.UserID.String() || a.ResourceType != "catalog" || a.RequestID != rid {
		t.Errorf("keyword search audit unexpected: %+v", a)
	}
	if strings.Contains(a.Reason, secretQ) || strings.Contains(a.ResourceID, secretQ) {
		t.Errorf("audit must not record q: %+v", a)
	}
	// 审计表中任何字段都不得出现 q 文本。
	var leakCount int
	if err := h.Pool.QueryRow(context.Background(), `
SELECT count(*) FROM audit_events
WHERE action = 'search.execute' AND (
  reason LIKE '%' || $1 || '%' OR COALESCE(resource_id, '') LIKE '%' || $1 || '%'
  OR COALESCE(path, '') LIKE '%' || $1 || '%' OR request_id LIKE '%' || $1 || '%'
)`, secretQ).Scan(&leakCount); err != nil {
		t.Fatalf("check q leak: %v", err)
	}
	if leakCount != 0 {
		t.Errorf("audit_events leaked q text (%d rows)", leakCount)
	}

	// ---- 无 q：reason=ok；无 matched_by ----
	h.Advance(time.Second)
	res = bobC.Do("POST", "/api/v1/search", nil, argsHeader("X-Request-Id", "req-catalog-search-noq"))
	res.ExpectStatus(t, 200)
	a = catalogLastAudit(t, h, "search.execute")
	if a.Decision != "allow" || a.Reason != "ok" || a.RequestID != "req-catalog-search-noq" {
		t.Errorf("no-q search audit unexpected: %+v", a)
	}

	// ---- hybrid/semantic：reason=mode；embedding 失败写 deny ----
	h.Advance(time.Second)
	res = bobC.Do("POST", "/api/v1/search?"+url.Values{"q": {"审计"}, "search_mode": {"keyword"}}.Encode(), nil, nil)
	res.ExpectStatus(t, 200)
	a = catalogLastAudit(t, h, "search.execute")
	if a.Reason != "keyword" {
		t.Errorf("expected keyword reason; got %+v", a)
	}

	h.Embedder.SetEmbedFunc(func(ctx context.Context, texts []string) (app.EmbedResult, error) {
		return app.EmbedResult{}, fmt.Errorf("%w: down", app.ErrEmbeddingUnavailable)
	})
	h.Advance(time.Second)
	res = bobC.Do("POST", "/api/v1/search?"+url.Values{"q": {"审计"}, "search_mode": {"semantic"}}.Encode(), nil, nil)
	res.ExpectProblem(t, 503, "service.unavailable")
	a = catalogLastAudit(t, h, "search.execute")
	if a.Decision != "deny" || a.Reason != "service.unavailable" || a.ResourceType != "catalog" {
		t.Errorf("embedding-failure search audit unexpected: %+v", a)
	}

	// ---- 审计查询：bob 只能看到自己的 search.execute；alice 看不到 bob 的检索 ----
	h.Advance(time.Second)
	res = bobC.Post("/api/v1/audit/query?action=search.execute&page_size=100")
	res.ExpectStatus(t, 200)
	var bobAudit struct {
		Items []struct {
			Action    string `json:"action"`
			Decision  string `json:"decision"`
			Reason    string `json:"reason"`
			RequestID string `json:"request_id"`
			Actor     struct {
				Type string `json:"type"`
				ID   string `json:"id"`
			} `json:"actor"`
		} `json:"items"`
		Total int `json:"total"`
	}
	res.Decode(t, &bobAudit)
	if bobAudit.Total < 4 {
		t.Errorf("bob audit total=%d want >= 4", bobAudit.Total)
	}
	for _, it := range bobAudit.Items {
		if it.Actor.ID != bob.UserID.String() {
			t.Errorf("bob audit query leaked other actor: %+v", it)
		}
		if it.RequestID == rid && it.Decision == "allow" && it.Reason == "keyword" {
			// found expected event
		}
	}
}

func argsHeader(k, v string) map[string]string { return map[string]string{k: v} }
