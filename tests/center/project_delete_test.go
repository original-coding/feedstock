package center

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/model"
)

// 本文件覆盖 POST /projects/delete：仅 owner/admin 可删除中心目录与检索索引；
// 不删除连接器原始数据；清理文件/版本/向量/授权/ticket 但保留审计；删除后身份可重新接入。

func projectDeleteCount(t *testing.T, h *Harness, query string, args ...any) int {
	t.Helper()
	var n int
	if err := h.Pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count query failed (%s): %v", query, err)
	}
	return n
}

// TestProjectDeleteAuthorizationAndCleanup 覆盖删除权限矩阵、清理范围、审计保留与身份释放。
func TestProjectDeleteAuthorizationAndCleanup(t *testing.T) {
	h := NewHarness(t)
	alice := h.SeedUser("alice", "Alice") // 项目所有者
	bob := h.SeedUser("bob", "Bob")       // 项目级 manage_grants
	carol := h.SeedUser("carol", "Carol") // 无授权普通用户
	_ = h.SeedAdmin("admin2", "Admin Two")

	conn, _ := h.SeedConnector(alice.UserID)
	aliceC := h.UserClient("alice")
	bobC := h.UserClient("bob")
	carolC := h.UserClient("carol")
	adminC := h.UserClient("admin2")

	project := h.SeedProject(SeedProjectSpec{
		ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "可删除项目",
		Summary: "可删除项目摘要", Tags: []string{"delete"}, Discoverability: "public",
	})
	f1 := h.SeedFile(SeedFileSpec{ProjectID: project.ProjectID, Path: "a.md", Summary: "A", Classification: "L1"})
	f2 := h.SeedFile(SeedFileSpec{ProjectID: project.ProjectID, Path: "b.md", Summary: "B", Classification: "L2"})
	other := h.SeedProject(SeedProjectSpec{
		ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "保留项目",
		Summary: "保留项目摘要", Discoverability: "public",
	})
	hidden := h.SeedProject(SeedProjectSpec{
		ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "隐藏项目",
		Summary: "隐藏项目摘要", Discoverability: "hidden",
	})
	h.SeedFile(SeedFileSpec{ProjectID: hidden.ProjectID, Path: "hidden.md", Classification: "L1"})

	// 项目级 manage_grants（bob）仍不含删除权。
	h.SeedGrant(SeedGrantSpec{SubjectID: bob.UserID, Action: model.ActionManageGrants, State: model.GrantStateActive,
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: project.ProjectID}}})

	// 仅覆盖本项目的授权（删除后应整体消失）。
	h.SeedGrant(SeedGrantSpec{SubjectID: carol.UserID, Action: model.ActionView, State: model.GrantStateActive,
		Resources: []SeedGrantResourceSpec{
			{Type: "file", ProjectID: project.ProjectID, FileID: &f1.FileID},
			{Type: "file", ProjectID: project.ProjectID, FileID: &f2.FileID},
		}})
	// pending 申请（仅本项目）同样清理。
	h.SeedGrant(SeedGrantSpec{SubjectID: carol.UserID, Action: model.ActionView, State: model.GrantStatePending,
		Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: project.ProjectID}}})
	// 跨项目授权：只移除本项目资源，保留另一项目资源与授权本身。
	multi := h.SeedGrant(SeedGrantSpec{SubjectID: carol.UserID, Action: model.ActionView, State: model.GrantStateActive,
		Resources: []SeedGrantResourceSpec{
			{Type: "project", ProjectID: project.ProjectID},
			{Type: "project", ProjectID: other.ProjectID},
		}})

	// 历史版本、四类向量、ticket：验证删除时的级联/清理。
	now := h.Now()
	if _, err := h.Pool.Exec(context.Background(), `
INSERT INTO file_versions (version_id, file_id, content_hash, summary, created_at)
VALUES ($1, $2, $3, 'v1', $4)`, uuid.New(), f1.FileID, f1.ContentHash, now); err != nil {
		t.Fatalf("seed file version: %v", err)
	}
	for _, stmt := range []string{
		`INSERT INTO project_embeddings (project_id, model_id, model_version, dimension, embedding, updated_at)
		 VALUES ($1, 'm', 'v', 2, '[0.1,0.2]', $2)`,
		`INSERT INTO project_meta_embeddings (project_id, model_id, model_version, dimension, embedding, updated_at)
		 VALUES ($1, 'm', 'v', 2, '[0.1,0.2]', $2)`,
	} {
		if _, err := h.Pool.Exec(context.Background(), stmt, project.ProjectID, now); err != nil {
			t.Fatalf("seed project embedding: %v", err)
		}
	}
	for _, stmt := range []string{
		`INSERT INTO file_embeddings (file_id, model_id, model_version, dimension, embedding, updated_at)
		 VALUES ($1, 'm', 'v', 2, '[0.1,0.2]', $2)`,
		`INSERT INTO file_meta_embeddings (file_id, model_id, model_version, dimension, embedding, updated_at)
		 VALUES ($1, 'm', 'v', 2, '[0.1,0.2]', $2)`,
	} {
		if _, err := h.Pool.Exec(context.Background(), stmt, f1.FileID, now); err != nil {
			t.Fatalf("seed file embedding: %v", err)
		}
	}
	if _, err := h.Pool.Exec(context.Background(), `
INSERT INTO tickets (ticket_id, ticket_hash, user_id, connector_id, file_id, file_hash, action, created_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, 'fetch_raw', $7, $8)`,
		uuid.New(), "hash-"+uuid.NewString(), alice.UserID, conn.ConnectorID, f1.FileID, f1.ContentHash, now, now.AddDate(0, 0, 1)); err != nil {
		t.Fatalf("seed ticket: %v", err)
	}

	// ---- 权限：管理者、无授权用户、隐藏项目不可见者均不能删除 ----
	deleteURL := "/api/v1/projects/delete?project_id=" + project.ProjectID.String()
	res := bobC.Post(deleteURL)
	res.ExpectProblem(t, http.StatusForbidden, "access.denied")
	res = carolC.Post(deleteURL)
	res.ExpectProblem(t, http.StatusForbidden, "access.denied")

	hiddenURL := "/api/v1/projects/delete?project_id=" + hidden.ProjectID.String()
	res = carolC.Post(hiddenURL)
	res.ExpectProblem(t, http.StatusNotFound, "resource.not_found")

	// 失败请求不得清理任何数据。
	if n := projectDeleteCount(t, h, `SELECT count(*) FROM projects WHERE project_id = $1`, project.ProjectID); n != 1 {
		t.Fatalf("failed delete removed project: %d", n)
	}
	if n := projectDeleteCount(t, h, `SELECT count(*) FROM files WHERE project_id = $1`, project.ProjectID); n != 2 {
		t.Fatalf("failed delete removed files: %d", n)
	}
	if n := projectDeleteCount(t, h, `SELECT count(*) FROM tickets WHERE file_id = $1`, f1.FileID); n != 1 {
		t.Fatalf("failed delete removed ticket: %d", n)
	}

	// 无授权普通用户请求隐藏项目删除：404 且不泄露存在性。
	res = carolC.Post("/api/v1/projects/delete?project_id=" + uuid.NewString())
	res.ExpectProblem(t, http.StatusNotFound, "resource.not_found")

	// ---- 失败尝试已写 deny 审计 ----
	denyEvents := h.AuditEvents(audit.ActionProjectDelete)
	if len(denyEvents) < 3 {
		t.Fatalf("want at least 3 deny audit events, got %d", len(denyEvents))
	}

	// ---- owner 删除：204 ----
	res = aliceC.Post(deleteURL)
	res.ExpectStatus(t, http.StatusNoContent)

	// 项目、文件、版本、四类向量、ticket 与关联授权全部清理。
	if n := projectDeleteCount(t, h, `SELECT count(*) FROM projects WHERE project_id = $1`, project.ProjectID); n != 0 {
		t.Errorf("project row remains: %d", n)
	}
	if n := projectDeleteCount(t, h, `SELECT count(*) FROM files WHERE project_id = $1`, project.ProjectID); n != 0 {
		t.Errorf("files remain: %d", n)
	}
	if n := projectDeleteCount(t, h, `SELECT count(*) FROM file_versions WHERE file_id = $1`, f1.FileID); n != 0 {
		t.Errorf("file versions remain: %d", n)
	}
	for _, q := range []string{
		`SELECT count(*) FROM project_embeddings WHERE project_id = $1`,
		`SELECT count(*) FROM project_meta_embeddings WHERE project_id = $1`,
	} {
		if n := projectDeleteCount(t, h, q, project.ProjectID); n != 0 {
			t.Errorf("project embeddings remain: %d", n)
		}
	}
	for _, q := range []string{
		`SELECT count(*) FROM file_embeddings WHERE file_id = $1`,
		`SELECT count(*) FROM file_meta_embeddings WHERE file_id = $1`,
	} {
		if n := projectDeleteCount(t, h, q, f1.FileID); n != 0 {
			t.Errorf("file embeddings remain: %d", n)
		}
	}
	if n := projectDeleteCount(t, h, `SELECT count(*) FROM tickets WHERE file_id = $1`, f1.FileID); n != 0 {
		t.Errorf("ticket remains: %d", n)
	}
	if n := projectDeleteCount(t, h, `SELECT count(*) FROM grant_resources WHERE project_id = $1`, project.ProjectID); n != 0 {
		t.Errorf("grant resources remain: %d", n)
	}

	// 仅项目授权与 pending 申请被删除；跨项目授权保留另一项目资源。
	if n := projectDeleteCount(t, h, `SELECT count(*) FROM grants WHERE grant_id = $1`, multi.GrantID); n != 1 {
		t.Errorf("cross-project grant removed: %d", n)
	}
	if n := projectDeleteCount(t, h, `SELECT count(*) FROM grant_resources WHERE grant_id = $1`, multi.GrantID); n != 1 {
		t.Errorf("cross-project grant resources: want 1, got %d", n)
	}

	// 另一项目仍完整；被删除项目不可再查询，检索也不再返回。
	if n := projectDeleteCount(t, h, `SELECT count(*) FROM projects WHERE project_id = $1`, other.ProjectID); n != 1 {
		t.Errorf("other project affected: %d", n)
	}
	res = aliceC.Post("/api/v1/projects/detail?project_id=" + project.ProjectID.String())
	res.ExpectProblem(t, http.StatusNotFound, "resource.not_found")
	searchRes := aliceC.Post("/api/v1/search?q=" + url.QueryEscape("可删除项目") + "&page=1&page_size=20")
	searchRes.ExpectStatus(t, http.StatusOK)
	if strings.Contains(searchRes.Text(), project.ProjectID.String()) {
		t.Errorf("deleted project still returned by search")
	}

	// 审计保留成功事件，且含项目/连接器定位。
	var allow *model.AuditEvent
	for _, ev := range h.AuditEvents(audit.ActionProjectDelete) {
		if ev.Decision == model.DecisionAllow && ev.Actor.ID == alice.UserID.String() && ev.Resource.ID == project.ProjectID.String() {
			e := ev
			allow = &e
			break
		}
	}
	if allow == nil {
		t.Fatalf("missing project.delete allow audit")
	}
	if allow.Resource.ProjectID != project.ProjectID.String() || allow.Resource.ConnectorID != conn.ConnectorID.String() {
		t.Errorf("project.delete audit resource=%+v", allow.Resource)
	}

	// 重复删除 → 404。
	res = aliceC.Post(deleteURL)
	res.ExpectProblem(t, http.StatusNotFound, "resource.not_found")

	// 删除释放“连接器 + 项目名”身份，可再次接入为新项目。
	recreated := h.SeedProject(SeedProjectSpec{
		ConnectorID: conn.ConnectorID, OwnerID: alice.UserID, Name: "可删除项目", Summary: "重新接入",
	})
	if recreated.ProjectID == project.ProjectID {
		t.Errorf("recreated project reused deleted project id")
	}

	// ---- 管理员可删除任意项目（含 hidden）----
	res = adminC.Post(hiddenURL)
	res.ExpectStatus(t, http.StatusNoContent)
	if n := projectDeleteCount(t, h, `SELECT count(*) FROM projects WHERE project_id = $1`, hidden.ProjectID); n != 0 {
		t.Errorf("admin delete left project row: %d", n)
	}
}
