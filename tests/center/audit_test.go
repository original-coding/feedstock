package center

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/model"
)

// 本文件覆盖 T04 审计查询：范围（admin/owner/actor/connector/grant 参与者）、过滤、
// 排序分页、字段完整与无敏感信息、查询本身不写审计、无更新/删除接口，以及写入器
// 的默认字段填充与操作请求来源网络（network.ip/network.port）。

type auditPageJSON struct {
	Items    []auditItemJSON `json:"items"`
	Page     int             `json:"page"`
	PageSize int             `json:"page_size"`
	Total    int             `json:"total"`
}

type auditNetworkJSON struct {
	IP   string `json:"ip"`
	Port *int   `json:"port"`
}

type auditItemJSON struct {
	SchemaVersion string `json:"schema_version"`
	EventID       string `json:"event_id"`
	OccurredAt    string `json:"occurred_at"`
	Actor         struct {
		Type     string `json:"type"`
		ID       string `json:"id"`
		Username string `json:"username"`
	} `json:"actor"`
	Action    string            `json:"action"`
	Resource  json.RawMessage   `json:"resource"`
	Decision  string            `json:"decision"`
	Reason    string            `json:"reason"`
	RequestID string            `json:"request_id"`
	Network   *auditNetworkJSON `json:"network"`
}

func (h *Harness) auditQuery(c *Client, query string) *Result {
	h.T.Helper()
	return c.Post("/api/v1/audit/query" + query)
}

func eventIDs(items []auditItemJSON) map[string]bool {
	out := map[string]bool{}
	for _, it := range items {
		out[it.EventID] = true
	}
	return out
}

func TestAuditWriteAutoFill(t *testing.T) {
	h := NewHarness(t)
	ctx := audit.WithRequestID(context.Background(), "ctx-req-1")
	err := h.Audit.Write(ctx, audit.Event{
		Actor:    audit.Actor{Type: model.ActorTypeSystem, ID: "scheduler"},
		Action:   audit.ActionGrantExpire,
		Resource: audit.Resource{Type: "grant", ID: uuid.NewString()},
		Decision: model.DecisionExpired,
	})
	if err != nil {
		t.Fatalf("audit.Write: %v", err)
	}
	evs := h.AuditEvents(audit.ActionGrantExpire)
	if len(evs) != 1 {
		t.Fatalf("audit rows=%d want 1", len(evs))
	}
	ev := evs[0]
	if ev.EventID == uuid.Nil || ev.OccurredAt.IsZero() {
		t.Errorf("event_id/occurred_at not auto-filled: %+v", ev)
	}
	if ev.Reason != "ok" {
		t.Errorf("default reason=%q want ok", ev.Reason)
	}
	if ev.RequestID != "ctx-req-1" {
		t.Errorf("request_id from context=%q want ctx-req-1", ev.RequestID)
	}
	if ev.SchemaVersion != "1" {
		t.Errorf("schema_version=%q", ev.SchemaVersion)
	}
	// 没有任何请求上下文时 request_id 仍非空（unknown）。
	if err := h.Audit.Write(context.Background(), audit.Event{
		Actor: audit.Actor{Type: model.ActorTypeSystem, ID: "system"}, Action: audit.ActionGrantExpire,
		Resource: audit.Resource{Type: "grant"}, Decision: model.DecisionExpired,
	}); err != nil {
		t.Fatalf("audit.Write (no ctx): %v", err)
	}
	evs = h.AuditEvents(audit.ActionGrantExpire)
	if len(evs) != 2 || evs[1].RequestID == "" {
		t.Errorf("request_id must default to non-empty: %+v", evs)
	}
}

