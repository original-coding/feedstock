package policy

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/model"
)

type fixture struct {
	owner  *model.User
	admin  *model.User
	normal *model.User
	member *model.User
	other  *model.User
	group  uuid.UUID
	proj   *model.Project
	file   *model.File
	pubL1  *model.File
	restL1 *model.File
	hidL1  *model.File
	hidL2  *model.File
	absent *model.File
}

func newFixture(projectDisc string) *fixture {
	ownerID := uuid.New()
	adminID := uuid.New()
	normalID := uuid.New()
	memberID := uuid.New()
	otherID := uuid.New()
	groupID := uuid.New()
	projID := uuid.New()
	mkUser := func(id uuid.UUID, admin bool) *model.User {
		return &model.User{UserID: id, Username: id.String()[:8], DisplayName: "u", IsAdmin: admin, Enabled: true}
	}
	proj := &model.Project{
		ProjectID:                projID,
		ConnectorID:              uuid.New(),
		ProjectName:              "p",
		OwnerID:                  ownerID,
		Summary:                  "s",
		ProjectMaxClassification: model.ClassificationL2,
		Discoverability:          projectDisc,
	}
	mkFile := func(discoverability, class string, present bool) *model.File {
		return &model.File{
			FileID:          uuid.New(),
			ProjectID:       projID,
			Path:            "f-" + class + "-" + discoverability,
			Summary:         "s",
			Classification:  class,
			Discoverability: discoverability,
			ContentHash:     "hash",
			Present:         present,
		}
	}
	return &fixture{
		owner:  mkUser(ownerID, false),
		admin:  mkUser(adminID, true),
		normal: mkUser(normalID, false),
		member: mkUser(memberID, false),
		other:  mkUser(otherID, false),
		group:  groupID,
		proj:   proj,
		file:   mkFile(model.DiscoverabilityPublic, model.ClassificationL2, true),
		pubL1:  mkFile(model.DiscoverabilityPublic, model.ClassificationL1, true),
		restL1: mkFile(model.DiscoverabilityRestricted, model.ClassificationL1, true),
		hidL1:  mkFile(model.DiscoverabilityHidden, model.ClassificationL1, true),
		hidL2:  mkFile(model.DiscoverabilityHidden, model.ClassificationL2, true),
		absent: mkFile(model.DiscoverabilityPublic, model.ClassificationL1, false),
	}
}

func grantOnFile(action string, subjType string, subjID uuid.UUID, project *model.Project, file *model.File, class string) Grant {
	fid := file.FileID
	return Grant{
		GrantID:     uuid.New(),
		SubjectType: subjType,
		SubjectID:   subjID,
		Action:      action,
		State:       model.GrantStateActive,
		Resources: []GrantResource{{
			ResourceType:   model.ResourceTypeFile,
			ResourceID:     fid,
			ProjectID:      project.ProjectID,
			FileID:         &fid,
			Classification: class,
		}},
	}
}

func grantOnProject(action string, subjType string, subjID uuid.UUID, project *model.Project, class string) Grant {
	return Grant{
		GrantID:     uuid.New(),
		SubjectType: subjType,
		SubjectID:   subjID,
		Action:      action,
		State:       model.GrantStateActive,
		Resources: []GrantResource{{
			ResourceType:   model.ResourceTypeProject,
			ResourceID:     project.ProjectID,
			ProjectID:      project.ProjectID,
			Classification: class,
		}},
	}
}

