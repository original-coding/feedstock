package config

import (
	"net/netip"
	"strings"
)

// NormalizedHost is a DNS name or IP literal with its canonical SAN representation.
type NormalizedHost struct {
	Kind  string // "dns" or "ip"
	Value string
	SAN   string
}

// NormalizeHost validates a DNS name or IP literal and returns a canonical form.
// It intentionally rejects wildcards, trailing dots, ports, underscores and non-ASCII names.
func NormalizeHost(raw string) (NormalizedHost, bool) {
	host := strings.TrimSpace(raw)
	if host == "" || len(host) > 512 {
		return NormalizedHost{}, false
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		value := addr.String()
		return NormalizedHost{Kind: "ip", Value: value, SAN: "ip:" + value}, true
	}
	dns := strings.ToLower(host)
	if dns == "" || len(dns) > 253 || strings.HasSuffix(dns, ".") {
		return NormalizedHost{}, false
	}
	for _, label := range strings.Split(dns, ".") {
		if label == "" || len(label) > 63 {
			return NormalizedHost{}, false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return NormalizedHost{}, false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' {
				continue
			}
			return NormalizedHost{}, false
		}
	}
	return NormalizedHost{Kind: "dns", Value: dns, SAN: "dns:" + dns}, true
}

// IsLoopbackHost reports whether a normalized host always resolves to the local host.
func IsLoopbackHost(host NormalizedHost) bool {
	if host.Kind == "dns" {
		return host.Value == "localhost" || strings.HasSuffix(host.Value, ".localhost")
	}
	addr, err := netip.ParseAddr(host.Value)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	return addr.IsLoopback()
}
