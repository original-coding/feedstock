package setup

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"
)

func TestFingerprintAndPEMHelpers(t *testing.T) {
	ca := newTestCA(t)
	ca2 := newTestCA(t)

	if got, ok := normalizeFingerprint(ca.fingerprint); !ok || got != ca.fingerprint {
		t.Fatalf("canonical fingerprint rejected: %v %q", ok, got)
	}
	upperColon := strings.ToUpper(ca.fingerprint[:32]) + ":" + strings.ToUpper(ca.fingerprint[32:])
	if got, ok := normalizeFingerprint("sha256:" + upperColon); !ok || got != ca.fingerprint {
		t.Fatalf("uppercase/colon/prefix fingerprint rejected: %v %q", ok, got)
	}
	for _, invalid := range []string{"", "abc", strings.Repeat("g", 64), strings.Repeat("0", 63), strings.Repeat("0", 65)} {
		if _, ok := normalizeFingerprint(invalid); ok {
			t.Fatalf("invalid fingerprint %q accepted", invalid)
		}
	}

	blocks, err := parseCertificatePEMBlocks(ca.certPEM)
	if err != nil || len(blocks) != 1 {
		t.Fatalf("parse CA PEM: blocks=%d err=%v", len(blocks), err)
	}
	crlf := strings.ReplaceAll(ca.certPEM+"\n\n"+ca2.certPEM, "\n", "\r\n")
	blocks, err = parseCertificatePEMBlocks(crlf)
	if err != nil || len(blocks) != 2 {
		t.Fatalf("parse CRLF chain: blocks=%d err=%v", len(blocks), err)
	}
	key := generateRSAKey(t)
	if _, err := parseCertificatePEMBlocks(key.privateKeyPEM); err == nil || !strings.Contains(err.Error(), "CERTIFICATE") {
		t.Fatalf("private key PEM must be rejected: %v", err)
	}
	if _, err := parseCertificatePEMBlocks("prefix\n" + ca.certPEM); err == nil {
		t.Fatalf("stray text PEM must be rejected")
	}
	if _, err := parseCertificatePEMBlocks(""); err == nil {
		t.Fatalf("empty PEM must be rejected")
	}

	chain, err := parseCABundle(ca.certPEM + ca2.certPEM)
	if err != nil || len(chain.certs) != 2 || chain.fingerprint != ca.fingerprint {
		t.Fatalf("parse CA chain: err=%v fingerprint=%s", err, chain.fingerprint)
	}
	leaf := ca.issueLeaf(t, []string{"dns:localhost"}, generateRSAKey(t), time.Now().Add(-time.Hour), time.Now().Add(time.Hour), true)
	if _, err := parseCABundle(leaf.certPEM); err == nil || !strings.Contains(err.Error(), "非 CA") {
		t.Fatalf("leaf in CA bundle must be rejected: %v", err)
	}
}

func TestConnectorDomainHelpers(t *testing.T) {
	// sha256("abc") = ba7816bf8f01cfea...
	if got := connectorDomainFor("abc"); got != "ba7816bf.feedstock-connector.internal" {
		t.Fatalf("connectorDomainFor(abc) = %q", got)
	}
	if !isConnectorDomainCandidate("ba7816bf.feedstock-connector.internal") {
		t.Fatalf("candidate not recognised")
	}
	if !isConnectorDomainCandidate("BA7816BF.FEEDSTOCK-CONNECTOR.INTERNAL") {
		t.Fatalf("candidate should be case-insensitive")
	}
	for _, host := range []string{"zzzzzzzz.feedstock-connector.internal", "ba7816bf.other.internal", "ba7816b.feedstock-connector.internal"} {
		if isConnectorDomainCandidate(host) {
			t.Fatalf("%q should not be a connector domain candidate", host)
		}
	}
	if got := fetchURLFromOrigin("https://connector.example.internal:9044"); got != "https://connector.example.internal:9044/v1/files/content" {
		t.Fatalf("fetchURLFromOrigin = %q", got)
	}
	if got := mcpEndpointURL(9045); got != "http://127.0.0.1:9045/mcp" {
		t.Fatalf("mcpEndpointURL = %q", got)
	}
}

