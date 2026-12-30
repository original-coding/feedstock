package setup

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/original-coding/feedstock/src/internal/connector/config"
)

const (
	serverAuthOID       = "1.3.6.1.5.5.7.3.1"
	clockSkew           = 5 * time.Minute
	maxSANEntries       = 8
	maxFingerprintBytes = 64
)

// TlsValidationError marks certificate/key material validation failures.
type TlsValidationError struct{ Message string }

func (e *TlsValidationError) Error() string { return e.Message }

func tlsErrorf(format string, args ...any) error {
	return &TlsValidationError{Message: fmt.Sprintf(format, args...)}
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// normalizeFingerprint accepts uppercase, colons, whitespace and a sha256: prefix.
func normalizeFingerprint(input string) (string, bool) {
	value := strings.ToLower(strings.TrimSpace(input))
	value = strings.TrimPrefix(value, "sha256:")
	value = strings.NewReplacer(":", "", " ", "", "\t", "").Replace(value)
	if len(value) != maxFingerprintBytes {
		return "", false
	}
	decoded, err := hex.DecodeString(value)
	if err != nil || len(decoded) != 32 {
		return "", false
	}
	return value, true
}

func isLowerHex64(value string) bool {
	if len(value) != maxFingerprintBytes {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// parseCertificatePEMBlocks extracts PEM CERTIFICATE blocks and rejects private
// keys, other block types and stray text.
func parseCertificatePEMBlocks(pemText string) ([]string, error) {
	normalized := strings.TrimSpace(strings.ReplaceAll(pemText, "\r\n", "\n"))
	if normalized == "" {
		return nil, tlsErrorf("证书 PEM 内容为空")
	}
	lines := strings.Split(normalized, "\n")
	var blocks []string
	var current []string
	blockType := ""
	collecting := false
	for _, rawLine := range lines {
		line := strings.TrimRight(rawLine, " \t")
		if !collecting {
			if strings.TrimSpace(line) == "" {
				continue
			}
			if !strings.HasPrefix(line, "-----BEGIN ") || !strings.HasSuffix(line, "-----") {
				return nil, tlsErrorf("证书 PEM 含无法识别的非证书内容")
			}
			kind := strings.TrimSuffix(strings.TrimPrefix(line, "-----BEGIN "), "-----")
			if kind != "CERTIFICATE" {
				return nil, tlsErrorf("证书 PEM 只能包含 CERTIFICATE 块（不得包含私钥或公钥块）")
			}
			blockType = kind
			collecting = true
			current = []string{line}
			continue
		}
		if line == "-----END "+blockType+"-----" {
			current = append(current, line)
			blocks = append(blocks, strings.Join(current, "\n")+"\n")
			collecting = false
			continue
		}
		if strings.Contains(line, "-----BEGIN ") || strings.Contains(line, "-----END ") {
			return nil, tlsErrorf("证书 PEM 块格式无效")
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		if _, err := base64.StdEncoding.DecodeString(strings.TrimSpace(line)); err != nil {
			return nil, tlsErrorf("证书 PEM 含无法识别的非证书内容")
		}
		current = append(current, line)
	}
	if collecting {
		return nil, tlsErrorf("证书 PEM 块未正确结束")
	}
	if len(blocks) == 0 {
		return nil, tlsErrorf("证书 PEM 未包含 CERTIFICATE 块")
	}
	return blocks, nil
}

func normalizePEM(blocks []string) string { return strings.Join(blocks, "") }

type caChain struct {
	blocks      []string
	certs       []*x509.Certificate
	fingerprint string
}

func parseCABundle(pemText string) (*caChain, error) {
	blocks, err := parseCertificatePEMBlocks(pemText)
	if err != nil {
		return nil, err
	}
	certs := make([]*x509.Certificate, 0, len(blocks))
	for _, block := range blocks {
		der, err := pemDecodeCertificate(block)
		if err != nil {
			return nil, tlsErrorf("CA 证书无法解析")
		}
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, tlsErrorf("CA 证书无法解析")
		}
		if !cert.IsCA {
			return nil, tlsErrorf("CA 信任链中包含非 CA 证书")
		}
		certs = append(certs, cert)
	}
	return &caChain{blocks: blocks, certs: certs, fingerprint: sha256Hex(certs[0].Raw)}, nil
}

func pemDecodeCertificate(block string) ([]byte, error) {
	decoded, _ := pem.Decode([]byte(block))
	if decoded == nil || decoded.Type != "CERTIFICATE" {
		return nil, errors.New("not a certificate PEM block")
	}
	return decoded.Bytes, nil
}

// parseFirstCertificate returns the first certificate in a PEM text.
func parseFirstCertificate(pemText string) (*x509.Certificate, error) {
	blocks, err := parseCertificatePEMBlocks(pemText)
	if err != nil {
		return nil, err
	}
	der, err := pemDecodeCertificate(blocks[0])
	if err != nil {
		return nil, tlsErrorf("CA 证书无法解析")
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, tlsErrorf("CA 证书无法解析")
	}
	return cert, nil
}

// certificateFingerprint returns the SHA-256 of the first certificate's DER.
func certificateFingerprint(pemText string) (string, error) {
	cert, err := parseFirstCertificate(pemText)
	if err != nil {
		return "", err
	}
	return sha256Hex(cert.Raw), nil
}

// connectorDomainLabel returns the first 8 hex chars of SHA-256(connector_id).
func connectorDomainLabel(connectorID string) string {
	return sha256Hex([]byte(connectorID))[:8]
}

// connectorDomainFor returns the deterministic connector domain.
func connectorDomainFor(connectorID string) string {
	return connectorDomainLabel(connectorID) + "." + ConnectorDomainSuffix
}

// isConnectorDomainCandidate reports whether host has the auto connector domain shape.
func isConnectorDomainCandidate(host string) bool {
	lower := strings.ToLower(host)
	suffix := "." + ConnectorDomainSuffix
	if !strings.HasSuffix(lower, suffix) {
		return false
	}
	label := strings.TrimSuffix(lower, suffix)
	if len(label) != 8 {
		return false
	}
	for i := 0; i < len(label); i++ {
		c := label[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// fetchURLFromOrigin appends the fixed content path to a public fetch origin.
func fetchURLFromOrigin(origin string) string {
	return strings.TrimRight(origin, "/") + FetchContentPath
}

// mcpEndpointURL returns the local MCP endpoint URL for a port.
func mcpEndpointURL(port int) string {
	return fmt.Sprintf("http://%s:%d%s", MCPLoopbackHost, port, MCPEndpointPath)
}

// sanInput holds the inputs required to derive the certificate SAN set.
type sanInput struct {
	publicFetchOrigin string
	connectorDomain   string
	externalIP        string
	listenHost        string
	localAPIURL       string
	extraSANs         []string
}

func addSANEntry(required map[string]config.NormalizedHost, value, field string) error {
	value = strings.TrimSpace(value)
	kind := ""
	hostValue := ""
	switch {
	case strings.HasPrefix(value, "dns:"):
		kind, hostValue = "dns", strings.TrimPrefix(value, "dns:")
	case strings.HasPrefix(value, "ip:"):
		kind, hostValue = "ip", strings.TrimPrefix(value, "ip:")
	default:
		return tlsErrorf("%s 必须使用 dns:<主机名> 或 ip:<IP>", field)
	}
	normalized, ok := config.NormalizeHost(hostValue)
	if !ok || normalized.Kind != kind {
		return tlsErrorf("%s 不是合法的 SAN 项", field)
	}
	required[normalized.SAN] = normalized
	return nil
}

func hostFromURL(value, field string) (config.NormalizedHost, error) {
	parsed, err := url.Parse(value)
	if err != nil {
		return config.NormalizedHost{}, tlsErrorf("%s 不是合法的 https URL", field)
	}
	if parsed.Scheme != "https" {
		return config.NormalizedHost{}, tlsErrorf("%s 必须使用 https://", field)
	}
	if parsed.User != nil {
		return config.NormalizedHost{}, tlsErrorf("%s 不得包含凭据", field)
	}
	hostname := parsed.Hostname()
	if hostname == "" {
		return config.NormalizedHost{}, tlsErrorf("%s 的主机名不是合法 DNS 名称或 IP 地址", field)
	}
	normalized, ok := config.NormalizeHost(hostname)
	if !ok {
		return config.NormalizedHost{}, tlsErrorf("%s 的主机名不是合法 DNS 名称或 IP 地址", field)
	}
	return normalized, nil
}

// deriveSubjectAltNames derives the certificate SAN set. The public fetch origin
// host and local API host must be reachable through the derived identities.
func deriveSubjectAltNames(input sanInput) ([]string, error) {
	publicHost, err := hostFromURL(input.publicFetchOrigin, "public_fetch_origin")
	if err != nil {
		return nil, err
	}
	localAPIHost, err := hostFromURL(input.localAPIURL, "local_api_url")
	if err != nil {
		return nil, err
	}
	connectorHost, ok := config.NormalizeHost(input.connectorDomain)
	if !ok || connectorHost.Kind != "dns" {
		return nil, tlsErrorf("连接器自动域名无效")
	}
	externalHost, ok := config.NormalizeHost(input.externalIP)
	if !ok || externalHost.Kind != "ip" {
		return nil, tlsErrorf("external_ip 必须是 IPv4 或 IPv6 地址")
	}

	required := map[string]config.NormalizedHost{}
	add := func(host config.NormalizedHost) { required[host.SAN] = host }
	add(config.NormalizedHost{Kind: "dns", Value: "localhost", SAN: "dns:localhost"})
	add(config.NormalizedHost{Kind: "ip", Value: "127.0.0.1", SAN: "ip:127.0.0.1"})
	add(connectorHost)
	add(externalHost)
	for i, extra := range input.extraSANs {
		if err := addSANEntry(required, extra, fmt.Sprintf("extra_sans[%d]", i)); err != nil {
			return nil, err
		}
	}

	rawListen := strings.TrimSpace(input.listenHost)
	listenHost := strings.Trim(rawListen, "[]")
	if rawListen != "" && listenHost != "0.0.0.0" && listenHost != "::" {
		normalizedListen, ok := config.NormalizeHost(rawListen)
		if !ok {
			return nil, tlsErrorf("listen_host 不是合法的主机名或 IP 地址")
		}
		add(normalizedListen)
	}

	if _, ok := required[publicHost.SAN]; !ok {
		return nil, tlsErrorf("public_fetch_origin 的主机不在证书 SAN 中：请使用自动连接器域名、external_ip，或将该主机加入 extra_sans")
	}
	if config.IsLoopbackHost(localAPIHost) {
		add(localAPIHost)
	} else if _, ok := required[localAPIHost.SAN]; !ok {
		return nil, tlsErrorf("local_api_url 的主机既不是 loopback，也不在证书 SAN 范围内；请让 local_api_url 使用 127.0.0.1/localhost，或使用已包含的主机")
	}
	if len(required) > maxSANEntries {
		return nil, tlsErrorf("派生的证书 SAN 超过 %d 项，请简化额外 SAN 或 listen_host", maxSANEntries)
	}

	values := make([]config.NormalizedHost, 0, len(required))
	for _, host := range required {
		values = append(values, host)
	}
	loopbackOrder := []string{"dns:localhost", "ip:127.0.0.1"}
	result := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, san := range loopbackOrder {
		if host, ok := required[san]; ok {
			result = append(result, host.SAN)
			seen[host.SAN] = true
		}
	}
	rest := make([]string, 0, len(values))
	for _, host := range values {
		if !seen[host.SAN] {
			rest = append(rest, host.SAN)
		}
	}
	sort.Strings(rest)
	return append(result, rest...), nil
}

type generatedKeyPair struct {
	privateKeyPEM string
	publicKeyPEM  string
}

// generateTLSKeyPair creates a fresh RSA 2048 key pair; only the SPKI public key
// is ever sent to the center.
func generateTLSKeyPair() (*generatedKeyPair, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("generate key pair: %w", err)
	}
	privateDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("marshal private key: %w", err)
	}
	publicDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("marshal public key: %w", err)
	}
	return &generatedKeyPair{
		privateKeyPEM: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER})),
		publicKeyPEM:  string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: publicDER})),
	}, nil
}

