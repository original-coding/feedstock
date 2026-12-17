package center

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/model"
)

// 本文件覆盖 授权创建：权限矩阵、批量同密级、fetch_raw 仅 L2、跨 owner、
// 隐藏/不可见资源、禁止自授权与转授、manage_grants L1 自动生效、字段校验与审计。

type grantWorld struct {
	h       *Harness
	alice   model.User // 资源 owner
	bob     model.User // 普通用户
	carol   model.User // alpha 的 manage_grants 管理者
	dave    model.User // 系统管理员
	eve     model.User // 无关普通用户
	conn    model.Connector
	cred    string
	alpha   model.Project // L2 public，owner=alice；混合密级（含 L1/L2 文件）
	fL2     model.File    // L2 public
	fL1     model.File    // L1 public
	fRest   model.File    // L2 restricted（项目 public）
	uniform model.Project // L2 public，owner=alice；全部文件同密级 L2（项目级授权正例）
	fUni    model.File    // L2 public
	secret  model.Project // L2 restricted，owner=alice
	fSecret model.File    // L2 restricted
	vault   model.Project // L2 hidden，owner=alice
	fVault  model.File    // L2（项目 hidden）
	docs    model.Project // L1 public，owner=alice
	fDocs   model.File    // L1 public
	other   model.Project // L2 public，owner=carol
	fOther  model.File
	team    model.Group // owner=alice，成员 bob/carol
}

func grantNewWorld(t *testing.T) *grantWorld {
	t.Helper()
	// 授权/ ticket 过期测试会推进 FakeClock 数天甚至 90 天；令牌 TTL 放宽到 10 年，
	// 避免访问令牌先于授权过期（token 过期由 测试覆盖，此处只验证授权/ticket 语义）。
	h := NewHarnessWithConfig(t, func(cfg *app.Config) {
		long := 3650 * 24 * time.Hour
		cfg.JWTAccessTTL = long
		cfg.RefreshTTL = long
		cfg.SessionTTL = long
	})
	w := &grantWorld{h: h}
	w.alice = h.SeedUser("alice", "Alice")
	w.bob = h.SeedUser("bob", "Bob")
	w.carol = h.SeedUser("carol", "Carol")
	w.dave = h.SeedAdmin("dave", "Dave")
	w.eve = h.SeedUser("eve", "Eve")

	w.conn, w.cred = h.grantOnlineConnector(w.alice.UserID)
	w.alpha = h.SeedProject(SeedProjectSpec{ConnectorID: w.conn.ConnectorID, OwnerID: w.alice.UserID, Name: "alpha", MaxClassification: "L2", Discoverability: "public"})
	w.fL2 = h.SeedFile(SeedFileSpec{ProjectID: w.alpha.ProjectID, Path: "reports/q.md", Classification: "L2", Discoverability: "public"})
	w.fL1 = h.SeedFile(SeedFileSpec{ProjectID: w.alpha.ProjectID, Path: "docs/readme.md", Classification: "L1", Discoverability: "public"})
	w.fRest = h.SeedFile(SeedFileSpec{ProjectID: w.alpha.ProjectID, Path: "reports/restricted.md", Classification: "L2", Discoverability: "restricted"})

	w.uniform = h.SeedProject(SeedProjectSpec{ConnectorID: w.conn.ConnectorID, OwnerID: w.alice.UserID, Name: "uniform", MaxClassification: "L2", Discoverability: "public"})
	w.fUni = h.SeedFile(SeedFileSpec{ProjectID: w.uniform.ProjectID, Path: "data/raw.md", Classification: "L2", Discoverability: "public"})

	w.secret = h.SeedProject(SeedProjectSpec{ConnectorID: w.conn.ConnectorID, OwnerID: w.alice.UserID, Name: "secret", MaxClassification: "L2", Discoverability: "restricted"})
	w.fSecret = h.SeedFile(SeedFileSpec{ProjectID: w.secret.ProjectID, Path: "secret.md", Classification: "L2", Discoverability: "restricted"})

	w.vault = h.SeedProject(SeedProjectSpec{ConnectorID: w.conn.ConnectorID, OwnerID: w.alice.UserID, Name: "vault", MaxClassification: "L2", Discoverability: "hidden"})
	w.fVault = h.SeedFile(SeedFileSpec{ProjectID: w.vault.ProjectID, Path: "vault.md", Classification: "L2", Discoverability: "public"})

	w.docs = h.SeedProject(SeedProjectSpec{ConnectorID: w.conn.ConnectorID, OwnerID: w.alice.UserID, Name: "docs", MaxClassification: "L1", Discoverability: "public"})
	w.fDocs = h.SeedFile(SeedFileSpec{ProjectID: w.docs.ProjectID, Path: "guide.md", Classification: "L1", Discoverability: "public"})

	connCarol, _ := h.SeedConnector(w.carol.UserID)
	w.other = h.SeedProject(SeedProjectSpec{ConnectorID: connCarol.ConnectorID, OwnerID: w.carol.UserID, Name: "other", MaxClassification: "L2", Discoverability: "public"})
	w.fOther = h.SeedFile(SeedFileSpec{ProjectID: w.other.ProjectID, Path: "other.md", Classification: "L2", Discoverability: "public"})

	w.team = h.SeedGroup("team", w.alice.UserID)
	h.AddGroupMember(w.team.GroupID, w.bob.UserID)
	h.AddGroupMember(w.team.GroupID, w.carol.UserID)

	// carol 对 alpha 拥有有效项目级 manage_grants（直接 seed，不经状态机）。
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.carol.UserID, Action: "manage_grants", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: w.alpha.ProjectID}}})
	return w
}

