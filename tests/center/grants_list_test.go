package center

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/model"
)

// 本文件覆盖 授权列表：范围过滤（admin/owner/creator/beneficiary/manager/审批人）、
// 查询过滤（AND）、排序、响应字段与惰性过期。

func grantIDs(gs []grantResp) []string {
	out := make([]string, 0, len(gs))
	for _, g := range gs {
		out = append(out, g.GrantID)
	}
	return out
}

func grantAssertGrantListJSON(t *testing.T, res *Result) {
	t.Helper()
	var items []json.RawMessage
	if err := json.Unmarshal(res.Body, &items); err != nil {
		t.Fatalf("decode grant list: %v; body=%s", err, res.Text())
	}
	for i, raw := range items {
		r := &Result{Body: raw, Header: res.Header, Status: res.Status}
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					t.Fatalf("grant item %d shape invalid: %v", i, rec)
				}
			}()
			grantAssertGrantJSON(t, r)
		}()
	}
}

func grantRequireIDs(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("grant ids=%v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("grant order[%d]=%s want %s (all=%v)", i, got[i], want[i], got)
		}
	}
}

func grantContainsID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

// TestGrantListScopeFilters 覆盖列表可见范围、过滤、排序与响应字段。
func TestGrantListScopeFilters(t *testing.T) {
	w := grantNewWorld(t)
	h := w.h
	frank := h.SeedUser("frank", "Frank")

	// 初始 world 在 t_w 已 seed mgAlpha（carol 的 alpha manage_grants）。
	// 之后每笔授权间隔 1s，使 created_at 严格递增，便于断言排序。
	h.Advance(time.Second)
	g1 := h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.bob.UserID, Action: "view", State: "pending",
		CreatedBy: w.alice.UserID, Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: w.alpha.ProjectID}}})
	h.Advance(time.Second)
	g2 := h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.bob.UserID, Action: "fetch_raw", State: "pending",
		CreatedBy: w.bob.UserID, Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: w.alpha.ProjectID, FileID: &w.fL2.FileID}}})
	h.Advance(time.Second)
	g3At := h.Now()
	g3 := h.SeedGrant(SeedGrantSpec{SubjectType: "group", SubjectID: w.team.GroupID, Action: "view", State: "active",
		CreatedBy: w.alice.UserID, DecidedAt: &g3At, DecidedBy: &w.alice.UserID,
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: w.alpha.ProjectID}}})
	h.Advance(time.Second)
	g4At := h.Now()
	g4 := h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.eve.UserID, Action: "view", State: "active",
		CreatedBy: w.carol.UserID, DecidedAt: &g4At, DecidedBy: &w.carol.UserID,
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: w.other.ProjectID}}})
	h.Advance(time.Second)
	g5At := h.Now()
	g5Exp := g5At.Add(7 * 24 * time.Hour)
	g5 := h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.bob.UserID, Action: "view", State: "rejected",
		CreatedBy: w.alice.UserID, DecidedAt: &g5At, DecidedBy: &w.alice.UserID, ExpiresAt: &g5Exp,
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: w.alpha.ProjectID, FileID: &w.fL1.FileID}}})
	h.Advance(time.Second)
	g6 := h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.bob.UserID, Action: "view", State: "pending",
		CreatedBy: w.alice.UserID, Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: w.vault.ProjectID}}})
	h.Advance(time.Second)
	g7 := h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.bob.UserID, Action: "view", State: "pending",
		CreatedBy: w.carol.UserID, Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: w.alpha.ProjectID}}})
	h.Advance(time.Second)
	mgVault := h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.carol.UserID, Action: "manage_grants", State: "active",
		CreatedBy: w.alice.UserID, Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: w.vault.ProjectID}}})

	// world 初始 mgAlpha：找出其 ID（carol 的 alpha manage_grants）。
	var mgAlphaID string
	if err := h.Pool.QueryRow(context.Background(),
		`SELECT grant_id::text FROM grants WHERE subject_type='user' AND subject_id=$1 AND action='manage_grants'
		 AND EXISTS (SELECT 1 FROM grant_resources gr WHERE gr.grant_id=grants.grant_id AND gr.resource_id=$2)`,
		w.carol.UserID, w.alpha.ProjectID).Scan(&mgAlphaID); err != nil {
		t.Fatalf("load mgAlpha: %v", err)
	}

	alice, bob, carol, dave, eve := w.clients()
	frankC := h.UserClient("frank")

	all := h.grantListGrants(dave, "")
	all.ExpectStatus(t, http.StatusOK)
	allG := grantDecodeGrants(t, all)
	grantAssertGrantListJSON(t, all)
	wantAll := []string{mgVault.GrantID.String(), g7.GrantID.String(), g6.GrantID.String(), g5.GrantID.String(),
		g4.GrantID.String(), g3.GrantID.String(), g2.GrantID.String(), g1.GrantID.String(), mgAlphaID}
	grantRequireIDs(t, grantIDs(allG), wantAll...)

	// 响应字段：pending 无 decided_at/by，expires_at=created+7d；rejected 有 decided 且 expires_at=最后到期；
	// active 有 decided_at/by 且 expires_at=批准时间+90d。
	byID := map[string]grantResp{}
	for _, g := range allG {
		byID[g.GrantID] = g
	}
	g1R := byID[g1.GrantID.String()]
	if g1R.State != "pending" || g1R.DecidedAt != nil || g1R.DecidedBy != nil {
		t.Errorf("g1 pending fields=%+v", g1R)
	}
	if exp := grantPtrTime(t, g1R.ExpiresAt); !exp.Equal(g1.CreatedAt.Add(7 * 24 * time.Hour)) {
		t.Errorf("g1 expires_at=%v want %v", exp, g1.CreatedAt.Add(7*24*time.Hour))
	}
	g5R := byID[g5.GrantID.String()]
	if g5R.State != "rejected" || g5R.DecidedAt == nil || g5R.DecidedBy == nil || g5R.DecidedBy.UserID != w.alice.UserID.String() {
		t.Errorf("g5 rejected fields=%+v", g5R)
	}
	if exp := grantPtrTime(t, g5R.ExpiresAt); !exp.Equal(g5Exp) {
		t.Errorf("g5 expires_at=%v want %v", exp, g5Exp)
	}
	g3R := byID[g3.GrantID.String()]
	if g3R.State != "active" || g3R.DecidedBy == nil || g3R.DecidedBy.UserID != w.alice.UserID.String() {
		t.Errorf("g3 active fields=%+v", g3R)
	}
	if exp := grantPtrTime(t, g3R.ExpiresAt); !exp.Equal(g3At.Add(90 * 24 * time.Hour)) {
		t.Errorf("g3 expires_at=%v want %v", exp, g3At.Add(90*24*time.Hour))
	}
	g2R := byID[g2.GrantID.String()].Resources
	if len(g2R) != 1 || g2R[0].Type != "file" || g2R[0].ID != w.fL2.FileID.String() {
		t.Errorf("g2 resources=%+v", g2R)
	}

	// 范围：
	aliceG := grantDecodeGrants(t, h.grantListGrants(alice, "").ExpectStatus(t, http.StatusOK))
	wantAlice := []string{mgVault.GrantID.String(), g7.GrantID.String(), g6.GrantID.String(), g5.GrantID.String(),
		g3.GrantID.String(), g2.GrantID.String(), g1.GrantID.String(), mgAlphaID}
	grantRequireIDs(t, grantIDs(aliceG), wantAlice...)

	bobG := grantDecodeGrants(t, h.grantListGrants(bob, "").ExpectStatus(t, http.StatusOK))
	wantBob := []string{g7.GrantID.String(), g6.GrantID.String(), g5.GrantID.String(), g3.GrantID.String(),
		g2.GrantID.String(), g1.GrantID.String()}
	grantRequireIDs(t, grantIDs(bobG), wantBob...)

	carolG := grantDecodeGrants(t, h.grantListGrants(carol, "").ExpectStatus(t, http.StatusOK))
	wantCarol := []string{mgVault.GrantID.String(), g7.GrantID.String(), g5.GrantID.String(), g4.GrantID.String(),
		g3.GrantID.String(), g2.GrantID.String(), g1.GrantID.String(), mgAlphaID}
	grantRequireIDs(t, grantIDs(carolG), wantCarol...)

	eveG := grantDecodeGrants(t, h.grantListGrants(eve, "").ExpectStatus(t, http.StatusOK))
	grantRequireIDs(t, grantIDs(eveG), g4.GrantID.String())

	// 无任何关联的用户：空数组而非 null。
	frankRes := h.grantListGrants(frankC, "").ExpectStatus(t, http.StatusOK)
	if text := frankRes.Text(); text != "[]\n" && text != "[]" {
		t.Errorf("empty list body=%q want []", text)
	}

	// 过滤（admin）：AND 组合。
	cases := []struct {
		name  string
		query string
		want  []string
	}{
		{"state pending", "?state=pending", []string{g7.GrantID.String(), g6.GrantID.String(), g2.GrantID.String(), g1.GrantID.String()}},
		{"state active", "?state=active", []string{mgVault.GrantID.String(), g4.GrantID.String(), g3.GrantID.String(), mgAlphaID}},
		{"state rejected", "?state=rejected", []string{g5.GrantID.String()}},
		{"state revoked", "?state=revoked", []string{}},
		{"state expired", "?state=expired", []string{}},
		{"action fetch_raw", "?action=fetch_raw", []string{g2.GrantID.String()}},
		{"action manage_grants", "?action=manage_grants", []string{mgVault.GrantID.String(), mgAlphaID}},
		{"action view", "?action=view", []string{g7.GrantID.String(), g6.GrantID.String(), g5.GrantID.String(), g4.GrantID.String(), g3.GrantID.String(), g1.GrantID.String()}},
		{"subject_type group", "?subject_type=group", []string{g3.GrantID.String()}},
		{"subject group+id", "?subject_type=group&subject_id=" + w.team.GroupID.String(), []string{g3.GrantID.String()}},
		{"subject user bob", "?subject_type=user&subject_id=" + w.bob.UserID.String(), []string{g7.GrantID.String(), g6.GrantID.String(), g5.GrantID.String(), g2.GrantID.String(), g1.GrantID.String()}},
		{"subject user carol", "?subject_type=user&subject_id=" + w.carol.UserID.String(), []string{mgVault.GrantID.String(), mgAlphaID}},
		{"resource_type project", "?resource_type=project", []string{mgVault.GrantID.String(), g7.GrantID.String(), g6.GrantID.String(), g4.GrantID.String(), g3.GrantID.String(), g1.GrantID.String(), mgAlphaID}},
		// 按项目筛选包含该项目下的文件级授权（g2/g5 为 alpha 内文件级授权）。
		{"resource project alpha", "?resource_type=project&resource_id=" + w.alpha.ProjectID.String(), []string{g7.GrantID.String(), g5.GrantID.String(), g3.GrantID.String(), g2.GrantID.String(), g1.GrantID.String(), mgAlphaID}},
		{"resource file fL2", "?resource_type=file&resource_id=" + w.fL2.FileID.String(), []string{g2.GrantID.String()}},
		{"resource_type file", "?resource_type=file", []string{g5.GrantID.String(), g2.GrantID.String()}},
		{"resource_id fL1 only", "?resource_id=" + w.fL1.FileID.String(), []string{g5.GrantID.String()}},
		{"combined", "?state=pending&subject_type=user&subject_id=" + w.bob.UserID.String() + "&action=fetch_raw&resource_type=file&resource_id=" + w.fL2.FileID.String(), []string{g2.GrantID.String()}},
		{"combined none", "?state=active&action=fetch_raw", []string{}},
	}
	for _, tc := range cases {
		res := h.grantListGrants(dave, tc.query)
		res.ExpectStatus(t, http.StatusOK)
		got := grantIDs(grantDecodeGrants(t, res))
		if len(got) != len(tc.want) {
			t.Errorf("%s: ids=%v want %v", tc.name, got, tc.want)
			continue
		}
		for i := range tc.want {
			if got[i] != tc.want[i] {
				t.Errorf("%s: order[%d]=%s want %s (all=%v)", tc.name, i, got[i], tc.want[i], got)
			}
		}
	}

	// 范围与过滤 AND：bob 过滤 vault 只见自己的 g6；carol 过滤 vault 只见自己的 mgVault。
	bobVault := grantDecodeGrants(t, h.grantListGrants(bob, "?resource_type=project&resource_id="+w.vault.ProjectID.String()).ExpectStatus(t, http.StatusOK))
	grantRequireIDs(t, grantIDs(bobVault), g6.GrantID.String())
	carolVault := grantDecodeGrants(t, h.grantListGrants(carol, "?resource_type=project&resource_id="+w.vault.ProjectID.String()).ExpectStatus(t, http.StatusOK))
	grantRequireIDs(t, grantIDs(carolVault), mgVault.GrantID.String())

	// 参数校验：非法枚举/UUID → 422 validation.failed。
	badQueries := []string{
		"?state=bogus",
		"?resource_type=dataset",
		"?resource_id=not-a-uuid",
		"?subject_type=role",
		"?subject_id=not-a-uuid",
		"?action=delete",
	}
	for _, q := range badQueries {
		res := h.grantListGrants(alice, q)
		res.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	}
	// 未认证 → 401。
	anon := h.NewClient()
	anon.Post("/api/v1/grants/list").ExpectProblem(t, http.StatusUnauthorized, "auth.login_required")

	_ = frank
}

