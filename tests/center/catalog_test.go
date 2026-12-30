package center

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/catalog"
	"github.com/original-coding/feedstock/src/core/model"
)

// 本文件覆盖 目录端点：/projects/detail、/projects/update、/files/update 的
// 可见性、access_status、patch 权限边界、摘要重嵌入、失败回滚与审计。

// catalogDetail 调用 /projects/detail 并返回结果与解码后的 ProjectDetail。
func catalogDetail(t *testing.T, c *Client, projectID uuid.UUID) (*Result, catalog.ProjectDetail) {
	t.Helper()
	res := c.PostJSON("/api/v1/projects/detail?project_id="+projectID.String(), nil)
	var out catalog.ProjectDetail
	if res.Status == http.StatusOK {
		res.Decode(t, &out)
	}
	return res, out
}

func catalogFilePaths(files []catalog.FileDetail) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, f.Path)
	}
	return out
}

func catalogFileStatuses(files []catalog.FileDetail) map[string]string {
	out := make(map[string]string, len(files))
	for _, f := range files {
		out[f.Path] = f.AccessStatus
	}
	return out
}

func catalogFileByPathDetail(files []catalog.FileDetail, path string) *catalog.FileDetail {
	for i := range files {
		if files[i].Path == path {
			return &files[i]
		}
	}
	return nil
}

