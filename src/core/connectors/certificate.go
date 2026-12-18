package connectors

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
	connectorcert "github.com/original-coding/feedstock/src/core/connectors/cert"
	"github.com/original-coding/feedstock/src/core/model"
)

// certificateManager 惰性加载并缓存部署 CA 材料与签发策略。
// 生产启动前 ValidateForServe 已校验配置；这里的惰性加载让测试可在启动后注入配置，
// 且任何加载失败都使签发失败关闭（503），不会静默签发或降级。
type certificateManager struct {
	cfg    *app.Config
	logger *slog.Logger
	once   sync.Once
	ca     *connectorcert.DeploymentCA
	caErr  error
	policy *connectorcert.Policy
	polErr error
}

func newCertificateManager(cfg *app.Config, logger *slog.Logger) *certificateManager {
	return &certificateManager{cfg: cfg, logger: logger}
}

func (m *certificateManager) load() {
	m.once.Do(func() {
		if m.cfg == nil {
			m.polErr = errors.New("connector certificate configuration is missing")
			return
		}
		m.policy, m.polErr = connectorcert.NewPolicy(connectorcert.Settings{
			TTL:            m.cfg.ConnectorCertTTL,
			AllowedDomains: m.cfg.ConnectorCertAllowedDomains,
			AllowedCIDRs:   m.cfg.ConnectorCertAllowedCIDRs,
			MaxSANs:        m.cfg.ConnectorCertMaxSANs,
		})
		m.ca, m.caErr = connectorcert.LoadCA(m.cfg.ConnectorCACertFile, m.cfg.ConnectorCAKeyFile)
		if m.logger != nil {
			switch {
			case m.polErr != nil:
				m.logger.Warn("connector certificate policy unavailable", "error", m.polErr.Error())
			case m.caErr != nil:
				m.logger.Warn("deployment CA material unavailable", "error", m.caErr.Error())
			}
		}
	})
}

// signingEnabled 返回可用于签发的 CA 与策略；未启用或配置无效时 ok=false。
func (m *certificateManager) signingEnabled() (*connectorcert.DeploymentCA, *connectorcert.Policy, bool) {
	m.load()
	if m.polErr != nil || m.policy == nil {
		return nil, nil, false
	}
	if m.caErr != nil || m.ca == nil || !m.ca.Enabled || m.ca.Signer == nil || len(m.ca.Certs) == 0 {
		return nil, nil, false
	}
	return m.ca, m.policy, true
}

// deploymentCA 返回公开 CA/信任链 PEM 与指纹；仅依赖 CA 证书，不依赖私钥或签发开关。
func (m *certificateManager) deploymentCA() ([]byte, string, bool) {
	m.load()
	if m.ca == nil || len(m.ca.PEM) == 0 || m.ca.Fingerprint == "" {
		return nil, "", false
	}
	return m.ca.PEM, m.ca.Fingerprint, true
}

// CertificateIssueRequest 是 POST /connectors/certificate/issue 的请求体
// （spec/schemas/connector-certificate-request.json；JSON 严格解码在 HTTP 层完成）。
type CertificateIssueRequest struct {
	SchemaVersion   string   `json:"schema_version"`
	PublicKeyPEM    string   `json:"public_key_pem"`
	SubjectAltNames []string `json:"subject_alt_names"`
}

// CertificateIssueResult 是签发成功响应体（spec/schemas/connector-certificate-response.json）。
type CertificateIssueResult struct {
	SchemaVersion     string `json:"schema_version"`
	CertificatePEM    string `json:"certificate_pem"`
	CACertificatePEM  string `json:"ca_certificate_pem"`
	FingerprintSHA256 string `json:"fingerprint_sha256"`
	ExpiresAt         string `json:"expires_at"`
}

// DeploymentCA 返回部署 CA/信任链 PEM 与首张证书的 SHA-256 指纹（供 GET /api/v1/ca）。
// 未配置 CA 证书或 CA 证书不可用时 ok=false。
func (s *Service) DeploymentCA() (pemBytes []byte, fingerprint string, ok bool) {
	if s == nil || s.certs == nil {
		return nil, "", false
	}
	return s.certs.deploymentCA()
}

