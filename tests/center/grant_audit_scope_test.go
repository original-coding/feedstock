package center

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/model"
)

// 本文件补充 grant/ticket 审计事件在 审计查询范围下的可见性：
// admin 全部；资源 owner 看自己资源；actor 看自己的操作；审批人/受益人/管理者看 grant；
// 普通用户看不到他人 ticket 核销（除非是连接器/项目 owner）。

type grantAuditPage struct {
	Items []struct {
		Action    string `json:"action"`
		Decision  string `json:"decision"`
		Reason    string `json:"reason"`
		RequestID string `json:"request_id"`
		Actor     struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		} `json:"actor"`
		Resource struct {
			Type        string `json:"type"`
			ID          string `json:"id"`
			ConnectorID string `json:"connector_id"`
			ProjectID   string `json:"project_id"`
			Path        string `json:"path"`
		} `json:"resource"`
	} `json:"items"`
	Total int `json:"total"`
}

func (h *Harness) grantAuditQuery(c *Client, query string) *grantAuditPage {
	h.T.Helper()
	res := c.Post("/api/v1/audit/query" + query)
	res.ExpectStatus(h.T, http.StatusOK)
	var page grantAuditPage
	res.Decode(h.T, &page)
	return &page
}

func (p *grantAuditPage) count(action, decision string) int {
	n := 0
	for _, it := range p.Items {
		if (action == "" || it.Action == action) && (decision == "" || it.Decision == decision) {
			n++
		}
	}
	return n
}

