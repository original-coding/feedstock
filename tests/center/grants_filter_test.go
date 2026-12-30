package center

import (
	"context"
	"net/http"
	"testing"
	"time"
)

// TestGrantListProjectFilterIncludesFileGrants 覆盖 POST /grants/list 的资源过滤语义：
//   - resource_type=project + resource_id=项目：包含项目级授权与该项目下的文件级授权；
//   - 仅 resource_id=项目（未指定 resource_type）：同样包含该项目下的文件级授权；
//   - resource_type=file + resource_id=文件：仅按文件资源 ID 匹配，不按所属项目；
//   - resource_type=file + resource_id=项目 / resource_type=project + resource_id=文件：空；
//   - 仅 resource_type（无 resource_id）保持原类型过滤；
//   - 过滤与调用方权限可见范围 AND，不扩大也不改变可见范围。
func TestGrantListProjectFilterIncludesFileGrants(t *testing.T) {
	w := grantNewWorld(t)
	h := w.h
	alice, bob, _, dave, eve := w.clients()

	// world 初始 seed 的 mgAlpha：carol 对 alpha 的有效项目级 manage_grants。
	var mgAlphaID string
	if err := h.Pool.QueryRow(context.Background(),
		`SELECT grant_id::text FROM grants
		 WHERE subject_type='user' AND subject_id=$1 AND action='manage_grants'
		   AND EXISTS (SELECT 1 FROM grant_resources gr WHERE gr.grant_id=grants.grant_id AND gr.resource_id=$2)`,
		w.carol.UserID, w.alpha.ProjectID).Scan(&mgAlphaID); err != nil {
		t.Fatalf("load mgAlpha: %v", err)
	}

	// 每次 +1s，保证 created_at 严格递增、列表倒序断言确定。
	h.Advance(time.Second)
	gProjAlpha := h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.bob.UserID, Action: "view", State: "pending",
		CreatedBy: w.alice.UserID, Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: w.alpha.ProjectID}}})
	h.Advance(time.Second)
	gFileAlpha := h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.bob.UserID, Action: "view", State: "pending",
		CreatedBy: w.alice.UserID, Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: w.alpha.ProjectID, FileID: &w.fL2.FileID}}})
	h.Advance(time.Second)
	gFileAlpha2 := h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.bob.UserID, Action: "view", State: "active",
		CreatedBy: w.alice.UserID, Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: w.alpha.ProjectID, FileID: &w.fL1.FileID}}})
	h.Advance(time.Second)
	gProjOther := h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.eve.UserID, Action: "view", State: "active",
		CreatedBy: w.carol.UserID, Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: w.other.ProjectID}}})
	h.Advance(time.Second)
	gFileVault := h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.bob.UserID, Action: "view", State: "pending",
		CreatedBy: w.alice.UserID, Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: w.vault.ProjectID, FileID: &w.fVault.FileID}}})
	h.Advance(time.Second)
	gProjUniform := h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.bob.UserID, Action: "view", State: "pending",
		CreatedBy: w.alice.UserID, Resources: []SeedGrantResourceSpec{{Type: "project", ProjectID: w.uniform.ProjectID}}})
	h.Advance(time.Second)
	gFileUniform := h.SeedGrant(SeedGrantSpec{SubjectType: "user", SubjectID: w.bob.UserID, Action: "view", State: "active",
		CreatedBy: w.alice.UserID, Resources: []SeedGrantResourceSpec{{Type: "file", ProjectID: w.uniform.ProjectID, FileID: &w.fUni.FileID}}})

	alphaProject := w.alpha.ProjectID.String()
	alphaFileFilter := "?resource_type=project&resource_id=" + alphaProject
	alphaProjectOnly := []string{
		gFileAlpha2.GrantID.String(), gFileAlpha.GrantID.String(), gProjAlpha.GrantID.String(), mgAlphaID,
	}

	cases := []struct {
		name  string
		query string
		want  []string
	}{
		// 核心：按项目筛选（project 类型）包含该项目内文件级授权 gFileAlpha/gFileAlpha2。
		{"project filter includes file grants", alphaFileFilter, alphaProjectOnly},
		// 未指定 resource_type，仅 resource_id=项目：同样按 resource_id OR project_id 匹配。
		{"resource_id project without type includes file grants", "?resource_id=" + alphaProject, alphaProjectOnly},
		// file 过滤只按 resource_id：项目 ID 不是文件 ID → 空。
		{"file filter on project id is empty", "?resource_type=file&resource_id=" + alphaProject, []string{}},
		// project 过滤只接受项目 ID：文件 ID 不会误匹配该文件授权。
		{"project filter on file id is empty", "?resource_type=project&resource_id=" + w.fL2.FileID.String(), []string{}},
		// file 过滤 + 文件 ID：仅匹配该文件级授权（不含同项目的项目级授权）。
		{"file filter matches only file grant", "?resource_type=file&resource_id=" + w.fL2.FileID.String(), []string{gFileAlpha.GrantID.String()}},
		{"resource_id file matches only file grant", "?resource_id=" + w.fL2.FileID.String(), []string{gFileAlpha.GrantID.String()}},
		// 其他项目：按项目筛选同样能命中该项目下的文件级授权。
		{"project filter uniform includes file grant", "?resource_type=project&resource_id=" + w.uniform.ProjectID.String(), []string{gFileUniform.GrantID.String(), gProjUniform.GrantID.String()}},
		{"project filter vault includes file grant", "?resource_type=project&resource_id=" + w.vault.ProjectID.String(), []string{gFileVault.GrantID.String()}},
		{"project filter other", "?resource_type=project&resource_id=" + w.other.ProjectID.String(), []string{gProjOther.GrantID.String()}},
		// 仅 resource_type（无 resource_id）仍按资源行类型过滤，不因项目归属扩大。
		{"resource_type project without id unchanged", "?resource_type=project", []string{gProjUniform.GrantID.String(), gProjOther.GrantID.String(), gProjAlpha.GrantID.String(), mgAlphaID}},
		{"resource_type file without id unchanged", "?resource_type=file", []string{gFileUniform.GrantID.String(), gFileVault.GrantID.String(), gFileAlpha2.GrantID.String(), gFileAlpha.GrantID.String()}},
		// 与 state AND：按项目筛选 + pending 只保留 alpha 内 pending 的项目/文件级授权。
		{"project filter combined with state", alphaFileFilter + "&state=pending", []string{gFileAlpha.GrantID.String(), gProjAlpha.GrantID.String()}},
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

	// 权限可见范围不变：bob 只看到作为受益人可见的 alpha 授权，看不到 mgAlpha（carol 的管理权）。
	bobAlpha := grantIDs(grantDecodeGrants(t, h.grantListGrants(bob, alphaFileFilter).ExpectStatus(t, http.StatusOK)))
	grantRequireIDs(t, bobAlpha, gFileAlpha2.GrantID.String(), gFileAlpha.GrantID.String(), gProjAlpha.GrantID.String())
	bobAlphaOnlyID := grantIDs(grantDecodeGrants(t, h.grantListGrants(bob, "?resource_id="+alphaProject).ExpectStatus(t, http.StatusOK)))
	grantRequireIDs(t, bobAlphaOnlyID, gFileAlpha2.GrantID.String(), gFileAlpha.GrantID.String(), gProjAlpha.GrantID.String())

	// 非 admin 过滤其他项目：bob 看不到 other（eve 的授权）；eve 过滤 alpha 也看不到任何授权。
	grantRequireIDs(t, grantIDs(grantDecodeGrants(t, h.grantListGrants(bob, "?resource_type=project&resource_id="+w.other.ProjectID.String()).ExpectStatus(t, http.StatusOK))))
	grantRequireIDs(t, grantIDs(grantDecodeGrants(t, h.grantListGrants(eve, alphaFileFilter).ExpectStatus(t, http.StatusOK))))
	grantRequireIDs(t, grantIDs(grantDecodeGrants(t, h.grantListGrants(eve, "?resource_type=file&resource_id="+w.fL1.FileID.String()).ExpectStatus(t, http.StatusOK))))

	// owner alice：按项目筛选命中 alpha 全部授权（含 carol 的管理权与文件级授权），不含其他项目。
	aliceAlpha := grantIDs(grantDecodeGrants(t, h.grantListGrants(alice, alphaFileFilter).ExpectStatus(t, http.StatusOK)))
	grantRequireIDs(t, aliceAlpha, gFileAlpha2.GrantID.String(), gFileAlpha.GrantID.String(), gProjAlpha.GrantID.String(), mgAlphaID)
}
