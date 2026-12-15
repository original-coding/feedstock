package http

import (
	"net/http"

	"github.com/original-coding/feedstock/src/core/model"
)

func registerUserRoutes(mux *http.ServeMux, s *Server) {
	mux.HandleFunc("POST "+APIPrefix+"/users/list", s.handleUsersList)
	mux.HandleFunc("POST "+APIPrefix+"/users/create", s.handleUserCreate)
	mux.HandleFunc("POST "+APIPrefix+"/users/detail", s.handleUserDetail)
	mux.HandleFunc("POST "+APIPrefix+"/users/update", s.handleUserUpdate)
	mux.HandleFunc("POST "+APIPrefix+"/users/password-reset", s.handleUserPasswordReset)
}

// 全部 /users/* 端点仅管理员可用（非管理员 403 auth.forbidden）。

func (s *Server) handleUsersList(w http.ResponseWriter, r *http.Request) {
	if s.requireAdmin(r) == nil {
		return
	}
	list, err := s.users.List(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, list)
}

type userCreateRequest struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

type userCreateResponse struct {
	User            *model.User `json:"user"`
	InitialPassword string      `json:"initial_password"`
}

func (s *Server) handleUserCreate(w http.ResponseWriter, r *http.Request) {
	actor := s.requireAdmin(r)
	if actor == nil {
		return
	}
	var req userCreateRequest
	if aerr := s.decodeJSON(r, &req); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	user, password, aerr := s.users.Create(r.Context(), actor, req.Username, req.DisplayName)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeJSON(w, http.StatusCreated, userCreateResponse{User: user, InitialPassword: password})
}

func (s *Server) handleUserDetail(w http.ResponseWriter, r *http.Request) {
	if s.requireAdmin(r) == nil {
		return
	}
	id, _, aerr := queryUUID(r, "user_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	user, aerr := s.users.Get(r.Context(), id)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeJSON(w, http.StatusOK, user)
}

type userUpdateRequest struct {
	DisplayName *string `json:"display_name"`
	Enabled     *bool   `json:"enabled"`
}

func (s *Server) handleUserUpdate(w http.ResponseWriter, r *http.Request) {
	actor := s.requireAdmin(r)
	if actor == nil {
		return
	}
	id, _, aerr := queryUUID(r, "user_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	var req userUpdateRequest
	if aerr := s.decodeJSON(r, &req); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	user, aerr := s.users.Update(r.Context(), actor, id, req.DisplayName, req.Enabled)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeJSON(w, http.StatusOK, user)
}

type passwordResetResponse struct {
	NewPassword string `json:"new_password"`
}

func (s *Server) handleUserPasswordReset(w http.ResponseWriter, r *http.Request) {
	actor := s.requireAdmin(r)
	if actor == nil {
		return
	}
	id, _, aerr := queryUUID(r, "user_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	password, aerr := s.users.ResetPassword(r.Context(), actor, id)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeJSON(w, http.StatusOK, passwordResetResponse{NewPassword: password})
}
