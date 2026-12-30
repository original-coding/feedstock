package setup

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Certificates
// ---------------------------------------------------------------------------

type testCA struct {
	cert        *x509.Certificate
	key         *rsa.PrivateKey
	certPEM     string
	fingerprint string
}

func newTestCA(t *testing.T) *testCA {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Feedstock Test Deployment CA", Organization: []string{"Feedstock Test"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create CA certificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse CA certificate: %v", err)
	}
	sum := sha256.Sum256(der)
	return &testCA{
		cert:        cert,
		key:         key,
		certPEM:     string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		fingerprint: hex.EncodeToString(sum[:]),
	}
}

type keyMaterial struct {
	privateKeyPEM string
	publicKey     any
}

func generateRSAKey(t *testing.T) keyMaterial {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal RSA key: %v", err)
	}
	return keyMaterial{privateKeyPEM: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), publicKey: &key.PublicKey}
}

func generateECDSAKey(t *testing.T) keyMaterial {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate ECDSA key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal ECDSA key: %v", err)
	}
	return keyMaterial{privateKeyPEM: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), publicKey: &key.PublicKey}
}

func parseSANSANs(sans []string) ([]string, []net.IP) {
	var dns []string
	var ips []net.IP
	for _, entry := range sans {
		switch {
		case strings.HasPrefix(entry, "dns:"):
			dns = append(dns, strings.TrimPrefix(entry, "dns:"))
		case strings.HasPrefix(entry, "ip:"):
			if ip := net.ParseIP(strings.TrimPrefix(entry, "ip:")); ip != nil {
				ips = append(ips, ip)
			}
		}
	}
	return dns, ips
}

type issuedCert struct {
	certPEM     string
	keyPEM      string
	cert        *x509.Certificate
	fingerprint string
}

func (ca *testCA) issueLeaf(t *testing.T, sans []string, key keyMaterial, notBefore, notAfter time.Time, serverAuth bool) issuedCert {
	t.Helper()
	dnsNames, ips := parseSANSANs(sans)
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	extKeyUsage := []x509.ExtKeyUsage{}
	if serverAuth {
		extKeyUsage = append(extKeyUsage, x509.ExtKeyUsageServerAuth)
	}
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "connector.test"},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		IsCA:                  false,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           extKeyUsage,
		DNSNames:              dnsNames,
		IPAddresses:           ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.cert, key.publicKey, ca.key)
	if err != nil {
		t.Fatalf("issue leaf certificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse leaf certificate: %v", err)
	}
	sum := sha256.Sum256(der)
	return issuedCert{
		certPEM:     string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		keyPEM:      key.privateKeyPEM,
		cert:        cert,
		fingerprint: hex.EncodeToString(sum[:]),
	}
}

func (ca *testCA) serverCertificate(t *testing.T) tls.Certificate {
	t.Helper()
	key := generateRSAKey(t)
	leaf := ca.issueLeaf(t, []string{"dns:localhost", "ip:127.0.0.1", "ip:::1"}, key, time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour), true)
	cert, err := tls.X509KeyPair([]byte(leaf.certPEM), []byte(leaf.keyPEM))
	if err != nil {
		t.Fatalf("load server certificate: %v", err)
	}
	return cert
}

// ---------------------------------------------------------------------------
// Fake center
// ---------------------------------------------------------------------------

type fakeUser struct {
	UserID                 string
	Username               string
	DisplayName            string
	Password               string
	IsAdmin                bool
	Enabled                bool
	PasswordChangeRequired bool
}

type fakeConnector struct {
	ConnectorID string
	OwnerUserID string
	Credential  string
}

type capturedRequest struct {
	Method string
	Path   string
	Query  string
	Header http.Header
	Body   []byte
	UserID string
}

type fakeCenter struct {
	t      *testing.T
	ca     *testCA
	server *httptest.Server
	url    string

	mu          sync.Mutex
	users       map[string]*fakeUser
	pats        map[string]string // token -> username
	sessions    map[string]string // cookie -> username
	connectors  map[string]*fakeConnector
	requests    []capturedRequest
	caFault     string
	issueFault  string
	passwordSeq int
	patSeq      int
}

