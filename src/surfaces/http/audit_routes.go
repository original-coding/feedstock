package http

import (
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
)

func registerAuditRoutes(mux *http.ServeMux, s *Server) {
	mux.HandleFunc("POST "+APIPrefix+"/audit/query", s.handleAuditQuery)
}

func sortedAuditActions() []string {
	out := make([]string, 0, len(audit.KnownActions))
	for a := range audit.KnownActions {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

// handleAuditQuery 实现 POST /audit/query：任意登录用户；服务端按调用方权限范围过滤
// （admin 全部；其他人见 audit.Query/docs/current.md 第 11 节）。审计查询本身不写审计；不提供更新/删除。
func (s *Server) handleAuditQuery(w http.ResponseWriter, r *http.Request) {
	user := s.requireUser(r)
	if user == nil {
		return
	}
	var filter audit.QueryFilter

	// 按契约校验参数形态：action / decision / from / to / page / page_size 在查询层校验；
	// actor_id/resource_type/resource_id 为字符串，由 QueryFilter.Validate 校验资源类型枚举。
	if v, present, aerr := queryEnum(r, "action", false, sortedAuditActions()...); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	} else if present {
		filter.Action = v
	}
	if v, present, aerr := queryEnum(r, "decision", false,
		"allow", "deny", "pending", "recorded", "expired"); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	} else if present {
		filter.Decision = v
	}
	if v, present, aerr := queryString(r, "actor_id", false, 256); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	} else if present {
		filter.ActorID = v
	}
	// actor_username：可选；去首尾空白后 1..64 字符，按当前用户记录精确匹配 username。
	if v, present, aerr := queryString(r, "actor_username", false, 0); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	} else if present {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" || utf8.RuneCountInString(trimmed) > 64 || strings.ContainsRune(trimmed, 0) {
			s.writeProblem(w, r, apperr.Validation(apperr.FieldError{Field: "actor_username", Message: "must be 1..64 characters"}))
			return
		}
		filter.ActorUsername = trimmed
	}
	if v, present, aerr := queryString(r, "resource_type", false, 64); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	} else if present {
		filter.ResourceType = v
	}
	if v, present, aerr := queryString(r, "resource_id", false, 256); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	} else if present {
		filter.ResourceID = v
	}
	if t, present, aerr := queryTime(r, "from", false); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	} else if present {
		filter.From = &t
	}
	if t, present, aerr := queryTime(r, "to", false); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	} else if present {
		filter.To = &t
	}
	page, pageSize, aerr := parsePage(r, audit.DefaultPageSize)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	filter.Page = page
	filter.PageSize = pageSize

	result, err := s.deps.Audit.Query(r.Context(), user, filter)
	if err != nil {
		if aerr, ok := apperr.As(err); ok {
			s.writeProblem(w, r, aerr)
			return
		}
		s.writeError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, result)
}
