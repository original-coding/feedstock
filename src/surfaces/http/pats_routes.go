package http

import (
	"net/http"

	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/model"
)

func registerPATRoutes(mux *http.ServeMux, s *Server) {
	mux.HandleFunc("POST "+APIPrefix+"/pats/list", s.handlePATsList)
	mux.HandleFunc("POST "+APIPrefix+"/pats/create", s.handlePATCreate)
	mux.HandleFunc("POST "+APIPrefix+"/pats/extend", s.handlePATExtend)
	mux.HandleFunc("POST "+APIPrefix+"/pats/revoke", s.handlePATRevoke)
}

type patCreateRequest struct {
	Name          string `json:"name"`
	ExpiresInDays *int   `json:"expires_in_days"`
}

type patCreateResponse struct {
	Pat   *model.PAT `json:"pat"`
	Token string     `json:"token"`
}

type patExtendRequest struct {
	ExtendDays int `json:"extend_days"`
}

func (s *Server) handlePATsList(w http.ResponseWriter, r *http.Request) {
	user := s.requireUser(r)
	if user == nil {
		return
	}
	list, err := s.auth.ListPATs(r.Context(), user.UserID)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, list)
}

func (s *Server) handlePATCreate(w http.ResponseWriter, r *http.Request) {
	user := s.requireUser(r)
	if user == nil {
		return
	}
	var req patCreateRequest
	if aerr := s.decodeJSON(r, &req); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	pat, token, aerr := s.auth.CreatePAT(r.Context(), user.UserID, req.Name, req.ExpiresInDays)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	// 审计不记录令牌明文。
	s.writeAudit(r, audit.Event{
		Actor:    actorUser(user),
		Action:   audit.ActionPatCreate,
		Resource: audit.Resource{Type: "pat", ID: pat.PatID.String()},
		Decision: model.DecisionRecorded,
		Reason:   "ok",
	})
	s.writeJSON(w, http.StatusCreated, patCreateResponse{Pat: pat, Token: token})
}

func (s *Server) handlePATExtend(w http.ResponseWriter, r *http.Request) {
	user := s.requireUser(r)
	if user == nil {
		return
	}
	patID, _, aerr := queryUUID(r, "pat_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	var req patExtendRequest
	if aerr := s.decodeJSON(r, &req); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	pat, aerr := s.auth.ExtendPAT(r.Context(), user.UserID, patID, req.ExtendDays)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeAudit(r, audit.Event{
		Actor:    actorUser(user),
		Action:   audit.ActionPatExtend,
		Resource: audit.Resource{Type: "pat", ID: patID.String()},
		Decision: model.DecisionRecorded,
		Reason:   "ok",
	})
	s.writeJSON(w, http.StatusOK, pat)
}

func (s *Server) handlePATRevoke(w http.ResponseWriter, r *http.Request) {
	user := s.requireUser(r)
	if user == nil {
		return
	}
	patID, _, aerr := queryUUID(r, "pat_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	changed, aerr := s.auth.RevokePAT(r.Context(), user.UserID, patID)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	if changed {
		s.writeAudit(r, audit.Event{
			Actor:    actorUser(user),
			Action:   audit.ActionPatRevoke,
			Resource: audit.Resource{Type: "pat", ID: patID.String()},
			Decision: model.DecisionRecorded,
			Reason:   "ok",
		})
	}
	s.writeNoContent(w)
}
