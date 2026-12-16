package center

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
)

// 本文件覆盖 T04 用户与用户组端点：权限（仅 admin / 组 owner）、admin 保护、
// 停用联锁、密码重置、组与成员管理、审计事件。

func TestUserAndGroupEndpointsRequireAdmin(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	bob := h.SeedUser("bob", "Bob")
	aliceClient := h.UserClient("alice")
	admin := h.AdminClient()
	group := h.SeedGroup("g1", bob.UserID)

	// 未认证 → 401 login_required。
	anon := h.NewClient()
	anon.Post("/api/v1/users/list").ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)
	// 普通用户访问管理端点 → 403 auth.forbidden。
	for _, path := range []string{
		"/api/v1/users/list", "/api/v1/users/create", "/api/v1/users/detail?user_id=" + alice.UserID.String(),
		"/api/v1/users/update?user_id=" + alice.UserID.String(), "/api/v1/users/password-reset?user_id=" + alice.UserID.String(),
	} {
		aliceClient.Post(path).ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthForbidden)
	}
	// 组：create/update 仅 admin；members/* 仅 admin 或组 owner。
	aliceClient.PostJSON("/api/v1/groups/create", map[string]any{"name": "x", "owner_id": alice.UserID.String()}).ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthForbidden)
	aliceClient.PostJSON("/api/v1/groups/update?group_id="+group.GroupID.String(), map[string]any{"name": "y"}).ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthForbidden)
	aliceClient.Post("/api/v1/groups/members/list?group_id="+group.GroupID.String()).ExpectProblem(t, http.StatusForbidden, apperr.CodeAccessDenied)
	aliceClient.PostJSON("/api/v1/groups/members/add?group_id="+group.GroupID.String(), map[string]any{"user_id": alice.UserID.String()}).ExpectProblem(t, http.StatusForbidden, apperr.CodeAccessDenied)
	aliceClient.Post("/api/v1/groups/members/remove?group_id="+group.GroupID.String()+"&user_id="+alice.UserID.String()).ExpectProblem(t, http.StatusForbidden, apperr.CodeAccessDenied)

	// groups/list、groups/detail 任意登录用户可读。
	aliceClient.Post("/api/v1/groups/list").ExpectStatus(t, http.StatusOK)
	aliceClient.Post("/api/v1/groups/detail?group_id="+group.GroupID.String()).ExpectStatus(t, http.StatusOK)
	h.NewClient().Post("/api/v1/groups/list").ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)

	// 管理端确认可用。
	admin.Post("/api/v1/users/list").ExpectStatus(t, http.StatusOK)
	admin.Post("/api/v1/groups/members/list?group_id="+group.GroupID.String()).ExpectStatus(t, http.StatusOK)
}

