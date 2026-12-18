// Package cert 实现部署 CA 连接器证书签发所需的配置校验、SAN 范围策略与 X.509 签发。
//
// 规则来源：docs/adr/0011-deployment-ca-and-connector-enrollment.md 与
// spec/schemas/connector-certificate-{request,response}.json。本包不访问数据库、
// 不写日志、不持久化证书或私钥。
package cert

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/original-coding/feedstock/src/core/apperr"
)

// 配置边界（ADR 0011 第 6 节）。
const (
	MinTTL = time.Hour
	MaxTTL = 8760 * time.Hour

	MinMaxSANs = 1
	MaxMaxSANs = 8
)

// Settings 是连接器证书签发相关的部署配置（来自 CONNECTOR_CERT_* 等环境变量）。
type Settings struct {
	TTL            time.Duration
	AllowedDomains []string
	AllowedCIDRs   []string
	MaxSANs        int
}

// Policy 是校验并编译后的签发策略（有效期上限、允许域名后缀、允许 CIDR、SAN 数量上限）。
type Policy struct {
	TTL            time.Duration
	MaxSANs        int
	allowedDomains []string
	allowedCIDRs   []*net.IPNet
}

// NewPolicy 校验并编译签发策略。错误信息只包含配置项名称与通用原因，不含秘密值。
func NewPolicy(s Settings) (*Policy, error) {
	if s.TTL < MinTTL || s.TTL > MaxTTL {
		return nil, errors.New("CONNECTOR_CERT_TTL must be between 1h and 8760h")
	}
	if s.MaxSANs < MinMaxSANs || s.MaxSANs > MaxMaxSANs {
		return nil, errors.New("CONNECTOR_CERT_MAX_SANS must be between 1 and 8")
	}
	p := &Policy{TTL: s.TTL, MaxSANs: s.MaxSANs}
	for i, raw := range s.AllowedDomains {
		if raw == "" {
			return nil, errors.New("CONNECTOR_CERT_ALLOWED_DOMAINS must not contain empty items")
		}
		if !isValidDNSName(raw) {
			return nil, fmt.Errorf("CONNECTOR_CERT_ALLOWED_DOMAINS item %d must be a lowercase LDH DNS suffix without wildcard, dot, port or underscore", i)
		}
		p.allowedDomains = append(p.allowedDomains, raw)
	}
	for i, raw := range s.AllowedCIDRs {
		if raw == "" {
			return nil, errors.New("CONNECTOR_CERT_ALLOWED_CIDRS must not contain empty items")
		}
		_, ipnet, err := net.ParseCIDR(raw)
		if err != nil {
			return nil, fmt.Errorf("CONNECTOR_CERT_ALLOWED_CIDRS item %d is not a valid IPv4/IPv6 CIDR", i)
		}
		ones, _ := ipnet.Mask.Size()
		if ones == 0 {
			return nil, fmt.Errorf("CONNECTOR_CERT_ALLOWED_CIDRS item %d must not be a prefix length 0 range (0.0.0.0/0 or ::/0)", i)
		}
		p.allowedCIDRs = append(p.allowedCIDRs, ipnet)
	}
	return p, nil
}

// SAN 是规范化后的一个 subject alternative name。
type SAN struct {
	Kind      string // "dns" 或 "ip"
	DNS       string // Kind=dns 时为规范化（小写）LDH 主机名
	IP        net.IP // Kind=ip 时为规范化 IP（IPv4 4 字节；IPv6 16 字节）
	Canonical string // "dns:<name>" 或 "ip:<canonical IP>"
}

