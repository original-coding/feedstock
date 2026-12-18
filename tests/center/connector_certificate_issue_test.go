package center

import (
	"context"
	"crypto/x509"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
)

// 本文件覆盖连接器证书签发的成功路径、权限/可见性、审计与不泄露敏感内容。

func TestConnectorCertificateIssueSuccessAndAudit(t *testing.T) {
	ca := newCertTestCA(t, "Feedstock Test Deployment CA", nil, true)
	const ttl = 2 * time.Hour
	h := newCertHarness(t, ca, func(cfg *app.Config) {
		cfg.ConnectorCertTTL = ttl
		cfg.ConnectorCertAllowedDomains = []string{"connector.example.internal"}
		cfg.ConnectorCertAllowedCIDRs = []string{"192.168.1.0/24"}
	})
	alice := h.SeedUser("alice", "Alice")
	conn, _ := h.SeedConnector(alice.UserID)
	aliceClient := h.UserClient("alice")
	key := newECClientKey(t)

	// GET /ca：无认证、PEM 链、指纹头与 no-store。
	publicClient := h.NewClient()
	caRes := publicClient.Get("/api/v1/ca")
	caRes.ExpectStatus(t, http.StatusOK)
	if ct := caRes.Header.Get("Content-Type"); ct != "application/pem-certificate-chain" {
		t.Errorf("Content-Type=%q want application/pem-certificate-chain", ct)
	}
	if cc := caRes.Header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control=%q want no-store", cc)
	}
	caCerts := decodePEMCertificates(t, caRes.Text())
	if len(caCerts) != 1 {
		t.Fatalf("expected single self-signed deployment CA, got %d", len(caCerts))
	}
	if fp := caRes.Header.Get("X-Feedstock-CA-SHA256"); fp != certFingerprint(caCerts[0]) {
		t.Errorf("X-Feedstock-CA-SHA256=%q want %q", fp, certFingerprint(caCerts[0]))
	}
	// /ca 不写审计。
	if events := certificateAudits(h); len(events) != 0 {
		t.Fatalf("/ca must not write audit events; got %d", len(events))
	}

	sans := []string{
		"dns:connector.example.internal",
		"ip:192.168.1.10",
		"ip:127.0.0.1",
		"dns:localhost",
	}
	res := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, sans...))
	res.ExpectStatus(t, http.StatusOK)
	var resp certificateIssueResponseJSON
	res.Decode(t, &resp)
	if resp.CACertificatePEM != caRes.Text() {
		t.Error("ca_certificate_pem must equal GET /api/v1/ca response body")
	}
	now := h.Now().UTC().Truncate(time.Second)
	leaf := verifyIssuedCertificate(t, &resp, caCerts, key.PublicKey, sans, now.Add(-5*time.Minute), now.Add(ttl))
	if leaf.SignatureAlgorithm != x509.SHA256WithRSA {
		t.Errorf("leaf signature algorithm=%v want SHA256WithRSA for RSA CA", leaf.SignatureAlgorithm)
	}

	// 审计：成功 allow/ok，actor=alice，resource=connector(id)，写审计在返回之前。
	expectCertificateAudit(t, h, alice.UserID, conn.ConnectorID, "allow", "ok")

	// 再次签发：随机序列号不同；同一 CA 指纹保持一致。
	res2 := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, sans...))
	res2.ExpectStatus(t, http.StatusOK)
	var resp2 certificateIssueResponseJSON
	res2.Decode(t, &resp2)
	leaf2 := verifyIssuedCertificate(t, &resp2, caCerts, key.PublicKey, sans, now.Add(-5*time.Minute), now.Add(ttl))
	if leaf.SerialNumber.Cmp(leaf2.SerialNumber) == 0 {
		t.Error("serial numbers must be random and differ between issuances")
	}
	if got := certificateAuditCount(t, h, alice.UserID, conn.ConnectorID, "allow", "ok"); got != 2 {
		t.Fatalf("expected 2 allow audit events for alice, got %d", got)
	}

	// 审计事件不记录公钥、证书、SAN、私钥或 CA 文件路径。
	rows := auditRawRows(t, h, audit.ActionConnectorCertificateIssue)
	if len(rows) != 2 {
		t.Fatalf("expected 2 audit rows, got %d", len(rows))
	}
	pubBodyLine := ""
	for _, line := range strings.Split(key.PublicKeyPEM, "\n") {
		if len(line) > 20 && !strings.HasPrefix(line, "-----") {
			pubBodyLine = line
			break
		}
	}
	for _, row := range rows {
		for _, forbidden := range []string{
			"connector.example.internal", "192.168.1.10", "BEGIN CERTIFICATE", "BEGIN PUBLIC KEY",
			"PRIVATE KEY", pubBodyLine, ca.CertFile, ca.KeyFile,
		} {
			if forbidden != "" && strings.Contains(row, forbidden) {
				t.Errorf("audit row leaks sensitive/forbidden content %q: %s", forbidden, row)
			}
		}
	}
}