func (w *grantWorld) clients() (alice, bob, carol, dave, eve *Client) {
	h := w.h
	return h.UserClient("alice"), h.UserClient("bob"), h.UserClient("carol"), h.UserClient("dave"), h.UserClient("eve")
}

// TestGrantCreateSelfApply 覆盖普通用户自申请与不可见/隐藏资源、越权申请。
func TestGrantCreateSelfApply(t *testing.T) {
	w := grantNewWorld(t)
	h := w.h
	_, bob, _, _, _ := w.clients()
	start := h.Now()

	// 1) 普通用户为自己申请 L2 fetch_raw：pending，7 天待审批期，90 天默认有效期。
	res := h.grantCreateGrant(bob, []map[string]string{grantRes("file", w.fL2.FileID)}, grantUserSubject(w.bob.UserID), "fetch_raw", "need report", nil)
	res.ExpectStatus(t, http.StatusCreated)
	grantAssertGrantJSON(t, res)
	g := grantDecodeGrant(t, res)
	grantAssertGrantShape(t, g)
	if g.State != "pending" || g.Action != "fetch_raw" || g.Purpose != "need report" {
		t.Errorf("unexpected grant: %+v", g)
	}
	if g.Subject.Type != "user" || g.Subject.ID != w.bob.UserID.String() {
		t.Errorf("subject=%+v", g.Subject)
	}
	if len(g.Resources) != 1 || g.Resources[0].Type != "file" || g.Resources[0].ID != w.fL2.FileID.String() {
		t.Errorf("resources=%+v", g.Resources)
	}
	if got := grantParseTime(t, g.CreatedAt); !got.Equal(start) {
		t.Errorf("created_at=%v want %v", got, start)
	}
	if got := grantPtrTime(t, g.ExpiresAt); !got.Equal(start.Add(7 * 24 * time.Hour)) {
		t.Errorf("pending expires_at=%v want %v", got, start.Add(7*24*time.Hour))
	}
	if g.DecidedAt != nil || g.DecidedBy != nil {
		t.Errorf("pending grant must not have decided_at/by: %+v", g)
	}
	row := h.grantRow(uuid.MustParse(g.GrantID))
	if row.State != "pending" || row.CreatedBy != w.bob.UserID || row.RequestedDays != 90 {
		t.Errorf("grant row=%+v", row)
	}
	if row.PendingExpiresAt == nil || !row.PendingExpiresAt.Equal(start.Add(7*24*time.Hour)) {
		t.Errorf("pending_expires_at=%v", row.PendingExpiresAt)
	}
	if row.ExpiresAt == nil || !row.ExpiresAt.Equal(start.Add(7*24*time.Hour)) {
		t.Errorf("expires_at=%v", row.ExpiresAt)
	}
	if row.DecidedAt != nil || row.DecidedBy != nil {
		t.Errorf("pending row decided_at/by=%v/%v", row.DecidedAt, row.DecidedBy)
	}
	ev := grantRequireAudit(t, h, audit.ActionGrantRequest, model.DecisionPending, "ok", w.bob.UserID.String(), g.GrantID)
	if ev.Actor.Type != "user" {
		t.Errorf("grant.request audit actor=%+v", ev.Actor)
	}
	if ev.Resource.Type != "grant" || ev.Resource.ProjectID != w.alpha.ProjectID.String() {
		t.Errorf("grant.request audit resource=%+v", ev.Resource)
	}
	if ev.RequestID == "" || ev.RequestID == "unknown" {
		t.Errorf("grant.request audit request_id=%q", ev.RequestID)
	}

	// 2) 普通用户为自己申请 L1 view（可见即可）→ pending。
	res = h.grantCreateGrant(bob, []map[string]string{grantRes("file", w.fL1.FileID)}, grantUserSubject(w.bob.UserID), "view", "browse", nil)
	res.ExpectStatus(t, http.StatusCreated)
	if g := grantDecodeGrant(t, res); g.State != "pending" {
		t.Errorf("view self-apply state=%q", g.State)
	}

	// 3) fetch_raw 对 L1 资源拒绝（422）。
	beforeDeny := grantCountAudits(h, audit.ActionGrantRequest, model.DecisionDeny, "fetch_raw_requires_l2", w.bob.UserID.String(), "")
	res = h.grantCreateGrant(bob, []map[string]string{grantRes("file", w.fL1.FileID)}, grantUserSubject(w.bob.UserID), "fetch_raw", "raw l1", nil)
	res.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	if got := grantCountAudits(h, audit.ActionGrantRequest, model.DecisionDeny, "fetch_raw_requires_l2", w.bob.UserID.String(), ""); got != beforeDeny+1 {
		t.Errorf("fetch_raw L1 deny audit count=%d want %d", got, beforeDeny+1)
	}

	// 4) 普通用户不能为他人/组申请、不能申请 manage_grants。
	for _, tc := range []struct {
		name    string
		subject map[string]string
		action  string
		reason  string
	}{
		{"for other user", grantUserSubject(w.carol.UserID), "view", "self_apply_only"},
		{"for group", grantGroupSubject(w.team.GroupID), "view", "self_apply_only"},
		{"for self manage_grants", grantUserSubject(w.bob.UserID), "manage_grants", "manage_grants_requires_owner"},
		{"for other fetch_raw", grantUserSubject(w.eve.UserID), "fetch_raw", "self_apply_only"},
	} {
		beforeDeny := grantCountAudits(h, audit.ActionGrantRequest, model.DecisionDeny, tc.reason, w.bob.UserID.String(), "")
		res = h.grantCreateGrant(bob, []map[string]string{grantRes("file", w.fL2.FileID)}, tc.subject, tc.action, "sneaky", nil)
		res.ExpectProblem(t, http.StatusForbidden, "access.denied")
		if got := grantCountAudits(h, audit.ActionGrantRequest, model.DecisionDeny, tc.reason, w.bob.UserID.String(), ""); got != beforeDeny+1 {
			t.Errorf("%s: deny audit count=%d want %d", tc.name, got, beforeDeny+1)
		}
	}

	// 5) 隐藏/不可见资源 → 404，不泄露存在性；写 deny 审计。
	hiddenCases := []struct {
		name   string
		res    map[string]string
		reason string
	}{
		{"hidden file", grantRes("file", w.fVault.FileID), "hidden"},
		{"hidden project", grantRes("project", w.vault.ProjectID), "hidden"},
		{"restricted file in public project", grantRes("file", w.fRest.FileID), "not_visible"},
		{"restricted project", grantRes("project", w.secret.ProjectID), "not_visible"},
		{"restricted file", grantRes("file", w.fSecret.FileID), "not_visible"},
	}
	for _, tc := range hiddenCases {
		beforeDeny := grantCountAudits(h, audit.ActionGrantRequest, model.DecisionDeny, tc.reason, w.bob.UserID.String(), "")
		res = h.grantCreateGrant(bob, []map[string]string{tc.res}, grantUserSubject(w.bob.UserID), "view", "probe", nil)
		res.ExpectProblem(t, http.StatusNotFound, "resource.not_found")
		if got := grantCountAudits(h, audit.ActionGrantRequest, model.DecisionDeny, tc.reason, w.bob.UserID.String(), ""); got != beforeDeny+1 {
			t.Errorf("%s: deny audit count=%d want %d", tc.name, got, beforeDeny+1)
		}
	}

	// 6) 完全不存在或不在快照的资源 → 404，写 deny 审计（不存在时无 project_id）。
	beforeDeny = grantCountAudits(h, audit.ActionGrantRequest, model.DecisionDeny, "not_found", w.bob.UserID.String(), "")
	res = h.grantCreateGrant(bob, []map[string]string{grantRes("file", uuid.New())}, grantUserSubject(w.bob.UserID), "view", "ghost", nil)
	res.ExpectProblem(t, http.StatusNotFound, "resource.not_found")
	if got := grantCountAudits(h, audit.ActionGrantRequest, model.DecisionDeny, "not_found", w.bob.UserID.String(), ""); got != beforeDeny+1 {
		t.Errorf("nonexistent resource deny audit count=%d want %d", got, beforeDeny+1)
	}
	removed := false
	fRemoved := h.SeedFile(SeedFileSpec{ProjectID: w.alpha.ProjectID, Path: "removed.md", Classification: "L2", Discoverability: "public", Present: &removed})
	beforeDeny = grantCountAudits(h, audit.ActionGrantRequest, model.DecisionDeny, "file_not_present", w.bob.UserID.String(), "")
	res = h.grantCreateGrant(bob, []map[string]string{grantRes("file", fRemoved.FileID)}, grantUserSubject(w.bob.UserID), "view", "removed", nil)
	res.ExpectProblem(t, http.StatusNotFound, "resource.not_found")
	if got := grantCountAudits(h, audit.ActionGrantRequest, model.DecisionDeny, "file_not_present", w.bob.UserID.String(), ""); got != beforeDeny+1 {
		t.Errorf("removed file deny audit count=%d want %d", got, beforeDeny+1)
	}

	// 7) 普通用户对 restricted 资源拥有有效 view 授权后可见，可自申请 fetch_raw。
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.bob.UserID, Action: "view", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: w.secret.ProjectID}}})
	res = h.grantCreateGrant(bob, []map[string]string{grantRes("file", w.fSecret.FileID)}, grantUserSubject(w.bob.UserID), "fetch_raw", "now visible", nil)
	res.ExpectStatus(t, http.StatusCreated)
	if g := grantDecodeGrant(t, res); g.State != "pending" {
		t.Errorf("visible restricted self-apply state=%q", g.State)
	}
}