func TestUserManagementLifecycle(t *testing.T) {
	h := NewHarness(t)
	admin := h.AdminClient()

	// 创建用户：初始密码只返回一次、满足策略、用户必须首次改密。
	createRes := admin.PostJSON("/api/v1/users/create", map[string]string{"username": "carol", "display_name": "Carol"})
	createRes.ExpectStatus(t, http.StatusCreated)
	var created struct {
		User            userJSON `json:"user"`
		InitialPassword string   `json:"initial_password"`
	}
	createRes.Decode(t, &created)
	if created.User.Username != "carol" || created.User.DisplayName != "Carol" || !created.User.Enabled || created.User.IsAdmin {
		t.Errorf("unexpected created user: %+v", created.User)
	}
	if err := appValidate(created.InitialPassword); err != nil {
		t.Fatalf("initial password violates policy: %v", err)
	}
	carolID := created.User.UserID
	if _, err := uuid.Parse(carolID); err != nil {
		t.Fatalf("invalid user_id: %v", err)
	}

	// 初始密码登录 → 必须改密；改密后正常登录。
	carolSess := h.NewClient()
	login := carolSess.Login("carol", created.InitialPassword)
	login.ExpectStatus(t, http.StatusOK)
	var lr struct {
		PasswordChangeRequired bool `json:"password_change_required"`
	}
	login.Decode(t, &lr)
	if !lr.PasswordChangeRequired {
		t.Error("new user must require password change on first login")
	}
	carolSess.PostJSON("/api/v1/auth/password", map[string]string{
		"current_password": created.InitialPassword, "new_password": "CarolPass123",
	}).ExpectStatus(t, http.StatusNoContent)

	// 校验：重复用户名、非法用户名、空 display_name、未知字段。
	dup := admin.PostJSON("/api/v1/users/create", map[string]string{"username": "carol", "display_name": "Carol 2"})
	p := dup.ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	if len(p.Errors) == 0 || p.Errors[0].Field != "username" {
		t.Errorf("duplicate username errors=%+v", p.Errors)
	}
	for _, bad := range []map[string]any{
		{"username": "bad user", "display_name": "X"},
		{"username": "", "display_name": "X"},
		{"username": strings.Repeat("a", 65), "display_name": "X"},
		{"username": "okname", "display_name": ""},
		{"username": "okname", "display_name": "   "},
		{"username": "okname", "display_name": "X", "is_admin": true},
	} {
		admin.PostJSON("/api/v1/users/create", bad).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	}

	// 列表与详情仅 admin；包含 is_admin；不泄露密码哈希。
	listRes := admin.Post("/api/v1/users/list")
	listRes.ExpectStatus(t, http.StatusOK)
	if raw := listRes.Text(); strings.Contains(raw, "password") || strings.Contains(raw, "$2a$") {
		t.Errorf("user list must not expose password data: %s", raw)
	}
	var users []userJSON
	listRes.Decode(t, &users)
	foundAdmin, foundCarol := false, false
	for _, u := range users {
		if u.Username == "admin" && u.IsAdmin {
			foundAdmin = true
		}
		if u.Username == "carol" && !u.IsAdmin {
			foundCarol = true
		}
	}
	if !foundAdmin || !foundCarol {
		t.Errorf("user list missing admin/carol: %+v", users)
	}
	detail := admin.Post("/api/v1/users/detail?user_id=" + carolID)
	detail.ExpectStatus(t, http.StatusOK)
	if u := decodeUser(t, detail); u.Username != "carol" || u.IsAdmin {
		t.Errorf("unexpected detail: %+v", u)
	}
	admin.Post("/api/v1/users/detail?user_id="+uuid.NewString()).ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)
	admin.Post("/api/v1/users/detail?user_id=not-a-uuid").ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	admin.Post("/api/v1/users/detail").ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)

	// 修改显示名。
	upd := admin.PostJSON("/api/v1/users/update?user_id="+carolID, map[string]any{"display_name": "Carol Chen"})
	upd.ExpectStatus(t, http.StatusOK)
	if u := decodeUser(t, upd); u.DisplayName != "Carol Chen" || !u.Enabled {
		t.Errorf("unexpected updated user: %+v", u)
	}
	// 无字段 / 空 display_name / 未知字段 → 422。
	admin.PostJSON("/api/v1/users/update?user_id="+carolID, map[string]any{}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	admin.PostJSON("/api/v1/users/update?user_id="+carolID, map[string]any{"display_name": ""}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	admin.PostJSON("/api/v1/users/update?user_id="+carolID, map[string]any{"is_admin": true}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	// 更新未知用户 → 404。
	admin.PostJSON("/api/v1/users/update?user_id="+uuid.NewString(), map[string]any{"enabled": false}).ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)

	// 停用 carol：立即撤销其会话、refresh、PAT。
	carolClient := h.LoginAs("carol", "CarolPass123")
	patRes := carolClient.PostJSON("/api/v1/pats/create", map[string]any{"name": "cli"})
	patRes.ExpectStatus(t, http.StatusCreated)
	var patBody struct {
		Token string `json:"token"`
	}
	patRes.Decode(t, &patBody)
	carolPAT := h.NewClient()
	carolPAT.Token = patBody.Token
	carolPAT.Me().ExpectStatus(t, http.StatusOK)
	// carol 另有一个 session-only 客户端，用于验证 session 停用后 403。
	carolSess2 := h.NewClient()
	carolSess2.Login("carol", "CarolPass123").ExpectStatus(t, http.StatusOK)

	dis := admin.PostJSON("/api/v1/users/update?user_id="+carolID, map[string]any{"enabled": false})
	dis.ExpectStatus(t, http.StatusOK)
	if u := decodeUser(t, dis); u.Enabled {
		t.Error("user should be disabled")
	}
	carolClient.Me().ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthAccountDisabled)
	carolPAT.Me().ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthAccountDisabled)
	carolSess2.Me().ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthAccountDisabled)
	// 停用用户不能登录。
	h.NewClient().Login("carol", "CarolPass123").ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthAccountDisabled)

	// 重新启用：可登录；旧 PAT/session 已撤销不复活；未过期 JWT 可再次使用。
	en := admin.PostJSON("/api/v1/users/update?user_id="+carolID, map[string]any{"enabled": true})
	en.ExpectStatus(t, http.StatusOK)
	if u := decodeUser(t, en); !u.Enabled {
		t.Error("user should be re-enabled")
	}
	carolClient.Me().ExpectStatus(t, http.StatusOK) // 未过期 JWT，用户已重新启用
	carolPAT.Me().ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthTokenInvalid)
	carolSess2.Me().ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)
	h.NewClient().Login("carol", "CarolPass123").ExpectStatus(t, http.StatusOK)

	// 预置 admin 保护：禁止停用；写 user.disable deny 审计。
	protect := admin.PostJSON("/api/v1/users/update?user_id="+h.AdminUser.UserID.String(), map[string]any{"enabled": false})
	protect.ExpectProblem(t, http.StatusForbidden, apperr.CodeAccessDenied)
	if u := h.UserByUsername("admin"); !u.Enabled {
		t.Error("bootstrap admin must remain enabled")
	}

	// 管理员重置 carol 密码：新初始密码、强制改密、旧 session/refresh 撤销、旧密码失效。
	reset := admin.Post("/api/v1/users/password-reset?user_id=" + carolID)
	reset.ExpectStatus(t, http.StatusOK)
	var resetBody struct {
		NewPassword string `json:"new_password"`
	}
	reset.Decode(t, &resetBody)
	if err := appValidate(resetBody.NewPassword); err != nil {
		t.Fatalf("reset password violates policy: %v", err)
	}
	h.NewClient().Login("carol", "CarolPass123").ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthInvalidCredentials)
	rs := h.NewClient()
	rl := rs.Login("carol", resetBody.NewPassword)
	rl.ExpectStatus(t, http.StatusOK)
	var rlr struct {
		PasswordChangeRequired bool `json:"password_change_required"`
	}
	rl.Decode(t, &rlr)
	if !rlr.PasswordChangeRequired {
		t.Error("login after password reset must require password change")
	}
	// 重置未知用户 → 404。
	admin.Post("/api/v1/users/password-reset?user_id="+uuid.NewString()).ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)

	// 审计：user.create/update/disable/enable/password_reset 与 admin 保护 deny。
	count := func(action, decision, reason string) int {
		n := 0
		for _, ev := range h.AuditEvents(action) {
			if ev.Actor.Type == "user" && ev.Actor.ID == h.AdminUser.UserID.String() && ev.Decision == decision && (reason == "" || ev.Reason == reason) {
				n++
			}
		}
		return n
	}
	if n := count(audit.ActionUserCreate, "recorded", ""); n != 1 {
		t.Errorf("user.create audits=%d want 1", n)
	}
	if n := count(audit.ActionUserUpdate, "recorded", ""); n != 1 {
		t.Errorf("user.update audits=%d want 1", n)
	}
	if n := count(audit.ActionUserDisable, "recorded", ""); n != 1 {
		t.Errorf("user.disable audits=%d want 1", n)
	}
	if n := count(audit.ActionUserEnable, "recorded", ""); n != 1 {
		t.Errorf("user.enable audits=%d want 1", n)
	}
	if n := count(audit.ActionUserPasswordReset, "recorded", ""); n != 1 {
		t.Errorf("user.password_reset audits=%d want 1", n)
	}
	if n := count(audit.ActionUserDisable, "deny", "admin_protected"); n != 1 {
		t.Errorf("admin_protected deny audits=%d want 1", n)
	}
	// 审计事件 resource 指向目标用户，且不含密码/哈希。
	for _, ev := range h.AuditEvents(audit.ActionUserCreate) {
		if ev.Resource.Type != "user" || ev.Resource.ID != carolID {
			t.Errorf("user.create audit resource=%+v want user/%s", ev.Resource, carolID)
		}
	}
	for _, action := range []string{audit.ActionUserCreate, audit.ActionUserPasswordReset} {
		for _, ev := range h.AuditEvents(action) {
			raw := ev.Reason + ev.Resource.ID
			if strings.Contains(raw, "Pass") || strings.Contains(raw, "$2a$") {
				t.Errorf("audit event leaks sensitive data: %+v", ev)
			}
		}
	}
}

