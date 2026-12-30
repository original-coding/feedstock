package grants

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/model"
	"github.com/original-coding/feedstock/src/core/policy"
	"github.com/original-coding/feedstock/src/core/store"
)

// projectMixedClassification 判断项目对普通批量授权而言是否为混合密级：
// 取项目下文件记录（含已移出快照但保留的文件记录）的 classification 集合，并并入
// project_max_classification（项目固定最高密级代表的密级空间）；集合大小 > 1 即为混合密级。
// 已移出快照的文件重新出现时沿用原 file_id 与密级，项目级普通授权会覆盖它，因此不能只按
// 当前 present 文件判断。项目无文件记录时仅含 project_max_classification，不算混合。
func projectMixedClassification(ctx context.Context, q store.DBTX, proj *model.Project) (bool, error) {
	if proj == nil {
		return false, nil
	}
	rows, err := q.Query(ctx, `SELECT DISTINCT classification FROM files WHERE project_id = $1`, proj.ProjectID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	classes := map[string]bool{proj.ProjectMaxClassification: true}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return false, err
		}
		classes[c] = true
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return len(classes) > 1, nil
}

// validateCreate 校验 GrantCreateRequest 的结构与字段约束，返回生效天数与字段错误。
// 资源/受益人/角色的业务规则在 Create 中按顺序判定。
func validateCreate(req *CreateRequest, defaultDays int) (int, []apperr.FieldError) {
	var fields []apperr.FieldError
	if len(req.Resources) == 0 {
		fields = append(fields, apperr.FieldError{Field: "resources", Message: "must contain at least one resource"})
	}
	seen := map[string]bool{}
	for i, r := range req.Resources {
		if r.Type != model.ResourceTypeProject && r.Type != model.ResourceTypeFile {
			fields = append(fields, apperr.FieldError{Field: fmt.Sprintf("resources[%d].type", i), Message: "must be one of project, file"})
		}
		if r.ID == uuid.Nil {
			fields = append(fields, apperr.FieldError{Field: fmt.Sprintf("resources[%d].id", i), Message: "must be a valid UUID"})
		}
		key := r.Type + ":" + r.ID.String()
		if seen[key] {
			fields = append(fields, apperr.FieldError{Field: fmt.Sprintf("resources[%d].id", i), Message: "duplicate resource"})
		}
		seen[key] = true
	}
	if req.Subject.Type != model.SubjectTypeUser && req.Subject.Type != model.SubjectTypeGroup {
		fields = append(fields, apperr.FieldError{Field: "subject.type", Message: "must be one of user, group"})
	}
	if req.Subject.ID == uuid.Nil {
		fields = append(fields, apperr.FieldError{Field: "subject.id", Message: "must be a valid UUID"})
	}
	switch req.Action {
	case model.ActionView, model.ActionFetchRaw, model.ActionManageGrants:
	default:
		fields = append(fields, apperr.FieldError{Field: "action", Message: "must be one of view, fetch_raw, manage_grants"})
	}
	if strings.TrimSpace(req.Purpose) == "" {
		fields = append(fields, apperr.FieldError{Field: "purpose", Message: "is required"})
	} else if utf8.RuneCountInString(req.Purpose) > maxPurposeRunes {
		fields = append(fields, apperr.FieldError{Field: "purpose", Message: "must be at most 1024 characters"})
	}
	days := defaultDays
	if req.ExpiresInDays != nil {
		if *req.ExpiresInDays < 1 || *req.ExpiresInDays > 3650 {
			fields = append(fields, apperr.FieldError{Field: "expires_in_days", Message: "must be between 1 and 3650"})
		} else {
			days = *req.ExpiresInDays
		}
	}
	return days, fields
}

// earlyCreateAuditAction 在尚未解析资源/角色时选择审计动作：管理员或 manage_grants
// 申请视为主动发起（grant.create），其余按普通申请（grant.request）记录。
func earlyCreateAuditAction(actor *model.User, action string) string {
	if actor != nil && actor.IsAdmin {
		return audit.ActionGrantCreate
	}
	if action == model.ActionManageGrants {
		return audit.ActionGrantCreate
	}
	return audit.ActionGrantRequest
}