func TestAuditQueryScopeFiltersAndShape(t *testing.T) {
	h := NewHarness(t)
	base := h.Now()

	// 主体与资源。
	alice := h.SeedUser("alice", "Alice")       // 项目 owner
	bob := h.SeedUser("bob", "Bob")             // 普通用户、项目 manage_grants 管理者、G1/G3 受益人
	charlie := h.SeedUser("charlie", "Charlie") // 组成员（组授权受益人）
	dave := h.SeedUser("dave", "Dave")          // 普通用户、G4 受益人
	eve := h.SeedUser("eve", "Eve")

	connA, _ := h.SeedConnector(alice.UserID)
	connB, _ := h.SeedConnector(bob.UserID)
	project := h.SeedProject(SeedProjectSpec{ConnectorID: connA.ConnectorID, OwnerID: alice.UserID, Name: "alpha"})
	file := h.SeedFile(SeedFileSpec{ProjectID: project.ProjectID, Path: "a.md"})
	group := h.SeedGroup("运营组", bob.UserID)
	h.AddGroupMember(group.GroupID, charlie.UserID)

	g1 := h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: bob.UserID, Action: "fetch_raw", State: "pending",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: project.ProjectID}}})
	g2 := h.SeedGrant(SeedGrantSpec{SubjectType: "group", SubjectID: group.GroupID, Action: "view", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: project.ProjectID, FileID: &file.FileID}}})
	g3 := h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: bob.UserID, Action: "view", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: project.ProjectID}}})
	g4 := h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: dave.UserID, Action: "fetch_raw", State: "pending",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: project.ProjectID, FileID: &file.FileID}}})
	_ = h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: bob.UserID, Action: "manage_grants", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: project.ProjectID}}})

	// 命名事件：E1..E13，发生时间 base-20m .. base-8m（与登录事件区分）。
	names := []string{"E1", "E2", "E3", "E4", "E5", "E6", "E7", "E8", "E9", "E10", "E11", "E12", "E13"}
	ids := map[string]uuid.UUID{}
	times := map[string]time.Time{}
	for i, n := range names {
		ids[n] = uuid.New()
		times[n] = base.Add(-time.Duration(21-(i+1)) * time.Minute)
	}
	writeEvent := func(name string, ev audit.Event) {
		t.Helper()
		ev.EventID = ids[name]
		ev.OccurredAt = times[name]
		ev.RequestID = "seed-" + name
		if err := h.Audit.Write(context.Background(), ev); err != nil {
			t.Fatalf("seed audit %s: %v", name, err)
		}
	}
	userActor := func(u model.User) audit.Actor {
		return audit.Actor{Type: model.ActorTypeUser, ID: u.UserID.String()}
	}
	resProject := audit.Resource{Type: "project", ID: project.ProjectID.String(), ProjectID: project.ProjectID.String(), ConnectorID: connA.ConnectorID.String()}

	// E1: admin 创建 eve（仅 admin 可见）。
	writeEvent("E1", audit.Event{Actor: userActor(h.AdminUser), Action: audit.ActionUserCreate,
		Resource: audit.Resource{Type: "user", ID: eve.UserID.String()}, Decision: model.DecisionRecorded})
	// E2: alice 创建连接器（actor=alice；alice 及 admin 可见）。
	writeEvent("E2", audit.Event{Actor: userActor(alice), Action: audit.ActionConnectorCreate,
		Resource: audit.Resource{Type: "connector", ID: connA.ConnectorID.String()}, Decision: model.DecisionRecorded})
	// E3: bob 创建连接器（actor=bob；bob 及 admin）。
	writeEvent("E3", audit.Event{Actor: userActor(bob), Action: audit.ActionConnectorCreate,
		Resource: audit.Resource{Type: "connector", ID: connB.ConnectorID.String()}, Decision: model.DecisionRecorded})
	// E4: bob 查看 alice 项目（actor=bob + project owner=alice）。
	writeEvent("E4", audit.Event{Actor: userActor(bob), Action: audit.ActionProjectView,
		Resource: resProject, Decision: model.DecisionAllow, Reason: "ok"})
	// E5: bob 检索（actor=bob；无 project/connector 关联）。
	writeEvent("E5", audit.Event{Actor: userActor(bob), Action: audit.ActionSearchExecute,
		Resource: audit.Resource{Type: "catalog"}, Decision: model.DecisionAllow, Reason: "mode=keyword"})
	// E6: bob 申请 G1（actor=bob、G1 受益人 bob、项目 owner alice、管理者 bob）。
	writeEvent("E6", audit.Event{Actor: userActor(bob), Action: audit.ActionGrantRequest,
		Resource: audit.Resource{Type: "grant", ID: g1.GrantID.String(), ProjectID: project.ProjectID.String()},
		Decision: model.DecisionPending, Reason: "requested"})
	// E7: alice 批准 G1（actor=alice；G1 资源 owner=alice；bob 作为项目管理者可见）。
	writeEvent("E7", audit.Event{Actor: userActor(alice), Action: audit.ActionGrantApprove,
		Resource: audit.Resource{Type: "grant", ID: g1.GrantID.String(), ProjectID: project.ProjectID.String()},
		Decision: model.DecisionAllow})
	// E8: system 过期 G2（组授权，charlie 为组成员；项目 owner alice；bob 为项目管理者）。
	writeEvent("E8", audit.Event{Actor: audit.Actor{Type: model.ActorTypeSystem, ID: "scheduler"}, Action: audit.ActionGrantExpire,
		Resource: audit.Resource{Type: "grant", ID: g2.GrantID.String(), ProjectID: project.ProjectID.String()},
		Decision: model.DecisionExpired})
	// E9: system 过期 G3（受益人 bob；项目 owner alice；bob 为管理者）。
	writeEvent("E9", audit.Event{Actor: audit.Actor{Type: model.ActorTypeSystem, ID: "scheduler"}, Action: audit.ActionGrantExpire,
		Resource: audit.Resource{Type: "grant", ID: g3.GrantID.String(), ProjectID: project.ProjectID.String()},
		Decision: model.DecisionExpired})
	// E10: system 过期 G4（受益人 dave；项目 owner alice；bob 为管理者）。
	writeEvent("E10", audit.Event{Actor: audit.Actor{Type: model.ActorTypeSystem, ID: "scheduler"}, Action: audit.ActionGrantExpire,
		Resource: audit.Resource{Type: "grant", ID: g4.GrantID.String(), ProjectID: project.ProjectID.String()},
		Decision: model.DecisionExpired})
	// E11: alice 的连接器核销 ticket（actor=connector，连接器属于 alice；无 project_id）。
	writeEvent("E11", audit.Event{Actor: audit.Actor{Type: model.ActorTypeConnector, ID: connA.ConnectorID.String()}, Action: audit.ActionTicketRedeem,
		Resource: audit.Resource{Type: "file", ID: file.FileID.String(), ConnectorID: connA.ConnectorID.String(), Path: file.Path},
		Decision: model.DecisionAllow})
	// E12: system 重置 bob 的连接器凭据（resource=connector 属于 bob）。
	writeEvent("E12", audit.Event{Actor: audit.Actor{Type: model.ActorTypeSystem, ID: "scheduler"}, Action: audit.ActionConnectorCredReset,
		Resource: audit.Resource{Type: "connector", ID: connB.ConnectorID.String()}, Decision: model.DecisionRecorded})
	// E13: dave 登录（actor=dave；仅 dave 与 admin 可见）。
	writeEvent("E13", audit.Event{Actor: userActor(dave), Action: audit.ActionAuthLogin,
		Resource: audit.Resource{Type: "session", ID: uuid.NewString()}, Decision: model.DecisionAllow, Reason: "ok"})

	// 各用户登录（产生 auth.login 事件，发生时间=base；用时间窗口过滤掉）。
	admin := h.AdminClient()
	aliceClient := h.UserClient("alice")
	bobClient := h.UserClient("bob")
	charlieClient := h.UserClient("charlie")
	daveClient := h.UserClient("dave")

	// 时间窗口 [base-21m, base-6m]：只包含 E1..E13，不包含 base 时刻的登录事件。
	window := "?from=" + url.QueryEscape(base.Add(-21*time.Minute).Format(time.RFC3339)) +
		"&to=" + url.QueryEscape(base.Add(-6*time.Minute).Format(time.RFC3339)) + "&page_size=200"

	want := map[string][]string{
		"admin":   {"E1", "E2", "E3", "E4", "E5", "E6", "E7", "E8", "E9", "E10", "E11", "E12", "E13"},
		"alice":   {"E2", "E4", "E6", "E7", "E8", "E9", "E10", "E11"},
		"bob":     {"E3", "E4", "E5", "E6", "E7", "E8", "E9", "E10", "E12"},
		"charlie": {"E8"},
		"dave":    {"E10", "E13"},
	}
	clients := map[string]*Client{
		"admin": admin, "alice": aliceClient, "bob": bobClient, "charlie": charlieClient, "dave": daveClient,
	}
	for user, wantNames := range want {
		res := h.auditQuery(clients[user], window)
		res.ExpectStatus(t, http.StatusOK)
		var page auditPageJSON
		res.Decode(t, &page)
		got := eventIDs(page.Items)
		wantSet := map[string]bool{}
		for _, n := range wantNames {
			wantSet[ids[n].String()] = true
			if !got[ids[n].String()] {
				t.Errorf("user %s: expected audit event %s (%s) to be visible", user, n, ids[n])
			}
		}
		for id := range got {
			if !wantSet[id] {
				t.Errorf("user %s: unexpected audit event %s visible", user, id)
			}
		}
		if page.Total != len(wantNames) {
			t.Errorf("user %s: total=%d want %d", user, page.Total, len(wantNames))
		}
		if page.Page != 1 || page.PageSize != 200 {
			t.Errorf("user %s: page=%d page_size=%d", user, page.Page, page.PageSize)
		}
	}

	// admin 无过滤查询：包含全部命名事件与登录事件；total == len(items)。
	allRes := admin.Post("/api/v1/audit/query?page_size=200")
	allRes.ExpectStatus(t, http.StatusOK)
	var allPage auditPageJSON
	allRes.Decode(t, &allPage)
	if allPage.Total != len(allPage.Items) {
		t.Errorf("admin total=%d items=%d", allPage.Total, len(allPage.Items))
	}
	allIDs := eventIDs(allPage.Items)
	for _, n := range names {
		if !allIDs[ids[n].String()] {
			t.Errorf("admin query missing event %s", n)
		}
	}
	// 排序：occurred_at 倒序、event_id 倒序。
	for i := 1; i < len(allPage.Items); i++ {
		prev, cur := allPage.Items[i-1], allPage.Items[i]
		pt, _ := time.Parse(time.RFC3339, prev.OccurredAt)
		ct, _ := time.Parse(time.RFC3339, cur.OccurredAt)
		if pt.Before(ct) {
			t.Errorf("audit items not sorted by occurred_at desc at %d: %s < %s", i, prev.OccurredAt, cur.OccurredAt)
		}
		if pt.Equal(ct) && prev.EventID < cur.EventID {
			t.Errorf("audit items not sorted by event_id desc at %d", i)
		}
	}

	// 字段完整性与结构：E1（user.create）与 E5（catalog 无关联资源）。
	byID := map[string]auditItemJSON{}
	for _, it := range allPage.Items {
		byID[it.EventID] = it
	}
	e1, ok := byID[ids["E1"].String()]
	if !ok {
		t.Fatal("E1 missing from admin result")
	}
	if e1.SchemaVersion != "1" || e1.Action != audit.ActionUserCreate || e1.Decision != "recorded" || e1.Reason != "ok" {
		t.Errorf("unexpected E1 fields: %+v", e1)
	}
	if e1.Actor.Type != "user" || e1.Actor.ID != h.AdminUser.UserID.String() {
		t.Errorf("unexpected E1 actor: %+v", e1.Actor)
	}
	if e1.RequestID != "seed-E1" {
		t.Errorf("E1 request_id=%q want seed-E1", e1.RequestID)
	}
	if _, err := uuid.Parse(e1.EventID); err != nil {
		t.Errorf("E1 event_id not uuid: %v", err)
	}
	if _, err := time.Parse(time.RFC3339, e1.OccurredAt); err != nil || !strings.HasSuffix(e1.OccurredAt, "Z") {
		t.Errorf("E1 occurred_at=%q must be UTC RFC3339 with Z", e1.OccurredAt)
	}
	var e1Res map[string]any
	if err := json.Unmarshal(e1.Resource, &e1Res); err != nil {
		t.Fatalf("E1 resource: %v", err)
	}
	if e1Res["type"] != "user" || e1Res["id"] != eve.UserID.String() {
		t.Errorf("E1 resource=%v", e1Res)
	}
	if _, has := e1Res["project_id"]; has {
		t.Errorf("E1 resource must omit empty project_id: %v", e1Res)
	}
	e5 := byID[ids["E5"].String()]
	var e5Res map[string]any
	if err := json.Unmarshal(e5.Resource, &e5Res); err != nil {
		t.Fatalf("E5 resource: %v", err)
	}
	if e5Res["type"] != "catalog" || len(e5Res) != 1 {
		t.Errorf("E5 resource should only contain type: %v", e5Res)
	}
	e8 := byID[ids["E8"].String()]
	var e8Res map[string]any
	_ = json.Unmarshal(e8.Resource, &e8Res)
	if e8Res["type"] != "grant" || e8Res["id"] != g2.GrantID.String() || e8Res["project_id"] != project.ProjectID.String() {
		t.Errorf("E8 resource=%v", e8Res)
	}

	// 过滤：action、decision、actor_id、resource_type、resource_id、from/to（闭区间）。
	assertWindow := func(query string, wantNames ...string) {
		t.Helper()
		res := h.auditQuery(admin, "?from="+url.QueryEscape(base.Add(-21*time.Minute).Format(time.RFC3339))+
			"&to="+url.QueryEscape(base.Add(-6*time.Minute).Format(time.RFC3339))+"&page_size=200&"+query)
		res.ExpectStatus(t, http.StatusOK)
		var page auditPageJSON
		res.Decode(t, &page)
		if page.Total != len(wantNames) {
			t.Errorf("filter %q: total=%d want %d", query, page.Total, len(wantNames))
		}
		got := eventIDs(page.Items)
		for _, n := range wantNames {
			if !got[ids[n].String()] {
				t.Errorf("filter %q: missing %s", query, n)
			}
		}
		if len(got) != len(wantNames) {
			t.Errorf("filter %q: got %d events want %d", query, len(got), len(wantNames))
		}
	}
	assertWindow("action=user.create", "E1")
	assertWindow("action=grant.approve", "E7")
	assertWindow("decision=expired", "E8", "E9", "E10")
	assertWindow("actor_id="+bob.UserID.String(), "E3", "E4", "E5", "E6")
	assertWindow("resource_type=grant", "E6", "E7", "E8", "E9", "E10")
	assertWindow("resource_id="+g1.GrantID.String(), "E6", "E7")
	assertWindow("action=connector.create&actor_id="+alice.UserID.String(), "E2")
	// from/to 闭区间：仅取 E8 发生的精确秒。
	exact := h.auditQuery(admin, "?from="+url.QueryEscape(times["E8"].Format(time.RFC3339))+"&to="+url.QueryEscape(times["E8"].Format(time.RFC3339))+"&page_size=200")
	var exactPage auditPageJSON
	exact.Decode(t, &exactPage)
	if exactPage.Total != 1 || exactPage.Items[0].EventID != ids["E8"].String() {
		t.Errorf("inclusive from/to: total=%d items=%+v", exactPage.Total, exactPage.Items)
	}
	// 反向时间范围 → 422。
	h.auditQuery(admin, "?from="+url.QueryEscape(base.Format(time.RFC3339))+"&to="+url.QueryEscape(base.Add(-time.Hour).Format(time.RFC3339))).
		ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)

	// 分页：窗口内共 13 条，page_size=2；按 occurred_at 倒序（E13 最新）。
	pageRes := h.auditQuery(admin, "?from="+url.QueryEscape(base.Add(-21*time.Minute).Format(time.RFC3339))+"&to="+url.QueryEscape(base.Add(-6*time.Minute).Format(time.RFC3339))+"&page=1&page_size=2")
	pageRes.ExpectStatus(t, http.StatusOK)
	var p1 auditPageJSON
	pageRes.Decode(t, &p1)
	if p1.Total != 13 || len(p1.Items) != 2 || p1.Page != 1 || p1.PageSize != 2 {
		t.Fatalf("page1: total=%d len=%d page=%d size=%d", p1.Total, len(p1.Items), p1.Page, p1.PageSize)
	}
	if p1.Items[0].EventID != ids["E13"].String() || p1.Items[1].EventID != ids["E12"].String() {
		t.Errorf("page1 order: %s, %s", p1.Items[0].EventID, p1.Items[1].EventID)
	}
	page2Res := h.auditQuery(admin, "?from="+url.QueryEscape(base.Add(-21*time.Minute).Format(time.RFC3339))+"&to="+url.QueryEscape(base.Add(-6*time.Minute).Format(time.RFC3339))+"&page=2&page_size=2")
	var p2 auditPageJSON
	page2Res.Decode(t, &p2)
	if len(p2.Items) != 2 || p2.Items[0].EventID != ids["E11"].String() || p2.Items[1].EventID != ids["E10"].String() {
		t.Errorf("page2: %+v", p2.Items)
	}
	// 超出范围页：空 items，total 仍为 13。
	page9Res := h.auditQuery(admin, "?from="+url.QueryEscape(base.Add(-21*time.Minute).Format(time.RFC3339))+"&to="+url.QueryEscape(base.Add(-6*time.Minute).Format(time.RFC3339))+"&page=9&page_size=2")
	var p9 auditPageJSON
	page9Res.Decode(t, &p9)
	if p9.Total != 13 || len(p9.Items) != 0 {
		t.Errorf("page9: total=%d len=%d", p9.Total, len(p9.Items))
	}

	// 非 admin 的过滤查询：bob 以 action=grant.approve 查询（窗口内仅 E7，bob 作为项目管理者可见）；
	// alice 查询 actor_id=bob 只能看到 alice 可见的 E4（project owner），看不到 E3/E5（与自己无关）。
	bobFiltered := h.auditQuery(bobClient, "?from="+url.QueryEscape(base.Add(-21*time.Minute).Format(time.RFC3339))+
		"&to="+url.QueryEscape(base.Add(-6*time.Minute).Format(time.RFC3339))+"&action=grant.approve&page_size=200")
	var bf auditPageJSON
	bobFiltered.Decode(t, &bf)
	if bf.Total != 1 || bf.Items[0].EventID != ids["E7"].String() {
		t.Errorf("bob filtered grant.approve: total=%d items=%+v", bf.Total, bf.Items)
	}
	aliceFiltered := h.auditQuery(aliceClient, "?from="+url.QueryEscape(base.Add(-21*time.Minute).Format(time.RFC3339))+
		"&to="+url.QueryEscape(base.Add(-6*time.Minute).Format(time.RFC3339))+"&actor_id="+bob.UserID.String()+"&page_size=200")
	var af auditPageJSON
	aliceFiltered.Decode(t, &af)
	// alice 可见 bob 的 E4（项目 owner）与 E6（G1 资源 owner），但看不到 E3/E5。
	if af.Total != 2 {
		t.Errorf("alice filtered actor_id=bob: total=%d want 2", af.Total)
	}
	afIDs := eventIDs(af.Items)
	if !afIDs[ids["E4"].String()] || !afIDs[ids["E6"].String()] {
		t.Errorf("alice filtered actor_id=bob items=%v want E4,E6", afIDs)
	}

	// 参数校验：非法 action/decision/resource_type/from/page/page_size → 422。
	for _, q := range []string{
		"?action=user.delete",
		"?decision=maybe",
		"?resource_type=unknown",
		"?from=not-a-time",
		"?to=yesterday",
		"?page=0",
		"?page=abc",
		"?page_size=0",
		"?page_size=201",
	} {
		h.auditQuery(admin, q).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	}

	// 审计查询本身不写审计；只读、无更新/删除接口。
	before := countRows(t, h, `SELECT count(*) FROM audit_events`)
	h.auditQuery(admin, "?page_size=10").ExpectStatus(t, http.StatusOK)
	h.auditQuery(bobClient, "?page_size=10").ExpectStatus(t, http.StatusOK)
	if after := countRows(t, h, `SELECT count(*) FROM audit_events`); after != before {
		t.Errorf("audit query must not create audit events: before=%d after=%d", before, after)
	}
	admin.Post("/api/v1/audit/delete").ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)
	admin.Post("/api/v1/audit/update").ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)
	admin.Get("/api/v1/audit/query").ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)
	// 未认证查询 → 401。
	h.NewClient().Post("/api/v1/audit/query").ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)

	// 审计结果不含敏感值：响应体不包含任何密码、令牌、凭据、请求头值。
	if raw := allRes.Text(); strings.Contains(raw, HarnessUserPassword) || strings.Contains(raw, "fspat_") || strings.Contains(raw, "fsc_") {
		t.Error("audit query response must not contain credentials/tokens")
	}
}

