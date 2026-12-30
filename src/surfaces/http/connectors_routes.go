package http

import (
	"encoding/json"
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
	mux.HandleFunc("POST "+APIPrefix+"/connectors/certificate/issue", s.handleConnectorCertificateIssue)
	mux.HandleFunc("POST "+APIPrefix+"/connector/heartbeat", s.handleConnectorHeartbeat)
	mux.HandleFunc("GET "+APIPrefix+"/ca", s.handleDeploymentCA)
}

// handleDeploymentCA 实现 GET /api/v1/ca：公开、无认证，返回部署 CA/信任链 PEM。
//   - 仅依赖 CA 证书，不依赖 CA 私钥或签发开关；不写审计；
//   - Content-Type: application/pem-certificate-chain；Cache-Control: no-store；
//   - X-Feedstock-CA-SHA256 为首张证书 DER 的 SHA-256 小写 hex；
//   - 未配置 CA 证书或不可用时 503 connector.certificate_unavailable。
func (s *Server) handleDeploymentCA(w http.ResponseWriter, r *http.Request) {
	pemBytes, fingerprint, ok := s.connectors.DeploymentCA()
	if !ok {
		s.writeProblem(w, r, apperr.FromCode(apperr.CodeConnectorCertificateUnavailable))
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/pem-certificate-chain")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Feedstock-CA-SHA256", fingerprint)
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(pemBytes); err != nil {
		s.logger.Error("write deployment CA response failed", "request_id", requestID(r), "error", err.Error())
	}
}

// handleConnectorCertificateIssue 实现 POST /api/v1/connectors/certificate/issue：
//   - 仅当前用户（access JWT 或 PAT）可调用；连接器凭据不能调用；需改密/停用按通用规则 403；
//   - 仅连接器所有者或管理员可签发（服务层裁决，非所有者/不存在 404 resource.not_found）；
//   - 已认证失败写 deny 审计（reason 为 not_found 或错误码）；未认证 401 不写本动作审计；
//   - 成功返回 200 JSON；签发/审计失败不返回证书。
func (s *Server) handleConnectorCertificateIssue(w http.ResponseWriter, r *http.Request) {
	user, _, aerr := s.authenticate(r)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	id, _, qerr := queryUUID(r, "connector_id", true)
	if user.PasswordChangeRequired {
		// queryUUID 失败时 id 为零值；审计 resource 仅带 type=connector。
		s.connectors.AuditCertificateIssueDenied(r.Context(), user, id, apperr.CodeAuthPasswordChangeRequired)
		s.writeProblem(w, r, apperr.FromCode(apperr.CodeAuthPasswordChangeRequired))
		return
	}
	if qerr != nil {
		s.connectors.AuditCertificateIssueDenied(r.Context(), user, id, qerr.Code)
		s.writeProblem(w, r, qerr)
		return
	}
	var req connectors.CertificateIssueRequest
	if derr := s.decodeJSON(r, &req); derr != nil {
		s.connectors.AuditCertificateIssueDenied(r.Context(), user, id, derr.Code)
		s.writeProblem(w, r, derr)
		return
	}
	// 请求来源 IP 只取 TCP 对端（RemoteAddr），不读取也不信任转发头。
	sourceIP := ""
	if network, ok := remoteNetwork(r.RemoteAddr); ok {
		sourceIP = network.IP
	}
	result, aerr := s.connectors.IssueCertificate(r.Context(), user, id, sourceIP, req)
	if aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	s.writeJSON(w, http.StatusOK, result)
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

// connectorCreateRequest 是 /connectors/create 的可选请求体（spec ConnectorCreateRequest）。
// Name 用 RawMessage 以便区分“未提供”与显式 null/非字符串（后者按非法 name 返回 422）。
type connectorCreateRequest struct {
	Name json.RawMessage `json:"name"`
}

// handleConnectorCreate 实现 POST /connectors/create：可选请求体 {name}；空 body/{} 创建未命名连接器；
// 严格解码（未知字段/类型错误/尾随数据 → 422），名称校验与规整由 core 完成。
func (s *Server) handleConnectorCreate(w http.ResponseWriter, r *http.Request) {
	actor := s.requireUser(r)
	if actor == nil {
		return
	}
	var req connectorCreateRequest
	if aerr := s.decodeOptionalJSON(r, &req); aerr != nil {
		s.writeProblem(w, r, aerr)
		return
	}
	var name *string
	if len(req.Name) > 0 {
		var parsed string
		if isJSONNull(req.Name) || json.Unmarshal(req.Name, &parsed) != nil {
			s.writeProblem(w, r, apperr.Validation(apperr.FieldError{Field: "name", Message: "must be a string"}))
			return
		}
		name = &parsed
	}
	conn, credential, aerr := s.connectors.Create(r.Context(), actor, name)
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