func TestDeriveSubjectAltNames(t *testing.T) {
	base := sanInput{
		publicFetchOrigin: "https://127.0.0.1:9044",
		connectorDomain:   "ba7816bf.feedstock-connector.internal",
		externalIP:        "127.0.0.1",
		listenHost:        "0.0.0.0",
		localAPIURL:       "https://127.0.0.1:9044",
	}
	sans, err := deriveSubjectAltNames(base)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	want := []string{"dns:localhost", "ip:127.0.0.1", "dns:ba7816bf.feedstock-connector.internal"}
	if strings.Join(sans, ",") != strings.Join(want, ",") {
		t.Fatalf("sans = %v, want %v", sans, want)
	}

	// Extra SAN allows a public host and is added to the set.
	extra := base
	extra.publicFetchOrigin = "https://connector.example.internal:9044"
	extra.extraSANs = []string{"dns:connector.example.internal", "ip:10.0.0.5"}
	sans, err = deriveSubjectAltNames(extra)
	if err != nil {
		t.Fatalf("derive with extra: %v", err)
	}
	joined := strings.Join(sans, ",")
	for _, want := range []string{"dns:connector.example.internal", "ip:10.0.0.5", "dns:ba7816bf.feedstock-connector.internal"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("sans %v missing %s", sans, want)
		}
	}

	// public_fetch_origin host must be covered.
	badPublic := base
	badPublic.publicFetchOrigin = "https://other.example.internal:9044"
	if _, err := deriveSubjectAltNames(badPublic); err == nil || !strings.Contains(err.Error(), "public_fetch_origin 的主机不在证书 SAN 中") {
		t.Fatalf("uncovered public host error = %v", err)
	}

	// Non-loopback local_api_url must be covered; listen_host adds it.
	badLocal := base
	badLocal.localAPIURL = "https://192.168.1.20:9044"
	if _, err := deriveSubjectAltNames(badLocal); err == nil || !strings.Contains(err.Error(), "local_api_url") {
		t.Fatalf("uncovered local api error = %v", err)
	}
	coveredLocal := badLocal
	coveredLocal.listenHost = "192.168.1.20"
	if _, err := deriveSubjectAltNames(coveredLocal); err != nil {
		t.Fatalf("listen_host should cover local api host: %v", err)
	}

	// IPv6 external IP and listen host.
	ipv6 := base
	ipv6.externalIP = "::1"
	ipv6.publicFetchOrigin = "https://[::1]:9044"
	ipv6.listenHost = "::"
	sans, err = deriveSubjectAltNames(ipv6)
	if err != nil {
		t.Fatalf("ipv6 derive: %v", err)
	}
	if !strings.Contains(strings.Join(sans, ","), "ip:::1") {
		t.Fatalf("ipv6 sans = %v", sans)
	}

	// Too many SAN entries.
	tooMany := base
	tooMany.extraSANs = []string{
		"dns:a.example.internal", "dns:b.example.internal", "dns:c.example.internal", "dns:d.example.internal",
		"dns:e.example.internal", "dns:f.example.internal", "dns:g.example.internal",
	}
	if _, err := deriveSubjectAltNames(tooMany); err == nil || !strings.Contains(err.Error(), "超过 8 项") {
		t.Fatalf("too many SANs error = %v", err)
	}

	// Invalid extra SAN syntax and invalid connector domain.
	if _, err := deriveSubjectAltNames(sanInput{publicFetchOrigin: "https://127.0.0.1:9044", connectorDomain: "bad domain", externalIP: "127.0.0.1", listenHost: "0.0.0.0", localAPIURL: "https://127.0.0.1:9044"}); err == nil {
		t.Fatalf("invalid connector domain accepted")
	}
	badExtra := base
	badExtra.extraSANs = []string{"connector.example.internal"}
	if _, err := deriveSubjectAltNames(badExtra); err == nil || !strings.Contains(err.Error(), "dns:<主机名>") {
		t.Fatalf("invalid extra SAN error = %v", err)
	}
}