// TestGrantCreateProactive 覆盖 owner/admin/manager 主动授权、自授权/转授限制、
// manage_grants L1 自动生效、组 manage_grants 动态与 hidden 约束。
func TestGrantCreateProactive(t *testing.T) {
	w := grantNewWorld(t)
	h := w.h
	alice, bob, carol, dave, _ := w.clients()
	start := h.Now()

	// owner 主动发起普通 view 授权：pending（即使创建者是 owner）。
	res := h.grantCreateGrant(alice, []map[string]string{grantRes("file", w.fL2.FileID)}, grantUserSubject(w.bob.UserID), "view", "share", nil)
	res.ExpectStatus(t, http.StatusCreated)
	grantAssertGrantJSON(t, res)
	g := grantDecodeGrant(t, res)
	if g.State != "pending" || g.DecidedAt != nil || g.DecidedBy != nil {
		t.Errorf("owner proactive view must be pending: %+v", g)
	}
	if row := h.grantRow(uuid.MustParse(g.GrantID)); row.CreatedBy != w.alice.UserID || row.State != "pending" {
		t.Errorf("row=%+v", row)
	}
	ev := grantRequireAudit(t, h, audit.ActionGrantCreate, model.DecisionPending, "ok", w.alice.UserID.String(), g.GrantID)
	if ev.Resource.ProjectID != w.alpha.ProjectID.String() {
		t.Errorf("grant.create audit project_id=%q", ev.Resource.ProjectID)
	}

	// owner 主动发起 fetch_raw（L2，全项目同密级）→ pending。
	res = h.grantCreateGrant(alice, []map[string]string{grantRes("project", w.uniform.ProjectID)}, grantUserSubject(w.bob.UserID), "fetch_raw", "project raw", nil)
	res.ExpectStatus(t, http.StatusCreated)

	// owner 为自己申请（任何动作）→ 422 validation.failed（所有者不需要授权）。
	res = h.grantCreateGrant(alice, []map[string]string{grantRes("file", w.fL2.FileID)}, grantUserSubject(w.alice.UserID), "view", "self", nil)
	res.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	if ev := grantRequireAudit(t, h, audit.ActionGrantCreate, model.DecisionDeny, "owner_does_not_need_grant", w.alice.UserID.String(), ""); ev.Resource.ProjectID != w.alpha.ProjectID.String() {
		t.Errorf("owner self deny audit project_id=%q", ev.Resource.ProjectID)
	}
	res = h.grantCreateGrant(alice, []map[string]string{grantRes("file", w.fL2.FileID)}, grantUserSubject(w.alice.UserID), "manage_grants", "self manage", nil)
	res.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	// owner 给自己所在组授权 → 403（alice 是组 owner 但不自动是成员；先加入组）。
	h.AddGroupMember(w.team.GroupID, w.alice.UserID)
	res = h.grantCreateGrant(alice, []map[string]string{grantRes("file", w.fL2.FileID)}, grantGroupSubject(w.team.GroupID), "view", "own group", nil)
	res.ExpectProblem(t, http.StatusForbidden, "access.denied")
	grantRequireAudit(t, h, audit.ActionGrantCreate, model.DecisionDeny, "own_group_grant_forbidden", w.alice.UserID.String(), "")
	h.RemoveGroupMember(w.team.GroupID, w.alice.UserID)

	// admin 非 owner 可为他人主动发起（普通授权仍 pending）。
	res = h.grantCreateGrant(dave, []map[string]string{grantRes("file", w.fL2.FileID)}, grantUserSubject(w.bob.UserID), "fetch_raw", "admin grant", nil)
	res.ExpectStatus(t, http.StatusCreated)
	g = grantDecodeGrant(t, res)
	if g.State != "pending" {
		t.Errorf("admin grant state=%q", g.State)
	}
	if row := h.grantRow(uuid.MustParse(g.GrantID)); row.CreatedBy != w.dave.UserID {
		t.Errorf("admin grant created_by=%v want %v", row.CreatedBy, w.dave.UserID)
	}

	// admin 给自己授权 → 403（非 owner 自授权）；给自己所在组 → 403。
	res = h.grantCreateGrant(dave, []map[string]string{grantRes("file", w.fL2.FileID)}, grantUserSubject(w.dave.UserID), "fetch_raw", "admin self", nil)
	res.ExpectProblem(t, http.StatusForbidden, "access.denied")
	h.AddGroupMember(w.team.GroupID, w.dave.UserID)
	res = h.grantCreateGrant(dave, []map[string]string{grantRes("file", w.fL2.FileID)}, grantGroupSubject(w.team.GroupID), "view", "admin group", nil)
	res.ExpectProblem(t, http.StatusForbidden, "access.denied")
	h.RemoveGroupMember(w.team.GroupID, w.dave.UserID)

	// manager（项目级 manage_grants）可主动发起普通授权。
	res = h.grantCreateGrant(carol, []map[string]string{grantRes("file", w.fL2.FileID)}, grantUserSubject(w.bob.UserID), "fetch_raw", "manager grant", nil)
	res.ExpectStatus(t, http.StatusCreated)
	g = grantDecodeGrant(t, res)
	if g.State != "pending" {
		t.Errorf("manager grant state=%q", g.State)
	}
	if row := h.grantRow(uuid.MustParse(g.GrantID)); row.CreatedBy != w.carol.UserID || row.State != "pending" {
		t.Errorf("manager grant row=%+v", row)
	}
	grantRequireAudit(t, h, audit.ActionGrantCreate, model.DecisionPending, "ok", w.carol.UserID.String(), g.GrantID)

	// manager 不能给自己/自己所在组授权。
	res = h.grantCreateGrant(carol, []map[string]string{grantRes("file", w.fL2.FileID)}, grantUserSubject(w.carol.UserID), "view", "manager self", nil)
	res.ExpectProblem(t, http.StatusForbidden, "access.denied")
	res = h.grantCreateGrant(carol, []map[string]string{grantRes("file", w.fL2.FileID)}, grantGroupSubject(w.team.GroupID), "view", "manager group", nil)
	res.ExpectProblem(t, http.StatusForbidden, "access.denied")

	// manager 不能转授 manage_grants（即使资源受其管理）。
	res = h.grantCreateGrant(carol, []map[string]string{grantRes("file", w.fL2.FileID)}, grantUserSubject(w.bob.UserID), "manage_grants", "delegate", nil)
	res.ExpectProblem(t, http.StatusForbidden, "access.denied")
	grantRequireAudit(t, h, audit.ActionGrantCreate, model.DecisionDeny, "manage_grants_requires_owner", w.carol.UserID.String(), "")

	// owner 授予 manage_grants（L2 项目 → pending）。
	res = h.grantCreateGrant(alice, []map[string]string{grantRes("project", w.alpha.ProjectID)}, grantUserSubject(w.bob.UserID), "manage_grants", "help me manage", nil)
	res.ExpectStatus(t, http.StatusCreated)
	g = grantDecodeGrant(t, res)
	if g.State != "pending" || g.DecidedAt != nil || g.DecidedBy != nil {
		t.Errorf("L2 manage_grants must be pending: %+v", g)
	}

	// admin 也可发起 manage_grants（L2 → pending）。
	res = h.grantCreateGrant(dave, []map[string]string{grantRes("project", w.alpha.ProjectID)}, grantUserSubject(w.eve.UserID), "manage_grants", "admin delegate", nil)
	res.ExpectStatus(t, http.StatusCreated)
	if g := grantDecodeGrant(t, res); g.State != "pending" {
		t.Errorf("admin manage_grants L2 state=%q", g.State)
	}

	// manage_grants 且全部资源 L1 → 自动生效 active，decided_by=创建者。
	res = h.grantCreateGrant(alice, []map[string]string{grantRes("project", w.docs.ProjectID)}, grantUserSubject(w.bob.UserID), "manage_grants", "l1 manage", nil)
	res.ExpectStatus(t, http.StatusCreated)
	grantAssertGrantJSON(t, res)
	g = grantDecodeGrant(t, res)
	if g.State != "active" {
		t.Fatalf("L1 manage_grants state=%q want active", g.State)
	}
	if g.DecidedAt == nil || g.DecidedBy == nil || g.DecidedBy.UserID != w.alice.UserID.String() || g.DecidedBy.DisplayName != "Alice" {
		t.Errorf("auto-active decided=%v/%+v", g.DecidedAt, g.DecidedBy)
	}
	if got := grantPtrTime(t, g.ExpiresAt); !got.Equal(start.Add(90 * 24 * time.Hour)) {
		t.Errorf("auto-active expires_at=%v want %v", got, start.Add(90*24*time.Hour))
	}
	row := h.grantRow(uuid.MustParse(g.GrantID))
	if row.State != "active" || row.DecidedBy == nil || *row.DecidedBy != w.alice.UserID || row.DecidedAt == nil {
		t.Errorf("auto-active row=%+v", row)
	}
	ev = grantRequireAudit(t, h, audit.ActionGrantCreate, model.DecisionAllow, "ok", w.alice.UserID.String(), g.GrantID)

	// 自定义有效期：L1 manage_grants 30 天。
	days30 := 30
	res = h.grantCreateGrant(alice, []map[string]string{grantRes("file", w.fDocs.FileID)}, grantUserSubject(w.carol.UserID), "manage_grants", "l1 manage 30d", &days30)
	res.ExpectStatus(t, http.StatusCreated)
	g = grantDecodeGrant(t, res)
	if g.State != "active" {
		t.Fatalf("L1 file manage_grants state=%q", g.State)
	}
	if got := grantPtrTime(t, g.ExpiresAt); !got.Equal(start.Add(30 * 24 * time.Hour)) {
		t.Errorf("custom expires_at=%v want %v", got, start.Add(30*24*time.Hour))
	}
	if r := h.grantRow(uuid.MustParse(g.GrantID)); r.RequestedDays != 30 {
		t.Errorf("requested_days=%d want 30", r.RequestedDays)
	}

	// admin 发起 L1 manage_grants → 自动生效，decided_by=admin。
	res = h.grantCreateGrant(dave, []map[string]string{grantRes("project", w.docs.ProjectID)}, grantUserSubject(w.eve.UserID), "manage_grants", "admin l1 manage", nil)
	res.ExpectStatus(t, http.StatusCreated)
	g = grantDecodeGrant(t, res)
	if g.State != "active" || g.DecidedBy == nil || g.DecidedBy.UserID != w.dave.UserID.String() {
		t.Errorf("admin L1 manage_grants=%+v", g)
	}

	// admin/owner 给自己 manage_grants 仍拒绝。
	res = h.grantCreateGrant(dave, []map[string]string{grantRes("project", w.docs.ProjectID)}, grantUserSubject(w.dave.UserID), "manage_grants", "admin self manage", nil)
	res.ExpectProblem(t, http.StatusForbidden, "access.denied")
	res = h.grantCreateGrant(alice, []map[string]string{grantRes("project", w.docs.ProjectID)}, grantUserSubject(w.alice.UserID), "manage_grants", "owner self manage", nil)
	res.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")

	// hidden 资源：owner/admin 可见可发起；manager（无授权）与普通用户 404。
	res = h.grantCreateGrant(alice, []map[string]string{grantRes("project", w.vault.ProjectID)}, grantUserSubject(w.bob.UserID), "view", "hidden owner grant", nil)
	res.ExpectStatus(t, http.StatusCreated)
	res = h.grantCreateGrant(dave, []map[string]string{grantRes("file", w.fVault.FileID)}, grantUserSubject(w.bob.UserID), "view", "hidden admin grant", nil)
	res.ExpectStatus(t, http.StatusCreated)
	res = h.grantCreateGrant(carol, []map[string]string{grantRes("file", w.fVault.FileID)}, grantUserSubject(w.bob.UserID), "view", "hidden probe", nil)
	res.ExpectProblem(t, http.StatusNotFound, "resource.not_found")

	// hidden 项目阻断管理者（carol 是 alpha 的 manager，alpha 变 hidden 后不可见）。
	h.grantExec(`UPDATE projects SET discoverability = 'hidden' WHERE project_id = $1`, w.alpha.ProjectID)
	res = h.grantCreateGrant(carol, []map[string]string{grantRes("file", w.fL2.FileID)}, grantUserSubject(w.bob.UserID), "view", "hidden manager", nil)
	res.ExpectProblem(t, http.StatusNotFound, "resource.not_found")
	h.grantExec(`UPDATE projects SET discoverability = 'public' WHERE project_id = $1`, w.alpha.ProjectID)

	// 组 manage_grants 动态：组持有 alpha 的 manage_grants，成员可管理普通授权但不能转授。
	h.SeedGrant(SeedGrantSpec{SubjectType: "group", SubjectID: w.team.GroupID, Action: "manage_grants", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: w.alpha.ProjectID}}})
	res = h.grantCreateGrant(bob, []map[string]string{grantRes("file", w.fL2.FileID)}, grantUserSubject(w.eve.UserID), "view", "group manager grant", nil)
	res.ExpectStatus(t, http.StatusCreated)
	g = grantDecodeGrant(t, res)
	grantRequireAudit(t, h, audit.ActionGrantCreate, model.DecisionPending, "ok", w.bob.UserID.String(), g.GrantID)
	res = h.grantCreateGrant(bob, []map[string]string{grantRes("file", w.fL2.FileID)}, grantUserSubject(w.eve.UserID), "manage_grants", "group manager delegate", nil)
	res.ExpectProblem(t, http.StatusForbidden, "access.denied")
	res = h.grantCreateGrant(bob, []map[string]string{grantRes("file", w.fL2.FileID)}, grantUserSubject(w.bob.UserID), "view", "group manager self", nil)
	res.ExpectProblem(t, http.StatusForbidden, "access.denied")
	res = h.grantCreateGrant(bob, []map[string]string{grantRes("file", w.fL2.FileID)}, grantGroupSubject(w.team.GroupID), "view", "group manager own group", nil)
	res.ExpectProblem(t, http.StatusForbidden, "access.denied")
	// 离组后立即失去管理能力。
	h.RemoveGroupMember(w.team.GroupID, w.bob.UserID)
	res = h.grantCreateGrant(bob, []map[string]string{grantRes("file", w.fL2.FileID)}, grantUserSubject(w.eve.UserID), "view", "after leave", nil)
	res.ExpectProblem(t, http.StatusForbidden, "access.denied")
	h.AddGroupMember(w.team.GroupID, w.bob.UserID)
}