func TestProjectDetailVisibilityAndAccessStatus(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice") // owner
	bob := h.SeedUser("bob", "Bob")       // grants
	carol := h.SeedUser("carol", "Carol") // pending fetch_raw
	dave := h.SeedUser("dave", "Dave")    // fetch_raw grant on hidden file
	conn, _ := h.SeedConnector(alice.UserID)

	aliceC := h.UserClient("alice")
	bobC := h.UserClient("bob")
	carolC := h.UserClient("carol")
	daveC := h.UserClient("dave")
	adminC := h.AdminClient()
	anon := h.NewClient()

	// ---- 公共项目：public / restricted / hidden 文件 + 已移除文件 ----
	pub := h.SeedProject(SeedProjectSpec{
		ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "公开项目",
		Summary: "公开项目摘要", Tags: []string{"a", "b"}, Discoverability: "public",
	})
	fPubL1 := h.SeedFile(SeedFileSpec{ProjectID: pub.ProjectID, Path: "a-pub-l1.md", Summary: "公开 L1", Classification: "L1", Discoverability: "public"})
	fPubL2 := h.SeedFile(SeedFileSpec{ProjectID: pub.ProjectID, Path: "b-pub-l2.md", Summary: "公开 L2", Classification: "L2", Discoverability: "public"})
	fResL1 := h.SeedFile(SeedFileSpec{ProjectID: pub.ProjectID, Path: "c-res-l1.md", Summary: "受限 L1", Classification: "L1", Discoverability: "restricted"})
	fHidL1 := h.SeedFile(SeedFileSpec{ProjectID: pub.ProjectID, Path: "d-hid-l1.md", Summary: "隐藏 L1", Classification: "L1", Discoverability: "hidden"})
	fHidL2 := h.SeedFile(SeedFileSpec{ProjectID: pub.ProjectID, Path: "e-hid-l2.md", Summary: "隐藏 L2", Classification: "L2", Discoverability: "hidden"})
	absent := false
	fAbsent := h.SeedFile(SeedFileSpec{ProjectID: pub.ProjectID, Path: "f-absent.md", Summary: "已移除", Classification: "L1", Discoverability: "public", Present: &absent})

	// bob：L2 文件有效 fetch_raw；restricted L1 文件 view。
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: bob.UserID, Action: "fetch_raw", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: pub.ProjectID, FileID: &fPubL2.FileID}}})
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: bob.UserID, Action: "view", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: pub.ProjectID, FileID: &fResL1.FileID}}})
	// carol：L2 文件 pending fetch_raw。
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: carol.UserID, Action: "fetch_raw", State: "pending",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: pub.ProjectID, FileID: &fPubL2.FileID}}})
	// dave：对 hidden L2 文件有有效 fetch_raw（仍不得看到 hidden 文件）。
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: dave.UserID, Action: "fetch_raw", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: pub.ProjectID, FileID: &fHidL2.FileID}}})

	// ---- 受限项目：public 文件 + hidden 文件；bob 只有 r-pub-l2 的文件级 view ----
	rest := h.SeedProject(SeedProjectSpec{
		ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "受限项目",
		Summary: "受限项目摘要", Tags: []string{"restricted"}, Discoverability: "restricted",
	})
	rPubL1 := h.SeedFile(SeedFileSpec{ProjectID: rest.ProjectID, Path: "r-pub-l1.md", Summary: "受限项目公开 L1", Classification: "L1", Discoverability: "public"})
	rPubL2 := h.SeedFile(SeedFileSpec{ProjectID: rest.ProjectID, Path: "r-pub-l2.md", Summary: "受限项目公开 L2", Classification: "L2", Discoverability: "public"})
	rHidL1 := h.SeedFile(SeedFileSpec{ProjectID: rest.ProjectID, Path: "r-hid-l1.md", Summary: "受限项目隐藏 L1", Classification: "L1", Discoverability: "hidden"})
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: bob.UserID, Action: "view", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: rest.ProjectID, FileID: &rPubL2.FileID}}})

	// ---- 隐藏项目：bob 有项目级 view 授权也不能看到（hidden 阻断非 owner/admin）----
	hid := h.SeedProject(SeedProjectSpec{
		ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "隐藏项目",
		Summary: "隐藏项目摘要", Discoverability: "hidden",
	})
	h.SeedFile(SeedFileSpec{ProjectID: hid.ProjectID, Path: "h-file.md", Summary: "隐藏文件", Classification: "L1", Discoverability: "public"})
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: bob.UserID, Action: "view", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: hid.ProjectID}}})

	// ---- 全隐藏文件项目：public 项目但所有文件 hidden ----
	allHid := h.SeedProject(SeedProjectSpec{
		ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "全隐藏文件", Summary: "全隐藏文件摘要", Discoverability: "public",
	})
	fAllHid := h.SeedFile(SeedFileSpec{ProjectID: allHid.ProjectID, Path: "only-hidden.md", Summary: "唯一隐藏文件", Classification: "L2", Discoverability: "hidden"})

	// ---- 已清空项目：public 项目但唯一文件已移除 ----
	cleared := h.SeedProject(SeedProjectSpec{
		ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "已清空项目", Summary: "已清空摘要", Discoverability: "public",
	})
	h.SeedFile(SeedFileSpec{ProjectID: cleared.ProjectID, Path: "gone.md", Summary: "已移除文件", Classification: "L1", Discoverability: "public", Present: &absent})

	// 连接器在线（last_seen=now）。
	h.TouchConnector(conn.ConnectorID, h.Now())

	// ================= bob：公共项目 =================
	h.Advance(time.Second)
	res, detail := catalogDetail(t, bobC, pub.ProjectID)
	res.ExpectStatus(t, 200)
	if detail.ProjectID != pub.ProjectID || detail.ProjectName != "公开项目" || detail.ProjectSummary != "公开项目摘要" {
		t.Errorf("project fields mismatch: %+v", detail)
	}
	if detail.ConnectorID != conn.ConnectorID || !detail.ConnectorOnline {
		t.Errorf("connector fields mismatch: %+v", detail)
	}
	if detail.Owner.UserID != alice.UserID || detail.Owner.DisplayName != "Alice" {
		t.Errorf("owner mismatch: %+v", detail.Owner)
	}
	if detail.ProjectMaxClassification != "L2" || detail.Discoverability != "public" {
		t.Errorf("classification/discoverability mismatch: %+v", detail)
	}
	if fmt.Sprint(detail.Tags) != "[a b]" {
		t.Errorf("tags=%v want [a b]", detail.Tags)
	}
	wantPaths := []string{"a-pub-l1.md", "b-pub-l2.md", "c-res-l1.md"}
	if fmt.Sprint(catalogFilePaths(detail.Files)) != fmt.Sprint(wantPaths) {
		t.Errorf("bob visible files=%v want %v (hidden/absent excluded, path sorted)", catalogFilePaths(detail.Files), wantPaths)
	}
	statuses := catalogFileStatuses(detail.Files)
	if statuses["a-pub-l1.md"] != "direct" || statuses["b-pub-l2.md"] != "granted" || statuses["c-res-l1.md"] != "direct" {
		t.Errorf("access_status mismatch: %v", statuses)
	}
	if f := catalogFileByPathDetail(detail.Files, "a-pub-l1.md"); f == nil || f.ContentHash != fPubL1.ContentHash || f.Classification != "L1" || f.Discoverability != "public" {
		t.Errorf("file detail mismatch: %+v", f)
	}
	if f := catalogFileByPathDetail(detail.Files, "b-pub-l2.md"); f == nil || f.Summary != "公开 L2" {
		t.Errorf("file detail mismatch: %+v", f)
	}

	// 响应字段严格符合 schema（无额外字段）。
	catalogAssertKeys(t, res.Body,
		"project_id", "connector_id", "connector_owner", "project_name", "project_summary", "tags", "project_max_classification",
		"owner", "discoverability", "updated_at", "connector_online", "files")
	var rawDetail struct {
		Owner json.RawMessage   `json:"owner"`
		Files []json.RawMessage `json:"files"`
	}
	if err := json.Unmarshal(res.Body, &rawDetail); err != nil {
		t.Fatalf("decode raw detail: %v", err)
	}
	catalogAssertKeys(t, rawDetail.Owner, "user_id", "display_name")
	for i, f := range rawDetail.Files {
		catalogAssertKeys(t, f, "file_id", "path", "summary", "content_hash", "classification", "discoverability", "access_status", "updated_at")
		_ = i
	}

	// 审计：project.view allow 1 条 + 每个可见文件 file.view allow 3 条；不含 hidden/absent。
	pv := h.catalogAudits("project.view")
	if len(pv) != 1 || pv[0].Decision != "allow" || pv[0].ActorID != bob.UserID.String() || pv[0].ResourceID != pub.ProjectID.String() || pv[0].ProjectID != pub.ProjectID.String() || pv[0].ConnectorID != conn.ConnectorID.String() {
		t.Errorf("project.view allow audit unexpected: %+v", pv)
	}
	fv := h.catalogAudits("file.view")
	if len(fv) != 3 {
		t.Fatalf("file.view allow audits=%d want 3", len(fv))
	}
	seenPaths := map[string]bool{}
	for _, a := range fv {
		seenPaths[a.ResourceID] = true
		if a.Decision != "allow" || a.ProjectID != pub.ProjectID.String() || a.ActorID != bob.UserID.String() {
			t.Errorf("file.view audit unexpected: %+v", a)
		}
	}
	for _, f := range []model.File{fPubL1, fPubL2, fResL1} {
		if !seenPaths[f.FileID.String()] {
			t.Errorf("missing file.view allow for %s", f.Path)
		}
	}
	if seenPaths[fHidL1.FileID.String()] || seenPaths[fHidL2.FileID.String()] || seenPaths[fAbsent.FileID.String()] {
		t.Errorf("file.view audit leaked hidden/absent file")
	}

	// ================= dave：hidden 文件的授权不泄露 hidden 文件 =================
	h.Advance(time.Second)
	res, detail = catalogDetail(t, daveC, pub.ProjectID)
	res.ExpectStatus(t, 200)
	if fmt.Sprint(catalogFilePaths(detail.Files)) != "[a-pub-l1.md b-pub-l2.md]" {
		t.Errorf("dave visible files=%v want [a-pub-l1.md b-pub-l2.md]", catalogFilePaths(detail.Files))
	}
	statuses = catalogFileStatuses(detail.Files)
	if statuses["a-pub-l1.md"] != "direct" || statuses["b-pub-l2.md"] != "requestable" {
		t.Errorf("dave access_status mismatch: %v", statuses)
	}

	// ================= carol：pending 状态 =================
	h.Advance(time.Second)
	res, detail = catalogDetail(t, carolC, pub.ProjectID)
	res.ExpectStatus(t, 200)
	statuses = catalogFileStatuses(detail.Files)
	if fmt.Sprint(catalogFilePaths(detail.Files)) != "[a-pub-l1.md b-pub-l2.md]" || statuses["b-pub-l2.md"] != "pending" {
		t.Errorf("carol visible/status mismatch: files=%v statuses=%v", catalogFilePaths(detail.Files), statuses)
	}

	// ================= alice（owner）：含 hidden 文件，不含已移除；access_status=owner =================
	h.Advance(time.Second)
	res, detail = catalogDetail(t, aliceC, pub.ProjectID)
	res.ExpectStatus(t, 200)
	wantOwnerPaths := []string{"a-pub-l1.md", "b-pub-l2.md", "c-res-l1.md", "d-hid-l1.md", "e-hid-l2.md"}
	if fmt.Sprint(catalogFilePaths(detail.Files)) != fmt.Sprint(wantOwnerPaths) {
		t.Errorf("owner visible files=%v want %v", catalogFilePaths(detail.Files), wantOwnerPaths)
	}
	for _, f := range detail.Files {
		if f.AccessStatus != "owner" {
			t.Errorf("owner file %s access_status=%q want owner", f.Path, f.AccessStatus)
		}
	}

	// ================= admin（非 owner）：可见 hidden；admin 无 L2 默认原文 =================
	h.Advance(time.Second)
	res, detail = catalogDetail(t, adminC, pub.ProjectID)
	res.ExpectStatus(t, 200)
	if fmt.Sprint(catalogFilePaths(detail.Files)) != fmt.Sprint(wantOwnerPaths) {
		t.Errorf("admin visible files=%v want %v", catalogFilePaths(detail.Files), wantOwnerPaths)
	}
	statuses = catalogFileStatuses(detail.Files)
	// 非 hidden 的可见 L1 可取（direct）；hidden 对非 owner（含 admin）阻断取数，状态一律 requestable。
	if statuses["a-pub-l1.md"] != "direct" || statuses["c-res-l1.md"] != "direct" || statuses["d-hid-l1.md"] != "requestable" {
		t.Errorf("admin L1 access_status mismatch: %v", statuses)
	}
	if statuses["b-pub-l2.md"] != "requestable" || statuses["e-hid-l2.md"] != "requestable" {
		t.Errorf("admin L2 access_status mismatch: %v", statuses)
	}

	// ================= 隐藏项目：bob 404 + deny 审计；owner/admin 可见 =================
	h.Advance(time.Second)
	pvBefore := len(h.catalogAudits("project.view"))
	fvBefore := len(h.catalogAudits("file.view"))
	res, _ = catalogDetail(t, bobC, hid.ProjectID)
	res.ExpectProblem(t, 404, "resource.not_found")
	pv = h.catalogAudits("project.view")[pvBefore:]
	fv = h.catalogAudits("file.view")[fvBefore:]
	if len(pv) != 1 || pv[0].Decision != "deny" || pv[0].Reason != "hidden" || pv[0].ResourceID != hid.ProjectID.String() || pv[0].ConnectorID != conn.ConnectorID.String() {
		t.Errorf("hidden project deny audit unexpected: %+v", pv)
	}
	if len(fv) != 0 {
		t.Errorf("hidden project must not write file.view audits: %+v", fv)
	}
	if _, d := catalogDetail(t, aliceC, hid.ProjectID); len(d.Files) != 1 {
		t.Errorf("owner must see hidden project files")
	}
	if _, d := catalogDetail(t, adminC, hid.ProjectID); len(d.Files) != 1 {
		t.Errorf("admin must see hidden project files")
	}

	// ================= 受限项目：无授权 404；文件级 view 授权可见该文件 =================
	h.Advance(time.Second)
	pvBefore = len(h.catalogAudits("project.view"))
	res, _ = catalogDetail(t, carolC, rest.ProjectID)
	res.ExpectProblem(t, 404, "resource.not_found")
	pv = h.catalogAudits("project.view")[pvBefore:]
	if len(pv) != 1 || pv[0].Decision != "deny" || pv[0].Reason != "not_visible" {
		t.Errorf("restricted no-grant deny audit unexpected: %+v", pv)
	}

	h.Advance(time.Second)
	res, detail = catalogDetail(t, bobC, rest.ProjectID)
	res.ExpectStatus(t, 200)
	if fmt.Sprint(catalogFilePaths(detail.Files)) != "[r-pub-l2.md]" {
		t.Errorf("restricted project file-grant visible files=%v want [r-pub-l2.md]", catalogFilePaths(detail.Files))
	}
	if detail.Files[0].AccessStatus != "requestable" {
		t.Errorf("restricted L2 view-only access_status=%q want requestable", detail.Files[0].AccessStatus)
	}
	_ = rPubL1
	_ = rHidL1

	// ================= 全隐藏文件项目：非 owner/admin 404（无可见文件）；owner/admin 200 =================
	h.Advance(time.Second)
	pvBefore = len(h.catalogAudits("project.view"))
	res, _ = catalogDetail(t, bobC, allHid.ProjectID)
	res.ExpectProblem(t, 404, "resource.not_found")
	pv = h.catalogAudits("project.view")[pvBefore:]
	if len(pv) != 1 || pv[0].Decision != "deny" || pv[0].Reason != "no_visible_files" {
		t.Errorf("no-visible-files deny audit unexpected: %+v", pv)
	}
	h.Advance(time.Second)
	res, detail = catalogDetail(t, aliceC, allHid.ProjectID)
	res.ExpectStatus(t, 200)
	if len(detail.Files) != 1 || detail.Files[0].FileID != fAllHid.FileID || detail.Files[0].AccessStatus != "owner" {
		t.Errorf("owner must see all-hidden project files: %+v", detail.Files)
	}
	h.Advance(time.Second)
	res, detail = catalogDetail(t, adminC, allHid.ProjectID)
	res.ExpectStatus(t, 200)
	if len(detail.Files) != 1 || detail.Files[0].AccessStatus != "requestable" {
		t.Errorf("admin all-hidden project file unexpected: %+v", detail.Files)
	}

	// ================= 已清空项目：非 owner/admin 404；owner 200 空 files 数组 =================
	h.Advance(time.Second)
	res, _ = catalogDetail(t, bobC, cleared.ProjectID)
	res.ExpectProblem(t, 404, "resource.not_found")
	h.Advance(time.Second)
	res, detail = catalogDetail(t, aliceC, cleared.ProjectID)
	res.ExpectStatus(t, 200)
	if detail.Files == nil || len(detail.Files) != 0 {
		t.Errorf("cleared project owner files=%v want empty non-nil array", detail.Files)
	}
	if !strings.Contains(res.Text(), `"files":[]`) {
		t.Errorf("empty files must serialize as [] not null: %s", res.Text())
	}

	// ================= 不存在项目：404，不写 project.view 审计 =================
	h.Advance(time.Second)
	missing := uuid.New()
	pvBefore = len(h.catalogAudits("project.view"))
	res, _ = catalogDetail(t, bobC, missing)
	res.ExpectProblem(t, 404, "resource.not_found")
	if pv := h.catalogAudits("project.view")[pvBefore:]; len(pv) != 0 {
		t.Errorf("nonexistent project must not write project.view audit: %+v", pv)
	}

	// ================= 参数与认证 =================
	anon.PostJSON("/api/v1/projects/detail?project_id="+pub.ProjectID.String(), nil).ExpectProblem(t, 401, "auth.login_required")
	res = bobC.PostJSON("/api/v1/projects/detail", nil)
	res.ExpectProblem(t, 422, "validation.failed")
	if fields := catalogProblemFields(t, res); !catalogHasField(fields, "project_id") {
		t.Errorf("missing project_id error fields=%v", fields)
	}
	res = bobC.PostJSON("/api/v1/projects/detail?project_id=not-a-uuid", nil)
	res.ExpectProblem(t, 422, "validation.failed")

	// ================= 连接器在线/离线（注入时钟，60s 边界）=================
	h.Advance(61 * time.Second)
	_, detail = catalogDetail(t, aliceC, pub.ProjectID)
	if detail.ConnectorOnline {
		t.Errorf("connector must be offline after 61s")
	}
	h.TouchConnector(conn.ConnectorID, h.Now().Add(-60*time.Second))
	_, detail = catalogDetail(t, aliceC, pub.ProjectID)
	if !detail.ConnectorOnline {
		t.Errorf("connector must be online at exactly 60s boundary")
	}
	// 撤销凭据后立即离线。
	h.Pool.Exec(context.Background(), `UPDATE connectors SET credential_hash = NULL WHERE connector_id = $1`, conn.ConnectorID)
	_, detail = catalogDetail(t, aliceC, pub.ProjectID)
	if detail.ConnectorOnline {
		t.Errorf("connector with revoked credential must be offline")
	}
}

