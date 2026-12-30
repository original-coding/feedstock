package grants

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/model"
	"github.com/original-coding/feedstock/src/core/policy"
	"github.com/original-coding/feedstock/src/core/store"
)

// isBeneficiary 判断 actor 是否为授权受益人（user 本人，或 group 的当前成员）。
func (s *Service) isBeneficiary(ctx context.Context, q store.DBTX, actorID uuid.UUID, g *grantRecord) (bool, error) {
	if g.SubjectType == model.SubjectTypeUser {
		return g.SubjectID == actorID, nil
	}
	return isGroupMember(ctx, q, g.SubjectID, actorID)
}

// canRevoke 判断 actor 是否可按 docs/current.md 第 8 节 撤销该授权：
//   - admin：任意；
//   - 资源 owner：全部资源；
//   - 普通授权（view/fetch_raw）的当前有效 manage_grants 持有者（policy 判定，含 hidden 约束）；
//   - 创建者：仅待审批时撤回自己的申请；
//   - 受益人本人：subject.type='user' 且 subject.id=调用者（manage_grants 也可由本人放弃）；
//   - manage_grants 授权：只有 admin、owner、受益人本人可撤销（管理者不能撤销他人的管理权）。
func (s *Service) canRevoke(actor *model.User, g *grantRecord, ug *policy.UserGrants) bool {
	if actor == nil {
		return false
	}
	if actor.IsAdmin {
		return true
	}
	if g.actorOwnsAll(actor) {
		return true
	}
	if g.SubjectType == model.SubjectTypeUser && g.SubjectID == actor.UserID {
		return true
	}
	if g.Action == model.ActionManageGrants {
		return false
	}
	if s.canManageAll(actor, g.Resources, ug) {
		return true
	}
	if g.State == model.GrantStatePending && g.CreatedBy == actor.UserID {
		return true
	}
	return false
}

// expireLocked 在持有 grants 行锁的事务内，把已到期的 pending/active 授权持久化为
// expired 并写 grant.expire 审计（actor system/scheduler，decision expired）。
// 返回是否发生了过期持久化。
func (s *Service) expireLocked(ctx context.Context, tx pgx.Tx, g *grantRecord, now time.Time) (bool, error) {
	var deadline *time.Time
	switch g.State {
	case model.GrantStatePending:
		if g.PendingExpiresAt != nil {
			deadline = g.PendingExpiresAt
		} else {
			deadline = g.ExpiresAt
		}
	case model.GrantStateActive:
		deadline = g.ExpiresAt
	default:
		return false, nil
	}
	if deadline == nil || now.Before(*deadline) {
		return false, nil
	}
	tag, err := tx.Exec(ctx, `
UPDATE grants
SET state = 'expired', updated_at = $2, expires_at = COALESCE(expires_at, pending_expires_at)
WHERE grant_id = $1 AND state = $3`, g.GrantID, now, g.State)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	if s.audit != nil {
		ev := audit.Event{
			Actor:    systemActor(),
			Action:   audit.ActionGrantExpire,
			Resource: g.auditResource(),
			Decision: model.DecisionExpired,
			Reason:   "expired",
		}
		ev.RequestID = audit.RequestID(ctx)
		if ev.RequestID == "" {
			ev.RequestID = schedulerActorID
		}
		if err := s.audit.WriteWith(ctx, tx, ev); err != nil {
			return false, err
		}
	}
	g.State = model.GrantStateExpired
	if g.ExpiresAt == nil {
		g.ExpiresAt = g.PendingExpiresAt
	}
	return true, nil
}

// ExpireDue 扫描并把全部到期未持久化的 pending/active 授权置为 expired，逐条写
// grant.expire 审计。供后台每 10 秒扫描与授权列表惰性过期调用；返回本次过期数量。
func (s *Service) ExpireDue(ctx context.Context) (int, error) {
	now := app.NowUTC(s.clock)
	rows, err := s.pool.Query(ctx, `
SELECT grant_id FROM grants
WHERE (state = 'pending' AND COALESCE(pending_expires_at, expires_at) IS NOT NULL
       AND COALESCE(pending_expires_at, expires_at) <= $1)
   OR (state = 'active' AND expires_at IS NOT NULL AND expires_at <= $1)`, now)
	if err != nil {
		return 0, err
	}
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()

	count := 0
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return count, err
		}
		ok, err := s.expireOne(ctx, id, now)
		if err != nil {
			return count, err
		}
		if ok {
			count++
		}
	}
	return count, nil
}

