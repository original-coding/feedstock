package center

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/ingest"
	"github.com/original-coding/feedstock/src/core/model"
)

// 本文件覆盖 接入端点 POST /connector/ingest：创建/更新/幂等/版本、密级规则、
// 权限矩阵、校验顺序与错误码、并发冲突、嵌入批量与失败回滚、审计 allow/deny。

func TestIngestCreateUpdateUnchangedVersions(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	conn, cred := h.SeedConnector(alice.UserID)
	c := h.UserClient("alice")
	t0 := h.Now()

	m1 := catalogManifest(t, "运营周会", "公司级运营管理周会材料", []string{"收入", "项目", "人员"}, []map[string]any{
		catalogFile("收入/周报.md", "收入周报", "L2"),
		catalogFile("项目/计划.md", "项目计划", "L1"),
	})
	r1 := catalogMustIngest(t, c, cred, m1, "created")

	// 项目：owner=调用者、最高密级 L2、discoverability 默认 public、tags 按 UTF-8 排序保存。
	proj := h.catalogProjectByKey(conn.ConnectorID, "运营周会")
	if proj == nil {
		t.Fatalf("project not created")
	}
	if proj.ProjectID != r1.ProjectID {
		t.Errorf("project_id mismatch: db=%s result=%s", proj.ProjectID, r1.ProjectID)
	}
	if proj.OwnerID != alice.UserID {
		t.Errorf("owner=%s want %s", proj.OwnerID, alice.UserID)
	}
	if proj.ProjectMaxClassification != "L2" {
		t.Errorf("project_max_classification=%q want L2", proj.ProjectMaxClassification)
	}
	if proj.Discoverability != "public" {
		t.Errorf("discoverability=%q want public", proj.Discoverability)
	}
	wantTags := []string{"人员", "收入", "项目"}
	if fmt.Sprint(proj.Tags) != fmt.Sprint(wantTags) {
		t.Errorf("tags=%v want %v (sorted, duplicates preserved)", proj.Tags, wantTags)
	}
	if proj.CurrentSnapshotHash == nil || *proj.CurrentSnapshotHash != r1.SnapshotHash {
		t.Errorf("current_snapshot_hash=%v want %s", proj.CurrentSnapshotHash, r1.SnapshotHash)
	}
	if !proj.UpdatedAt.Equal(t0) {
		t.Errorf("project updated_at=%v want %v", proj.UpdatedAt, t0)
	}

	// 文件与版本。
	fIncome := h.catalogFileByPath(proj.ProjectID, "收入/周报.md")
	if fIncome == nil || !fIncome.Present || fIncome.Classification != "L2" || fIncome.Discoverability != "public" {
		t.Fatalf("income file unexpected: %+v", fIncome)
	}
	if fIncome.ContentHash != catalogHash("content:收入/周报.md") || fIncome.Summary != "收入周报" {
		t.Errorf("income file content/summary mismatch: %+v", fIncome)
	}
	fPlan := h.catalogFileByPath(proj.ProjectID, "项目/计划.md")
	if fPlan == nil || !fPlan.Present || fPlan.Classification != "L1" {
		t.Fatalf("plan file unexpected: %+v", fPlan)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_versions WHERE file_id = $1`, fIncome.FileID); n != 1 {
		t.Errorf("income versions=%d want 1", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_versions WHERE file_id = $1`, fPlan.FileID); n != 1 {
		t.Errorf("plan versions=%d want 1", n)
	}

	// 嵌入：一次 batch 覆盖项目摘要、项目元数据（名称+排序标签）、各文件摘要、各文件路径；
	// 分别落 project_embeddings / project_meta_embeddings / file_embeddings / file_meta_embeddings。
	// 默认 fake 模型 fake-model/v1/8 维。
	if n := h.catalogCount(`SELECT count(*) FROM project_embeddings WHERE project_id = $1 AND model_id = 'fake-model' AND model_version = 'v1' AND dimension = 8`, proj.ProjectID); n != 1 {
		t.Errorf("project summary embeddings=%d want 1", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM project_meta_embeddings WHERE project_id = $1 AND model_id = 'fake-model' AND model_version = 'v1' AND dimension = 8`, proj.ProjectID); n != 1 {
		t.Errorf("project meta embeddings=%d want 1", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_embeddings WHERE file_id IN ($1, $2) AND model_id = 'fake-model' AND model_version = 'v1'`, fIncome.FileID, fPlan.FileID); n != 2 {
		t.Errorf("file summary embeddings=%d want 2", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_meta_embeddings WHERE file_id IN ($1, $2) AND model_id = 'fake-model' AND model_version = 'v1'`, fIncome.FileID, fPlan.FileID); n != 2 {
		t.Errorf("file meta embeddings=%d want 2", n)
	}
	if h.Embedder.CallCount() != 1 {
		t.Errorf("embedder calls=%d want 1", h.Embedder.CallCount())
	}
	// 顺序固定：项目摘要 → 项目元数据 → 文件摘要（按 path 排序）→ 文件路径（同顺序）。
	wantTexts := []string{"公司级运营管理周会材料", "运营周会\n人员 收入 项目", "收入周报", "项目计划", "收入/周报.md", "项目/计划.md"}
	if fmt.Sprint(h.Embedder.LastTexts) != fmt.Sprint(wantTexts) {
		t.Errorf("embedding texts=%q want %q", h.Embedder.LastTexts, wantTexts)
	}

	// 审计 allow：created。
	audits := h.catalogIngestAudits()
	if len(audits) != 1 {
		t.Fatalf("ingest audits=%d want 1", len(audits))
	}
	a := audits[0]
	if a.Decision != "allow" || a.Reason != "created" {
		t.Errorf("audit decision/reason=%s/%s want allow/created", a.Decision, a.Reason)
	}
	if a.ActorType != "user" || a.ActorID != alice.UserID.String() {
		t.Errorf("audit actor=%s/%s want user/%s", a.ActorType, a.ActorID, alice.UserID)
	}
	if a.ResourceID != proj.ProjectID.String() || a.ProjectID != proj.ProjectID.String() || a.ConnectorID != conn.ConnectorID.String() {
		t.Errorf("audit resource=%+v want project=%s connector=%s", a, proj.ProjectID, conn.ConnectorID)
	}

	// ---- 幂等 unchanged：标签/文件乱序但规范化快照相同 ----
	h.Advance(time.Second) // 让审计 occurred_at 与创建请求区分，便于断言顺序
	m1Reordered := catalogManifest(t, "运营周会", "公司级运营管理周会材料", []string{"人员", "项目", "收入"}, []map[string]any{
		catalogFile("项目/计划.md", "项目计划", "L1"),
		catalogFile("收入/周报.md", "收入周报", "L2"),
	})
	if m1Reordered["snapshot_hash"] != r1.SnapshotHash {
		t.Fatalf("reordered manifest hash mismatch: %s vs %s", m1Reordered["snapshot_hash"], r1.SnapshotHash)
	}
	r2 := catalogMustIngest(t, c, cred, m1Reordered, "unchanged")
	if r2.ProjectID != proj.ProjectID {
		t.Errorf("unchanged project_id=%s want %s", r2.ProjectID, proj.ProjectID)
	}
	if h.Embedder.CallCount() != 1 {
		t.Errorf("unchanged must not re-embed; calls=%d", h.Embedder.CallCount())
	}
	projAfterUnchanged := h.catalogProjectByKey(conn.ConnectorID, "运营周会")
	if !projAfterUnchanged.UpdatedAt.Equal(t0) {
		t.Errorf("unchanged must not change updated_at: %v", projAfterUnchanged.UpdatedAt)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_versions`); n != 2 {
		t.Errorf("unchanged must not add versions; count=%d", n)
	}
	audits = h.catalogIngestAudits()
	if len(audits) != 2 || audits[1].Decision != "allow" || audits[1].Reason != "unchanged" {
		t.Errorf("expected unchanged allow audit; got %+v", audits)
	}

	// ---- 更新：改一个文件内容+摘要、新增一个文件、移除一个文件 ----
	h.Advance(5 * time.Second)
	t1 := h.Now()
	newIncomeHash := catalogHash("content:收入/周报.md@v2")
	m2 := catalogManifest(t, "运营周会", "公司级运营管理周会材料", []string{"收入", "项目", "人员"}, []map[string]any{
		catalogFileWithHash("收入/周报.md", "收入周报（第二版）", "L2", newIncomeHash),
		catalogFile("人员/名单.md", "人员名单", "L1"),
	})
	r3 := catalogMustIngest(t, c, cred, m2, "updated")
	if r3.ProjectID != proj.ProjectID {
		t.Errorf("updated project_id changed: %s vs %s", r3.ProjectID, proj.ProjectID)
	}
	proj2 := h.catalogProjectByKey(conn.ConnectorID, "运营周会")
	if !proj2.UpdatedAt.Equal(t1) {
		t.Errorf("project updated_at=%v want %v", proj2.UpdatedAt, t1)
	}
	if proj2.OwnerID != alice.UserID || proj2.ProjectMaxClassification != "L2" || proj2.Discoverability != "public" {
		t.Errorf("update must keep owner/max/discoverability: %+v", proj2)
	}
	if proj2.CurrentSnapshotHash == nil || *proj2.CurrentSnapshotHash != r3.SnapshotHash {
		t.Errorf("current_snapshot_hash not updated")
	}

	// 收入/周报.md：同一 file_id、内容与摘要更新、updated_at 更新、追加新版本。
	fIncome2 := h.catalogFileByPath(proj.ProjectID, "收入/周报.md")
	if fIncome2 == nil || fIncome2.FileID != fIncome.FileID {
		t.Fatalf("updated file must keep same file_id: %+v vs %+v", fIncome2, fIncome)
	}
	if fIncome2.ContentHash != newIncomeHash || fIncome2.Summary != "收入周报（第二版）" || !fIncome2.Present {
		t.Errorf("updated file fields mismatch: %+v", fIncome2)
	}
	if !fIncome2.UpdatedAt.Equal(t1) {
		t.Errorf("updated file updated_at=%v want %v", fIncome2.UpdatedAt, t1)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_versions WHERE file_id = $1`, fIncome.FileID); n != 2 {
		t.Errorf("income versions=%d want 2", n)
	}

	// 项目/计划.md：移出快照 → present=false，元数据/版本/向量保留，updated_at 不变。
	fPlan2 := h.catalogFileByPath(proj.ProjectID, "项目/计划.md")
	if fPlan2 == nil || fPlan2.FileID != fPlan.FileID {
		t.Fatalf("removed file row must remain: %+v", fPlan2)
	}
	if fPlan2.Present {
		t.Errorf("removed file present=true want false")
	}
	if !fPlan2.UpdatedAt.Equal(t0) {
		t.Errorf("removed file updated_at changed: %v want %v", fPlan2.UpdatedAt, t0)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_versions WHERE file_id = $1`, fPlan.FileID); n != 1 {
		t.Errorf("removed file versions=%d want 1", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_embeddings WHERE file_id = $1`, fPlan.FileID); n != 1 {
		t.Errorf("removed file summary embedding must be retained; count=%d", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_meta_embeddings WHERE file_id = $1`, fPlan.FileID); n != 1 {
		t.Errorf("removed file meta embedding must be retained; count=%d", n)
	}

	// 人员/名单.md：新文件、present=true、L1、版本 1。
	fRoster := h.catalogFileByPath(proj.ProjectID, "人员/名单.md")
	if fRoster == nil || !fRoster.Present || fRoster.Classification != "L1" {
		t.Fatalf("new file unexpected: %+v", fRoster)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_versions WHERE file_id = $1`, fRoster.FileID); n != 1 {
		t.Errorf("roster versions=%d want 1", n)
	}

	// 嵌入：仅为当前快照项目+文件重算（摘要与元数据各一组）；移除文件保留旧向量。
	if h.Embedder.CallCount() != 2 {
		t.Errorf("embedder calls=%d want 2", h.Embedder.CallCount())
	}
	wantTexts2 := []string{
		"公司级运营管理周会材料", "运营周会\n人员 收入 项目",
		"人员名单", "收入周报（第二版）", // 文件摘要按 path 排序
		"人员/名单.md", "收入/周报.md", // 文件路径同顺序
	}
	if fmt.Sprint(h.Embedder.LastTexts) != fmt.Sprint(wantTexts2) {
		t.Errorf("embedding texts=%q want %q", h.Embedder.LastTexts, wantTexts2)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_embeddings WHERE file_id IN ($1, $2, $3)`, fIncome.FileID, fPlan.FileID, fRoster.FileID); n != 3 {
		t.Errorf("file summary embeddings total=%d want 3 (removed retained)", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_meta_embeddings WHERE file_id IN ($1, $2, $3)`, fIncome.FileID, fPlan.FileID, fRoster.FileID); n != 3 {
		t.Errorf("file meta embeddings total=%d want 3 (removed retained)", n)
	}
	// 当前快照的项目与文件向量刷新到 t1；移除文件保留 t0 的旧向量（摘要与元数据均不变）。
	for _, tc := range []struct {
		name string
		row  *catalogEmbeddingRow
		want time.Time
	}{
		{name: "project summary", row: h.catalogProjectEmbedding(proj.ProjectID), want: t1},
		{name: "project meta", row: h.catalogProjectMetaEmbedding(proj.ProjectID), want: t1},
		{name: "income summary", row: h.catalogFileEmbedding(fIncome.FileID), want: t1},
		{name: "income meta", row: h.catalogFileMetaEmbedding(fIncome.FileID), want: t1},
		{name: "roster summary", row: h.catalogFileEmbedding(fRoster.FileID), want: t1},
		{name: "roster meta", row: h.catalogFileMetaEmbedding(fRoster.FileID), want: t1},
		{name: "removed plan summary", row: h.catalogFileEmbedding(fPlan.FileID), want: t0},
		{name: "removed plan meta", row: h.catalogFileMetaEmbedding(fPlan.FileID), want: t0},
	} {
		if tc.row == nil {
			t.Errorf("%s embedding missing", tc.name)
			continue
		}
		if !tc.row.UpdatedAt.Equal(tc.want) {
			t.Errorf("%s embedding updated_at=%v want %v", tc.name, tc.row.UpdatedAt, tc.want)
		}
		if tc.row.ModelID != "fake-model" || tc.row.ModelVersion != "v1" || tc.row.Dimension != 8 {
			t.Errorf("%s embedding metadata=%s/%s/%d want fake-model/v1/8", tc.name, tc.row.ModelID, tc.row.ModelVersion, tc.row.Dimension)
		}
	}

	audits = h.catalogIngestAudits()
	if len(audits) != 3 || audits[2].Decision != "allow" || audits[2].Reason != "updated" {
		t.Errorf("expected updated allow audit; got %+v", audits)
	}

	// ---- 移除后恢复：同一 file_id，原密级/内容/版本保留；恢复本身更新 updated_at ----
	h.Advance(5 * time.Second)
	t2 := h.Now()
	m3 := catalogManifest(t, "运营周会", "公司级运营管理周会材料", []string{"收入", "项目", "人员"}, []map[string]any{
		catalogFileWithHash("收入/周报.md", "收入周报（第二版）", "L2", newIncomeHash),
		catalogFile("人员/名单.md", "人员名单", "L1"),
		catalogFile("项目/计划.md", "项目计划", "L1"),
	})
	catalogMustIngest(t, c, cred, m3, "updated")
	fPlan3 := h.catalogFileByPath(proj.ProjectID, "项目/计划.md")
	if fPlan3 == nil || fPlan3.FileID != fPlan.FileID || !fPlan3.Present {
		t.Fatalf("restored file must be same file_id present=true: %+v", fPlan3)
	}
	if fPlan3.Classification != "L1" {
		t.Errorf("restored classification=%q want L1", fPlan3.Classification)
	}
	if !fPlan3.UpdatedAt.Equal(t2) {
		t.Errorf("restored file updated_at=%v want %v", fPlan3.UpdatedAt, t2)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_versions WHERE file_id = $1`, fPlan.FileID); n != 1 {
		t.Errorf("unchanged restore must not add version; count=%d", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_embeddings WHERE file_id = $1`, fPlan.FileID); n != 1 {
		t.Errorf("restored file summary embedding count=%d want 1", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_meta_embeddings WHERE file_id = $1`, fPlan.FileID); n != 1 {
		t.Errorf("restored file meta embedding count=%d want 1", n)
	}
	if row := h.catalogFileEmbedding(fPlan.FileID); row == nil || !row.UpdatedAt.Equal(t2) {
		t.Errorf("restored file summary embedding not refreshed to %v: %+v", t2, row)
	}
	if row := h.catalogFileMetaEmbedding(fPlan.FileID); row == nil || !row.UpdatedAt.Equal(t2) {
		t.Errorf("restored file meta embedding not refreshed to %v: %+v", t2, row)
	}
}

func TestIngestL1ProjectMaxAndClassificationRules(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	conn, cred := h.SeedConnector(alice.UserID)
	c := h.UserClient("alice")
	t0 := h.Now()

	// L1 项目：初始最高密级为 L1。
	mL1 := catalogManifest(t, "仅L1项目", "只有 L1 文件", []string{"l1"}, []map[string]any{
		catalogFile("a.md", "A 文档", "L1"),
	})
	r := catalogMustIngest(t, c, cred, mL1, "created")
	proj := h.catalogProjectByKey(conn.ConnectorID, "仅L1项目")
	if proj == nil || proj.ProjectMaxClassification != "L1" {
		t.Fatalf("L1 project max classification unexpected: %+v", proj)
	}

	// 新文件 L2 高于项目最高密级（L1）→ unsupported_classification，整次失败、快照不变。
	mHigh := catalogManifest(t, "仅L1项目", "只有 L1 文件", []string{"l1"}, []map[string]any{
		catalogFile("a.md", "A 文档", "L1"),
		catalogFile("b.md", "B 文档", "L2"),
	})
	res := catalogPostIngest(c, cred, mHigh)
	p := res.ExpectProblem(t, 422, "ingest.unsupported_classification")
	if len(p.Errors) == 0 || !catalogHasField(catalogProblemFields(t, res), "files[1].classification") {
		t.Errorf("expected field files[1].classification; errors=%+v", p.Errors)
	}
	after := h.catalogProjectByKey(conn.ConnectorID, "仅L1项目")
	if *after.CurrentSnapshotHash != *proj.CurrentSnapshotHash || !after.UpdatedAt.Equal(t0) {
		t.Errorf("failed ingest must keep previous snapshot")
	}
	if f := h.catalogFileByPath(proj.ProjectID, "b.md"); f != nil {
		t.Errorf("failed ingest must not create file")
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_versions`); n != 1 {
		t.Errorf("failed ingest must not add versions; count=%d", n)
	}

	// 既有文件改密级 L1→L2 → classification_change，整次失败。
	mChange := catalogManifest(t, "仅L1项目", "只有 L1 文件", []string{"l1"}, []map[string]any{
		catalogFile("a.md", "A 文档", "L2"),
	})
	res = catalogPostIngest(c, cred, mChange)
	res.ExpectProblem(t, 422, "ingest.classification_change")

	// 新文件 L1 在 L2 项目中允许。
	mL2 := catalogManifest(t, "混合项目", "含 L2 文件", []string{}, []map[string]any{
		catalogFile("x.md", "X 文档", "L2"),
	})
	catalogMustIngest(t, c, cred, mL2, "created")
	proj2 := h.catalogProjectByKey(conn.ConnectorID, "混合项目")
	mL2Add := catalogManifest(t, "混合项目", "含 L2 文件", []string{}, []map[string]any{
		catalogFile("x.md", "X 文档", "L2"),
		catalogFile("y.md", "Y 文档", "L1"),
	})
	catalogMustIngest(t, c, cred, mL2Add, "updated")

	// L2→L1 且新增 L1 文件：classification_change 优先，整次失败（不新增文件、不加版本）。
	fXBefore := h.catalogFileByPath(proj2.ProjectID, "x.md")
	mL2Change := catalogManifest(t, "混合项目", "含 L2 文件", []string{}, []map[string]any{
		catalogFile("x.md", "X 文档", "L1"),
		catalogFile("z.md", "Z 文档", "L1"),
	})
	res = catalogPostIngest(c, cred, mL2Change)
	p = res.ExpectProblem(t, 422, "ingest.classification_change")
	if len(p.Errors) == 0 || !catalogHasField(catalogProblemFields(t, res), "files[0].classification") {
		t.Errorf("expected field files[0].classification; errors=%+v", p.Errors)
	}
	if f := h.catalogFileByPath(proj2.ProjectID, "z.md"); f != nil {
		t.Errorf("failed classification_change must not create new file")
	}
	fXAfter := h.catalogFileByPath(proj2.ProjectID, "x.md")
	if fXAfter == nil || fXAfter.Classification != "L2" || !fXAfter.UpdatedAt.Equal(fXBefore.UpdatedAt) {
		t.Errorf("failed classification_change must not modify existing file: %+v", fXAfter)
	}

	// 已移除文件的历史密级也参与校验：移除 L2 文件后以 L1 重新出现 → classification_change。
	mRemove := catalogManifest(t, "混合项目", "含 L2 文件", []string{}, []map[string]any{
		catalogFile("y.md", "Y 文档", "L1"),
	})
	catalogMustIngest(t, c, cred, mRemove, "updated")
	mRestoreWrongClass := catalogManifest(t, "混合项目", "含 L2 文件", []string{}, []map[string]any{
		catalogFile("y.md", "Y 文档", "L1"),
		catalogFile("x.md", "X 文档", "L1"),
	})
	res = catalogPostIngest(c, cred, mRestoreWrongClass)
	res.ExpectProblem(t, 422, "ingest.classification_change")
	_ = r
}

func TestIngestPermissionMatrix(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice") // owner
	bob := h.SeedUser("bob", "Bob")       // 普通用户
	h.SeedAdmin("root", "Root")           // 管理员
	dave := h.SeedUser("dave", "Dave")    // 项目级 manage_grants
	eve := h.SeedUser("eve", "Eve")       // 文件级 manage_grants
	frank := h.SeedUser("frank", "Frank") // 另一个连接器的 owner

	conn, cred := h.SeedConnector(alice.UserID)
	conn2, cred2 := h.SeedConnector(frank.UserID)

	aliceC := h.UserClient("alice")
	bobC := h.UserClient("bob")
	rootC := h.UserClient("root")
	daveC := h.UserClient("dave")
	eveC := h.UserClient("eve")
	frankC := h.UserClient("frank")

	m := catalogManifest(t, "权限项目", "项目摘要", []string{}, []map[string]any{
		catalogFile("a.md", "A 文档", "L2"),
	})
	r := catalogMustIngest(t, aliceC, cred, m, "created")
	proj := h.catalogProjectByKey(conn.ConnectorID, "权限项目")
	fileA := h.catalogFileByPath(proj.ProjectID, "a.md")
	_ = r

	// 授权：dave 项目级 manage_grants；eve 文件级 manage_grants。
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: dave.UserID, Action: "manage_grants", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: proj.ProjectID}}})
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: eve.UserID, Action: "manage_grants", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: proj.ProjectID, FileID: &fileA.FileID}}})

	updatedManifest := func(summary string) map[string]any {
		return catalogManifest(t, "权限项目", summary, []string{}, []map[string]any{
			catalogFile("a.md", "A 文档", "L2"),
		})
	}

	// 幂等 unchanged 也必须通过权限检查：普通用户提交完全相同的快照仍 403。
	res := catalogPostIngest(bobC, cred, m)
	res.ExpectProblem(t, 403, "access.denied")

	// 项目级 manage_grants 提交完全相同的快照：通过权限并返回 unchanged。
	res = catalogPostIngest(daveC, cred, m)
	res.ExpectStatus(t, 200)
	var unchangedRes ingest.Result
	res.Decode(t, &unchangedRes)
	if unchangedRes.Status != "unchanged" || unchangedRes.ProjectID != proj.ProjectID {
		t.Errorf("manager unchanged ingest unexpected: %+v", unchangedRes)
	}

	// 普通用户（非 owner/admin/manager）重新接入 → 403 access.denied + deny 审计。
	res = catalogPostIngest(bobC, cred, updatedManifest("bob 修改"))
	p := res.ExpectProblem(t, 403, "access.denied")
	_ = p
	if !catalogHasAudit(h.catalogIngestAudits(), "deny", "access.denied", "") {
		t.Errorf("expected access.denied deny audit; got %+v", h.catalogIngestAudits())
	}
	if cur := h.catalogProjectByKey(conn.ConnectorID, "权限项目"); cur.Summary != "项目摘要" {
		t.Errorf("unauthorized ingest changed summary: %q", cur.Summary)
	}

	// 跨连接器/不同 owner：frank 用自己的连接器提交同名项目 → 新项目（身份是连接器+项目名）。
	r2 := catalogMustIngest(t, frankC, cred2, catalogManifest(t, "权限项目", "frank 的项目", []string{}, []map[string]any{
		catalogFile("f.md", "F 文档", "L1"),
	}), "created")
	if r2.ProjectID == proj.ProjectID {
		t.Errorf("different connector must create separate project")
	}
	projFrank := h.catalogProjectByKey(conn2.ConnectorID, "权限项目")
	if projFrank.OwnerID != frank.UserID {
		t.Errorf("frank project owner=%s want %s", projFrank.OwnerID, frank.UserID)
	}

	// 管理员代为更新：允许，owner 不变。
	catalogMustIngest(t, rootC, cred, updatedManifest("管理员更新"), "updated")
	if cur := h.catalogProjectByKey(conn.ConnectorID, "权限项目"); cur.OwnerID != alice.UserID || cur.Summary != "管理员更新" {
		t.Errorf("admin ingest must not change owner: %+v", cur)
	}
	// 普通用户 bob 用管理员连接器？bob 对已有项目仍无权。
	catalogPostIngest(bobC, cred, updatedManifest("bob 再次修改")).ExpectProblem(t, 403, "access.denied")

	// 项目级 manage_grants：允许更新摘要，owner 不变。
	catalogMustIngest(t, daveC, cred, updatedManifest("管理者更新"), "updated")
	if cur := h.catalogProjectByKey(conn.ConnectorID, "权限项目"); cur.OwnerID != alice.UserID || cur.Summary != "管理者更新" {
		t.Errorf("manager ingest must not change owner: %+v", cur)
	}

	// 文件级 manage_grants：不能替换整个项目快照 → 403。
	catalogPostIngest(eveC, cred, updatedManifest("文件管理者更新")).ExpectProblem(t, 403, "access.denied")

	// 项目 hidden：管理者也不能接入（仅 owner/admin）；owner 仍可更新。
	h.Pool.Exec(context.Background(), `UPDATE projects SET discoverability = 'hidden' WHERE project_id = $1`, proj.ProjectID)
	catalogPostIngest(daveC, cred, updatedManifest("hidden 下管理者")).ExpectProblem(t, 403, "access.denied")
	catalogMustIngest(t, aliceC, cred, updatedManifest("hidden 下 owner"), "updated")
	catalogMustIngest(t, rootC, cred, updatedManifest("hidden 下 admin"), "updated")

	// 新项目：任意启用用户可建（owner = 调用者）。
	rBobNew := catalogMustIngest(t, bobC, cred, catalogManifest(t, "bob新项目", "bob 摘要", []string{}, []map[string]any{
		catalogFile("n.md", "N 文档", "L1"),
	}), "created")
	projBob := h.catalogProjectByKey(conn.ConnectorID, "bob新项目")
	if projBob == nil || projBob.ProjectID != rBobNew.ProjectID || projBob.OwnerID != bob.UserID {
		t.Errorf("new project must be owned by caller: %+v", projBob)
	}
	_ = frank
}

func TestIngestValidationAndErrorCodes(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	conn, cred := h.SeedConnector(alice.UserID)
	c := h.UserClient("alice")
	baseFiles := func() []map[string]any {
		return []map[string]any{catalogFile("a.md", "A 文档", "L2")}
	}

	// 先建一个有效项目用于验证失败不改变既有状态。
	valid := catalogManifest(t, "校验项目", "原始摘要", []string{"t1"}, baseFiles())
	catalogMustIngest(t, c, cred, valid, "created")
	proj := h.catalogProjectByKey(conn.ConnectorID, "校验项目")
	beforeHash := *proj.CurrentSnapshotHash

	cases := []struct {
		name       string
		body       any
		raw        string // 非空时发送原始 body
		wantCode   string
		wantFields []string
	}{
		{name: "malformed json", raw: `{"schema_version":`, wantCode: "ingest.invalid_snapshot", wantFields: []string{"body"}},
		{name: "root not object", raw: `[]`, wantCode: "ingest.invalid_snapshot", wantFields: []string{"body"}},
		{name: "unknown top-level field", body: func() map[string]any {
			m := catalogManifest(t, "未知字段", "s", []string{}, baseFiles())
			m["unexpected"] = true
			return m
		}(), wantCode: "ingest.invalid_snapshot", wantFields: []string{"unexpected"}},
		{name: "unknown project field", body: func() map[string]any {
			m := catalogManifest(t, "未知项目字段", "s", []string{}, baseFiles())
			m["project"].(map[string]any)["owner"] = "x"
			return m
		}(), wantCode: "ingest.invalid_snapshot", wantFields: []string{"owner"}},
		{name: "missing schema_version", body: func() map[string]any {
			m := catalogManifest(t, "缺版本", "s", []string{}, baseFiles())
			delete(m, "schema_version")
			return m
		}(), wantCode: "ingest.invalid_snapshot", wantFields: []string{"schema_version"}},
		{name: "missing files", body: func() map[string]any {
			m := catalogManifest(t, "缺文件", "s", []string{}, baseFiles())
			delete(m, "files")
			return m
		}(), wantCode: "ingest.invalid_snapshot", wantFields: []string{"files"}},
		{name: "wrong schema_version", body: func() map[string]any {
			m := catalogManifest(t, "版本2", "s", []string{}, baseFiles())
			m["schema_version"] = "2"
			return m
		}(), wantCode: "version.unsupported"},
		{name: "wrong algorithm", body: func() map[string]any {
			m := catalogManifest(t, "算法", "s", []string{}, baseFiles())
			m["snapshot_hash_algorithm"] = "sha256-json-v1"
			return m
		}(), wantCode: "version.unsupported"},
		{name: "wrong algorithm wins over empty files", body: func() map[string]any {
			m := catalogManifest(t, "算法空列表", "s", []string{}, baseFiles())
			m["snapshot_hash_algorithm"] = "md5"
			m["files"] = []map[string]any{}
			return m
		}(), wantCode: "version.unsupported"},
		{name: "empty files", body: func() map[string]any {
			m := catalogManifest(t, "空列表", "s", []string{}, baseFiles())
			m["files"] = []map[string]any{}
			return m
		}(), wantCode: "ingest.empty_files"},
		{name: "L3 classification", body: func() map[string]any {
			m := catalogManifest(t, "L3", "s", []string{}, baseFiles())
			m["files"].([]map[string]any)[0]["classification"] = "L3"
			return m
		}(), wantCode: "ingest.unsupported_classification", wantFields: []string{"files[0].classification"}},
		{name: "L4 classification", body: func() map[string]any {
			m := catalogManifest(t, "L4", "s", []string{}, baseFiles())
			m["files"].([]map[string]any)[0]["classification"] = "L4"
			return m
		}(), wantCode: "ingest.unsupported_classification", wantFields: []string{"files[0].classification"}},
		{name: "unknown classification", body: func() map[string]any {
			m := catalogManifest(t, "L?", "s", []string{}, baseFiles())
			m["files"].([]map[string]any)[0]["classification"] = "L9"
			return m
		}(), wantCode: "ingest.unsupported_classification", wantFields: []string{"files[0].classification"}},
		{name: "classification wins over invalid fields", body: func() map[string]any {
			m := catalogManifest(t, "bad/name", "s", []string{}, baseFiles())
			m["files"].([]map[string]any)[0]["classification"] = "L3"
			return m
		}(), wantCode: "ingest.unsupported_classification", wantFields: []string{"files[0].classification"}},
		{name: "invalid project name", body: func() map[string]any {
			m := catalogManifest(t, "bad/name", "s", []string{}, baseFiles())
			return m
		}(), wantCode: "ingest.invalid_snapshot", wantFields: []string{"project.name"}},
		{name: "empty project summary", body: func() map[string]any {
			m := catalogManifest(t, "摘要空", "", []string{}, baseFiles())
			return m
		}(), wantCode: "ingest.invalid_snapshot", wantFields: []string{"project.summary"}},
		{name: "NUL in project summary", body: func() map[string]any {
			m := catalogManifest(t, "摘要NUL", "a\x00b", []string{}, baseFiles())
			return m
		}(), wantCode: "ingest.invalid_snapshot", wantFields: []string{"project.summary"}},
		{name: "too many tags", body: func() map[string]any {
			tags := make([]string, 129)
			for i := range tags {
				tags[i] = fmt.Sprintf("t%d", i)
			}
			m := catalogManifest(t, "标签多", "s", tags, baseFiles())
			return m
		}(), wantCode: "ingest.invalid_snapshot", wantFields: []string{"project.tags"}},
		{name: "empty tag", body: func() map[string]any {
			m := catalogManifest(t, "空标签", "s", []string{"a", ""}, baseFiles())
			return m
		}(), wantCode: "ingest.invalid_snapshot", wantFields: []string{"project.tags[1]"}},
		{name: "too long tag", body: func() map[string]any {
			m := catalogManifest(t, "长标签", "s", []string{strings.Repeat("x", 65)}, baseFiles())
			return m
		}(), wantCode: "ingest.invalid_snapshot", wantFields: []string{"project.tags[0]"}},
		{name: "invalid path leading slash", body: func() map[string]any {
			m := catalogManifest(t, "路径", "s", []string{}, []map[string]any{catalogFile("/a.md", "A", "L1")})
			return m
		}(), wantCode: "ingest.invalid_snapshot", wantFields: []string{"files[0].path"}},
		{name: "invalid path dotdot", body: func() map[string]any {
			m := catalogManifest(t, "路径", "s", []string{}, []map[string]any{catalogFile("a/../b.md", "A", "L1")})
			return m
		}(), wantCode: "ingest.invalid_snapshot", wantFields: []string{"files[0].path"}},
		{name: "invalid path empty segment", body: func() map[string]any {
			m := catalogManifest(t, "路径", "s", []string{}, []map[string]any{catalogFile("a//b.md", "A", "L1")})
			return m
		}(), wantCode: "ingest.invalid_snapshot", wantFields: []string{"files[0].path"}},
		{name: "duplicate path", body: func() map[string]any {
			m := catalogManifest(t, "重复路径", "s", []string{}, []map[string]any{
				catalogFile("a.md", "A1", "L1"),
				catalogFile("a.md", "A2", "L1"),
			})
			return m
		}(), wantCode: "ingest.invalid_snapshot", wantFields: []string{"files[1].path"}},
		{name: "bad content hash", body: func() map[string]any {
			m := catalogManifest(t, "内容hash", "s", []string{}, baseFiles())
			m["files"].([]map[string]any)[0]["content_hash"] = "XYZ"
			return m
		}(), wantCode: "ingest.invalid_snapshot", wantFields: []string{"files[0].content_hash"}},
		{name: "missing classification", body: func() map[string]any {
			m := catalogManifest(t, "缺密级", "s", []string{}, baseFiles())
			delete(m["files"].([]map[string]any)[0], "classification")
			return m
		}(), wantCode: "ingest.invalid_snapshot", wantFields: []string{"files[0].classification"}},
		{name: "existing project invalid summary", body: func() map[string]any {
			m := catalogManifest(t, "校验项目", "", []string{}, baseFiles())
			return m
		}(), wantCode: "ingest.invalid_snapshot", wantFields: []string{"project.summary"}},
		{name: "missing project name", body: func() map[string]any {
			m := catalogManifest(t, "缺项目名", "s", []string{}, baseFiles())
			delete(m["project"].(map[string]any), "name")
			return m
		}(), wantCode: "ingest.invalid_snapshot", wantFields: []string{"project.name"}},
		{name: "bad snapshot hash format", body: func() map[string]any {
			m := catalogManifest(t, "hash格式", "s", []string{}, baseFiles())
			m["snapshot_hash"] = "not-a-hash"
			return m
		}(), wantCode: "ingest.invalid_snapshot", wantFields: []string{"snapshot_hash"}},
		{name: "hash mismatch tampered", body: func() map[string]any {
			m := catalogManifest(t, "hash不符", "s", []string{}, baseFiles())
			m["snapshot_hash"] = catalogHash("wrong hash")
			return m
		}(), wantCode: "ingest.hash_mismatch", wantFields: []string{"snapshot_hash"}},
		{name: "hash mismatch due to tampered content", body: func() map[string]any {
			m := catalogManifest(t, "hash不符2", "s", []string{}, baseFiles())
			m["project"].(map[string]any)["summary"] = "改过的摘要"
			return m
		}(), wantCode: "ingest.hash_mismatch", wantFields: []string{"snapshot_hash"}},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			var res *Result
			if tc.raw != "" {
				res = catalogPostIngestRaw(c, cred, tc.raw)
			} else {
				res = catalogPostIngest(c, cred, tc.body)
			}
			res.ExpectProblem(t, 422, tc.wantCode)
			if len(tc.wantFields) > 0 {
				fields := catalogProblemFields(t, res)
				for _, want := range tc.wantFields {
					if !catalogHasField(fields, want) {
						t.Errorf("errors fields=%v missing %q", fields, want)
					}
				}
			}
		})
	}

	// 所有失败请求都不得改变既有项目快照或留下新项目。
	after := h.catalogProjectByKey(conn.ConnectorID, "校验项目")
	if after == nil || *after.CurrentSnapshotHash != beforeHash || after.Summary != "原始摘要" {
		t.Errorf("failed ingest mutated existing project: %+v", after)
	}
	for _, name := range []string{"未知字段", "L3", "hash不符", "hash不符2", "路径", "重复路径"} {
		if p := h.catalogProjectByKey(conn.ConnectorID, name); p != nil {
			t.Errorf("failed ingest created project %q", name)
		}
	}
	// 失败均写 ingest.submit deny 审计（reason 为错误码）；成功创建的 allow 仍只有 1 条。
	audits := h.catalogIngestAudits()
	allowCount, denyCount := 0, 0
	for _, a := range audits {
		switch a.Decision {
		case "allow":
			allowCount++
		case "deny":
			denyCount++
		}
	}
	if allowCount != 1 {
		t.Errorf("allow audits=%d want 1", allowCount)
	}
	if denyCount < len(cases) {
		t.Errorf("deny audits=%d want >= %d", denyCount, len(cases))
	}
	// 校验失败（已有项目名/字段）时 resource 应尽量指向已有项目或项目名；decode 失败时为 connector。
	var sawExistingProjectID bool
	for _, a := range audits {
		if a.Decision == "deny" && a.ResourceID == proj.ProjectID.String() {
			sawExistingProjectID = true
		}
	}
	if !sawExistingProjectID {
		t.Errorf("expected at least one deny audit resource_id=%s (existing project)", proj.ProjectID)
	}
}

func TestIngestEmbeddingBatchingAndFailureRollback(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	conn, cred := h.SeedConnector(alice.UserID)
	c := h.UserClient("alice")
	t0 := h.Now()

	// ---- 批量 ≤64：142 条文本（项目摘要+元数据 2 + 70 文件摘要 + 70 文件路径）分 64 + 64 + 14 三批 ----
	batchSizes := []int{}
	h.Embedder.SetEmbedFunc(func(ctx context.Context, texts []string) (app.EmbedResult, error) {
		batchSizes = append(batchSizes, len(texts))
		vecs := make([][]float32, len(texts))
		for i := range vecs {
			vecs[i] = []float32{1, 0, 0, 0}
		}
		return app.EmbedResult{ModelID: "batch-model", ModelVersion: "v1", Dimension: 4, Vectors: vecs}, nil
	})
	files := make([]map[string]any, 70)
	for i := range files {
		files[i] = catalogFile(fmt.Sprintf("dir/f%03d.md", i), fmt.Sprintf("文件 %d", i), "L1")
	}
	bigManifest := catalogManifest(t, "批量项目", "批量摘要", []string{}, files)
	r := catalogMustIngest(t, c, cred, bigManifest, "created")
	if len(batchSizes) != 3 || batchSizes[0] != 64 || batchSizes[1] != 64 || batchSizes[2] != 14 {
		t.Errorf("embedding batch sizes=%v want [64 64 14]", batchSizes)
	}
	proj := h.catalogProjectByKey(conn.ConnectorID, "批量项目")
	if n := h.catalogCount(`SELECT count(*) FROM project_embeddings WHERE project_id = $1 AND model_id = 'batch-model'`, proj.ProjectID); n != 1 {
		t.Errorf("project summary embeddings=%d want 1", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM project_meta_embeddings WHERE project_id = $1 AND model_id = 'batch-model'`, proj.ProjectID); n != 1 {
		t.Errorf("project meta embeddings=%d want 1", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_embeddings WHERE model_id = 'batch-model'`); n != 70 {
		t.Errorf("file summary embeddings=%d want 70", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_meta_embeddings WHERE model_id = 'batch-model'`); n != 70 {
		t.Errorf("file meta embeddings=%d want 70", n)
	}
	_ = r

	// ---- 失败回滚：上一版项目/文件/版本/授权/嵌入不变 ----
	// 先给项目与文件各加一条授权（SQL seed，不依赖），验证失败不破坏授权。
	file0 := h.catalogFileByPath(proj.ProjectID, "dir/f000.md")
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: alice.UserID, Action: "view", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: proj.ProjectID}}})
	h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: alice.UserID, Action: "fetch_raw", State: "active",
		Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: proj.ProjectID, FileID: &file0.FileID}}})

	beforeProj := h.catalogProjectByKey(conn.ConnectorID, "批量项目")
	beforeFile0 := h.catalogFileByPath(proj.ProjectID, "dir/f000.md")
	versionsBefore := h.catalogCount(`SELECT count(*) FROM file_versions`)
	summaryEmbBefore := h.catalogCount(`SELECT count(*) FROM file_embeddings`)
	metaEmbBefore := h.catalogCount(`SELECT count(*) FROM file_meta_embeddings`)
	projectEmbBefore := h.catalogCount(`SELECT count(*) FROM project_embeddings`)
	projectMetaEmbBefore := h.catalogCount(`SELECT count(*) FROM project_meta_embeddings`)
	grantsBefore := h.catalogCount(`SELECT count(*) FROM grants`)
	projSummaryEmbBefore := h.catalogProjectEmbedding(proj.ProjectID)
	projMetaEmbBefore := h.catalogProjectMetaEmbedding(proj.ProjectID)
	file0SummaryEmbBefore := h.catalogFileEmbedding(file0.FileID)
	file0MetaEmbBefore := h.catalogFileMetaEmbedding(file0.FileID)

	// 失败模式 1：ErrEmbeddingUnavailable。
	h.Embedder.SetEmbedFunc(func(ctx context.Context, texts []string) (app.EmbedResult, error) {
		return app.EmbedResult{}, fmt.Errorf("%w: down", app.ErrEmbeddingUnavailable)
	})
	failUpdate := catalogManifest(t, "批量项目", "失败的新摘要", []string{"newtag"}, []map[string]any{
		catalogFileWithHash("dir/f000.md", "新文件摘要", "L1", catalogHash("content:changed")),
		catalogFile("dir/new.md", "新增文件", "L1"),
	})
	res := catalogPostIngest(c, cred, failUpdate)
	res.ExpectProblem(t, 503, "service.unavailable")

	afterProj := h.catalogProjectByKey(conn.ConnectorID, "批量项目")
	if afterProj.Summary != beforeProj.Summary || *afterProj.CurrentSnapshotHash != *beforeProj.CurrentSnapshotHash || !afterProj.UpdatedAt.Equal(beforeProj.UpdatedAt) || fmt.Sprint(afterProj.Tags) != fmt.Sprint(beforeProj.Tags) {
		t.Errorf("embedding failure changed project: before=%+v after=%+v", beforeProj, afterProj)
	}
	afterFile0 := h.catalogFileByPath(proj.ProjectID, "dir/f000.md")
	if afterFile0.ContentHash != beforeFile0.ContentHash || afterFile0.Summary != beforeFile0.Summary || !afterFile0.UpdatedAt.Equal(beforeFile0.UpdatedAt) {
		t.Errorf("embedding failure changed file: before=%+v after=%+v", beforeFile0, afterFile0)
	}
	if f := h.catalogFileByPath(proj.ProjectID, "dir/new.md"); f != nil {
		t.Errorf("embedding failure created new file")
	}
	if h.catalogCount(`SELECT count(*) FROM file_versions`) != versionsBefore {
		t.Errorf("embedding failure changed versions")
	}
	if h.catalogCount(`SELECT count(*) FROM file_embeddings`) != summaryEmbBefore {
		t.Errorf("embedding failure changed file summary embeddings")
	}
	if h.catalogCount(`SELECT count(*) FROM file_meta_embeddings`) != metaEmbBefore {
		t.Errorf("embedding failure changed file meta embeddings")
	}
	if h.catalogCount(`SELECT count(*) FROM project_embeddings`) != projectEmbBefore {
		t.Errorf("embedding failure changed project summary embeddings")
	}
	if h.catalogCount(`SELECT count(*) FROM project_meta_embeddings`) != projectMetaEmbBefore {
		t.Errorf("embedding failure changed project meta embeddings")
	}
	catalogAssertEmbeddingUnchanged(t, "project summary", projSummaryEmbBefore, h.catalogProjectEmbedding(proj.ProjectID))
	catalogAssertEmbeddingUnchanged(t, "project meta", projMetaEmbBefore, h.catalogProjectMetaEmbedding(proj.ProjectID))
	catalogAssertEmbeddingUnchanged(t, "file0 summary", file0SummaryEmbBefore, h.catalogFileEmbedding(file0.FileID))
	catalogAssertEmbeddingUnchanged(t, "file0 meta", file0MetaEmbBefore, h.catalogFileMetaEmbedding(file0.FileID))
	if h.catalogCount(`SELECT count(*) FROM grants`) != grantsBefore {
		t.Errorf("embedding failure changed grants")
	}
	audits := h.catalogIngestAudits()
	if !catalogHasAudit(audits, "deny", "service.unavailable", proj.ProjectID.String()) {
		t.Errorf("embedding failure must write deny/service.unavailable audit for project; got %+v", audits)
	}

	// 失败模式 2：embedder 返回任意错误 → 也映射 503，不落库。
	h.Embedder.SetEmbedFunc(func(ctx context.Context, texts []string) (app.EmbedResult, error) {
		return app.EmbedResult{}, errors.New("unexpected embedder failure")
	})
	res = catalogPostIngest(c, cred, failUpdate)
	res.ExpectProblem(t, 503, "service.unavailable")

	// 新项目嵌入失败：不创建项目/文件/版本/向量。
	failCreate := catalogManifest(t, "失败新项目", "新项目摘要", []string{}, []map[string]any{
		catalogFile("x.md", "X 文档", "L1"),
	})
	res = catalogPostIngest(c, cred, failCreate)
	res.ExpectProblem(t, 503, "service.unavailable")
	if p := h.catalogProjectByKey(conn.ConnectorID, "失败新项目"); p != nil {
		t.Errorf("embedding failure must not create project")
	}
	if n := h.catalogCount(`SELECT count(*) FROM files WHERE path = 'x.md'`); n != 0 {
		t.Errorf("embedding failure must not create files; count=%d", n)
	}
	if h.catalogCount(`SELECT count(*) FROM file_versions`) != versionsBefore {
		t.Errorf("new-project embedding failure changed versions")
	}
	if h.catalogCount(`SELECT count(*) FROM project_embeddings`) != projectEmbBefore || h.catalogCount(`SELECT count(*) FROM project_meta_embeddings`) != projectMetaEmbBefore ||
		h.catalogCount(`SELECT count(*) FROM file_embeddings`) != summaryEmbBefore || h.catalogCount(`SELECT count(*) FROM file_meta_embeddings`) != metaEmbBefore {
		t.Errorf("new-project embedding failure changed embedding tables")
	}

	// 恢复 embedder 后可正常更新（证明未残留部分状态）。
	h.Advance(time.Second)
	h.Embedder.SetEmbedFunc(func(ctx context.Context, texts []string) (app.EmbedResult, error) {
		vecs := make([][]float32, len(texts))
		for i := range vecs {
			vecs[i] = []float32{0, 1, 0, 0}
		}
		return app.EmbedResult{ModelID: "batch-model", ModelVersion: "v1", Dimension: 4, Vectors: vecs}, nil
	})
	catalogMustIngest(t, c, cred, failUpdate, "updated")
	if cur := h.catalogProjectByKey(conn.ConnectorID, "批量项目"); cur.Summary != "失败的新摘要" || !cur.UpdatedAt.After(t0) {
		t.Errorf("recovery update failed: %+v", cur)
	}
	// 当前快照的 2 个项目向量与 2 个文件向量刷新为恢复后的 [0,1,0,0]；68 个移除文件保留旧向量。
	if row := h.catalogProjectEmbedding(proj.ProjectID); row == nil || row.Text != "[0,1,0,0]" || row.UpdatedAt.Equal(projSummaryEmbBefore.UpdatedAt) {
		t.Errorf("recovery project summary embedding unexpected: %+v", row)
	}
	if row := h.catalogProjectMetaEmbedding(proj.ProjectID); row == nil || row.Text != "[0,1,0,0]" || row.UpdatedAt.Equal(projMetaEmbBefore.UpdatedAt) {
		t.Errorf("recovery project meta embedding unexpected: %+v", row)
	}
	if row := h.catalogFileEmbedding(file0.FileID); row == nil || row.Text != "[0,1,0,0]" {
		t.Errorf("recovery file0 summary embedding unexpected: %+v", row)
	}
	if row := h.catalogFileMetaEmbedding(file0.FileID); row == nil || row.Text != "[0,1,0,0]" {
		t.Errorf("recovery file0 meta embedding unexpected: %+v", row)
	}
	newFile := h.catalogFileByPath(proj.ProjectID, "dir/new.md")
	if newFile == nil {
		t.Fatalf("recovery new file not created")
	}
	if row := h.catalogFileEmbedding(newFile.FileID); row == nil || row.Text != "[0,1,0,0]" {
		t.Errorf("recovery new file summary embedding unexpected: %+v", row)
	}
	if row := h.catalogFileMetaEmbedding(newFile.FileID); row == nil || row.Text != "[0,1,0,0]" {
		t.Errorf("recovery new file meta embedding unexpected: %+v", row)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_embeddings`); n != 71 {
		t.Errorf("recovery file summary embeddings=%d want 71 (70 old + 1 new, removed retained)", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_meta_embeddings`); n != 71 {
		t.Errorf("recovery file meta embeddings=%d want 71 (70 old + 1 new, removed retained)", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM project_embeddings`); n != 1 {
		t.Errorf("recovery project summary embeddings=%d want 1", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM project_meta_embeddings`); n != 1 {
		t.Errorf("recovery project meta embeddings=%d want 1", n)
	}
}

