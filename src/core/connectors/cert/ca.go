package cert

import (
	"bytes"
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
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"regexp"
	"time"

	"github.com/original-coding/feedstock/src/core/apperr"
)

// LeafCommonName 是连接器叶子证书的 Subject CN（ADR 0011 第 3 节）。
const LeafCommonName = "feedstock-connector"

// DeploymentCA 是加载到内存中的部署 CA 材料。
//
// Enabled 仅当 CA 证书与匹配私钥同时配置且有效时为 true；仅配置证书时 PEM/Fingerprint
// 可用（供 GET /api/v1/ca），但不能签发。私钥只保留在内存，不写入、不打印。
type DeploymentCA struct {
	Certs       []*x509.Certificate
	PEM         []byte
	Fingerprint string
	Signer      crypto.Signer
	Enabled     bool
}

// LoadCA 读取并校验部署 CA 证书/信任链与可选私钥。
//
// 当 certFile 为空但 keyFile 非空时只校验私钥可解析（不启用签发，返回空 CA）。
// 当证书有效但私钥不可读/无效/不匹配时，返回值仍包含证书 PEM（供 /ca 独立工作），
// 同时返回非 nil error。所有错误只包含环境变量名与通用原因，不回显文件内容或私钥。
func LoadCA(certFile, keyFile string) (*DeploymentCA, error) {
	ca := &DeploymentCA{}
	if certFile != "" {
		data, err := os.ReadFile(certFile)
		if err != nil {
			return nil, errors.New("CONNECTOR_CA_CERT_FILE is not readable")
		}
		certs, err := parseCertChainStrict(data)
		if err != nil {
			return nil, fmt.Errorf("CONNECTOR_CA_CERT_FILE: %w", err)
		}
		if !certs[0].IsCA || (certs[0].KeyUsage != 0 && certs[0].KeyUsage&x509.KeyUsageCertSign == 0) {
			return nil, errors.New("CONNECTOR_CA_CERT_FILE: first certificate is not a CA certificate")
		}
		ca.Certs = certs
		ca.PEM = encodeCertChain(certs)
		ca.Fingerprint = FingerprintDER(certs[0].Raw)
	}
	if keyFile == "" {
		return ca, nil
	}
	signer, err := loadPrivateKeyFile(keyFile)
	if err != nil {
		return ca, err
	}
	if len(ca.Certs) == 0 {
		// 仅配置私钥：视为签发功能关闭；不保留私钥。
		return ca, nil
	}
	if !publicKeysEqual(signer.Public(), ca.Certs[0].PublicKey) {
		return ca, errors.New("CONNECTOR_CA_KEY_FILE does not match the first certificate in CONNECTOR_CA_CERT_FILE")
	}
	ca.Signer = signer
	ca.Enabled = true
	return ca, nil
}

// parseCertChainStrict 只接受一个或多个 PEM CERTIFICATE 块；不允许其他块或非空白杂质。
func parseCertChainStrict(data []byte) ([]*x509.Certificate, error) {
	rest := bytes.TrimSpace(data)
	if len(rest) == 0 {
		return nil, errors.New("must contain at least one PEM CERTIFICATE block")
	}
	var certs []*x509.Certificate
	for len(rest) > 0 {
		if !bytes.HasPrefix(rest, []byte("-----BEGIN CERTIFICATE-----")) {
			return nil, errors.New("must contain only PEM CERTIFICATE blocks")
		}
		block, r := pem.Decode(rest)
		if block == nil || block.Type != "CERTIFICATE" {
			return nil, errors.New("must contain only valid PEM CERTIFICATE blocks")
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, errors.New("contains an invalid X.509 certificate")
		}
		certs = append(certs, cert)
		rest = bytes.TrimSpace(r)
	}
	return certs, nil
}

// parseFirstCertificate 读取 PEM 中的首张证书（用于 TLS_CERT_FILE 推导中心身份）。
func parseFirstCertificate(data []byte) (*x509.Certificate, error) {
	rest := data
	for {
		block, r := pem.Decode(rest)
		if block == nil {
			return nil, errors.New("no certificate block found")
		}
		if block.Type == "CERTIFICATE" {
			return x509.ParseCertificate(block.Bytes)
		}
		rest = r
	}
}

// loadPrivateKeyFile 读取并解析未加密的 PEM 私钥（PKCS#1 RSA、SEC1 EC 或 PKCS#8；
// 支持 RSA、ECDSA 与 Ed25519）。错误信息不包含文件内容或私钥。
func loadPrivateKeyFile(path string) (crypto.Signer, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("CONNECTOR_CA_KEY_FILE is not readable")
	}
	trimmed := bytes.TrimSpace(data)
	if !bytes.HasPrefix(trimmed, []byte("-----BEGIN ")) {
		return nil, errors.New("CONNECTOR_CA_KEY_FILE does not contain a PEM private key")
	}
	block, rest := pem.Decode(trimmed)
	if block == nil {
		return nil, errors.New("CONNECTOR_CA_KEY_FILE does not contain a PEM private key")
	}
	if len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("CONNECTOR_CA_KEY_FILE must contain exactly one private key")
	}
	var key any
	switch block.Type {
	case "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	case "EC PRIVATE KEY":
		key, err = x509.ParseECPrivateKey(block.Bytes)
	case "PRIVATE KEY":
		key, err = x509.ParsePKCS8PrivateKey(block.Bytes)
	default:
		return nil, errors.New("CONNECTOR_CA_KEY_FILE must contain an unencrypted RSA, ECDSA or Ed25519 private key")
	}
	if err != nil {
		return nil, errors.New("CONNECTOR_CA_KEY_FILE is not a valid private key")
	}
	signer, ok := key.(crypto.Signer)
	if !ok {
		return nil, errors.New("CONNECTOR_CA_KEY_FILE has an unsupported private key type")
	}
	switch signer.(type) {
	case *rsa.PrivateKey, *ecdsa.PrivateKey, ed25519.PrivateKey:
		return signer, nil
	default:
		return nil, errors.New("CONNECTOR_CA_KEY_FILE has an unsupported private key type")
	}
}

