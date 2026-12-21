package center

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/model"
)

// 本文件提供连接器证书签发测试的临时 CA/客户端密钥/断言辅助。
// 测试只使用运行期生成的临时 CA 与密钥，不读取仓库固定测试 CA 私钥。

type certTestCA struct {
	Cert     *x509.Certificate
	Signer   crypto.Signer
	CertPEM  []byte
	KeyPEM   []byte
	CertFile string
	KeyFile  string
}

func randomSerial(t *testing.T) *big.Int {
	t.Helper()
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("generate serial: %v", err)
	}
	buf[0] &= 0x7f
	n := new(big.Int).SetBytes(buf)
	if n.Sign() == 0 {
		n.SetInt64(1)
	}
	return n
}

func randomSubjectKeyID(t *testing.T) []byte {
	t.Helper()
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("generate subject key id: %v", err)
	}
	return b
}

func writeFile0600(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func encodeKeyPEM(t *testing.T, key crypto.Signer) []byte {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal PKCS#8 key: %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

func encodeCertPEM(cert *x509.Certificate) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
}

// newCertTestCA 生成临时 CA（parent=nil 时自签；否则由 parent 签发）。
// rsaKey=true 使用 RSA 2048，否则使用 ECDSA P-256（测试更快）。
func newCertTestCA(t *testing.T, cn string, parent *certTestCA, rsaKey bool) *certTestCA {
	t.Helper()
	var signer crypto.Signer
	var pub crypto.PublicKey
	if rsaKey {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatalf("generate RSA CA key: %v", err)
		}
		signer, pub = k, &k.PublicKey
	} else {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("generate ECDSA CA key: %v", err)
		}
		signer, pub = k, &k.PublicKey
	}
	now := time.Now().UTC()
	ski := randomSubjectKeyID(t)
	tmpl := &x509.Certificate{
		SerialNumber:          randomSerial(t),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(48 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		SubjectKeyId:          ski,
	}
	parentCert := tmpl
	parentSigner := signer
	if parent != nil {
		parentCert = parent.Cert
		parentSigner = parent.Signer
	} else {
		tmpl.AuthorityKeyId = ski
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parentCert, pub, parentSigner)
	if err != nil {
		t.Fatalf("create CA certificate %q: %v", cn, err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse CA certificate: %v", err)
	}
	dir := t.TempDir()
	ca := &certTestCA{
		Cert:     cert,
		Signer:   signer,
		CertPEM:  encodeCertPEM(cert),
		KeyPEM:   encodeKeyPEM(t, signer),
		CertFile: dir + "/ca.crt",
		KeyFile:  dir + "/ca.key",
	}
	writeFile0600(t, ca.CertFile, ca.CertPEM)
	writeFile0600(t, ca.KeyFile, ca.KeyPEM)
	return ca
}

// newEd25519CertTestCA 生成临时 Ed25519 自签 CA，用于验证 CA 密钥类型与叶子签名算法。
func newEd25519CertTestCA(t *testing.T, cn string) *certTestCA {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate Ed25519 CA key: %v", err)
	}
	now := time.Now().UTC()
	ski := randomSubjectKeyID(t)
	tmpl := &x509.Certificate{
		SerialNumber:          randomSerial(t),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(48 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		SubjectKeyId:          ski,
		AuthorityKeyId:        ski,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	if err != nil {
		t.Fatalf("create Ed25519 CA certificate %q: %v", cn, err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse Ed25519 CA certificate: %v", err)
	}
	dir := t.TempDir()
	ca := &certTestCA{
		Cert:     cert,
		Signer:   priv,
		CertPEM:  encodeCertPEM(cert),
		KeyPEM:   encodeKeyPEM(t, priv),
		CertFile: dir + "/ca.crt",
		KeyFile:  dir + "/ca.key",
	}
	writeFile0600(t, ca.CertFile, ca.CertPEM)
	writeFile0600(t, ca.KeyFile, ca.KeyPEM)
	return ca
}

// certChainFile 把多张 CA 证书按顺序写入临时文件（签发 CA 在首、上级在后）。
func certChainFile(t *testing.T, certs ...*certTestCA) string {
	t.Helper()
	var buf bytes.Buffer
	for _, c := range certs {
		buf.Write(c.CertPEM)
	}
	path := t.TempDir() + "/chain.crt"
	writeFile0600(t, path, buf.Bytes())
	return path
}

// newCertHarness 创建带临时部署 CA 的 harness；mutate 可覆盖任意配置（如仅证书、TTL 等）。
func newCertHarness(t *testing.T, ca *certTestCA, mutate func(cfg *app.Config)) *Harness {
	t.Helper()
	return NewHarnessWithConfig(t, func(cfg *app.Config) {
		if ca != nil {
			cfg.ConnectorCACertFile = ca.CertFile
			cfg.ConnectorCAKeyFile = ca.KeyFile
		}
		if mutate != nil {
			mutate(cfg)
		}
	})
}

// newPlainCertHarness 创建不带 CA 配置的 harness（用于未配置/仅证书/仅私钥等启动行为）。
func newPlainCertHarness(t *testing.T, mutate func(cfg *app.Config)) *Harness {
	t.Helper()
	return NewHarnessWithConfig(t, mutate)
}

type certTestClientKey struct {
	Signer       crypto.Signer
	PublicKey    crypto.PublicKey
	PublicKeyPEM string
}

func publicKeyPEM(t *testing.T, pub crypto.PublicKey) string {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatalf("marshal public key: %v", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

func newECClientKey(t *testing.T) *certTestClientKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate ECDSA client key: %v", err)
	}
	return &certTestClientKey{Signer: k, PublicKey: &k.PublicKey, PublicKeyPEM: publicKeyPEM(t, &k.PublicKey)}
}

func newRSAClientKey(t *testing.T, bits int) *certTestClientKey {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		t.Fatalf("generate RSA client key: %v", err)
	}
	return &certTestClientKey{Signer: k, PublicKey: &k.PublicKey, PublicKeyPEM: publicKeyPEM(t, &k.PublicKey)}
}

func certificateIssueBody(pubPEM string, sans ...string) map[string]any {
	if sans == nil {
		sans = []string{}
	}
	return map[string]any{
		"schema_version":    "1",
		"public_key_pem":    pubPEM,
		"subject_alt_names": sans,
	}
}

func certificateIssuePath(connectorID uuid.UUID) string {
	return "/api/v1/connectors/certificate/issue?connector_id=" + connectorID.String()
}

type certificateIssueResponseJSON struct {
	SchemaVersion     string `json:"schema_version"`
	CertificatePEM    string `json:"certificate_pem"`
	CACertificatePEM  string `json:"ca_certificate_pem"`
	FingerprintSHA256 string `json:"fingerprint_sha256"`
	ExpiresAt         string `json:"expires_at"`
}

func decodePEMCertificates(t *testing.T, pemText string) []*x509.Certificate {
	t.Helper()
	rest := []byte(pemText)
	var certs []*x509.Certificate
	for {
		block, r := pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			t.Fatalf("unexpected PEM block type %q", block.Type)
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatalf("parse PEM certificate: %v", err)
		}
		certs = append(certs, cert)
		rest = r
	}
	if len(bytes.TrimSpace(rest)) != 0 {
		t.Fatalf("unexpected trailing PEM data: %q", string(rest))
	}
	return certs
}

func certFingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:])
}