// testActor 用于编译期确认 model 包引用（owner/文件模型在测试中直接使用）。
var _ = model.ResourceTypeProject

// catalogPostUpdate 发送项目/文件 patch 请求。
func catalogPostUpdate(c *Client, path string, body any) *Result {
	return c.PostJSON(path, body)
}

// catalogLastAudit 返回指定动作的最后一条审计（测试中通过 h.Advance 保证时间递增）。
func catalogLastAudit(t *testing.T, h *Harness, action string) ingestAuditRow {
	t.Helper()
	rows := h.catalogAudits(action)
	if len(rows) == 0 {
		t.Fatalf("no audit rows for action %q", action)
	}
	return rows[len(rows)-1]
}

func TestProjectUpdatePermissionsAndReembed(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice") // owner
	bob := h.SeedUser("bob", "Bob")       // 普通用户
	dave := h.SeedUser("dave", "Dave")    // 项目级 manage_grants
	eve := h.SeedUser("eve", "Eve")       // 文件级 manage_grants
	h.SeedAdmin("root", "Root")
	conn, _ := h.SeedConnector(alice.UserID)

	proj := h.SeedProject(SeedProjectSpec{
		ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "更新项目",
		Summary: "原始摘要", Tags: []string{"a", "b"}, Discoverability: "public",
	})
	f1 := h.SeedFile(SeedFileSpec{ProjectID: proj.ProjectID, Path: "f1.md", Summary: "F1", Classification: "L1", Discoverability: "public"})
	_ = h.SeedFile(SeedFileSpec{ProjectID: proj.ProjectID, Path: "f2.md", Summary: "F2", Classification: "L2", Discoverability: "public"})
	h.catalogSeedProjectEmbedding(proj.ProjectID, "fake-model", "v1", []float32{9, 9, 9, 9, 9, 9, 9, 9})
	h.catalogSeedProjectMetaEmbedding(proj.ProjectID, "fake-model", "v1", []float32{7, 7, 7, 7, 7, 7, 7, 7})
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: dave.UserID, Action: "manage_grants", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: proj.ProjectID}}})
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: eve.UserID, Action: "manage_grants", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: proj.ProjectID, FileID: &f1.FileID}}})

	aliceC := h.UserClient("alice")
	bobC := h.UserClient("bob")
	daveC := h.UserClient("dave")
	eveC := h.UserClient("eve")
	rootC := h.UserClient("root")
	path := "/api/v1/projects/update?project_id=" + proj.ProjectID.String()

	// ---- 普通用户：可见但无权 → 403 + deny 审计，无变更、不嵌入 ----
	h.Advance(time.Second)
	res := catalogPostUpdate(bobC, path, map[string]any{"project_summary": "bob 修改"})
	res.ExpectProblem(t, 403, "access.denied")
	a := catalogLastAudit(t, h, "project.update")
	if a.Decision != "deny" || a.Reason != "access.denied" || a.ActorID != bob.UserID.String() || a.ResourceID != proj.ProjectID.String() {
		t.Errorf("bob deny audit unexpected: %+v", a)
	}
	if p := h.catalogProjectByKey(conn.ConnectorID, "更新项目"); p.Summary != "原始摘要" {
		t.Errorf("unauthorized update changed summary: %q", p.Summary)
	}
	if h.Embedder.CallCount() != 0 {
		t.Errorf("unauthorized update must not embed; calls=%d", h.Embedder.CallCount())
	}

	// ---- 项目级 manage_grants：可改摘要+标签（标签排序、保留重复）；摘要与标签都变 →
	// 一次 EmbedBatched（摘要在前、元数据在后），分别替换摘要向量与元数据向量 ----
	h.Advance(time.Second)
	t1 := h.Now()
	res = catalogPostUpdate(daveC, path, map[string]any{"project_summary": "管理者新摘要", "tags": []string{"b", "a", "b"}})
	res.ExpectStatus(t, 200)
	var detail catalog.ProjectDetail
	res.Decode(t, &detail)
	if detail.ProjectSummary != "管理者新摘要" || fmt.Sprint(detail.Tags) != "[a b b]" {
		t.Errorf("manager update response mismatch: summary=%q tags=%v", detail.ProjectSummary, detail.Tags)
	}
	if !detail.UpdatedAt.Equal(t1) {
		t.Errorf("updated_at=%v want %v", detail.UpdatedAt, t1)
	}
	if detail.Owner.UserID != alice.UserID || detail.Discoverability != "public" || detail.ProjectMaxClassification != "L2" {
		t.Errorf("update must not change owner/discoverability/max: %+v", detail)
	}
	if len(detail.Files) != 2 {
		t.Errorf("update response files=%d want 2", len(detail.Files))
	}
	statuses := catalogFileStatuses(detail.Files)
	if statuses["f1.md"] != "direct" || statuses["f2.md"] != "requestable" {
		t.Errorf("manager update response access_status mismatch: %v", statuses)
	}
	wantBothTexts := []string{"管理者新摘要", "更新项目\na b b"}
	if h.Embedder.CallCount() != 1 || fmt.Sprint(h.Embedder.LastTexts) != fmt.Sprint(wantBothTexts) {
		t.Errorf("summary+tags update must batch [summary, metadata] once; calls=%d texts=%v", h.Embedder.CallCount(), h.Embedder.LastTexts)
	}
	embSum := h.catalogProjectEmbedding(proj.ProjectID)
	embMeta := h.catalogProjectMetaEmbedding(proj.ProjectID)
	if embSum == nil || embSum.ModelID != "fake-model" || embSum.ModelVersion != "v1" || embSum.Dimension != 8 || !embSum.UpdatedAt.Equal(t1) {
		t.Errorf("project summary embedding metadata mismatch: %+v", embSum)
	}
	if embSum == nil || embSum.Text == "[9,9,9,9,9,9,9,9]" {
		t.Errorf("project summary embedding was not replaced: %+v", embSum)
	}
	if embMeta == nil || embMeta.ModelID != "fake-model" || embMeta.ModelVersion != "v1" || embMeta.Dimension != 8 || !embMeta.UpdatedAt.Equal(t1) {
		t.Errorf("project meta embedding metadata mismatch: %+v", embMeta)
	}
	if embMeta == nil || embMeta.Text == "[7,7,7,7,7,7,7,7]" {
		t.Errorf("project meta embedding was not replaced: %+v", embMeta)
	}
	if embSum != nil && embMeta != nil && embSum.Text == embMeta.Text {
		t.Errorf("summary and metadata embeddings must come from different texts: %s", embSum.Text)
	}
	if n := h.catalogCount(`SELECT count(*) FROM project_embeddings WHERE project_id = $1`, proj.ProjectID); n != 1 {
		t.Errorf("project summary embeddings=%d want 1", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM project_meta_embeddings WHERE project_id = $1`, proj.ProjectID); n != 1 {
		t.Errorf("project meta embeddings=%d want 1", n)
	}
	a = catalogLastAudit(t, h, "project.update")
	if a.Decision != "allow" || a.Reason != "ok" || a.ActorID != dave.UserID.String() || a.ResourceID != proj.ProjectID.String() || a.ConnectorID != conn.ConnectorID.String() {
		t.Errorf("manager allow audit unexpected: %+v", a)
	}

	// ---- 管理者尝试改 discoverability → 403 + deny，不落库 ----
	h.Advance(time.Second)
	res = catalogPostUpdate(daveC, path, map[string]any{"discoverability": "hidden"})
	res.ExpectProblem(t, 403, "access.denied")
	if a := catalogLastAudit(t, h, "project.update"); a.Decision != "deny" || a.Reason != "access.denied" {
		t.Errorf("manager discoverability deny audit unexpected: %+v", a)
	}
	if p := h.catalogProjectByKey(conn.ConnectorID, "更新项目"); p.Discoverability != "public" {
		t.Errorf("manager changed discoverability: %q", p.Discoverability)
	}

	// ---- 管理者同时提交摘要+discoverability：整次 403，摘要也不得改变 ----
	h.Advance(time.Second)
	res = catalogPostUpdate(daveC, path, map[string]any{"project_summary": "不应生效", "discoverability": "restricted"})
	res.ExpectProblem(t, 403, "access.denied")
	p := h.catalogProjectByKey(conn.ConnectorID, "更新项目")
	if p.Summary != "管理者新摘要" || p.Discoverability != "public" {
		t.Errorf("partial update must not apply: summary=%q disc=%q", p.Summary, p.Discoverability)
	}
	if h.Embedder.CallCount() != 1 {
		t.Errorf("rejected update must not embed; calls=%d", h.Embedder.CallCount())
	}

	// ---- 文件级 manage_grants 不能改项目摘要 → 403 ----
	h.Advance(time.Second)
	res = catalogPostUpdate(eveC, path, map[string]any{"project_summary": "eve 修改"})
	res.ExpectProblem(t, 403, "access.denied")

	// ---- 管理员可改 discoverability + 摘要；hidden 后非 owner/admin 404 ----
	h.Advance(time.Second)
	t2 := h.Now()
	res = catalogPostUpdate(rootC, path, map[string]any{"discoverability": "hidden", "project_summary": "管理员摘要"})
	res.ExpectStatus(t, 200)
	res.Decode(t, &detail)
	if detail.Discoverability != "hidden" || detail.ProjectSummary != "管理员摘要" {
		t.Errorf("admin update mismatch: %+v", detail)
	}
	// 仅摘要变化：只嵌入新摘要文本并只替换摘要向量；元数据向量自 t1 起保持不变。
	if h.Embedder.CallCount() != 2 || fmt.Sprint(h.Embedder.LastTexts) != "[管理员摘要]" {
		t.Errorf("admin summary-only update must embed only new summary; calls=%d texts=%v", h.Embedder.CallCount(), h.Embedder.LastTexts)
	}
	embSum2 := h.catalogProjectEmbedding(proj.ProjectID)
	if embSum2 == nil || !embSum2.UpdatedAt.Equal(t2) || embSum == nil || embSum2.Text == embSum.Text {
		t.Errorf("admin summary-only update must replace summary embedding: %+v", embSum2)
	}
	catalogAssertEmbeddingUnchanged(t, "project meta after summary-only update", embMeta, h.catalogProjectMetaEmbedding(proj.ProjectID))
	if p := h.catalogProjectByKey(conn.ConnectorID, "更新项目"); p.OwnerID != alice.UserID || !p.UpdatedAt.Equal(t2) {
		t.Errorf("admin update changed owner/updated_at: %+v", p)
	}

	h.Advance(time.Second)
	res = catalogPostUpdate(bobC, path, map[string]any{"project_summary": "bob hidden"})
	res.ExpectProblem(t, 404, "resource.not_found")
	if a := catalogLastAudit(t, h, "project.update"); a.Decision != "deny" || a.Reason != "hidden" {
		t.Errorf("hidden project update deny audit unexpected: %+v", a)
	}
	h.Advance(time.Second)
	res = catalogPostUpdate(daveC, path, map[string]any{"project_summary": "dave hidden"})
	res.ExpectProblem(t, 404, "resource.not_found")

	// loop：hidden 项目里 owner 仍可改摘要。
	h.Advance(time.Second)
	t3 := h.Now()
	res = catalogPostUpdate(aliceC, path, map[string]any{"project_summary": "owner 摘要"})
	res.ExpectStatus(t, 200)
	res.Decode(t, &detail)
	if detail.ProjectSummary != "owner 摘要" || !detail.UpdatedAt.Equal(t3) || h.Embedder.CallCount() != 3 {
		t.Errorf("owner hidden update mismatch: summary=%q updated=%v calls=%d", detail.ProjectSummary, detail.UpdatedAt, h.Embedder.CallCount())
	}
	if fmt.Sprint(h.Embedder.LastTexts) != "[owner 摘要]" {
		t.Errorf("owner summary-only update must embed only new summary; texts=%v", h.Embedder.LastTexts)
	}
	embSum3 := h.catalogProjectEmbedding(proj.ProjectID)
	if embSum3 == nil || !embSum3.UpdatedAt.Equal(t3) || embSum2 == nil || embSum3.Text == embSum2.Text {
		t.Errorf("owner summary-only update must replace summary embedding: %+v", embSum3)
	}
	catalogAssertEmbeddingUnchanged(t, "project meta after owner summary-only update", embMeta, h.catalogProjectMetaEmbedding(proj.ProjectID))

	// 管理员仅改 discoverability 回 public：不需要重嵌入。
	h.Advance(time.Second)
	res = catalogPostUpdate(rootC, path, map[string]any{"discoverability": "public"})
	res.ExpectStatus(t, 200)
	if h.Embedder.CallCount() != 3 {
		t.Errorf("discoverability-only update must not embed; calls=%d", h.Embedder.CallCount())
	}

	// ---- owner 修改摘要 + discoverability + 标签 ----
	h.Advance(time.Second)
	t4 := h.Now()
	res = catalogPostUpdate(aliceC, path, map[string]any{
		"project_summary": "owner 新摘要", "discoverability": "restricted", "tags": []string{"z"},
	})
	res.ExpectStatus(t, 200)
	res.Decode(t, &detail)
	if detail.ProjectSummary != "owner 新摘要" || detail.Discoverability != "restricted" || fmt.Sprint(detail.Tags) != "[z]" || !detail.UpdatedAt.Equal(t4) {
		t.Errorf("owner update mismatch: %+v", detail)
	}
	wantOwnerBothTexts := []string{"owner 新摘要", "更新项目\nz"}
	if h.Embedder.CallCount() != 4 || fmt.Sprint(h.Embedder.LastTexts) != fmt.Sprint(wantOwnerBothTexts) {
		t.Errorf("owner summary+tags update must batch [summary, metadata]; calls=%d texts=%v", h.Embedder.CallCount(), h.Embedder.LastTexts)
	}
	embSum4 := h.catalogProjectEmbedding(proj.ProjectID)
	embMeta4 := h.catalogProjectMetaEmbedding(proj.ProjectID)
	if embSum4 == nil || !embSum4.UpdatedAt.Equal(t4) {
		t.Errorf("owner summary+tags update must replace summary embedding: %+v", embSum4)
	}
	if embMeta4 == nil || !embMeta4.UpdatedAt.Equal(t4) {
		t.Errorf("owner summary+tags update must replace meta embedding: %+v", embMeta4)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_versions`); n != 0 {
		t.Errorf("patch must not create file_versions; count=%d", n)
	}

	// ---- 摘要不变、标签变化（tags ["z"] → ["z","z"]）：只重算/替换元数据向量（文本=名称+排序标签），
	// 摘要向量不动 ----
	h.Advance(time.Second)
	t5 := h.Now()
	res = catalogPostUpdate(aliceC, path, map[string]any{"project_summary": "owner 新摘要", "tags": []string{"z", "z"}})
	res.ExpectStatus(t, 200)
	res.Decode(t, &detail)
	if fmt.Sprint(detail.Tags) != "[z z]" || !detail.UpdatedAt.Equal(t5) {
		t.Errorf("tags-only update mismatch: tags=%v updated=%v", detail.Tags, detail.UpdatedAt)
	}
	if h.Embedder.CallCount() != 5 || fmt.Sprint(h.Embedder.LastTexts) != "[更新项目\nz z]" {
		t.Errorf("tags-only update must re-embed only metadata text; calls=%d texts=%v", h.Embedder.CallCount(), h.Embedder.LastTexts)
	}
	catalogAssertEmbeddingUnchanged(t, "project summary after tags-only update", embSum4, h.catalogProjectEmbedding(proj.ProjectID))
	embMeta5 := h.catalogProjectMetaEmbedding(proj.ProjectID)
	if embMeta5 == nil || !embMeta5.UpdatedAt.Equal(t5) || embMeta4 == nil || embMeta5.Text == embMeta4.Text {
		t.Errorf("tags-only update must replace meta embedding: %+v", embMeta5)
	}
	if n := h.catalogCount(`SELECT count(*) FROM project_meta_embeddings WHERE project_id = $1`, proj.ProjectID); n != 1 {
		t.Errorf("project meta embeddings=%d want 1", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM project_embeddings WHERE project_id = $1`, proj.ProjectID); n != 1 {
		t.Errorf("project summary embeddings=%d want 1", n)
	}

	// ---- 无实际变化：200、allow 审计、updated_at 不变、不重嵌入 ----
	h.Advance(time.Second)
	res = catalogPostUpdate(aliceC, path, map[string]any{"project_summary": "owner 新摘要", "tags": []string{"z", "z"}, "discoverability": "restricted"})
	res.ExpectStatus(t, 200)
	res.Decode(t, &detail)
	if !detail.UpdatedAt.Equal(t5) {
		t.Errorf("no-op update changed updated_at: %v want %v", detail.UpdatedAt, t5)
	}
	if h.Embedder.CallCount() != 5 {
		t.Errorf("no-op update must not embed; calls=%d", h.Embedder.CallCount())
	}
	if a := catalogLastAudit(t, h, "project.update"); a.Decision != "allow" {
		t.Errorf("no-op update must write allow audit: %+v", a)
	}

	// ---- 摘要+标签重嵌入失败：503，项目/摘要向量/元数据向量均不变，写 deny 审计 ----
	before := h.catalogProjectByKey(conn.ConnectorID, "更新项目")
	beforeSummaryEmb := h.catalogProjectEmbedding(proj.ProjectID)
	beforeMetaEmb := h.catalogProjectMetaEmbedding(proj.ProjectID)
	if beforeSummaryEmb == nil || beforeMetaEmb == nil {
		t.Fatalf("project embeddings missing before failure: summary=%+v meta=%+v", beforeSummaryEmb, beforeMetaEmb)
	}
	h.Embedder.SetEmbedFunc(func(ctx context.Context, texts []string) (app.EmbedResult, error) {
		return app.EmbedResult{}, fmt.Errorf("%w: down", app.ErrEmbeddingUnavailable)
	})
	h.Advance(time.Second)
	res = catalogPostUpdate(aliceC, path, map[string]any{"project_summary": "失败摘要", "tags": []string{"x"}})
	res.ExpectProblem(t, 503, "service.unavailable")
	after := h.catalogProjectByKey(conn.ConnectorID, "更新项目")
	if after.Summary != before.Summary || fmt.Sprint(after.Tags) != fmt.Sprint(before.Tags) || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Errorf("embedding failure changed project: before=%+v after=%+v", before, after)
	}
	catalogAssertEmbeddingUnchanged(t, "project summary after embedding failure", beforeSummaryEmb, h.catalogProjectEmbedding(proj.ProjectID))
	catalogAssertEmbeddingUnchanged(t, "project meta after embedding failure", beforeMetaEmb, h.catalogProjectMetaEmbedding(proj.ProjectID))
	if a := catalogLastAudit(t, h, "project.update"); a.Decision != "deny" || a.Reason != "service.unavailable" || a.ResourceID != proj.ProjectID.String() {
		t.Errorf("embedding failure audit unexpected: %+v", a)
	}

	// ---- 不存在的项目：404 + deny 审计 ----
	h.Advance(time.Second)
	missing := uuid.New()
	res = catalogPostUpdate(aliceC, "/api/v1/projects/update?project_id="+missing.String(), map[string]any{"project_summary": "x"})
	res.ExpectProblem(t, 404, "resource.not_found")
	last := catalogLastAudit(t, h, "project.update")
	if last.Decision != "deny" || last.Reason != "resource.not_found" || last.ResourceID != missing.String() {
		t.Errorf("missing project update audit unexpected: %+v", last)
	}
}

// TestProjectUpdateReembedVectorsByField 用「文本→固定向量」的可控 embedder 验证 项目/文件
// patch 的按字段重嵌入映射：
//   - tags-only → 只嵌入项目元数据文本，只替换 project_meta_embeddings（摘要向量不动）；
//   - summary-only → 只嵌入新摘要，只替换 project_embeddings（元数据向量不动）；
//   - 两者同时变化 → 一次 EmbedBatched，摘要在前、元数据在后，分别落到对应表；
//   - 文件 summary 变化 → 只替换 file_embeddings（file_meta_embeddings 不动）；
//   - 嵌入失败 503 → 项目与摘要/元数据向量均不变（不落库）。
func TestProjectUpdateReembedVectorsByField(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	conn, _ := h.SeedConnector(alice.UserID)
	aliceC := h.UserClient("alice")

	proj := h.SeedProject(SeedProjectSpec{
		ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "映射项目",
		Summary: "原始摘要", Tags: []string{"旧"}, Discoverability: "public",
	})
	f := h.SeedFile(SeedFileSpec{ProjectID: proj.ProjectID, Path: "docs/a.md", Summary: "原始文件摘要", Classification: "L1", Discoverability: "public"})
	// 旧占位向量：便于断言未触碰的表保持原值。
	h.catalogSeedProjectEmbedding(proj.ProjectID, "fake-model", "v1", []float32{9, 9, 9, 9})
	h.catalogSeedProjectMetaEmbedding(proj.ProjectID, "fake-model", "v1", []float32{9, 9, 9, 9})
	h.catalogSeedFileEmbedding(f.FileID, "fake-model", "v1", []float32{9, 9, 9, 9})
	h.catalogSeedFileMetaEmbedding(f.FileID, "fake-model", "v1", []float32{9, 9, 9, 9})

	vecFor := map[string][]float32{
		"摘要一":           {1, 0, 0, 0},
		"摘要二":           {2, 0, 0, 0},
		"映射项目\n标签X 标签Y": {0, 1, 0, 0},
		"映射项目\n标签Z":     {0, 3, 0, 0},
		"文件摘要一":         {0, 0, 1, 0},
	}
	h.Embedder.SetEmbedFunc(func(ctx context.Context, texts []string) (app.EmbedResult, error) {
		vecs := make([][]float32, len(texts))
		for i, text := range texts {
			v, ok := vecFor[text]
			if !ok {
				return app.EmbedResult{}, fmt.Errorf("unexpected embedding text %q", text)
			}
			vecs[i] = v
		}
		return app.EmbedResult{ModelID: "map-model", ModelVersion: "v1", Dimension: 4, Vectors: vecs}, nil
	})
	assertRow := func(label string, row *catalogEmbeddingRow, wantText, wantModel string) {
		t.Helper()
		if row == nil {
			t.Errorf("%s embedding missing", label)
			return
		}
		if row.Text != wantText {
			t.Errorf("%s embedding=%s want %s", label, row.Text, wantText)
		}
		if row.ModelID != wantModel || row.ModelVersion != "v1" || row.Dimension != 4 {
			t.Errorf("%s embedding metadata=%s/%s/%d want %s/v1/4", label, row.ModelID, row.ModelVersion, row.Dimension, wantModel)
		}
	}
	projPath := "/api/v1/projects/update?project_id=" + proj.ProjectID.String()
	filePath := "/api/v1/files/update?file_id=" + f.FileID.String()

	// 1) tags-only：标签排序后元数据文本 = 名称+标签；只替换项目元数据向量。
	res := catalogPostUpdate(aliceC, projPath, map[string]any{"tags": []string{"标签Y", "标签X"}})
	res.ExpectStatus(t, 200)
	if h.Embedder.CallCount() != 1 || fmt.Sprint(h.Embedder.LastTexts) != "[映射项目\n标签X 标签Y]" {
		t.Errorf("tags-only update must embed only metadata text; calls=%d texts=%v", h.Embedder.CallCount(), h.Embedder.LastTexts)
	}
	assertRow("project summary after tags-only", h.catalogProjectEmbedding(proj.ProjectID), "[9,9,9,9]", "fake-model")
	assertRow("project meta after tags-only", h.catalogProjectMetaEmbedding(proj.ProjectID), "[0,1,0,0]", "map-model")

	// 2) summary-only：只嵌入新摘要；只替换项目摘要向量，元数据向量不动。
	h.Advance(time.Second)
	res = catalogPostUpdate(aliceC, projPath, map[string]any{"project_summary": "摘要一"})
	res.ExpectStatus(t, 200)
	if h.Embedder.CallCount() != 2 || fmt.Sprint(h.Embedder.LastTexts) != "[摘要一]" {
		t.Errorf("summary-only update must embed only new summary; calls=%d texts=%v", h.Embedder.CallCount(), h.Embedder.LastTexts)
	}
	assertRow("project summary after summary-only", h.catalogProjectEmbedding(proj.ProjectID), "[1,0,0,0]", "map-model")
	assertRow("project meta after summary-only", h.catalogProjectMetaEmbedding(proj.ProjectID), "[0,1,0,0]", "map-model")

	// 3) 摘要+标签同时变化：一次 batch，摘要在前、元数据在后，分别落到对应表。
	h.Advance(time.Second)
	res = catalogPostUpdate(aliceC, projPath, map[string]any{"project_summary": "摘要二", "tags": []string{"标签Z"}})
	res.ExpectStatus(t, 200)
	wantBoth := []string{"摘要二", "映射项目\n标签Z"}
	if h.Embedder.CallCount() != 3 || fmt.Sprint(h.Embedder.LastTexts) != fmt.Sprint(wantBoth) {
		t.Errorf("summary+tags update must batch [summary, metadata]; calls=%d texts=%v", h.Embedder.CallCount(), h.Embedder.LastTexts)
	}
	assertRow("project summary after both", h.catalogProjectEmbedding(proj.ProjectID), "[2,0,0,0]", "map-model")
	assertRow("project meta after both", h.catalogProjectMetaEmbedding(proj.ProjectID), "[0,3,0,0]", "map-model")

	// 4) 文件 summary 变化：只替换文件摘要向量；文件元数据向量（path）不动。
	h.Advance(time.Second)
	res = catalogPostUpdate(aliceC, filePath, map[string]any{"summary": "文件摘要一"})
	res.ExpectStatus(t, 200)
	if h.Embedder.CallCount() != 4 || fmt.Sprint(h.Embedder.LastTexts) != "[文件摘要一]" {
		t.Errorf("file summary update must embed only new summary; calls=%d texts=%v", h.Embedder.CallCount(), h.Embedder.LastTexts)
	}
	assertRow("file summary after summary update", h.catalogFileEmbedding(f.FileID), "[0,0,1,0]", "map-model")
	assertRow("file meta after summary update", h.catalogFileMetaEmbedding(f.FileID), "[9,9,9,9]", "fake-model")

	// 5) 摘要+标签重嵌入失败：503，摘要/元数据向量与项目字段均不变；旧占位向量仍保留。
	beforeSum := h.catalogProjectEmbedding(proj.ProjectID)
	beforeMeta := h.catalogProjectMetaEmbedding(proj.ProjectID)
	h.Embedder.SetEmbedFunc(func(ctx context.Context, texts []string) (app.EmbedResult, error) {
		return app.EmbedResult{}, fmt.Errorf("%w: down", app.ErrEmbeddingUnavailable)
	})
	h.Advance(time.Second)
	res = catalogPostUpdate(aliceC, projPath, map[string]any{"project_summary": "摘要三", "tags": []string{"标签X"}})
	res.ExpectProblem(t, 503, "service.unavailable")
	catalogAssertEmbeddingUnchanged(t, "project summary after failure", beforeSum, h.catalogProjectEmbedding(proj.ProjectID))
	catalogAssertEmbeddingUnchanged(t, "project meta after failure", beforeMeta, h.catalogProjectMetaEmbedding(proj.ProjectID))
	if p := h.catalogProjectByKey(conn.ConnectorID, "映射项目"); p.Summary != "摘要二" || fmt.Sprint(p.Tags) != "[标签Z]" {
		t.Errorf("embedding failure changed project: %+v", p)
	}
	if n := h.catalogCount(`SELECT count(*) FROM project_embeddings WHERE project_id = $1`, proj.ProjectID); n != 1 {
		t.Errorf("project summary embeddings=%d want 1", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM project_meta_embeddings WHERE project_id = $1`, proj.ProjectID); n != 1 {
		t.Errorf("project meta embeddings=%d want 1", n)
	}
}

// TestUpdateReplacesOldModelRows 验证 catalog patch 重嵌入的“当前模型一行”语义：
// 对应表先删除该项目/文件的旧模型行再插入当前模型一行；未被触碰的表保持原行。
func TestUpdateReplacesOldModelRows(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	conn, _ := h.SeedConnector(alice.UserID)
	aliceC := h.UserClient("alice")

	proj := h.SeedProject(SeedProjectSpec{
		ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "旧模型项目",
		Summary: "旧摘要", Tags: []string{"旧标签"}, Discoverability: "public",
	})
	f := h.SeedFile(SeedFileSpec{ProjectID: proj.ProjectID, Path: "a.md", Summary: "旧文件摘要", Classification: "L1", Discoverability: "public"})
	// 四个表先各放一条旧模型（old-model/v0）向量；默认 fake embedder 为 fake-model/v1/8 维。
	h.catalogSeedProjectEmbedding(proj.ProjectID, "old-model", "v0", []float32{5, 5, 5, 5})
	h.catalogSeedProjectMetaEmbedding(proj.ProjectID, "old-model", "v0", []float32{5, 5, 5, 5})
	h.catalogSeedFileEmbedding(f.FileID, "old-model", "v0", []float32{5, 5, 5, 5})
	h.catalogSeedFileMetaEmbedding(f.FileID, "old-model", "v0", []float32{5, 5, 5, 5})
	projPath := "/api/v1/projects/update?project_id=" + proj.ProjectID.String()
	filePath := "/api/v1/files/update?file_id=" + f.FileID.String()

	// 1) tags-only：只替换 project_meta_embeddings（旧模型行删除）；project_embeddings 旧行不动。
	res := catalogPostUpdate(aliceC, projPath, map[string]any{"tags": []string{"新标签"}})
	res.ExpectStatus(t, 200)
	if n := h.catalogCount(`SELECT count(*) FROM project_meta_embeddings WHERE project_id = $1`, proj.ProjectID); n != 1 {
		t.Errorf("project_meta_embeddings=%d want 1", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM project_meta_embeddings WHERE project_id = $1 AND model_id = 'fake-model' AND model_version = 'v1'`, proj.ProjectID); n != 1 {
		t.Errorf("project_meta_embeddings current model=%d want 1", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM project_embeddings WHERE project_id = $1`, proj.ProjectID); n != 1 {
		t.Errorf("project_embeddings=%d want 1 (old model untouched)", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM project_embeddings WHERE project_id = $1 AND model_id = 'old-model'`, proj.ProjectID); n != 1 {
		t.Errorf("project_embeddings old model=%d want 1 (untouched by tags-only)", n)
	}

	// 2) summary-only：只替换 project_embeddings（旧模型行删除）；project_meta_embeddings 保持当前模型一行。
	h.Advance(time.Second)
	res = catalogPostUpdate(aliceC, projPath, map[string]any{"project_summary": "新摘要"})
	res.ExpectStatus(t, 200)
	if n := h.catalogCount(`SELECT count(*) FROM project_embeddings WHERE project_id = $1`, proj.ProjectID); n != 1 {
		t.Errorf("project_embeddings=%d want 1", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM project_embeddings WHERE project_id = $1 AND model_id = 'fake-model' AND model_version = 'v1'`, proj.ProjectID); n != 1 {
		t.Errorf("project_embeddings current model=%d want 1", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM project_meta_embeddings WHERE project_id = $1 AND model_id = 'fake-model'`, proj.ProjectID); n != 1 {
		t.Errorf("project_meta_embeddings current model=%d want 1 (untouched by summary-only)", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM project_meta_embeddings WHERE project_id = $1`, proj.ProjectID); n != 1 {
		t.Errorf("project_meta_embeddings=%d want 1", n)
	}

	// 3) 文件 summary：只替换 file_embeddings（旧模型行删除）；file_meta_embeddings 旧行保留不动。
	h.Advance(time.Second)
	res = catalogPostUpdate(aliceC, filePath, map[string]any{"summary": "新文件摘要"})
	res.ExpectStatus(t, 200)
	if n := h.catalogCount(`SELECT count(*) FROM file_embeddings WHERE file_id = $1`, f.FileID); n != 1 {
		t.Errorf("file_embeddings=%d want 1", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_embeddings WHERE file_id = $1 AND model_id = 'fake-model' AND model_version = 'v1'`, f.FileID); n != 1 {
		t.Errorf("file_embeddings current model=%d want 1", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_meta_embeddings WHERE file_id = $1`, f.FileID); n != 1 {
		t.Errorf("file_meta_embeddings=%d want 1 (old model retained)", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_meta_embeddings WHERE file_id = $1 AND model_id = 'old-model'`, f.FileID); n != 1 {
		t.Errorf("file_meta_embeddings old model=%d want 1 (untouched by file summary update)", n)
	}
}

func TestProjectUpdateValidation(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	conn, _ := h.SeedConnector(alice.UserID)
	proj := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "校验更新项目", Summary: "原始", Tags: []string{"t"}})
	_ = h.SeedFile(SeedFileSpec{ProjectID: proj.ProjectID, Path: "f.md", Summary: "F", Classification: "L2"})
	aliceC := h.UserClient("alice")
	anon := h.NewClient()
	path := "/api/v1/projects/update?project_id=" + proj.ProjectID.String()

	long := strings.Repeat("长", 4097)
	manyTags := make([]string, 129)
	for i := range manyTags {
		manyTags[i] = fmt.Sprintf("t%d", i)
	}
	cases := []struct {
		name      string
		raw       string // 非空时发送原始 body
		body      any
		wantField string
	}{
		{name: "empty object", body: map[string]any{}, wantField: "body"},
		{name: "null body", raw: `null`, wantField: "body"},
		{name: "malformed json", raw: `{`, wantField: "body"},
		{name: "unknown field", body: map[string]any{"bogus": 1}, wantField: "bogus"},
		{name: "null summary", body: map[string]any{"project_summary": nil}, wantField: "project_summary"},
		{name: "wrong type summary", body: map[string]any{"project_summary": 123}, wantField: "project_summary"},
		{name: "wrong type tags", body: map[string]any{"tags": "x"}, wantField: "tags"},
		{name: "null tags", body: map[string]any{"tags": nil}, wantField: "tags"},
		{name: "empty summary", body: map[string]any{"project_summary": ""}, wantField: "project_summary"},
		{name: "NUL summary", body: map[string]any{"project_summary": "a\x00b"}, wantField: "project_summary"},
		{name: "too long summary", body: map[string]any{"project_summary": long}, wantField: "project_summary"},
		{name: "too many tags", body: map[string]any{"tags": manyTags}, wantField: "tags"},
		{name: "empty tag", body: map[string]any{"tags": []string{""}}, wantField: "tags[0]"},
		{name: "too long tag", body: map[string]any{"tags": []string{strings.Repeat("x", 65)}}, wantField: "tags[0]"},
		{name: "invalid discoverability", body: map[string]any{"discoverability": "secret"}, wantField: "discoverability"},
		{name: "null discoverability", body: map[string]any{"discoverability": nil}, wantField: "discoverability"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			var res *Result
			if tc.raw != "" {
				res = aliceC.Do("POST", path, strings.NewReader(tc.raw), map[string]string{"Content-Type": "application/json"})
			} else {
				res = aliceC.PostJSON(path, tc.body)
			}
			res.ExpectProblem(t, 422, "validation.failed")
			if fields := catalogProblemFields(t, res); !catalogHasField(fields, tc.wantField) {
				t.Errorf("errors fields=%v missing %q", fields, tc.wantField)
			}
		})
	}
	// 全部失败不得改动项目或写嵌入。
	p := h.catalogProjectByKey(conn.ConnectorID, "校验更新项目")
	if p.Summary != "原始" || fmt.Sprint(p.Tags) != "[t]" || p.Discoverability != "public" {
		t.Errorf("validation failure changed project: %+v", p)
	}
	if h.Embedder.CallCount() != 0 {
		t.Errorf("validation failure must not embed; calls=%d", h.Embedder.CallCount())
	}

	// 认证与参数。
	anon.PostJSON(path, map[string]any{"project_summary": "x"}).ExpectProblem(t, 401, "auth.login_required")
	aliceC.PostJSON("/api/v1/projects/update", map[string]any{"project_summary": "x"}).ExpectProblem(t, 422, "validation.failed")
	aliceC.PostJSON("/api/v1/projects/update?project_id=nope", map[string]any{"project_summary": "x"}).ExpectProblem(t, 422, "validation.failed")
}

func TestFileUpdatePermissionsAndReembed(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice") // owner
	bob := h.SeedUser("bob", "Bob")       // 普通用户
	dave := h.SeedUser("dave", "Dave")    // 项目级 manage_grants
	eve := h.SeedUser("eve", "Eve")       // 文件级 manage_grants（仅 f1）
	h.SeedAdmin("root", "Root")
	conn, _ := h.SeedConnector(alice.UserID)

	proj := h.SeedProject(SeedProjectSpec{
		ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "文件更新项目",
		Summary: "项目摘要", Discoverability: "public",
	})
	f1 := h.SeedFile(SeedFileSpec{ProjectID: proj.ProjectID, Path: "f1.md", Summary: "F1 原始", Classification: "L1", Discoverability: "public"})
	f2 := h.SeedFile(SeedFileSpec{ProjectID: proj.ProjectID, Path: "f2.md", Summary: "F2 原始", Classification: "L2", Discoverability: "public"})
	fHid := h.SeedFile(SeedFileSpec{ProjectID: proj.ProjectID, Path: "fhid.md", Summary: "隐藏文件", Classification: "L1", Discoverability: "hidden"})
	absent := false
	fAbsent := h.SeedFile(SeedFileSpec{ProjectID: proj.ProjectID, Path: "fabsent.md", Summary: "已移除", Classification: "L1", Discoverability: "public", Present: &absent})
	h.catalogSeedFileEmbedding(f1.FileID, "fake-model", "v1", []float32{9, 9, 9, 9, 9, 9, 9, 9})
	h.catalogSeedFileEmbedding(f2.FileID, "fake-model", "v1", []float32{8, 8, 8, 8, 8, 8, 8, 8})
	h.catalogSeedFileMetaEmbedding(f1.FileID, "fake-model", "v1", []float32{7, 7, 7, 7, 7, 7, 7, 7})
	h.catalogSeedFileMetaEmbedding(f2.FileID, "fake-model", "v1", []float32{6, 6, 6, 6, 6, 6, 6, 6})
	fileMetaF1 := h.catalogFileMetaEmbedding(f1.FileID)
	fileMetaF2 := h.catalogFileMetaEmbedding(f2.FileID)
	fileSumF2 := h.catalogFileEmbedding(f2.FileID)
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: dave.UserID, Action: "manage_grants", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: proj.ProjectID}}})
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: eve.UserID, Action: "manage_grants", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: proj.ProjectID, FileID: &f1.FileID}}})

	aliceC := h.UserClient("alice")
	bobC := h.UserClient("bob")
	daveC := h.UserClient("dave")
	eveC := h.UserClient("eve")
	anon := h.NewClient()
	path := func(id uuid.UUID) string { return "/api/v1/files/update?file_id=" + id.String() }

	// ---- 普通用户：可见但无权 → 403 + deny 审计 ----
	h.Advance(time.Second)
	res := catalogPostUpdate(bobC, path(f1.FileID), map[string]any{"summary": "bob 修改"})
	res.ExpectProblem(t, 403, "access.denied")
	a := catalogLastAudit(t, h, "file.update")
	if a.Decision != "deny" || a.Reason != "access.denied" || a.ActorID != bob.UserID.String() ||
		a.ResourceID != f1.FileID.String() || a.ProjectID != proj.ProjectID.String() || a.ConnectorID != conn.ConnectorID.String() {
		t.Errorf("bob file deny audit unexpected: %+v", a)
	}
	if f := h.catalogFileByPath(proj.ProjectID, "f1.md"); f.Summary != "F1 原始" {
		t.Errorf("unauthorized file update changed summary: %q", f.Summary)
	}
	if h.Embedder.CallCount() != 0 {
		t.Errorf("unauthorized file update must not embed; calls=%d", h.Embedder.CallCount())
	}

	// ---- owner：改摘要，重嵌入，updated_at 更新，响应 FileDetail 字段严格 ----
	h.Advance(time.Second)
	t1 := h.Now()
	res = catalogPostUpdate(aliceC, path(f1.FileID), map[string]any{"summary": "F1 新摘要"})
	res.ExpectStatus(t, 200)
	var detail catalog.FileDetail
	res.Decode(t, &detail)
	catalogAssertKeys(t, res.Body, "file_id", "path", "summary", "content_hash", "classification", "discoverability", "access_status", "updated_at")
	if detail.FileID != f1.FileID || detail.Path != "f1.md" || detail.Summary != "F1 新摘要" || detail.AccessStatus != "owner" || !detail.UpdatedAt.Equal(t1) {
		t.Errorf("owner file update response mismatch: %+v", detail)
	}
	if detail.ContentHash != f1.ContentHash || detail.Classification != "L1" || detail.Discoverability != "public" {
		t.Errorf("file update must not change content_hash/classification/discoverability: %+v", detail)
	}
	if h.Embedder.CallCount() != 1 || fmt.Sprint(h.Embedder.LastTexts) != "[F1 新摘要]" {
		t.Errorf("owner file summary update must re-embed once: calls=%d texts=%v", h.Embedder.CallCount(), h.Embedder.LastTexts)
	}
	// 只替换文件摘要向量；文件路径不变，元数据向量保持原值（[7,...] 与原始 updated_at）。
	embF1 := h.catalogFileEmbedding(f1.FileID)
	if embF1 == nil || embF1.ModelID != "fake-model" || embF1.ModelVersion != "v1" || embF1.Dimension != 8 || !embF1.UpdatedAt.Equal(t1) || embF1.Text == "[9,9,9,9,9,9,9,9]" {
		t.Errorf("file summary embedding not replaced correctly: %+v", embF1)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_embeddings WHERE file_id = $1`, f1.FileID); n != 1 {
		t.Errorf("file summary embeddings=%d want 1", n)
	}
	catalogAssertEmbeddingUnchanged(t, "file f1 meta after summary update", fileMetaF1, h.catalogFileMetaEmbedding(f1.FileID))
	if n := h.catalogCount(`SELECT count(*) FROM file_meta_embeddings WHERE file_id = $1`, f1.FileID); n != 1 {
		t.Errorf("file meta embeddings=%d want 1", n)
	}
	a = catalogLastAudit(t, h, "file.update")
	if a.Decision != "allow" || a.Reason != "ok" || a.ActorID != alice.UserID.String() || a.ResourceID != f1.FileID.String() || a.ProjectID != proj.ProjectID.String() || a.ConnectorID != conn.ConnectorID.String() {
		t.Errorf("owner file allow audit unexpected: %+v", a)
	}

	// ---- 项目级 manage_grants：可改文件摘要 ----
	h.Advance(time.Second)
	t2 := h.Now()
	res = catalogPostUpdate(daveC, path(f1.FileID), map[string]any{"summary": "dave 修改"})
	res.ExpectStatus(t, 200)
	res.Decode(t, &detail)
	if detail.Summary != "dave 修改" || detail.AccessStatus != "direct" || !detail.UpdatedAt.Equal(t2) {
		t.Errorf("project manager file update mismatch: %+v", detail)
	}
	if h.Embedder.CallCount() != 2 || fmt.Sprint(h.Embedder.LastTexts) != "[dave 修改]" {
		t.Errorf("project manager file summary update must embed only new summary; calls=%d texts=%v", h.Embedder.CallCount(), h.Embedder.LastTexts)
	}
	catalogAssertEmbeddingUnchanged(t, "file f1 meta after dave summary update", fileMetaF1, h.catalogFileMetaEmbedding(f1.FileID))

	// ---- 项目级 manage_grants 改 discoverability → 403 + deny ----
	h.Advance(time.Second)
	res = catalogPostUpdate(daveC, path(f1.FileID), map[string]any{"discoverability": "hidden"})
	res.ExpectProblem(t, 403, "access.denied")
	if a := catalogLastAudit(t, h, "file.update"); a.Decision != "deny" || a.Reason != "access.denied" {
		t.Errorf("manager file discoverability deny audit unexpected: %+v", a)
	}
	if f := h.catalogFileByPath(proj.ProjectID, "f1.md"); f.Discoverability != "public" || f.Summary != "dave 修改" {
		t.Errorf("rejected discoverability update changed file: %+v", f)
	}

	// ---- 文件级 manage_grants：只能管理该文件授权，不能修改文件摘要----
	h.Advance(time.Second)
	res = catalogPostUpdate(eveC, path(f1.FileID), map[string]any{"summary": "eve 修改"})
	res.ExpectProblem(t, 403, "access.denied")
	if a := catalogLastAudit(t, h, "file.update"); a.Decision != "deny" || a.Reason != "access.denied" || a.ActorID != eve.UserID.String() {
		t.Errorf("file manager update deny audit unexpected: %+v", a)
	}
	if f := h.catalogFileByPath(proj.ProjectID, "f1.md"); f.Summary != "dave 修改" {
		t.Errorf("file manager must not change summary: %q", f.Summary)
	}
	if h.Embedder.CallCount() != 2 {
		t.Errorf("file manager update must not embed; calls=%d", h.Embedder.CallCount())
	}
	h.Advance(time.Second)
	res = catalogPostUpdate(eveC, path(f2.FileID), map[string]any{"summary": "eve 改 F2"})
	res.ExpectProblem(t, 403, "access.denied")
	h.Advance(time.Second)
	res = catalogPostUpdate(eveC, path(f1.FileID), map[string]any{"discoverability": "hidden"})
	res.ExpectProblem(t, 403, "access.denied")

	// ---- owner 改 discoverability：不重嵌入；hidden 后非 owner/admin 404 ----
	h.Advance(time.Second)
	t4 := h.Now()
	res = catalogPostUpdate(aliceC, path(f2.FileID), map[string]any{"discoverability": "hidden"})
	res.ExpectStatus(t, 200)
	res.Decode(t, &detail)
	if detail.Discoverability != "hidden" || detail.AccessStatus != "owner" || !detail.UpdatedAt.Equal(t4) {
		t.Errorf("owner discoverability update mismatch: %+v", detail)
	}
	if h.Embedder.CallCount() != 2 {
		t.Errorf("discoverability-only update must not embed; calls=%d", h.Embedder.CallCount())
	}
	// 仅改 discoverability 时摘要与元数据向量均不动。
	catalogAssertEmbeddingUnchanged(t, "file f2 summary after discoverability-only update", fileSumF2, h.catalogFileEmbedding(f2.FileID))
	catalogAssertEmbeddingUnchanged(t, "file f2 meta after discoverability-only update", fileMetaF2, h.catalogFileMetaEmbedding(f2.FileID))

	h.Advance(time.Second)
	res = catalogPostUpdate(bobC, path(f2.FileID), map[string]any{"summary": "bob hidden"})
	res.ExpectProblem(t, 404, "resource.not_found")
	a = catalogLastAudit(t, h, "file.update")
	if a.Decision != "deny" || a.Reason != "hidden" || a.ResourceID != f2.FileID.String() || a.ProjectID != proj.ProjectID.String() {
		t.Errorf("hidden file update deny audit unexpected: %+v", a)
	}

	// ---- owner 可改 hidden 文件；普通用户 404 ----
	h.Advance(time.Second)
	t5 := h.Now()
	res = catalogPostUpdate(aliceC, path(fHid.FileID), map[string]any{"summary": "隐藏文件新摘要"})
	res.ExpectStatus(t, 200)
	res.Decode(t, &detail)
	if detail.Summary != "隐藏文件新摘要" || detail.AccessStatus != "owner" || !detail.UpdatedAt.Equal(t5) {
		t.Errorf("owner hidden file update mismatch: %+v", detail)
	}
	if h.Embedder.CallCount() != 3 {
		t.Errorf("owner hidden file summary update must embed; calls=%d", h.Embedder.CallCount())
	}
	h.Advance(time.Second)
	res = catalogPostUpdate(bobC, path(fHid.FileID), map[string]any{"summary": "bob hidden"})
	res.ExpectProblem(t, 404, "resource.not_found")

	// ---- 已移除文件：owner 也 404（not_present）----
	h.Advance(time.Second)
	res = catalogPostUpdate(aliceC, path(fAbsent.FileID), map[string]any{"summary": "恢复？"})
	res.ExpectProblem(t, 404, "resource.not_found")
	if a := catalogLastAudit(t, h, "file.update"); a.Decision != "deny" || a.Reason != "not_present" || a.ResourceID != fAbsent.FileID.String() {
		t.Errorf("absent file update deny audit unexpected: %+v", a)
	}

	// ---- 不存在的文件：404 + deny ----
	h.Advance(time.Second)
	missing := uuid.New()
	res = catalogPostUpdate(aliceC, path(missing), map[string]any{"summary": "x"})
	res.ExpectProblem(t, 404, "resource.not_found")
	if a := catalogLastAudit(t, h, "file.update"); a.Decision != "deny" || a.Reason != "resource.not_found" || a.ResourceID != missing.String() {
		t.Errorf("missing file update deny audit unexpected: %+v", a)
	}

	// ---- 无实际变化：200、updated_at 不变、不重嵌入、写 allow ----
	h.Advance(time.Second)
	res = catalogPostUpdate(aliceC, path(f1.FileID), map[string]any{"summary": "dave 修改"})
	res.ExpectStatus(t, 200)
	res.Decode(t, &detail)
	if detail.Summary != "dave 修改" || !detail.UpdatedAt.Equal(t2) {
		t.Errorf("no-op file update mismatch: %+v", detail)
	}
	if h.Embedder.CallCount() != 3 {
		t.Errorf("no-op file update must not embed; calls=%d", h.Embedder.CallCount())
	}
	if a := catalogLastAudit(t, h, "file.update"); a.Decision != "allow" {
		t.Errorf("no-op file update must write allow audit: %+v", a)
	}

	// ---- 嵌入失败：503，文件与摘要/元数据向量均不变，写 deny 审计 ----
	beforeF := h.catalogFileByPath(proj.ProjectID, "f1.md")
	beforeSummaryEmb := h.catalogFileEmbedding(f1.FileID)
	beforeMetaEmb := h.catalogFileMetaEmbedding(f1.FileID)
	if beforeSummaryEmb == nil || beforeMetaEmb == nil {
		t.Fatalf("file embeddings missing before failure: summary=%+v meta=%+v", beforeSummaryEmb, beforeMetaEmb)
	}
	h.Embedder.SetEmbedFunc(func(ctx context.Context, texts []string) (app.EmbedResult, error) {
		return app.EmbedResult{}, fmt.Errorf("%w: down", app.ErrEmbeddingUnavailable)
	})
	h.Advance(time.Second)
	res = catalogPostUpdate(aliceC, path(f1.FileID), map[string]any{"summary": "失败摘要"})
	res.ExpectProblem(t, 503, "service.unavailable")
	afterF := h.catalogFileByPath(proj.ProjectID, "f1.md")
	if afterF.Summary != beforeF.Summary || !afterF.UpdatedAt.Equal(beforeF.UpdatedAt) || afterF.Discoverability != beforeF.Discoverability {
		t.Errorf("embedding failure changed file: before=%+v after=%+v", beforeF, afterF)
	}
	catalogAssertEmbeddingUnchanged(t, "file f1 summary after embedding failure", beforeSummaryEmb, h.catalogFileEmbedding(f1.FileID))
	catalogAssertEmbeddingUnchanged(t, "file f1 meta after embedding failure", beforeMetaEmb, h.catalogFileMetaEmbedding(f1.FileID))
	if a := catalogLastAudit(t, h, "file.update"); a.Decision != "deny" || a.Reason != "service.unavailable" || a.ResourceID != f1.FileID.String() {
		t.Errorf("file embedding failure audit unexpected: %+v", a)
	}

	// ---- 参数与认证 ----
	anon.PostJSON(path(f1.FileID), map[string]any{"summary": "x"}).ExpectProblem(t, 401, "auth.login_required")
	aliceC.PostJSON("/api/v1/files/update", map[string]any{"summary": "x"}).ExpectProblem(t, 422, "validation.failed")
	aliceC.PostJSON("/api/v1/files/update?file_id=nope", map[string]any{"summary": "x"}).ExpectProblem(t, 422, "validation.failed")
}

func TestFileUpdateValidation(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	conn, _ := h.SeedConnector(alice.UserID)
	proj := h.SeedProject(SeedProjectSpec{ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "校验文件项目"})
	f := h.SeedFile(SeedFileSpec{ProjectID: proj.ProjectID, Path: "f.md", Summary: "原始摘要", Classification: "L1", Discoverability: "public"})
	aliceC := h.UserClient("alice")
	path := "/api/v1/files/update?file_id=" + f.FileID.String()
	long := strings.Repeat("长", 4097)

	cases := []struct {
		name      string
		raw       string
		body      any
		wantField string
	}{
		{name: "empty object", body: map[string]any{}, wantField: "body"},
		{name: "null body", raw: `null`, wantField: "body"},
		{name: "malformed json", raw: `{`, wantField: "body"},
		{name: "unknown field", body: map[string]any{"classification": "L2"}, wantField: "classification"},
		{name: "null summary", body: map[string]any{"summary": nil}, wantField: "summary"},
		{name: "wrong type summary", body: map[string]any{"summary": 42}, wantField: "summary"},
		{name: "empty summary", body: map[string]any{"summary": ""}, wantField: "summary"},
		{name: "NUL summary", body: map[string]any{"summary": "a\x00b"}, wantField: "summary"},
		{name: "too long summary", body: map[string]any{"summary": long}, wantField: "summary"},
		{name: "invalid discoverability", body: map[string]any{"discoverability": "secret"}, wantField: "discoverability"},
		{name: "null discoverability", body: map[string]any{"discoverability": nil}, wantField: "discoverability"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			var res *Result
			if tc.raw != "" {
				res = aliceC.Do("POST", path, strings.NewReader(tc.raw), map[string]string{"Content-Type": "application/json"})
			} else {
				res = aliceC.PostJSON(path, tc.body)
			}
			res.ExpectProblem(t, 422, "validation.failed")
			if fields := catalogProblemFields(t, res); !catalogHasField(fields, tc.wantField) {
				t.Errorf("errors fields=%v missing %q", fields, tc.wantField)
			}
		})
	}
	after := h.catalogFileByPath(proj.ProjectID, "f.md")
	if after.Summary != "原始摘要" || after.Discoverability != "public" || after.Classification != "L1" {
		t.Errorf("validation failure changed file: %+v", after)
	}
	if h.Embedder.CallCount() != 0 {
		t.Errorf("validation failure must not embed; calls=%d", h.Embedder.CallCount())
	}
}