func newFakeCenter(t *testing.T, ca *testCA) *fakeCenter {
	t.Helper()
	fc := &fakeCenter{
		t: t, ca: ca,
		users:      map[string]*fakeUser{},
		pats:       map[string]string{},
		sessions:   map[string]string{},
		connectors: map[string]*fakeConnector{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/ca", fc.handleCA)
	mux.HandleFunc("/api/v1/health", fc.handleHealth)
	mux.HandleFunc("/api/v1/auth/login", fc.handleLogin)
	mux.HandleFunc("/api/v1/auth/password", fc.handlePassword)
	mux.HandleFunc("/api/v1/auth/me", fc.handleMe)
	mux.HandleFunc("/api/v1/pats/create", fc.handleCreatePAT)
	mux.HandleFunc("/api/v1/connectors/create", fc.handleCreateConnector)
	mux.HandleFunc("/api/v1/connectors/detail", fc.handleConnectorDetail)
	mux.HandleFunc("/api/v1/connectors/certificate/issue", fc.handleIssue)
	server := httptest.NewUnstartedServer(mux)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{ca.serverCertificate(t)}, MinVersion: tls.VersionTLS12}
	server.StartTLS()
	fc.server = server
	fc.url = server.URL
	t.Cleanup(server.Close)
	return fc
}

func (fc *fakeCenter) addUser(username, password, displayName string, isAdmin, changeRequired bool) *fakeUser {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	user := &fakeUser{
		UserID:   fmt.Sprintf("00000000-0000-4000-8000-%012d", len(fc.users)+1),
		Username: username, DisplayName: displayName, Password: password,
		IsAdmin: isAdmin, Enabled: true, PasswordChangeRequired: changeRequired,
	}
	fc.users[username] = user
	return user
}

func (fc *fakeCenter) user(username string) *fakeUser {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	return fc.users[username]
}

func (fc *fakeCenter) mintPAT(username, name string) string {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	fc.patSeq++
	token := fmt.Sprintf("fspat_test_%s_%02d", username, fc.patSeq)
	fc.pats[token] = username
	return token
}

func (fc *fakeCenter) mintConnector(username, credential string) *fakeConnector {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	if credential == "" {
		credential = "fsc_test_credential_0123456789"
	}
	connector := &fakeConnector{
		ConnectorID: fmt.Sprintf("11111111-2222-4333-8444-%012d", len(fc.connectors)+1),
		OwnerUserID: fc.users[username].UserID,
		Credential:  credential,
	}
	fc.connectors[connector.ConnectorID] = connector
	return connector
}

func (fc *fakeCenter) requestsFor(path string) []capturedRequest {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	var out []capturedRequest
	for _, req := range fc.requests {
		if req.Path == path {
			out = append(out, req)
		}
	}
	return out
}

func (fc *fakeCenter) requestCount() int {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	return len(fc.requests)
}

func (fc *fakeCenter) record(r *http.Request, body []byte, userID string) {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	fc.requests = append(fc.requests, capturedRequest{
		Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery,
		Header: r.Header.Clone(), Body: body, UserID: userID,
	})
}

func writeProblem(w http.ResponseWriter, status int, code, detail string, errors []map[string]any) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	payload := map[string]any{
		"type": "about:blank", "title": code, "status": status, "code": code, "detail": detail,
	}
	if errors != nil {
		payload["errors"] = errors
	}
	_ = json.NewEncoder(w).Encode(payload)
}