func samePublicKey(t *testing.T, a, b crypto.PublicKey) bool {
	t.Helper()
	ab, err := x509.MarshalPKIXPublicKey(a)
	if err != nil {
		t.Fatalf("marshal public key a: %v", err)
	}
	bb, err := x509.MarshalPKIXPublicKey(b)
	if err != nil {
		t.Fatalf("marshal public key b: %v", err)
	}
	return bytes.Equal(ab, bb)
}

// canonicalSANSet 把规范化的 SAN 字符串转成集合，便于比较 SAN 扩展。
func canonicalSANSet(sans []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, s := range sans {
		switch {
		case strings.HasPrefix(s, "dns:"):
			out[s] = true
		case strings.HasPrefix(s, "ip:"):
			raw := strings.TrimPrefix(s, "ip:")
			ip := net.ParseIP(raw)
			if ip == nil {
				return nil, fmt.Errorf("bad ip san %q", s)
			}
			if v4 := ip.To4(); v4 != nil {
				out["ip:"+v4.String()] = true
			} else {
				out["ip:"+ip.String()] = true
			}
		default:
			return nil, fmt.Errorf("bad san %q", s)
		}
	}
	return out, nil
}

func leafSANSet(leaf *x509.Certificate) map[string]bool {
	out := map[string]bool{}
	for _, d := range leaf.DNSNames {
		out["dns:"+d] = true
	}
	for _, ip := range leaf.IPAddresses {
		if v4 := ip.To4(); v4 != nil {
			out["ip:"+v4.String()] = true
		} else {
			out["ip:"+ip.String()] = true
		}
	}
	return out
}

