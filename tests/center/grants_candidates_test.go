package center

import (
	"net/http"
	"strings"
	"testing"

	"github.com/original-coding/feedstock/src/core/apperr"
)

// TestGrantSubjectCandidates 覆盖授权受益人候选用户接口：仅资源所有者、管理员或有效
// manage_grants 持有者可查询；候选仅含启用且非本人的用户，按 username/user_id 升序；
// 查询只读、不写审计；未认证 401、无授权管理能力 403。
func TestGrantSubjectCandidates(t *testing.T) {
	w := grantNewWorld(t)
	h := w.h
	alice, bob, carol, _, _ := w.clients()
	admin := h.UserClient("dave")

	// 停用 eve 后不应出现在候选中（停用操作本身写审计，故在计数前执行）。
	admin.PostJSON("/api/v1/users/update?user_id="+w.eve.UserID.String(), map[string]any{"enabled": false}).ExpectStatus(t, http.StatusOK)

	before := countRows(t, h, `SELECT count(*) FROM audit_events`)

	check := func(name string, client *Client, wantUsers string, wantAdmin bool) {
		t.Helper()
		res := client.Post("/api/v1/grants/subject-candidates")
		res.ExpectStatus(t, http.StatusOK)
		if raw := res.Text(); strings.Contains(raw, "password") || strings.Contains(raw, "$2a$") {
			t.Fatalf("%s: candidates must not expose password data: %s", name, raw)
		}
		var users []userJSON
		res.Decode(t, &users)
		gotNames := make([]string, 0, len(users))
		gotIDs := make([]string, 0, len(users))
		for _, u := range users {
			gotNames = append(gotNames, u.Username)
			gotIDs = append(gotIDs, u.UserID)
			if !u.Enabled {
				t.Errorf("%s: disabled user in candidates: %s", name, u.Username)
			}
			if u.Username == "dave" && u.IsAdmin != wantAdmin {
				t.Errorf("%s: dave is_admin=%v want %v", name, u.IsAdmin, wantAdmin)
			}
		}
		if got := strings.Join(gotNames, ","); got != wantUsers {
			t.Errorf("%s: candidate usernames=%q want %q", name, got, wantUsers)
		}
		// 调用者本人不在候选中；排序稳定按 username。
		for i := 1; i < len(gotNames); i++ {
			if gotNames[i-1] > gotNames[i] {
				t.Errorf("%s: candidates not sorted by username: %v", name, gotNames)
				break
			}
		}
		for _, id := range gotIDs {
			if id == "" {
				t.Errorf("%s: candidate without user_id", name)
			}
		}
	}

	// 资源所有者：除本人与停用用户外全部启用用户（含系统管理员）。
	check("owner", alice, "admin,bob,carol,dave", true)
	// 有效 manage_grants 持有者。
	check("manager", carol, "admin,alice,bob,dave", true)
	// 系统管理员。
	check("admin", admin, "admin,alice,bob,carol", true)
	// 普通用户（即使组员）不能列举候选。
	bob.Post("/api/v1/grants/subject-candidates").ExpectProblem(t, http.StatusForbidden, apperr.CodeAccessDenied)
	// 未认证。
	h.NewClient().Post("/api/v1/grants/subject-candidates").ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)

	// 查询只读：不新增审计事件。
	if after := countRows(t, h, `SELECT count(*) FROM audit_events`); after != before {
		t.Errorf("subject-candidates must not write audit: before=%d after=%d", before, after)
	}
}