func TestGroupManagement(t *testing.T) {
	h := NewHarness(t)
	admin := h.AdminClient()
	charlie := h.SeedUser("charlie", "Charlie")
	bob := h.SeedUser("bob", "Bob")
	alice := h.SeedUser("alice", "Alice")
	charlieClient := h.UserClient("charlie")
	bobClient := h.UserClient("bob")
	aliceClient := h.UserClient("alice")

	// 创建组：admin 指定 owner；owner 不自动成为成员。
	createRes := admin.PostJSON("/api/v1/groups/create", map[string]string{"name": "运营组", "owner_id": charlie.UserID.String()})
	createRes.ExpectStatus(t, http.StatusCreated)
	var group struct {
		GroupID   string   `json:"group_id"`
		Name      string   `json:"name"`
		Owner     userRefJ `json:"owner"`
		CreatedAt string   `json:"created_at"`
	}
	createRes.Decode(t, &group)
	if group.GroupID == "" || group.Name != "运营组" || group.Owner.UserID != charlie.UserID.String() || group.Owner.DisplayName != "Charlie" || group.CreatedAt == "" {
		t.Fatalf("unexpected group: %+v", group)
	}

	// 校验：空名称、未知 owner、非法 owner_id。
	admin.PostJSON("/api/v1/groups/create", map[string]string{"name": "", "owner_id": charlie.UserID.String()}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	admin.PostJSON("/api/v1/groups/create", map[string]string{"name": "x", "owner_id": uuid.NewString()}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	admin.PostJSON("/api/v1/groups/create", map[string]string{"name": "x", "owner_id": "bad"}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	admin.PostJSON("/api/v1/groups/create", map[string]any{"name": "x", "owner_id": charlie.UserID.String(), "extra": 1}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)

	// 列表：任意登录用户可见；含 owner 引用。
	var list []struct {
		GroupID string   `json:"group_id"`
		Name    string   `json:"name"`
		Owner   userRefJ `json:"owner"`
	}
	aliceClient.Post("/api/v1/groups/list").ExpectStatus(t, http.StatusOK)
	aliceClient.Post("/api/v1/groups/list").Decode(t, &list)
	if len(list) != 1 || list[0].GroupID != group.GroupID || list[0].Owner.UserID != charlie.UserID.String() {
		t.Errorf("unexpected group list: %+v", list)
	}
	// 任意登录用户可读详情；未知/非法 → 404/422。
	aliceClient.Post("/api/v1/groups/detail?group_id="+group.GroupID).ExpectStatus(t, http.StatusOK)
	aliceClient.Post("/api/v1/groups/detail?group_id="+uuid.NewString()).ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)
	aliceClient.Post("/api/v1/groups/detail?group_id=bad").ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)

	// 成员列表：仅 admin 或组 owner；owner 不自动是成员。
	admin.Post("/api/v1/groups/members/list?group_id="+group.GroupID).ExpectStatus(t, http.StatusOK)
	var members []userJSON
	charlieClient.Post("/api/v1/groups/members/list?group_id="+group.GroupID).Decode(t, &members)
	if len(members) != 0 {
		t.Errorf("new group must have no members, got %+v", members)
	}
	bobClient.Post("/api/v1/groups/members/list?group_id="+group.GroupID).ExpectProblem(t, http.StatusForbidden, apperr.CodeAccessDenied)
	aliceClient.Post("/api/v1/groups/members/list?group_id="+group.GroupID).ExpectProblem(t, http.StatusForbidden, apperr.CodeAccessDenied)

	// 组 owner 加成员 bob；非 owner（bob）不能加人。
	charlieClient.PostJSON("/api/v1/groups/members/add?group_id="+group.GroupID, map[string]string{"user_id": bob.UserID.String()}).ExpectStatus(t, http.StatusNoContent)
	bobClient.PostJSON("/api/v1/groups/members/add?group_id="+group.GroupID, map[string]string{"user_id": alice.UserID.String()}).ExpectProblem(t, http.StatusForbidden, apperr.CodeAccessDenied)
	// 重复添加幂等，不重复审计。
	charlieClient.PostJSON("/api/v1/groups/members/add?group_id="+group.GroupID, map[string]string{"user_id": bob.UserID.String()}).ExpectStatus(t, http.StatusNoContent)
	// 不存在的用户 → 422。
	charlieClient.PostJSON("/api/v1/groups/members/add?group_id="+group.GroupID, map[string]string{"user_id": uuid.NewString()}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	// 非法 user_id → 422。
	charlieClient.PostJSON("/api/v1/groups/members/add?group_id="+group.GroupID, map[string]string{"user_id": "bad"}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)

	members = nil
	charlieClient.Post("/api/v1/groups/members/list?group_id="+group.GroupID).Decode(t, &members)
	if len(members) != 1 || members[0].UserID != bob.UserID.String() {
		t.Errorf("unexpected members after add: %+v", members)
	}
	// admin 也能查看成员并移除。
	admin.Post("/api/v1/groups/members/list?group_id="+group.GroupID).ExpectStatus(t, http.StatusOK)
	admin.Post("/api/v1/groups/members/remove?group_id="+group.GroupID+"&user_id="+bob.UserID.String()).ExpectStatus(t, http.StatusNoContent)
	// 非成员移除幂等；无权限者 403。
	admin.Post("/api/v1/groups/members/remove?group_id="+group.GroupID+"&user_id="+bob.UserID.String()).ExpectStatus(t, http.StatusNoContent)
	aliceClient.Post("/api/v1/groups/members/remove?group_id="+group.GroupID+"&user_id="+alice.UserID.String()).ExpectProblem(t, http.StatusForbidden, apperr.CodeAccessDenied)

	// 修改组名/owner：仅 admin。
	aliceClient.PostJSON("/api/v1/groups/update?group_id="+group.GroupID, map[string]any{"name": "x"}).ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthForbidden)
	upd := admin.PostJSON("/api/v1/groups/update?group_id="+group.GroupID, map[string]any{"name": "运营组2", "owner_id": alice.UserID.String()})
	upd.ExpectStatus(t, http.StatusOK)
	var updated struct {
		Name  string   `json:"name"`
		Owner userRefJ `json:"owner"`
	}
	upd.Decode(t, &updated)
	if updated.Name != "运营组2" || updated.Owner.UserID != alice.UserID.String() || updated.Owner.DisplayName != "Alice" {
		t.Errorf("unexpected updated group: %+v", updated)
	}
	// owner 变更后，原 owner charlie 不再能管理成员；新 owner alice 可以。
	charlieClient.Post("/api/v1/groups/members/list?group_id="+group.GroupID).ExpectProblem(t, http.StatusForbidden, apperr.CodeAccessDenied)
	aliceClient.Post("/api/v1/groups/members/list?group_id="+group.GroupID).ExpectStatus(t, http.StatusOK)
	// 空更新 / 未知 owner / 未知组。
	admin.PostJSON("/api/v1/groups/update?group_id="+group.GroupID, map[string]any{}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	admin.PostJSON("/api/v1/groups/update?group_id="+group.GroupID, map[string]any{"owner_id": uuid.NewString()}).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	admin.PostJSON("/api/v1/groups/update?group_id="+uuid.NewString(), map[string]any{"name": "x"}).ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)
	// 非法 group_id。
	admin.Post("/api/v1/groups/members/list?group_id=bad").ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)

	// 审计：group.create、group.update、member_add ×1、member_remove ×1。
	by := func(action, actorID string, decision string) int {
		n := 0
		for _, ev := range h.AuditEvents(action) {
			if ev.Actor.ID == actorID && ev.Decision == decision && ev.Resource.Type == "group" && ev.Resource.ID == group.GroupID {
				n++
			}
		}
		return n
	}
	if n := by(audit.ActionGroupCreate, h.AdminUser.UserID.String(), "recorded"); n != 1 {
		t.Errorf("group.create audits=%d want 1", n)
	}
	if n := by(audit.ActionGroupUpdate, h.AdminUser.UserID.String(), "recorded"); n != 1 {
		t.Errorf("group.update audits=%d want 1", n)
	}
	if n := by(audit.ActionGroupMemberAdd, charlie.UserID.String(), "recorded"); n != 1 {
		t.Errorf("group.member_add audits=%d want 1", n)
	}
	if n := by(audit.ActionGroupMemberRemove, h.AdminUser.UserID.String(), "recorded"); n != 1 {
		t.Errorf("group.member_remove audits=%d want 1", n)
	}
}

