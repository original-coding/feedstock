package center

import (
	"net/http"
	"testing"
	"time"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
)

// 本文件覆盖 SAN 范围裁决顺序：保留名/IP、loopback、中心自身访问身份、请求来源 IP、
// 部署允许域名后缀与允许 CIDR，以及拒绝码与字段定位。

func assertSingleSANProblem(t *testing.T, res *Result, wantCode string) apperr.Problem {
	t.Helper()
	p := res.ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeConnectorCertificateSANNotAllowed)
	if len(p.Errors) != 1 {
		t.Fatalf("expected exactly 1 SAN error, got %+v", p.Errors)
	}
	if p.Errors[0].Field != "subject_alt_names[0]" {
		t.Errorf("error field=%q want subject_alt_names[0]", p.Errors[0].Field)
	}
	if p.Errors[0].Code != wantCode {
		t.Errorf("error code=%q want %q (message=%q)", p.Errors[0].Code, wantCode, p.Errors[0].Message)
	}
	if p.Errors[0].Message == "" {
		t.Error("SAN error message is empty")
	}
	return p
}

func TestConnectorCertificateSANPolicyReservedAndLoopback(t *testing.T) {
	ca := newCertTestCA(t, "Feedstock Test Deployment CA", nil, false)
	h := newCertHarness(t, ca, nil)
	alice := h.SeedUser("alice", "Alice")
	conn, _ := h.SeedConnector(alice.UserID)
	aliceClient := h.UserClient("alice")
	key := newECClientKey(t)

	reservedDNS := []string{
		"center", "feedstock-center", "feedstock", "db", "embedding", "postgres",
		"host.docker.internal", "gateway.docker.internal", "metadata", "metadata.google.internal",
	}
	for _, name := range reservedDNS {
		res := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, "dns:"+name))
		assertSingleSANProblem(t, res, "reserved_name")
	}
	reservedIPs := []string{
		"0.0.0.1", "169.254.169.254", "224.0.0.1", "240.0.0.1", "::", "fe80::1", "ff02::1",
	}
	for _, ip := range reservedIPs {
		res := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, "ip:"+ip))
		assertSingleSANProblem(t, res, "reserved_name")
	}

	// loopback 在保留名之后、中心身份之前允许：即使 WEB_ORIGIN 是 127.0.0.1 / localhost 也允许。
	loopback := []string{"dns:localhost", "dns:connector.localhost", "ip:127.0.0.1", "ip:127.255.255.254", "ip:::1"}
	res := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, loopback...))
	res.ExpectStatus(t, http.StatusOK)
	var resp certificateIssueResponseJSON
	res.Decode(t, &resp)
	merge := append(append([]string{}, reservedDNS...), reservedIPs...)
	if got := len(certificateAudits(h)); got != len(merge)+1 {
		t.Fatalf("expected %d certificate audit events (deny reserved + allow loopback), got %d", len(merge)+1, got)
	}
	expectCertificateAudit(t, h, alice.UserID, conn.ConnectorID, "allow", "ok")
}

