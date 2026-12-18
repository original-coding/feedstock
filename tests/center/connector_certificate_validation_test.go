package center

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
)

// 本文件覆盖签发请求的 schema_version、JSON 严格解析、SPKI 公钥与 SAN 语法/数量/重复校验。

func assertValidationField(t *testing.T, res *Result, field, code string) {
	t.Helper()
	p := res.ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	if !hasFieldError(p, field, code) {
		t.Fatalf("missing validation field error field=%q code=%q in %+v", field, code, p.Errors)
	}
}

func TestConnectorCertificateIssueRequestSyntaxAndVersion(t *testing.T) {
	ca := newCertTestCA(t, "Feedstock Test Deployment CA", nil, false)
	h := newCertHarness(t, ca, func(cfg *app.Config) {
		cfg.ConnectorCertAllowedDomains = []string{"example.internal"}
	})
	alice := h.SeedUser("alice", "Alice")
	conn, _ := h.SeedConnector(alice.UserID)
	aliceClient := h.UserClient("alice")
	key := newECClientKey(t)
	path := certificateIssuePath(conn.ConnectorID)

	// schema_version 缺失 / 空 / 不支持 → 422 version.unsupported，并写 deny 审计。
	for _, body := range []map[string]any{
		{
			"public_key_pem":    key.PublicKeyPEM,
			"subject_alt_names": []string{"dns:localhost"},
		},
		{
			"schema_version":    "",
			"public_key_pem":    key.PublicKeyPEM,
			"subject_alt_names": []string{"dns:localhost"},
		},
		{
			"schema_version":    "2",
			"public_key_pem":    key.PublicKeyPEM,
			"subject_alt_names": []string{"dns:localhost"},
		},
	} {
		res := aliceClient.PostJSON(path, body)
		res.ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeVersionUnsupported)
	}
	if got := certificateAuditCount(t, h, alice.UserID, conn.ConnectorID, "deny", apperr.CodeVersionUnsupported); got != 3 {
		t.Errorf("expected 3 version.unsupported deny audits, got %d", got)
	}

	// 请求体解析：空 body、畸形 JSON、尾随数据、未知字段、类型错误 → 422 validation.failed。
	emptyRes := aliceClient.Do(http.MethodPost, path, nil, map[string]string{"Content-Type": "application/json"})
	assertValidationField(t, emptyRes, "body", "")
	assertValidationField(t, aliceClient.Do(http.MethodPost, path, strings.NewReader("{"), map[string]string{"Content-Type": "application/json"}), "body", "")
	assertValidationField(t, aliceClient.Do(http.MethodPost, path, strings.NewReader(`{"schema_version":"1"}{"x":1}`), map[string]string{"Content-Type": "application/json"}), "body", "")
	unknown := map[string]any{
		"schema_version":    "1",
		"public_key_pem":    key.PublicKeyPEM,
		"subject_alt_names": []string{"dns:localhost"},
		"private_key_pem":   "not-accepted",
	}
	assertValidationField(t, aliceClient.PostJSON(path, unknown), "private_key_pem", "unknown_field")
	wrongType := map[string]any{
		"schema_version":    1,
		"public_key_pem":    key.PublicKeyPEM,
		"subject_alt_names": []string{"dns:localhost"},
	}
	assertValidationField(t, aliceClient.PostJSON(path, wrongType), "schema_version", "")

	// 解析失败同样是已认证失败：写 deny/validation.failed 且不返回证书。
	if got := certificateAuditCount(t, h, alice.UserID, conn.ConnectorID, "deny", apperr.CodeValidationFailed); got < 5 {
		t.Errorf("expected deny audits for request parse/validation failures, got %d", got)
	}
}