func TestCanSeeProject(t *testing.T) {
	for _, disc := range []string{model.DiscoverabilityPublic, model.DiscoverabilityRestricted, model.DiscoverabilityHidden} {
		f := newFixture(disc)
		fileGrant := &UserGrants{Active: []Grant{grantOnFile(model.ActionView, model.SubjectTypeUser, f.normal.UserID, f.proj, f.file, model.ClassificationL2)}}
		projGrant := &UserGrants{Active: []Grant{grantOnProject(model.ActionView, model.SubjectTypeUser, f.normal.UserID, f.proj, model.ClassificationL2)}}
		mgGrant := &UserGrants{Active: []Grant{grantOnProject(model.ActionManageGrants, model.SubjectTypeUser, f.normal.UserID, f.proj, model.ClassificationL2)}}
		empty := &UserGrants{}

		tests := []struct {
			name   string
			user   *model.User
			grants *UserGrants
			want   bool
		}{
			{"owner", f.owner, empty, true},
			{"admin", f.admin, empty, true},
			{"normal/no grant", f.normal, empty, disc == model.DiscoverabilityPublic},
			{"normal/file grant", f.normal, fileGrant, disc != model.DiscoverabilityHidden},
			{"normal/project grant", f.normal, projGrant, disc != model.DiscoverabilityHidden},
			{"normal/manage grant", f.normal, mgGrant, disc != model.DiscoverabilityHidden},
			{"nil user", nil, empty, false},
		}
		for _, tc := range tests {
			if got := CanSeeProject(tc.user, f.proj, tc.grants); got != tc.want {
				t.Errorf("discoverability=%s %s: CanSeeProject=%v want %v", disc, tc.name, got, tc.want)
			}
		}
	}
}