func loadPrivateKey(pemText string) (any, error) {
	block, _ := pem.Decode([]byte(strings.TrimSpace(pemText)))
	if block == nil {
		return nil, tlsErrorf("私钥无法解析（需为未加密的 PEM 私钥，不支持的格式或已加密私钥将被拒绝）")
	}
	if block.Type == "ENCRYPTED PRIVATE KEY" {
		return nil, tlsErrorf("私钥无法解析（需为未加密的 PEM 私钥，不支持的格式或已加密私钥将被拒绝）")
	}
	var key any
	var err error
	switch block.Type {
	case "PRIVATE KEY":
		key, err = x509.ParsePKCS8PrivateKey(block.Bytes)
	case "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	case "EC PRIVATE KEY":
		key, err = x509.ParseECPrivateKey(block.Bytes)
	default:
		return nil, tlsErrorf("私钥无法解析（需为未加密的 PEM 私钥，不支持的格式或已加密私钥将被拒绝）")
	}
	if err != nil {
		return nil, tlsErrorf("私钥无法解析（需为未加密的 PEM 私钥，不支持的格式或已加密私钥将被拒绝）")
	}
	switch typed := key.(type) {
	case *rsa.PrivateKey:
		bits := typed.N.BitLen()
		if bits != 2048 && bits != 3072 && bits != 4096 {
			return nil, tlsErrorf("RSA 私钥长度必须为 2048/3072/4096 位")
		}
	case *ecdsa.PrivateKey:
		if typed.Curve != elliptic.P256() && typed.Curve != elliptic.P384() {
			return nil, tlsErrorf("ECDSA 私钥曲线必须为 P-256（prime256v1）或 P-384（secp384r1）")
		}
	default:
		return nil, tlsErrorf("私钥类型不受支持（仅支持 RSA 2048/3072/4096 或 ECDSA P-256/P-384）")
	}
	return key, nil
}