// expireOne 在独立事务内过期单条授权（行锁 + 原子条件更新 + 审计）。
func (s *Service) expireOne(ctx context.Context, grantID uuid.UUID, now time.Time) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	g, err := s.loadGrant(ctx, tx, grantID, true)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	expired, err := s.expireLocked(ctx, tx, g, now)
	if err != nil {
		return false, err
	}
	if !expired {
		return false, nil
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// Approve 实现 POST /grants/approve：仅资源 owner 可批准，且审批人不得是受益人；
// pending 已过期 → 持久化 expired + 409 grant.expired；非 pending → 409 grant.invalid_state。
// 批准后 active，expires_at = now + requested_days，写 decided_at/by 与 grant.approve 审计。
// 请求 reason 只写入 grants.decision_reason；审计 reason 固定机器码 "ok"。
func (s *Service) Approve(ctx context.Context, actor *model.User, grantID uuid.UUID, reason string) (*Grant, *apperr.Error) {
	if actor == nil {
		return nil, apperr.FromCode(apperr.CodeAuthLoginRequired)
	}
	trimmed, aerr := auditReason(reason)
	if aerr != nil {
		s.deny(ctx, actor, audit.ActionGrantApprove, audit.Resource{Type: "grant", ID: grantID.String()}, "validation_failed")
		return nil, aerr
	}
	return s.decide(ctx, actor, grantID, true, trimmed)
}

// Reject 实现 POST /grants/reject：仅资源 owner 可拒绝，且审批人不得是受益人；
// pending 已过期 → 持久化 expired + 409 grant.expired；非 pending → 409 grant.invalid_state。
// 拒绝后 rejected，写 decided_at/by 与 grant.reject（decision=deny）审计；请求 reason 只写入
// grants.decision_reason，审计 reason 固定机器码 "rejected"。
func (s *Service) Reject(ctx context.Context, actor *model.User, grantID uuid.UUID, reason string) (*Grant, *apperr.Error) {
	if actor == nil {
		return nil, apperr.FromCode(apperr.CodeAuthLoginRequired)
	}
	trimmed, aerr := auditReason(reason)
	if aerr != nil {
		s.deny(ctx, actor, audit.ActionGrantReject, audit.Resource{Type: "grant", ID: grantID.String()}, "validation_failed")
		return nil, aerr
	}
	return s.decide(ctx, actor, grantID, false, trimmed)
}

func (s *Service) decide(ctx context.Context, actor *model.User, grantID uuid.UUID, approve bool, userReason string) (*Grant, *apperr.Error) {
	auditAction := audit.ActionGrantApprove
	if !approve {
		auditAction = audit.ActionGrantReject
	}
	now := app.NowUTC(s.clock)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.logError("begin grant decision tx failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	g, err := s.loadGrant(ctx, tx, grantID, true)
	if errors.Is(err, pgx.ErrNoRows) {
		s.deny(ctx, actor, auditAction, audit.Resource{Type: "grant", ID: grantID.String()}, "not_found")
		return nil, apperr.FromCode(apperr.CodeResourceNotFound)
	}
	if err != nil {
		s.logError("load grant for decision failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	res := g.auditResource()
	deny := func(aerr *apperr.Error, reason string) (*Grant, *apperr.Error) {
		s.deny(ctx, actor, auditAction, res, reason)
		return nil, aerr
	}

	// 仅资源 owner 可审批；admin 不因管理员身份获得审批权。
	if !g.actorOwnsAll(actor) {
		return deny(apperr.FromCode(apperr.CodeAccessDenied), "not_owner")
	}
	// 审批人不得是受益人（user 本人或当前组成员）。
	beneficiary, err := s.isBeneficiary(ctx, tx, actor.UserID, g)
	if err != nil {
		s.logError("load beneficiary membership failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if beneficiary {
		return deny(apperr.FromCode(apperr.CodeAccessDenied), "approver_is_beneficiary")
	}

	wasPending := g.State == model.GrantStatePending
	expired, err := s.expireLocked(ctx, tx, g, now)
	if err != nil {
		s.logError("lazy expire during decision failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if expired {
		// 过期状态与 grant.expire 审计需要先持久化，再返回冲突。
		if err := tx.Commit(ctx); err != nil {
			s.logError("commit lazy expire failed", err)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		if wasPending {
			s.deny(ctx, actor, auditAction, res, "grant.expired")
			return nil, apperr.FromCode(apperr.CodeGrantExpired)
		}
		// 非 pending（原 active）已到期：按“非 pending → invalid_state”处理。
		s.deny(ctx, actor, auditAction, res, "grant.invalid_state")
		return nil, apperr.FromCode(apperr.CodeGrantInvalidState)
	}
	if g.State != model.GrantStatePending {
		return deny(apperr.FromCode(apperr.CodeGrantInvalidState), "grant.invalid_state")
	}

	if approve {
		newExpires := now.Add(time.Duration(g.RequestedDays) * 24 * time.Hour)
		if _, err := tx.Exec(ctx, `
UPDATE grants SET state = 'active', decided_at = $2, decided_by = $3, updated_at = $2, expires_at = $4,
                  decision_reason = NULLIF($5, '')
WHERE grant_id = $1`, grantID, now, actor.UserID, newExpires, userReason); err != nil {
			s.logError("approve grant update failed", err)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
	} else {
		if _, err := tx.Exec(ctx, `
UPDATE grants SET state = 'rejected', decided_at = $2, decided_by = $3, updated_at = $2,
                  expires_at = COALESCE(expires_at, pending_expires_at),
                  decision_reason = NULLIF($4, '')
WHERE grant_id = $1`, grantID, now, actor.UserID, userReason); err != nil {
			s.logError("reject grant update failed", err)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
	}

	ug, err := policy.LoadUserGrants(ctx, tx, actor.UserID, now)
	if err != nil {
		s.logError("load actor grants for decision response failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	updated, err := s.loadGrant(ctx, tx, grantID, false)
	if err != nil {
		s.logError("reload decided grant failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	// 审计 reason 必须为机器可读码：审批自由文本只落 grants.decision_reason，绝不进审计。
	decision := model.DecisionAllow
	reason := "ok"
	if !approve {
		decision = model.DecisionDeny
		reason = "rejected"
	}
	if s.audit != nil {
		if err := s.audit.WriteWith(ctx, tx, audit.Event{
			Actor:    userActor(actor),
			Action:   auditAction,
			Resource: res,
			Decision: decision,
			Reason:   reason,
		}); err != nil {
			s.logError("write grant decision audit failed", err)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		s.logError("commit grant decision failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	return updated.apiGrant(actor, ug), nil
}

// Revoke 实现 POST /grants/revoke：仅 pending/active；到期先持久化并返回 409 grant.expired；
// 已终态 → 409 grant.invalid_state。权限矩阵见 canRevoke。撤销后 state=revoked，写
// grant.revoke（decision=recorded）审计；decided_at/by 仅在审批/自动生效后保留。
func (s *Service) Revoke(ctx context.Context, actor *model.User, grantID uuid.UUID) (*Grant, *apperr.Error) {
	if actor == nil {
		return nil, apperr.FromCode(apperr.CodeAuthLoginRequired)
	}
	now := app.NowUTC(s.clock)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.logError("begin grant revoke tx failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	g, err := s.loadGrant(ctx, tx, grantID, true)
	if errors.Is(err, pgx.ErrNoRows) {
		s.deny(ctx, actor, audit.ActionGrantRevoke, audit.Resource{Type: "grant", ID: grantID.String()}, "not_found")
		return nil, apperr.FromCode(apperr.CodeResourceNotFound)
	}
	if err != nil {
		s.logError("load grant for revoke failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	res := g.auditResource()
	deny := func(aerr *apperr.Error, reason string) (*Grant, *apperr.Error) {
		s.deny(ctx, actor, audit.ActionGrantRevoke, res, reason)
		return nil, aerr
	}

	ug, err := policy.LoadUserGrants(ctx, tx, actor.UserID, now)
	if err != nil {
		s.logError("load actor grants for revoke failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if !s.canRevoke(actor, g, ug) {
		return deny(apperr.FromCode(apperr.CodeAccessDenied), "access.denied")
	}

	expired, err := s.expireLocked(ctx, tx, g, now)
	if err != nil {
		s.logError("lazy expire during revoke failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if expired {
		if err := tx.Commit(ctx); err != nil {
			s.logError("commit lazy expire before revoke failed", err)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
		s.deny(ctx, actor, audit.ActionGrantRevoke, res, "grant.expired")
		return nil, apperr.FromCode(apperr.CodeGrantExpired)
	}
	if g.State != model.GrantStatePending && g.State != model.GrantStateActive {
		return deny(apperr.FromCode(apperr.CodeGrantInvalidState), "grant.invalid_state")
	}

	if _, err := tx.Exec(ctx, `
UPDATE grants SET state = 'revoked', updated_at = $2,
                  expires_at = COALESCE(expires_at, pending_expires_at, $2)
WHERE grant_id = $1`, grantID, now); err != nil {
		s.logError("revoke grant update failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	updated, err := s.loadGrant(ctx, tx, grantID, false)
	if err != nil {
		s.logError("reload revoked grant failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if s.audit != nil {
		if err := s.audit.WriteWith(ctx, tx, audit.Event{
			Actor:    userActor(actor),
			Action:   audit.ActionGrantRevoke,
			Resource: res,
			Decision: model.DecisionRecorded,
			Reason:   "ok",
		}); err != nil {
			s.logError("write grant revoke audit failed", err)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		s.logError("commit grant revoke failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	return updated.apiGrant(actor, ug), nil
}
