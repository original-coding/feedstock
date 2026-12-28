package center

import (
	"context"
	"crypto/x509"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
)

// 本文件覆盖公开 CA 下载接口、部署 CA/私钥配置组合（签发开关）、启动配置校验与审计写入失败。

func unsetEnvForTest(t *testing.T, key string) {
	t.Helper()
	old, ok := os.LookupEnv(key)
	if err := os.Unsetenv(key); err != nil {
		t.Fatalf("unset %s: %v", key, err)
	}
	t.Cleanup(func() {
		if ok {
			_ = os.Setenv(key, old)
		} else {
			_ = os.Unsetenv(key)
		}
	})
}

func auditRowCount(t *testing.T, h *Harness) int {
	t.Helper()
	var n int
	if err := h.Pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_events`).Scan(&n); err != nil {
		t.Fatalf("count audit rows: %v", err)
	}
	return n
}

func TestDeploymentCAEndpoint(t *testing.T) {
	t.Run("unconfigured-503", func(t *testing.T) {
		h := newPlainCertHarness(t, nil)
		before := auditRowCount(t, h)
		res := h.NewClient().Get("/api/v1/ca")
		res.ExpectProblem(t, http.StatusServiceUnavailable, apperr.CodeConnectorCertificateUnavailable)
		if strings.Contains(res.Text(), "PRIVATE KEY") || strings.Contains(res.Text(), caMarker) {
			t.Error("unconfigured /ca error must not leak CA material")
		}
		if got := auditRowCount(t, h); got != before {
			t.Errorf("/ca must not write audit events (before=%d after=%d)", before, got)
		}
	})

	t.Run("self-signed-public-and-no-audit", func(t *testing.T) {
		ca := newCertTestCA(t, "Feedstock Test Deployment CA", nil, true)
		h := newCertHarness(t, ca, nil)
		before := auditRowCount(t, h)

		// 无认证可访问；携带无效 Authorization 也不影响（公开端点不解析认证）。
		for _, hdr := range []map[string]string{nil, {"Authorization": "Bearer invalid-token"}} {
			c := h.NewClient()
			var res *Result
			if hdr == nil {
				res = c.Get("/api/v1/ca")
			} else {
				res = c.GetHeaders("/api/v1/ca", hdr)
			}
			res.ExpectStatus(t, http.StatusOK)
			if ct := res.Header.Get("Content-Type"); ct != "application/pem-certificate-chain" {
				t.Errorf("Content-Type=%q want application/pem-certificate-chain", ct)
			}
			if cc := res.Header.Get("Cache-Control"); cc != "no-store" {
				t.Errorf("Cache-Control=%q want no-store", cc)
			}
			if got := res.Text(); got != string(ca.CertPEM) {
				t.Errorf("/ca body differs from configured CA certificate PEM")
			}
			certs := decodePEMCertificates(t, res.Text())
			if len(certs) != 1 {
				t.Fatalf("expected 1 CA cert, got %d", len(certs))
			}
			if fp := res.Header.Get("X-Feedstock-CA-SHA256"); fp != certFingerprint(certs[0]) {
				t.Errorf("X-Feedstock-CA-SHA256=%q want %q", fp, certFingerprint(certs[0]))
			}
			if strings.Contains(res.Text(), "PRIVATE KEY") {
				t.Error("/ca must not expose private key")
			}
		}
		if got := auditRowCount(t, h); got != before {
			t.Errorf("/ca must not write audit events (before=%d after=%d)", before, got)
		}
	})

	t.Run("certificate-chain-order-and-signing", func(t *testing.T) {
		root := newCertTestCA(t, "Feedstock Test Root CA", nil, false)
		inter := newCertTestCA(t, "Feedstock Test Intermediate CA", root, false)
		chainFile := certChainFile(t, inter, root)
		interCA := *inter
		interCA.CertFile = chainFile
		h := newCertHarness(t, &interCA, nil)
		alice := h.SeedUser("alice", "Alice")
		conn, _ := h.SeedConnector(alice.UserID)
		aliceClient := h.UserClient("alice")
		key := newECClientKey(t)

		caRes := h.NewClient().Get("/api/v1/ca")
		caRes.ExpectStatus(t, http.StatusOK)
		wantBody := string(inter.CertPEM) + string(root.CertPEM)
		if caRes.Text() != wantBody {
			t.Error("chain PEM must preserve configured order (issuing CA first, root after)")
		}
		caCerts := decodePEMCertificates(t, caRes.Text())
		if len(caCerts) != 2 {
			t.Fatalf("expected 2 chain certs, got %d", len(caCerts))
		}
		if fp := caRes.Header.Get("X-Feedstock-CA-SHA256"); fp != certFingerprint(caCerts[0]) {
			t.Errorf("CA fingerprint must be first certificate's DER SHA-256: got %q want %q", fp, certFingerprint(caCerts[0]))
		}

		res := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, "dns:localhost"))
		res.ExpectStatus(t, http.StatusOK)
		var resp certificateIssueResponseJSON
		res.Decode(t, &resp)
		if resp.CACertificatePEM != caRes.Text() {
			t.Error("ca_certificate_pem must equal /ca chain PEM")
		}
		now := h.Now().UTC().Truncate(time.Second)
		leaf := verifyIssuedCertificate(t, &resp, caCerts, key.PublicKey, []string{"dns:localhost"}, now.Add(-5*time.Minute), now.Add(720*time.Hour))
		if leaf.SignatureAlgorithm != x509.ECDSAWithSHA256 {
			t.Errorf("signature algorithm=%v want ECDSAWithSHA256 for ECDSA CA", leaf.SignatureAlgorithm)
		}
	})

	t.Run("cert-only-enables-ca-but-not-issuance", func(t *testing.T) {
		ca := newCertTestCA(t, "Feedstock Test Deployment CA", nil, false)
		h := newPlainCertHarness(t, func(cfg *app.Config) {
			cfg.ConnectorCACertFile = ca.CertFile
		})
		alice := h.SeedUser("alice", "Alice")
		conn, _ := h.SeedConnector(alice.UserID)
		aliceClient := h.UserClient("alice")
		key := newECClientKey(t)

		h.NewClient().Get("/api/v1/ca").ExpectStatus(t, http.StatusOK)
		res := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, "dns:localhost"))
		res.ExpectProblem(t, http.StatusServiceUnavailable, apperr.CodeConnectorCertificateUnavailable)
		if strings.Contains(res.Text(), "BEGIN CERTIFICATE") {
			t.Error("unavailable issuance must not return certificate")
		}
		expectCertificateAudit(t, h, alice.UserID, conn.ConnectorID, "deny", apperr.CodeConnectorCertificateUnavailable)
	})

	t.Run("key-only-disables-both", func(t *testing.T) {
		ca := newCertTestCA(t, "Feedstock Test Deployment CA", nil, false)
		h := newPlainCertHarness(t, func(cfg *app.Config) {
			cfg.ConnectorCAKeyFile = ca.KeyFile
		})
		alice := h.SeedUser("alice", "Alice")
		conn, _ := h.SeedConnector(alice.UserID)
		aliceClient := h.UserClient("alice")
		key := newECClientKey(t)

		h.NewClient().Get("/api/v1/ca").ExpectProblem(t, http.StatusServiceUnavailable, apperr.CodeConnectorCertificateUnavailable)
		res := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, "dns:localhost"))
		res.ExpectProblem(t, http.StatusServiceUnavailable, apperr.CodeConnectorCertificateUnavailable)
		expectCertificateAudit(t, h, alice.UserID, conn.ConnectorID, "deny", apperr.CodeConnectorCertificateUnavailable)
	})

	t.Run("mismatched-key-keeps-ca-download-but-blocks-signing", func(t *testing.T) {
		ca1 := newCertTestCA(t, "Feedstock Test CA One", nil, false)
		ca2 := newCertTestCA(t, "Feedstock Test CA Two", nil, false)
		h := newPlainCertHarness(t, func(cfg *app.Config) {
			cfg.ConnectorCACertFile = ca1.CertFile
			cfg.ConnectorCAKeyFile = ca2.KeyFile
		})
		alice := h.SeedUser("alice", "Alice")
		conn, _ := h.SeedConnector(alice.UserID)
		aliceClient := h.UserClient("alice")
		key := newECClientKey(t)

		// /ca 只依赖 CA 证书；即使私钥不匹配（生产会在启动失败），证书本身仍可公开下载。
		caRes := h.NewClient().Get("/api/v1/ca")
		caRes.ExpectStatus(t, http.StatusOK)
		if caRes.Text() != string(ca1.CertPEM) {
			t.Error("/ca must return the configured CA certificate")
		}
		res := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, "dns:localhost"))
		res.ExpectProblem(t, http.StatusServiceUnavailable, apperr.CodeConnectorCertificateUnavailable)
		expectCertificateAudit(t, h, alice.UserID, conn.ConnectorID, "deny", apperr.CodeConnectorCertificateUnavailable)
	})

	t.Run("invalid-ca-cert-fails-closed", func(t *testing.T) {
		ca := newCertTestCA(t, "Feedstock Test Deployment CA", nil, false)
		h := newPlainCertHarness(t, func(cfg *app.Config) {
			cfg.ConnectorCACertFile = ca.KeyFile // 私钥文件不是合法 CA 证书
			cfg.ConnectorCAKeyFile = ca.KeyFile
		})
		h.NewClient().Get("/api/v1/ca").ExpectProblem(t, http.StatusServiceUnavailable, apperr.CodeConnectorCertificateUnavailable)
		alice := h.SeedUser("alice", "Alice")
		conn, _ := h.SeedConnector(alice.UserID)
		aliceClient := h.UserClient("alice")
		key := newECClientKey(t)
		res := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, "dns:localhost"))
		res.ExpectProblem(t, http.StatusServiceUnavailable, apperr.CodeConnectorCertificateUnavailable)
	})
}

func TestConnectorCertificateEd25519CA(t *testing.T) {
	ca := newEd25519CertTestCA(t, "Feedstock Test Ed25519 Deployment CA")
	h := newCertHarness(t, ca, nil)
	alice := h.SeedUser("alice", "Alice")
	conn, _ := h.SeedConnector(alice.UserID)
	aliceClient := h.UserClient("alice")
	key := newECClientKey(t)

	res := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, "dns:localhost"))
	res.ExpectStatus(t, http.StatusOK)
	var resp certificateIssueResponseJSON
	res.Decode(t, &resp)
	now := h.Now().UTC().Truncate(time.Second)
	leaf := verifyIssuedCertificate(t, &resp, []*x509.Certificate{ca.Cert}, key.PublicKey, []string{"dns:localhost"}, now.Add(-5*time.Minute), now.Add(720*time.Hour))
	if leaf.SignatureAlgorithm != x509.PureEd25519 {
		t.Errorf("leaf signature algorithm=%v want PureEd25519 for Ed25519 CA", leaf.SignatureAlgorithm)
	}
	expectCertificateAudit(t, h, alice.UserID, conn.ConnectorID, "allow", "ok")
}

func TestConnectorCAKeyUnsupportedTypeNamesSupportedAlgorithms(t *testing.T) {
	ca := newCertTestCA(t, "Feedstock Test Deployment CA", nil, false)
	unsupported := filepath.Join(t.TempDir(), "ca-openssh.key")
	writeFile0600(t, unsupported, []byte("-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n-----END OPENSSH PRIVATE KEY-----\n"))
	cfg := validConfig()
	cfg.ConnectorCACertFile = ca.CertFile
	cfg.ConnectorCAKeyFile = unsupported
	err := cfg.ValidateForServe()
	if err == nil {
		t.Fatal("ValidateForServe should reject an unsupported CA key type")
	}
	if !strings.Contains(err.Error(), "RSA, ECDSA or Ed25519") {
		t.Errorf("error should name supported CA key types (RSA, ECDSA or Ed25519): %v", err)
	}
	if strings.Contains(err.Error(), "AAAA") {
		t.Errorf("error must not leak key file contents: %v", err)
	}
}

// caMarker 用于断言错误响应不泄露 CA 证书 PEM 内容。
const caMarker = "-----BEGIN CERTIFICATE-----"

func TestConnectorCertificateAuditWriteFailureReturns500WithoutCertificate(t *testing.T) {
	ca := newCertTestCA(t, "Feedstock Test Deployment CA", nil, false)
	h := newCertHarness(t, ca, nil)
	alice := h.SeedUser("alice", "Alice")
	conn, _ := h.SeedConnector(alice.UserID)
	aliceClient := h.UserClient("alice")
	key := newECClientKey(t)

	ctx := context.Background()
	if _, err := h.Pool.Exec(ctx, `ALTER TABLE audit_events RENAME TO audit_events_cert_backup`); err != nil {
		t.Fatalf("temporarily rename audit_events: %v", err)
	}
	renamed := true
	defer func() {
		if renamed {
			_, _ = h.Pool.Exec(ctx, `ALTER TABLE audit_events_cert_backup RENAME TO audit_events`)
		}
	}()

	res := issueCertificate(aliceClient, conn.ConnectorID, certificateIssueBody(key.PublicKeyPEM, "dns:localhost"))
	res.ExpectProblem(t, http.StatusInternalServerError, apperr.CodeInternalError)
	if strings.Contains(res.Text(), "BEGIN CERTIFICATE") || strings.Contains(res.Text(), "certificate_pem") {
		t.Errorf("audit failure must not return certificate: %s", res.Text())
	}

	if _, err := h.Pool.Exec(ctx, `ALTER TABLE audit_events_cert_backup RENAME TO audit_events`); err != nil {
		t.Fatalf("restore audit_events: %v", err)
	}
	renamed = false
	if events := certificateAudits(h); len(events) != 0 {
		t.Errorf("audit failure must not leave partial allow audit, got %+v", events)
	}
}

func TestConnectorCertificateStartupConfig(t *testing.T) {
	for _, k := range []string{
		"CONNECTOR_CA_CERT_FILE", "CONNECTOR_CA_KEY_FILE", "CONNECTOR_CERT_TTL",
		"CONNECTOR_CERT_ALLOWED_DOMAINS", "CONNECTOR_CERT_ALLOWED_CIDRS", "CONNECTOR_CERT_MAX_SANS",
	} {
		t.Setenv(k, "")
	}
	t.Run("defaults-and-unset", func(t *testing.T) {
		unsetEnvForTest(t, "CONNECTOR_CERT_ALLOWED_DOMAINS")
		for _, k := range []string{
			"CONNECTOR_CA_CERT_FILE", "CONNECTOR_CA_KEY_FILE", "CONNECTOR_CERT_TTL",
			"CONNECTOR_CERT_ALLOWED_CIDRS", "CONNECTOR_CERT_MAX_SANS",
		} {
			t.Setenv(k, "")
		}
		t.Setenv("JWT_SECRET", "test-jwt-secret-0123456789abcdef0123456789")
		cfg, err := app.LoadConfig()
		if err != nil {
			t.Fatalf("LoadConfig with unset connector cert vars: %v", err)
		}
		if cfg.ConnectorCertTTL != 720*time.Hour {
			t.Errorf("default CONNECTOR_CERT_TTL=%s want 720h", cfg.ConnectorCertTTL)
		}
		if cfg.ConnectorCertMaxSANs != 8 {
			t.Errorf("default CONNECTOR_CERT_MAX_SANS=%d want 8", cfg.ConnectorCertMaxSANs)
		}
		if len(cfg.ConnectorCertAllowedDomains) != 1 || cfg.ConnectorCertAllowedDomains[0] != app.DefaultConnectorAllowedDomainSuffix {
			t.Errorf("allowed domains default=%v want [%s]", cfg.ConnectorCertAllowedDomains, app.DefaultConnectorAllowedDomainSuffix)
		}
		if len(cfg.ConnectorCertAllowedCIDRs) != 0 {
			t.Errorf("allowed cidrs must default empty: %v", cfg.ConnectorCertAllowedCIDRs)
		}
		if err := cfg.ValidateForServe(); err != nil {
			t.Errorf("unconfigured connector cert feature must not fail startup: %v", err)
		}
	})

	t.Run("env-parsing", func(t *testing.T) {
		ca := newCertTestCA(t, "Feedstock Test Deployment CA", nil, false)
		t.Setenv("JWT_SECRET", "test-jwt-secret-0123456789abcdef0123456789")
		t.Setenv("CONNECTOR_CA_CERT_FILE", ca.CertFile)
		t.Setenv("CONNECTOR_CA_KEY_FILE", ca.KeyFile)
		t.Setenv("CONNECTOR_CERT_TTL", "3600") // 整数秒
		t.Setenv("CONNECTOR_CERT_ALLOWED_DOMAINS", "example.internal, connector.example.internal")
		t.Setenv("CONNECTOR_CERT_ALLOWED_CIDRS", "10.0.0.0/8, 2001:db8::/32")
		t.Setenv("CONNECTOR_CERT_MAX_SANS", "4")
		cfg, err := app.LoadConfig()
		if err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}
		if cfg.ConnectorCACertFile != ca.CertFile || cfg.ConnectorCAKeyFile != ca.KeyFile {
			t.Errorf("CA file paths not loaded: %q %q", cfg.ConnectorCACertFile, cfg.ConnectorCAKeyFile)
		}
		if cfg.ConnectorCertTTL != time.Hour {
			t.Errorf("TTL=%s want 1h", cfg.ConnectorCertTTL)
		}
		if len(cfg.ConnectorCertAllowedDomains) != 2 || cfg.ConnectorCertAllowedDomains[0] != "example.internal" || cfg.ConnectorCertAllowedDomains[1] != "connector.example.internal" {
			t.Errorf("allowed domains=%v", cfg.ConnectorCertAllowedDomains)
		}
		if len(cfg.ConnectorCertAllowedCIDRs) != 2 || cfg.ConnectorCertAllowedCIDRs[0] != "10.0.0.0/8" || cfg.ConnectorCertAllowedCIDRs[1] != "2001:db8::/32" {
			t.Errorf("allowed cidrs=%v", cfg.ConnectorCertAllowedCIDRs)
		}
		if cfg.ConnectorCertMaxSANs != 4 {
			t.Errorf("max sans=%d want 4", cfg.ConnectorCertMaxSANs)
		}
		if err := cfg.ValidateForServe(); err != nil {
			t.Errorf("valid connector cert config failed validation: %v", err)
		}
	})

	t.Run("env-format-errors", func(t *testing.T) {
		for _, tc := range []struct{ key, val string }{
			{"CONNECTOR_CERT_TTL", "not-a-duration"},
			{"CONNECTOR_CERT_MAX_SANS", "not-an-int"},
		} {
			t.Run(tc.key, func(t *testing.T) {
				t.Setenv("JWT_SECRET", "test-jwt-secret-0123456789abcdef0123456789")
				t.Setenv(tc.key, tc.val)
				if _, err := app.LoadConfig(); err == nil {
					t.Errorf("LoadConfig should fail for %s=%q", tc.key, tc.val)
				}
			})
		}
	})

	t.Run("env-strict-lists-and-boundaries", func(t *testing.T) {
		// 启动失败：宽松/非法环境变量。
		for _, tc := range []struct{ key, val string }{
			{"CONNECTOR_CERT_TTL", "30m"},
			{"CONNECTOR_CERT_TTL", "9000h"},
			{"CONNECTOR_CERT_MAX_SANS", "0"},
			{"CONNECTOR_CERT_MAX_SANS", "9"},
			{"CONNECTOR_CERT_ALLOWED_DOMAINS", "UPPER.example"},
			{"CONNECTOR_CERT_ALLOWED_DOMAINS", "*.example.internal"},
			{"CONNECTOR_CERT_ALLOWED_DOMAINS", ".example.internal"},
			{"CONNECTOR_CERT_ALLOWED_DOMAINS", "example.internal."},
			{"CONNECTOR_CERT_ALLOWED_DOMAINS", "example.internal:443"},
			{"CONNECTOR_CERT_ALLOWED_DOMAINS", "example.internal,"},
			{"CONNECTOR_CERT_ALLOWED_DOMAINS", "a..b"},
			{"CONNECTOR_CERT_ALLOWED_CIDRS", "0.0.0.0/0"},
			{"CONNECTOR_CERT_ALLOWED_CIDRS", "::/0"},
			{"CONNECTOR_CERT_ALLOWED_CIDRS", "10.0.0.0/33"},
			{"CONNECTOR_CERT_ALLOWED_CIDRS", "10.0.0.1"},
			{"CONNECTOR_CERT_ALLOWED_CIDRS", "10.0.0.0/8,"},
		} {
			t.Run(tc.key+"="+tc.val, func(t *testing.T) {
				t.Setenv("JWT_SECRET", "test-jwt-secret-0123456789abcdef0123456789")
				t.Setenv(tc.key, tc.val)
				cfg, err := app.LoadConfig()
				if err != nil {
					// 格式解析阶段即失败（如 CIDR 留空项）也可接受：属于启动失败。
					return
				}
				if err := cfg.ValidateForServe(); err == nil {
					t.Errorf("ValidateForServe should fail for %s=%q", tc.key, tc.val)
				}
			})
		}
		// 边界值通过。
		for _, tc := range []struct {
			key, val string
		}{
			{"CONNECTOR_CERT_TTL", "1h"},
			{"CONNECTOR_CERT_TTL", "8760h"},
			{"CONNECTOR_CERT_MAX_SANS", "1"},
			{"CONNECTOR_CERT_MAX_SANS", "8"},
		} {
			t.Run("ok-"+tc.key+"="+tc.val, func(t *testing.T) {
				t.Setenv("JWT_SECRET", "test-jwt-secret-0123456789abcdef0123456789")
				t.Setenv(tc.key, tc.val)
				cfg, err := app.LoadConfig()
				if err != nil {
					t.Fatalf("LoadConfig: %v", err)
				}
				if err := cfg.ValidateForServe(); err != nil {
					t.Errorf("ValidateForServe should accept %s=%q: %v", tc.key, tc.val, err)
				}
			})
		}
	})

	t.Run("ca-material-startup-failures", func(t *testing.T) {
		ca1 := newCertTestCA(t, "Feedstock Test CA One", nil, false)
		ca2 := newCertTestCA(t, "Feedstock Test CA Two", nil, false)
		leafFile := writeCenterTLSCert(t, []string{"center.example.internal"}, nil)
		emptyFile := filepath.Join(t.TempDir(), "empty")
		writeFile0600(t, emptyFile, nil)
		missingFile := filepath.Join(t.TempDir(), "missing.pem")
		corruptFile := filepath.Join(t.TempDir(), "corrupt.pem")
		writeFile0600(t, corruptFile, []byte("not a pem file"))
		keyAsCert := filepath.Join(t.TempDir(), "key-as-cert.pem")
		writeFile0600(t, keyAsCert, ca1.KeyPEM)
		certAsKey := filepath.Join(t.TempDir(), "cert-as-key.pem")
		writeFile0600(t, certAsKey, ca1.CertPEM)

		cases := []struct {
			name   string
			cert   string
			key    string
			wantOK bool
		}{
			{"no-ca", "", "", true},
			{"cert-only", ca1.CertFile, "", true},
			{"key-only", "", ca1.KeyFile, true},
			{"both-valid", ca1.CertFile, ca1.KeyFile, true},
			{"cert-missing", missingFile, "", false},
			{"key-missing", "", missingFile, false},
			{"both-missing", missingFile, missingFile, false},
			{"cert-unreadable", missingFile, ca1.KeyFile, false},
			{"key-unreadable", ca1.CertFile, missingFile, false},
			{"cert-corrupt", corruptFile, "", false},
			{"cert-empty", emptyFile, "", false},
			{"cert-is-key", keyAsCert, ca1.KeyFile, false},
			{"cert-is-leaf", leafFile, "", false},
			{"cert-is-leaf-with-key", leafFile, ca1.KeyFile, false},
			{"key-corrupt", ca1.CertFile, corruptFile, false},
			{"key-empty", ca1.CertFile, emptyFile, false},
			{"key-is-cert", ca1.CertFile, certAsKey, false},
			{"mismatch", ca1.CertFile, ca2.KeyFile, false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cfg := validConfig()
				cfg.ConnectorCACertFile = tc.cert
				cfg.ConnectorCAKeyFile = tc.key
				err := cfg.ValidateForServe()
				if tc.wantOK {
					if err != nil {
						t.Errorf("ValidateForServe should accept %s: %v", tc.name, err)
					}
					return
				}
				if err == nil {
					t.Fatalf("ValidateForServe should reject %s", tc.name)
				}
				// 错误信息不得泄露私钥/证书内容或文件正文。
				msg := err.Error()
				for _, leak := range []string{"PRIVATE KEY", "BEGIN CERTIFICATE", "BEGIN PUBLIC KEY", "not a pem file"} {
					if strings.Contains(msg, leak) {
						t.Errorf("startup error leaks sensitive content %q: %s", leak, msg)
					}
				}
				if tc.key == ca2.KeyFile && strings.Contains(msg, "Feedstock Test") {
					t.Errorf("startup error contains certificate subject material: %s", msg)
				}
			})
		}
	})

	t.Run("policy-startup-failures-direct-config", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(cfg *app.Config)
			wantOK bool
		}{
			{"ttl-too-short", func(c *app.Config) { c.ConnectorCertTTL = 30 * time.Minute }, false},
			{"ttl-too-long", func(c *app.Config) { c.ConnectorCertTTL = 9000 * time.Hour }, false},
			{"ttl-zero", func(c *app.Config) { c.ConnectorCertTTL = 0 }, false},
			{"ttl-1h", func(c *app.Config) { c.ConnectorCertTTL = time.Hour }, true},
			{"ttl-8760h", func(c *app.Config) { c.ConnectorCertTTL = 8760 * time.Hour }, true},
			{"max-0", func(c *app.Config) { c.ConnectorCertMaxSANs = 0 }, false},
			{"max-9", func(c *app.Config) { c.ConnectorCertMaxSANs = 9 }, false},
			{"max-1", func(c *app.Config) { c.ConnectorCertMaxSANs = 1 }, true},
			{"domain-empty-item", func(c *app.Config) { c.ConnectorCertAllowedDomains = []string{"example.internal", ""} }, false},
			{"domain-upper", func(c *app.Config) { c.ConnectorCertAllowedDomains = []string{"Example.Internal"} }, false},
			{"domain-wildcard", func(c *app.Config) { c.ConnectorCertAllowedDomains = []string{"*.example.internal"} }, false},
			{"domain-leading-dot", func(c *app.Config) { c.ConnectorCertAllowedDomains = []string{".example.internal"} }, false},
			{"domain-port", func(c *app.Config) { c.ConnectorCertAllowedDomains = []string{"example.internal:443"} }, false},
			{"domain-valid", func(c *app.Config) {
				c.ConnectorCertAllowedDomains = []string{"example.internal", "connector.example.internal"}
			}, true},
			{"cidr-zero-v4", func(c *app.Config) { c.ConnectorCertAllowedCIDRs = []string{"0.0.0.0/0"} }, false},
			{"cidr-zero-v6", func(c *app.Config) { c.ConnectorCertAllowedCIDRs = []string{"::/0"} }, false},
			{"cidr-empty-item", func(c *app.Config) { c.ConnectorCertAllowedCIDRs = []string{"10.0.0.0/8", ""} }, false},
			{"cidr-invalid", func(c *app.Config) { c.ConnectorCertAllowedCIDRs = []string{"10.0.0.0/33"} }, false},
			{"cidr-valid", func(c *app.Config) {
				c.ConnectorCertAllowedCIDRs = []string{"10.0.0.0/8", "2001:db8::/32"}
			}, true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cfg := validConfig()
				tc.mutate(cfg)
				err := cfg.ValidateForServe()
				if tc.wantOK && err != nil {
					t.Errorf("ValidateForServe should accept %s: %v", tc.name, err)
				}
				if !tc.wantOK && err == nil {
					t.Errorf("ValidateForServe should reject %s", tc.name)
				}
			})
		}
	})
}

// 确认 audit 动作已知，可被 /audit/query 过滤（与 spec/audit-actions.md 一致）。
func TestConnectorCertificateAuditActionRegistered(t *testing.T) {
	if !audit.KnownActions[audit.ActionConnectorCertificateIssue] {
		t.Fatal("connector.certificate_issue must be registered in audit.KnownActions")
	}
	if audit.ActionConnectorCertificateIssue != "connector.certificate_issue" {
		t.Fatalf("unexpected action constant: %q", audit.ActionConnectorCertificateIssue)
	}
}