func publicKeySPKI(key any) ([]byte, error) {
	type publicKeyer interface{ Public() any }
	if signer, ok := key.(interface{ Public() any }); ok {
		return x509.MarshalPKIXPublicKey(signer.Public())
	}
	return nil, errors.New("unsupported key")
}

func parseX509SANs(cert *x509.Certificate) (map[string]bool, []string) {
	sans := map[string]bool{}
	var unknown []string
	for _, name := range cert.DNSNames {
		normalized, ok := config.NormalizeHost(name)
		if ok && normalized.Kind == "dns" {
			sans[normalized.SAN] = true
		} else {
			unknown = append(unknown, "DNS")
		}
	}
	for _, ip := range cert.IPAddresses {
		normalized, ok := config.NormalizeHost(ip.String())
		if ok && normalized.Kind == "ip" {
			sans[normalized.SAN] = true
		} else {
			unknown = append(unknown, "IP")
		}
	}
	for range cert.EmailAddresses {
		unknown = append(unknown, "email")
	}
	for range cert.URIs {
		unknown = append(unknown, "URI")
	}
	return sans, unknown
}

func leafValidityError(cert *x509.Certificate, now time.Time, label string) error {
	if !cert.NotAfter.After(now) {
		return tlsErrorf("%s已过期（notAfter %s）", label, cert.NotAfter.UTC().Format(time.RFC3339))
	}
	if cert.NotBefore.After(now.Add(clockSkew)) {
		return tlsErrorf("%s尚未生效（notBefore %s）", label, cert.NotBefore.UTC().Format(time.RFC3339))
	}
	return nil
}