// TestAuditQueryEnrichesActorUsernameAndGroupName 验证审计查询按当前用户/组记录补充
// actor.username 与 resource.group_name（仅对可见事件；不改变存储字段与 scope）。
func TestAuditQueryEnrichesActorUsernameAndGroupName(t *testing.T) {
	h := NewHarness(t)
	admin := h.AdminClient()
	charlie := h.SeedUser("charlie", "Charlie")
	bob := h.SeedUser("bob", "Bob")
	charlieClient := h.UserClient("charlie")

	createRes := admin.PostJSON("/api/v1/groups/create", map[string]string{"name": "审计组", "owner_id": charlie.UserID.String()})
	createRes.ExpectStatus(t, http.StatusCreated)
	var group struct {
		GroupID string `json:"group_id"`
	}
	createRes.Decode(t, &group)
	charlieClient.PostJSON("/api/v1/groups/members/add?group_id="+group.GroupID, map[string]string{"user_id": bob.UserID.String()}).ExpectStatus(t, http.StatusNoContent)
	admin.PostJSON("/api/v1/users/create", map[string]string{"username": "auditee", "display_name": "Auditee"}).ExpectStatus(t, http.StatusCreated)

	type enrichedEvent struct {
		EventID string `json:"event_id"`
		Action  string `json:"action"`
		Actor   struct {
			Type     string `json:"type"`
			ID       string `json:"id"`
			Username string `json:"username"`
		} `json:"actor"`
		Resource struct {
			Type      string `json:"type"`
			ID        string `json:"id"`
			GroupName string `json:"group_name"`
		} `json:"resource"`
	}
	type enrichedPage struct {
		Items []enrichedEvent `json:"items"`
	}
	query := func(c *Client, rawQuery string) enrichedPage {
		t.Helper()
		res := c.Post("/api/v1/audit/query" + rawQuery)
		res.ExpectStatus(t, http.StatusOK)
		var page enrichedPage
		res.Decode(t, &page)
		return page
	}

	// group.create（admin 操作）：actor.username=admin、resource.group_name=审计组。
	var createEv *enrichedEvent
	for _, ev := range query(admin, "?action=group.create&page_size=200").Items {
		if ev.Resource.ID == group.GroupID {
			e := ev
			createEv = &e
			break
		}
	}
	if createEv == nil {
		t.Fatal("group.create audit event not found")
	}
	if createEv.Actor.Type != "user" || createEv.Actor.ID != h.AdminUser.UserID.String() || createEv.Actor.Username != "admin" {
		t.Errorf("group.create actor=%+v want admin username/admin id", createEv.Actor)
	}
	if createEv.Resource.Type != "group" || createEv.Resource.GroupName != "审计组" {
		t.Errorf("group.create resource=%+v want group_name=审计组", createEv.Resource)
	}

	// group.member_add（charlie 操作）：admin 与组 owner 查询均能看到用户名与组名。
	for _, tc := range []struct {
		name   string
		client *Client
	}{
		{name: "admin", client: admin},
		{name: "owner", client: charlieClient},
	} {
		var addEv *enrichedEvent
		for _, ev := range query(tc.client, "?action=group.member_add&page_size=200").Items {
			if ev.Resource.ID == group.GroupID {
				e := ev
				addEv = &e
				break
			}
		}
		if addEv == nil {
			t.Fatalf("%s: group.member_add audit event not found", tc.name)
		}
		if addEv.Actor.Username != "charlie" || addEv.Actor.ID != charlie.UserID.String() {
			t.Errorf("%s: group.member_add actor=%+v want charlie", tc.name, addEv.Actor)
		}
		if addEv.Resource.Type != "group" || addEv.Resource.GroupName != "审计组" {
			t.Errorf("%s: group.member_add resource=%+v want group_name=审计组", tc.name, addEv.Resource)
		}
	}

	// 非 group 资源不补充 group_name；user.create 的 actor 仍能解析用户名。
	userCreate := query(admin, "?action=user.create&page_size=200")
	if len(userCreate.Items) == 0 {
		t.Fatal("user.create audit event not found")
	}
	foundAdmin := false
	for _, ev := range userCreate.Items {
		if ev.Actor.Username == "admin" {
			foundAdmin = true
		}
		if ev.Resource.Type != "group" && ev.Resource.GroupName != "" {
			t.Errorf("non-group resource must omit group_name: %+v", ev.Resource)
		}
	}
	if !foundAdmin {
		t.Error("user.create audit event missing actor.username=admin")
	}

	// 系统/连接器 actor 没有 username 字段（omitempty —— 反序列化为空）。
	// 通过存储写入一个 system 事件后查询，确认不会误补用户名。
	if err := h.Audit.Write(context.Background(), audit.Event{
		Actor:    audit.Actor{Type: model.ActorTypeSystem, ID: "scheduler"},
		Action:   audit.ActionGrantExpire,
		Resource: audit.Resource{Type: "grant", ID: uuid.NewString()},
		Decision: model.DecisionExpired,
	}); err != nil {
		t.Fatalf("write system audit: %v", err)
	}
	sysEvents := query(admin, "?action=grant.expire&page_size=200")
	if len(sysEvents.Items) == 0 {
		t.Fatal("grant.expire audit event not found")
	}
	for _, ev := range sysEvents.Items {
		if ev.Actor.Type == "system" && ev.Actor.Username != "" {
			t.Errorf("system actor must not have username: %+v", ev.Actor)
		}
	}
}