func publicKeysEqual(a, b any) bool {
	ab, err1 := x509.MarshalPKIXPublicKey(a)
	bb, err2 := x509.MarshalPKIXPublicKey(b)
	return err1 == nil && err2 == nil && bytes.Equal(ab, bb)
}

func encodeCertChain(certs []*x509.Certificate) []byte {
	var buf bytes.Buffer
	for _, c := range certs {
		_ = pem.Encode(&buf, &pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
	}
	return buf.Bytes()
}

// FingerprintDER 返回 DER 编码证书的 SHA-256 小写十六进制指纹（64 字符）。
func FingerprintDER(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

var publicKeyPEMRe = regexp.MustCompile(`^-----BEGIN PUBLIC KEY-----\n[A-Za-z0-9+/=\n]+-----END PUBLIC KEY-----\n?$`)

// ParsePublicKeyPEM 校验并解析 SPKI 公钥 PEM（仅 BEGIN PUBLIC KEY；RSA 2048/3072/4096 或
// ECDSA P-256/P-384）。失败返回 field=public_key_pem、code=invalid_public_key 的字段错误。
func ParsePublicKeyPEM(text string) (crypto.PublicKey, *apperr.FieldError) {
	invalid := func(msg string) *apperr.FieldError {
		return &apperr.FieldError{Field: "public_key_pem", Message: msg, Code: "invalid_public_key"}
	}
	const badKeyMsg = "must be an RSA 2048/3072/4096 or ECDSA P-256/P-384 SubjectPublicKeyInfo public key PEM (BEGIN PUBLIC KEY)"
	if len(text) < 100 || len(text) > 8192 {
		return nil, invalid(badKeyMsg)
	}
	if !publicKeyPEMRe.MatchString(text) {
		return nil, invalid(badKeyMsg)
	}
	block, rest := pem.Decode([]byte(text))
	if block == nil || block.Type != "PUBLIC KEY" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, invalid(badKeyMsg)
	}
	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, invalid(badKeyMsg)
	}
	switch k := pub.(type) {
	case *rsa.PublicKey:
		bits := k.N.BitLen()
		if bits != 2048 && bits != 3072 && bits != 4096 {
			return nil, invalid(badKeyMsg)
		}
	case *ecdsa.PublicKey:
		if k.Curve != elliptic.P256() && k.Curve != elliptic.P384() {
			return nil, invalid(badKeyMsg)
		}
	default:
		return nil, invalid(badKeyMsg)
	}
	return pub, nil
}

// IssuedCertificate 是一次签发的叶子证书结果（不持久化）。
type IssuedCertificate struct {
	CertificateDER []byte
	CertificatePEM []byte
	Fingerprint    string
	NotBefore      time.Time
	NotAfter       time.Time
}

// IssueLeaf 使用部署 CA 在内存中签发连接器 TLS 服务器证书。
// notBefore = now - 5m，notAfter = now + ttl；SAN 与传入的规范化 SAN 一致，不追加其他名字。
func (ca *DeploymentCA) IssueLeaf(pub crypto.PublicKey, sans []SAN, now time.Time, ttl time.Duration) (*IssuedCertificate, error) {
	if ca == nil || !ca.Enabled || ca.Signer == nil || len(ca.Certs) == 0 {
		return nil, errors.New("deployment CA signing is not enabled")
	}
	if pub == nil {
		return nil, errors.New("public key is required")
	}
	if ttl < MinTTL || ttl > MaxTTL {
		return nil, errors.New("invalid certificate TTL")
	}
	serial, err := randomSerialNumber()
	if err != nil {
		return nil, err
	}
	base := now.UTC().Truncate(time.Second)
	notBefore := base.Add(-5 * time.Minute)
	notAfter := base.Add(ttl)

	tpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: LeafCommonName},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  false,
		SignatureAlgorithm:    signatureAlgorithmFor(ca.Signer),
	}
	for _, san := range sans {
		switch san.Kind {
		case "dns":
			tpl.DNSNames = append(tpl.DNSNames, san.DNS)
		case "ip":
			tpl.IPAddresses = append(tpl.IPAddresses, san.IP)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca.Certs[0], pub, ca.Signer)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &IssuedCertificate{
		CertificateDER: der,
		CertificatePEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		Fingerprint:    FingerprintDER(der),
		NotBefore:      cert.NotBefore.UTC(),
		NotAfter:       cert.NotAfter.UTC(),
	}, nil
}

func signatureAlgorithmFor(signer crypto.Signer) x509.SignatureAlgorithm {
	switch signer.(type) {
	case *rsa.PrivateKey:
		return x509.SHA256WithRSA
	case *ecdsa.PrivateKey:
		return x509.ECDSAWithSHA256
	case ed25519.PrivateKey:
		return x509.PureEd25519
	default:
		return x509.UnknownSignatureAlgorithm
	}
}

func randomSerialNumber() (*big.Int, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	// 保留最高位为 0 以确保正整数，并避免全零序列号。
	buf[0] &= 0x7f
	n := new(big.Int).SetBytes(buf)
	if n.Sign() == 0 {
		n.SetInt64(1)
	}
	return n, nil
}