func verifyChainAgainstCA(leaf *x509.Certificate, chain *caChain, now time.Time) error {
	if chain == nil || len(chain.certs) == 0 {
		return tlsErrorf("CA 信任链为空")
	}
	for _, ca := range chain.certs {
		if !ca.NotAfter.After(now) {
			return tlsErrorf("CA 证书已过期")
		}
		if ca.NotBefore.After(now.Add(clockSkew)) {
			return tlsErrorf("CA 证书尚未生效")
		}
	}
	issuer := chain.certs[0]
	if !bytes.Equal(leaf.RawIssuer, issuer.RawSubject) || leaf.CheckSignatureFrom(issuer) != nil {
		return tlsErrorf("证书链校验失败：叶子证书不是由受信任的部署 CA 签发的")
	}
	for i := 0; i < len(chain.certs)-1; i++ {
		child := chain.certs[i]
		parent := chain.certs[i+1]
		if !bytes.Equal(child.RawIssuer, parent.RawSubject) || child.CheckSignatureFrom(parent) != nil {
			return tlsErrorf("CA 证书链不完整或顺序错误（签发 CA 必须在最前，上级 CA 在后）")
		}
	}
	return nil
}

// validatedCertificate is the metadata returned after certificate validation.
type validatedCertificate struct {
	certificatePEM  string
	caPEM           string
	leafFingerprint string
	caFingerprint   string
	notBefore       time.Time
	notAfter        time.Time
	expiresAt       string
	sans            []string
}