func TestCanSeeFileMatrix(t *testing.T) {
	// 文件 discoverability × 项目 discoverability × 调用者/授权。
	type row struct {
		name       string
		user       func(f *fixture) *model.User
		grants     func(f *fixture) *UserGrants
		projDisc   string
		fileDisc   string
		class      string
		present    bool
		wantSee    bool
		wantFetch  bool
		wantStatus string
	}

	empty := func(f *fixture) *UserGrants { return &UserGrants{} }
	adminFetchFile := func(f *fixture) *UserGrants {
		return &UserGrants{Active: []Grant{grantOnFile(model.ActionFetchRaw, model.SubjectTypeUser, f.admin.UserID, f.proj, f.file, model.ClassificationL2)}}
	}
	viewFile := func(f *fixture) *UserGrants {
		return &UserGrants{Active: []Grant{grantOnFile(model.ActionView, model.SubjectTypeUser, f.normal.UserID, f.proj, f.file, model.ClassificationL2)}}
	}
	fetchFile := func(f *fixture) *UserGrants {
		return &UserGrants{Active: []Grant{grantOnFile(model.ActionFetchRaw, model.SubjectTypeUser, f.normal.UserID, f.proj, f.file, model.ClassificationL2)}}
	}
	viewProj := func(f *fixture) *UserGrants {
		return &UserGrants{Active: []Grant{grantOnProject(model.ActionView, model.SubjectTypeUser, f.normal.UserID, f.proj, model.ClassificationL2)}}
	}
	fetchProj := func(f *fixture) *UserGrants {
		return &UserGrants{Active: []Grant{grantOnProject(model.ActionFetchRaw, model.SubjectTypeUser, f.normal.UserID, f.proj, model.ClassificationL2)}}
	}
	mgProj := func(f *fixture) *UserGrants {
		return &UserGrants{Active: []Grant{grantOnProject(model.ActionManageGrants, model.SubjectTypeUser, f.normal.UserID, f.proj, model.ClassificationL2)}}
	}
	pendingFetch := func(f *fixture) *UserGrants {
		g := grantOnFile(model.ActionFetchRaw, model.SubjectTypeUser, f.normal.UserID, f.proj, f.file, model.ClassificationL2)
		g.State = model.GrantStatePending
		return &UserGrants{Pending: []Grant{g}}
	}
	groupView := func(f *fixture) *UserGrants {
		return &UserGrants{Active: []Grant{grantOnFile(model.ActionView, model.SubjectTypeGroup, f.group, f.proj, f.file, model.ClassificationL2)}}
	}

	rows := []row{
		// owner：任意组合可见、可取、状态 owner
		{"owner public L2", func(f *fixture) *model.User { return f.owner }, empty, "public", "public", "L2", true, true, true, "owner"},
		{"owner restricted L1", func(f *fixture) *model.User { return f.owner }, empty, "restricted", "restricted", "L1", true, true, true, "owner"},
		{"owner hidden L2", func(f *fixture) *model.User { return f.owner }, empty, "hidden", "hidden", "L2", true, true, true, "owner"},
		{"owner hidden L1", func(f *fixture) *model.User { return f.owner }, empty, "hidden", "hidden", "L1", true, true, true, "owner"},
		// admin：描述符全可见；非 hidden 的可见 L1 可取；L2 无授权不可取；hidden 一律不可取（含 L1 与持授权）
		{"admin public L2", func(f *fixture) *model.User { return f.admin }, empty, "hidden", "public", "L2", true, true, false, "requestable"},
		{"admin hidden L1", func(f *fixture) *model.User { return f.admin }, empty, "hidden", "hidden", "L1", true, true, false, "requestable"},
		{"admin hidden L2 with fetch grant", func(f *fixture) *model.User { return f.admin }, adminFetchFile, "hidden", "hidden", "L2", true, true, false, "requestable"},
		{"admin hidden project public L1", func(f *fixture) *model.User { return f.admin }, empty, "hidden", "public", "L1", true, true, false, "requestable"},
		{"admin public project hidden L1 with fetch grant", func(f *fixture) *model.User { return f.admin }, adminFetchFile, "public", "hidden", "L1", true, true, false, "requestable"},
		// 普通用户 public/public
		{"normal public L1", func(f *fixture) *model.User { return f.normal }, empty, "public", "public", "L1", true, true, true, "direct"},
		{"normal public L2", func(f *fixture) *model.User { return f.normal }, empty, "public", "public", "L2", true, true, false, "requestable"},
		// public 项目 + restricted 文件：需要授权
		{"normal public project restricted file", func(f *fixture) *model.User { return f.normal }, empty, "public", "restricted", "L1", true, false, false, "requestable"},
		{"normal public project restricted file view", func(f *fixture) *model.User { return f.normal }, viewFile, "public", "restricted", "L1", true, true, true, "direct"},
		// restricted 项目 + public 文件：需要授权
		{"normal restricted project public file", func(f *fixture) *model.User { return f.normal }, empty, "restricted", "public", "L1", true, false, false, "requestable"},
		{"normal restricted project public file fetch grant", func(f *fixture) *model.User { return f.normal }, fetchFile, "restricted", "public", "L2", true, true, true, "granted"},
		// restricted 项目 + restricted 文件
		{"normal restricted project restricted L1 no grant", func(f *fixture) *model.User { return f.normal }, empty, "restricted", "restricted", "L1", true, false, false, "requestable"},
		{"normal restricted project restricted L1 view file", func(f *fixture) *model.User { return f.normal }, viewFile, "restricted", "restricted", "L1", true, true, true, "direct"},
		{"normal restricted project restricted L2 view file", func(f *fixture) *model.User { return f.normal }, viewFile, "restricted", "restricted", "L2", true, true, false, "requestable"},
		{"normal restricted project restricted L2 fetch file", func(f *fixture) *model.User { return f.normal }, fetchFile, "restricted", "restricted", "L2", true, true, true, "granted"},
		{"normal restricted project restricted L2 fetch project", func(f *fixture) *model.User { return f.normal }, fetchProj, "restricted", "restricted", "L2", true, true, true, "granted"},
		{"normal restricted project restricted L2 view project", func(f *fixture) *model.User { return f.normal }, viewProj, "restricted", "restricted", "L2", true, true, false, "requestable"},
		{"normal restricted project public L2 manage project", func(f *fixture) *model.User { return f.normal }, mgProj, "restricted", "public", "L2", true, true, false, "requestable"},
		{"normal restricted project public L1 manage project", func(f *fixture) *model.User { return f.normal }, mgProj, "restricted", "public", "L1", true, true, true, "direct"},
		// hidden 阻断非 owner（含 admin 与持有效授权者）；恢复可见后授权生效（另一行）；状态不得为 direct/granted
		{"normal hidden project L1 with fetch grant", func(f *fixture) *model.User { return f.normal }, fetchFile, "hidden", "public", "L1", true, false, false, "requestable"},
		{"normal public project hidden L2 with fetch grant", func(f *fixture) *model.User { return f.normal }, fetchFile, "public", "hidden", "L2", true, false, false, "requestable"},
		{"normal public project hidden L1 with grant", func(f *fixture) *model.User { return f.normal }, viewFile, "public", "hidden", "L1", true, false, false, "requestable"},
		// pending
		{"normal restricted L2 pending fetch", func(f *fixture) *model.User { return f.normal }, pendingFetch, "restricted", "restricted", "L2", true, false, false, "pending"},
		// absent（移出快照）
		{"owner absent", func(f *fixture) *model.User { return f.owner }, empty, "public", "public", "L1", false, false, false, "owner"},
		{"admin absent", func(f *fixture) *model.User { return f.admin }, empty, "public", "public", "L1", false, false, false, "requestable"},
		{"normal absent with fetch grant", func(f *fixture) *model.User { return f.normal }, fetchFile, "public", "public", "L1", false, false, false, "granted"},
		// 组成员授权
		{"group member view", func(f *fixture) *model.User { return f.member }, groupView, "restricted", "restricted", "L2", true, true, false, "requestable"},
		{"group grant is not returned for non-member", func(f *fixture) *model.User { return f.other }, empty, "restricted", "restricted", "L2", true, false, false, "requestable"},
	}

	for _, tc := range rows {
		f := newFixture(tc.projDisc)
		// 让授权资源命中当前 fixture 的 file：重建 grants 时传入的 f.file 已是新 UUID，
		// 所以用 tc.grants(f) 即可；同时需要让 fixture 文件与授权使用同一 file。
		file := f.file
		file.Classification = tc.class
		file.Discoverability = tc.fileDisc
		file.Present = tc.present
		f.proj.Discoverability = tc.projDisc
		// pendingFetch 等闭包基于 f.file；为保持 file 字段一致，重新赋值 f.file = file（同一指针）。
		user := tc.user(f)
		grants := tc.grants(f)

		if got := CanSeeFile(user, f.proj, file, grants); got != tc.wantSee {
			t.Errorf("%s: CanSeeFile=%v want %v", tc.name, got, tc.wantSee)
		}
		if got := CanFetchRaw(user, f.proj, file, grants); got != tc.wantFetch {
			t.Errorf("%s: CanFetchRaw=%v want %v", tc.name, got, tc.wantFetch)
		}
		if got := FileAccessStatus(user, f.proj, file, grants); got != tc.wantStatus {
			t.Errorf("%s: FileAccessStatus=%q want %q", tc.name, got, tc.wantStatus)
		}
	}
}