func (fc *fakeCenter) handleCA(w http.ResponseWriter, r *http.Request) {
	fc.mu.Lock()
	fault := fc.caFault
	fc.mu.Unlock()
	fc.record(r, nil, "")
	switch fault {
	case "unavailable":
		writeProblem(w, 503, "connector.certificate_unavailable", "deployment CA is not configured", nil)
		return
	case "bad_pem":
		w.Header().Set("X-Feedstock-CA-SHA256", fc.ca.fingerprint)
		w.WriteHeader(200)
		_, _ = w.Write([]byte("not a certificate\n"))
		return
	case "private_body":
		w.Header().Set("X-Feedstock-CA-SHA256", fc.ca.fingerprint)
		w.WriteHeader(200)
		_, _ = w.Write([]byte("-----BEGIN PRIVATE KEY-----\nnot-a-real-key\n-----END PRIVATE KEY-----\n"))
		return
	}
	header := fc.ca.fingerprint
	if fault == "header_mismatch" {
		header = strings.Repeat("0", 64)
	}
	if fault == "missing_header" {
		header = ""
	}
	if header != "" {
		w.Header().Set("X-Feedstock-CA-SHA256", header)
	}
	w.WriteHeader(200)
	_, _ = w.Write([]byte(fc.ca.certPEM))
}

func (fc *fakeCenter) handleHealth(w http.ResponseWriter, r *http.Request) {
	fc.record(r, nil, "")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

func (fc *fakeCenter) auth(r *http.Request, allowChangeRequired bool) (*fakeUser, string) {
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		token := strings.TrimPrefix(auth, "Bearer ")
		fc.mu.Lock()
		username, ok := fc.pats[token]
		fc.mu.Unlock()
		if !ok {
			return nil, "token_invalid"
		}
		user := fc.user(username)
		if user == nil || !user.Enabled {
			return nil, "account_disabled"
		}
		if user.PasswordChangeRequired && !allowChangeRequired {
			return nil, "password_change_required"
		}
		return user, ""
	}
	if cookie, err := r.Cookie("feedstock_session"); err == nil {
		fc.mu.Lock()
		username, ok := fc.sessions[cookie.Value]
		fc.mu.Unlock()
		if !ok {
			return nil, "token_invalid"
		}
		user := fc.user(username)
		if user == nil || !user.Enabled {
			return nil, "account_disabled"
		}
		if user.PasswordChangeRequired && !allowChangeRequired {
			return nil, "password_change_required"
		}
		return user, ""
	}
	return nil, "login_required"
}

func writeAuthProblem(w http.ResponseWriter, reason string) {
	switch reason {
	case "token_invalid":
		writeProblem(w, 401, "auth.token_invalid", "token is invalid", nil)
	case "account_disabled":
		writeProblem(w, 403, "auth.account_disabled", "account is disabled", nil)
	case "password_change_required":
		writeProblem(w, 403, "auth.password_change_required", "password change required", nil)
	default:
		writeProblem(w, 401, "auth.login_required", "login required", nil)
	}
}

func (fc *fakeCenter) handleLogin(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var payload struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	_ = json.Unmarshal(body, &payload)
	user := fc.user(payload.Username)
	userID := ""
	if user != nil {
		userID = user.UserID
	}
	fc.record(r, body, userID)
	if user == nil || user.Password != payload.Password || !user.Enabled {
		writeProblem(w, 401, "auth.invalid_credentials", "invalid credentials", nil)
		return
	}
	fc.mu.Lock()
	fc.passwordSeq++
	session := fmt.Sprintf("session-%d-%s", fc.passwordSeq, user.Username)
	fc.sessions[session] = user.Username
	fc.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: "feedstock_session", Value: session, Path: "/", HttpOnly: true})
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"password_change_required": user.PasswordChangeRequired,
		"user": map[string]any{
			"user_id": user.UserID, "username": user.Username, "display_name": user.DisplayName,
			"is_admin": user.IsAdmin, "enabled": user.Enabled,
		},
	})
}

func (fc *fakeCenter) handlePassword(w http.ResponseWriter, r *http.Request) {
	user, reason := fc.auth(r, true)
	body, _ := io.ReadAll(r.Body)
	userID := ""
	if user != nil {
		userID = user.UserID
	}
	fc.record(r, body, userID)
	if user == nil {
		writeAuthProblem(w, reason)
		return
	}
	var payload struct {
		Current string `json:"current_password"`
		New     string `json:"new_password"`
	}
	_ = json.Unmarshal(body, &payload)
	if payload.Current != user.Password {
		writeProblem(w, 401, "auth.invalid_credentials", "invalid credentials", nil)
		return
	}
	fc.mu.Lock()
	user.Password = payload.New
	user.PasswordChangeRequired = false
	fc.mu.Unlock()
	w.WriteHeader(204)
}