type validateIssuedInput struct {
	response      []byte
	trustedCAPEM  string
	expectedSANs  []string
	privateKeyPEM string
	now           time.Time
}

type issuedResponse struct {
	SchemaVersion     string `json:"schema_version"`
	CertificatePEM    string `json:"certificate_pem"`
	CACertificatePEM  string `json:"ca_certificate_pem"`
	FingerprintSHA256 string `json:"fingerprint_sha256"`
	ExpiresAt         string `json:"expires_at"`
}

var issuedResponseKeys = map[string]bool{
	"schema_version": true, "certificate_pem": true, "ca_certificate_pem": true,
	"fingerprint_sha256": true, "expires_at": true,
}

// validateIssuedCertificate validates an auto-issued certificate response end to
// end before anything is written.
func validateIssuedCertificate(input validateIssuedInput) (*validatedCertificate, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(input.response, &raw); err != nil || raw == nil {
		return nil, tlsErrorf("签发响应必须是 JSON 对象")
	}
	for key := range raw {
		if !issuedResponseKeys[key] {
			return nil, tlsErrorf("签发响应包含未知字段")
		}
	}
	for key := range issuedResponseKeys {
		if _, ok := raw[key]; !ok {
			return nil, tlsErrorf("签发响应缺少字段 %s", key)
		}
	}
	var parsed issuedResponse
	if err := json.Unmarshal(input.response, &parsed); err != nil {
		return nil, tlsErrorf("签发响应字段类型无效")
	}
	if parsed.SchemaVersion != "1" {
		return nil, tlsErrorf("签发响应 schema_version 不受支持")
	}
	if parsed.CertificatePEM == "" {
		return nil, tlsErrorf("签发响应 certificate_pem 无效")
	}
	if parsed.CACertificatePEM == "" {
		return nil, tlsErrorf("签发响应 ca_certificate_pem 无效")
	}
	if !isLowerHex64(parsed.FingerprintSHA256) {
		return nil, tlsErrorf("签发响应 fingerprint_sha256 不是 64 位小写十六进制")
	}
	if !strings.HasSuffix(parsed.ExpiresAt, "Z") {
		return nil, tlsErrorf("签发响应 expires_at 不是 RFC 3339 UTC 时间")
	}
	expiresAt, ok := parseRFC3339UTC(parsed.ExpiresAt)
	if !ok {
		return nil, tlsErrorf("签发响应 expires_at 不是 RFC 3339 UTC 时间")
	}

	trustedChain, err := parseCABundle(input.trustedCAPEM)
	if err != nil {
		return nil, tlsErrorf("已信任的部署 CA 无法解析：%s", err.Error())
	}
	responseChain, err := parseCABundle(parsed.CACertificatePEM)
	if err != nil {
		return nil, tlsErrorf("签发响应中的 CA 证书无效：%s", err.Error())
	}
	if responseChain.fingerprint != trustedChain.fingerprint {
		return nil, tlsErrorf("签发响应中的 CA 证书与已信任的部署 CA 指纹不一致")
	}

	leafBlocks, err := parseCertificatePEMBlocks(parsed.CertificatePEM)
	if err != nil {
		return nil, tlsErrorf("签发响应 certificate_pem 无法解析")
	}
	if len(leafBlocks) != 1 {
		return nil, tlsErrorf("签发响应应只包含一张叶子证书")
	}
	der, err := pemDecodeCertificate(leafBlocks[0])
	if err != nil {
		return nil, tlsErrorf("签发响应 certificate_pem 无法解析")
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, tlsErrorf("签发响应 certificate_pem 无法解析")
	}

	if err := verifyChainAgainstCA(leaf, responseChain, input.now); err != nil {
		return nil, err
	}
	if leaf.IsCA {
		return nil, tlsErrorf("签发的叶子证书不得是 CA 证书（basicConstraints CA:TRUE）")
	}
	if !hasServerAuth(leaf, true) {
		return nil, tlsErrorf("签发的叶子证书缺少 serverAuth 扩展密钥用法")
	}
	leafFingerprint := sha256Hex(leaf.Raw)
	if parsed.FingerprintSHA256 != leafFingerprint {
		return nil, tlsErrorf("签发响应的 fingerprint_sha256 与叶子证书独立计算结果不一致")
	}
	if !expiresAt.Equal(leaf.NotAfter.UTC()) {
		return nil, tlsErrorf("签发响应的 expires_at 与叶子证书 notAfter 不一致")
	}

	expected := map[string]bool{}
	for _, san := range input.expectedSANs {
		expected[san] = true
	}
	parsedSANs, unknown := parseX509SANs(leaf)
	var missing, extra []string
	for san := range expected {
		if !parsedSANs[san] {
			missing = append(missing, san)
		}
	}
	for san := range parsedSANs {
		if !expected[san] {
			extra = append(extra, san)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(unknown) > 0 || len(missing) > 0 || len(extra) > 0 {
		var parts []string
		if len(missing) > 0 {
			parts = append(parts, "缺少 "+strings.Join(missing, ", "))
		}
		if len(extra) > 0 {
			parts = append(parts, "多出 "+strings.Join(extra, ", "))
		}
		if len(unknown) > 0 {
			parts = append(parts, "含不支持的 SAN 类型 "+strings.Join(unknown, ", "))
		}
		return nil, tlsErrorf("签发的证书 SAN 与请求不一致（%s）", strings.Join(parts, "；"))
	}

	privateKey, err := loadPrivateKey(input.privateKeyPEM)
	if err != nil {
		return nil, err
	}
	leafSPKI, err := x509.MarshalPKIXPublicKey(leaf.PublicKey)
	if err != nil {
		return nil, tlsErrorf("签发的叶子证书公钥与本机私钥不匹配")
	}
	keySPKI, err := publicKeySPKI(privateKey)
	if err != nil || !bytes.Equal(leafSPKI, keySPKI) {
		return nil, tlsErrorf("签发的叶子证书公钥与本机私钥不匹配")
	}
	if err := leafValidityError(leaf, input.now, "签发的叶子证书"); err != nil {
		return nil, err
	}

	sans := make([]string, 0, len(parsedSANs))
	for san := range parsedSANs {
		sans = append(sans, san)
	}
	sort.Strings(sans)
	return &validatedCertificate{
		certificatePEM:  leafBlocks[0],
		caPEM:           normalizePEM(responseChain.blocks),
		leafFingerprint: leafFingerprint,
		caFingerprint:   responseChain.fingerprint,
		notBefore:       leaf.NotBefore.UTC(),
		notAfter:        leaf.NotAfter.UTC(),
		expiresAt:       parsed.ExpiresAt,
		sans:            sans,
	}, nil
}

func parseRFC3339UTC(value string) (time.Time, bool) {
	// Accept optional fractional seconds, require the Z suffix.
	layout := "2006-01-02T15:04:05Z07:00"
	if idx := strings.IndexByte(value, '.'); idx >= 0 {
		layout = "2006-01-02T15:04:05.999999999Z07:00"
	}
	parsed, err := time.Parse(layout, value)
	if err != nil || !strings.HasSuffix(value, "Z") {
		return time.Time{}, false
	}
	return parsed.UTC(), true
}

func hasServerAuth(cert *x509.Certificate, required bool) bool {
	for _, usage := range cert.ExtKeyUsage {
		if usage == x509.ExtKeyUsageServerAuth {
			return true
		}
	}
	for _, oid := range cert.UnknownExtKeyUsage {
		if oid.String() == serverAuthOID {
			return true
		}
	}
	return !required && len(cert.ExtKeyUsage) == 0 && len(cert.UnknownExtKeyUsage) == 0
}

type validateExistingInput struct {
	certificatePEM string
	privateKeyPEM  string
	caPEM          string
	requiredSANs   []string
	now            time.Time
}

// validateExistingCertificate validates a caller-provided certificate/key pair.
func validateExistingCertificate(input validateExistingInput) (*validatedCertificate, error) {
	caChain, err := parseCABundle(input.caPEM)
	if err != nil {
		return nil, tlsErrorf("CA 证书无效：%s", err.Error())
	}
	blocks, err := parseCertificatePEMBlocks(input.certificatePEM)
	if err != nil {
		return nil, tlsErrorf("TLS 证书无法解析：%s", err.Error())
	}
	if len(blocks) != 1 {
		return nil, tlsErrorf("TLS 证书文件应只包含一张叶子证书")
	}
	der, err := pemDecodeCertificate(blocks[0])
	if err != nil {
		return nil, tlsErrorf("TLS 证书无法解析")
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, tlsErrorf("TLS 证书无法解析")
	}
	if err := verifyChainAgainstCA(leaf, caChain, input.now); err != nil {
		return nil, err
	}
	if leaf.IsCA {
		return nil, tlsErrorf("TLS 叶子证书不得是 CA 证书（basicConstraints CA:TRUE）")
	}
	if !hasServerAuth(leaf, false) {
		return nil, tlsErrorf("TLS 叶子证书缺少 serverAuth 扩展密钥用法")
	}
	parsedSANs, _ := parseX509SANs(leaf)
	var missing []string
	for _, san := range input.requiredSANs {
		if !parsedSANs[san] {
			missing = append(missing, san)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, tlsErrorf("TLS 证书 SAN 未覆盖实际访问地址（缺少 %s）", strings.Join(missing, ", "))
	}

	privateKey, err := loadPrivateKey(input.privateKeyPEM)
	if err != nil {
		return nil, err
	}
	leafSPKI, err := x509.MarshalPKIXPublicKey(leaf.PublicKey)
	if err != nil {
		return nil, tlsErrorf("TLS 证书公钥与私钥不匹配")
	}
	keySPKI, err := publicKeySPKI(privateKey)
	if err != nil || !bytes.Equal(leafSPKI, keySPKI) {
		return nil, tlsErrorf("TLS 证书公钥与私钥不匹配")
	}
	if err := leafValidityError(leaf, input.now, "TLS 证书"); err != nil {
		return nil, err
	}

	sans := make([]string, 0, len(parsedSANs))
	for san := range parsedSANs {
		sans = append(sans, san)
	}
	sort.Strings(sans)
	return &validatedCertificate{
		certificatePEM:  blocks[0],
		caPEM:           normalizePEM(caChain.blocks),
		leafFingerprint: sha256Hex(leaf.Raw),
		caFingerprint:   caChain.fingerprint,
		notBefore:       leaf.NotBefore.UTC(),
		notAfter:        leaf.NotAfter.UTC(),
		sans:            sans,
	}, nil
}

// centerOriginsFromCert derives the browser origins of the center from the
// certificate SANs presented on the verified TLS connection.
func centerOriginsFromCert(centerURL string, cert *x509.Certificate) []string {
	parsed, err := url.Parse(centerURL)
	if err != nil {
		return nil
	}
	baseOrigin := parsed.Scheme + "://" + parsed.Host
	origins := []string{baseOrigin}
	seen := map[string]bool{baseOrigin: true}
	if cert == nil {
		return origins
	}
	addHost := func(host string) {
		normalized, ok := config.NormalizeHost(host)
		if !ok {
			return
		}
		hostPart := normalized.Value
		if normalized.Kind == "ip" && strings.Contains(hostPart, ":") {
			hostPart = "[" + hostPart + "]"
		}
		origin := parsed.Scheme + "://" + hostPart
		if port := parsed.Port(); port != "" {
			origin += ":" + port
		}
		if !seen[origin] {
			seen[origin] = true
			origins = append(origins, origin)
		}
	}
	for _, name := range cert.DNSNames {
		addHost(name)
	}
	for _, ip := range cert.IPAddresses {
		addHost(ip.String())
	}
	return origins
}