func TestGenerateTLSKeyPair(t *testing.T) {
	pair, err := generateTLSKeyPair()
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if !strings.HasPrefix(pair.publicKeyPEM, "-----BEGIN PUBLIC KEY-----") {
		t.Fatalf("public key PEM must be SPKI: %q", pair.publicKeyPEM[:min(40, len(pair.publicKeyPEM))])
	}
	if strings.Contains(pair.publicKeyPEM, "PRIVATE KEY") {
		t.Fatalf("public key PEM contains private material")
	}
	block, _ := pem.Decode([]byte(pair.privateKeyPEM))
	if block == nil || block.Type != "PRIVATE KEY" {
		t.Fatalf("private key must be PKCS#8 PEM")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatalf("parse private key: %v", err)
	}
	rsaKey, ok := key.(*rsa.PrivateKey)
	if !ok || rsaKey.N.BitLen() != 2048 {
		t.Fatalf("expected RSA 2048 key")
	}
	pubBlock, _ := pem.Decode([]byte(pair.publicKeyPEM))
	pub, err := x509.ParsePKIXPublicKey(pubBlock.Bytes)
	if err != nil {
		t.Fatalf("parse public key: %v", err)
	}
	derived, err := x509.MarshalPKIXPublicKey(&rsaKey.PublicKey)
	if err != nil {
		t.Fatalf("marshal public key: %v", err)
	}
	gotDER, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatalf("marshal parsed public key: %v", err)
	}
	if string(derived) != string(gotDER) {
		t.Fatalf("SPKI public key does not match private key")
	}
}

type issuedResponseFixture struct {
	now      time.Time
	sans     []string
	key      keyMaterial
	response map[string]any
}

func makeIssuedResponse(t *testing.T, ca *testCA, now time.Time, sans []string, key keyMaterial, serverAuth bool) issuedResponseFixture {
	t.Helper()
	notAfter := now.Add(24 * time.Hour).Truncate(time.Second)
	leaf := ca.issueLeaf(t, sans, key, now.Add(-time.Minute), notAfter, serverAuth)
	response := map[string]any{
		"schema_version":     "1",
		"certificate_pem":    leaf.certPEM,
		"ca_certificate_pem": ca.certPEM,
		"fingerprint_sha256": leaf.fingerprint,
		"expires_at":         notAfter.UTC().Format(time.RFC3339),
	}
	return issuedResponseFixture{now: now, sans: sans, key: key, response: response}
}

func marshalResponse(t *testing.T, response map[string]any) []byte {
	t.Helper()
	data, err := json.Marshal(response)
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	return data
}

