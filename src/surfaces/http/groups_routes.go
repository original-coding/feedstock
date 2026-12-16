package http

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/apperr"
)

func registerGroupRoutes(mux *http.ServeMux, s *Server) {
	mux.HandleFunc("POST "+APIPrefix+"/groups/list", s.handleGroupsList)
	mux.HandleFunc("POST "+APIPrefix+"/groups/create", s.handleGroupCreate)
	mux.HandleFunc("POST "+APIPrefix+"/groups/detail", s.handleGroupDetail)
	mux.HandleFunc("POST "+APIPrefix+"/groups/update", s.handleGroupUpdate)
	mux.HandleFunc("POST "+APIPrefix+"/groups/members/list", s.handleGroupMembersList)
	mux.HandleFunc("POST "+APIPrefix+"/groups/members/candidates", s.handleGroupMemberCandidates)
	mux.HandleFunc("POST "+APIPrefix+"/groups/members/add", s.handleGroupMemberAdd)
	mux.HandleFunc("POST "+APIPrefix+"/groups/members/remove", s.handleGroupMemberRemove)
}

// groups/list 与 groups/detail 任意登录用户可读；create/update 仅 admin；
// members/* 仅 admin 或该组 owner（在 groups 服务内裁决并写审计）。

func (s *Server) handleGroupsList(w http.ResponseWriter, r *http.Request) {
	if s.requireUser(r) == nil {
		return
	}
	list, err := s.groups.List(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, list)
}

type groupCreateRequest struct {
	Name    string `json:"name"`
	OwnerID string `json:"owner_id"`
}

func (s *Server) handleGroupCreate(w http.ResponseWriter, r *http.Request) {
	actor := s.requireAdmin(r)
	if actor == nil {
		return
	}
	var req groupCreateRequest
	if aerr := s.decodeJSON(r, &req); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	var fields []apperr.FieldError
	ownerID, err := uuid.Parse(req.OwnerID)
	if err != nil || ownerID == uuid.Nil {
		fields = append(fields, apperr.FieldError{Field: "owner_id", Message: "must be a valid UUID"})
	}
	if len(fields) > 0 {
		s.writeProblem(w, r, apperr.Validation(fields...))
		return
	}
	group, aerr := s.groups.Create(r.Context(), actor, req.Name, ownerID)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeJSON(w, http.StatusCreated, group)
}

func (s *Server) handleGroupDetail(w http.ResponseWriter, r *http.Request) {
	if s.requireUser(r) == nil {
		return
	}
	id, _, aerr := queryUUID(r, "group_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	group, aerr := s.groups.Get(r.Context(), id)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeJSON(w, http.StatusOK, group)
}

type groupUpdateRequest struct {
	Name    *string `json:"name"`
	OwnerID *string `json:"owner_id"`
}

func (s *Server) handleGroupUpdate(w http.ResponseWriter, r *http.Request) {
	actor := s.requireAdmin(r)
	if actor == nil {
		return
	}
	id, _, aerr := queryUUID(r, "group_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	var req groupUpdateRequest
	if aerr := s.decodeJSON(r, &req); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	var ownerID *uuid.UUID
	if req.OwnerID != nil {
		parsed, err := uuid.Parse(*req.OwnerID)
		if err != nil || parsed == uuid.Nil {
			s.writeProblem(w, r, apperr.Validation(apperr.FieldError{Field: "owner_id", Message: "must be a valid UUID"}))
			return
		}
		ownerID = &parsed
	}
	group, aerr := s.groups.Update(r.Context(), actor, id, req.Name, ownerID)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeJSON(w, http.StatusOK, group)
}

func (s *Server) handleGroupMembersList(w http.ResponseWriter, r *http.Request) {
	actor := s.requireUser(r)
	if actor == nil {
		return
	}
	id, _, aerr := queryUUID(r, "group_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	members, aerr := s.groups.ListMembers(r.Context(), actor, id)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeJSON(w, http.StatusOK, members)
}

func (s *Server) handleGroupMemberCandidates(w http.ResponseWriter, r *http.Request) {
	actor := s.requireUser(r)
	if actor == nil {
		return
	}
	groupID, _, aerr := queryUUID(r, "group_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	candidates, aerr := s.groups.MemberCandidates(r.Context(), actor, groupID)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeJSON(w, http.StatusOK, candidates)
}

type groupMemberRequest struct {
	UserID string `json:"user_id"`
}

func (s *Server) handleGroupMemberAdd(w http.ResponseWriter, r *http.Request) {
	actor := s.requireUser(r)
	if actor == nil {
		return
	}
	groupID, _, aerr := queryUUID(r, "group_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	var req groupMemberRequest
	if aerr := s.decodeJSON(r, &req); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	userID, err := uuid.Parse(req.UserID)
	if err != nil || userID == uuid.Nil {
		s.writeProblem(w, r, apperr.Validation(apperr.FieldError{Field: "user_id", Message: "must be a valid UUID"}))
		return
	}
	if aerr := s.groups.AddMember(r.Context(), actor, groupID, userID); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeNoContent(w)
}

func (s *Server) handleGroupMemberRemove(w http.ResponseWriter, r *http.Request) {
	actor := s.requireUser(r)
	if actor == nil {
		return
	}
	groupID, _, aerr := queryUUID(r, "group_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	userID, _, aerr := queryUUID(r, "user_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	if aerr := s.groups.RemoveMember(r.Context(), actor, groupID, userID); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeNoContent(w)
}
