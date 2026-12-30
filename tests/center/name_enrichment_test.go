package center

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/catalog"
	"github.com/original-coding/feedstock/src/core/model"
	"github.com/original-coding/feedstock/src/core/search"
)

// 本文件覆盖 M4 人读名称增补（A1 Grant / A2 Connector+Project / A3 Audit）：
// 可见资源才返回名称、不扩大范围、按当前记录解析、actor_username 过滤与向后兼容字段。

func nameRequireStr(t *testing.T, label string, got *string, want string) {
	t.Helper()
	if got == nil {
		t.Errorf("%s is absent, want %q", label, want)
		return
	}
	if *got != want {
		t.Errorf("%s=%q want %q", label, *got, want)
	}
}

func nameRequireAbsent(t *testing.T, label string, got *string) {
	t.Helper()
	if got != nil {
		t.Errorf("%s=%q want absent", label, *got)
	}
}

func nameFindGrant(t *testing.T, grants []grantResp, id string) grantResp {
	t.Helper()
	for _, g := range grants {
		if g.GrantID == id {
			return g
		}
	}
	t.Fatalf("grant %s not found in list", id)
	return grantResp{}
}

// TestGrantResponseNameEnrichment 覆盖 Grant 响应：
//   - resources[] 的 project_id/project_name/file_path/classification/owner；
//   - subject 的 display_name/username（user/group）；
//   - created_by 与 requested_days；
//   - 仅可见资源返回名称（hidden/restricted 无有效授权/已移出快照只保留 type/id）；
//   - 名称按当前记录解析（改显示名/组名后新查询立即反映）。
func TestGrantResponseNameEnrichment(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	bob := h.SeedUser("bob", "Bob")
	admin := h.AdminClient()
	aliceC := h.UserClient("alice")
	bobC := h.UserClient("bob")

	conn, _ := h.SeedConnector(alice.UserID)
	alpha := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "alpha"})
	fRestricted := h.SeedFile(SeedFileSpec{ProjectID: alpha.ProjectID, Path: "docs/secret.md", Classification: "L2", Discoverability: "restricted"})
	absent := false
	// 与项目最高密级一致（L2），避免 alpha 成为混合密级项目而无法创建项目级 view 授权。
	fAbsent := h.SeedFile(SeedFileSpec{ProjectID: alpha.ProjectID, Path: "docs/gone.md", Classification: "L2", Present: &absent})
	vault := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "vault", Discoverability: "hidden"})
	team := h.SeedGroup("team", alice.UserID)
	h.AddGroupMember(team.GroupID, bob.UserID)

	// g1：alice 主动授权 bob 查看 public 项目 alpha（30 天）。
	days30 := 30
	res := aliceC.PostJSON("/api/v1/grants/create", grantCreateBody(
		[]map[string]string{grantRes("project", alpha.ProjectID)}, grantUserSubject(bob.UserID), "view", "查看 alpha", &days30))
	res.ExpectStatus(t, http.StatusCreated)
	grantAssertGrantJSON(t, res)
	g1 := grantDecodeGrant(t, res)
	if len(g1.Resources) != 1 {
		t.Fatalf("g1 resources=%d want 1", len(g1.Resources))
	}
	r1 := g1.Resources[0]
	nameRequireStr(t, "g1 resource.project_id", r1.ProjectID, alpha.ProjectID.String())
	nameRequireStr(t, "g1 resource.project_name", r1.ProjectName, "alpha")
	nameRequireAbsent(t, "g1 resource.file_path", r1.FilePath)
	nameRequireStr(t, "g1 resource.classification", r1.Classification, "L2")
	if r1.Owner == nil || r1.Owner.UserID != alice.UserID.String() || r1.Owner.DisplayName != "Alice" {
		t.Errorf("g1 resource.owner=%+v want Alice", r1.Owner)
	}
	nameRequireStr(t, "g1 subject.display_name", g1.Subject.DisplayName, "Bob")
	nameRequireStr(t, "g1 subject.username", g1.Subject.Username, "bob")
	if g1.CreatedBy == nil || g1.CreatedBy.UserID != alice.UserID.String() || g1.CreatedBy.DisplayName != "Alice" {
		t.Errorf("g1 created_by=%+v want Alice", g1.CreatedBy)
	}
	if g1.RequestedDays == nil || *g1.RequestedDays != 30 {
		t.Errorf("g1 requested_days=%v want 30", g1.RequestedDays)
	}

	// g2：alice 授权 bob 查看 restricted 文件（pending；bob 尚无有效授权 → 资源名对 bob 不可见）。
	days15 := 15
	res = aliceC.PostJSON("/api/v1/grants/create", grantCreateBody(
		[]map[string]string{grantRes("file", fRestricted.FileID)}, grantUserSubject(bob.UserID), "view", "查看受限文件", &days15))
	res.ExpectStatus(t, http.StatusCreated)
	grantAssertGrantJSON(t, res)
	g2 := grantDecodeGrant(t, res)
	r2 := g2.Resources[0]
	nameRequireStr(t, "g2 resource.project_id", r2.ProjectID, alpha.ProjectID.String())
	nameRequireStr(t, "g2 resource.project_name", r2.ProjectName, "alpha")
	nameRequireStr(t, "g2 resource.file_path", r2.FilePath, "docs/secret.md")
	nameRequireStr(t, "g2 resource.classification", r2.Classification, "L2")
	if r2.Owner == nil || r2.Owner.DisplayName != "Alice" {
		t.Errorf("g2 resource.owner=%+v want Alice", r2.Owner)
	}
	if g2.RequestedDays == nil || *g2.RequestedDays != 15 {
		t.Errorf("g2 requested_days=%v want 15", g2.RequestedDays)
	}

	// g3：hidden 项目 vault 的授权；owner 可见名称，非 owner 受益人只能看到 type/id。
	res = aliceC.PostJSON("/api/v1/grants/create", grantCreateBody(
		[]map[string]string{grantRes("project", vault.ProjectID)}, grantUserSubject(bob.UserID), "view", "查看隐藏项目", nil))
	res.ExpectStatus(t, http.StatusCreated)
	grantAssertGrantJSON(t, res)
	g3 := grantDecodeGrant(t, res)
	nameRequireStr(t, "g3 resource.project_name", g3.Resources[0].ProjectName, "vault")
	if g3.RequestedDays == nil || *g3.RequestedDays != 90 {
		t.Errorf("g3 requested_days=%v want default 90", g3.RequestedDays)
	}

	// g4：已移出当前快照的文件（SeedGrant 直接构造；API 不允许对 absent 文件建授权）。
	g4 := h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: bob.UserID, Action: "view", State: "pending",
		CreatedBy: alice.UserID, Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: alpha.ProjectID, FileID: &fAbsent.FileID}}})

	// g5：组受益人（group 名作为 display_name；无 username）。
	res = aliceC.PostJSON("/api/v1/grants/create", grantCreateBody(
		[]map[string]string{grantRes("project", alpha.ProjectID)}, grantGroupSubject(team.GroupID), "view", "团队授权", nil))
	res.ExpectStatus(t, http.StatusCreated)
	grantAssertGrantJSON(t, res)
	g5 := grantDecodeGrant(t, res)
	nameRequireStr(t, "g5 subject.display_name", g5.Subject.DisplayName, "team")
	nameRequireAbsent(t, "g5 subject.username", g5.Subject.Username)

	// g6：bob 为自己申请 public 项目 view（created_by 为申请人 Bob）。
	days45 := 45
	res = bobC.PostJSON("/api/v1/grants/create", grantCreateBody(
		[]map[string]string{grantRes("project", alpha.ProjectID)}, grantUserSubject(bob.UserID), "view", "自行申请", &days45))
	res.ExpectStatus(t, http.StatusCreated)
	grantAssertGrantJSON(t, res)
	g6 := grantDecodeGrant(t, res)
	if g6.CreatedBy == nil || g6.CreatedBy.UserID != bob.UserID.String() || g6.CreatedBy.DisplayName != "Bob" {
		t.Errorf("g6 created_by=%+v want Bob", g6.CreatedBy)
	}
	nameRequireStr(t, "g6 resource.project_name", g6.Resources[0].ProjectName, "alpha")
	if g6.RequestedDays == nil || *g6.RequestedDays != 45 {
		t.Errorf("g6 requested_days=%v want 45", g6.RequestedDays)
	}

	// ---- admin 列表：admin 可见全部资源名称（含 hidden；present=false 文件仍不返回名称）----
	adminListRes := h.grantListGrants(admin, "")
	adminListRes.ExpectStatus(t, http.StatusOK)
	grantAssertGrantListJSON(t, adminListRes)
	adminList := grantDecodeGrants(t, adminListRes)
	nameRequireStr(t, "admin g3 project_name", nameFindGrant(t, adminList, g3.GrantID).Resources[0].ProjectName, "vault")
	adminG4 := nameFindGrant(t, adminList, g4.GrantID.String()).Resources[0]
	nameRequireAbsent(t, "admin g4 project_id", adminG4.ProjectID)
	nameRequireAbsent(t, "admin g4 project_name", adminG4.ProjectName)
	nameRequireAbsent(t, "admin g4 file_path", adminG4.FilePath)
	nameRequireAbsent(t, "admin g4 classification", adminG4.Classification)
	if adminG4.Owner != nil {
		t.Errorf("admin g4 owner=%+v want absent (file removed from snapshot)", adminG4.Owner)
	}

	// ---- bob（受益人）列表：仅对可见资源返回名称 ----
	bobListRes := h.grantListGrants(bobC, "")
	bobListRes.ExpectStatus(t, http.StatusOK)
	grantAssertGrantListJSON(t, bobListRes)
	bobList := grantDecodeGrants(t, bobListRes)

	b1 := nameFindGrant(t, bobList, g1.GrantID)
	nameRequireStr(t, "bob g1 project_name", b1.Resources[0].ProjectName, "alpha")
	nameRequireStr(t, "bob g1 subject.display_name", b1.Subject.DisplayName, "Bob")

	b2 := nameFindGrant(t, bobList, g2.GrantID)
	rB2 := b2.Resources[0]
	if rB2.Type != "file" || rB2.ID != fRestricted.FileID.String() {
		t.Errorf("bob g2 resource type/id=%s/%s", rB2.Type, rB2.ID)
	}
	// pending 尚未形成有效授权：restricted 文件对 bob 不可见 → 只保留 type/id。
	nameRequireAbsent(t, "bob g2 project_id", rB2.ProjectID)
	nameRequireAbsent(t, "bob g2 project_name", rB2.ProjectName)
	nameRequireAbsent(t, "bob g2 file_path", rB2.FilePath)
	nameRequireAbsent(t, "bob g2 classification", rB2.Classification)
	if rB2.Owner != nil {
		t.Errorf("bob g2 owner=%+v want absent", rB2.Owner)
	}
	nameRequireStr(t, "bob g2 subject.display_name", b2.Subject.DisplayName, "Bob")

	b3 := nameFindGrant(t, bobList, g3.GrantID)
	nameRequireAbsent(t, "bob g3 project_id", b3.Resources[0].ProjectID)
	nameRequireAbsent(t, "bob g3 project_name", b3.Resources[0].ProjectName)
	nameRequireAbsent(t, "bob g3 classification", b3.Resources[0].Classification)

	b4 := nameFindGrant(t, bobList, g4.GrantID.String())
	nameRequireAbsent(t, "bob g4 project_id", b4.Resources[0].ProjectID)
	nameRequireAbsent(t, "bob g4 file_path", b4.Resources[0].FilePath)

	b5 := nameFindGrant(t, bobList, g5.GrantID)
	nameRequireStr(t, "bob g5 subject.display_name", b5.Subject.DisplayName, "team")
	nameRequireAbsent(t, "bob g5 subject.username", b5.Subject.Username)
	nameRequireStr(t, "bob g5 project_name", b5.Resources[0].ProjectName, "alpha")

	b6 := nameFindGrant(t, bobList, g6.GrantID)
	if b6.CreatedBy == nil || b6.CreatedBy.UserID != bob.UserID.String() {
		t.Errorf("bob g6 created_by=%+v want self", b6.CreatedBy)
	}

	// ---- 审批 g2 后：bob 获得 fRestricted 的有效 view 授权 → 资源名称可见 ----
	appRes := h.grantApprove(aliceC, uuid.MustParse(g2.GrantID), map[string]any{})
	appRes.ExpectStatus(t, http.StatusOK)
	grantAssertGrantJSON(t, appRes)
	bobList = grantDecodeGrants(t, h.grantListGrants(bobC, "").ExpectStatus(t, http.StatusOK))
	b2After := nameFindGrant(t, bobList, g2.GrantID)
	rB2After := b2After.Resources[0]
	nameRequireStr(t, "approved g2 project_id", rB2After.ProjectID, alpha.ProjectID.String())
	nameRequireStr(t, "approved g2 project_name", rB2After.ProjectName, "alpha")
	nameRequireStr(t, "approved g2 file_path", rB2After.FilePath, "docs/secret.md")
	nameRequireStr(t, "approved g2 classification", rB2After.Classification, "L2")
	if rB2After.Owner == nil || rB2After.Owner.DisplayName != "Alice" {
		t.Errorf("approved g2 owner=%+v want Alice", rB2After.Owner)
	}

	// ---- 已移出快照文件对 owner 也不返回名称；hidden 项目对 owner 可见名称 ----
	aliceList := grantDecodeGrants(t, h.grantListGrants(aliceC, "").ExpectStatus(t, http.StatusOK))
	aliceG4 := nameFindGrant(t, aliceList, g4.GrantID.String()).Resources[0]
	nameRequireAbsent(t, "alice g4 project_id", aliceG4.ProjectID)
	nameRequireAbsent(t, "alice g4 project_name", aliceG4.ProjectName)
	aliceG3 := nameFindGrant(t, aliceList, g3.GrantID)
	nameRequireStr(t, "alice g3 project_name (owner sees hidden)", aliceG3.Resources[0].ProjectName, "vault")

	// ---- 名称按当前记录解析：改用户显示名、组名后，旧授权的新查询立即反映 ----
	if res := admin.PostJSON("/api/v1/users/update?user_id="+bob.UserID.String(), map[string]any{"display_name": "Robert"}); res.Status != http.StatusOK {
		t.Fatalf("update bob display_name status=%d", res.Status)
	}
	if res := admin.PostJSON("/api/v1/users/update?user_id="+alice.UserID.String(), map[string]any{"display_name": "Alicia"}); res.Status != http.StatusOK {
		t.Fatalf("update alice display_name status=%d", res.Status)
	}
	if res := admin.PostJSON("/api/v1/groups/update?group_id="+team.GroupID.String(), map[string]any{"name": "新团队"}); res.Status != http.StatusOK {
		t.Fatalf("update group name status=%d", res.Status)
	}
	after := grantDecodeGrants(t, h.grantListGrants(admin, "").ExpectStatus(t, http.StatusOK))
	ag1 := nameFindGrant(t, after, g1.GrantID)
	nameRequireStr(t, "renamed subject.display_name", ag1.Subject.DisplayName, "Robert")
	nameRequireStr(t, "renamed subject.username", ag1.Subject.Username, "bob")
	if ag1.CreatedBy == nil || ag1.CreatedBy.DisplayName != "Alicia" {
		t.Errorf("renamed created_by=%+v want Alicia", ag1.CreatedBy)
	}
	if ag1.Resources[0].Owner == nil || ag1.Resources[0].Owner.DisplayName != "Alicia" {
		t.Errorf("renamed resource.owner=%+v want Alicia", ag1.Resources[0].Owner)
	}
	ag2 := nameFindGrant(t, after, g2.GrantID)
	if ag2.DecidedBy == nil || ag2.DecidedBy.DisplayName != "Alicia" {
		t.Errorf("renamed decided_by=%+v want Alicia", ag2.DecidedBy)
	}
	ag5 := nameFindGrant(t, after, g5.GrantID)
	nameRequireStr(t, "renamed group display_name", ag5.Subject.DisplayName, "新团队")
}