// canManageAll 判断 actor 是否对该批全部资源都拥有有效管理权（owner/admin/有效
// manage_grants；hidden 由 policy 拦截）。
func (s *Service) canManageAll(actor *model.User, resolved []resolvedResource, ug *policy.UserGrants) bool {
	if actor == nil || len(resolved) == 0 {
		return false
	}
	for _, r := range resolved {
		switch r.Ref.Type {
		case model.ResourceTypeProject:
			if !policy.CanManageProjectGrants(actor, r.Project, ug) {
				return false
			}
		case model.ResourceTypeFile:
			if r.File == nil || !policy.CanManageFileGrants(actor, r.Project, r.File, ug) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// Create 实现 POST /grants/create：
//   - 资源存在/present/可见（不可见 404）；
//   - 跨 owner、批量同密级（view/fetch_raw）、fetch_raw 仅 L2（422）；
//   - owner/admin/有效 manage_grants 主动发起；普通用户只能为自己申请 view/fetch_raw；
//   - 禁止给自己/自己所在组授权；owner 自申 422；管理者不能转授 manage_grants；
//   - 普通授权一律 pending（pending_expires_at=now+7d）；manage_grants 且全 L1 自动生效；
//   - 写 grants/grant_resources 与 grant.request|grant.create 审计（同事务）。
func (s *Service) Create(ctx context.Context, actor *model.User, req CreateRequest) (*Grant, *apperr.Error) {
	if actor == nil {
		return nil, apperr.FromCode(apperr.CodeAuthLoginRequired)
	}
	days, fields := validateCreate(&req, s.defaultDays())
	if len(fields) > 0 {
		s.deny(ctx, actor, earlyCreateAuditAction(actor, req.Action), audit.Resource{Type: "grant"}, "validation_failed")
		return nil, apperr.Validation(fields...)
	}

	now := app.NowUTC(s.clock)
	pendingTTL := s.pendingTTL()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.logError("begin create grant tx failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	ug, err := policy.LoadUserGrants(ctx, tx, actor.UserID, now)
	if err != nil {
		s.logError("load actor grants failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}

	var firstProject uuid.UUID
	currentAuditAction := earlyCreateAuditAction(actor, req.Action)
	denied := func(aerr *apperr.Error, projectID uuid.UUID, reason string) (*Grant, *apperr.Error) {
		res := audit.Resource{Type: "grant"}
		pid := projectID
		if pid == uuid.Nil {
			pid = firstProject
		}
		if pid != uuid.Nil {
			res.ProjectID = pid.String()
		}
		s.deny(ctx, actor, currentAuditAction, res, reason)
		return nil, aerr
	}

	// 1) 解析资源、存在性、present 与可见性（不可见一律 404，不泄露存在性）。
	resolved := make([]resolvedResource, 0, len(req.Resources))
	for i := range req.Resources {
		ref := req.Resources[i]
		switch ref.Type {
		case model.ResourceTypeProject:
			proj, err := loadProject(ctx, tx, ref.ID)
			if err != nil {
				s.logError("load project failed", err)
				return nil, apperr.FromCode(apperr.CodeInternalError)
			}
			if proj == nil {
				return denied(apperr.FromCode(apperr.CodeResourceNotFound), uuid.Nil, "not_found")
			}
			if firstProject == uuid.Nil {
				firstProject = proj.ProjectID
			}
			if !policy.CanSeeProject(actor, proj, ug) {
				reason := "not_visible"
				if proj.Discoverability == model.DiscoverabilityHidden {
					reason = "hidden"
				}
				return denied(apperr.FromCode(apperr.CodeResourceNotFound), proj.ProjectID, reason)
			}
			mixed, err := projectMixedClassification(ctx, tx, proj)
			if err != nil {
				s.logError("load project file classifications failed", err)
				return nil, apperr.FromCode(apperr.CodeInternalError)
			}
			resolved = append(resolved, resolvedResource{
				Ref: ref, Project: proj, Classification: proj.ProjectMaxClassification,
				ProjectMixedClassification: mixed,
			})
		case model.ResourceTypeFile:
			file, err := loadFile(ctx, tx, ref.ID)
			if err != nil {
				s.logError("load file failed", err)
				return nil, apperr.FromCode(apperr.CodeInternalError)
			}
			if file == nil {
				return denied(apperr.FromCode(apperr.CodeResourceNotFound), uuid.Nil, "not_found")
			}
			proj, err := loadProject(ctx, tx, file.ProjectID)
			if err != nil {
				s.logError("load file project failed", err)
				return nil, apperr.FromCode(apperr.CodeInternalError)
			}
			if proj == nil {
				return denied(apperr.FromCode(apperr.CodeResourceNotFound), uuid.Nil, "not_found")
			}
			if firstProject == uuid.Nil {
				firstProject = proj.ProjectID
			}
			if !file.Present {
				return denied(apperr.FromCode(apperr.CodeResourceNotFound), proj.ProjectID, "file_not_present")
			}
			if !policy.CanSeeFile(actor, proj, file, ug) {
				reason := "not_visible"
				if proj.Discoverability == model.DiscoverabilityHidden || file.Discoverability == model.DiscoverabilityHidden {
					reason = "hidden"
				}
				return denied(apperr.FromCode(apperr.CodeResourceNotFound), proj.ProjectID, reason)
			}
			resolved = append(resolved, resolvedResource{
				Ref: ref, Project: proj, File: file, Classification: file.Classification,
			})
		default:
			// validateCreate 已拦截；保持防御。
			return denied(apperr.Validation(apperr.FieldError{Field: fmt.Sprintf("resources[%d].type", i), Message: "must be one of project, file"}), uuid.Nil, "validation_failed")
		}
	}

	// 解析完成后更新审计动作：owner/admin/管理者为 grant.create，其余为 grant.request。
	// 在 owner 一致性校验之前先按“是否拥有/管理任一资源”归类失败审计（跨 owner 时
	// owner 的主动发起仍记 grant.create，普通用户申请记 grant.request）。
	actorOwnsAny := false
	for _, r := range resolved {
		if r.Project.OwnerID == actor.UserID {
			actorOwnsAny = true
			break
		}
	}
	canManageAny := false
	for _, r := range resolved {
		if r.Ref.Type == model.ResourceTypeProject {
			if policy.CanManageProjectGrants(actor, r.Project, ug) {
				canManageAny = true
				break
			}
		} else if r.File != nil && policy.CanManageFileGrants(actor, r.Project, r.File, ug) {
			canManageAny = true
			break
		}
	}
	if actor.IsAdmin || actorOwnsAny || canManageAny {
		currentAuditAction = audit.ActionGrantCreate
	} else {
		currentAuditAction = audit.ActionGrantRequest
	}

	// 2) 受益人存在性。
	switch req.Subject.Type {
	case model.SubjectTypeUser:
		ok, err := userExists(ctx, tx, req.Subject.ID)
		if err != nil {
			s.logError("subject user lookup failed", err)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		if !ok {
			return denied(apperr.Validation(apperr.FieldError{Field: "subject.id", Message: "user not found"}), firstProject, "subject_not_found")
		}
	case model.SubjectTypeGroup:
		ok, err := groupExists(ctx, tx, req.Subject.ID)
		if err != nil {
			s.logError("subject group lookup failed", err)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		if !ok {
			return denied(apperr.Validation(apperr.FieldError{Field: "subject.id", Message: "group not found"}), firstProject, "subject_not_found")
		}
	}

	// 3) owner 一致（不允许项目/文件混合跨 owner）。
	owner0 := resolved[0].Project.OwnerID
	for _, r := range resolved {
		if r.Project.OwnerID != owner0 {
			return denied(apperr.Validation(apperr.FieldError{Field: "resources", Message: "all resources must belong to the same owner"}), firstProject, "cross_owner")
		}
	}

	actorOwnsAll := true
	for _, r := range resolved {
		if r.Project.OwnerID != actor.UserID {
			actorOwnsAll = false
			break
		}
	}
	canManageAll := s.canManageAll(actor, resolved, ug)
	proactive := actor.IsAdmin || actorOwnsAll || canManageAll
	if proactive {
		currentAuditAction = audit.ActionGrantCreate
	} else {
		currentAuditAction = audit.ActionGrantRequest
	}

	// 4) 批量密级与 fetch_raw 仅 L2（manage_grants 不受批量同密级限制）。
	// 项目级 view/fetch_raw 资源还要求项目自身不是混合密级（docs/current.md 8.4）：
	// 项目当前文件存在多种密级时需按密级拆成多笔授权，不能用一个项目资源一笔覆盖。
	if req.Action != model.ActionManageGrants {
		for _, r := range resolved {
			if r.Ref.Type == model.ResourceTypeProject && r.ProjectMixedClassification {
				return denied(apperr.Validation(apperr.FieldError{
					Field:   "resources",
					Message: "project contains files of multiple classifications; split view/fetch_raw grants by classification",
				}), r.Project.ProjectID, "mixed_classification")
			}
		}
	}
	allSameClass := true
	allL1 := true
	allL2 := true
	for _, r := range resolved {
		if r.Classification != resolved[0].Classification {
			allSameClass = false
		}
		if r.Classification != model.ClassificationL1 {
			allL1 = false
		}
		if r.Classification != model.ClassificationL2 {
			allL2 = false
		}
	}
	if req.Action != model.ActionManageGrants && !allSameClass {
		return denied(apperr.Validation(apperr.FieldError{Field: "resources", Message: "all resources of view/fetch_raw grants must have the same classification"}), firstProject, "mixed_classification")
	}
	if req.Action == model.ActionFetchRaw && !allL2 {
		return denied(apperr.Validation(apperr.FieldError{Field: "resources", Message: "fetch_raw grants are only allowed for L2 resources"}), firstProject, "fetch_raw_requires_l2")
	}

	// 5) 创建者身份与受益人限制。
	isSelf := req.Subject.Type == model.SubjectTypeUser && req.Subject.ID == actor.UserID
	isOwnGroup := false
	if req.Subject.Type == model.SubjectTypeGroup {
		member, err := isGroupMember(ctx, tx, req.Subject.ID, actor.UserID)
		if err != nil {
			s.logError("group membership lookup failed", err)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		isOwnGroup = member
	}
	if proactive {
		if req.Action == model.ActionManageGrants && !(actor.IsAdmin || actorOwnsAll) {
			// 委托管理者不能转授管理权（组 manage_grants 成员同样受限）。
			return denied(apperr.FromCode(apperr.CodeAccessDenied), firstProject, "manage_grants_requires_owner")
		}
		if isSelf {
			if actorOwnsAll {
				return denied(apperr.Validation(apperr.FieldError{Field: "subject.id", Message: "owner does not need a grant for own resources"}), firstProject, "owner_does_not_need_grant")
			}
			return denied(apperr.FromCode(apperr.CodeAccessDenied), firstProject, "self_grant_forbidden")
		}
		if isOwnGroup {
			return denied(apperr.FromCode(apperr.CodeAccessDenied), firstProject, "own_group_grant_forbidden")
		}
	} else {
		if req.Action == model.ActionManageGrants {
			return denied(apperr.FromCode(apperr.CodeAccessDenied), firstProject, "manage_grants_requires_owner")
		}
		if !isSelf {
			return denied(apperr.FromCode(apperr.CodeAccessDenied), firstProject, "self_apply_only")
		}
	}

	// 6) 状态与有效期：普通授权一律 pending；manage_grants 且全部 L1 → 自动生效。
	autoActive := req.Action == model.ActionManageGrants && allL1
	pendingExp := now.Add(pendingTTL)
	grantID := uuid.New()
	state := model.GrantStatePending
	var expiresAt time.Time
	var decidedAt *time.Time
	var decidedBy *uuid.UUID
	if autoActive {
		state = model.GrantStateActive
		expiresAt = now.Add(time.Duration(days) * 24 * time.Hour)
		d := now
		decidedAt = &d
		uid := actor.UserID
		decidedBy = &uid
	} else {
		expiresAt = pendingExp
	}

	if _, err := tx.Exec(ctx, `
INSERT INTO grants (grant_id, subject_type, subject_id, action, state, purpose, created_by, requested_days,
                    pending_expires_at, expires_at, decided_at, decided_by, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $13)`,
		grantID, req.Subject.Type, req.Subject.ID, req.Action, state, req.Purpose, actor.UserID, days,
		pendingExp, expiresAt, decidedAt, decidedBy, now); err != nil {
		s.logError("insert grant failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	for i, r := range resolved {
		var fileID *uuid.UUID
		if r.Ref.Type == model.ResourceTypeFile {
			fid := r.Ref.ID
			fileID = &fid
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO grant_resources (grant_id, resource_type, resource_id, project_id, file_id, classification, ordinal)
VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			grantID, r.Ref.Type, r.Ref.ID, r.Project.ProjectID, fileID, r.Classification, i); err != nil {
			s.logError("insert grant resource failed", err)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
	}

	decision := model.DecisionPending
	if autoActive {
		decision = model.DecisionAllow
	}
	if s.audit != nil {
		if err := s.audit.WriteWith(ctx, tx, audit.Event{
			Actor:    userActor(actor),
			Action:   currentAuditAction,
			Resource: audit.Resource{Type: "grant", ID: grantID.String(), ProjectID: firstProject.String()},
			Decision: decision,
			Reason:   "ok",
		}); err != nil {
			s.logError("write grant create audit failed", err)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
	}

	created, err := s.loadGrant(ctx, tx, grantID, false)
	if err != nil {
		s.logError("reload created grant failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if err := tx.Commit(ctx); err != nil {
		s.logError("commit create grant failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	return created.apiGrant(actor, ug), nil
}