func TestConnectorCertificateSANPolicyCenterIdentity(t *testing.T) {
	ca := newCertTestCA(t, "Feedstock Test Deployment CA", nil, false)
	tlsFile := writeCenterTLSCert(t,
		[]string{"center.example.internal", "tls-center.example.internal", "localhost"},
		[]string{"10.9.8.7", "10.9.8.8", "127.0.0.1"},
	)
	h := newCertHarness(t, ca, func(cfg *app.Config) {
		cfg.ConnectorCertAllowedDomains = []string{"example.internal"}
		cfg.ConnectorCertAllowedCIDRs = []string{"10.0.0.0/8"}
		cfg.TLSCertFile = tlsFile
	})
	// WEB_ORIGIN 在 harness 中默认被覆盖为 httptest 的 127.0.0.1；此处按真实部署场景设置为非 loopback 主机名。
	h.Cfg.WebOrigin = "https://web-center.example.internal:8443"

	alice := h.SeedUser("alice", "Alice")
	conn, _ := h.SeedConnector(alice.UserID)
	aliceClient := h.UserClient("alice")
	key := newECClientKey(t)

	// 中心身份（WEB_ORIGIN 主机与 TLS 证书非 loopback SAN）即使命中允许域名/CIDR 也拒绝。
	for _, san := range []string{
		"dns:web-center.example.internal",
		"dns:center.example.internal",
		"dns:tls-center.example.internal",
		"ip:10.9.8.7",
		"ip:10.9.8.8",
	} {
		res := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, san))
		assertSingleSANProblem(t, res, "center_identity")
	}

	// 多 SAN 同时失败：逐项定位（仅列出失败项）。
	multi := []string{
		"dns:connector.example.internal", // allowed by domain
		"dns:center.example.internal",    // center_identity
		"dns:db",                         // reserved_name
		"dns:not-allowed.example.com",    // not_allowed
	}
	res := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, multi...))
	p := res.ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeConnectorCertificateSANNotAllowed)
	if len(p.Errors) != 3 {
		t.Fatalf("expected 3 SAN errors, got %+v", p.Errors)
	}
	want := map[string]string{
		"subject_alt_names[1]": "center_identity",
		"subject_alt_names[2]": "reserved_name",
		"subject_alt_names[3]": "not_allowed",
	}
	for _, fe := range p.Errors {
		if want[fe.Field] != fe.Code {
			t.Errorf("unexpected SAN error field=%q code=%q (want %q)", fe.Field, fe.Code, want[fe.Field])
		}
	}

	// 请求来源 IP == 中心身份：即使同时是允许 CIDR 内的地址与 TCP 对端来源 IP，也必须拒绝。
	sourceCenter := rawIssue(h, aliceClient.Token, conn.ConnectorID, "10.9.8.7:45678", nil,
		certificateIssueBody(key.PublicKeyPEM, "ip:10.9.8.7"))
	assertSingleSANProblem(t, sourceCenter, "center_identity")

	// loopback 不受中心身份限制；其他允许范围仍正常。
	allowed := []string{"dns:localhost", "dns:connector.example.internal", "ip:10.9.8.99", "ip:127.0.0.1"}
	res = issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, allowed...))
	res.ExpectStatus(t, http.StatusOK)
	var okResp certificateIssueResponseJSON
	res.Decode(t, &okResp)
	verifyIssuedCertificate(t, &okResp, decodePEMCertificates(t, string(ca.CertPEM)), key.PublicKey, allowed,
		h.Now().UTC().Truncate(time.Second).Add(-5*time.Minute), h.Now().UTC().Truncate(time.Second).Add(720*time.Hour))

	// WEB_ORIGIN 为 IP 时同样进入中心身份集合（在允许 CIDR 内也拒绝）。
	h.Cfg.WebOrigin = "https://10.9.8.99:8443"
	res = issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, "ip:10.9.8.99"))
	assertSingleSANProblem(t, res, "center_identity")
}