// verifyIssuedCertificate 用 Go x509 独立验证返回的叶子证书：链、SAN、EKU、KU、TTL、指纹、公钥。
func verifyIssuedCertificate(t *testing.T, resp *certificateIssueResponseJSON, caCerts []*x509.Certificate, pub crypto.PublicKey, wantSANs []string, wantNotBefore, wantNotAfter time.Time) *x509.Certificate {
	t.Helper()
	leafs := decodePEMCertificates(t, resp.CertificatePEM)
	if len(leafs) != 1 {
		t.Fatalf("certificate_pem must contain exactly one certificate, got %d", len(leafs))
	}
	leaf := leafs[0]

	if resp.SchemaVersion != "1" {
		t.Errorf("schema_version=%q want 1", resp.SchemaVersion)
	}
	if got, want := resp.FingerprintSHA256, certFingerprint(leaf); got != want {
		t.Errorf("fingerprint_sha256=%q want %q", got, want)
	}
	if len(resp.FingerprintSHA256) != 64 || strings.ToLower(resp.FingerprintSHA256) != resp.FingerprintSHA256 {
		t.Errorf("fingerprint must be 64 lowercase hex chars: %q", resp.FingerprintSHA256)
	}
	expiresAt, err := time.Parse(time.RFC3339, resp.ExpiresAt)
	if err != nil {
		t.Fatalf("expires_at %q is not RFC3339: %v", resp.ExpiresAt, err)
	}
	if !expiresAt.Equal(leaf.NotAfter) {
		t.Errorf("expires_at=%s must equal leaf notAfter=%s", expiresAt, leaf.NotAfter)
	}
	if !leaf.NotBefore.Equal(wantNotBefore.UTC()) {
		t.Errorf("notBefore=%s want %s", leaf.NotBefore, wantNotBefore.UTC())
	}
	if !leaf.NotAfter.Equal(wantNotAfter.UTC()) {
		t.Errorf("notAfter=%s want %s", leaf.NotAfter, wantNotAfter.UTC())
	}
	if leaf.IsCA {
		t.Error("leaf must have CA:FALSE")
	}
	wantKU := x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment
	if leaf.KeyUsage != wantKU {
		t.Errorf("keyUsage=%v want %v", leaf.KeyUsage, wantKU)
	}
	if len(leaf.ExtKeyUsage) != 1 || leaf.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth {
		t.Errorf("extKeyUsage=%v want only serverAuth", leaf.ExtKeyUsage)
	}
	if leaf.Subject.CommonName != "feedstock-connector" {
		t.Errorf("subject CN=%q want feedstock-connector", leaf.Subject.CommonName)
	}
	if leaf.SerialNumber == nil || leaf.SerialNumber.Sign() <= 0 {
		t.Errorf("serial number must be positive: %v", leaf.SerialNumber)
	}
	if !samePublicKey(t, leaf.PublicKey, pub) {
		t.Error("leaf public key does not match submitted SPKI public key")
	}
	gotSANs, wantSet := leafSANSet(leaf), map[string]bool{}
	wantCanon, err := canonicalSANSet(wantSANs)
	if err != nil {
		t.Fatalf("canonicalize expected SANs: %v", err)
	}
	for k := range wantCanon {
		wantSet[k] = true
	}
	if len(gotSANs) != len(wantSet) {
		t.Errorf("leaf SAN set=%v want %v", gotSANs, wantSet)
	}
	for k := range wantSet {
		if !gotSANs[k] {
			t.Errorf("leaf SAN set=%v missing %q", gotSANs, k)
		}
	}

	// 链验证：CA/信任链按“签发 CA 在前、上级/根在后”返回；最后一张作为根。
	if len(caCerts) == 0 {
		t.Fatal("no CA certificates")
	}
	roots := x509.NewCertPool()
	roots.AddCert(caCerts[len(caCerts)-1])
	inters := x509.NewCertPool()
	for _, c := range caCerts[:len(caCerts)-1] {
		inters.AddCert(c)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots:         roots,
		Intermediates: inters,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err != nil {
		t.Fatalf("leaf chain verification failed: %v", err)
	}
	for _, san := range wantSANs {
		host := strings.TrimPrefix(strings.TrimPrefix(san, "dns:"), "ip:")
		if strings.HasPrefix(san, "ip:") {
			ip := net.ParseIP(host)
			if ip == nil {
				t.Fatalf("bad expected IP SAN %q", san)
			}
			host = ip.String()
		}
		if err := leaf.VerifyHostname(host); err != nil {
			t.Errorf("leaf.VerifyHostname(%q) failed: %v", host, err)
		}
	}
	return leaf
}

// issueCertificate 通过 HTTP 调用签发端点并返回结果（不校验状态码）。
func issueCertificate(c *Client, connectorID uuid.UUID, body any) *Result {
	return c.PostJSON(certificateIssuePath(connectorID), body)
}

// rawIssue 直接向中心 Handler 发送请求，可设置自定义 RemoteAddr（用于来源 IP 测试）。
func rawIssue(h *Harness, token string, connectorID uuid.UUID, remoteAddr string, headers map[string]string, body any) *Result {
	h.T.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		h.T.Fatalf("marshal issue body: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, h.API("/connectors/certificate/issue?connector_id="+connectorID.String()), bytes.NewReader(b))
	req.RemoteAddr = remoteAddr
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.Server.Handler().ServeHTTP(rec, req)
	return &Result{Status: rec.Code, Header: rec.Header().Clone(), Body: rec.Body.Bytes()}
}

// certificateAudits 返回 connector.certificate_issue 审计事件（按写入顺序）。
func certificateAudits(h *Harness) []model.AuditEvent {
	return h.AuditEvents(audit.ActionConnectorCertificateIssue)
}

func auditRawRows(t *testing.T, h *Harness, action string) []string {
	t.Helper()
	rows, err := h.Pool.Query(context.Background(), `SELECT row_to_json(e)::text FROM audit_events e WHERE action = $1 ORDER BY occurred_at ASC, event_id ASC`, action)
	if err != nil {
		t.Fatalf("query raw audit rows: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			t.Fatalf("scan raw audit row: %v", err)
		}
		out = append(out, text)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate raw audit rows: %v", err)
	}
	return out
}

func matchCertificateAudits(h *Harness, actorID, connectorID uuid.UUID, decision, reason string) []model.AuditEvent {
	var out []model.AuditEvent
	for _, ev := range certificateAudits(h) {
		if ev.Action != audit.ActionConnectorCertificateIssue {
			continue
		}
		if ev.Actor.Type != model.ActorTypeUser || ev.Actor.ID != actorID.String() {
			continue
		}
		if ev.Resource.Type != "connector" || ev.Resource.ID != connectorID.String() {
			continue
		}
		if ev.Decision != decision || ev.Reason != reason {
			continue
		}
		if ev.RequestID == "" {
			continue
		}
		out = append(out, ev)
	}
	return out
}

// expectCertificateAudit 断言存在至少一条（且当 wantCount>0 时恰有 wantCount 条）匹配的审计事件。
func expectCertificateAudit(t *testing.T, h *Harness, actorID, connectorID uuid.UUID, decision, reason string) []model.AuditEvent {
	t.Helper()
	events := matchCertificateAudits(h, actorID, connectorID, decision, reason)
	if len(events) == 0 {
		t.Fatalf("missing connector.certificate_issue audit actor=%s connector=%s decision=%s reason=%s (all=%+v)",
			actorID, connectorID, decision, reason, certificateAudits(h))
	}
	return events
}

func certificateAuditCount(t *testing.T, h *Harness, actorID, connectorID uuid.UUID, decision, reason string) int {
	t.Helper()
	return len(matchCertificateAudits(h, actorID, connectorID, decision, reason))
}

func expectProblemCode(t *testing.T, res *Result, status int, code string) apperr.Problem {
	t.Helper()
	return res.ExpectProblem(t, status, code)
}

func hasFieldError(p apperr.Problem, field, code string) bool {
	for _, fe := range p.Errors {
		if fe.Field == field && (code == "" || fe.Code == code) {
			return true
		}
	}
	return false
}

// writeCenterTLSCert 生成一张带指定 SAN 的中心 TLS 证书并写入临时文件（仅用于推导中心访问身份）。
func writeCenterTLSCert(t *testing.T, dnsNames []string, ips []string) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate center TLS key: %v", err)
	}
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber:          randomSerial(t),
		Subject:               pkix.Name{CommonName: "feedstock-center"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(48 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              dnsNames,
	}
	for _, raw := range ips {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("writeCenterTLSCert: bad IP %q", raw)
		}
		tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create center TLS certificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse center TLS certificate: %v", err)
	}
	path := t.TempDir() + "/center.crt"
	writeFile0600(t, path, encodeCertPEM(cert))
	return path
}

// validConfig 返回一份能通过 ValidateForServe 的默认配置（用于启动配置校验测试）。
func validConfig() *app.Config {
	cfg := app.DefaultConfig()
	cfg.JWTSecret = "test-jwt-secret-0123456789abcdef0123456789"
	return cfg
}
