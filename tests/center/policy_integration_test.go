package center

import (
	"context"
	"testing"
	"time"

	"github.com/original-coding/feedstock/src/core/model"
	"github.com/original-coding/feedstock/src/core/policy"
)

// 本文件用真实 PostgreSQL + SQL seed 验证 policy.LoadUserGrants 与可见性/原文访问/
// 访问状态/管理权矩阵：L1/L2 × public/restricted/hidden × owner/admin/普通/组成员/
// 授权/隐藏/移除/过期/待审批/动态组/并集。

func (h *Harness) grantsFor(u model.User) *policy.UserGrants {
	h.T.Helper()
	ug, err := policy.LoadUserGrants(context.Background(), h.Pool, u.UserID, h.Now())
	if err != nil {
		h.T.Fatalf("LoadUserGrants(%s): %v", u.Username, err)
	}
	return ug
}

func TestPolicyMatrixWithDatabaseGrants(t *testing.T) {
	h := NewHarness(t)
	admin := h.AdminUser
	alice := h.SeedUser("alice", "Alice")       // 所有项目 owner
	bob := h.SeedUser("bob", "Bob")             // 普通用户（含 view/pending/过期/隐藏/移除授权）
	charlie := h.SeedUser("charlie", "Charlie") // 两个组的成员
	dave := h.SeedUser("dave", "Dave")          // 动态组成员
	eve := h.SeedUser("eve", "Eve")             // 项目级 manage_grants
	frank := h.SeedUser("frank", "Frank")       // 项目级 fetch_raw + pending
	grace := h.SeedUser("grace", "Grace")       // 文件级 manage_grants（仅 rRestL2）

	conn, _ := h.SeedConnector(alice.UserID)
	pub := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "pub", Discoverability: "public"})
	rest := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "rest", Discoverability: "restricted"})
	hid := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "hid", Discoverability: "hidden"})
	absProj := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "absproj", Discoverability: "restricted"})

	mk := func(p model.Project, path, class, disc string, present bool) model.File {
		return h.SeedFile(SeedFileSpec{ProjectID: p.ProjectID, Path: path, Classification: class, Discoverability: disc, Present: &present})
	}
	// Ppub 文件。
	pubL1 := mk(pub, "pubL1", "L1", "public", true)
	pubL2 := mk(pub, "pubL2", "L2", "public", true)
	restL1 := mk(pub, "restL1", "L1", "restricted", true)
	restL2 := mk(pub, "restL2", "L2", "restricted", true)
	hidL1 := mk(pub, "hidL1", "L1", "hidden", true)
	hidL2 := mk(pub, "hidL2", "L2", "hidden", true)
	absent := mk(pub, "absent", "L1", "public", false)
	// Prest 文件。
	rPubL1 := mk(rest, "rPubL1", "L1", "public", true)
	rPubL2 := mk(rest, "rPubL2", "L2", "public", true)
	rRestL1 := mk(rest, "rRestL1", "L1", "restricted", true)
	rRestL2 := mk(rest, "rRestL2", "L2", "restricted", true)
	rHidL2 := mk(rest, "rHidL2", "L2", "hidden", true)
	// Phid 文件。
	hPubL1 := mk(hid, "hPubL1", "L1", "public", true)
	hL2 := mk(hid, "hL2", "L2", "public", true)
	// Pabs 只有已移除文件。
	abs1 := mk(absProj, "abs1", "L1", "public", false)
	_ = absent

	// 组与授权。
	g1 := h.SeedGroup("viewers", alice.UserID)
	h.AddGroupMember(g1.GroupID, charlie.UserID)
	g2 := h.SeedGroup("extras", alice.UserID)
	h.AddGroupMember(g2.GroupID, charlie.UserID)
	g3 := h.SeedGroup("dynamic", alice.UserID)

	h.SeedGrant(SeedGrantSpec{SubjectType: "group", SubjectID: g1.GroupID, Action: "view", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: pub.ProjectID}}})
	h.SeedGrant(SeedGrantSpec{SubjectType: "group", SubjectID: g1.GroupID, Action: "fetch_raw", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: rest.ProjectID}}})
	h.SeedGrant(SeedGrantSpec{SubjectType: "group", SubjectID: g2.GroupID, Action: "fetch_raw", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: pub.ProjectID, FileID: &pubL2.FileID}}})
	h.SeedGrant(SeedGrantSpec{SubjectType: "group", SubjectID: g3.GroupID, Action: "view", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: rest.ProjectID}}})

	// bob：文件级 view + pending fetch_raw（restL2）；过期 active/pending（pubL2）；隐藏项目 view；移除文件 view。
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: bob.UserID, Action: "view", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: pub.ProjectID, FileID: &restL2.FileID}}})
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: bob.UserID, Action: "fetch_raw", State: "pending",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: pub.ProjectID, FileID: &restL2.FileID}}})
	past := h.Now().Add(-time.Hour)
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: bob.UserID, Action: "fetch_raw", State: "active",
		ExpiresAt: &past,
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: pub.ProjectID, FileID: &pubL2.FileID}}})
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: bob.UserID, Action: "fetch_raw", State: "pending",
		PendingExpiresAt: &past,
		Resources:        []SeedGrantResourceSpec{{Type: "file", ProjectID: pub.ProjectID, FileID: &pubL2.FileID}}})
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: bob.UserID, Action: "view", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: hid.ProjectID}}})
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: bob.UserID, Action: "view", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: pub.ProjectID, FileID: &absent.FileID}}})
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: bob.UserID, Action: "view", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: absProj.ProjectID, FileID: &abs1.FileID}}})

	// eve：项目级 manage_grants on Prest。
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: eve.UserID, Action: "manage_grants", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: rest.ProjectID}}})

	// frank：项目级 fetch_raw on Prest；pending fetch_raw on pubL2。
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: frank.UserID, Action: "fetch_raw", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: rest.ProjectID}}})
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: frank.UserID, Action: "fetch_raw", State: "pending",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: pub.ProjectID, FileID: &pubL2.FileID}}})

	// grace：文件级 manage_grants on rRestL2（可管理该文件授权，不可更新文件摘要）。
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: grace.UserID, Action: "manage_grants", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: rest.ProjectID, FileID: &rRestL2.FileID}}})

	// admin：即使对 hidden 文件持有有效 fetch_raw 授权，也不能取原文（授权记录保留）。
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: admin.UserID, Action: "fetch_raw", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: rest.ProjectID, FileID: &rHidL2.FileID}}})

	users := map[string]model.User{
		"owner": alice, "admin": admin, "bob": bob, "charlie": charlie, "dave": dave, "eve": eve, "frank": frank, "grace": grace,
	}
	grants := map[string]*policy.UserGrants{}
	for name, u := range users {
		grants[name] = h.grantsFor(u)
	}

	// ---- 项目可见性 ----
	type projRow struct {
		user string
		proj model.Project
		want bool
	}
	projRows := []projRow{
		{"owner", pub, true}, {"admin", pub, true}, {"bob", pub, true}, {"charlie", pub, true}, {"dave", pub, true}, {"eve", pub, true}, {"frank", pub, true},
		{"owner", rest, true}, {"admin", rest, true}, {"bob", rest, false}, {"charlie", rest, true}, {"dave", rest, false}, {"eve", rest, true}, {"frank", rest, true},
		{"owner", hid, true}, {"admin", hid, true}, {"bob", hid, false}, {"charlie", hid, false}, {"dave", hid, false}, {"eve", hid, false}, {"frank", hid, false},
		{"owner", absProj, true}, {"admin", absProj, true}, {"bob", absProj, false}, {"charlie", absProj, false}, {"eve", absProj, false},
	}
	for _, r := range projRows {
		u := users[r.user]
		if got := policy.CanSeeProject(&u, &r.proj, grants[r.user]); got != r.want {
			t.Errorf("CanSeeProject(%s, %s)=%v want %v", r.user, r.proj.ProjectName, got, r.want)
		}
	}

	// ---- 文件可见性 / 原文权限 / 访问状态 ----
	type fileRow struct {
		user   string
		proj   model.Project
		file   model.File
		see    bool
		fetch  bool
		status string
	}
	rows := []fileRow{
		// Ppub：public 文件
		{"owner", pub, pubL1, true, true, "owner"},
		{"admin", pub, pubL1, true, true, "direct"},
		{"bob", pub, pubL1, true, true, "direct"},
		{"charlie", pub, pubL1, true, true, "direct"},
		{"eve", pub, pubL1, true, true, "direct"},
		{"frank", pub, pubL1, true, true, "direct"},
		{"dave", pub, pubL1, true, true, "direct"},
		{"owner", pub, pubL2, true, true, "owner"},
		{"admin", pub, pubL2, true, false, "requestable"},
		{"bob", pub, pubL2, true, false, "requestable"}, // 过期 active/pending 均不生效
		{"charlie", pub, pubL2, true, true, "granted"},  // g2 文件级 fetch_raw
		{"eve", pub, pubL2, true, false, "requestable"},
		{"frank", pub, pubL2, true, false, "pending"},
		{"dave", pub, pubL2, true, false, "requestable"},
		// Ppub：restricted 文件（需授权）
		{"owner", pub, restL1, true, true, "owner"},
		{"admin", pub, restL1, true, true, "direct"},
		{"bob", pub, restL1, false, false, "requestable"},
		{"charlie", pub, restL1, true, true, "direct"}, // g1 项目级 view
		{"eve", pub, restL1, false, false, "requestable"},
		{"frank", pub, restL1, false, false, "requestable"},
		{"owner", pub, restL2, true, true, "owner"},
		{"admin", pub, restL2, true, false, "requestable"},
		{"bob", pub, restL2, true, false, "pending"}, // view + pending fetch_raw
		{"charlie", pub, restL2, true, false, "requestable"},
		{"eve", pub, restL2, false, false, "requestable"},
		{"frank", pub, restL2, false, false, "requestable"},
		// Ppub：hidden 文件（仅 owner/admin 可见；非 owner 一律不可取，含 admin 与持授权）
		{"owner", pub, hidL1, true, true, "owner"},
		{"admin", pub, hidL1, true, false, "requestable"},
		{"bob", pub, hidL1, false, false, "requestable"},
		{"charlie", pub, hidL1, false, false, "requestable"},
		{"owner", pub, hidL2, true, true, "owner"},
		{"admin", pub, hidL2, true, false, "requestable"},
		{"bob", pub, hidL2, false, false, "requestable"},
		{"charlie", pub, hidL2, false, false, "requestable"},
		// 已移除文件：所有人不可见、不可取、不可更新。
		{"owner", pub, absent, false, false, "owner"},
		{"admin", pub, absent, false, false, "requestable"},
		{"bob", pub, absent, false, false, "requestable"}, // 授权保留但文件不在快照；状态不用于展示
		// Prest：restricted 项目
		{"owner", rest, rPubL1, true, true, "owner"},
		{"admin", rest, rPubL1, true, true, "direct"},
		{"bob", rest, rPubL1, false, false, "requestable"},
		{"charlie", rest, rPubL1, true, true, "direct"},
		{"eve", rest, rPubL1, true, true, "direct"},
		{"frank", rest, rPubL1, true, true, "direct"},
		{"dave", rest, rPubL1, false, false, "requestable"},
		{"owner", rest, rPubL2, true, true, "owner"},
		{"admin", rest, rPubL2, true, false, "requestable"},
		{"bob", rest, rPubL2, false, false, "requestable"},
		{"charlie", rest, rPubL2, true, true, "granted"}, // g1 项目级 fetch_raw
		{"eve", rest, rPubL2, true, false, "requestable"},
		{"frank", rest, rPubL2, true, true, "granted"},
		{"dave", rest, rPubL2, false, false, "requestable"},
		{"owner", rest, rRestL1, true, true, "owner"},
		{"admin", rest, rRestL1, true, true, "direct"},
		{"bob", rest, rRestL1, false, false, "requestable"},
		{"charlie", rest, rRestL1, true, true, "direct"},
		{"eve", rest, rRestL1, true, true, "direct"},   // manage_grants 视同 view
		{"frank", rest, rRestL1, true, true, "direct"}, // 项目级 fetch_raw
		{"owner", rest, rRestL2, true, true, "owner"},
		{"admin", rest, rRestL2, true, false, "requestable"},
		{"bob", rest, rRestL2, false, false, "requestable"},
		{"charlie", rest, rRestL2, true, true, "granted"},
		{"eve", rest, rRestL2, true, false, "requestable"},
		{"frank", rest, rRestL2, true, true, "granted"},
		// hidden 文件：admin 即使持有有效 fetch_raw 授权也不可取；非 owner 状态不得为 direct/granted。
		{"owner", rest, rHidL2, true, true, "owner"},
		{"admin", rest, rHidL2, true, false, "requestable"},
		{"charlie", rest, rHidL2, false, false, "requestable"},
		{"eve", rest, rHidL2, false, false, "requestable"},
		{"frank", rest, rHidL2, false, false, "requestable"},
		// Phid：hidden 项目（有 view 授权也不能解除隐藏）；admin 可见描述符但不可取（含 L1）。
		{"owner", hid, hPubL1, true, true, "owner"},
		{"admin", hid, hPubL1, true, false, "requestable"},
		{"bob", hid, hPubL1, false, false, "requestable"},
		{"charlie", hid, hPubL1, false, false, "requestable"},
		{"owner", hid, hL2, true, true, "owner"},
		{"admin", hid, hL2, true, false, "requestable"},
		{"bob", hid, hL2, false, false, "requestable"},
		// Pabs：仅已移除文件
		{"owner", absProj, abs1, false, false, "owner"},
		{"admin", absProj, abs1, false, false, "requestable"},
		{"bob", absProj, abs1, false, false, "requestable"},
	}
	for _, r := range rows {
		u := users[r.user]
		ug := grants[r.user]
		if got := policy.CanSeeFile(&u, &r.proj, &r.file, ug); got != r.see {
			t.Errorf("CanSeeFile(%s, %s/%s)=%v want %v", r.user, r.proj.ProjectName, r.file.Path, got, r.see)
		}
		if got := policy.CanFetchRaw(&u, &r.proj, &r.file, ug); got != r.fetch {
			t.Errorf("CanFetchRaw(%s, %s/%s)=%v want %v", r.user, r.proj.ProjectName, r.file.Path, got, r.fetch)
		}
		if got := policy.FileAccessStatus(&u, &r.proj, &r.file, ug); got != r.status {
			t.Errorf("FileAccessStatus(%s, %s/%s)=%q want %q", r.user, r.proj.ProjectName, r.file.Path, got, r.status)
		}
	}

	// ---- AccessSummary（传入“考虑中的文件集合”，调用方已做可见性过滤）----
	summaryCases := []struct {
		name   string
		user   string
		proj   model.Project
		files  []model.File
		expect string
	}{
		{"empty", "bob", pub, nil, "requestable"},
		{"owner all", "owner", pub, []model.File{pubL1, pubL2, restL2}, "direct"},
		{"bob partial", "bob", pub, []model.File{pubL1, pubL2}, "partial"}, // pubL1 direct, pubL2 requestable
		{"bob requestable", "bob", pub, []model.File{pubL2}, "requestable"},
		{"bob restL2 pending only", "bob", pub, []model.File{restL2}, "requestable"},
		{"bob pubL1+restL2", "bob", pub, []model.File{pubL1, restL2}, "partial"},
		{"charlie Prest all direct", "charlie", rest, []model.File{rPubL1, rPubL2, rRestL1, rRestL2}, "direct"},
		{"frank pending pubL2", "frank", pub, []model.File{pubL2}, "requestable"},
		{"frank Prest direct", "frank", rest, []model.File{rPubL2, rRestL2}, "direct"},
		{"eve Prest L2 requestable", "eve", rest, []model.File{rRestL2}, "requestable"},
		{"eve Prest partial", "eve", rest, []model.File{rRestL1, rRestL2}, "partial"}, // rRestL1 为 L1 可见(direct)，rRestL2 需申请
	}
	for _, sc := range summaryCases {
		u := users[sc.user]
		if got := policy.AccessSummary(&u, &sc.proj, sc.files, grants[sc.user]); got != sc.expect {
			t.Errorf("AccessSummary(%s): got %q want %q", sc.name, got, sc.expect)
		}
	}

	// ---- 管理权 / 更新权 ----
	type mgRow struct {
		user                                                   string
		proj                                                   model.Project
		file                                                   model.File
		manageProj, manageFile, updateProj, updateFile, change bool
	}
	mgRows := []mgRow{
		{"owner", rest, rRestL2, true, true, true, true, true},
		{"admin", rest, rRestL2, true, true, true, true, true},
		{"eve", rest, rRestL2, true, true, true, true, false}, // manage_grants：可管理/改内容，不可改 discoverability
		{"eve", rest, rHidL2, true, false, true, false, false},
		{"eve", rest, rPubL1, true, true, true, true, false},
		{"charlie", rest, rRestL2, false, false, false, false, false}, // 仅 fetch_raw 授权
		{"charlie", pub, pubL2, false, false, false, false, false},    // 仅文件级 fetch_raw
		{"bob", pub, restL2, false, false, false, false, false},       // 仅 view + pending
		{"frank", rest, rRestL2, false, false, false, false, false},   // fetch_raw 不产生管理权
		{"owner", pub, absent, true, true, true, false, true},         // 已移除文件 owner 也不可更新（不可见）
		{"grace", rest, rRestL2, false, true, false, false, false},    // 文件级 manage_grants：只管理该文件授权，不可更新摘要
	}
	for _, r := range mgRows {
		u := users[r.user]
		ug := grants[r.user]
		if got := policy.CanManageProjectGrants(&u, &r.proj, ug); got != r.manageProj {
			t.Errorf("CanManageProjectGrants(%s, %s)=%v want %v", r.user, r.proj.ProjectName, got, r.manageProj)
		}
		if got := policy.CanManageFileGrants(&u, &r.proj, &r.file, ug); got != r.manageFile {
			t.Errorf("CanManageFileGrants(%s, %s/%s)=%v want %v", r.user, r.proj.ProjectName, r.file.Path, got, r.manageFile)
		}
		if got := policy.CanUpdateProject(&u, &r.proj, ug); got != r.updateProj {
			t.Errorf("CanUpdateProject(%s, %s)=%v want %v", r.user, r.proj.ProjectName, got, r.updateProj)
		}
		if got := policy.CanUpdateFile(&u, &r.proj, &r.file, ug); got != r.updateFile {
			t.Errorf("CanUpdateFile(%s, %s/%s)=%v want %v", r.user, r.proj.ProjectName, r.file.Path, got, r.updateFile)
		}
		if got := policy.CanChangeProjectDiscoverability(&u, &r.proj); got != r.change {
			t.Errorf("CanChangeProjectDiscoverability(%s, %s)=%v want %v", r.user, r.proj.ProjectName, got, r.change)
		}
		if got := policy.CanChangeFileDiscoverability(&u, &r.proj); got != r.change {
			t.Errorf("CanChangeFileDiscoverability(%s, %s)=%v want %v", r.user, r.proj.ProjectName, got, r.change)
		}
	}

	// ---- LoadUserGrants 细节：过期/移除过滤、并集、隐藏项目授权保留 ----
	// bob：Active 含 restL2 view；Pendings 含 restL2 fetch_raw；不含过期 pubL2 授权与移除文件授权。
	if !policy.HasActiveGrant(grants["bob"].Active, pub.ProjectID, &restL2.FileID, model.ActionView) {
		t.Error("bob should have active view on restL2")
	}
	if !policy.HasPendingGrant(grants["bob"].Pending, pub.ProjectID, &restL2.FileID, model.ActionFetchRaw) {
		t.Error("bob should have pending fetch_raw on restL2")
	}
	if policy.HasActiveGrant(grants["bob"].Active, pub.ProjectID, &pubL2.FileID, model.ActionFetchRaw) {
		t.Error("expired active grant on pubL2 must be excluded")
	}
	if policy.HasPendingGrant(grants["bob"].Pending, pub.ProjectID, &pubL2.FileID, model.ActionFetchRaw) {
		t.Error("expired pending grant on pubL2 must be excluded")
	}
	if policy.HasActiveGrant(grants["bob"].Active, pub.ProjectID, &absent.FileID, model.ActionView) {
		t.Error("grant on removed file must be excluded from UserGrants")
	}
	if policy.HasActiveGrant(grants["bob"].Active, absProj.ProjectID, nil, model.ActionView) {
		t.Error("grant on removed file must not make restricted project visible")
	}
	// bob 对 hidden 项目的 view 授权仍在 Active 中（授权保留），但被 hidden 规则阻断。
	if !policy.HasActiveGrant(grants["bob"].Active, hid.ProjectID, nil, model.ActionView) {
		t.Error("hidden project grant should still be loaded (record retained)")
	}
	// admin 对 hidden 文件的 fetch_raw 授权仍加载，但 CanFetchRaw 被 hidden 阻断。
	if !policy.HasActiveGrant(grants["admin"].Active, rest.ProjectID, &rHidL2.FileID, model.ActionFetchRaw) {
		t.Error("admin hidden-file fetch grant should still be loaded (record retained)")
	}
	if policy.CanFetchRaw(&admin, &rest, &rHidL2, grants["admin"]) {
		t.Error("admin must not fetch hidden file even with active fetch_raw grant")
	}
	// charlie：两个组的授权并集。
	if !policy.HasActiveGrant(grants["charlie"].Active, pub.ProjectID, nil, model.ActionView) {
		t.Error("charlie should have g1 view on Ppub")
	}
	if !policy.HasActiveGrant(grants["charlie"].Active, pub.ProjectID, &pubL2.FileID, model.ActionFetchRaw) {
		t.Error("charlie should have g2 fetch_raw on pubL2")
	}
	if !policy.HasActiveGrant(grants["charlie"].Active, rest.ProjectID, nil, model.ActionFetchRaw) {
		t.Error("charlie should have g1 fetch_raw on Prest")
	}
	if policy.HasActiveGrant(grants["charlie"].Active, hid.ProjectID, nil) {
		t.Error("charlie must not have grants on hidden project")
	}
	// dave：组授权动态生效（加入前不可见 → 加入后可读 → 移出后立即失效）。
	if policy.CanSeeProject(&dave, &rest, grants["dave"]) {
		t.Error("dave should not see Prest before joining g3")
	}
	h.AddGroupMember(g3.GroupID, dave.UserID)
	grants["dave"] = h.grantsFor(dave)
	if !policy.CanSeeProject(&dave, &rest, grants["dave"]) {
		t.Error("dave should see Prest after joining g3")
	}
	if !policy.CanSeeFile(&dave, &rest, &rRestL2, grants["dave"]) || policy.CanFetchRaw(&dave, &rest, &rRestL2, grants["dave"]) {
		t.Error("dave should see but not fetch rRestL2 via group view grant")
	}
	if got := policy.FileAccessStatus(&dave, &rest, &rRestL2, grants["dave"]); got != "requestable" {
		t.Errorf("dave rRestL2 status=%q want requestable", got)
	}
	h.RemoveGroupMember(g3.GroupID, dave.UserID)
	grants["dave"] = h.grantsFor(dave)
	if policy.CanSeeProject(&dave, &rest, grants["dave"]) || policy.CanSeeFile(&dave, &rest, &rRestL2, grants["dave"]) {
		t.Error("dave must lose access immediately after leaving group")
	}

	// 组 owner 不自动获得资源访问权（charlie 是 g1 成员，但 g1 owner 是 alice；另建组验证）。
	gOwner := h.SeedGroup("owned-by-bob", bob.UserID)
	h.SeedGrant(SeedGrantSpec{SubjectType: "group", SubjectID: gOwner.GroupID, Action: "view", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: rest.ProjectID}}})
	// bob 是组 owner 但不是成员：不因 owner 身份获得该组授权。
	grants["bob"] = h.grantsFor(bob)
	if policy.HasActiveGrant(grants["bob"].Active, rest.ProjectID, nil, model.ActionView) {
		t.Error("group owner must not automatically receive group grants")
	}
	// alice 是组 owner，也不是成员；同样不获得该组授权（但 alice 是项目 owner，另行断言资源访问不受影响）。
	if policy.IsOwner(&bob, &rest) {
		t.Error("bob must not be owner of alice's project")
	}
}