func TestGrantTicketAuditScope(t *testing.T) {
	w := grantNewWorld(t)
	h := w.h
	alice, bob, carol, dave, eve := w.clients()

	// 1) ticket 事件：bob 对 L2 无授权被拒（deny），对 L1 签发成功（allow）；随后核销成功（allow）。
	bob.Post("/api/v1/files/fetch-ticket?file_id="+w.fL2.FileID.String()).ExpectProblem(t, http.StatusForbidden, "access.denied")
	trRes := h.grantRequestTicket(bob, w.fL1.FileID)
	trRes.ExpectStatus(t, http.StatusOK)
	tr := grantDecodeTicket(t, trRes)
	h.grantRedeem(w.cred, tr.Ticket, w.fL1.FileID).ExpectStatus(t, http.StatusOK)

	// 2) grant 事件：bob 自申请 fetch_raw（grant.request pending），alice 批准（grant.approve allow）。
	gRes := h.grantCreateGrant(bob, []map[string]string{grantRes("file", w.fL2.FileID)}, grantUserSubject(w.bob.UserID), "fetch_raw", "audit scope", nil)
	gRes.ExpectStatus(t, http.StatusCreated)
	g := grantDecodeGrant(t, gRes)
	h.grantApprove(alice, uuid.MustParse(g.GrantID), nil).ExpectStatus(t, http.StatusOK)

	// ---- ticket.issue 可见范围：alice（项目 owner）、bob（actor）、dave（admin）各见 2；carol（manager）与 eve 见 0。
	for _, tc := range []struct {
		name string
		c    *Client
		want int
	}{
		{"alice owner", alice, 2},
		{"bob actor", bob, 2},
		{"carol manager", carol, 0},
		{"dave admin", dave, 2},
		{"eve stranger", eve, 0},
	} {
		page := h.grantAuditQuery(tc.c, "?action=ticket.issue&page_size=50")
		if got := page.count("ticket.issue", ""); got != tc.want {
			t.Errorf("%s: ticket.issue visible=%d want %d", tc.name, got, tc.want)
		}
		if tc.want == 2 {
			deny := page.count("ticket.issue", "deny")
			allow := page.count("ticket.issue", "allow")
			if deny != 1 || allow != 1 {
				t.Errorf("%s: ticket.issue deny=%d allow=%d want 1/1", tc.name, deny, allow)
			}
		}
	}

	// ---- ticket.redeem 可见范围：alice（连接器 owner + 项目 owner）与 dave 见 1；
	// bob（仅 ticket 用户，不是连接器/项目 owner）与 carol/eve 见 0。
	for _, tc := range []struct {
		name string
		c    *Client
		want int
	}{
		{"alice owner", alice, 1},
		{"bob ticket user", bob, 0},
		{"carol manager", carol, 0},
		{"dave admin", dave, 1},
		{"eve stranger", eve, 0},
	} {
		page := h.grantAuditQuery(tc.c, "?action=ticket.redeem&page_size=50")
		if got := page.count("ticket.redeem", ""); got != tc.want {
			t.Errorf("%s: ticket.redeem visible=%d want %d", tc.name, got, tc.want)
		}
	}

	// ---- grant.request / grant.approve 可见范围：actor、资源 owner、管理者、受益人、admin。
	for _, tc := range []struct {
		name string
		c    *Client
		want int
	}{
		{"alice owner", alice, 1},
		{"bob creator/beneficiary", bob, 1},
		{"carol manager", carol, 1},
		{"dave admin", dave, 1},
		{"eve stranger", eve, 0},
	} {
		for _, action := range []string{"grant.request", "grant.approve"} {
			page := h.grantAuditQuery(tc.c, "?action="+action+"&page_size=50")
			if got := page.count(action, ""); got != tc.want {
				t.Errorf("%s: %s visible=%d want %d", tc.name, action, got, tc.want)
			}
		}
	}

	// ---- 组合过滤：按资源/决策过滤后仍受范围约束。
	// fL1：ticket.issue allow + ticket.redeem allow。alice 见 2；bob 仅见自己的 issue（1）。
	aliceF1 := h.grantAuditQuery(alice, "?resource_type=file&resource_id="+w.fL1.FileID.String()+"&page_size=50")
	if got := aliceF1.count("", ""); got != 2 {
		t.Errorf("alice file fL1 audit count=%d want 2", got)
	}
	bobF1 := h.grantAuditQuery(bob, "?resource_type=file&resource_id="+w.fL1.FileID.String()+"&page_size=50")
	if got := bobF1.count("", ""); got != 1 {
		t.Errorf("bob file fL1 audit count=%d want 1", got)
	}
	// ticket.issue deny 事件：alice/bob/dave 各 1，carol/eve 0。
	for _, tc := range []struct {
		name string
		c    *Client
		want int
	}{
		{"alice", alice, 1}, {"bob", bob, 1}, {"carol", carol, 0}, {"dave", dave, 1}, {"eve", eve, 0},
	} {
		page := h.grantAuditQuery(tc.c, "?action=ticket.issue&decision=deny&page_size=50")
		if got := page.count("ticket.issue", "deny"); got != tc.want {
			t.Errorf("%s: ticket.issue deny visible=%d want %d", tc.name, got, tc.want)
		}
	}
	// grant 事件按 grant_id 过滤。
	for _, tc := range []struct {
		name string
		c    *Client
		want int
	}{
		{"alice", alice, 1}, {"bob", bob, 1}, {"carol", carol, 1}, {"dave", dave, 1}, {"eve", eve, 0},
	} {
		page := h.grantAuditQuery(tc.c, "?action=grant.approve&resource_type=grant&resource_id="+g.GrantID+"&page_size=50")
		if got := page.count("grant.approve", ""); got != tc.want {
			t.Errorf("%s: grant.approve by grant_id visible=%d want %d", tc.name, got, tc.want)
		}
	}

	// ---- 审计字段：actor/decision/reason/project_id 与 request_id 非空。
	ev := grantRequireAudit(t, h, audit.ActionTicketIssue, model.DecisionDeny, "l2_requires_grant", w.bob.UserID.String(), w.fL2.FileID.String())
	if ev.Resource.ProjectID != w.alpha.ProjectID.String() || ev.RequestID == "" || ev.RequestID == "unknown" {
		t.Errorf("ticket.issue deny event=%+v", ev)
	}
	ev = grantRequireAudit(t, h, audit.ActionTicketRedeem, model.DecisionAllow, "ok", w.conn.ConnectorID.String(), w.fL1.FileID.String())
	if ev.Resource.ProjectID != w.alpha.ProjectID.String() || ev.Resource.ConnectorID != w.conn.ConnectorID.String() || ev.Resource.Path != "docs/readme.md" {
		t.Errorf("ticket.redeem allow event=%+v", ev)
	}
	ev = grantRequireAudit(t, h, audit.ActionGrantApprove, model.DecisionAllow, "ok", w.alice.UserID.String(), g.GrantID)
	if ev.Resource.ProjectID != w.alpha.ProjectID.String() {
		t.Errorf("grant.approve event resource=%+v", ev.Resource)
	}

	// ---- 审计不得包含 ticket 明文或连接器凭据明文。
	for _, e := range h.AuditEvents("") {
		fields := []string{e.Reason, e.RequestID, e.Resource.ID, e.Resource.Path, e.Actor.ID, e.Resource.ProjectID, e.Resource.ConnectorID}
		for _, f := range fields {
			if f == "" {
				continue
			}
			if strings.Contains(f, tr.Ticket) || strings.Contains(f, w.cred) {
				t.Errorf("audit event leaks secret/ticket plaintext: %+v", e)
			}
		}
	}
	for _, tc := range []struct {
		name string
		c    *Client
	}{
		{"alice", alice}, {"bob", bob}, {"dave", dave},
	} {
		res := tc.c.Post("/api/v1/audit/query?page_size=200")
		res.ExpectStatus(t, http.StatusOK)
		if strings.Contains(res.Text(), tr.Ticket) || strings.Contains(res.Text(), w.cred) {
			t.Errorf("%s: audit query response leaks ticket/credential", tc.name)
		}
	}
}
