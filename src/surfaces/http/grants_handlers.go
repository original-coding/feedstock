package http

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/grants"
)

// grantsService 构造授权服务（无状态，按请求构造即可；background.go 亦复用）。
func (s *Server) grantsService() *grants.Service {
	return grants.NewService(s.deps.Pool, s.deps.Clock, s.cfg, s.deps.Audit, s.logger)
}

// handleGrantsList 实现 POST /grants/list：任意登录用户；服务端按权限范围过滤，支持
// state/resource_type/resource_id/subject_type/subject_id/action 过滤（AND）。
func (s *Server) handleGrantsList(w http.ResponseWriter, r *http.Request) {
	actor := s.requireUser(r)
	if actor == nil {
		return
	}
	var f grants.ListFilter
	if v, present, aerr := queryEnum(r, "state", false, "pending", "active", "rejected", "revoked", "expired"); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	} else if present {
		f.State = v
	}
	if v, present, aerr := queryEnum(r, "resource_type", false, "project", "file"); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	} else if present {
		f.ResourceType = v
	}
	if id, present, aerr := queryUUID(r, "resource_id", false); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	} else if present {
		f.ResourceID = &id
	}
	if v, present, aerr := queryEnum(r, "subject_type", false, "user", "group"); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	} else if present {
		f.SubjectType = v
	}
	if id, present, aerr := queryUUID(r, "subject_id", false); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	} else if present {
		f.SubjectID = &id
	}
	if v, present, aerr := queryEnum(r, "action", false, "view", "fetch_raw", "manage_grants"); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	} else if present {
		f.Action = v
	}
	list, aerr := s.grantsService().List(r.Context(), actor, f)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeJSON(w, http.StatusOK, list)
}

// handleGrantSubjectCandidates 实现 POST /grants/subject-candidates：任意登录用户可调用，
// 但仅资源所有者、管理员或有效 manage_grants 持有者可获得候选（其他返回 403 access.denied）。
func (s *Server) handleGrantSubjectCandidates(w http.ResponseWriter, r *http.Request) {
	actor := s.requireUser(r)
	if actor == nil {
		return
	}
	list, aerr := s.grantsService().SubjectCandidates(r.Context(), actor)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeJSON(w, http.StatusOK, list)
}

// handleGrantCreate 实现 POST /grants/create：严格 JSON 校验；成功 201 + Grant。
func (s *Server) handleGrantCreate(w http.ResponseWriter, r *http.Request) {
	actor := s.requireUser(r)
	if actor == nil {
		return
	}
	var req grants.CreateRequest
	if aerr := s.decodeJSON(r, &req); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	g, aerr := s.grantsService().Create(r.Context(), actor, req)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeJSON(w, http.StatusCreated, g)
}

// grantDecisionRequest 是 approve/reject 的可选请求体（spec GrantDecisionRequest）。
type grantDecisionRequest struct {
	Reason *string `json:"reason"`
}

// decodeOptionalJSON 严格解码可选 JSON body：空 body/纯空白视为未提供；未知字段、
// 类型错误、尾随数据映射 422 validation.failed。
func (s *Server) decodeOptionalJSON(r *http.Request, dst any) *apperr.Error {
	if r.Body == nil {
		return nil
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	err := dec.Decode(dst)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return decodeError(err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return apperr.Validation(apperr.FieldError{Field: "body", Message: "unexpected trailing data"})
	}
	return nil
}

// parseDecisionReason 解码 approve/reject 的可选 body 并校验 reason 长度（≤1024 rune）。
func (s *Server) parseDecisionReason(r *http.Request) (string, *apperr.Error) {
	var req grantDecisionRequest
	if aerr := s.decodeOptionalJSON(r, &req); aerr != nil {
		return "", aerr
	}
	if req.Reason == nil {
		return "", nil
	}
	trimmed := strings.TrimSpace(*req.Reason)
	if utf8.RuneCountInString(trimmed) > 1024 {
		return "", apperr.Validation(apperr.FieldError{Field: "reason", Message: "must be at most 1024 characters"})
	}
	return trimmed, nil
}

func (s *Server) handleGrantApprove(w http.ResponseWriter, r *http.Request) {
	actor := s.requireUser(r)
	if actor == nil {
		return
	}
	grantID, _, aerr := queryUUID(r, "grant_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	reason, aerr := s.parseDecisionReason(r)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	g, aerr := s.grantsService().Approve(r.Context(), actor, grantID, reason)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeJSON(w, http.StatusOK, g)
}

func (s *Server) handleGrantReject(w http.ResponseWriter, r *http.Request) {
	actor := s.requireUser(r)
	if actor == nil {
		return
	}
	grantID, _, aerr := queryUUID(r, "grant_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	reason, aerr := s.parseDecisionReason(r)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	g, aerr := s.grantsService().Reject(r.Context(), actor, grantID, reason)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeJSON(w, http.StatusOK, g)
}

func (s *Server) handleGrantRevoke(w http.ResponseWriter, r *http.Request) {
	actor := s.requireUser(r)
	if actor == nil {
		return
	}
	grantID, _, aerr := queryUUID(r, "grant_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	g, aerr := s.grantsService().Revoke(r.Context(), actor, grantID)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeJSON(w, http.StatusOK, g)
}