type nameConnectorCreate struct {
	Connector  connectorJSON `json:"connector"`
	Credential string        `json:"credential"`
}

// TestConnectorNameAndProjectConnectorInfo 覆盖 A2：
//   - POST /connectors/create 可选 {name}（空 body/{} 仍成功；校验、去空白、128 上限、控制字符、null/未知字段）；
//   - Connector.name 在列表/详情回显，未命名省略；
//   - /search 卡片与 /projects/detail 补充 connector_name/connector_owner；
//   - 不扩大连接器枚举范围。
func TestConnectorNameAndProjectConnectorInfo(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	bob := h.SeedUser("bob", "Bob")
	aliceC := h.UserClient("alice")
	bobC := h.UserClient("bob")

	countBefore := countRows(t, h, `SELECT count(*) FROM connectors`)

	// 带名称创建：去首尾空白后保存并回显。
	res := aliceC.PostJSON("/api/v1/connectors/create", map[string]any{"name": "  财务连接器  "})
	res.ExpectStatus(t, http.StatusCreated)
	var createdName nameConnectorCreate
	res.Decode(t, &createdName)
	nameRequireStr(t, "created connector.name", createdName.Connector.Name, "财务连接器")
	if !strings.Contains(res.Text(), `"name":"财务连接器"`) {
		t.Errorf("create response missing echoed name: %s", res.Text())
	}
	var storedName *string
	if err := h.Pool.QueryRow(context.Background(), `SELECT name FROM connectors WHERE connector_id=$1`, createdName.Connector.ConnectorID).Scan(&storedName); err != nil {
		t.Fatalf("query connector name: %v", err)
	}
	nameRequireStr(t, "stored connector.name", storedName, "财务连接器")

	// 空 body / {}：创建未命名连接器，响应省略 name，数据库为 NULL；旧客户端行为不变。
	for _, tc := range []struct {
		name  string
		call  func() *Result
		label string
	}{
		{name: "empty body", call: func() *Result { return aliceC.Post("/api/v1/connectors/create") }, label: "empty"},
		{name: "empty object", call: func() *Result { return aliceC.PostJSON("/api/v1/connectors/create", map[string]any{}) }, label: "{}"},
	} {
		r := tc.call()
		r.ExpectStatus(t, http.StatusCreated)
		var created nameConnectorCreate
		r.Decode(t, &created)
		if created.Connector.Name != nil {
			t.Errorf("%s: unnamed connector name=%q want absent", tc.name, *created.Connector.Name)
		}
		if strings.Contains(r.Text(), `"name"`) {
			t.Errorf("%s: unnamed connector response must omit name: %s", tc.name, r.Text())
		}
		var nullName *string
		if err := h.Pool.QueryRow(context.Background(), `SELECT name FROM connectors WHERE connector_id=$1`, created.Connector.ConnectorID).Scan(&nullName); err != nil {
			t.Fatalf("%s: query connector name: %v", tc.name, err)
		}
		if nullName != nil {
			t.Errorf("%s: stored name=%q want NULL", tc.name, *nullName)
		}
	}

	// 128 个 Unicode 字符（边界）允许。
	name128 := strings.Repeat("连", 128)
	r128 := aliceC.PostJSON("/api/v1/connectors/create", map[string]any{"name": name128})
	r128.ExpectStatus(t, http.StatusCreated)
	var created128 nameConnectorCreate
	r128.Decode(t, &created128)
	nameRequireStr(t, "128-char connector.name", created128.Connector.Name, name128)

	// 非法名称/请求体 → 422 validation.failed，且不创建连接器。
	countBeforeInvalid := countRows(t, h, `SELECT count(*) FROM connectors`)
	invalidBodies := []struct {
		label string
		body  any
	}{
		{"empty string", map[string]any{"name": ""}},
		{"whitespace only", map[string]any{"name": "   "}},
		{"129 runes", map[string]any{"name": strings.Repeat("连", 129)}},
		{"control newline", map[string]any{"name": "a\nb"}},
		{"control NUL", map[string]any{"name": "a\x00b"}},
		{"null name", map[string]any{"name": nil}},
		{"non-string name", map[string]any{"name": 123}},
		{"unknown field", map[string]any{"title": "x"}},
	}
	for _, tc := range invalidBodies {
		res := aliceC.PostJSON("/api/v1/connectors/create", tc.body)
		res.ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	}
	malformed := aliceC.Do(http.MethodPost, "/api/v1/connectors/create", strings.NewReader("{"), map[string]string{"Content-Type": "application/json"})
	malformed.ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	if after := countRows(t, h, `SELECT count(*) FROM connectors`); after != countBeforeInvalid {
		t.Errorf("invalid create requests must not insert connectors: before=%d after=%d", countBeforeInvalid, after)
	}

	// 列表/详情回显 name；普通用户仍只能看到自己的连接器（不扩大枚举）。
	var aliceList, bobList []connectorJSON
	aliceC.Post("/api/v1/connectors/list").ExpectStatus(t, http.StatusOK).Decode(t, &aliceList)
	bobC.Post("/api/v1/connectors/list").ExpectStatus(t, http.StatusOK).Decode(t, &bobList)
	if len(aliceList) != 4 || len(bobList) != 0 {
		t.Fatalf("connector lists: alice=%d bob=%d (want 4/0)", len(aliceList), len(bobList))
	}
	namedInList := false
	for _, c := range aliceList {
		if c.ConnectorID == createdName.Connector.ConnectorID {
			namedInList = c.Name != nil && *c.Name == "财务连接器"
		}
	}
	if !namedInList {
		t.Errorf("named connector missing/unnamed in list: %+v", aliceList)
	}
	var detail connectorJSON
	aliceC.Post("/api/v1/connectors/detail?connector_id="+createdName.Connector.ConnectorID).ExpectStatus(t, http.StatusOK).Decode(t, &detail)
	nameRequireStr(t, "detail connector.name", detail.Name, "财务连接器")

	// bob 的未命名连接器（用于项目/检索的 connector_owner 回退场景）。
	var bobCreated nameConnectorCreate
	bobC.Post("/api/v1/connectors/create").ExpectStatus(t, http.StatusCreated).Decode(t, &bobCreated)
	bobConn := bobCreated.Connector

	// 两个项目：alpha 属于 alice 的命名连接器；beta 属于 bob 的未命名连接器。
	alpha := h.SeedProject(SeedProjectSpec{ConnectorID: uuid.MustParse(createdName.Connector.ConnectorID), OwnerID: alice.UserID, Name: "alpha"})
	h.SeedFile(SeedFileSpec{ProjectID: alpha.ProjectID, Path: "a.md", Classification: "L1", Discoverability: "public"})
	beta := h.SeedProject(SeedProjectSpec{ConnectorID: uuid.MustParse(bobConn.ConnectorID), OwnerID: bob.UserID, Name: "beta"})
	h.SeedFile(SeedFileSpec{ProjectID: beta.ProjectID, Path: "b.md", Classification: "L1", Discoverability: "public"})

	// /search：bob 可见 alpha（public）与 beta（owner）。
	searchRes := bobC.Post("/api/v1/search")
	searchRes.ExpectStatus(t, http.StatusOK)
	var page search.Page
	searchRes.Decode(t, &page)
	cards := map[uuid.UUID]search.ProjectCard{}
	for _, card := range page.Items {
		cards[card.ProjectID] = card
	}
	cardA, ok := cards[alpha.ProjectID]
	if !ok {
		t.Fatal("search: alpha card missing")
	}
	nameRequireStr(t, "search alpha.connector_name", cardA.ConnectorName, "财务连接器")
	if cardA.ConnectorOwner == nil || cardA.ConnectorOwner.UserID != alice.UserID || cardA.ConnectorOwner.DisplayName != "Alice" {
		t.Errorf("search alpha.connector_owner=%+v want Alice", cardA.ConnectorOwner)
	}
	cardB, ok := cards[beta.ProjectID]
	if !ok {
		t.Fatal("search: beta card missing")
	}
	nameRequireAbsent(t, "search beta.connector_name (unnamed)", cardB.ConnectorName)
	if cardB.ConnectorOwner == nil || cardB.ConnectorOwner.UserID != bob.UserID || cardB.ConnectorOwner.DisplayName != "Bob" {
		t.Errorf("search beta.connector_owner=%+v want Bob", cardB.ConnectorOwner)
	}

	// /projects/detail：同样补充 connector_name/connector_owner（未命名省略名称）。
	detailA := h.catalogDetail(bobC, alpha.ProjectID)
	nameRequireStr(t, "detail alpha.connector_name", detailA.ConnectorName, "财务连接器")
	if detailA.ConnectorOwner == nil || detailA.ConnectorOwner.UserID != alice.UserID || detailA.ConnectorOwner.DisplayName != "Alice" {
		t.Errorf("detail alpha.connector_owner=%+v want Alice", detailA.ConnectorOwner)
	}
	detailB := h.catalogDetail(bobC, beta.ProjectID)
	nameRequireAbsent(t, "detail beta.connector_name (unnamed)", detailB.ConnectorName)
	if detailB.ConnectorOwner == nil || detailB.ConnectorOwner.UserID != bob.UserID || detailB.ConnectorOwner.DisplayName != "Bob" {
		t.Errorf("detail beta.connector_owner=%+v want Bob", detailB.ConnectorOwner)
	}

	// 不扩大连接器枚举：bob 仍看不到 alice 的连接器；连接器列表只含自己的。
	bobC.Post("/api/v1/connectors/detail?connector_id="+createdName.Connector.ConnectorID).
		ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)
	var bobList2 []connectorJSON
	bobC.Post("/api/v1/connectors/list").ExpectStatus(t, http.StatusOK).Decode(t, &bobList2)
	if len(bobList2) != 1 || bobList2[0].ConnectorID != bobConn.ConnectorID {
		t.Errorf("bob connector list=%+v want only own connector", bobList2)
	}
	if got := countRows(t, h, `SELECT count(*) FROM connectors`); got != countBefore+5 {
		t.Errorf("connector count=%d want %d", got, countBefore+5)
	}
}

