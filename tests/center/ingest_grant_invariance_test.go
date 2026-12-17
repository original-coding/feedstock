package center

import (
	"reflect"
	"testing"
	"time"
)

// TestIngestFailureKeepsExistingGrant 验证中心独立接入负向（空列表、密级变更）不会改动既有 active 授权：
// 授权行（state/expires_at/updated_at 等）与生效状态不变，bob 仍可为该文件签发 ticket。
// 本用例自建用户/项目/授权，不依赖其他用例执行顺序。
func TestIngestFailureKeepsExistingGrant(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	bob := h.SeedUser("bob", "Bob")
	conn, cred := h.SeedConnector(alice.UserID)
	aliceC := h.UserClient("alice")
	bobC := h.UserClient("bob")

	// 先建立一个 L2 项目（一个 L2 文件 + 一个 L1 文件）。
	m := catalogManifest(t, "授权不变项目", "失败接入不改变既有授权", []string{"catalog"}, []map[string]any{
		catalogFile("收入/周报.md", "收入周报", "L2"),
		catalogFile("项目/计划.md", "项目计划", "L1"),
	})
	catalogMustIngest(t, aliceC, cred, m, "created")
	proj := h.catalogProjectByKey(conn.ConnectorID, "授权不变项目")
	if proj == nil {
		t.Fatalf("project not created")
	}
	report := h.catalogFileByPath(proj.ProjectID, "收入/周报.md")
	plan := h.catalogFileByPath(proj.ProjectID, "项目/计划.md")
	if report == nil || plan == nil {
		t.Fatalf("files not created: report=%v plan=%v", report, plan)
	}

	// bob 持有对周报（L2）的有效 fetch_raw 授权。
	expires := h.Now().Add(90 * 24 * time.Hour).UTC()
	grant := h.SeedGrant(SeedGrantSpec{
		SubjectType: "user", SubjectID: bob.UserID, Action: "fetch_raw", State: "active",
		Purpose:   "失败接入不改变既有授权（测试）",
		ExpiresAt: &expires,
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: proj.ProjectID, FileID: &report.FileID}},
	})
	rowBefore := h.grantRow(grant.GrantID)
	if rowBefore.State != "active" || rowBefore.ExpiresAt == nil || !rowBefore.ExpiresAt.Equal(expires) {
		t.Fatalf("seed grant unexpected: %+v", rowBefore)
	}
	if !h.grantHasActiveGrant(bob.UserID, proj.ProjectID, &report.FileID, "fetch_raw") {
		t.Fatalf("seed grant is not effective for bob")
	}
	resourcesBefore := h.catalogCount(`SELECT count(*) FROM grant_resources WHERE grant_id = $1`, grant.GrantID)
	if resourcesBefore != 1 {
		t.Fatalf("seed grant resources=%d want 1", resourcesBefore)
	}

	// 让连接器在线并具备 https 取数地址；失败前 bob 即可签发 ticket（基线）。
	h.grantTouchOnline(conn.ConnectorID)
	baseline := h.grantRequestTicket(bobC, report.FileID)
	baseline.ExpectStatus(t, 200)
	bt := grantDecodeTicket(t, baseline)
	if bt.FileID != report.FileID.String() || bt.FileHash != report.ContentHash {
		t.Fatalf("baseline ticket binding=%s/%s want %s/%s", bt.FileID, bt.FileHash, report.FileID, report.ContentHash)
	}

	// 记录项目/文件/版本/授权行在失败前的状态。
	projBefore := h.catalogProjectByKey(conn.ConnectorID, "授权不变项目")
	if projBefore == nil || projBefore.CurrentSnapshotHash == nil {
		t.Fatalf("project snapshot missing before failures")
	}
	snapshotBefore := *projBefore.CurrentSnapshotHash
	versionsBefore := h.catalogCount(`SELECT count(*) FROM file_versions WHERE file_id IN ($1, $2)`, report.FileID, plan.FileID)
	if versionsBefore != 2 {
		t.Fatalf("versions before=%d want 2", versionsBefore)
	}

	// 负向 1：空文件列表 → ingest.empty_files，整次失败。
	mEmpty := catalogManifest(t, "授权不变项目", "失败接入不改变既有授权", []string{"catalog"}, []map[string]any{})
	catalogPostIngest(aliceC, cred, mEmpty).ExpectProblem(t, 422, "ingest.empty_files")

	// 负向 2：已有 L2 文件改 L1（并新增 L1 文件）→ ingest.classification_change，整次失败。
	mChange := catalogManifest(t, "授权不变项目", "失败接入不改变既有授权", []string{"catalog"}, []map[string]any{
		catalogFile("收入/周报.md", "收入周报", "L1"),
		catalogFile("项目/计划.md", "项目计划", "L1"),
		catalogFile("新增/文件.md", "不应创建", "L1"),
	})
	catalogPostIngest(aliceC, cred, mChange).ExpectProblem(t, 422, "ingest.classification_change")

	// 项目快照/摘要/updated_at 不变；未新增文件或版本。
	projAfter := h.catalogProjectByKey(conn.ConnectorID, "授权不变项目")
	if projAfter == nil || projAfter.CurrentSnapshotHash == nil || *projAfter.CurrentSnapshotHash != snapshotBefore {
		t.Errorf("failed ingest changed project snapshot: %+v", projAfter)
	}
	if projAfter.Summary != projBefore.Summary || !projAfter.UpdatedAt.Equal(projBefore.UpdatedAt) {
		t.Errorf("failed ingest changed project summary/updated_at: %+v", projAfter)
	}
	reportAfter := h.catalogFileByPath(proj.ProjectID, "收入/周报.md")
	if reportAfter == nil || reportAfter.Classification != "L2" || reportAfter.ContentHash != report.ContentHash || !reportAfter.UpdatedAt.Equal(report.UpdatedAt) {
		t.Errorf("failed ingest changed existing L2 file: %+v", reportAfter)
	}
	if f := h.catalogFileByPath(proj.ProjectID, "新增/文件.md"); f != nil {
		t.Errorf("failed ingest must not create new file: %+v", f)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_versions WHERE file_id IN ($1, $2)`, report.FileID, plan.FileID); n != versionsBefore {
		t.Errorf("failed ingest changed versions: got %d want %d", n, versionsBefore)
	}

	// 既有 active 授权行与生效状态不变。
	rowAfter := h.grantRow(grant.GrantID)
	if !reflect.DeepEqual(rowAfter, rowBefore) {
		t.Errorf("failed ingest changed grant row:\nbefore=%+v\nafter =%+v", rowBefore, rowAfter)
	}
	if resourcesAfter := h.catalogCount(`SELECT count(*) FROM grant_resources WHERE grant_id = $1`, grant.GrantID); resourcesAfter != resourcesBefore {
		t.Errorf("failed ingest changed grant resources: got %d want %d", resourcesAfter, resourcesBefore)
	}
	if !h.grantHasActiveGrant(bob.UserID, proj.ProjectID, &report.FileID, "fetch_raw") {
		t.Errorf("failed ingest deactivated existing fetch_raw grant")
	}

	// bob 仍可签发 ticket，绑定不变。
	afterTicket := h.grantRequestTicket(bobC, report.FileID)
	afterTicket.ExpectStatus(t, 200)
	at := grantDecodeTicket(t, afterTicket)
	if at.FileID != report.FileID.String() || at.FileHash != report.ContentHash {
		t.Errorf("ticket after failed ingest binding=%s/%s want %s/%s", at.FileID, at.FileHash, report.FileID, report.ContentHash)
	}
	if at.Ticket == bt.Ticket {
		t.Errorf("ticket token must be unique per issue")
	}

	// 审计：两次失败均写 ingest.submit deny（reason=错误码）；ticket 签发 allow 至少两次（基线 + 失败后）。
	denyReasons := map[string]bool{}
	for _, ev := range h.AuditEvents("ingest.submit") {
		if ev.Decision == "deny" {
			denyReasons[ev.Reason] = true
		}
	}
	if !denyReasons["ingest.empty_files"] || !denyReasons["ingest.classification_change"] {
		t.Errorf("missing ingest.submit deny audits: %v", denyReasons)
	}
	issueAllow := 0
	for _, ev := range h.AuditEvents("ticket.issue") {
		if ev.Decision == "allow" && ev.Actor.ID == bob.UserID.String() && ev.Resource.ID == report.FileID.String() {
			issueAllow++
		}
	}
	if issueAllow != 2 {
		t.Errorf("ticket.issue allow for bob=%d want 2 (baseline + after failures)", issueAllow)
	}
}