// TestGrantCreateBatchRules 覆盖批量同密级、fetch_raw 仅 L2、跨 owner、顺序与重复。
func TestGrantCreateBatchRules(t *testing.T) {
	w := grantNewWorld(t)
	h := w.h
	alice, bob, _, _, _ := w.clients()

	// 同密级批量：两个 L2 资源（不同 discoverability）可一起申请；保持请求顺序。
	res := h.grantCreateGrant(alice, []map[string]string{grantRes("file", w.fRest.FileID), grantRes("file", w.fL2.FileID)},
		grantUserSubject(w.bob.UserID), "fetch_raw", "batch l2", nil)
	res.ExpectStatus(t, http.StatusCreated)
	g := grantDecodeGrant(t, res)
	if len(g.Resources) != 2 || g.Resources[0].ID != w.fRest.FileID.String() || g.Resources[1].ID != w.fL2.FileID.String() {
		t.Errorf("resources order=%+v", g.Resources)
	}

	// 同密级项目（uniform 全部 L2）与同密级文件资源可混合，顺序保持。
	res = h.grantCreateGrant(alice, []map[string]string{grantRes("project", w.uniform.ProjectID), grantRes("file", w.fL2.FileID)},
		grantUserSubject(w.bob.UserID), "view", "batch project+file", nil)
	res.ExpectStatus(t, http.StatusCreated)
	g = grantDecodeGrant(t, res)
	if len(g.Resources) != 2 || g.Resources[0].Type != "project" || g.Resources[0].ID != w.uniform.ProjectID.String() ||
		g.Resources[1].Type != "file" || g.Resources[1].ID != w.fL2.FileID.String() {
		t.Errorf("project+file resources=%+v", g.Resources)
	}

	// 三资源顺序保持（L2）。
	res = h.grantCreateGrant(alice, []map[string]string{grantRes("file", w.fL2.FileID), grantRes("project", w.uniform.ProjectID), grantRes("file", w.fRest.FileID)},
		grantUserSubject(w.bob.UserID), "view", "batch order", nil)
	res.ExpectStatus(t, http.StatusCreated)
	g = grantDecodeGrant(t, res)
	wantOrder := []string{w.fL2.FileID.String(), w.uniform.ProjectID.String(), w.fRest.FileID.String()}
	if len(g.Resources) != 3 {
		t.Fatalf("resources len=%d", len(g.Resources))
	}
	for i, want := range wantOrder {
		if g.Resources[i].ID != want {
			t.Errorf("resource[%d]=%s want %s", i, g.Resources[i].ID, want)
		}
	}

	// 混合密级（L2+L1）view → 422。
	beforeDeny := grantCountAudits(h, audit.ActionGrantCreate, model.DecisionDeny, "mixed_classification", w.alice.UserID.String(), "")
	res = h.grantCreateGrant(alice, []map[string]string{grantRes("file", w.fL2.FileID), grantRes("file", w.fL1.FileID)},
		grantUserSubject(w.bob.UserID), "view", "mixed", nil)
	res.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	if cnt := grantCountAudits(h, audit.ActionGrantCreate, model.DecisionDeny, "mixed_classification", w.alice.UserID.String(), ""); cnt != beforeDeny+1 {
		t.Errorf("mixed classification deny audit count=%d want %d", cnt, beforeDeny+1)
	}

	// 混合密级项目本身（alpha 含 L1/L2 文件）作为项目级 view/fetch_raw 资源 → 422 mixed_classification。
	// 项目级普通授权不得一笔覆盖混合密级项目，需按密级拆成多笔（manage_grants 不受限）。
	beforeDeny = grantCountAudits(h, audit.ActionGrantCreate, model.DecisionDeny, "mixed_classification", w.alice.UserID.String(), "")
	res = h.grantCreateGrant(alice, []map[string]string{grantRes("project", w.alpha.ProjectID)},
		grantUserSubject(w.bob.UserID), "view", "mixed project only", nil)
	res.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	if cnt := grantCountAudits(h, audit.ActionGrantCreate, model.DecisionDeny, "mixed_classification", w.alice.UserID.String(), ""); cnt != beforeDeny+1 {
		t.Errorf("mixed project-only view deny audit count=%d want %d", cnt, beforeDeny+1)
	}
	res = h.grantCreateGrant(alice, []map[string]string{grantRes("project", w.alpha.ProjectID)},
		grantUserSubject(w.bob.UserID), "fetch_raw", "mixed project fetch_raw", nil)
	res.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	if cnt := grantCountAudits(h, audit.ActionGrantCreate, model.DecisionDeny, "mixed_classification", w.alice.UserID.String(), ""); cnt != beforeDeny+2 {
		t.Errorf("mixed project-only fetch_raw deny audit count=%d want %d", cnt, beforeDeny+2)
	}

	// 项目（max L2，混合密级）+ 项目内 L1 文件 → 混合密级 422。
	res = h.grantCreateGrant(alice, []map[string]string{grantRes("project", w.alpha.ProjectID), grantRes("file", w.fL1.FileID)},
		grantUserSubject(w.bob.UserID), "view", "mixed project+file", nil)
	res.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")

	// 混合密级项目的 manage_grants 不受批量同密级限制（按 project_max_classification 审批）。
	res = h.grantCreateGrant(alice, []map[string]string{grantRes("project", w.alpha.ProjectID)},
		grantUserSubject(w.bob.UserID), "manage_grants", "mixed project manage", nil)
	res.ExpectStatus(t, http.StatusCreated)
	if g := grantDecodeGrant(t, res); g.State != "pending" {
		t.Errorf("mixed project manage_grants state=%q want pending (L2)", g.State)
	}

	// fetch_raw 对 L1 项目/文件 → 422。
	res = h.grantCreateGrant(alice, []map[string]string{grantRes("project", w.docs.ProjectID)}, grantUserSubject(w.bob.UserID), "fetch_raw", "raw l1 project", nil)
	res.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	res = h.grantCreateGrant(alice, []map[string]string{grantRes("file", w.fL1.FileID)}, grantUserSubject(w.bob.UserID), "fetch_raw", "raw l1 file", nil)
	res.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")

	// 跨 owner 批量（普通用户自申与 owner 主动发起均拒绝 → 422）。
	res = h.grantCreateGrant(bob, []map[string]string{grantRes("file", w.fL2.FileID), grantRes("file", w.fOther.FileID)},
		grantUserSubject(w.bob.UserID), "view", "cross owner self", nil)
	res.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	res = h.grantCreateGrant(alice, []map[string]string{grantRes("file", w.fL2.FileID), grantRes("file", w.fOther.FileID)},
		grantUserSubject(w.bob.UserID), "view", "cross owner owner", nil)
	res.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	grantRequireAudit(t, h, audit.ActionGrantCreate, model.DecisionDeny, "cross_owner", w.alice.UserID.String(), "")

	// 重复资源 → 422。
	res = h.grantCreateGrant(alice, []map[string]string{grantRes("file", w.fL2.FileID), grantRes("file", w.fL2.FileID)},
		grantUserSubject(w.bob.UserID), "view", "dup", nil)
	res.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")

	// hidden 资源可与同 owner 同密级 public 资源一起批量（owner 可见 hidden）。
	res = h.grantCreateGrant(alice, []map[string]string{grantRes("file", w.fVault.FileID), grantRes("file", w.fL2.FileID)},
		grantUserSubject(w.bob.UserID), "view", "hidden batch", nil)
	res.ExpectStatus(t, http.StatusCreated)

	// 自定义有效期：pending 的待审批到期仍为 7 天，requested_days 保存自定义值。
	days30 := 30
	res = h.grantCreateGrant(alice, []map[string]string{grantRes("file", w.fL2.FileID)}, grantUserSubject(w.bob.UserID), "view", "30d", &days30)
	res.ExpectStatus(t, http.StatusCreated)
	g = grantDecodeGrant(t, res)
	if got := grantPtrTime(t, g.ExpiresAt); !got.Equal(h.Now().Add(7 * 24 * time.Hour)) {
		t.Errorf("pending expires_at=%v want now+7d", got)
	}
	if r := h.grantRow(uuid.MustParse(g.GrantID)); r.RequestedDays != 30 {
		t.Errorf("requested_days=%d want 30", r.RequestedDays)
	}
}