func TestFileAccessStatusOrdering(t *testing.T) {
	f := newFixture(model.DiscoverabilityRestricted)
	file := f.file
	file.Classification = model.ClassificationL1
	file.Discoverability = model.DiscoverabilityRestricted

	// L1 可见 + 同时有 pending fetch_raw：direct 优先于 pending。
	pending := grantOnFile(model.ActionFetchRaw, model.SubjectTypeUser, f.normal.UserID, f.proj, file, model.ClassificationL1)
	pending.State = model.GrantStatePending
	activeFetch := grantOnFile(model.ActionFetchRaw, model.SubjectTypeUser, f.normal.UserID, f.proj, file, model.ClassificationL2)
	ug := &UserGrants{Active: []Grant{activeFetch}, Pending: []Grant{pending}}

	if got := FileAccessStatus(f.normal, f.proj, file, ug); got != AccessDirect {
		t.Errorf("L1 visible with grants: status=%q want direct", got)
	}

	// L2 + active fetch_raw + pending：granted 优先于 pending。
	file.Classification = model.ClassificationL2
	if got := FileAccessStatus(f.normal, f.proj, file, ug); got != AccessGranted {
		t.Errorf("L2 active+pending: status=%q want granted", got)
	}

	// 仅 pending。
	if got := FileAccessStatus(f.normal, f.proj, file, &UserGrants{Pending: []Grant{pending}}); got != AccessPending {
		t.Errorf("L2 pending only: status=%q want pending", got)
	}
	// 无授权。
	if got := FileAccessStatus(f.normal, f.proj, file, &UserGrants{}); got != AccessRequestable {
		t.Errorf("L2 none: status=%q want requestable", got)
	}
	// owner 优先于一切。
	if got := FileAccessStatus(f.owner, f.proj, file, ug); got != AccessOwner {
		t.Errorf("owner: status=%q want owner", got)
	}
}

