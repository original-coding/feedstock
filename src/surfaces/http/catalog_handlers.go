package http

import (
	"bytes"
	"encoding/json"
	"net/http"

	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/catalog"
	"github.com/original-coding/feedstock/src/core/model"
)

func (s *Server) catalogService() *catalog.Service {
	offlineAfter := s.cfg.ConnectorOfflineAfter
	return catalog.NewService(s.deps.Pool, s.deps.Clock, s.deps.Audit, s.deps.Embedder, offlineAfter, s.logger)
}

// handleProjectDetail 实现 POST /projects/detail?project_id=：
// 用户认证；返回调用方可见项目与可见文件（含 access_status）；不可见/不存在 → 404。
func (s *Server) handleProjectDetail(w http.ResponseWriter, r *http.Request) {
	actor := s.requireUser(r)
	if actor == nil {
		return
	}
	projectID, _, aerr := queryUUID(r, "project_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	detail, err := s.catalogService().ProjectDetail(r.Context(), actor, projectID)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, detail)
}

// handleProjectUpdate 实现 POST /projects/update?project_id=：
// 严格解码 ProjectPatch（未知字段/类型错误/null → 422 validation.failed）；
// 权限边界、重嵌入与审计由 catalog.Service 处理。
func (s *Server) handleProjectUpdate(w http.ResponseWriter, r *http.Request) {
	actor := s.requireUser(r)
	if actor == nil {
		return
	}
	projectID, _, aerr := queryUUID(r, "project_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	patch, aerr := s.decodeProjectPatch(r)
	if aerr != nil {
		// 严格解码/类型错误也记 project.update deny 审计（取值校验失败的审计由 service 写）。
		s.writeAudit(r, audit.Event{
			Actor:    actorUser(actor),
			Action:   audit.ActionProjectUpdate,
			Resource: audit.Resource{Type: model.ResourceTypeProject, ID: projectID.String()},
			Decision: model.DecisionDeny,
			Reason:   aerr.Code,
		})
		s.writeProblem(w, r, aerr)
		return
	}
	detail, err := s.catalogService().UpdateProject(r.Context(), actor, projectID, patch)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, detail)
}

// handleProjectDelete 实现 POST /projects/delete?project_id=：
// 仅项目所有者/管理员可删除；清理中心目录、索引、关联授权与 ticket，不删除连接器原始数据。
func (s *Server) handleProjectDelete(w http.ResponseWriter, r *http.Request) {
	actor := s.requireUser(r)
	if actor == nil {
		return
	}
	projectID, _, aerr := queryUUID(r, "project_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	if err := s.catalogService().DeleteProject(r.Context(), actor, projectID); err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleFileUpdate 实现 POST /files/update?file_id=：
// 严格解码 FilePatch；权限边界、重嵌入与审计由 catalog.Service 处理。
func (s *Server) handleFileUpdate(w http.ResponseWriter, r *http.Request) {
	actor := s.requireUser(r)
	if actor == nil {
		return
	}
	fileID, _, aerr := queryUUID(r, "file_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	patch, aerr := s.decodeFilePatch(r)
	if aerr != nil {
		s.writeAudit(r, audit.Event{
			Actor:    actorUser(actor),
			Action:   audit.ActionFileUpdate,
			Resource: audit.Resource{Type: model.ResourceTypeFile, ID: fileID.String()},
			Decision: model.DecisionDeny,
			Reason:   aerr.Code,
		})
		s.writeProblem(w, r, aerr)
		return
	}
	detail, err := s.catalogService().UpdateFile(r.Context(), actor, fileID, patch)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, detail)
}

// decodeProjectPatch 严格解析 ProjectPatch：
//   - 未知字段 → 422 validation.failed（field=<字段名>, code=unknown_field）；
//   - null/类型不符 → 422 validation.failed（字段级错误）；
//   - 字段取值约束（非空、长度、枚举、至少一个字段）由 catalog.ValidateProjectPatch 校验。
func (s *Server) decodeProjectPatch(r *http.Request) (catalog.ProjectPatch, *apperr.Error) {
	var patch catalog.ProjectPatch
	raw := map[string]json.RawMessage{}
	if aerr := s.decodeJSON(r, &raw); aerr != nil {
		return patch, aerr
	}
	if raw == nil {
		return patch, apperr.Validation(apperr.FieldError{Field: "body", Message: "request body must be a JSON object"})
	}
	var fields []apperr.FieldError
	for k := range raw {
		switch k {
		case "project_summary", "tags", "discoverability":
		default:
			fields = append(fields, apperr.FieldError{Field: k, Message: "unknown field", Code: "unknown_field"})
		}
	}
	if v, ok := raw["project_summary"]; ok {
		if isJSONNull(v) {
			fields = append(fields, apperr.FieldError{Field: "project_summary", Message: "must be a string"})
		} else {
			var sVal string
			if err := json.Unmarshal(v, &sVal); err != nil {
				fields = append(fields, apperr.FieldError{Field: "project_summary", Message: "must be a string"})
			} else {
				patch.ProjectSummary = &sVal
			}
		}
	}
	if v, ok := raw["tags"]; ok {
		if isJSONNull(v) {
			fields = append(fields, apperr.FieldError{Field: "tags", Message: "must be an array of strings"})
		} else {
			var tags []string
			if err := json.Unmarshal(v, &tags); err != nil {
				fields = append(fields, apperr.FieldError{Field: "tags", Message: "must be an array of strings"})
			} else {
				if tags == nil {
					tags = []string{}
				}
				patch.Tags = &tags
			}
		}
	}
	if v, ok := raw["discoverability"]; ok {
		if isJSONNull(v) {
			fields = append(fields, apperr.FieldError{Field: "discoverability", Message: "must be a string"})
		} else {
			var sVal string
			if err := json.Unmarshal(v, &sVal); err != nil {
				fields = append(fields, apperr.FieldError{Field: "discoverability", Message: "must be a string"})
			} else {
				patch.Discoverability = &sVal
			}
		}
	}
	if len(fields) > 0 {
		return patch, apperr.Validation(fields...)
	}
	if patch.IsEmpty() {
		return patch, apperr.Validation(apperr.FieldError{Field: "body", Message: "at least one field is required"})
	}
	return patch, nil
}

// decodeFilePatch 严格解析 FilePatch（规则同 decodeProjectPatch）。
func (s *Server) decodeFilePatch(r *http.Request) (catalog.FilePatch, *apperr.Error) {
	var patch catalog.FilePatch
	raw := map[string]json.RawMessage{}
	if aerr := s.decodeJSON(r, &raw); aerr != nil {
		return patch, aerr
	}
	if raw == nil {
		return patch, apperr.Validation(apperr.FieldError{Field: "body", Message: "request body must be a JSON object"})
	}
	var fields []apperr.FieldError
	for k := range raw {
		switch k {
		case "summary", "discoverability":
		default:
			fields = append(fields, apperr.FieldError{Field: k, Message: "unknown field", Code: "unknown_field"})
		}
	}
	if v, ok := raw["summary"]; ok {
		if isJSONNull(v) {
			fields = append(fields, apperr.FieldError{Field: "summary", Message: "must be a string"})
		} else {
			var sVal string
			if err := json.Unmarshal(v, &sVal); err != nil {
				fields = append(fields, apperr.FieldError{Field: "summary", Message: "must be a string"})
			} else {
				patch.Summary = &sVal
			}
		}
	}
	if v, ok := raw["discoverability"]; ok {
		if isJSONNull(v) {
			fields = append(fields, apperr.FieldError{Field: "discoverability", Message: "must be a string"})
		} else {
			var sVal string
			if err := json.Unmarshal(v, &sVal); err != nil {
				fields = append(fields, apperr.FieldError{Field: "discoverability", Message: "must be a string"})
			} else {
				patch.Discoverability = &sVal
			}
		}
	}
	if len(fields) > 0 {
		return patch, apperr.Validation(fields...)
	}
	if patch.IsEmpty() {
		return patch, apperr.Validation(apperr.FieldError{Field: "body", Message: "at least one field is required"})
	}
	return patch, nil
}

func isJSONNull(v json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(v), []byte("null"))
}