// TestGroupMemberCandidates 覆盖“添加用户到组”的候选用户接口：仅 admin 或组 owner 可查询，
// 候选仅含启用且尚未在组内的用户，按 username/user_id 升序；查询只读、不写审计；
// 未认证 401、缺/非法 group_id 422、组不存在 404；既有 /users/list 仍仅 admin。
func TestGroupMemberCandidates(t *testing.T) {
	h := NewHarness(t)
	admin := h.AdminClient()
	charlie := h.SeedUser("charlie", "Charlie")
	bob := h.SeedUser("bob", "Bob")
	h.SeedUser("alice", "Alice")
	dave := h.SeedUser("dave", "Dave")
	h.SeedUser("zed", "Zed")
	charlieClient := h.UserClient("charlie")
	bobClient := h.UserClient("bob")
	aliceClient := h.UserClient("alice")

	createRes := admin.PostJSON("/api/v1/groups/create", map[string]string{"name": "候选组", "owner_id": charlie.UserID.String()})
	createRes.ExpectStatus(t, http.StatusCreated)
	var group struct {
		GroupID string `json:"group_id"`
	}
	createRes.Decode(t, &group)
	candidatesPath := "/api/v1/groups/members/candidates?group_id=" + group.GroupID

	// bob 已在组内、dave 已停用：两者都不应出现在候选中。
	admin.PostJSON("/api/v1/groups/members/add?group_id="+group.GroupID, map[string]string{"user_id": bob.UserID.String()}).ExpectStatus(t, http.StatusNoContent)
	admin.PostJSON("/api/v1/users/update?user_id="+dave.UserID.String(), map[string]any{"enabled": false}).ExpectStatus(t, http.StatusOK)

	// 候选查询为只读：不新增任何审计事件。
	before := countRows(t, h, `SELECT count(*) FROM audit_events`)

	// admin 与组 owner 均可查询；候选仅启用、非系统管理员且非成员（alice、charlie、zed），按 username 升序。
	wantNames := "alice,charlie,zed"
	for _, tc := range []struct {
		name   string
		client *Client
	}{
		{name: "admin", client: admin},
		{name: "owner", client: charlieClient},
	} {
		res := tc.client.Post(candidatesPath)
		res.ExpectStatus(t, http.StatusOK)
		if raw := res.Text(); strings.Contains(raw, "password") || strings.Contains(raw, "$2a$") {
			t.Errorf("%s: candidates must not expose password data: %s", tc.name, raw)
		}
		var users []userJSON
		res.Decode(t, &users)
		names := make([]string, 0, len(users))
		for _, u := range users {
			if !u.Enabled {
				t.Errorf("%s: candidate %q must be enabled", tc.name, u.Username)
			}
			if u.IsAdmin {
				t.Errorf("%s: candidate %q must not be admin", tc.name, u.Username)
			}
			if u.UserID == bob.UserID.String() || u.UserID == dave.UserID.String() || u.UserID == h.AdminUser.UserID.String() {
				t.Errorf("%s: candidate %q must be excluded", tc.name, u.Username)
			}
			if u.CreatedAt == "" {
				t.Errorf("%s: candidate %q missing created_at", tc.name, u.Username)
			}
			names = append(names, u.Username)
		}
		if got := strings.Join(names, ","); got != wantNames {
			t.Errorf("%s: candidate usernames=%q want %q", tc.name, got, wantNames)
		}
	}

	// 普通成员（bob）与非 owner（alice）→ 403 access.denied。
	bobClient.Post(candidatesPath).ExpectProblem(t, http.StatusForbidden, apperr.CodeAccessDenied)
	aliceClient.Post(candidatesPath).ExpectProblem(t, http.StatusForbidden, apperr.CodeAccessDenied)

	// 未认证 → 401 login_required（沿用 requireUser 行为）。
	h.NewClient().Post(candidatesPath).ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)

	// 缺/非法 group_id → 422 validation.failed。
	admin.Post("/api/v1/groups/members/candidates").ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	admin.Post("/api/v1/groups/members/candidates?group_id=bad").ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	admin.Post("/api/v1/groups/members/candidates?group_id="+uuid.Nil.String()).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)

	// 组不存在 → 404 resource.not_found。
	admin.Post("/api/v1/groups/members/candidates?group_id="+uuid.NewString()).ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)
	charlieClient.Post("/api/v1/groups/members/candidates?group_id="+uuid.NewString()).ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)

	// 既有规则不变：/users/list 仍仅 admin；普通成员与组 owner 都 403 auth.forbidden。
	for _, client := range []*Client{charlieClient, bobClient, aliceClient} {
		client.Post("/api/v1/users/list").ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthForbidden)
	}
	admin.Post("/api/v1/users/list").ExpectStatus(t, http.StatusOK)

	if after := countRows(t, h, `SELECT count(*) FROM audit_events`); after != before {
		t.Errorf("candidate queries must not create audit events: before=%d after=%d", before, after)
	}

	// 移出组后重新成为候选（排除仅基于当前成员关系）。
	admin.Post("/api/v1/groups/members/remove?group_id="+group.GroupID+"&user_id="+bob.UserID.String()).ExpectStatus(t, http.StatusNoContent)
	res := charlieClient.Post(candidatesPath)
	res.ExpectStatus(t, http.StatusOK)
	var afterRemove []userJSON
	res.Decode(t, &afterRemove)
	gotNames := make([]string, 0, len(afterRemove))
	for _, u := range afterRemove {
		gotNames = append(gotNames, u.Username)
	}
	if got := strings.Join(gotNames, ","); got != "alice,bob,charlie,zed" {
		t.Errorf("candidates after remove=%q want alice,bob,charlie,zed", got)
	}

	// 系统管理员不能作为组成员候选，也不能被直接加入用户组（admin 或组 owner 调用均拒绝）。
	for _, tc := range []struct {
		name   string
		client *Client
	}{
		{name: "admin", client: admin},
		{name: "owner", client: charlieClient},
	} {
		res := tc.client.PostJSON("/api/v1/groups/members/add?group_id="+group.GroupID, map[string]string{"user_id": h.AdminUser.UserID.String()})
		res.ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	}
	var adminMemberships int
	if err := h.Pool.QueryRow(context.Background(), `SELECT count(*) FROM group_members WHERE group_id = $1 AND user_id = $2`, group.GroupID, h.AdminUser.UserID).Scan(&adminMemberships); err != nil {
		t.Fatalf("query admin membership: %v", err)
	}
	if adminMemberships != 0 {
		t.Errorf("admin must not be a group member, got %d rows", adminMemberships)
	}
}

type userRefJ struct {
	UserID      string `json:"user_id"`
	DisplayName string `json:"display_name"`
}