func TestAccessSummary(t *testing.T) {
	f := newFixture(model.DiscoverabilityPublic)
	l1 := *f.pubL1
	l2 := *f.file
	l2.Classification = model.ClassificationL2
	l1rest := *f.restL1

	tests := []struct {
		name   string
		user   *model.User
		files  []model.File
		grants *UserGrants
		want   string
	}{
		{"empty", f.normal, nil, &UserGrants{}, SummaryRequestable},
		{"all direct", f.normal, []model.File{l1}, &UserGrants{}, SummaryDirect},
		{"one direct one requestable", f.normal, []model.File{l1, l2}, &UserGrants{}, SummaryPartial},
		{"none accessible", f.normal, []model.File{l2}, &UserGrants{}, SummaryRequestable},
		{"owner all", f.owner, []model.File{l1, l2}, &UserGrants{}, SummaryDirect},
		{"granted counts accessible", f.normal, []model.File{l2}, &UserGrants{Active: []Grant{grantOnFile(model.ActionFetchRaw, model.SubjectTypeUser, f.normal.UserID, f.proj, &l2, model.ClassificationL2)}}, SummaryDirect},
		{"pending not accessible", f.normal, []model.File{l2}, &UserGrants{Pending: []Grant{func() Grant {
			g := grantOnFile(model.ActionFetchRaw, model.SubjectTypeUser, f.normal.UserID, f.proj, &l2, model.ClassificationL2)
			g.State = model.GrantStatePending
			return g
		}()}}, SummaryRequestable},
		{"restricted L1 visible via grant is direct", f.normal, []model.File{l1rest}, &UserGrants{Active: []Grant{grantOnFile(model.ActionView, model.SubjectTypeUser, f.normal.UserID, f.proj, &l1rest, model.ClassificationL1)}}, SummaryDirect},
		{"restricted L1 not visible", f.normal, []model.File{l1rest}, &UserGrants{}, SummaryRequestable},
		{"admin hidden L1 requestable", f.admin, []model.File{*f.hidL1}, &UserGrants{}, SummaryRequestable},
		{"admin hidden L2 with grant not accessible", f.admin, []model.File{*f.hidL2}, &UserGrants{Active: []Grant{grantOnFile(model.ActionFetchRaw, model.SubjectTypeUser, f.admin.UserID, f.proj, f.hidL2, model.ClassificationL2)}}, SummaryRequestable},
		{"owner hidden direct", f.owner, []model.File{*f.hidL1, *f.hidL2}, &UserGrants{}, SummaryDirect},
	}
	for _, tc := range tests {
		if got := AccessSummary(tc.user, f.proj, tc.files, tc.grants); got != tc.want {
			t.Errorf("%s: AccessSummary=%q want %q", tc.name, got, tc.want)
		}
	}
}