// TestGrantListLazyExpiry 覆盖列表前惰性过期：pending 7 天、active 90 天到期后持久化
// expired、写 grant.expire 审计，并可在 state=expired 过滤中检索到。
func TestGrantListLazyExpiry(t *testing.T) {
	w := grantNewWorld(t)
	h := w.h
	alice, bob, _, _, _ := w.clients()
	t0 := h.Now()

	// pending：7 天到期。
	pending := w.grantCreatePending(t, alice, grantRes("file", w.fL2.FileID), grantUserSubject(w.bob.UserID), "view", "lazy pending expiry", nil)
	pendingID := uuid.MustParse(pending.GrantID)

	// active：默认 90 天到期。
	active := w.grantCreatePending(t, alice, grantRes("file", w.fL2.FileID), grantUserSubject(w.bob.UserID), "fetch_raw", "lazy active expiry", nil)
	activeID := uuid.MustParse(active.GrantID)
	r := h.grantApprove(alice, activeID, nil)
	r.ExpectStatus(t, http.StatusOK)
	approvedAt := h.Now()
	activeExp := approvedAt.Add(90 * 24 * time.Hour)

	// 推进 7 天：仅 pending 到期。
	h.Advance(7 * 24 * time.Hour)
	before := grantCountAudits(h, audit.ActionGrantExpire, model.DecisionExpired, "expired", "scheduler", "")
	res := h.grantListGrants(alice, "?state=expired")
	res.ExpectStatus(t, http.StatusOK)
	expiredG := grantDecodeGrants(t, res)
	byID := map[string]grantResp{}
	for _, g := range expiredG {
		byID[g.GrantID] = g
	}
	pg, ok := byID[pendingID.String()]
	if !ok {
		t.Fatalf("expired pending grant not listed: %v", grantIDs(expiredG))
	}
	if pg.State != "expired" {
		t.Errorf("pending lazy state=%q", pg.State)
	}
	if exp := grantPtrTime(t, pg.ExpiresAt); !exp.Equal(t0.Add(7 * 24 * time.Hour)) {
		t.Errorf("expired pending expires_at=%v want %v", exp, t0.Add(7*24*time.Hour))
	}
	if _, ok := byID[activeID.String()]; ok {
		t.Errorf("active grant must not be expired at 7d")
	}
	if row := h.grantRow(pendingID); row.State != "expired" {
		t.Errorf("persisted pending state=%q", row.State)
	}
	ev := grantRequireAudit(t, h, audit.ActionGrantExpire, model.DecisionExpired, "expired", "scheduler", pending.GrantID)
	if ev.Actor.Type != "system" || ev.Resource.ProjectID != w.alpha.ProjectID.String() {
		t.Errorf("lazy expire audit=%+v", ev)
	}
	if got := grantCountAudits(h, audit.ActionGrantExpire, model.DecisionExpired, "expired", "scheduler", ""); got != before+1 {
		t.Errorf("grant.expire count=%d want %d", got, before+1)
	}

	// 未到期的 active 仍可被 bob 用于策略判断。
	if !h.grantHasActiveGrant(w.bob.UserID, w.alpha.ProjectID, &w.fL2.FileID, model.ActionFetchRaw) {
		t.Errorf("active grant should still be effective before 90d")
	}

	// 推进到 90 天：active 到期；列表（非管理员 bob 触发）同样持久化并写审计。
	h.Advance(83 * 24 * time.Hour)
	before = grantCountAudits(h, audit.ActionGrantExpire, model.DecisionExpired, "expired", "scheduler", "")
	res = h.grantListGrants(bob, "?state=expired")
	res.ExpectStatus(t, http.StatusOK)
	expiredG = grantDecodeGrants(t, res)
	found := false
	for _, g := range expiredG {
		if g.GrantID == activeID.String() {
			found = true
			if g.State != "expired" {
				t.Errorf("active lazy state=%q", g.State)
			}
			if exp := grantPtrTime(t, g.ExpiresAt); !exp.Equal(activeExp) {
				t.Errorf("expired active expires_at=%v want %v", exp, activeExp)
			}
		}
	}
	if !found {
		t.Fatalf("expired active grant not listed for bob: %v", grantIDs(expiredG))
	}
	if row := h.grantRow(activeID); row.State != "expired" {
		t.Errorf("persisted active state=%q", row.State)
	}
	grantRequireAudit(t, h, audit.ActionGrantExpire, model.DecisionExpired, "expired", "scheduler", active.GrantID)
	// 活跃授权（90 天）与 world 中 carol 的初始 manage_grants（同样 90 天）都在此时到期。
	if got := grantCountAudits(h, audit.ActionGrantExpire, model.DecisionExpired, "expired", "scheduler", ""); got < before+1 {
		t.Errorf("grant.expire count=%d want at least %d", got, before+1)
	}
	_ = alice
}