func (h *Harness) catalogDetail(c *Client, projectID uuid.UUID) catalog.ProjectDetail {
	h.T.Helper()
	res := c.Post("/api/v1/projects/detail?project_id=" + projectID.String())
	res.ExpectStatus(h.T, http.StatusOK)
	var detail catalog.ProjectDetail
	res.Decode(h.T, &detail)
	return detail
}

// ---------------- A3：审计显示名与 actor_username 过滤 ----------------

type nameAuditActor struct {
	Type          string `json:"type"`
	ID            string `json:"id"`
	Username      string `json:"username"`
	DisplayName   string `json:"display_name"`
	ConnectorName string `json:"connector_name"`
}

type nameAuditResource struct {
	Type          string `json:"type"`
	ID            string `json:"id"`
	ConnectorID   string `json:"connector_id"`
	ProjectID     string `json:"project_id"`
	Path          string `json:"path"`
	GroupName     string `json:"group_name"`
	DisplayName   string `json:"display_name"`
	ProjectName   string `json:"project_name"`
	ConnectorName string `json:"connector_name"`
}

type nameAuditItem struct {
	EventID  string            `json:"event_id"`
	Actor    nameAuditActor    `json:"actor"`
	Action   string            `json:"action"`
	Resource nameAuditResource `json:"resource"`
	Decision string            `json:"decision"`
	Reason   string            `json:"reason"`
	Request  string            `json:"request_id"`
}

