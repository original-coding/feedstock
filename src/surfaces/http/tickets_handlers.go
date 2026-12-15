package http

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/tickets"
)

// ticketsService 构造 ticket 服务（无状态，按请求构造）。
func (s *Server) ticketsService() *tickets.Service {
	return tickets.NewService(s.deps.Pool, s.deps.Clock, s.cfg, s.deps.Audit, s.logger)
}

// handleFetchTicket 实现 POST /files/fetch-ticket?file_id=：用户认证；成功 200 + Ticket。
func (s *Server) handleFetchTicket(w http.ResponseWriter, r *http.Request) {
	actor := s.requireUser(r)
	if actor == nil {
		return
	}
	fileID, _, aerr := queryUUID(r, "file_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	resp, aerr := s.ticketsService().Issue(r.Context(), actor, fileID)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeJSON(w, http.StatusOK, resp)
}

// ticketRedeemRequest 是 TicketRedemptionRequest（spec ticket-redemption-request.json）。
type ticketRedeemRequest struct {
	SchemaVersion string `json:"schema_version"`
	Ticket        string `json:"ticket"`
	FileID        string `json:"file_id"`
}

// handleTicketRedeem 实现 POST /connector/tickets/redeem：仅连接器凭据；
// 严格校验 schema_version 与字段；成功 200 + TicketRedemptionResponse。
func (s *Server) handleTicketRedeem(w http.ResponseWriter, r *http.Request) {
	conn := s.requireConnector(r)
	if conn == nil {
		return
	}
	var req ticketRedeemRequest
	if aerr := s.decodeJSON(r, &req); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	if req.SchemaVersion != "1" {
		s.writeProblem(w, r, apperr.New(apperr.CodeVersionUnsupported, `schema_version must be "1"`))
		return
	}
	var fields []apperr.FieldError
	if req.Ticket == "" {
		fields = append(fields, apperr.FieldError{Field: "ticket", Message: "is required"})
	} else if len(req.Ticket) < 32 || len(req.Ticket) > 512 {
		fields = append(fields, apperr.FieldError{Field: "ticket", Message: "must be between 32 and 512 characters"})
	}
	var fileID uuid.UUID
	if req.FileID == "" {
		fields = append(fields, apperr.FieldError{Field: "file_id", Message: "is required"})
	} else if id, err := uuid.Parse(req.FileID); err != nil || id == uuid.Nil {
		fields = append(fields, apperr.FieldError{Field: "file_id", Message: "must be a valid UUID"})
	} else {
		fileID = id
	}
	if len(fields) > 0 {
		s.writeProblem(w, r, apperr.Validation(fields...))
		return
	}
	resp, aerr := s.ticketsService().Redeem(r.Context(), conn, tickets.RedeemRequest{Ticket: req.Ticket, FileID: fileID})
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeJSON(w, http.StatusOK, resp)
}
