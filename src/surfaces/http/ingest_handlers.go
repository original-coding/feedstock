package http

import (
	"net/http"

	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/ingest"
	"github.com/original-coding/feedstock/src/core/model"
)

// handleConnectorIngest 实现 POST /connector/ingest：
//   - 先校验连接器凭据（X-Feedstock-Connector-Token），再校验用户 PAT/JWT（Bearer）；
//     两者都有效才继续；connector_id 由连接器凭据确定；
//   - 请求体严格解码（未知字段/类型错误/畸形/空 body/超限 → ingest.invalid_snapshot）；
//   - 校验顺序、错误码、权限、锁、幂等、密级、嵌入、事务与审计由 ingest.Service 处理。
func (s *Server) handleConnectorIngest(w http.ResponseWriter, r *http.Request) {
	conn := s.requireConnector(r)
	if conn == nil {
		return
	}
	actor := s.requireUser(r)
	if actor == nil {
		return
	}

	var input ingest.ManifestInput
	if aerr := s.decodeJSON(r, &input); aerr != nil {
		mapped := ingest.InvalidSnapshotFromDecode(aerr)
		s.writeAudit(r, audit.Event{
			Actor:  actorUser(actor),
			Action: audit.ActionIngestSubmit,
			Resource: audit.Resource{
				Type:        model.ResourceTypeProject,
				ConnectorID: conn.ConnectorID.String(),
			},
			Decision: model.DecisionDeny,
			Reason:   mapped.Code,
		})
		s.writeProblem(w, r, mapped)
		return
	}

	svc := ingest.NewService(s.deps.Pool, s.deps.Clock, s.deps.Audit, s.deps.Embedder, s.logger)
	result, err := svc.Ingest(r.Context(), actor, conn, &input)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, result)
}