func TestManagementAndUpdate(t *testing.T) {
	f := newFixture(model.DiscoverabilityRestricted)
	file := f.file
	file.Classification = model.ClassificationL2
	f.proj.Discoverability = model.DiscoverabilityRestricted
	file.Discoverability = model.DiscoverabilityRestricted

	projMG := &UserGrants{Active: []Grant{grantOnProject(model.ActionManageGrants, model.SubjectTypeUser, f.normal.UserID, f.proj, model.ClassificationL2)}}
	fileMG := &UserGrants{Active: []Grant{grantOnFile(model.ActionManageGrants, model.SubjectTypeUser, f.normal.UserID, f.proj, file, model.ClassificationL2)}}
	viewOnly := &UserGrants{Active: []Grant{grantOnFile(model.ActionView, model.SubjectTypeUser, f.normal.UserID, f.proj, file, model.ClassificationL2)}}
	groupMG := &UserGrants{Active: []Grant{grantOnProject(model.ActionManageGrants, model.SubjectTypeGroup, f.group, f.proj, model.ClassificationL2)}}

	// 项目级 manage_grants：可管理项目/文件授权，可更新项目/文件内容，不可改 discoverability。
	if !CanManageProjectGrants(f.normal, f.proj, projMG) {
		t.Error("project manager should manage project grants")
	}
	if !CanManageFileGrants(f.normal, f.proj, file, projMG) {
		t.Error("project manager should manage file grants")
	}
	if !CanUpdateProject(f.normal, f.proj, projMG) {
		t.Error("project manager should update project")
	}
	if !CanUpdateFile(f.normal, f.proj, file, projMG) {
		t.Error("project manager should update file")
	}
	if CanChangeProjectDiscoverability(f.normal, f.proj) || CanChangeFileDiscoverability(f.normal, f.proj) {
		t.Error("manager must not change discoverability")
	}
	if !CanDeleteProject(f.owner, f.proj) || !CanDeleteProject(f.admin, f.proj) {
		t.Error("owner/admin should delete project")
	}
	if CanDeleteProject(f.normal, f.proj) {
		t.Error("project manager must not delete project")
	}
	// 文件级 manage_grants：不能管理项目级授权/更新项目/更新文件摘要；只能管理该文件授权。
	if CanManageProjectGrants(f.normal, f.proj, fileMG) {
		t.Error("file manager must not manage project grants")
	}
	if !CanManageFileGrants(f.normal, f.proj, file, fileMG) {
		t.Error("file manager should manage file grants")
	}
	if CanUpdateProject(f.normal, f.proj, fileMG) {
		t.Error("file manager must not update project")
	}
	if CanUpdateFile(f.normal, f.proj, file, fileMG) {
		t.Error("file manager must not update file summary; only project-level manage_grants may update content")
	}
	// 其他文件不被文件级管理权覆盖。
	otherFile := *f.pubL1
	otherFile.ProjectID = f.proj.ProjectID
	if CanManageFileGrants(f.normal, f.proj, &otherFile, fileMG) {
		t.Error("file manager must not manage other files")
	}
	// view 授权不产生管理权/更新权。
	if CanManageProjectGrants(f.normal, f.proj, viewOnly) || CanManageFileGrants(f.normal, f.proj, file, viewOnly) ||
		CanUpdateProject(f.normal, f.proj, viewOnly) || CanUpdateFile(f.normal, f.proj, file, viewOnly) {
		t.Error("view grant must not grant management/update")
	}
	// 组 manage_grants：成员在策略层获得管理权（另行限制不能转授）。
	if !CanManageProjectGrants(f.member, f.proj, groupMG) || !CanManageFileGrants(f.member, f.proj, file, groupMG) {
		t.Error("group member with manage_grants should manage grants")
	}
	// 非成员不会通过 LoadUserGrants 获得该组授权，因此以空授权评估。
	if CanManageProjectGrants(f.other, f.proj, nil) || CanManageFileGrants(f.other, f.proj, file, nil) {
		t.Error("non-member must not manage grants")
	}
	// owner/admin。
	for _, u := range []*model.User{f.owner, f.admin} {
		if !CanManageProjectGrants(u, f.proj, nil) || !CanManageFileGrants(u, f.proj, file, nil) ||
			!CanUpdateProject(u, f.proj, nil) || !CanUpdateFile(u, f.proj, file, nil) ||
			!CanChangeProjectDiscoverability(u, f.proj) || !CanChangeFileDiscoverability(u, f.proj) {
			t.Errorf("owner/admin %s should have full management", u.Username)
		}
	}

	// hidden 项目：管理权不生效（只允许 owner/admin）。
	hiddenProj := *f.proj
	hiddenProj.Discoverability = model.DiscoverabilityHidden
	hiddenFile := *file
	hiddenFile.Discoverability = model.DiscoverabilityHidden
	if CanManageProjectGrants(f.normal, &hiddenProj, projMG) || CanManageFileGrants(f.normal, &hiddenProj, &hiddenFile, projMG) ||
		CanUpdateProject(f.normal, &hiddenProj, projMG) || CanUpdateFile(f.normal, &hiddenProj, &hiddenFile, projMG) {
		t.Error("hidden project must not be manageable by non-owner/admin")
	}
	if !CanManageProjectGrants(f.owner, &hiddenProj, nil) || !CanUpdateFile(f.owner, &hiddenProj, &hiddenFile, nil) {
		t.Error("owner should manage hidden project")
	}
	// 已移除文件：owner/admin 也不可更新。
	absent := *f.pubL1
	absent.ProjectID = f.proj.ProjectID
	absent.Present = false
	if CanUpdateFile(f.owner, f.proj, &absent, nil) || CanUpdateFile(f.admin, f.proj, &absent, nil) {
		t.Error("absent file must not be updatable")
	}
}