type nameAuditPage struct {
	Items []nameAuditItem `json:"items"`
	Page  int             `json:"page"`
	Size  int             `json:"page_size"`
	Total int             `json:"total"`
}

func nameAuditWindow(base time.Time) string {
	return "?from=" + url.QueryEscape(base.Format(time.RFC3339)) +
		"&to=" + url.QueryEscape(base.Add(time.Hour).Format(time.RFC3339)) + "&page_size=200"
}

func (h *Harness) nameAuditQuery(t *testing.T, c *Client, rawQuery string) nameAuditPage {
	t.Helper()
	res := c.Post("/api/v1/audit/query" + rawQuery)
	res.ExpectStatus(t, http.StatusOK)
	var page nameAuditPage
	res.Decode(t, &page)
	return page
}

func nameAuditByID(t *testing.T, page nameAuditPage) map[string]nameAuditItem {
	t.Helper()
	out := make(map[string]nameAuditItem, len(page.Items))
	for _, it := range page.Items {
		out[it.EventID] = it
	}
	return out
}

func nameAuditIDs(page nameAuditPage) map[string]bool {
	out := make(map[string]bool, len(page.Items))
	for _, it := range page.Items {
		out[it.EventID] = true
	}
	return out
}

func nameRequireIDSet(t *testing.T, label string, got map[string]bool, want ...string) {
	t.Helper()
	wantSet := map[string]bool{}
	for _, id := range want {
		wantSet[id] = true
	}
	for id := range wantSet {
		if !got[id] {
			t.Errorf("%s: missing event %s", label, id)
		}
	}
	for id := range got {
		if !wantSet[id] {
			t.Errorf("%s: unexpected event %s", label, id)
		}
	}
}