// TestIngestEmbeddingSplitTextsAndTables 验证 接入写入：
// 文本顺序固定为 [项目摘要, 项目元数据, 各文件摘要..., 各文件路径...]；4 类嵌入表分别落
// 摘要/元数据向量且按文本位置正确映射；移除文件保留旧向量；重接入（模型升级）后每表仅
// 当前模型一行（旧模型行先删）。
func TestIngestEmbeddingSplitTextsAndTables(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	conn, cred := h.SeedConnector(alice.UserID)
	c := h.UserClient("alice")
	t0 := h.Now()

	// helper：按批内位置返回可区分的整数向量（base 为每批起始编号），便于断言文本→表→向量映射。
	installEmbedder := func(modelVersion string, start int) {
		base := start
		h.Embedder.SetEmbedFunc(func(ctx context.Context, texts []string) (app.EmbedResult, error) {
			vecs := make([][]float32, len(texts))
			for i := range texts {
				vecs[i] = []float32{float32(base + i + 1), 0, 0, 0}
			}
			base += len(texts)
			return app.EmbedResult{ModelID: "split-model", ModelVersion: modelVersion, Dimension: 4, Vectors: vecs}, nil
		})
	}
	assertEmbedding := func(label string, row *catalogEmbeddingRow, wantText, wantVersion string, wantAt time.Time) {
		t.Helper()
		if row == nil {
			t.Errorf("%s embedding missing", label)
			return
		}
		if row.Text != wantText {
			t.Errorf("%s embedding=%s want %s", label, row.Text, wantText)
		}
		if row.ModelID != "split-model" || row.ModelVersion != wantVersion || row.Dimension != 4 || !row.UpdatedAt.Equal(wantAt) {
			t.Errorf("%s embedding metadata=%s/%s/%d at=%v want split-model/%s/4 at=%v", label, row.ModelID, row.ModelVersion, row.Dimension, row.UpdatedAt, wantVersion, wantAt)
		}
	}

	// ---- 首次接入：v1；提交顺序 b.md 在 a.md 前、标签乱序；Canonical.Files 按 path 排序为 a.md、b.md ----
	installEmbedder("v1", 0)
	m1 := catalogManifest(t, "元数据项目", "项目摘要正文", []string{"标签B", "标签A"}, []map[string]any{
		catalogFile("b.md", "B 摘要", "L1"),
		catalogFile("a.md", "A 摘要", "L1"),
	})
	r1 := catalogMustIngest(t, c, cred, m1, "created")
	proj := h.catalogProjectByKey(conn.ConnectorID, "元数据项目")
	if proj == nil || proj.ProjectID != r1.ProjectID {
		t.Fatalf("project not created: %+v", proj)
	}
	fA := h.catalogFileByPath(proj.ProjectID, "a.md")
	fB := h.catalogFileByPath(proj.ProjectID, "b.md")
	if fA == nil || fB == nil {
		t.Fatalf("files not created: a=%v b=%v", fA, fB)
	}

	// 一次 EmbedBatched，顺序固定：项目摘要 → 项目元数据 → 文件摘要（a,b）→ 文件路径（a,b）。
	wantTexts1 := []string{
		"项目摘要正文",
		"元数据项目\n标签A 标签B",
		"A 摘要", "B 摘要",
		"a.md", "b.md",
	}
	if h.Embedder.CallCount() != 1 || fmt.Sprint(h.Embedder.LastTexts) != fmt.Sprint(wantTexts1) {
		t.Errorf("embedding calls=%d texts=%q want 1 call %q", h.Embedder.CallCount(), h.Embedder.LastTexts, wantTexts1)
	}
	assertEmbedding("project summary", h.catalogProjectEmbedding(proj.ProjectID), "[1,0,0,0]", "v1", t0)
	assertEmbedding("project meta", h.catalogProjectMetaEmbedding(proj.ProjectID), "[2,0,0,0]", "v1", t0)
	assertEmbedding("file a summary", h.catalogFileEmbedding(fA.FileID), "[3,0,0,0]", "v1", t0)
	assertEmbedding("file b summary", h.catalogFileEmbedding(fB.FileID), "[4,0,0,0]", "v1", t0)
	assertEmbedding("file a meta", h.catalogFileMetaEmbedding(fA.FileID), "[5,0,0,0]", "v1", t0)
	assertEmbedding("file b meta", h.catalogFileMetaEmbedding(fB.FileID), "[6,0,0,0]", "v1", t0)

	// ---- 重新接入（模型升级到 v2）：项目摘要/标签变化、a.md 摘要变化、移除 b.md、新增 c.md ----
	h.Advance(2 * time.Second)
	t1 := h.Now()
	installEmbedder("v2", 10)
	m2 := catalogManifest(t, "元数据项目", "新项目摘要", []string{"标签C"}, []map[string]any{
		catalogFile("c.md", "C 摘要", "L1"),
		catalogFile("a.md", "A 摘要 v2", "L1"),
	})
	catalogMustIngest(t, c, cred, m2, "updated")
	wantTexts2 := []string{
		"新项目摘要",
		"元数据项目\n标签C",
		"A 摘要 v2", "C 摘要",
		"a.md", "c.md",
	}
	if h.Embedder.CallCount() != 2 || fmt.Sprint(h.Embedder.LastTexts) != fmt.Sprint(wantTexts2) {
		t.Errorf("re-ingest calls=%d texts=%q want 2 calls %q", h.Embedder.CallCount(), h.Embedder.LastTexts, wantTexts2)
	}
	fC := h.catalogFileByPath(proj.ProjectID, "c.md")
	if fC == nil {
		t.Fatalf("c.md not created")
	}

	// 项目与当前快照文件：每表仅当前模型 v2 一行（旧 v1 行已删除）。
	assertEmbedding("project summary v2", h.catalogProjectEmbedding(proj.ProjectID), "[11,0,0,0]", "v2", t1)
	assertEmbedding("project meta v2", h.catalogProjectMetaEmbedding(proj.ProjectID), "[12,0,0,0]", "v2", t1)
	assertEmbedding("file a summary v2", h.catalogFileEmbedding(fA.FileID), "[13,0,0,0]", "v2", t1)
	assertEmbedding("file c summary v2", h.catalogFileEmbedding(fC.FileID), "[14,0,0,0]", "v2", t1)
	assertEmbedding("file a meta v2", h.catalogFileMetaEmbedding(fA.FileID), "[15,0,0,0]", "v2", t1)
	assertEmbedding("file c meta v2", h.catalogFileMetaEmbedding(fC.FileID), "[16,0,0,0]", "v2", t1)

	// 移除文件 b.md：present=false，保留 v1 的摘要与元数据向量。
	fBAfter := h.catalogFileByPath(proj.ProjectID, "b.md")
	if fBAfter == nil || fBAfter.Present {
		t.Errorf("removed b.md must stay present=false: %+v", fBAfter)
	}
	assertEmbedding("removed b summary", h.catalogFileEmbedding(fB.FileID), "[4,0,0,0]", "v1", t0)
	assertEmbedding("removed b meta", h.catalogFileMetaEmbedding(fB.FileID), "[6,0,0,0]", "v1", t0)

	// 每表当前模型一行语义：项目表各 1 行且无旧模型；文件表 a/c 各 1 行 v2（无 v1），b 保留 1 行 v1。
	if n := h.catalogCount(`SELECT count(*) FROM project_embeddings WHERE project_id = $1`, proj.ProjectID); n != 1 {
		t.Errorf("project_embeddings=%d want 1", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM project_embeddings WHERE project_id = $1 AND model_version <> 'v2'`, proj.ProjectID); n != 0 {
		t.Errorf("project_embeddings non-current=%d want 0", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM project_meta_embeddings WHERE project_id = $1`, proj.ProjectID); n != 1 {
		t.Errorf("project_meta_embeddings=%d want 1", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM project_meta_embeddings WHERE project_id = $1 AND model_version <> 'v2'`, proj.ProjectID); n != 0 {
		t.Errorf("project_meta_embeddings non-current=%d want 0", n)
	}
	for _, fileID := range []uuid.UUID{fA.FileID, fC.FileID} {
		if n := h.catalogCount(`SELECT count(*) FROM file_embeddings WHERE file_id = $1`, fileID); n != 1 {
			t.Errorf("file_embeddings file=%s count=%d want 1", fileID, n)
		}
		if n := h.catalogCount(`SELECT count(*) FROM file_embeddings WHERE file_id = $1 AND model_version <> 'v2'`, fileID); n != 0 {
			t.Errorf("file_embeddings file=%s non-current=%d want 0", fileID, n)
		}
		if n := h.catalogCount(`SELECT count(*) FROM file_meta_embeddings WHERE file_id = $1`, fileID); n != 1 {
			t.Errorf("file_meta_embeddings file=%s count=%d want 1", fileID, n)
		}
		if n := h.catalogCount(`SELECT count(*) FROM file_meta_embeddings WHERE file_id = $1 AND model_version <> 'v2'`, fileID); n != 0 {
			t.Errorf("file_meta_embeddings file=%s non-current=%d want 0", fileID, n)
		}
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_embeddings`); n != 3 {
		t.Errorf("file_embeddings total=%d want 3 (a/c v2 + removed b v1)", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_meta_embeddings`); n != 3 {
		t.Errorf("file_meta_embeddings total=%d want 3 (a/c v2 + removed b v1)", n)
	}
}

func TestIngestAdvisoryLockConflict(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	conn, cred := h.SeedConnector(alice.UserID)
	c := h.UserClient("alice")
	m := catalogManifest(t, "并发项目", "并发摘要", []string{}, []map[string]any{
		catalogFile("a.md", "A 文档", "L1"),
	})

	// 在另一连接/事务中持有同一项目的 advisory xact lock，模拟同项目接入处理中。
	ctx := context.Background()
	tx, err := h.Pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin lock tx: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	key := ingest.AdvisoryLockKey(conn.ConnectorID, "并发项目")
	var held bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, key).Scan(&held); err != nil || !held {
		t.Fatalf("acquire test advisory lock: held=%v err=%v", held, err)
	}

	res := catalogPostIngest(c, cred, m)
	res.ExpectProblem(t, 409, "connector.conflict")
	if p := h.catalogProjectByKey(conn.ConnectorID, "并发项目"); p != nil {
		t.Errorf("conflicting ingest must not create project")
	}
	audits := h.catalogIngestAudits()
	if !catalogHasAudit(audits, "deny", "connector.conflict", "并发项目") {
		t.Errorf("conflict audit unexpected: %+v", audits)
	}

	// 释放锁后可正常创建。
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("release lock: %v", err)
	}
	catalogMustIngest(t, c, cred, m, "created")

	// 不同项目可并行（不同锁键）。
	if ingest.AdvisoryLockKey(conn.ConnectorID, "并发项目") == ingest.AdvisoryLockKey(conn.ConnectorID, "另一个项目") {
		t.Errorf("advisory lock keys must differ for different project names")
	}
}

func TestIngestAuthAndCredentialCombinations(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	_, cred := h.SeedConnector(alice.UserID)
	otherUser := h.SeedUser("bob", "Bob")
	otherConn, otherCred := h.SeedConnector(otherUser.UserID)
	aliceC := h.UserClient("alice")
	anon := h.NewClient()
	m := catalogManifest(t, "认证项目", "认证摘要", []string{}, []map[string]any{
		catalogFile("a.md", "A 文档", "L1"),
	})

	// 缺连接器凭据 → 401 connector.credential_invalid（即使同时缺用户凭据，先校验连接器）。
	res := anon.PostJSON("/api/v1/connector/ingest", m)
	res.ExpectProblem(t, 401, "connector.credential_invalid")

	// 错误连接器凭据 → 401 connector.credential_invalid。
	res = catalogPostIngest(anon, "fsc_wrong", m)
	res.ExpectProblem(t, 401, "connector.credential_invalid")

	// 连接器凭据有效但缺用户凭据 → 401 auth.login_required。
	res = catalogPostIngest(anon, cred, m)
	res.ExpectProblem(t, 401, "auth.login_required")

	// 用户凭据无效 → 401 auth.token_invalid。
	res = anon.PostJSONHeaders("/api/v1/connector/ingest", m, map[string]string{
		catalogConnectorHeader: cred,
		"Authorization":        "Bearer invalid-token",
	})
	res.ExpectProblem(t, 401, "auth.token_invalid")

	// 合法组合：任意用户 + 任意有效连接器凭据均可接入新项目（owner = 用户）。
	r := catalogMustIngest(t, aliceC, otherCred, m, "created")
	proj := h.catalogProjectByKey(otherConn.ConnectorID, "认证项目")
	if proj == nil || proj.ProjectID != r.ProjectID || proj.OwnerID != alice.UserID {
		t.Errorf("ingest with another user's connector credential: project=%+v", proj)
	}

	// 请求 ID 回显并写入审计。
	rid := "req-catalog-ingest-1"
	m2 := catalogManifest(t, "认证项目", "认证摘要2", []string{}, []map[string]any{
		catalogFile("a.md", "A 文档", "L1"),
	})
	res = aliceC.PostJSONHeaders("/api/v1/connector/ingest", m2, map[string]string{
		catalogConnectorHeader: otherCred,
		"X-Request-Id":         rid,
	})
	res.ExpectStatus(t, 200)
	if got := res.Header.Get("X-Request-Id"); got != rid {
		t.Errorf("X-Request-Id=%q want %q", got, rid)
	}
	foundRID := false
	for _, a := range h.catalogIngestAudits() {
		if a.RequestID == rid && a.Decision == "allow" && a.Reason == "updated" {
			foundRID = true
		}
	}
	if !foundRID {
		t.Errorf("audit with request_id=%q not found; got %+v", rid, h.catalogIngestAudits())
	}

	// 停用用户即使凭据仍有效也失败（requireUser 403 auth.account_disabled）。
	h.Pool.Exec(context.Background(), `UPDATE users SET enabled = false WHERE user_id = $1`, alice.UserID)
	res = catalogPostIngest(aliceC, otherCred, m2)
	res.ExpectProblem(t, 403, "auth.account_disabled")
}

// 确保 model 包在测试中被引用（用于后续断言扩展）。
var _ = model.ClassificationL1

// TestIngestConcurrentSameSnapshot 验证同一快照并发提交：一个成功创建，其余得到
// unchanged 或 409 connector.conflict（设计 3.3），不产生重复项目/版本/向量；冲突后
// 重试得到 unchanged。
func TestIngestConcurrentSameSnapshot(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice")
	conn, cred := h.SeedConnector(alice.UserID)
	c1 := h.UserClient("alice")
	c2 := h.UserClient("alice")
	m := catalogManifest(t, "并发快照项目", "并发摘要", []string{"t"}, []map[string]any{
		catalogFile("a.md", "A 文档", "L1"),
		catalogFile("b.md", "B 文档", "L2"),
	})

	type outcome struct {
		status int
		body   string
	}
	results := make([]outcome, 2)
	var wg sync.WaitGroup
	for i, c := range []*Client{c1, c2} {
		wg.Add(1)
		go func(i int, c *Client) {
			defer wg.Done()
			res := catalogPostIngest(c, cred, m)
			results[i] = outcome{status: res.Status, body: res.Text()}
		}(i, c)
	}
	wg.Wait()

	created, unchanged, conflict := 0, 0, 0
	for _, r := range results {
		switch r.status {
		case 200:
			switch {
			case strings.Contains(r.body, `"status":"created"`):
				created++
			case strings.Contains(r.body, `"status":"unchanged"`):
				unchanged++
			default:
				t.Errorf("unexpected 200 ingest body: %s", r.body)
			}
		case 409:
			if !strings.Contains(r.body, "connector.conflict") {
				t.Errorf("unexpected 409 body: %s", r.body)
			}
			conflict++
		default:
			t.Errorf("unexpected ingest status %d body=%s", r.status, r.body)
		}
	}
	if created != 1 {
		t.Errorf("created=%d want exactly 1", created)
	}
	if unchanged+conflict != 1 {
		t.Errorf("unchanged=%d conflict=%d want exactly one of them", unchanged, conflict)
	}

	// 最终只应有一个项目、两个文件、两个版本与 6 条向量（项目摘要/元数据 + 2 文件摘要/路径）。
	proj := h.catalogProjectByKey(conn.ConnectorID, "并发快照项目")
	if proj == nil {
		t.Fatalf("project not created")
	}
	if n := h.catalogCount(`SELECT count(*) FROM projects WHERE connector_id = $1 AND project_name = $2`, conn.ConnectorID, "并发快照项目"); n != 1 {
		t.Errorf("projects=%d want 1", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_versions WHERE file_id IN (SELECT file_id FROM files WHERE project_id = $1)`, proj.ProjectID); n != 2 {
		t.Errorf("file_versions=%d want 2", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM project_embeddings WHERE project_id = $1`, proj.ProjectID); n != 1 {
		t.Errorf("project_embeddings=%d want 1", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM project_meta_embeddings WHERE project_id = $1`, proj.ProjectID); n != 1 {
		t.Errorf("project_meta_embeddings=%d want 1", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_embeddings WHERE file_id IN (SELECT file_id FROM files WHERE project_id = $1)`, proj.ProjectID); n != 2 {
		t.Errorf("file_embeddings=%d want 2", n)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_meta_embeddings WHERE file_id IN (SELECT file_id FROM files WHERE project_id = $1)`, proj.ProjectID); n != 2 {
		t.Errorf("file_meta_embeddings=%d want 2", n)
	}
	if h.Embedder.CallCount() != 1 {
		t.Errorf("embedder calls=%d want 1 (only the created request embeds)", h.Embedder.CallCount())
	}

	// 审计：created allow 1 条；unchanged/conflict 与结果一致。
	allowCreated, allowUnchanged, denyConflict := 0, 0, 0
	for _, a := range h.catalogIngestAudits() {
		switch {
		case a.Decision == "allow" && a.Reason == "created":
			allowCreated++
		case a.Decision == "allow" && a.Reason == "unchanged":
			allowUnchanged++
		case a.Decision == "deny" && a.Reason == "connector.conflict":
			denyConflict++
		}
	}
	if allowCreated != 1 || allowUnchanged != unchanged || denyConflict != conflict {
		t.Errorf("audit counts created=%d unchanged=%d conflict=%d want 1/%d/%d", allowCreated, allowUnchanged, denyConflict, unchanged, conflict)
	}

	// 冲突/unchanged 之后重试：得到 unchanged，不产生新版本。
	res := catalogPostIngest(c1, cred, m)
	res.ExpectStatus(t, 200)
	var out ingest.Result
	res.Decode(t, &out)
	if out.Status != "unchanged" || out.ProjectID != proj.ProjectID {
		t.Errorf("retry result=%+v want unchanged same project", out)
	}
	if n := h.catalogCount(`SELECT count(*) FROM file_versions`); n != 2 {
		t.Errorf("retry must not add versions; count=%d", n)
	}
	if h.Embedder.CallCount() != 1 {
		t.Errorf("retry must not re-embed; calls=%d", h.Embedder.CallCount())
	}
}