var (
	dnsNameRe = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$`)
	ipv4Re    = regexp.MustCompile(`^(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])){3}$`)
)

// isValidDNSName 校验小写 LDH 主机名（总长 1..253，每个 label 1..63，不含通配符/尾点/端口/下划线）。
func isValidDNSName(name string) bool {
	if len(name) < 1 || len(name) > 253 {
		return false
	}
	if strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") {
		return false
	}
	return dnsNameRe.MatchString(name)
}

// parseSANItem 解析单条 SAN（dns:<name> 或 ip:<literal>），拒绝不支持的格式。
func parseSANItem(item string) (SAN, bool) {
	switch {
	case strings.HasPrefix(item, "dns:"):
		name := strings.TrimPrefix(item, "dns:")
		if !isValidDNSName(name) {
			return SAN{}, false
		}
		return SAN{Kind: "dns", DNS: name, Canonical: "dns:" + name}, true
	case strings.HasPrefix(item, "ip:"):
		raw := strings.TrimPrefix(item, "ip:")
		if raw == "" || len(raw) > 45 {
			return SAN{}, false
		}
		if strings.ContainsAny(raw, " \t\r\n%") {
			return SAN{}, false
		}
		if strings.Contains(raw, ":") {
			// 仅接受纯 IPv6 字面量；含点号的是 IPv4-mapped/内嵌 IPv4 形式，契约不接受。
			if strings.Contains(raw, ".") {
				return SAN{}, false
			}
			for i := 0; i < len(raw); i++ {
				c := raw[i]
				if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' || c == ':') {
					return SAN{}, false
				}
			}
			ip := net.ParseIP(raw)
			if ip == nil || ip.To4() != nil {
				return SAN{}, false
			}
			return SAN{Kind: "ip", IP: ip, Canonical: "ip:" + ip.String()}, true
		}
		if !ipv4Re.MatchString(raw) {
			return SAN{}, false
		}
		ip := net.ParseIP(raw)
		if ip == nil {
			return SAN{}, false
		}
		v4 := ip.To4()
		if v4 == nil {
			return SAN{}, false
		}
		return SAN{Kind: "ip", IP: v4, Canonical: "ip:" + v4.String()}, true
	default:
		return SAN{}, false
	}
}

// ParseSANs 先做语法、数量与规范化去重校验（失败 → 422 validation.failed），
// 返回规范化后的 SAN 列表（顺序与请求一致）。
func ParseSANs(items []string, max int) ([]SAN, []apperr.FieldError) {
	if max < MinMaxSANs || max > MaxMaxSANs {
		max = MaxMaxSANs
	}
	if len(items) == 0 {
		return nil, []apperr.FieldError{{
			Field:   "subject_alt_names",
			Message: "must contain at least 1 item",
		}}
	}
	if len(items) > max {
		return nil, []apperr.FieldError{{
			Field:   "subject_alt_names",
			Message: fmt.Sprintf("must contain at most %d items", max),
			Code:    "too_many",
		}}
	}
	sans := make([]SAN, 0, len(items))
	seen := make(map[string]int, len(items))
	var fields []apperr.FieldError
	for i, item := range items {
		san, ok := parseSANItem(item)
		if !ok {
			fields = append(fields, apperr.FieldError{
				Field:   fmt.Sprintf("subject_alt_names[%d]", i),
				Message: "must be dns:<lowercase LDH hostname> or ip:<IPv4/IPv6 literal>",
				Code:    "invalid_format",
			})
			continue
		}
		if prev, dup := seen[san.Canonical]; dup {
			fields = append(fields, apperr.FieldError{
				Field:   fmt.Sprintf("subject_alt_names[%d]", i),
				Message: fmt.Sprintf("duplicates subject_alt_names[%d]", prev),
				Code:    "duplicate",
			})
			continue
		}
		seen[san.Canonical] = i
		sans = append(sans, san)
	}
	if len(fields) > 0 {
		return nil, fields
	}
	return sans, nil
}

// 保留名/保留 IP（ADR 0011 第 4.1 节）。
var reservedDNS = map[string]struct{}{
	"center":                   {},
	"feedstock-center":         {},
	"feedstock":                {},
	"db":                       {},
	"embedding":                {},
	"postgres":                 {},
	"host.docker.internal":     {},
	"gateway.docker.internal":  {},
	"metadata":                 {},
	"metadata.google.internal": {},
}

var (
	reservedIPv4Nets = mustCIDRs("0.0.0.0/8", "169.254.0.0/16", "224.0.0.0/4", "240.0.0.0/4")
	reservedIPv6Nets = mustCIDRs("fe80::/10", "ff00::/8")
)

func mustCIDRs(values ...string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(values))
	for _, v := range values {
		_, n, err := net.ParseCIDR(v)
		if err != nil {
			panic("cert: invalid built-in CIDR: " + v)
		}
		out = append(out, n)
	}
	return out
}

// canonicalIP 把 IPv4-mapped IPv6 归一为 IPv4；其他地址保持原样。
func canonicalIP(ip net.IP) net.IP {
	if ip == nil {
		return nil
	}
	if v4 := ip.To4(); v4 != nil {
		return v4
	}
	return ip
}

func isLoopbackDNS(name string) bool {
	return name == "localhost" || strings.HasSuffix(name, ".localhost")
}

func isLoopbackIP(ip net.IP) bool {
	ip = canonicalIP(ip)
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		return v4[0] == 127
	}
	return ip.Equal(net.IPv6loopback)
}

func isReservedIP(ip net.IP) bool {
	ip = canonicalIP(ip)
	if ip == nil {
		return false
	}
	if ip.Equal(net.IPv6unspecified) {
		return true
	}
	for _, n := range reservedIPv4Nets {
		if n.Contains(ip) {
			return true
		}
	}
	for _, n := range reservedIPv6Nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// Identity 是中心自身访问身份集合（WEB_ORIGIN 主机 + 中心 TLS 证书的非 loopback SAN）。
type Identity struct {
	dns map[string]struct{}
	ips map[string]struct{}
}

func (id *Identity) hasDNS(name string) bool {
	if id == nil {
		return false
	}
	_, ok := id.dns[name]
	return ok
}

func (id *Identity) hasIP(ip net.IP) bool {
	if id == nil {
		return false
	}
	ip = canonicalIP(ip)
	if ip == nil {
		return false
	}
	_, ok := id.ips[ip.String()]
	return ok
}

// BuildCenterIdentity 根据 WEB_ORIGIN 与已配置的 TLS_CERT_FILE（可选）推导中心自身访问身份。
// TLS_CERT_FILE 不可读或无法解析时返回错误，调用方应失败关闭（不能跳过中心身份排除）。
func BuildCenterIdentity(webOrigin, tlsCertFile string) (*Identity, error) {
	u, err := url.Parse(webOrigin)
	if err != nil || u.Host == "" {
		return nil, errors.New("invalid WEB_ORIGIN")
	}
	host := u.Hostname()
	if host == "" {
		return nil, errors.New("invalid WEB_ORIGIN")
	}
	id := &Identity{dns: make(map[string]struct{}), ips: make(map[string]struct{})}
	if ip := net.ParseIP(host); ip != nil {
		id.ips[canonicalIP(ip).String()] = struct{}{}
	} else {
		d := strings.ToLower(strings.TrimSuffix(host, "."))
		if d != "" {
			id.dns[d] = struct{}{}
		}
	}
	if tlsCertFile == "" {
		return id, nil
	}
	data, err := os.ReadFile(tlsCertFile)
	if err != nil {
		return nil, errors.New("TLS_CERT_FILE is not readable")
	}
	cert, err := parseFirstCertificate(data)
	if err != nil {
		return nil, errors.New("TLS_CERT_FILE does not contain a valid PEM certificate")
	}
	for _, d := range cert.DNSNames {
		d = strings.ToLower(strings.TrimSuffix(d, "."))
		if d == "" || isLoopbackDNS(d) {
			continue
		}
		id.dns[d] = struct{}{}
	}
	for _, ip := range cert.IPAddresses {
		c := canonicalIP(ip)
		if c == nil || isLoopbackIP(c) {
			continue
		}
		id.ips[c.String()] = struct{}{}
	}
	return id, nil
}

// SANDecision 是单条 SAN 的裁决结果。
type SANDecision struct {
	Allowed bool
	Code    string // reserved_name / center_identity / not_allowed
	Message string
}

const (
	msgReserved         = "is a reserved name or IP address and cannot be issued to a connector"
	msgCenterIdentity   = "is the center access hostname and cannot be issued to a connector"
	msgCenterIdentityIP = "is the center access IP address and cannot be issued to a connector"
	msgNotAllowed       = "is not in an allowed deployment domain, CIDR, source IP or loopback"
)

// Decide 按 ADR 0011 第 4.1 节顺序裁决一条规范化 SAN：
// 保留名/IP → loopback → 中心身份 → 请求来源 IP → 允许域名后缀 → 允许 CIDR → 拒绝。
func (p *Policy) Decide(san SAN, sourceIP net.IP, identity *Identity) SANDecision {
	if san.Kind == "dns" {
		if _, reserved := reservedDNS[san.DNS]; reserved {
			return SANDecision{Code: "reserved_name", Message: msgReserved}
		}
		if isLoopbackDNS(san.DNS) {
			return SANDecision{Allowed: true}
		}
		if identity.hasDNS(san.DNS) {
			return SANDecision{Code: "center_identity", Message: msgCenterIdentity}
		}
		if p != nil {
			for _, d := range p.allowedDomains {
				if san.DNS == d || strings.HasSuffix(san.DNS, "."+d) {
					return SANDecision{Allowed: true}
				}
			}
		}
		return SANDecision{Code: "not_allowed", Message: msgNotAllowed}
	}

	ip := canonicalIP(san.IP)
	if isReservedIP(ip) {
		return SANDecision{Code: "reserved_name", Message: msgReserved}
	}
	if isLoopbackIP(ip) {
		return SANDecision{Allowed: true}
	}
	if identity.hasIP(ip) {
		return SANDecision{Code: "center_identity", Message: msgCenterIdentityIP}
	}
	if source := canonicalIP(sourceIP); source != nil && ip.Equal(source) {
		return SANDecision{Allowed: true}
	}
	if p != nil {
		for _, n := range p.allowedCIDRs {
			if n.Contains(ip) {
				return SANDecision{Allowed: true}
			}
		}
	}
	return SANDecision{Code: "not_allowed", Message: msgNotAllowed}
}