func TestValidateIssuedCertificate(t *testing.T) {
	ca := newTestCA(t)
	otherCA := newTestCA(t)
	now := time.Now().Truncate(time.Second)
	sans := []string{"dns:localhost", "ip:127.0.0.1", "dns:ba7816bf.feedstock-connector.internal"}

	validFixture := func(t *testing.T) issuedResponseFixture {
		return makeIssuedResponse(t, ca, now, sans, generateRSAKey(t), true)
	}

	t.Run("valid", func(t *testing.T) {
		fx := validFixture(t)
		info, err := validateIssuedCertificate(validateIssuedInput{
			response: marshalResponse(t, fx.response), trustedCAPEM: ca.certPEM,
			expectedSANs: sans, privateKeyPEM: fx.key.privateKeyPEM, now: now,
		})
		if err != nil {
			t.Fatalf("validate valid response: %v", err)
		}
		if info.leafFingerprint != fx.response["fingerprint_sha256"] || info.caFingerprint != ca.fingerprint {
			t.Fatalf("fingerprints = %s/%s", info.leafFingerprint, info.caFingerprint)
		}
		if len(info.sans) != len(sans) {
			t.Fatalf("sans = %v", info.sans)
		}
		if !strings.Contains(info.certificatePEM, "BEGIN CERTIFICATE") {
			t.Fatalf("certificate PEM missing")
		}
	})

	checkError := func(t *testing.T, fx issuedResponseFixture, trustedPEM, want string) {
		t.Helper()
		_, err := validateIssuedCertificate(validateIssuedInput{
			response: marshalResponse(t, fx.response), trustedCAPEM: trustedPEM,
			expectedSANs: sans, privateKeyPEM: fx.key.privateKeyPEM, now: now,
		})
		if err == nil {
			t.Fatalf("expected error containing %q, got nil", want)
		}
		if want != "" && !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want substring %q", err.Error(), want)
		}
	}

	t.Run("unknown field", func(t *testing.T) {
		fx := validFixture(t)
		fx.response["extra"] = "x"
		checkError(t, fx, ca.certPEM, "未知字段")
	})
	t.Run("missing field", func(t *testing.T) {
		fx := validFixture(t)
		delete(fx.response, "expires_at")
		checkError(t, fx, ca.certPEM, "缺少字段")
	})
	t.Run("bad schema version", func(t *testing.T) {
		fx := validFixture(t)
		fx.response["schema_version"] = "2"
		checkError(t, fx, ca.certPEM, "schema_version")
	})
	t.Run("response CA differs from trusted CA", func(t *testing.T) {
		fx := makeIssuedResponse(t, otherCA, now, sans, generateRSAKey(t), true)
		checkError(t, fx, ca.certPEM, "指纹不一致")
	})
	t.Run("leaf fingerprint mismatch", func(t *testing.T) {
		fx := validFixture(t)
		fx.response["fingerprint_sha256"] = strings.Repeat("0", 64)
		checkError(t, fx, ca.certPEM, "fingerprint_sha256")
	})
	t.Run("expires_at mismatch", func(t *testing.T) {
		fx := validFixture(t)
		fx.response["expires_at"] = now.Add(48 * time.Hour).UTC().Format(time.RFC3339)
		checkError(t, fx, ca.certPEM, "expires_at")
	})
	t.Run("invalid expires_at format", func(t *testing.T) {
		fx := validFixture(t)
		fx.response["expires_at"] = "not-a-time"
		checkError(t, fx, ca.certPEM, "RFC 3339")
	})
	t.Run("SAN extra", func(t *testing.T) {
		fx := makeIssuedResponse(t, ca, now, append(append([]string{}, sans...), "dns:extra.example.internal"), generateRSAKey(t), true)
		checkError(t, fx, ca.certPEM, "SAN 与请求不一致")
	})
	t.Run("SAN missing", func(t *testing.T) {
		fx := makeIssuedResponse(t, ca, now, sans[:2], generateRSAKey(t), true)
		checkError(t, fx, ca.certPEM, "SAN 与请求不一致")
	})
	t.Run("key mismatch", func(t *testing.T) {
		fx := validFixture(t)
		otherKey := generateRSAKey(t)
		fx.key = otherKey
		checkError(t, fx, ca.certPEM, "公钥与本机私钥不匹配")
	})
	t.Run("missing serverAuth", func(t *testing.T) {
		fx := makeIssuedResponse(t, ca, now, sans, generateRSAKey(t), false)
		checkError(t, fx, ca.certPEM, "serverAuth")
	})
	t.Run("expired leaf", func(t *testing.T) {
		fx := validFixture(t)
		_, err := validateIssuedCertificate(validateIssuedInput{
			response: marshalResponse(t, fx.response), trustedCAPEM: ca.certPEM,
			expectedSANs: sans, privateKeyPEM: fx.key.privateKeyPEM, now: now.Add(48 * time.Hour),
		})
		if err == nil || !strings.Contains(err.Error(), "已过期") {
			t.Fatalf("expired leaf error = %v", err)
		}
	})
	t.Run("CA chain order error", func(t *testing.T) {
		fx := validFixture(t)
		fx.response["ca_certificate_pem"] = ca.certPEM + otherCA.certPEM
		checkError(t, fx, ca.certPEM, "CA 证书链不完整或顺序错误")
	})
	t.Run("invalid CA PEM", func(t *testing.T) {
		fx := validFixture(t)
		fx.response["ca_certificate_pem"] = "not a cert"
		checkError(t, fx, ca.certPEM, "CA 证书无效")
	})
	t.Run("malformed JSON", func(t *testing.T) {
		_, err := validateIssuedCertificate(validateIssuedInput{
			response: []byte("not-json"), trustedCAPEM: ca.certPEM,
			expectedSANs: sans, privateKeyPEM: generateRSAKey(t).privateKeyPEM, now: now,
		})
		if err == nil {
			t.Fatalf("malformed response accepted")
		}
	})
}