// TestAuditNameEnrichment 覆盖 A3 显示名：
//   - actor.display_name/username（user）、actor.connector_name（connector，且连接器可见/已命名）；
//   - resource.display_name/project_name/connector_name 与既有 group_name/path；
//   - 可见性：事件可见但资源不可见/hidden/已移出快照时不返回名称；资源可见性改变后名称随之出现；
//   - 名称按当前记录解析（改显示名/组名后旧事件立即反映）。
func TestAuditNameEnrichment(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	bob := h.SeedUser("bob", "Bob")
	admin := h.AdminClient()
	aliceC := h.UserClient("alice")
	bobC := h.UserClient("bob")

	// alice 的命名连接器；bob 的未命名连接器（SeedConnector 无 name）。
	connRes := aliceC.PostJSON("/api/v1/connectors/create", map[string]any{"name": "财务连接器"})
	connRes.ExpectStatus(t, http.StatusCreated)
	var connA nameConnectorCreate
	connRes.Decode(t, &connA)
	connAID := uuid.MustParse(connA.Connector.ConnectorID)
	connB, _ := h.SeedConnector(bob.UserID)

	alpha := h.SeedProject(SeedProjectSpec{ConnectorID: connAID, OwnerID: alice.UserID, Name: "alpha", Discoverability: "public"})
	vault := h.SeedProject(SeedProjectSpec{ConnectorID: connAID, OwnerID: alice.UserID, Name: "vault", Discoverability: "hidden"})
	rest := h.SeedProject(SeedProjectSpec{ConnectorID: connAID, OwnerID: alice.UserID, Name: "rest", Discoverability: "restricted"})
	bobProj := h.SeedProject(SeedProjectSpec{ConnectorID: connB.ConnectorID, OwnerID: bob.UserID, Name: "bobProj", Discoverability: "public"})
	fPub := h.SeedFile(SeedFileSpec{ProjectID: alpha.ProjectID, Path: "pub.md", Classification: "L1", Discoverability: "public"})
	fRestricted := h.SeedFile(SeedFileSpec{ProjectID: alpha.ProjectID, Path: "secret.md", Classification: "L2", Discoverability: "restricted"})
	fHidden := h.SeedFile(SeedFileSpec{ProjectID: alpha.ProjectID, Path: "hidden.md", Classification: "L1", Discoverability: "hidden"})
	absent := false
	fAbsent := h.SeedFile(SeedFileSpec{ProjectID: alpha.ProjectID, Path: "gone.md", Classification: "L1", Present: &absent})
	vFile := h.SeedFile(SeedFileSpec{ProjectID: vault.ProjectID, Path: "v.md", Classification: "L1", Discoverability: "public"})
	rFile := h.SeedFile(SeedFileSpec{ProjectID: rest.ProjectID, Path: "r.md", Classification: "L1", Discoverability: "public"})
	bFile := h.SeedFile(SeedFileSpec{ProjectID: bobProj.ProjectID, Path: "b.md", Classification: "L1", Discoverability: "public"})

	team := h.SeedGroup("运营组", alice.UserID)
	h.AddGroupMember(team.GroupID, bob.UserID)

	// bob 的 PAT（用于 pat 资源显示名）。
	bobC.PostJSON("/api/v1/pats/create", map[string]any{"name": "bob-pat"}).ExpectStatus(t, http.StatusCreated)
	var bobPatID uuid.UUID
	if err := h.Pool.QueryRow(context.Background(), `SELECT pat_id FROM pats WHERE user_id=$1 AND name=$2`, bob.UserID, "bob-pat").Scan(&bobPatID); err != nil {
		t.Fatalf("load bob pat: %v", err)
	}

	// 在窗口内直接写入受控事件（HTTP 登录/创建连接器等事件发生在窗口之前）。
	base := h.Now().Add(time.Hour).Truncate(time.Second)
	ids := map[string]uuid.UUID{}
	events := []struct {
		name  string
		event audit.Event
	}{
		{"E1", audit.Event{Actor: audit.Actor{Type: model.ActorTypeUser, ID: alice.UserID.String()}, Action: audit.ActionProjectView,
			Resource: audit.Resource{Type: "project", ID: alpha.ProjectID.String(), ConnectorID: connAID.String(), ProjectID: alpha.ProjectID.String()}, Decision: model.DecisionAllow}},
		{"E2", audit.Event{Actor: audit.Actor{Type: model.ActorTypeUser, ID: alice.UserID.String()}, Action: audit.ActionFileView,
			Resource: audit.Resource{Type: "file", ID: fPub.FileID.String(), ConnectorID: connAID.String(), ProjectID: alpha.ProjectID.String(), Path: fPub.Path}, Decision: model.DecisionAllow}},
		{"E3", audit.Event{Actor: audit.Actor{Type: model.ActorTypeUser, ID: alice.UserID.String()}, Action: audit.ActionConnectorCreate,
			Resource: audit.Resource{Type: "connector", ID: connAID.String()}, Decision: model.DecisionRecorded}},
		{"E4", audit.Event{Actor: audit.Actor{Type: model.ActorTypeUser, ID: bob.UserID.String()}, Action: audit.ActionProjectView,
			Resource: audit.Resource{Type: "project", ID: vault.ProjectID.String(), ConnectorID: connAID.String(), ProjectID: vault.ProjectID.String()}, Decision: model.DecisionDeny}},
		{"E5", audit.Event{Actor: audit.Actor{Type: model.ActorTypeUser, ID: bob.UserID.String()}, Action: audit.ActionFileView,
			Resource: audit.Resource{Type: "file", ID: fRestricted.FileID.String(), ConnectorID: connAID.String(), ProjectID: alpha.ProjectID.String(), Path: fRestricted.Path}, Decision: model.DecisionDeny}},
		{"E6", audit.Event{Actor: audit.Actor{Type: model.ActorTypeUser, ID: bob.UserID.String()}, Action: audit.ActionFileView,
			Resource: audit.Resource{Type: "file", ID: fAbsent.FileID.String(), ConnectorID: connAID.String(), ProjectID: alpha.ProjectID.String(), Path: fAbsent.Path}, Decision: model.DecisionDeny}},
		{"E7", audit.Event{Actor: audit.Actor{Type: model.ActorTypeUser, ID: bob.UserID.String()}, Action: audit.ActionFileView,
			Resource: audit.Resource{Type: "file", ID: fHidden.FileID.String(), ConnectorID: connAID.String(), ProjectID: alpha.ProjectID.String(), Path: fHidden.Path}, Decision: model.DecisionDeny}},
		{"E8", audit.Event{Actor: audit.Actor{Type: model.ActorTypeUser, ID: h.AdminUser.UserID.String()}, Action: audit.ActionUserUpdate,
			Resource: audit.Resource{Type: "user", ID: bob.UserID.String()}, Decision: model.DecisionRecorded}},
		{"E9", audit.Event{Actor: audit.Actor{Type: model.ActorTypeUser, ID: h.AdminUser.UserID.String()}, Action: audit.ActionGroupUpdate,
			Resource: audit.Resource{Type: "group", ID: team.GroupID.String()}, Decision: model.DecisionRecorded}},
		{"E10", audit.Event{Actor: audit.Actor{Type: model.ActorTypeUser, ID: bob.UserID.String()}, Action: audit.ActionPatCreate,
			Resource: audit.Resource{Type: "pat", ID: bobPatID.String()}, Decision: model.DecisionRecorded}},
		{"E11", audit.Event{Actor: audit.Actor{Type: model.ActorTypeUser, ID: alice.UserID.String()}, Action: audit.ActionFileView,
			Resource: audit.Resource{Type: "file", ID: vFile.FileID.String(), ConnectorID: connAID.String(), ProjectID: vault.ProjectID.String(), Path: vFile.Path}, Decision: model.DecisionAllow}},
		{"E12", audit.Event{Actor: audit.Actor{Type: model.ActorTypeConnector, ID: connAID.String()}, Action: audit.ActionTicketRedeem,
			Resource: audit.Resource{Type: "file", ID: fPub.FileID.String(), ConnectorID: connAID.String(), ProjectID: alpha.ProjectID.String(), Path: fPub.Path}, Decision: model.DecisionAllow}},
		{"E13", audit.Event{Actor: audit.Actor{Type: model.ActorTypeConnector, ID: connB.ConnectorID.String()}, Action: audit.ActionTicketRedeem,
			Resource: audit.Resource{Type: "file", ID: fPub.FileID.String(), ConnectorID: connB.ConnectorID.String(), ProjectID: alpha.ProjectID.String(), Path: fPub.Path}, Decision: model.DecisionAllow}},
		{"E14", audit.Event{Actor: audit.Actor{Type: model.ActorTypeUser, ID: bob.UserID.String()}, Action: audit.ActionConnectorCredReset,
			Resource: audit.Resource{Type: "connector", ID: connAID.String()}, Decision: model.DecisionRecorded}},
		{"E15", audit.Event{Actor: audit.Actor{Type: model.ActorTypeUser, ID: bob.UserID.String()}, Action: audit.ActionProjectView,
			Resource: audit.Resource{Type: "project", ID: alpha.ProjectID.String(), ConnectorID: connAID.String(), ProjectID: alpha.ProjectID.String()}, Decision: model.DecisionAllow}},
		{"E16", audit.Event{Actor: audit.Actor{Type: model.ActorTypeUser, ID: bob.UserID.String()}, Action: audit.ActionFileView,
			Resource: audit.Resource{Type: "file", ID: bFile.FileID.String(), ConnectorID: connB.ConnectorID.String(), ProjectID: bobProj.ProjectID.String(), Path: bFile.Path}, Decision: model.DecisionAllow}},
		{"E17", audit.Event{Actor: audit.Actor{Type: model.ActorTypeUser, ID: bob.UserID.String()}, Action: audit.ActionFileView,
			Resource: audit.Resource{Type: "file", ID: fPub.FileID.String(), ConnectorID: connAID.String(), ProjectID: alpha.ProjectID.String(), Path: fPub.Path}, Decision: model.DecisionAllow}},
		{"E18", audit.Event{Actor: audit.Actor{Type: model.ActorTypeSystem, ID: "scheduler"}, Action: audit.ActionGrantExpire,
			Resource: audit.Resource{Type: "grant", ID: uuid.NewString(), ProjectID: alpha.ProjectID.String()}, Decision: model.DecisionExpired}},
		{"E19", audit.Event{Actor: audit.Actor{Type: model.ActorTypeUser, ID: bob.UserID.String()}, Action: audit.ActionProjectView,
			Resource: audit.Resource{Type: "project", ID: rest.ProjectID.String(), ConnectorID: connAID.String(), ProjectID: rest.ProjectID.String()}, Decision: model.DecisionDeny}},
		{"E20", audit.Event{Actor: audit.Actor{Type: model.ActorTypeUser, ID: bob.UserID.String()}, Action: audit.ActionFileView,
			Resource: audit.Resource{Type: "file", ID: rFile.FileID.String(), ConnectorID: connAID.String(), ProjectID: rest.ProjectID.String(), Path: rFile.Path}, Decision: model.DecisionDeny}},
	}
	for i, ev := range events {
		ev.event.EventID = uuid.New()
		ev.event.OccurredAt = base.Add(time.Duration(i) * time.Second)
		ev.event.RequestID = "name-" + ev.name
		if err := h.Audit.Write(context.Background(), ev.event); err != nil {
			t.Fatalf("write audit %s: %v", ev.name, err)
		}
		ids[ev.name] = ev.event.EventID
	}
	window := nameAuditWindow(base)

	// ---- admin：全部事件、全部名称（含 hidden 资源；present=false 文件仍不返回名称）----
	adminPage := h.nameAuditQuery(t, admin, window)
	if adminPage.Total != len(events) {
		t.Fatalf("admin window total=%d want %d", adminPage.Total, len(events))
	}
	a := nameAuditByID(t, adminPage)
	ev1 := a[ids["E1"].String()]
	if ev1.Actor.Username != "alice" || ev1.Actor.DisplayName != "Alice" {
		t.Errorf("E1 actor=%+v", ev1.Actor)
	}
	if ev1.Resource.DisplayName != "alpha" || ev1.Resource.ProjectName != "alpha" || ev1.Resource.ConnectorName != "财务连接器" {
		t.Errorf("E1 resource=%+v", ev1.Resource)
	}
	ev2 := a[ids["E2"].String()]
	if ev2.Resource.DisplayName != "alpha / pub.md" || ev2.Resource.ProjectName != "alpha" || ev2.Resource.ConnectorName != "财务连接器" {
		t.Errorf("E2 resource=%+v", ev2.Resource)
	}
	ev3 := a[ids["E3"].String()]
	if ev3.Resource.DisplayName != "财务连接器" || ev3.Resource.ConnectorName != "财务连接器" {
		t.Errorf("E3 resource=%+v", ev3.Resource)
	}
	ev4 := a[ids["E4"].String()]
	if ev4.Resource.DisplayName != "vault" || ev4.Resource.ProjectName != "vault" || ev4.Resource.ConnectorName != "财务连接器" {
		t.Errorf("E4 (admin sees hidden project names) resource=%+v", ev4.Resource)
	}
	ev6 := a[ids["E6"].String()]
	if ev6.Resource.DisplayName != "" || ev6.Resource.ProjectName != "" || ev6.Resource.ConnectorName != "" {
		t.Errorf("E6 (file removed from snapshot) must not expose names: %+v", ev6.Resource)
	}
	ev7 := a[ids["E7"].String()]
	if ev7.Resource.DisplayName != "alpha / hidden.md" {
		t.Errorf("E7 (admin sees hidden file names) resource=%+v", ev7.Resource)
	}
	ev8 := a[ids["E8"].String()]
	if ev8.Resource.DisplayName != "Bob" {
		t.Errorf("E8 user resource=%+v want display_name Bob", ev8.Resource)
	}
	ev9 := a[ids["E9"].String()]
	if ev9.Resource.GroupName != "运营组" || ev9.Resource.DisplayName != "运营组" {
		t.Errorf("E9 group resource=%+v", ev9.Resource)
	}
	ev10 := a[ids["E10"].String()]
	if ev10.Resource.DisplayName != "bob-pat" {
		t.Errorf("E10 pat resource=%+v want display_name bob-pat", ev10.Resource)
	}
	ev11 := a[ids["E11"].String()]
	if ev11.Resource.DisplayName != "vault / v.md" || ev11.Resource.ProjectName != "vault" {
		t.Errorf("E11 resource=%+v", ev11.Resource)
	}
	ev12 := a[ids["E12"].String()]
	if ev12.Actor.ConnectorName != "财务连接器" || ev12.Resource.DisplayName != "alpha / pub.md" {
		t.Errorf("E12 actor/resource=%+v/%+v", ev12.Actor, ev12.Resource)
	}
	ev13 := a[ids["E13"].String()]
	if ev13.Actor.ConnectorName != "" {
		t.Errorf("E13 actor connector is unnamed; connector_name=%q want empty", ev13.Actor.ConnectorName)
	}
	ev14 := a[ids["E14"].String()]
	if ev14.Resource.DisplayName != "财务连接器" || ev14.Resource.ConnectorName != "财务连接器" {
		t.Errorf("E14 resource=%+v", ev14.Resource)
	}
	ev18 := a[ids["E18"].String()]
	if ev18.Resource.DisplayName != "" || ev18.Resource.ProjectName != "" || ev18.Resource.ConnectorName != "" {
		t.Errorf("E18 grant resource must not gain names: %+v", ev18.Resource)
	}
	ev19 := a[ids["E19"].String()]
	if ev19.Resource.DisplayName != "rest" || ev19.Resource.ProjectName != "rest" {
		t.Errorf("E19 resource=%+v", ev19.Resource)
	}
	ev20 := a[ids["E20"].String()]
	if ev20.Resource.DisplayName != "rest / r.md" || ev20.Resource.ProjectName != "rest" {
		t.Errorf("E20 resource=%+v", ev20.Resource)
	}

	// ---- bob（非 admin）：事件可见性不变；事件可见但资源不可见时只保留既有字段 ----
	bobPage := h.nameAuditQuery(t, bobC, window)
	bobItems := nameAuditByID(t, bobPage)
	nameRequireIDSet(t, "bob visible events", nameAuditIDs(bobPage),
		ids["E4"].String(), ids["E5"].String(), ids["E6"].String(), ids["E7"].String(),
		ids["E10"].String(), ids["E13"].String(), ids["E14"].String(), ids["E15"].String(),
		ids["E16"].String(), ids["E17"].String(), ids["E19"].String(), ids["E20"].String())

	b4 := bobItems[ids["E4"].String()]
	if b4.Actor.Username != "bob" || b4.Actor.DisplayName != "Bob" {
		t.Errorf("bob E4 actor=%+v", b4.Actor)
	}
	if b4.Resource.DisplayName != "" || b4.Resource.ProjectName != "" || b4.Resource.ConnectorName != "" {
		t.Errorf("bob E4 hidden project must not expose names: %+v", b4.Resource)
	}
	for _, name := range []string{"E5", "E6", "E7", "E19", "E20"} {
		r := bobItems[ids[name].String()].Resource
		if r.DisplayName != "" || r.ProjectName != "" || r.ConnectorName != "" {
			t.Errorf("bob %s must not expose resource names (event visible, resource not visible): %+v", name, r)
		}
	}
	if r := bobItems[ids["E10"].String()].Resource; r.DisplayName != "bob-pat" {
		t.Errorf("bob E10 resource=%+v", r)
	}
	b13 := bobItems[ids["E13"].String()]
	if b13.Actor.ConnectorName != "" {
		t.Errorf("bob E13 actor connector unnamed: connector_name=%q", b13.Actor.ConnectorName)
	}
	if b13.Resource.DisplayName != "alpha / pub.md" || b13.Resource.ProjectName != "alpha" || b13.Resource.ConnectorName != "财务连接器" {
		t.Errorf("bob E13 public project/file names=%+v", b13.Resource)
	}
	if r := bobItems[ids["E14"].String()].Resource; r.DisplayName != "" || r.ConnectorName != "" {
		t.Errorf("bob E14 connector not owned/visible must not expose name: %+v", r)
	}
	b15 := bobItems[ids["E15"].String()]
	if b15.Resource.DisplayName != "alpha" || b15.Resource.ProjectName != "alpha" || b15.Resource.ConnectorName != "财务连接器" {
		t.Errorf("bob E15 names=%+v", b15.Resource)
	}
	b16 := bobItems[ids["E16"].String()]
	if b16.Resource.DisplayName != "bobProj / b.md" || b16.Resource.ProjectName != "bobProj" || b16.Resource.ConnectorName != "" {
		t.Errorf("bob E16 names=%+v", b16.Resource)
	}

	// ---- alice（项目/连接器 owner）：事件可见性不变；资源可见性决定名称 ----
	alicePage := h.nameAuditQuery(t, aliceC, window)
	aliceItems := nameAuditByID(t, alicePage)
	nameRequireIDSet(t, "alice visible events", nameAuditIDs(alicePage),
		ids["E1"].String(), ids["E2"].String(), ids["E3"].String(), ids["E4"].String(),
		ids["E5"].String(), ids["E6"].String(), ids["E7"].String(), ids["E11"].String(),
		ids["E12"].String(), ids["E13"].String(), ids["E14"].String(), ids["E15"].String(),
		ids["E17"].String(), ids["E18"].String(), ids["E19"].String(), ids["E20"].String())
	if r := aliceItems[ids["E4"].String()].Resource; r.DisplayName != "vault" || r.ProjectName != "vault" || r.ConnectorName != "财务连接器" {
		t.Errorf("alice E4 (owner sees hidden project) names=%+v", r)
	}
	if r := aliceItems[ids["E5"].String()].Resource; r.DisplayName != "alpha / secret.md" || r.ProjectName != "alpha" {
		t.Errorf("alice E5 (owner sees restricted file) names=%+v", r)
	}
	if r := aliceItems[ids["E6"].String()].Resource; r.DisplayName != "" || r.ProjectName != "" || r.ConnectorName != "" {
		t.Errorf("alice E6 (present=false) names=%+v want none", r)
	}
	if r := aliceItems[ids["E7"].String()].Resource; r.DisplayName != "alpha / hidden.md" {
		t.Errorf("alice E7 (owner sees hidden file) names=%+v", r)
	}
	if r := aliceItems[ids["E11"].String()].Resource; r.DisplayName != "vault / v.md" {
		t.Errorf("alice E11 names=%+v", r)
	}
	if a12 := aliceItems[ids["E12"].String()]; a12.Actor.ConnectorName != "财务连接器" {
		t.Errorf("alice E12 actor.connector_name=%q want 财务连接器", a12.Actor.ConnectorName)
	}
	if a13 := aliceItems[ids["E13"].String()]; a13.Actor.ConnectorName != "" {
		t.Errorf("alice E13 actor connector owned by bob must not expose name: %q", a13.Actor.ConnectorName)
	}
	if r := aliceItems[ids["E14"].String()].Resource; r.DisplayName != "财务连接器" || r.ConnectorName != "财务连接器" {
		t.Errorf("alice E14 connector names=%+v", r)
	}
	if r := aliceItems[ids["E18"].String()].Resource; r.DisplayName != "" || r.ProjectName != "" || r.ConnectorName != "" {
		t.Errorf("alice E18 grant names=%+v want none", r)
	}

	// ---- 资源可见性改变后名称随之出现：bob 获得 fRestricted 有效 view 授权 ----
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: bob.UserID, Action: "view", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: alpha.ProjectID, FileID: &fRestricted.FileID}}})
	bobAfterGrant := nameAuditByID(t, h.nameAuditQuery(t, bobC, window))
	if r := bobAfterGrant[ids["E5"].String()].Resource; r.DisplayName != "alpha / secret.md" || r.ProjectName != "alpha" || r.ConnectorName != "财务连接器" {
		t.Errorf("bob E5 after active file grant names=%+v", r)
	}

	// ---- 名称按当前记录解析：改显示名/组名后，旧事件查询立即反映 ----
	admin.PostJSON("/api/v1/users/update?user_id="+bob.UserID.String(), map[string]any{"display_name": "Robert"}).ExpectStatus(t, http.StatusOK)
	admin.PostJSON("/api/v1/users/update?user_id="+alice.UserID.String(), map[string]any{"display_name": "Alicia"}).ExpectStatus(t, http.StatusOK)
	admin.PostJSON("/api/v1/groups/update?group_id="+team.GroupID.String(), map[string]any{"name": "运营二组"}).ExpectStatus(t, http.StatusOK)
	renamed := nameAuditByID(t, h.nameAuditQuery(t, admin, window))
	if ev := renamed[ids["E1"].String()]; ev.Actor.DisplayName != "Alicia" {
		t.Errorf("renamed E1 actor.display_name=%q want Alicia", ev.Actor.DisplayName)
	}
	if ev := renamed[ids["E4"].String()]; ev.Actor.DisplayName != "Robert" {
		t.Errorf("renamed E4 actor.display_name=%q want Robert", ev.Actor.DisplayName)
	}
	if ev := renamed[ids["E8"].String()]; ev.Resource.DisplayName != "Robert" {
		t.Errorf("renamed E8 resource.display_name=%q want Robert", ev.Resource.DisplayName)
	}
	if ev := renamed[ids["E9"].String()]; ev.Resource.GroupName != "运营二组" || ev.Resource.DisplayName != "运营二组" {
		t.Errorf("renamed E9 resource=%+v", ev.Resource)
	}
}