// ---------------- 审计来源网络（network） ----------------

// auditResourceID 从审计事件的 resource 原始 JSON 中取出 id。
func auditResourceID(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var res struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("decode audit resource: %v", err)
	}
	return res.ID
}

// auditNetworkForEvent 直接读取 audit_events 的 network_ip/network_port 原始列（NULL ↔ nil）。
func auditNetworkForEvent(t *testing.T, h *Harness, eventID string) (*string, *int) {
	t.Helper()
	id, err := uuid.Parse(eventID)
	if err != nil {
		t.Fatalf("parse event id %q: %v", eventID, err)
	}
	var ip *string
	var port *int
	if err := h.Pool.QueryRow(context.Background(),
		`SELECT network_ip, network_port FROM audit_events WHERE event_id = $1`, id).Scan(&ip, &port); err != nil {
		t.Fatalf("query audit network for event %s: %v", eventID, err)
	}
	return ip, port
}

// requireHTTPNetwork 断言事件带合法来源网络（IP 为 wantIP、端口为 1..65535 的整数），
// 且查询输出与存储列（network_ip/network_port）一致。
func requireHTTPNetwork(t *testing.T, h *Harness, label string, ev *auditItemJSON, wantIP string) {
	t.Helper()
	if ev == nil {
		t.Fatalf("%s: audit event not found", label)
	}
	if ev.Network == nil {
		t.Fatalf("%s: audit event missing network: %+v", label, ev)
	}
	if ev.Network.IP != wantIP {
		t.Errorf("%s: network.ip=%q want %q", label, ev.Network.IP, wantIP)
	}
	if ev.Network.Port == nil || *ev.Network.Port < 1 || *ev.Network.Port > 65535 {
		t.Errorf("%s: network.port=%v must be int in 1..65535", label, ev.Network.Port)
	}
	ip, port := auditNetworkForEvent(t, h, ev.EventID)
	if ip == nil {
		t.Errorf("%s: stored network_ip is NULL", label)
	} else if *ip != wantIP {
		t.Errorf("%s: stored network_ip=%q want %q", label, *ip, wantIP)
	}
	if ev.Network.Port != nil {
		if port == nil {
			t.Errorf("%s: stored network_port is NULL want %d", label, *ev.Network.Port)
		} else if *port != *ev.Network.Port {
			t.Errorf("%s: stored network_port=%d want %d", label, *port, *ev.Network.Port)
		}
	}
}