func (fc *fakeCenter) writeUser(w http.ResponseWriter, user *fakeUser) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"user_id": user.UserID, "username": user.Username, "display_name": user.DisplayName,
		"is_admin": user.IsAdmin, "enabled": user.Enabled,
	})
}

func (fc *fakeCenter) handleMe(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	user, reason := fc.auth(r, false)
	userID := ""
	if user != nil {
		userID = user.UserID
	}
	fc.record(r, body, userID)
	if user == nil {
		writeAuthProblem(w, reason)
		return
	}
	fc.writeUser(w, user)
}

func (fc *fakeCenter) handleCreatePAT(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	user, reason := fc.auth(r, false)
	userID := ""
	if user != nil {
		userID = user.UserID
	}
	fc.record(r, body, userID)
	if user == nil {
		writeAuthProblem(w, reason)
		return
	}
	var payload struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(body, &payload)
	token := fc.mintPAT(user.Username, payload.Name)
	fc.mu.Lock()
	patSeq := fc.patSeq
	fc.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(201)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"pat": map[string]any{
			"pat_id": fmt.Sprintf("22222222-3333-4444-8555-%012d", patSeq),
			"name":   payload.Name, "expires_at": time.Now().Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339),
		},
		"token": token,
	})
}

func (fc *fakeCenter) handleCreateConnector(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	user, reason := fc.auth(r, false)
	userID := ""
	if user != nil {
		userID = user.UserID
	}
	fc.record(r, body, userID)
	if user == nil {
		writeAuthProblem(w, reason)
		return
	}
	connector := fc.mintConnector(user.Username, fmt.Sprintf("fsc_test_credential_%04d", len(fc.connectors)+1))
	fc.mu.Lock()
	connector = fc.connectors[connector.ConnectorID]
	fc.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(201)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"connector": map[string]any{
			"connector_id": connector.ConnectorID,
			"owner":        map[string]any{"user_id": user.UserID, "display_name": user.DisplayName},
			"online":       false,
		},
		"credential": connector.Credential,
	})
}

func (fc *fakeCenter) handleConnectorDetail(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	user, reason := fc.auth(r, false)
	userID := ""
	if user != nil {
		userID = user.UserID
	}
	fc.record(r, body, userID)
	if user == nil {
		writeAuthProblem(w, reason)
		return
	}
	connectorID := r.URL.Query().Get("connector_id")
	fc.mu.Lock()
	connector := fc.connectors[connectorID]
	fc.mu.Unlock()
	if connector == nil {
		writeProblem(w, 404, "resource.not_found", "connector not found", nil)
		return
	}
	owner := fc.userByID(connector.OwnerUserID)
	if owner == nil || (owner.UserID != user.UserID && !user.IsAdmin) {
		writeProblem(w, 404, "resource.not_found", "connector not found", nil)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"connector_id": connector.ConnectorID,
		"owner":        map[string]any{"user_id": owner.UserID, "display_name": owner.DisplayName},
		"online":       false,
	})
}

func (fc *fakeCenter) userByID(userID string) *fakeUser {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	for _, user := range fc.users {
		if user.UserID == userID {
			return user
		}
	}
	return nil
}