func TestConnectorCertificateIssuePermissionsAndAuditDeny(t *testing.T) {
	ca := newCertTestCA(t, "Feedstock Test Deployment CA", nil, false)
	h := newCertHarness(t, ca, func(cfg *app.Config) {
		cfg.ConnectorCertAllowedDomains = []string{"connector.example.internal"}
	})
	alice := h.SeedUser("alice", "Alice")
	bob := h.SeedUser("bob", "Bob")
	conn, credential := h.SeedConnector(alice.UserID)
	aliceClient := h.UserClient("alice")
	bobClient := h.UserClient("bob")
	admin := h.AdminClient()
	key := newECClientKey(t)
	body := certificateIssueBody(key.PublicKeyPEM, "dns:connector.example.internal")
	path := certificateIssuePath(conn.ConnectorID)

	// 未认证：401 auth.login_required，且不写本动作审计。
	anon := h.NewClient()
	anon.PostJSON(path, body).ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)
	// 无效 Bearer：401，不写审计。
	invalid := h.NewClient()
	invalid.PostJSONHeaders(path, body, map[string]string{"Authorization": "Bearer not-a-token"}).ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthTokenInvalid)
	// 连接器凭据不能调用用户签发接口（没有用户 Bearer）：401，不写审计。
	connClient := h.NewClient()
	connClient.PostJSONHeaders(path, body, map[string]string{"X-Feedstock-Connector-Token": credential}).ExpectProblem(t, http.StatusUnauthorized, apperr.CodeAuthLoginRequired)
	if events := certificateAudits(h); len(events) != 0 {
		t.Fatalf("unauthenticated requests must not write connector.certificate_issue audit; got %d", len(events))
	}

	// 非所有者：404 resource.not_found（不泄露存在性），写 deny/not_found，且不返回证书。
	res := issueCertificate(bobClient, conn.ConnectorID, body)
	res.ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)
	if strings.Contains(res.Text(), "BEGIN CERTIFICATE") || strings.Contains(res.Text(), "certificate_pem") {
		t.Error("non-owner failure must not include certificate")
	}
	expectCertificateAudit(t, h, bob.UserID, conn.ConnectorID, "deny", "not_found")

	// 不存在的连接器：同样 404 与 deny/not_found。
	missingID := uuid.New()
	issueCertificate(aliceClient, missingID, body).ExpectProblem(t, http.StatusNotFound, apperr.CodeResourceNotFound)
	expectCertificateAudit(t, h, alice.UserID, missingID, "deny", "not_found")

	// 管理员可为他人连接器签发，且不改变所有权；审计 actor=admin。
	adminRes := issueCertificate(admin, conn.ConnectorID, body)
	adminRes.ExpectStatus(t, http.StatusOK)
	var adminResp certificateIssueResponseJSON
	adminRes.Decode(t, &adminResp)
	if !strings.Contains(adminResp.CertificatePEM, "BEGIN CERTIFICATE") {
		t.Error("admin issuance should return a certificate")
	}
	expectCertificateAudit(t, h, h.AdminUser.UserID, conn.ConnectorID, "allow", "ok")
	var ownerID uuid.UUID
	if err := h.Pool.QueryRow(context.Background(), `SELECT owner_id FROM connectors WHERE connector_id = $1`, conn.ConnectorID).Scan(&ownerID); err != nil {
		t.Fatalf("query connector owner: %v", err)
	}
	if ownerID != alice.UserID {
		t.Errorf("admin issuance changed connector owner to %s, want %s", ownerID, alice.UserID)
	}

	// 所有者可签发。
	issueCertificate(aliceClient, conn.ConnectorID, body).ExpectStatus(t, http.StatusOK)
	expectCertificateAudit(t, h, alice.UserID, conn.ConnectorID, "allow", "ok")
}

func TestConnectorCertificateIssuePasswordChangeRequired(t *testing.T) {
	ca := newCertTestCA(t, "Feedstock Test Deployment CA", nil, false)
	h := newCertHarness(t, ca, nil)
	carol := h.SeedUser("carol", "Carol")
	conn, _ := h.SeedConnector(carol.UserID)
	// 在登录前标记为需改密：登录会话可建立，但业务端点 403。
	if _, err := h.Pool.Exec(context.Background(), `UPDATE users SET password_change_required = true WHERE user_id = $1`, carol.UserID); err != nil {
		t.Fatalf("mark password change required: %v", err)
	}
	sess := h.LoginSession("carol", HarnessUserPassword)
	key := newECClientKey(t)
	body := certificateIssueBody(key.PublicKeyPEM, "dns:localhost")
	sess.PostJSON(certificateIssuePath(conn.ConnectorID), body).ExpectProblem(t, http.StatusForbidden, apperr.CodeAuthPasswordChangeRequired)
	expectCertificateAudit(t, h, carol.UserID, conn.ConnectorID, "deny", apperr.CodeAuthPasswordChangeRequired)
}

func TestConnectorCertificateIssueWithPAT(t *testing.T) {
	ca := newCertTestCA(t, "Feedstock Test Deployment CA", nil, false)
	h := newCertHarness(t, ca, nil)
	alice := h.SeedUser("alice", "Alice")
	conn, _ := h.SeedConnector(alice.UserID)
	aliceClient := h.UserClient("alice")

	patRes := aliceClient.PostJSON("/api/v1/pats/create", map[string]any{"name": "cert-issue", "expires_in_days": 30})
	patRes.ExpectStatus(t, http.StatusCreated)
	var patBody struct {
		Token string `json:"token"`
	}
	patRes.Decode(t, &patBody)
	if !strings.HasPrefix(patBody.Token, "fspat_") {
		t.Fatalf("unexpected PAT token prefix: %q", patBody.Token)
	}
	patClient := h.NewClient()
	patClient.Token = patBody.Token

	key := newECClientKey(t)
	res := issueCertificate(patClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, "dns:localhost"))
	res.ExpectStatus(t, http.StatusOK)
	expectCertificateAudit(t, h, alice.UserID, conn.ConnectorID, "allow", "ok")
}