func TestConnectorCertificateIssuePublicKeyValidation(t *testing.T) {
	ca := newCertTestCA(t, "Feedstock Test Deployment CA", nil, false)
	h := newCertHarness(t, ca, nil)
	alice := h.SeedUser("alice", "Alice")
	conn, _ := h.SeedConnector(alice.UserID)
	aliceClient := h.UserClient("alice")
	ecKey := newECClientKey(t)
	rsaKey := newRSAClientKey(t, 2048)

	rsa1024, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatalf("generate RSA 1024: %v", err)
	}
	p521, err := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	if err != nil {
		t.Fatalf("generate P-521: %v", err)
	}
	edPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate Ed25519: %v", err)
	}
	pkcs1Pub := pem.EncodeToMemory(&pem.Block{Type: "RSA PUBLIC KEY", Bytes: x509.MarshalPKCS1PublicKey(rsaKey.PublicKey.(*rsa.PublicKey))})
	privPEM := encodeKeyPEM(t, ecKey.Signer)
	validPEM := publicKeyPEM(t, ecKey.PublicKey)
	// 合法 SPKI 但使用 CRLF：契约要求 LF 换行。
	crlfPEM := strings.ReplaceAll(validPEM, "\n", "\r\n")

	cases := []struct {
		name string
		pem  string
	}{
		{"empty", ""},
		{"short", "abc"},
		{"private-key", string(privPEM)},
		{"pkcs1-rsa-public-key", string(pkcs1Pub)},
		{"rsa-1024", publicKeyPEM(t, &rsa1024.PublicKey)},
		{"ecdsa-p521", publicKeyPEM(t, &p521.PublicKey)},
		{"ed25519", publicKeyPEM(t, edPub)},
		{"crlf", crlfPEM},
		{"garbage-base64", "-----BEGIN PUBLIC KEY-----\n" + strings.Repeat("A", 120) + "\n-----END PUBLIC KEY-----\n"},
		{"trailing-junk", validPEM + "junk"},
		{"wrong-block-label", strings.ReplaceAll(validPEM, "PUBLIC KEY", "RSA PUBLIC KEY")},
	}
	for _, tc := range cases {
		res := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(tc.pem, "dns:localhost"))
		p := res.ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
		if !hasFieldError(p, "public_key_pem", "invalid_public_key") {
			t.Errorf("%s: expected invalid_public_key at public_key_pem, got %+v", tc.name, p.Errors)
		}
	}
	// 缺失 public_key_pem。
	missing := map[string]any{"schema_version": "1", "subject_alt_names": []string{"dns:localhost"}}
	assertValidationField(t, aliceClient.PostJSON(certificateIssuePath(conn.ConnectorID), missing), "public_key_pem", "invalid_public_key")

	// 公钥与 SAN 同时非法时聚合字段错误。
	both := certificateIssueBody("not-a-key", "dns:BAD")
	p := aliceClient.PostJSON(certificateIssuePath(conn.ConnectorID), both).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	if !hasFieldError(p, "public_key_pem", "invalid_public_key") || !hasFieldError(p, "subject_alt_names[0]", "invalid_format") {
		t.Errorf("expected aggregated public key and SAN field errors, got %+v", p.Errors)
	}

	// 合法密钥（RSA 2048/3072、ECDSA P-256/P-384）可签发并通过链与 SAN 验证。
	ec384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatalf("generate P-384: %v", err)
	}
	rsa3072 := newRSAClientKey(t, 3072)
	validKeys := []*certTestClientKey{
		rsaKey,
		rsa3072,
		ecKey,
		{Signer: ec384, PublicKey: &ec384.PublicKey, PublicKeyPEM: publicKeyPEM(t, &ec384.PublicKey)},
	}
	caCerts := decodePEMCertificates(t, string(ca.CertPEM))
	for _, k := range validKeys {
		body := certificateIssueBody(k.PublicKeyPEM, "dns:localhost")
		res := issueCertificate(aliceClient, conn.ConnectorID, body)
		res.ExpectStatus(t, http.StatusOK)
		var resp certificateIssueResponseJSON
		res.Decode(t, &resp)
		now := h.Now().UTC().Truncate(time.Second)
		verifyIssuedCertificate(t, &resp, caCerts, k.PublicKey, []string{"dns:localhost"}, now.Add(-5*time.Minute), now.Add(720*time.Hour))
	}
}