// TestAuditActorUsernameFilter 覆盖 POST /audit/query?actor_username=：
//   - 去首尾空白后按当前用户记录精确匹配 username（区分大小写），仅匹配 user actor；
//   - 与 actor_id 等过滤 AND；不改变可见范围；
//   - 空白/超长/NUL → 422；查询本身不写审计。
func TestAuditActorUsernameFilter(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	bob := h.SeedUser("bob", "Bob")
	admin := h.AdminClient()
	bobC := h.UserClient("bob")

	conn, _ := h.SeedConnector(alice.UserID)
	alpha := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "alpha"})
	f1 := h.SeedFile(SeedFileSpec{ProjectID: alpha.ProjectID, Path: "a.md", Classification: "L1", Discoverability: "public"})

	// 直接写入受控事件（窗口避开登录/创建等 HTTP 审计）。
	base := h.Now().Add(time.Hour).Truncate(time.Second)
	type seedEv struct {
		name string
		ev   audit.Event
	}
	seeds := []seedEv{
		{"connector-create-alice", audit.Event{Actor: audit.Actor{Type: model.ActorTypeUser, ID: alice.UserID.String()}, Action: audit.ActionConnectorCreate,
			Resource: audit.Resource{Type: "connector", ID: conn.ConnectorID.String()}, Decision: model.DecisionRecorded}},
		{"project-view-bob-alpha", audit.Event{Actor: audit.Actor{Type: model.ActorTypeUser, ID: bob.UserID.String()}, Action: audit.ActionProjectView,
			Resource: audit.Resource{Type: "project", ID: alpha.ProjectID.String(), ProjectID: alpha.ProjectID.String()}, Decision: model.DecisionAllow}},
		{"file-view-bob", audit.Event{Actor: audit.Actor{Type: model.ActorTypeUser, ID: bob.UserID.String()}, Action: audit.ActionFileView,
			Resource: audit.Resource{Type: "file", ID: f1.FileID.String(), ProjectID: alpha.ProjectID.String(), Path: f1.Path}, Decision: model.DecisionAllow}},
		{"connector-actor-alice-conn", audit.Event{Actor: audit.Actor{Type: model.ActorTypeConnector, ID: conn.ConnectorID.String()}, Action: audit.ActionTicketRedeem,
			Resource: audit.Resource{Type: "file", ID: f1.FileID.String(), ProjectID: alpha.ProjectID.String(), Path: f1.Path}, Decision: model.DecisionAllow}},
		{"system-expire", audit.Event{Actor: audit.Actor{Type: model.ActorTypeSystem, ID: "scheduler"}, Action: audit.ActionGrantExpire,
			Resource: audit.Resource{Type: "grant", ID: uuid.NewString(), ProjectID: alpha.ProjectID.String()}, Decision: model.DecisionExpired}},
		{"project-view-alice", audit.Event{Actor: audit.Actor{Type: model.ActorTypeUser, ID: alice.UserID.String()}, Action: audit.ActionProjectView,
			Resource: audit.Resource{Type: "project", ID: alpha.ProjectID.String(), ProjectID: alpha.ProjectID.String()}, Decision: model.DecisionAllow}},
	}
	ids := map[string]uuid.UUID{}
	for i, s := range seeds {
		s.ev.EventID = uuid.New()
		s.ev.OccurredAt = base.Add(time.Duration(i) * time.Second)
		s.ev.RequestID = "actor-username-" + s.name
		if err := h.Audit.Write(context.Background(), s.ev); err != nil {
			t.Fatalf("write audit %s: %v", s.name, err)
		}
		ids[s.name] = s.ev.EventID
	}
	window := nameAuditWindow(base)
	windowQ := func(extra string) string { return window + "&" + extra }

	// 先取 admin / bob 的无过滤可见集合，用作范围不变量基线。
	adminAll := h.nameAuditQuery(t, admin, window)
	bobAll := h.nameAuditQuery(t, bobC, window)
	nameRequireIDSet(t, "admin baseline", nameAuditIDs(adminAll),
		ids["connector-create-alice"].String(), ids["project-view-bob-alpha"].String(), ids["file-view-bob"].String(),
		ids["connector-actor-alice-conn"].String(), ids["system-expire"].String(), ids["project-view-alice"].String())
	nameRequireIDSet(t, "bob baseline", nameAuditIDs(bobAll),
		ids["project-view-bob-alpha"].String(), ids["file-view-bob"].String())

	// 按当前用户记录计算“匹配 username 的 user actor 事件”；connector/system actor 不参与匹配。
	expectedFor := func(items []nameAuditItem, username string) map[string]bool {
		out := map[string]bool{}
		for _, it := range items {
			if it.Actor.Type == "user" && it.Actor.Username == username {
				out[it.EventID] = true
			}
		}
		return out
	}
	compare := func(label string, c *Client, query string, want map[string]bool) {
		t.Helper()
		page := h.nameAuditQuery(t, c, query)
		got := nameAuditIDs(page)
		if page.Total != len(want) || len(got) != len(want) {
			t.Errorf("%s: total=%d items=%d want %d", label, page.Total, len(got), len(want))
		}
		for id := range want {
			if !got[id] {
				t.Errorf("%s: missing event %s", label, id)
			}
		}
		for id := range got {
			if !want[id] {
				t.Errorf("%s: unexpected event %s", label, id)
			}
		}
	}

	// 精确匹配（区分大小写）；connector actor 即使 ID=alice 的连接器也不匹配 alice。
	compare("alice", admin, windowQ("actor_username=alice"), map[string]bool{
		ids["connector-create-alice"].String(): true,
		ids["project-view-alice"].String():     true,
	})
	compare("alice trimmed", admin, windowQ("actor_username="+url.QueryEscape("  alice  ")), expectedFor(adminAll.Items, "alice"))
	compare("bob", admin, windowQ("actor_username=bob"), map[string]bool{
		ids["project-view-bob-alpha"].String(): true,
		ids["file-view-bob"].String():          true,
	})
	compare("case sensitive", admin, windowQ("actor_username=Alice"), map[string]bool{})
	compare("unknown", admin, windowQ("actor_username=nobody"), map[string]bool{})
	compare("admin", admin, windowQ("actor_username=admin"), expectedFor(adminAll.Items, "admin"))
	// 与 actor_id AND：alice 的 username + bob 的 user_id → 空。
	compare("AND actor_id", admin, windowQ("actor_username=alice&actor_id="+bob.UserID.String()), map[string]bool{})
	// 与 action AND：仅 alice 的 connector.create。
	compare("AND action", admin, windowQ("actor_username=alice&action=connector.create"), map[string]bool{
		ids["connector-create-alice"].String(): true,
	})

	// 非 admin：过滤不扩大可见范围；bob 只看到自己可见事件中 actor 为指定用户名的子集。
	compare("bob filter bob", bobC, windowQ("actor_username=bob"), expectedFor(bobAll.Items, "bob"))
	compare("bob filter alice", bobC, windowQ("actor_username=alice"), expectedFor(bobAll.Items, "alice"))
	// 确认 bob 即使过滤 alice 也看不到 alice 的 connector.create / project.view。
	bobFilteredAlice := nameAuditIDs(h.nameAuditQuery(t, bobC, windowQ("actor_username=alice")))
	if bobFilteredAlice[ids["connector-create-alice"].String()] || bobFilteredAlice[ids["project-view-alice"].String()] {
		t.Errorf("bob actor_username=alice leaked events outside scope: %v", bobFilteredAlice)
	}
	// 过滤后仍只返回 bob 可见集合的子集。
	for id := range bobFilteredAlice {
		if !nameAuditIDs(bobAll)[id] {
			t.Errorf("bob filter returned event outside bob scope: %s", id)
		}
	}

	// 参数校验：空白、超长、NUL → 422 validation.failed。
	for _, q := range []string{
		windowQ("actor_username="),
		windowQ("actor_username=" + url.QueryEscape("   ")),
		windowQ("actor_username=" + strings.Repeat("a", 65)),
		windowQ("actor_username=" + url.QueryEscape("a\x00b")),
	} {
		h.auditQuery(admin, q).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	}

	// 审计查询本身不写审计。
	before := countRows(t, h, `SELECT count(*) FROM audit_events`)
	h.nameAuditQuery(t, admin, windowQ("actor_username=alice"))
	h.nameAuditQuery(t, bobC, windowQ("actor_username=bob"))
	if after := countRows(t, h, `SELECT count(*) FROM audit_events`); after != before {
		t.Errorf("audit query with actor_username must not write audit: before=%d after=%d", before, after)
	}
}
