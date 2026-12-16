package http

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/search"
)

func (s *Server) searchService() *search.Service {
	return search.NewService(s.deps.Pool, s.deps.Clock, s.deps.Audit, s.deps.Embedder,
		search.Options{
			SemanticMinScore: s.cfg.SemanticMinScore,
			MetadataMinScore: s.cfg.MetadataMinScore,
			RRFK:             s.cfg.RRFK,
			CandidateK:       s.cfg.CandidateK,
			LexicalWeight:    s.cfg.LexicalWeight,
			MetadataWeight:   s.cfg.MetadataWeight,
			SemanticWeight:   s.cfg.SemanticWeight,
		}, s.cfg.ConnectorOfflineAfter, s.logger)
}

// handleSearch 实现 POST /search：严格校验全部查询参数（非法 UUID/时间/枚举/分页/
// 长度 → 422 validation.failed），再交由 search.Service 执行可见性过滤、匹配、排序与分页。
func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	actor := s.requireUser(r)
	if actor == nil {
		return
	}
	params := search.Params{SearchMode: search.ModeHybrid, Page: 1, PageSize: search.DefaultPageSize}
	fields := []apperr.FieldError{}

	// q：可选；trim 后为空视为无 q；长度（按码点）1..2048。
	if v, present, aerr := queryString(r, "q", false, 0); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	} else if present {
		if utf8.RuneCountInString(v) > 2048 {
			fields = append(fields, apperr.FieldError{Field: "q", Message: "must be at most 2048 characters"})
		} else {
			params.Query = v
		}
	}

	// search_mode：始终校验枚举（即使无 q）；默认 hybrid。
	if v, present, aerr := queryEnum(r, "search_mode", false, search.ModeHybrid, search.ModeKeyword, search.ModeSemantic); aerr != nil {
		if aerr != nil {
			fields = append(fields, aerr.Fields...)
		}
	} else if present {
		params.SearchMode = v
	}

	if id, present, aerr := queryUUID(r, "connector_id", false); aerr != nil {
		fields = append(fields, aerr.Fields...)
	} else if present {
		params.ConnectorID = &id
	}

	if vals, ok := r.URL.Query()["tag"]; ok {
		for _, tag := range vals {
			if tag == "" || strings.ContainsRune(tag, 0) || utf8.RuneCountInString(tag) > 64 {
				fields = append(fields, apperr.FieldError{Field: "tag", Message: "each tag must be 1..64 characters and must not contain NUL"})
				continue
			}
			params.Tags = append(params.Tags, tag)
		}
	}

	if v, present, aerr := queryEnum(r, "classification", false, "L1", "L2"); aerr != nil {
		fields = append(fields, aerr.Fields...)
	} else if present {
		params.Classification = v
	}

	if v, present, aerr := queryString(r, "project_name", false, 0); aerr != nil {
		fields = append(fields, aerr.Fields...)
	} else if present {
		if v == "" || utf8.RuneCountInString(v) > 200 {
			fields = append(fields, apperr.FieldError{Field: "project_name", Message: "must be 1..200 characters"})
		} else {
			params.ProjectName = &v
		}
	}

	if v, present, aerr := queryString(r, "path", false, 0); aerr != nil {
		fields = append(fields, aerr.Fields...)
	} else if present {
		if v == "" || utf8.RuneCountInString(v) > 4096 {
			fields = append(fields, apperr.FieldError{Field: "path", Message: "must be 1..4096 characters"})
		} else {
			params.Path = &v
		}
	}

	if t, present, aerr := queryTime(r, "updated_from", false); aerr != nil {
		fields = append(fields, aerr.Fields...)
	} else if present {
		params.UpdatedFrom = &t
	}
	if t, present, aerr := queryTime(r, "updated_to", false); aerr != nil {
		fields = append(fields, aerr.Fields...)
	} else if present {
		params.UpdatedTo = &t
	}
	if params.UpdatedFrom != nil && params.UpdatedTo != nil && params.UpdatedFrom.After(*params.UpdatedTo) {
		fields = append(fields, apperr.FieldError{Field: "updated_from", Message: "must not be after updated_to"})
	}

	if v, present, aerr := queryEnum(r, "access_status", false,
		"owner", "direct", "granted", "pending", "requestable"); aerr != nil {
		fields = append(fields, aerr.Fields...)
	} else if present {
		params.AccessStatus = v
	}

	page, pageSize, aerr := parsePage(r, search.DefaultPageSize)
	if aerr != nil {
		fields = append(fields, aerr.Fields...)
	} else {
		params.Page = page
		params.PageSize = pageSize
	}

	// T22 查询时检索参数（全部可选；未传使用系统默认；仅影响本次请求）。
	if v, present, aerr := queryInt(r, "top_k", false, 1, search.MaxPageSize); aerr != nil {
		fields = append(fields, aerr.Fields...)
	} else if present {
		_, pagePresent := r.URL.Query()["page"]
		_, pageSizePresent := r.URL.Query()["page_size"]
		switch {
		case pageSizePresent:
			fields = append(fields, apperr.FieldError{Field: "top_k", Message: "cannot be combined with page_size"})
		case pagePresent && page != 1:
			fields = append(fields, apperr.FieldError{Field: "top_k", Message: "cannot be combined with page > 1"})
		default:
			params.TopK = &v
			params.Page = 1
			params.PageSize = v
		}
	}
	if v, present, aerr := queryInt(r, "candidate_k", false, 1, 500); aerr != nil {
		fields = append(fields, aerr.Fields...)
	} else if present {
		params.CandidateK = &v
	}
	if v, present, aerr := queryInt(r, "rrf_k", false, 1, 1000); aerr != nil {
		fields = append(fields, aerr.Fields...)
	} else if present {
		params.RRFK = &v
	}
	for _, p := range []struct {
		name string
		dst  **float64
	}{
		{"semantic_min_score", &params.SemanticMinScore},
		{"metadata_min_score", &params.MetadataMinScore},
	} {
		if v, present, aerr := queryFloat(r, p.name, false, 0, 1); aerr != nil {
			fields = append(fields, aerr.Fields...)
		} else if present {
			val := v
			*p.dst = &val
		}
	}
	for _, p := range []struct {
		name string
		dst  **float64
	}{
		{"lexical_weight", &params.LexicalWeight},
		{"metadata_weight", &params.MetadataWeight},
		{"semantic_weight", &params.SemanticWeight},
	} {
		if v, present, aerr := queryFloat(r, p.name, false, 0, 5); aerr != nil {
			fields = append(fields, aerr.Fields...)
		} else if present {
			val := v
			*p.dst = &val
		}
	}

	if len(fields) > 0 {
		s.writeProblem(w, r, apperr.Validation(fields...))
		return
	}

	result, err := s.searchService().Search(r.Context(), actor, params)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, result)
}