func TestConnectorCertificateIssueSANFormatValidation(t *testing.T) {
	ca := newCertTestCA(t, "Feedstock Test Deployment CA", nil, false)
	h := newCertHarness(t, ca, nil)
	alice := h.SeedUser("alice", "Alice")
	conn, _ := h.SeedConnector(alice.UserID)
	aliceClient := h.UserClient("alice")
	key := newECClientKey(t)
	path := certificateIssuePath(conn.ConnectorID)

	badSANs := []string{
		"dns:Connector.example.internal",
		"dns:*.example.internal",
		"dns:connector.example.internal.",
		"dns:connector.example.internal:9443",
		"dns:connector_example.internal",
		"dns:-bad.example.internal",
		"dns:bad-.example.internal",
		"dns:a..b",
		"dns:",
		"dns:" + strings.Repeat("a", 64) + ".example.internal",
		"dns:" + strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 63),
		"dns:foo bar",
		"DNS:localhost",
		"connector.example.internal",
		"ip:",
		"ip:999.1.1.1",
		"ip:1.2.3",
		"ip:1.2.3.4.5",
		"ip:not-an-ip",
		"ip:127.0.0.1/32",
		"ip:127.0.0.1:443",
		"ip:fe80::1%eth0",
		"ip:::ffff:192.168.1.1",
		"ip:::ffff:7f00:1",
		"ip:2001:db8:::1",
		"ip:2001:db8::zzzz",
		"ip:0x7f.0.0.1",
		"ip: 127.0.0.1",
		"IP:127.0.0.1",
		"http://example.com",
		"dns:foo/bar",
		"dns:foo:443",
		"ip:127.0.0.1 ",
		"dns:éxample.com",
	}
	for _, san := range badSANs {
		res := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, san))
		p := res.ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
		if !hasFieldError(p, "subject_alt_names[0]", "invalid_format") {
			t.Errorf("SAN %q: expected invalid_format at subject_alt_names[0], got %+v", san, p.Errors)
		}
	}

	// 空数组与缺失数组。
	assertValidationField(t, issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM)), "subject_alt_names", "")
	missing := map[string]any{"schema_version": "1", "public_key_pem": key.PublicKeyPEM}
	assertValidationField(t, aliceClient.PostJSON(path, missing), "subject_alt_names", "")

	// 规范化后重复（IP 大小写/展开形式、DNS 相同）。
	dupCases := []struct {
		name string
		sans []string
		idx  int
	}{
		{"ipv6-loopback", []string{"ip:::1", "ip:0:0:0:0:0:0:0:1"}, 1},
		{"ipv6-upper", []string{"ip:2001:db8::1", "ip:2001:DB8:0:0:0:0:0:1"}, 1},
		{"dns", []string{"dns:localhost", "dns:localhost"}, 1},
	}
	for _, tc := range dupCases {
		p := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, tc.sans...)).
			ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
		field := fmt.Sprintf("subject_alt_names[%d]", tc.idx)
		if !hasFieldError(p, field, "duplicate") {
			t.Errorf("%s: expected duplicate at %s, got %+v", tc.name, field, p.Errors)
		}
	}

	// 超过默认上限 8 项：too_many 定位在 subject_alt_names（不逐项）。
	nine := make([]string, 0, 9)
	for i := 0; i < 9; i++ {
		nine = append(nine, "dns:h"+string(rune('0'+i))+".localhost")
	}
	p := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, nine...)).
		ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	if !hasFieldError(p, "subject_alt_names", "too_many") {
		t.Errorf("expected too_many at subject_alt_names, got %+v", p.Errors)
	}
}

func TestConnectorCertificateMaxSANsConfigTightening(t *testing.T) {
	ca := newCertTestCA(t, "Feedstock Test Deployment CA", nil, false)
	h := newCertHarness(t, ca, func(cfg *app.Config) {
		cfg.ConnectorCertMaxSANs = 2
	})
	alice := h.SeedUser("alice", "Alice")
	conn, _ := h.SeedConnector(alice.UserID)
	aliceClient := h.UserClient("alice")
	key := newECClientKey(t)

	// 2 项（配置上限）可签发。
	res := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, "dns:localhost", "ip:127.0.0.1"))
	res.ExpectStatus(t, http.StatusOK)

	// 3 项超过 CONNECTOR_CERT_MAX_SANS=2 → 422 validation.failed / too_many。
	body := certificateIssueBody(key.PublicKeyPEM, "dns:localhost", "ip:127.0.0.1", "ip:::1")
	p := issueCertificate(aliceClient, conn.ConnectorID, body).ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	if !hasFieldError(p, "subject_alt_names", "too_many") {
		t.Errorf("expected too_many at subject_alt_names, got %+v", p.Errors)
	}
	// 即使超过契约固定上限 8 也走同一路径；配置为 2 时 9 项同样 too_many。
	nine := make([]string, 0, 9)
	for i := 0; i < 9; i++ {
		nine = append(nine, "dns:h"+string(rune('0'+i))+".localhost")
	}
	p = issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, nine...)).
		ExpectProblem(t, http.StatusUnprocessableEntity, apperr.CodeValidationFailed)
	if !hasFieldError(p, "subject_alt_names", "too_many") {
		t.Errorf("expected too_many at subject_alt_names for 9 items, got %+v", p.Errors)
	}
}