func TestConnectorCertificateSANPolicyAllowedSourcesDomainsAndCIDRs(t *testing.T) {
	ca := newCertTestCA(t, "Feedstock Test Deployment CA", nil, false)
	h := newCertHarness(t, ca, func(cfg *app.Config) {
		cfg.ConnectorCertAllowedDomains = []string{"feedstock.example.internal"}
		cfg.ConnectorCertAllowedCIDRs = []string{"10.0.0.0/8", "2001:db8:1::/48"}
	})
	alice := h.SeedUser("alice", "Alice")
	conn, _ := h.SeedConnector(alice.UserID)
	aliceClient := h.UserClient("alice")
	key := newECClientKey(t)

	// 请求来源 IP（TCP 对端）允许；归一化 IPv4-mapped/IPv6 不参与映射 SAN（mapped 已在语法阶段拒绝）。
	src := rawIssue(h, aliceClient.Token, conn.ConnectorID, "192.168.50.77:4567", nil,
		certificateIssueBody(key.PublicKeyPEM, "ip:192.168.50.77"))
	src.ExpectStatus(t, http.StatusOK)
	var srcResp certificateIssueResponseJSON
	src.Decode(t, &srcResp)
	verifyIssuedCertificate(t, &srcResp, decodePEMCertificates(t, string(ca.CertPEM)), key.PublicKey,
		[]string{"ip:192.168.50.77"}, h.Now().UTC().Truncate(time.Second).Add(-5*time.Minute), h.Now().UTC().Truncate(time.Second).Add(720*time.Hour))

	// 非本机来源 IP 不能签发他人的来源 IP。
	other := rawIssue(h, aliceClient.Token, conn.ConnectorID, "192.168.50.78:4567", nil,
		certificateIssueBody(key.PublicKeyPEM, "ip:192.168.50.77"))
	assertSingleSANProblem(t, other, "not_allowed")

	// IPv6 来源 IP 归一化后允许。
	ipv6Src := rawIssue(h, aliceClient.Token, conn.ConnectorID, "[2001:db8:2::9]:4567", nil,
		certificateIssueBody(key.PublicKeyPEM, "ip:2001:db8:2::9"))
	ipv6Src.ExpectStatus(t, http.StatusOK)

	// 转发头不可信：正常连接来源是 127.0.0.1，X-Forwarded-For / Forwarded / X-Real-IP 不得放行。
	fwd := aliceClient.PostJSONHeaders(certificateIssuePath(conn.ConnectorID),
		certificateIssueBody(key.PublicKeyPEM, "ip:192.168.50.77"),
		map[string]string{
			"X-Forwarded-For": "192.168.50.77",
			"Forwarded":       "for=192.168.50.77",
			"X-Real-IP":       "192.168.50.77",
		})
	assertSingleSANProblem(t, fwd, "not_allowed")

	// 允许域名后缀：等于自身或子域允许；按 "." 边界，不能被前缀/后缀仿冒。
	for _, dns := range []string{"feedstock.example.internal", "connector.feedstock.example.internal", "a.b.feedstock.example.internal"} {
		res := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, "dns:"+dns))
		res.ExpectStatus(t, http.StatusOK)
	}
	for _, dns := range []string{"evilfeedstock.example.internal", "feedstock.example.internal.evil", "connector.other.internal"} {
		res := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, "dns:"+dns))
		assertSingleSANProblem(t, res, "not_allowed")
	}

	// 允许 CIDR（IPv4 / IPv6）。
	for _, ip := range []string{"10.1.2.3", "10.255.255.254", "2001:db8:1::1"} {
		res := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, "ip:"+ip))
		res.ExpectStatus(t, http.StatusOK)
	}
	for _, ip := range []string{"192.168.50.1", "11.0.0.1", "2001:db8:2::1"} {
		res := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, "ip:"+ip))
		assertSingleSANProblem(t, res, "not_allowed")
	}

	// 混合请求只报告失败项，并保持请求下标定位。
	mixed := []string{"dns:localhost", "dns:bad.example.com", "ip:10.1.2.3"}
	res := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, mixed...))
	p := res.ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeConnectorCertificateSANNotAllowed)
	if len(p.Errors) != 1 || p.Errors[0].Field != "subject_alt_names[1]" || p.Errors[0].Code != "not_allowed" {
		t.Fatalf("unexpected mixed SAN errors: %+v", p.Errors)
	}

	// 失败审计存在（deny reason=connector.certificate_san_not_allowed）；所有失败请求都留下审计。
	if got := certificateAuditCount(t, h, alice.UserID, conn.ConnectorID, "deny", apperr.CodeConnectorCertificateSANNotAllowed); got == 0 {
		t.Error("expected deny audits for SAN policy failures")
	}
}
