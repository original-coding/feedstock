package tickets

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/auth"
	"github.com/original-coding/feedstock/src/core/model"
	"github.com/original-coding/feedstock/src/core/policy"
)

const (
	reasonFileNotFound   = "file_not_found"
	reasonActionMismatch = "action_mismatch"
)

// Redeem 实现 POST /connector/tickets/redeem（仅连接器凭据）：
//   - 按 ticket 哈希查行并 FOR UPDATE 加锁；
//   - 绑定检查（connector、请求 file_id）→ 401 ticket.invalid；
//   - 已使用 → 409 ticket.used；已过期 → 401 ticket.expired（先查 used 再查 expired）；
//   - 二次检查：用户存在/启用/不要求改密、文件存在且 present、可见性、原文权限、hash 一致；
//     任一不满足 → 401 ticket.invalid 且 ticket 不消费；
//   - 通过：原子置 used_at/used_by_connector_id 并写 ticket.redeem allow 审计（同事务）；
//     并发核销只有一个成功，其余 409 ticket.used。
func (s *Service) Redeem(ctx context.Context, conn *model.Connector, req RedeemRequest) (*RedemptionResponse, *apperr.Error) {
	if conn == nil {
		return nil, apperr.FromCode(apperr.CodeConnectorCredentialInvalid)
	}
	if req.FileID == uuid.Nil {
		return nil, apperr.Validation(apperr.FieldError{Field: "file_id", Message: "must be a valid UUID"})
	}
	if len(req.Ticket) < 32 || len(req.Ticket) > 512 {
		return nil, apperr.Validation(apperr.FieldError{Field: "ticket", Message: "must be between 32 and 512 characters"})
	}
	now := app.NowUTC(s.clock)
	ticketHash := auth.HashToken(req.Ticket)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.logError("begin redeem tx failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 锁 ticket 行：并发核销时后到者在此等待，随后看到已消费状态 → 409 ticket.used。
	var t model.Ticket
	err = tx.QueryRow(ctx, `
SELECT ticket_id, user_id, connector_id, file_id, file_hash, action, created_at, expires_at, used_at, used_by_connector_id
FROM tickets WHERE ticket_hash = $1 FOR UPDATE`, ticketHash).Scan(
		&t.TicketID, &t.UserID, &t.ConnectorID, &t.FileID, &t.FileHash, &t.Action,
		&t.CreatedAt, &t.ExpiresAt, &t.UsedAt, &t.UsedByConnector,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		_ = tx.Rollback(ctx)
		s.deny(ctx, connectorActor(conn), audit.ActionTicketRedeem, audit.Resource{
			Type: "file", ID: req.FileID.String(), ConnectorID: conn.ConnectorID.String(),
		}, reasonTicketNotFound)
		return nil, apperr.FromCode(apperr.CodeTicketInvalid)
	}
	if err != nil {
		s.logError("load ticket for redeem failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	t.CreatedAt = t.CreatedAt.UTC()
	t.ExpiresAt = t.ExpiresAt.UTC()

	// 审计 resource 以 ticket 绑定的文件为准（不存在/错误绑定也记录到该文件/项目）。
	res := audit.Resource{Type: "file", ID: t.FileID.String(), ConnectorID: conn.ConnectorID.String()}
	fp, err := loadFileProject(ctx, tx, t.FileID)
	if err != nil {
		s.logError("load ticket file failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if fp != nil {
		res.ID = fp.File.FileID.String()
		res.ProjectID = fp.Project.ProjectID.String()
		res.Path = fp.File.Path
	}
	deny := func(aerr *apperr.Error, reason string) (*RedemptionResponse, *apperr.Error) {
		_ = tx.Rollback(ctx)
		s.deny(ctx, connectorActor(conn), audit.ActionTicketRedeem, res, reason)
		return nil, aerr
	}

	// 1) 绑定检查：connector 与请求 file_id 必须与 ticket 一致。
	if t.ConnectorID != conn.ConnectorID {
		return deny(apperr.FromCode(apperr.CodeTicketInvalid), reasonConnectorMismatch)
	}
	if t.FileID != req.FileID {
		return deny(apperr.FromCode(apperr.CodeTicketInvalid), reasonFileMismatch)
	}
	if t.Action != ticketAction {
		return deny(apperr.FromCode(apperr.CodeTicketInvalid), reasonActionMismatch)
	}

	// 2) 已使用（先于过期检查）→ 409 ticket.used。
	if t.UsedAt != nil {
		return deny(apperr.FromCode(apperr.CodeTicketUsed), reasonTicketUsed)
	}
	// 3) 已过期（now >= expires_at）→ 401 ticket.expired。
	if !now.Before(t.ExpiresAt) {
		return deny(apperr.FromCode(apperr.CodeTicketExpired), reasonTicketExpired)
	}

	// 4) 二次检查：用户状态（行共享锁与并发停用串行化）。
	var (
		user    model.User
		enabled bool
		mustPW  bool
	)
	err = tx.QueryRow(ctx, `
SELECT user_id, username, display_name, is_admin, enabled, password_change_required
FROM users WHERE user_id = $1 FOR SHARE`, t.UserID).Scan(
		&user.UserID, &user.Username, &user.DisplayName, &user.IsAdmin, &enabled, &mustPW,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return deny(apperr.FromCode(apperr.CodeTicketInvalid), reasonUserNotFound)
	}
	if err != nil {
		s.logError("load ticket user failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	user.Enabled = enabled
	user.PasswordChangeRequired = mustPW
	if !enabled {
		return deny(apperr.FromCode(apperr.CodeTicketInvalid), reasonUserDisabled)
	}
	if mustPW {
		return deny(apperr.FromCode(apperr.CodeTicketInvalid), reasonUserMustChangePW)
	}

	// 5) 文件仍存在且 present。
	if fp == nil {
		return deny(apperr.FromCode(apperr.CodeTicketInvalid), reasonFileNotFound)
	}
	if !fp.File.Present {
		return deny(apperr.FromCode(apperr.CodeTicketInvalid), reasonFileNotPresent)
	}

	// 6) 可见性与原文权限重新裁决（复用 policy，按当前授权与组成员关系）。
	ug, err := policy.LoadUserGrants(ctx, tx, user.UserID, now)
	if err != nil {
		s.logError("load user grants for redeem failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if !policy.CanSeeFile(&user, &fp.Project, &fp.File, ug) {
		reason := reasonRevokedGrant
		if fp.Project.Discoverability == model.DiscoverabilityHidden || fp.File.Discoverability == model.DiscoverabilityHidden {
			reason = reasonHidden
		}
		return deny(apperr.FromCode(apperr.CodeTicketInvalid), reason)
	}
	if !policy.CanFetchRaw(&user, &fp.Project, &fp.File, ug) {
		if !policy.IsOwner(&user, &fp.Project) &&
			(fp.Project.Discoverability == model.DiscoverabilityHidden || fp.File.Discoverability == model.DiscoverabilityHidden) {
			return deny(apperr.FromCode(apperr.CodeTicketInvalid), reasonHidden)
		}
		return deny(apperr.FromCode(apperr.CodeTicketInvalid), reasonRevokedGrant)
	}

	// 7) 文件 hash 必须仍与签发时一致。
	if fp.File.ContentHash != t.FileHash {
		return deny(apperr.FromCode(apperr.CodeTicketInvalid), reasonHashChanged)
	}

	// 8) 原子消费：仅当仍未使用；写审计后提交。
	tag, err := tx.Exec(ctx, `
UPDATE tickets SET used_at = $2, used_by_connector_id = $3
WHERE ticket_id = $1 AND used_at IS NULL`, t.TicketID, now, conn.ConnectorID)
	if err != nil {
		s.logError("consume ticket failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if tag.RowsAffected() == 0 {
		return deny(apperr.FromCode(apperr.CodeTicketUsed), reasonTicketUsed)
	}
	if s.audit != nil {
		if err := s.audit.WriteWith(ctx, tx, audit.Event{
			Actor:    connectorActor(conn),
			Action:   audit.ActionTicketRedeem,
			Resource: res,
			Decision: model.DecisionAllow,
			Reason:   reasonOK,
		}); err != nil {
			s.logError("write ticket redeem audit failed", err)
			return nil, apperr.FromCode(apperr.CodeInternalError)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		s.logError("commit ticket redeem failed", err)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}

	return &RedemptionResponse{
		SchemaVersion: "1",
		UserID:        user.UserID,
		Action:        ticketAction,
		File: RedemptionFile{
			FileID:      fp.File.FileID,
			ProjectID:   fp.Project.ProjectID,
			ProjectName: fp.Project.ProjectName,
			Path:        fp.File.Path,
			ContentHash: fp.File.ContentHash,
		},
	}, nil
}