func TestHasGrantMatching(t *testing.T) {
	f := newFixture(model.DiscoverabilityRestricted)
	file := f.file
	now := time.Now()
	exp := now.Add(time.Hour)
	projGrant := Grant{GrantID: uuid.New(), Action: model.ActionFetchRaw, ExpiresAt: &exp, Resources: []GrantResource{{
		ResourceType: model.ResourceTypeProject, ResourceID: f.proj.ProjectID, ProjectID: f.proj.ProjectID, Classification: model.ClassificationL2,
	}}}
	fileGrant := grantOnFile(model.ActionFetchRaw, model.SubjectTypeUser, f.normal.UserID, f.proj, file, model.ClassificationL2)

	if !HasActiveGrant([]Grant{projGrant}, f.proj.ProjectID, nil, model.ActionFetchRaw) {
		t.Error("project grant should match project")
	}
	if !HasActiveGrant([]Grant{projGrant}, f.proj.ProjectID, &file.FileID, model.ActionFetchRaw) {
		t.Error("project grant should match file (project-level covers all files)")
	}
	if !HasActiveGrant([]Grant{fileGrant}, f.proj.ProjectID, &file.FileID, model.ActionFetchRaw) {
		t.Error("file grant should match file")
	}
	if HasActiveGrant([]Grant{fileGrant}, f.proj.ProjectID, nil, model.ActionFetchRaw) {
		t.Error("file grant must not match project-level query")
	}
	other := uuid.New()
	if HasActiveGrant([]Grant{fileGrant}, f.proj.ProjectID, &other, model.ActionFetchRaw) {
		t.Error("file grant must not match another file")
	}
	if HasActiveGrant([]Grant{fileGrant}, f.proj.ProjectID, &file.FileID, model.ActionView) {
		t.Error("action filter must apply")
	}
	if HasActiveGrant([]Grant{fileGrant}, f.proj.ProjectID, &file.FileID) == false {
		t.Error("empty action list should match any action")
	}
	if !HasPendingGrant([]Grant{fileGrant}, f.proj.ProjectID, &file.FileID, model.ActionFetchRaw) {
		t.Error("pending helper should match")
	}
	for _, u := range []*model.User{nil, f.owner} {
		_ = u
	}
	if IsOwner(nil, f.proj) || IsAdmin(nil) || IsOwner(f.owner, nil) {
		t.Error("nil safety failed")
	}
}