func TestValidateExistingCertificate(t *testing.T) {
	ca := newTestCA(t)
	now := time.Now().Truncate(time.Second)
	required := []string{"dns:localhost", "ip:127.0.0.1", "dns:ba7816bf.feedstock-connector.internal"}

	t.Run("valid with extra SAN", func(t *testing.T) {
		key := generateRSAKey(t)
		leaf := ca.issueLeaf(t, append(append([]string{}, required...), "dns:extra.example.internal"), key, now.Add(-time.Hour), now.Add(24*time.Hour), true)
		info, err := validateExistingCertificate(validateExistingInput{
			certificatePEM: leaf.certPEM, privateKeyPEM: key.privateKeyPEM, caPEM: ca.certPEM,
			requiredSANs: required, now: now,
		})
		if err != nil {
			t.Fatalf("validate existing: %v", err)
		}
		if info.leafFingerprint != leaf.fingerprint || len(info.sans) != 4 {
			t.Fatalf("metadata = %+v", info)
		}
	})

	t.Run("ECDSA P-256 accepted", func(t *testing.T) {
		key := generateECDSAKey(t)
		leaf := ca.issueLeaf(t, required, key, now.Add(-time.Hour), now.Add(24*time.Hour), true)
		if _, err := validateExistingCertificate(validateExistingInput{
			certificatePEM: leaf.certPEM, privateKeyPEM: key.privateKeyPEM, caPEM: ca.certPEM,
			requiredSANs: required, now: now,
		}); err != nil {
			t.Fatalf("ECDSA certificate rejected: %v", err)
		}
	})

	t.Run("missing required SAN", func(t *testing.T) {
		key := generateRSAKey(t)
		leaf := ca.issueLeaf(t, required[:2], key, now.Add(-time.Hour), now.Add(24*time.Hour), true)
		_, err := validateExistingCertificate(validateExistingInput{
			certificatePEM: leaf.certPEM, privateKeyPEM: key.privateKeyPEM, caPEM: ca.certPEM,
			requiredSANs: required, now: now,
		})
		if err == nil || !strings.Contains(err.Error(), "SAN 未覆盖") {
			t.Fatalf("missing SAN error = %v", err)
		}
	})

	t.Run("key mismatch", func(t *testing.T) {
		key := generateRSAKey(t)
		leaf := ca.issueLeaf(t, required, key, now.Add(-time.Hour), now.Add(24*time.Hour), true)
		_, err := validateExistingCertificate(validateExistingInput{
			certificatePEM: leaf.certPEM, privateKeyPEM: generateRSAKey(t).privateKeyPEM, caPEM: ca.certPEM,
			requiredSANs: required, now: now,
		})
		if err == nil || !strings.Contains(err.Error(), "公钥与私钥不匹配") {
			t.Fatalf("key mismatch error = %v", err)
		}
	})

	t.Run("expired", func(t *testing.T) {
		key := generateRSAKey(t)
		leaf := ca.issueLeaf(t, required, key, now.Add(-48*time.Hour), now.Add(-time.Hour), true)
		_, err := validateExistingCertificate(validateExistingInput{
			certificatePEM: leaf.certPEM, privateKeyPEM: key.privateKeyPEM, caPEM: ca.certPEM,
			requiredSANs: required, now: now,
		})
		if err == nil || !strings.Contains(err.Error(), "已过期") {
			t.Fatalf("expired error = %v", err)
		}
	})

	t.Run("wrong CA", func(t *testing.T) {
		other := newTestCA(t)
		key := generateRSAKey(t)
		leaf := other.issueLeaf(t, required, key, now.Add(-time.Hour), now.Add(24*time.Hour), true)
		_, err := validateExistingCertificate(validateExistingInput{
			certificatePEM: leaf.certPEM, privateKeyPEM: key.privateKeyPEM, caPEM: ca.certPEM,
			requiredSANs: required, now: now,
		})
		if err == nil || !strings.Contains(err.Error(), "证书链校验失败") {
			t.Fatalf("wrong CA error = %v", err)
		}
	})

	t.Run("missing serverAuth when EKU present", func(t *testing.T) {
		key := generateRSAKey(t)
		rsaKey := key.publicKey.(*rsa.PublicKey)
		template := &x509.Certificate{
			SerialNumber:          big.NewInt(0x4242),
			Subject:               pkix.Name{CommonName: "client-only"},
			NotBefore:             now.Add(-time.Hour),
			NotAfter:              now.Add(24 * time.Hour),
			BasicConstraintsValid: true,
			KeyUsage:              x509.KeyUsageDigitalSignature,
			ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
			DNSNames:              []string{"localhost", "ba7816bf.feedstock-connector.internal"},
			IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		}
		der, err := x509.CreateCertificate(rand.Reader, template, ca.cert, rsaKey, ca.key)
		if err != nil {
			t.Fatalf("create clientAuth leaf: %v", err)
		}
		leafPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
		_, err = validateExistingCertificate(validateExistingInput{
			certificatePEM: leafPEM, privateKeyPEM: key.privateKeyPEM, caPEM: ca.certPEM,
			requiredSANs: required, now: now,
		})
		if err == nil || !strings.Contains(err.Error(), "serverAuth") {
			t.Fatalf("missing serverAuth error = %v", err)
		}
	})

	t.Run("unsupported key type", func(t *testing.T) {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatalf("generate ed25519: %v", err)
		}
		leaf := ca.issueLeafWithPublicKey(t, required, pub, now.Add(-time.Hour), now.Add(24*time.Hour), true)
		der, err := x509.MarshalPKCS8PrivateKey(priv)
		if err != nil {
			t.Fatalf("marshal ed25519: %v", err)
		}
		keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
		_, err = validateExistingCertificate(validateExistingInput{
			certificatePEM: leaf.certPEM, privateKeyPEM: keyPEM, caPEM: ca.certPEM,
			requiredSANs: required, now: now,
		})
		if err == nil || !strings.Contains(err.Error(), "私钥类型不受支持") {
			t.Fatalf("ed25519 error = %v", err)
		}
	})

	t.Run("encrypted private key rejected", func(t *testing.T) {
		key := generateRSAKey(t)
		leaf := ca.issueLeaf(t, required, key, now.Add(-time.Hour), now.Add(24*time.Hour), true)
		encrypted := string(pem.EncodeToMemory(&pem.Block{Type: "ENCRYPTED PRIVATE KEY", Bytes: []byte("ciphertext")}))
		_, err := validateExistingCertificate(validateExistingInput{
			certificatePEM: leaf.certPEM, privateKeyPEM: encrypted, caPEM: ca.certPEM,
			requiredSANs: required, now: now,
		})
		if err == nil || !strings.Contains(err.Error(), "私钥无法解析") {
			t.Fatalf("encrypted key error = %v", err)
		}
	})
}

