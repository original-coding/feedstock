package http

import (
	"net/http"

	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/connectors"
)

func registerConnectorRoutes(mux *http.ServeMux, s *Server) {
	mux.HandleFunc("POST "+APIPrefix+"/connectors/list", s.handleConnectorsList)
	mux.HandleFunc("POST "+APIPrefix+"/connectors/create", s.handleConnectorCreate)
	mux.HandleFunc("POST "+APIPrefix+"/connectors/detail", s.handleConnectorDetail)
	mux.HandleFunc("POST "+APIPrefix+"/connectors/credential/reset", s.handleConnectorCredentialReset)
	mux.HandleFunc("POST "+APIPrefix+"/connectors/credential/revoke", s.handleConnectorCredentialRevoke)
	mux.HandleFunc("POST "+APIPrefix+"/connector/heartbeat", s.handleConnectorHeartbeat)
}

func (s *Server) handleConnectorsList(w http.ResponseWriter, r *http.Request) {
	actor := s.requireUser(r)
	if actor == nil {
		return
	}
	list, err := s.connectors.List(r.Context(), actor)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, list)
}

type connectorCreateResponse struct {
	Connector  any    `json:"connector"`
	Credential string `json:"credential"`
}

func (s *Server) handleConnectorCreate(w http.ResponseWriter, r *http.Request) {
	actor := s.requireUser(r)
	if actor == nil {
		return
	}
	conn, credential, aerr := s.connectors.Create(r.Context(), actor)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeJSON(w, http.StatusCreated, connectorCreateResponse{Connector: conn, Credential: credential})
}

func (s *Server) handleConnectorDetail(w http.ResponseWriter, r *http.Request) {
	actor := s.requireUser(r)
	if actor == nil {
		return
	}
	id, _, aerr := queryUUID(r, "connector_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	conn, aerr := s.connectors.Get(r.Context(), actor, id)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeJSON(w, http.StatusOK, conn)
}

type connectorCredentialResetResponse struct {
	ConnectorID string `json:"connector_id"`
	Credential  string `json:"credential"`
}

func (s *Server) handleConnectorCredentialReset(w http.ResponseWriter, r *http.Request) {
	actor := s.requireUser(r)
	if actor == nil {
		return
	}
	id, _, aerr := queryUUID(r, "connector_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	credential, aerr := s.connectors.ResetCredential(r.Context(), actor, id)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeJSON(w, http.StatusOK, connectorCredentialResetResponse{ConnectorID: id.String(), Credential: credential})
}

func (s *Server) handleConnectorCredentialRevoke(w http.ResponseWriter, r *http.Request) {
	actor := s.requireUser(r)
	if actor == nil {
		return
	}
	id, _, aerr := queryUUID(r, "connector_id", true)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	if aerr := s.connectors.RevokeCredential(r.Context(), actor, id); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeNoContent(w)
}

type heartbeatRequest struct {
	SchemaVersion     string `json:"schema_version"`
	FetchURL          string `json:"fetch_url"`
	SoftwareVersion   string `json:"software_version"`
	DiskCapacityBytes *int64 `json:"disk_capacity_bytes"`
	DiskUsedBytes     *int64 `json:"disk_used_bytes"`
}

// handleConnectorHeartbeat 实现 POST /connector/heartbeat：
//   - 仅连接器凭据（X-Feedstock-Connector-Token）认证；
//   - 严格校验 schema_version、字段与类型（未知字段 → 422 validation.failed；
//     schema_version 缺失或不等于 "1" → 422 version.unsupported）；
//   - 更新 last_seen/fetch_url/software_version/disk_*；返回 204；不写审计。
func (s *Server) handleConnectorHeartbeat(w http.ResponseWriter, r *http.Request) {
	conn := s.requireConnector(r)
	if conn == nil {
		return
	}
	var req heartbeatRequest
	if aerr := s.decodeJSON(r, &req); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	if req.SchemaVersion != "1" {
		s.writeProblem(w, r, apperr.New(apperr.CodeVersionUnsupported, `schema_version must be "1"`))
		return
	}
	in := connectors.HeartbeatInput{
		FetchURL:          req.FetchURL,
		SoftwareVersion:   req.SoftwareVersion,
		DiskCapacityBytes: req.DiskCapacityBytes,
		DiskUsedBytes:     req.DiskUsedBytes,
	}
	if aerr := connectors.ValidateHeartbeat(in); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	if aerr := s.connectors.Heartbeat(r.Context(), conn.ConnectorID, in); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeNoContent(w)
}