// TestGrantCreateValidation 覆盖字段校验与错误映射。
func TestGrantCreateValidation(t *testing.T) {
	w := grantNewWorld(t)
	h := w.h
	alice, bob, _, _, _ := w.clients()
	file := grantRes("file", w.fL2.FileID)

	cases := []struct {
		name string
		body any
	}{
		{"empty resources", map[string]any{"resources": []any{}, "subject": grantUserSubject(w.bob.UserID), "action": "view", "purpose": "p"}},
		{"missing resources", map[string]any{"subject": grantUserSubject(w.bob.UserID), "action": "view", "purpose": "p"}},
		{"bad resource type", map[string]any{"resources": []any{map[string]string{"type": "dataset", "id": w.fL2.FileID.String()}}, "subject": grantUserSubject(w.bob.UserID), "action": "view", "purpose": "p"}},
		{"nil resource id", map[string]any{"resources": []any{map[string]string{"type": "file", "id": uuid.Nil.String()}}, "subject": grantUserSubject(w.bob.UserID), "action": "view", "purpose": "p"}},
		{"bad subject type", map[string]any{"resources": []any{file}, "subject": map[string]string{"type": "role", "id": w.bob.UserID.String()}, "action": "view", "purpose": "p"}},
		{"nil subject id", map[string]any{"resources": []any{file}, "subject": map[string]string{"type": "user", "id": uuid.Nil.String()}, "action": "view", "purpose": "p"}},
		{"bad action", map[string]any{"resources": []any{file}, "subject": grantUserSubject(w.bob.UserID), "action": "delete", "purpose": "p"}},
		{"empty purpose", map[string]any{"resources": []any{file}, "subject": grantUserSubject(w.bob.UserID), "action": "view", "purpose": "   "}},
		{"long purpose", map[string]any{"resources": []any{file}, "subject": grantUserSubject(w.bob.UserID), "action": "view", "purpose": string(make([]rune, 1025))}},
		{"days zero", map[string]any{"resources": []any{file}, "subject": grantUserSubject(w.bob.UserID), "action": "view", "purpose": "p", "expires_in_days": 0}},
		{"days too large", map[string]any{"resources": []any{file}, "subject": grantUserSubject(w.bob.UserID), "action": "view", "purpose": "p", "expires_in_days": 3651}},
		{"unknown field", map[string]any{"resources": []any{file}, "subject": grantUserSubject(w.bob.UserID), "action": "view", "purpose": "p", "state": "active"}},
	}
	for _, tc := range cases {
		res := alice.PostJSON("/api/v1/grants/create", tc.body)
		res.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	}
	// 1125 rune 的 purpose 用 ASCII 构造（避免 make([]rune) 为 NUL）。
	longPurpose := ""
	for i := 0; i < 1025; i++ {
		longPurpose += "a"
	}
	res := alice.PostJSON("/api/v1/grants/create", map[string]any{"resources": []any{file}, "subject": grantUserSubject(w.bob.UserID), "action": "view", "purpose": longPurpose})
	res.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")

	// subject 不存在 → 422。
	res = alice.PostJSON("/api/v1/grants/create", map[string]any{"resources": []any{file}, "subject": grantUserSubject(uuid.New()), "action": "view", "purpose": "p"})
	p := res.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	if len(p.Errors) == 0 {
		t.Errorf("expected field errors for unknown subject")
	}
	res = alice.PostJSON("/api/v1/grants/create", map[string]any{"resources": []any{file}, "subject": grantGroupSubject(uuid.New()), "action": "view", "purpose": "p"})
	res.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")

	// 边界天数：1 与 3650 合法（pending）。
	days1 := 1
	res = alice.PostJSON("/api/v1/grants/create", grantCreateBody([]map[string]string{file}, grantUserSubject(w.bob.UserID), "view", "1d", &days1))
	res.ExpectStatus(t, http.StatusCreated)
	days3650 := 3650
	res = alice.PostJSON("/api/v1/grants/create", grantCreateBody([]map[string]string{file}, grantUserSubject(w.bob.UserID), "view", "3650d", &days3650))
	res.ExpectStatus(t, http.StatusCreated)

	// bob 自己发非法请求也写 deny 审计。
	beforeDeny := grantCountAudits(h, audit.ActionGrantRequest, model.DecisionDeny, "validation_failed", w.bob.UserID.String(), "")
	res = bob.PostJSON("/api/v1/grants/create", map[string]any{"resources": []any{}, "subject": grantUserSubject(w.bob.UserID), "action": "view", "purpose": "p"})
	res.ExpectProblem(t, http.StatusUnprocessableEntity, "validation.failed")
	if cnt := grantCountAudits(h, audit.ActionGrantRequest, model.DecisionDeny, "validation_failed", w.bob.UserID.String(), ""); cnt != beforeDeny+1 {
		t.Errorf("invalid request deny audit count=%d want %d", cnt, beforeDeny+1)
	}
}