func TestCenterOriginsFromCert(t *testing.T) {
	ca := newTestCA(t)
	key := generateRSAKey(t)
	leaf := ca.issueLeaf(t, []string{"dns:localhost", "dns:center.feedstock.internal", "ip:127.0.0.1", "ip:::1"}, key, time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour), true)
	origins := centerOriginsFromCert("https://127.0.0.1:9043", leaf.cert)
	want := []string{"https://127.0.0.1:9043", "https://localhost:9043", "https://center.feedstock.internal:9043", "https://[::1]:9043"}
	seen := map[string]bool{}
	for _, origin := range origins {
		seen[origin] = true
	}
	for _, entry := range want {
		if !seen[entry] {
			t.Fatalf("origins %v missing %q", origins, entry)
		}
	}
	if origins[0] != "https://127.0.0.1:9043" {
		t.Fatalf("base origin must be first: %v", origins)
	}

	// Default port is omitted from constructed origins.
	origins = centerOriginsFromCert("https://center.example.internal", leaf.cert)
	if len(origins) == 0 || origins[0] != "https://center.example.internal" {
		t.Fatalf("default-port origin = %v", origins)
	}
}

func TestSHA256Vector(t *testing.T) {
	sum := sha256.Sum256([]byte("abc"))
	if hex.EncodeToString(sum[:]) != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("unexpected sha256 vector")
	}
}