func (fc *fakeCenter) handleIssue(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	user, reason := fc.auth(r, false)
	userID := ""
	if user != nil {
		userID = user.UserID
	}
	fc.record(r, body, userID)
	if user == nil {
		writeAuthProblem(w, reason)
		return
	}
	connectorID := r.URL.Query().Get("connector_id")
	fc.mu.Lock()
	connector := fc.connectors[connectorID]
	fault := fc.issueFault
	fc.mu.Unlock()
	if connector == nil || connector.OwnerUserID != user.UserID {
		writeProblem(w, 404, "resource.not_found", "connector not found", nil)
		return
	}
	switch fault {
	case "unavailable":
		writeProblem(w, 503, "connector.certificate_unavailable", "certificate issuance is not enabled", nil)
		return
	case "san_not_allowed":
		var parsed struct {
			SubjectAltNames []string `json:"subject_alt_names"`
		}
		_ = json.Unmarshal(body, &parsed)
		field := "subject_alt_names[0]"
		if len(parsed.SubjectAltNames) == 0 {
			field = "subject_alt_names"
		}
		writeProblem(w, 422, "connector.certificate_san_not_allowed", "SAN not allowed", []map[string]any{
			{"field": field, "message": "not in allowed scope", "code": "not_allowed"},
		})
		return
	case "bad_json":
		w.WriteHeader(200)
		_, _ = w.Write([]byte("not-json"))
		return
	}
	var parsed struct {
		SchemaVersion   string   `json:"schema_version"`
		PublicKeyPEM    string   `json:"public_key_pem"`
		SubjectAltNames []string `json:"subject_alt_names"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || parsed.SchemaVersion != "1" || parsed.PublicKeyPEM == "" {
		writeProblem(w, 400, "validation.failed", "invalid request", nil)
		return
	}
	block, _ := pem.Decode([]byte(parsed.PublicKeyPEM))
	if block == nil || block.Type != "PUBLIC KEY" {
		writeProblem(w, 400, "validation.failed", "invalid public key", nil)
		return
	}
	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		writeProblem(w, 400, "validation.failed", "invalid public key", nil)
		return
	}
	now := time.Now()
	notAfter := now.Add(24 * time.Hour).Truncate(time.Second)
	leaf := fc.ca.issueLeafWithPublicKey(fc.t, parsed.SubjectAltNames, pub, now.Add(-time.Minute), notAfter, true)
	fc.mu.Lock()
	fc.passwordSeq++
	seq := fc.passwordSeq
	fc.mu.Unlock()
	_ = seq
	if fault == "tamper_fingerprint" {
		leaf.fingerprint = strings.Repeat("0", 64)
	}
	if fault == "tamper_san" {
		leaf = fc.ca.issueLeafWithPublicKey(fc.t, append(parsed.SubjectAltNames, "dns:extra.example.internal"), pub, now.Add(-time.Minute), notAfter, true)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"schema_version":     "1",
		"certificate_pem":    leaf.certPEM,
		"ca_certificate_pem": fc.ca.certPEM,
		"fingerprint_sha256": leaf.fingerprint,
		"expires_at":         notAfter.UTC().Format(time.RFC3339),
	})
}

func (ca *testCA) issueLeafWithPublicKey(t *testing.T, sans []string, publicKey any, notBefore, notAfter time.Time, serverAuth bool) issuedCert {
	t.Helper()
	dnsNames, ips := parseSANSANs(sans)
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	extKeyUsage := []x509.ExtKeyUsage{}
	if serverAuth {
		extKeyUsage = append(extKeyUsage, x509.ExtKeyUsageServerAuth)
	}
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "connector.test"},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		IsCA:                  false,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           extKeyUsage,
		DNSNames:              dnsNames,
		IPAddresses:           ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.cert, publicKey, ca.key)
	if err != nil {
		t.Fatalf("issue leaf certificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse leaf certificate: %v", err)
	}
	sum := sha256.Sum256(der)
	return issuedCert{
		certPEM:     string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		cert:        cert,
		fingerprint: hex.EncodeToString(sum[:]),
	}
}

// ---------------------------------------------------------------------------
// Trust fixture + command fake
// ---------------------------------------------------------------------------

type trustFixture struct {
	root      string
	bundle    string
	anchorDir string
	anchor    string
}

func newTrustFixture(t *testing.T, distro, bundlePEM string) *trustFixture {
	t.Helper()
	root := filepath.Join(t.TempDir(), "trust-root")
	fixture := &trustFixture{root: root}
	switch distro {
	case "fedora", "rhel":
		fixture.bundle = filepath.Join(root, "etc", "pki", "ca-trust", "extracted", "pem", "tls-ca-bundle.pem")
		fixture.anchorDir = filepath.Join(root, "etc", "pki", "ca-trust", "source", "anchors")
	case "suse":
		fixture.bundle = filepath.Join(root, "etc", "ssl", "ca-bundle.pem")
		fixture.anchorDir = filepath.Join(root, "etc", "pki", "trust", "anchors")
	case "arch":
		fixture.bundle = filepath.Join(root, "etc", "ca-certificates", "extracted", "tls-ca-bundle.pem")
		fixture.anchorDir = filepath.Join(root, "etc", "ca-certificates", "trust-source", "anchors")
	case "alpine":
		fixture.bundle = filepath.Join(root, "etc", "ssl", "cert.pem")
		fixture.anchorDir = filepath.Join(root, "usr", "local", "share", "ca-certificates")
	default:
		fixture.bundle = filepath.Join(root, "etc", "ssl", "certs", "ca-certificates.crt")
		fixture.anchorDir = filepath.Join(root, "usr", "local", "share", "ca-certificates")
	}
	fixture.anchor = filepath.Join(fixture.anchorDir, "feedstock-connector-ca.crt")
	for _, dir := range []string{filepath.Join(root, "etc"), filepath.Dir(fixture.bundle), fixture.anchorDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	osRelease := "ID=ubuntu\n"
	switch distro {
	case "fedora":
		osRelease = "ID=fedora\n"
	case "rhel":
		osRelease = "ID=rhel\nID_LIKE=\"fedora\"\n"
	case "suse":
		osRelease = "ID=opensuse-leap\n"
	case "arch":
		osRelease = "ID=arch\n"
	case "alpine":
		osRelease = "ID=alpine\n"
	case "unknown":
		osRelease = "ID=customos\n"
	}
	if err := os.WriteFile(filepath.Join(root, "etc", "os-release"), []byte(osRelease), 0o644); err != nil {
		t.Fatalf("write os-release: %v", err)
	}
	if err := os.WriteFile(fixture.bundle, []byte(bundlePEM), 0o644); err != nil {
		t.Fatalf("write bundle: %v", err)
	}
	return fixture
}

type fakeTrustState struct {
	commands   []string
	sudoOK     bool
	winStore   string
	fixture    *trustFixture
	updateFail bool
}

func (s *fakeTrustState) run(name string, args []string, interactive bool) CommandResult {
	s.commands = append(s.commands, strings.TrimSpace(name+" "+strings.Join(args, " ")))
	return s.execute(name, args, interactive)
}

func (s *fakeTrustState) execute(name string, args []string, interactive bool) CommandResult {
	switch name {
	case "powershell.exe":
		script := ""
		if len(args) > 0 {
			script = args[len(args)-1]
		}
		want := "LocalMachine"
		if strings.Contains(script, "CurrentUser") {
			want = "CurrentUser"
		}
		if s.winStore == want {
			return CommandResult{Status: 0}
		}
		return CommandResult{Status: 1}
	case "certutil":
		if containsArg(args, "-user") {
			s.winStore = "CurrentUser"
		} else {
			s.winStore = "LocalMachine"
		}
		return CommandResult{Status: 0}
	case "sudo":
		rest := args
		if len(rest) > 0 && rest[0] == "-n" {
			rest = rest[1:]
		}
		if !s.sudoOK {
			return CommandResult{Status: 1}
		}
		if len(rest) == 0 {
			return CommandResult{Status: 1}
		}
		return s.execute(rest[0], rest[1:], interactive)
	case "install":
		operands := args
		for i, arg := range args {
			if arg == "--" {
				operands = args[i+1:]
				break
			}
		}
		if len(operands) < 2 {
			return CommandResult{Status: 1}
		}
		data, err := os.ReadFile(operands[0])
		if err != nil {
			return CommandResult{Status: 1}
		}
		if err := os.WriteFile(operands[1], data, 0o644); err != nil {
			return CommandResult{Status: 1}
		}
		return CommandResult{Status: 0}
	case "update-ca-certificates", "update-ca-trust", "trust":
		if s.updateFail {
			return CommandResult{Status: 1}
		}
		if s.fixture == nil || s.fixture.anchor == "" {
			return CommandResult{Status: 1}
		}
		anchor, err := os.ReadFile(s.fixture.anchor)
		if err != nil {
			return CommandResult{Status: 1}
		}
		bundle, err := os.ReadFile(s.fixture.bundle)
		if err != nil {
			return CommandResult{Status: 1}
		}
		if err := os.WriteFile(s.fixture.bundle, append(bundle, anchor...), 0o644); err != nil {
			return CommandResult{Status: 1}
		}
		return CommandResult{Status: 0}
	}
	return CommandResult{Status: 1}
}

func containsArg(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

// markTrusted writes caPEM as the system bundle content.
func markTrusted(t *testing.T, fixture *trustFixture, caPEM string) {
	t.Helper()
	if err := os.WriteFile(fixture.bundle, []byte(caPEM), 0o644); err != nil {
		t.Fatalf("write trusted bundle: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Terminal / run helpers
// ---------------------------------------------------------------------------

type scriptedAnswer struct {
	fragment string
	value    string
	secret   bool
}

type scriptedTerminal struct {
	tty       bool
	answers   []scriptedAnswer
	prompts   []string
	interrupt bool
}

func (s *scriptedTerminal) IsTTY() bool { return s.tty }

func (s *scriptedTerminal) consume(question string, secret bool) (string, error) {
	s.prompts = append(s.prompts, question)
	if s.interrupt {
		return "", ErrInterrupted
	}
	for i, answer := range s.answers {
		if answer.secret == secret && strings.Contains(question, answer.fragment) {
			s.answers = append(s.answers[:i], s.answers[i+1:]...)
			return answer.value, nil
		}
	}
	return "", ErrCanceled
}

func (s *scriptedTerminal) Prompt(question string) (string, error) {
	return s.consume(question, false)
}

func (s *scriptedTerminal) PromptSecret(question string) (string, error) {
	return s.consume(question, true)
}

type runResult struct {
	code   int
	stdout string
	stderr string
}

func runSetupCmd(t *testing.T, args []string, opts ...Option) runResult {
	t.Helper()
	var stdout, stderr bytes.Buffer
	base := []Option{
		WithIO(strings.NewReader(""), &stdout, &stderr),
		WithEnv([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}),
	}
	base = append(base, opts...)
	code := Run(args, base...)
	return runResult{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func runCACmd(t *testing.T, args []string, opts ...Option) runResult {
	t.Helper()
	var stdout, stderr bytes.Buffer
	base := []Option{
		WithIO(strings.NewReader(""), &stdout, &stderr),
		WithEnv([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}),
	}
	base = append(base, opts...)
	code := RunCA(args, base...)
	return runResult{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// freePortPair returns two consecutive free TCP ports on 127.0.0.1.
func freePortPair(t *testing.T) (int, int) {
	t.Helper()
	for attempt := 0; attempt < 200; attempt++ {
		first, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			continue
		}
		port := first.Addr().(*net.TCPAddr).Port
		second, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port+1))
		if err != nil {
			_ = first.Close()
			continue
		}
		_ = second.Close()
		_ = first.Close()
		if port < 65534 {
			return port, port + 1
		}
	}
	t.Fatalf("unable to find two free consecutive ports")
	return 0, 0
}

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return info.Mode().Perm()
}

// baseSetupArgs builds a minimal non-interactive setup invocation. Tests append
// scenario-specific options. The CA fingerprint and PAT file are provided by the
// caller so both download and file trust flows can be exercised.
func baseSetupArgs(fc *fakeCenter, dir string, port, mcpPort int, caFingerprint, patFile string) []string {
	args := []string{
		"--non-interactive",
		"--no-install-system-ca",
		"--install-dir", dir,
		"--center-url", fc.url,
		"--listen-host", "127.0.0.1",
		"--listen-port", fmt.Sprintf("%d", port),
		"--mcp-port", fmt.Sprintf("%d", mcpPort),
		"--public-fetch-origin", fmt.Sprintf("https://127.0.0.1:%d", port),
		"--local-api-url", fmt.Sprintf("https://127.0.0.1:%d", port),
		"--software-version", "0.2.0-test",
		"--heartbeat-interval-ms", "15000",
	}
	if caFingerprint != "" {
		args = append(args, "--ca-fingerprint", caFingerprint)
	}
	if patFile != "" {
		args = append(args, "--pat-file", patFile)
	}
	return args
}
