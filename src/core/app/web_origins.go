package app

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
)

// AllowedWebOrigins returns the browser origins accepted by the center. The primary WEB_ORIGIN
// is always included; when a TLS certificate is configured, all DNS/IP SANs in its leaf are
// additional accepted origins (the local deployment CA / installer keeps them in sync).
func (c *Config) AllowedWebOrigins() []string {
	if len(c.WebOrigins) > 0 {
		return c.WebOrigins
	}
	if c.WebOrigin == "" {
		return nil
	}
	return []string{c.WebOrigin}
}

// IsAllowedWebOrigin reports whether origin is one of the accepted browser origins.
func (c *Config) IsAllowedWebOrigin(origin string) bool {
	for _, allowed := range c.AllowedWebOrigins() {
		if origin == allowed {
			return true
		}
	}
	return false
}

// DeriveWebOriginsFromCertificate appends browser origins for every SAN in TLS_CERT_FILE to the
// primary WEB_ORIGIN. It is called once before the center starts serving so browser access via
// IP or an extra DNS name uses the same set as the center certificate.
func (c *Config) DeriveWebOriginsFromCertificate() error {
	base, err := url.Parse(c.WebOrigin)
	if err != nil || base.Scheme == "" || base.Host == "" {
		return fmt.Errorf("WEB_ORIGIN must be an absolute URL")
	}
	origins := []string{c.WebOrigin}
	if strings.TrimSpace(c.TLSCertFile) != "" {
		data, err := os.ReadFile(c.TLSCertFile)
		if err != nil {
			return fmt.Errorf("TLS_CERT_FILE is not readable: %w", err)
		}
		block, _ := pem.Decode(data)
		if block == nil || block.Type != "CERTIFICATE" {
			return fmt.Errorf("TLS_CERT_FILE does not contain a PEM certificate")
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return fmt.Errorf("TLS_CERT_FILE certificate cannot be parsed: %w", err)
		}
		port := base.Port()
		for _, name := range cert.DNSNames {
			name = strings.ToLower(strings.TrimSuffix(name, "."))
			if name != "" && !strings.Contains(name, "*") {
				origins = append(origins, originWithHost(base.Scheme, name, port))
			}
		}
		for _, ip := range cert.IPAddresses {
			canonical := ip.String()
			if canonical != "" {
				origins = append(origins, originWithHost(base.Scheme, canonical, port))
			}
		}
	}
	c.WebOrigins = uniqueStrings(origins)
	return nil
}

func originWithHost(scheme, host, port string) string {
	canonical := host
	if ip := net.ParseIP(host); ip != nil {
		canonical = ip.String()
	}
	if strings.Contains(canonical, ":") && !strings.HasPrefix(canonical, "[") {
		canonical = "[" + canonical + "]"
	}
	if port == "" {
		return scheme + "://" + canonical
	}
	return scheme + "://" + canonical + ":" + port
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}