// IssueCertificate 为连接器签发部署 CA 信任的 TLS 服务器证书。
//
// 权限：仅连接器所有者或管理员；非所有者/不存在按不可见处理（404 resource.not_found）。
// SAN 范围策略与中心身份排除见 docs/adr/0011-deployment-ca-and-connector-enrollment.md。
// sourceIP 是中心接收请求的 TCP 对端 IP（由 HTTP 层从 RemoteAddr 提取，不信任转发头）。
//
// 审计：成功在返回证书前同步写入 connector.certificate_issue / allow / ok；审计失败返回
// 500 internal.error 且不返回证书。已认证请求失败尽力写 deny（reason 为 not_found 或错误码）。
func (s *Service) IssueCertificate(ctx context.Context, actor *model.User, connectorID uuid.UUID, sourceIP string, req CertificateIssueRequest) (*CertificateIssueResult, *apperr.Error) {
	if actor == nil {
		return nil, apperr.FromCode(apperr.CodeAuthLoginRequired)
	}

	// 1. 所有权/存在性：先于签发开关，避免向非所有者泄露配置状态。
	conn, err := s.getInternal(ctx, connectorID)
	if err != nil {
		s.logger.Error("get connector for certificate issue failed", "error", err.Error())
		s.auditCertificateIssueDenied(ctx, actor, connectorID, apperr.CodeInternalError)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if conn == nil || (!actor.IsAdmin && conn.OwnerID != actor.UserID) {
		s.auditCertificateIssueDenied(ctx, actor, connectorID, "not_found")
		return nil, apperr.FromCode(apperr.CodeResourceNotFound)
	}

	// 2. 签发开关/CA 材料不可用：503，不混用 validation.failed。
	if s.certs == nil {
		s.auditCertificateIssueDenied(ctx, actor, connectorID, apperr.CodeConnectorCertificateUnavailable)
		return nil, apperr.FromCode(apperr.CodeConnectorCertificateUnavailable)
	}
	ca, policy, ok := s.certs.signingEnabled()
	if !ok {
		s.auditCertificateIssueDenied(ctx, actor, connectorID, apperr.CodeConnectorCertificateUnavailable)
		return nil, apperr.FromCode(apperr.CodeConnectorCertificateUnavailable)
	}

	// 3. schema_version：缺失或不等于 "1" → version.unsupported。
	if req.SchemaVersion != "1" {
		s.auditCertificateIssueDenied(ctx, actor, connectorID, apperr.CodeVersionUnsupported)
		return nil, apperr.New(apperr.CodeVersionUnsupported, `schema_version must be "1"`)
	}

	// 4. 公钥与 SAN 语法/数量/规范化重复校验（聚合字段错误）。
	var fields []apperr.FieldError
	pub, pubErr := connectorcert.ParsePublicKeyPEM(req.PublicKeyPEM)
	if pubErr != nil {
		fields = append(fields, *pubErr)
	}
	sans, sanFields := connectorcert.ParseSANs(req.SubjectAltNames, policy.MaxSANs)
	fields = append(fields, sanFields...)
	if len(fields) > 0 {
		s.auditCertificateIssueDenied(ctx, actor, connectorID, apperr.CodeValidationFailed)
		return nil, apperr.Validation(fields...)
	}

	// 5. 中心访问身份由 WEB_ORIGIN 主机 + TLS_CERT_FILE 非 loopback SAN 推导；
	// 无法推导时失败关闭，绝不跳过中心身份排除。
	webOrigin, tlsCertFile := "", ""
	if s.cfg != nil {
		webOrigin, tlsCertFile = s.cfg.WebOrigin, s.cfg.TLSCertFile
	}
	identity, err := connectorcert.BuildCenterIdentity(webOrigin, tlsCertFile)
	if err != nil {
		s.logger.Error("derive center identity for certificate issue failed", "error", err.Error())
		s.auditCertificateIssueDenied(ctx, actor, connectorID, apperr.CodeInternalError)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}

	// 6. SAN 范围裁决：保留名 → loopback → 中心身份 → 来源 IP → 允许域名 → 允许 CIDR → 拒绝。
	var peerIP net.IP
	if sourceIP != "" {
		peerIP = net.ParseIP(sourceIP)
	}
	var denied []apperr.FieldError
	for i, san := range sans {
		decision := policy.Decide(san, peerIP, identity)
		if decision.Allowed {
			continue
		}
		denied = append(denied, apperr.FieldError{
			Field:   fmt.Sprintf("subject_alt_names[%d]", i),
			Message: decision.Message,
			Code:    decision.Code,
		})
	}
	if len(denied) > 0 {
		s.auditCertificateIssueDenied(ctx, actor, connectorID, apperr.CodeConnectorCertificateSANNotAllowed)
		e := apperr.New(apperr.CodeConnectorCertificateSANNotAllowed, "")
		e.Fields = denied
		return nil, e
	}

	// 7. 在内存中签发叶子证书（notBefore=now-5m，notAfter=now+TTL）。
	issued, err := ca.IssueLeaf(pub, sans, s.clock.Now(), policy.TTL)
	if err != nil {
		s.logger.Error("issue connector certificate failed", "error", err.Error())
		s.auditCertificateIssueDenied(ctx, actor, connectorID, apperr.CodeInternalError)
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}

	// 8. 成功签发必须先完成 allow 审计写入再返回证书；审计失败不返回证书。
	if s.audit == nil {
		s.logger.Error("audit writer is not configured; refusing to return certificate")
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	if err := s.audit.Write(ctx, audit.Event{
		Actor:    actorRef(actor),
		Action:   audit.ActionConnectorCertificateIssue,
		Resource: audit.Resource{Type: "connector", ID: connectorID.String()},
		Decision: model.DecisionAllow,
		Reason:   "ok",
	}); err != nil {
		s.logger.Error("audit connector certificate issue failed", "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}

	return &CertificateIssueResult{
		SchemaVersion:     "1",
		CertificatePEM:    string(issued.CertificatePEM),
		CACertificatePEM:  string(ca.PEM),
		FingerprintSHA256: issued.Fingerprint,
		ExpiresAt:         issued.NotAfter.UTC().Format(time.RFC3339),
	}, nil
}

// AuditCertificateIssueDenied 供 HTTP 层在认证通过但请求解析/前置校验失败时写 deny 审计。
// connectorID 为 uuid.Nil 时 resource 只带 type=connector（无 id）。
func (s *Service) AuditCertificateIssueDenied(ctx context.Context, actor *model.User, connectorID uuid.UUID, reason string) {
	s.auditCertificateIssueDenied(ctx, actor, connectorID, reason)
}

func (s *Service) auditCertificateIssueDenied(ctx context.Context, actor *model.User, connectorID uuid.UUID, reason string) {
	if actor == nil || s.audit == nil {
		return
	}
	res := audit.Resource{Type: "connector"}
	if connectorID != uuid.Nil {
		res.ID = connectorID.String()
	}
	s.audit.WriteBestEffort(ctx, audit.Event{
		Actor:    actorRef(actor),
		Action:   audit.ActionConnectorCertificateIssue,
		Resource: res,
		Decision: model.DecisionDeny,
		Reason:   reason,
	})
}