// TestAuditNetworkSource 验证审计来源网络（TCP 对端 IP/端口）：
//   - 真实 HTTP 请求产生的审计（user.create、group.member_add、越权 file.update deny、
//     登录失败 deny）自动携带 network，IP 为测试 server 对端 127.0.0.1、端口合法；
//   - 携带伪造 X-Forwarded-For / Forwarded / X-Real-IP 时仍记录 TCP 对端，伪造 IP 不落库；
//   - 后台/系统事件（直接写 grant.expire）无 network（存储 NULL、查询响应无字段）；
//   - 查询期 enrichment（actor.username / resource.group_name）保留；
//   - WithNetwork context 生效、显式 Network 优先、IPv6/IPv4-mapped 规范化、port 0 缺省；
//   - 非法 IP/端口被拒绝且不写入。
func TestAuditNetworkSource(t *testing.T) {
	h := NewHarness(t)
	admin := h.AdminClient()
	adminID := h.AdminUser.UserID.String()
	forgedHeaders := map[string]string{
		"X-Forwarded-For": "203.0.113.9",
		"Forwarded":       "for=203.0.113.9",
		"X-Real-IP":       "203.0.113.9",
	}
	const spoofedIP = "203.0.113.9"
	const loopbackIP = "127.0.0.1"

	// ---- 真实 HTTP：user.create（普通 + 伪造转发头） ----
	createRes := admin.PostJSON("/api/v1/users/create", map[string]string{"username": "netuser", "display_name": "Net User"})
	createRes.ExpectStatus(t, http.StatusCreated)
	var created struct {
		User struct {
			UserID string `json:"user_id"`
		} `json:"user"`
	}
	createRes.Decode(t, &created)
	if created.User.UserID == "" {
		t.Fatal("user.create response missing user_id")
	}
	spoofCreateRes := admin.PostJSONHeaders("/api/v1/users/create", map[string]string{"username": "netspoof", "display_name": "Net Spoof"}, forgedHeaders)
	spoofCreateRes.ExpectStatus(t, http.StatusCreated)
	var createdSpoof struct {
		User struct {
			UserID string `json:"user_id"`
		} `json:"user"`
	}
	spoofCreateRes.Decode(t, &createdSpoof)
	if createdSpoof.User.UserID == "" {
		t.Fatal("spoofed user.create response missing user_id")
	}

	// ---- 真实 HTTP：group.member_add ----
	groupRes := admin.PostJSON("/api/v1/groups/create", map[string]string{"name": "网络组", "owner_id": adminID})
	groupRes.ExpectStatus(t, http.StatusCreated)
	var group struct {
		GroupID string `json:"group_id"`
	}
	groupRes.Decode(t, &group)
	member := h.SeedUser("netmember", "Net Member")
	admin.PostJSON("/api/v1/groups/members/add?group_id="+group.GroupID, map[string]string{"user_id": member.UserID.String()}).
		ExpectStatus(t, http.StatusNoContent)

	// ---- 真实 HTTP：越权 deny（bob 可见文件但无权改摘要 → 403 + file.update deny） ----
	alice := h.SeedUser("alice", "Alice")
	h.SeedUser("bob", "Bob")
	conn, _ := h.SeedConnector(alice.UserID)
	project := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "网络项目", Discoverability: "public"})
	file := h.SeedFile(SeedFileSpec{ProjectID: project.ProjectID, Path: "net.md", Classification: "L1", Discoverability: "public"})
	bobClient := h.UserClient("bob")
	bobClient.PostJSONHeaders("/api/v1/files/update?file_id="+file.FileID.String(), map[string]string{"summary": "越权修改"}, forgedHeaders).
		ExpectProblem(t, http.StatusForbidden, apperr.CodeAccessDenied)

	// ---- 真实 HTTP：登录失败 deny（带伪造转发头） ----
	h.NewClient().PostJSONHeaders("/api/v1/auth/login", map[string]string{"username": "admin", "password": "WrongPass123"}, forgedHeaders).
		ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthInvalidCredentials)

	// ---- 后台/系统事件：直接写 grant.expire，无 HTTP 上下文 ----
	expireID := uuid.New()
	if err := h.Audit.Write(context.Background(), audit.Event{
		EventID:  expireID,
		Actor:    audit.Actor{Type: model.ActorTypeSystem, ID: "scheduler"},
		Action:   audit.ActionGrantExpire,
		Resource: audit.Resource{Type: "grant", ID: uuid.NewString()},
		Decision: model.DecisionExpired,
	}); err != nil {
		t.Fatalf("write background grant.expire: %v", err)
	}

	// ---- 查询全部事件（admin 可见全部） ----
	allRes := admin.Post("/api/v1/audit/query?page_size=200")
	allRes.ExpectStatus(t, http.StatusOK)
	if strings.Contains(allRes.Text(), spoofedIP) {
		t.Errorf("audit response must never contain spoofed forwarding IP %s", spoofedIP)
	}
	var allPage auditPageJSON
	allRes.Decode(t, &allPage)

	findByResource := func(action, resourceID string) *auditItemJSON {
		t.Helper()
		for i := range allPage.Items {
			it := &allPage.Items[i]
			if it.Action == action && auditResourceID(t, it.Resource) == resourceID {
				return it
			}
		}
		return nil
	}
	findByActor := func(action, decision, actorID string) *auditItemJSON {
		for i := range allPage.Items {
			it := &allPage.Items[i]
			if it.Action == action && it.Decision == decision && it.Actor.ID == actorID {
				return it
			}
		}
		return nil
	}

	createEv := findByResource(audit.ActionUserCreate, created.User.UserID)
	requireHTTPNetwork(t, h, "user.create", createEv, loopbackIP)
	spoofEv := findByResource(audit.ActionUserCreate, createdSpoof.User.UserID)
	requireHTTPNetwork(t, h, "user.create (forged headers)", spoofEv, loopbackIP)
	addEv := findByResource(audit.ActionGroupMemberAdd, group.GroupID)
	requireHTTPNetwork(t, h, "group.member_add", addEv, loopbackIP)
	denyEv := findByResource(audit.ActionFileUpdate, file.FileID.String())
	requireHTTPNetwork(t, h, "file.update deny", denyEv, loopbackIP)
	if denyEv != nil && denyEv.Decision != model.DecisionDeny {
		t.Errorf("file.update event decision=%q want deny", denyEv.Decision)
	}
	loginDenyEv := findByActor(audit.ActionAuthLogin, model.DecisionDeny, adminID)
	requireHTTPNetwork(t, h, "auth.login deny", loginDenyEv, loopbackIP)

	// 查询期 enrichment 保留：user actor 带 username；group 资源带 group_name。
	if createEv == nil || createEv.Actor.Username != "admin" {
		t.Errorf("user.create actor.username=%+v want admin", createEv)
	}
	if addEv == nil {
		t.Fatal("group.member_add event not found")
	}
	if addEv.Actor.Username != "admin" {
		t.Errorf("group.member_add actor.username=%q want admin", addEv.Actor.Username)
	}
	var addRes struct {
		Type      string `json:"type"`
		GroupName string `json:"group_name"`
	}
	if err := json.Unmarshal(addEv.Resource, &addRes); err != nil || addRes.Type != "group" || addRes.GroupName != "网络组" {
		t.Errorf("group.member_add resource=%s want group_name=网络组", addEv.Resource)
	}

	// 存储层：伪造 IP 不存在于任何审计行。
	var spoofCount int
	if err := h.Pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_events WHERE network_ip = $1`, spoofedIP).Scan(&spoofCount); err != nil {
		t.Fatalf("count spoofed network_ip: %v", err)
	}
	if spoofCount != 0 {
		t.Errorf("audit_events contains spoofed network_ip rows: %d", spoofCount)
	}

	// 后台 grant.expire 无 network：查询响应不含 network 字段，存储列为 NULL。
	expireRes := admin.Post("/api/v1/audit/query?action=grant.expire&page_size=200")
	expireRes.ExpectStatus(t, http.StatusOK)
	if strings.Contains(expireRes.Text(), `"network"`) {
		t.Errorf("background grant.expire audit must not include network: %s", expireRes.Text())
	}
	var expirePage auditPageJSON
	expireRes.Decode(t, &expirePage)
	var expireEv *auditItemJSON
	for i := range expirePage.Items {
		if expirePage.Items[i].EventID == expireID.String() {
			expireEv = &expirePage.Items[i]
			break
		}
	}
	if expireEv == nil {
		t.Fatal("background grant.expire event not found in query")
	}
	if expireEv.Network != nil {
		t.Errorf("background grant.expire must not have network: %+v", expireEv.Network)
	}
	if ip, port := auditNetworkForEvent(t, h, expireID.String()); ip != nil || port != nil {
		t.Errorf("background grant.expire stored network columns must be NULL; ip=%v port=%v", ip, port)
	}

	// ---- WithNetwork context 生效；显式 Network 优先；IP 规范化；port 0 缺省 ----
	if _, ok := audit.NetworkFromContext(context.Background()); ok {
		t.Error("NetworkFromContext on empty ctx must report false")
	}
	ctxNet := model.AuditNetwork{IP: "192.0.2.10", Port: 43210}
	ctx := audit.WithNetwork(context.Background(), ctxNet)
	if got, ok := audit.NetworkFromContext(ctx); !ok || got != ctxNet {
		t.Errorf("NetworkFromContext=%+v,%v want %+v,true", got, ok, ctxNet)
	}
	ctxEvID := uuid.New()
	if err := h.Audit.Write(audit.WithRequestID(ctx, "net-ctx-1"), audit.Event{
		EventID:  ctxEvID,
		Actor:    audit.Actor{Type: model.ActorTypeUser, ID: adminID},
		Action:   audit.ActionPatCreate,
		Resource: audit.Resource{Type: "pat", ID: uuid.NewString()},
		Decision: model.DecisionRecorded,
	}); err != nil {
		t.Fatalf("write audit with network ctx: %v", err)
	}
	// 显式 network 优先于 context，且 IPv4-mapped IPv6 归一为 IPv4。
	explicitEvID := uuid.New()
	if err := h.Audit.Write(audit.WithNetwork(context.Background(), model.AuditNetwork{IP: "192.0.2.99", Port: 1111}), audit.Event{
		EventID:  explicitEvID,
		Actor:    audit.Actor{Type: model.ActorTypeUser, ID: adminID},
		Action:   audit.ActionPatCreate,
		Resource: audit.Resource{Type: "pat", ID: uuid.NewString()},
		Decision: model.DecisionRecorded,
		Network:  &audit.Network{IP: "::ffff:198.51.100.20", Port: 12345},
	}); err != nil {
		t.Fatalf("write audit with explicit network: %v", err)
	}
	// context network 端口缺省（0）→ 存储 NULL，查询 JSON 省略 port；IPv6 规范化。
	ctxNoPortEvID := uuid.New()
	if err := h.Audit.Write(audit.WithNetwork(context.Background(), model.AuditNetwork{IP: "2001:0db8:0:0:0:0:0:1"}), audit.Event{
		EventID:  ctxNoPortEvID,
		Actor:    audit.Actor{Type: model.ActorTypeUser, ID: adminID},
		Action:   audit.ActionPatCreate,
		Resource: audit.Resource{Type: "pat", ID: uuid.NewString()},
		Decision: model.DecisionRecorded,
	}); err != nil {
		t.Fatalf("write audit with port-less network ctx: %v", err)
	}
	patRes := admin.Post("/api/v1/audit/query?action=pat.create&page_size=200")
	patRes.ExpectStatus(t, http.StatusOK)
	var patPage auditPageJSON
	patRes.Decode(t, &patPage)
	patByID := map[string]*auditItemJSON{}
	for i := range patPage.Items {
		patByID[patPage.Items[i].EventID] = &patPage.Items[i]
	}
	ctxEv := patByID[ctxEvID.String()]
	requireHTTPNetwork(t, h, "WithNetwork context", ctxEv, "192.0.2.10")
	if ctxEv != nil && (ctxEv.Network.Port == nil || *ctxEv.Network.Port != 43210) {
		t.Errorf("WithNetwork context port=%v want 43210", ctxEv.Network.Port)
	}
	explicitEv := patByID[explicitEvID.String()]
	requireHTTPNetwork(t, h, "explicit network overrides ctx", explicitEv, "198.51.100.20")
	if explicitEv != nil && (explicitEv.Network.Port == nil || *explicitEv.Network.Port != 12345) {
		t.Errorf("explicit network port=%v want 12345", explicitEv.Network.Port)
	}
	noPortEv := patByID[ctxNoPortEvID.String()]
	if noPortEv == nil || noPortEv.Network == nil {
		t.Fatalf("port-less network event missing: %+v", noPortEv)
	}
	if noPortEv.Network.IP != "2001:db8::1" {
		t.Errorf("normalized IPv6=%q want 2001:db8::1", noPortEv.Network.IP)
	}
	if noPortEv.Network.Port != nil {
		t.Errorf("port-less network must omit port, got %d", *noPortEv.Network.Port)
	}
	if ip, port := auditNetworkForEvent(t, h, ctxNoPortEvID.String()); ip == nil || *ip != "2001:db8::1" || port != nil {
		t.Errorf("port-less network stored columns ip=%v port=%v want 2001:db8::1/NULL", ip, port)
	}

	// ---- 非法网络信息被拒绝（不写入） ----
	beforeCount := countRows(t, h, `SELECT count(*) FROM audit_events`)
	baseEv := func() audit.Event {
		return audit.Event{
			Actor:    audit.Actor{Type: model.ActorTypeSystem, ID: "scheduler"},
			Action:   audit.ActionGrantExpire,
			Resource: audit.Resource{Type: "grant", ID: uuid.NewString()},
			Decision: model.DecisionExpired,
		}
	}
	for _, tc := range []struct {
		name string
		ctx  context.Context
		net  *audit.Network
	}{
		{name: "invalid ip", net: &audit.Network{IP: "203.0.113.999"}},
		{name: "empty ip", net: &audit.Network{IP: ""}},
		{name: "ip too long", net: &audit.Network{IP: strings.Repeat("1", 46)}},
		{name: "port too large", net: &audit.Network{IP: "127.0.0.1", Port: 70000}},
		{name: "negative port", net: &audit.Network{IP: "127.0.0.1", Port: -1}},
		{name: "invalid ctx ip", net: nil, ctx: audit.WithNetwork(context.Background(), model.AuditNetwork{IP: "not-an-ip"})},
		{name: "invalid ctx port", net: nil, ctx: audit.WithNetwork(context.Background(), model.AuditNetwork{IP: "127.0.0.1", Port: 65536})},
	} {
		ev := baseEv()
		ev.Network = tc.net
		ctx := tc.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		if err := h.Audit.Write(ctx, ev); err == nil {
			t.Errorf("%s: audit.Write succeeded, want error", tc.name)
		}
	}
	if afterCount := countRows(t, h, `SELECT count(*) FROM audit_events`); afterCount != beforeCount {
		t.Errorf("invalid network events must not be stored: before=%d after=%d", beforeCount, afterCount)
	}
}

// TestAuditNetworkRemoteAddr 通过完整 HTTP Handler 直接构造不同 r.RemoteAddr，
// 验证 TCP 对端解析：IPv4、IPv6、[::1]:port、IPv4-mapped IPv6 归一、裸 IP、非法地址/端口
// 不注入；并确认伪造转发头不参与解析。
func TestAuditNetworkRemoteAddr(t *testing.T) {
	h := NewHarness(t)
	// 用登录失败（写 auth.login deny 审计）作为可观测的审计来源，无需真实网络连接。
	postLogin := func(remoteAddr, requestID string, extraHeaders map[string]string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"admin","password":"WrongPass123"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Request-Id", requestID)
		for k, v := range extraHeaders {
			req.Header.Set(k, v)
		}
		req.RemoteAddr = remoteAddr
		rec := httptest.NewRecorder()
		h.Server.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("direct login remote=%q: status=%d want 401 body=%s", remoteAddr, rec.Code, rec.Body.String())
		}
	}
	networkByRequestID := func(requestID string) (*string, *int) {
		t.Helper()
		var ip *string
		var port *int
		if err := h.Pool.QueryRow(context.Background(),
			`SELECT network_ip, network_port FROM audit_events WHERE request_id = $1`, requestID).Scan(&ip, &port); err != nil {
			t.Fatalf("query audit network by request_id %q: %v", requestID, err)
		}
		return ip, port
	}
	cases := []struct {
		name       string
		remoteAddr string
		wantIP     string
		wantPort   int // 0 表示无端口（NULL）
	}{
		{name: "ipv4 with port", remoteAddr: "198.51.100.7:2222", wantIP: "198.51.100.7", wantPort: 2222},
		{name: "ipv6 with port", remoteAddr: "[2001:db8::1]:54321", wantIP: "2001:db8::1", wantPort: 54321},
		{name: "ipv4-mapped ipv6 normalized", remoteAddr: "[::ffff:127.0.0.1]:4321", wantIP: "127.0.0.1", wantPort: 4321},
		{name: "bare ipv4", remoteAddr: "127.0.0.1", wantIP: "127.0.0.1", wantPort: 0},
		{name: "bare ipv6", remoteAddr: "::1", wantIP: "::1", wantPort: 0},
		{name: "invalid address", remoteAddr: "not-an-address", wantIP: "", wantPort: 0},
		{name: "invalid port", remoteAddr: "127.0.0.1:99999", wantIP: "", wantPort: 0},
		{name: "empty address", remoteAddr: "", wantIP: "", wantPort: 0},
	}
	for i, tc := range cases {
		reqID := fmt.Sprintf("netparse-%d", i)
		postLogin(tc.remoteAddr, reqID, nil)
		ip, port := networkByRequestID(reqID)
		if tc.wantIP == "" {
			if ip != nil || port != nil {
				t.Errorf("%s: expected no network, got ip=%v port=%v", tc.name, ip, port)
			}
			continue
		}
		if ip == nil {
			t.Errorf("%s: network_ip is NULL want %q", tc.name, tc.wantIP)
		} else if *ip != tc.wantIP {
			t.Errorf("%s: network_ip=%q want %q", tc.name, *ip, tc.wantIP)
		}
		if tc.wantPort == 0 {
			if port != nil {
				t.Errorf("%s: network_port=%d want NULL", tc.name, *port)
			}
		} else if port == nil {
			t.Errorf("%s: network_port is NULL want %d", tc.name, tc.wantPort)
		} else if *port != tc.wantPort {
			t.Errorf("%s: network_port=%d want %d", tc.name, *port, tc.wantPort)
		}
	}
	// 伪造转发头不改变 TCP 对端解析结果。
	postLogin("198.51.100.8:3333", "netparse-spoof", map[string]string{
		"X-Forwarded-For": "203.0.113.9",
		"Forwarded":       "for=203.0.113.9",
		"X-Real-IP":       "203.0.113.9",
	})
	if ip, port := networkByRequestID("netparse-spoof"); ip == nil || *ip != "198.51.100.8" || port == nil || *port != 3333 {
		t.Errorf("forged headers changed parsed network: ip=%v port=%v want 198.51.100.8:3333", ip, port)
	}
}
