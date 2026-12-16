package ratelimit

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	"explorer/pkg/log"
)

// KeyConfig is how a Limiter tells clients apart. It comes from the
// RATE_LIMIT_TRUSTED_PROXIES and RATE_LIMIT_TRUSTED_HOPS settings (see
// ParseKeyConfig). The zero value is the default: one proxy hop, trusted only
// from loopback, private and shared-address peers.
type KeyConfig struct {
	// TrustedProxies, when non-empty, are the proxies whose X-Forwarded-For
	// entries are read. It takes precedence over TrustedHops.
	TrustedProxies []netip.Prefix
	// TrustedHops is the number of proxies that append to X-Forwarded-For,
	// trusted from any peer (0 = the TCP peer). Used only when HopsSet.
	TrustedHops int
	HopsSet     bool
}

// ParseKeyConfig parses the RATE_LIMIT_TRUSTED_PROXIES (comma-separated CIDRs
// or IPs) and RATE_LIMIT_TRUSTED_HOPS (a whole number >= 0) values. An empty
// value is unset. An invalid value is an error, so the service refuses to
// start rather than fall back to a key the operator did not choose.
func ParseKeyConfig(trustedProxies, trustedHops string) (KeyConfig, error) {
	var k KeyConfig
	p, err := ParseTrustedProxies(trustedProxies)
	if err != nil {
		return KeyConfig{}, fmt.Errorf("RATE_LIMIT_TRUSTED_PROXIES is not valid: %w", err)
	}
	k.TrustedProxies = p
	if trustedHops != "" {
		n, err := strconv.Atoi(trustedHops)
		if err != nil || n < 0 {
			return KeyConfig{}, fmt.Errorf("RATE_LIMIT_TRUSTED_HOPS must be a whole number >= 0, got %q", trustedHops)
		}
		k.TrustedHops, k.HopsSet = n, true
	}
	return k, nil
}

// HopsIgnored reports whether a hop count was set beside a proxy list, which
// takes precedence over it.
func (k KeyConfig) HopsIgnored() bool {
	return k.HopsSet && len(k.TrustedProxies) > 0
}

// Apply sets how l keys requests. Call before serving.
func (k KeyConfig) Apply(l *Limiter) {
	switch {
	case len(k.TrustedProxies) > 0:
		l.SetTrustedProxies(k.TrustedProxies)
	case k.HopsSet:
		l.SetTrustedHops(k.TrustedHops)
	}
}

// String describes the key for the startup log.
func (k KeyConfig) String() string {
	switch {
	case len(k.TrustedProxies) > 0:
		return "X-Forwarded-For from RATE_LIMIT_TRUSTED_PROXIES"
	case k.HopsSet && k.TrustedHops == 0:
		return "TCP peer"
	case k.HopsSet:
		return "X-Forwarded-For, RATE_LIMIT_TRUSTED_HOPS from the right"
	default:
		return "X-Forwarded-For, one hop, from loopback/private/shared-address peers"
	}
}

// StartupNote is the startup log line that says which key rule is in effect:
// the default one-hop rule, the configured proxy list, or a hop count. The
// default rule trusts the rightmost X-Forwarded-For entry from a private
// peer, so behind a CDN, a cloud load balancer or a TLS proxy that appends to
// X-Forwarded-For before the proxy this service sees, that entry is the edge's
// address and every visitor behind one edge shares a bucket. The line says so,
// since nothing else would show it. warn is true for that default.
func (k KeyConfig) StartupNote(service string) (msg string, warn bool, attrs []any) {
	attrs = []any{"service", service, "key", k.String()}
	switch {
	case len(k.TrustedProxies) > 0:
		ps := make([]string, len(k.TrustedProxies))
		for i, p := range k.TrustedProxies {
			ps[i] = p.String()
		}
		return "rate-limit key: configured RATE_LIMIT_TRUSTED_PROXIES list in effect", false,
			append(attrs, "trustedProxies", strings.Join(ps, ","))
	case k.HopsSet:
		return "rate-limit key: configured RATE_LIMIT_TRUSTED_HOPS in effect", false,
			append(attrs, "trustedHops", k.TrustedHops)
	default:
		return "rate-limit key: default one-hop rule in effect (rightmost X-Forwarded-For entry from a loopback/private/shared-address peer). " +
			"If a CDN, cloud load balancer or TLS proxy appends to X-Forwarded-For before the proxy this service sees, " +
			"list it in RATE_LIMIT_TRUSTED_PROXIES (CDN ranges and cluster CIDRs included), " +
			"or every visitor behind one edge shares a bucket", true, attrs
	}
}

// LogStartup writes StartupNote, and warns when RATE_LIMIT_TRUSTED_HOPS is
// ignored because RATE_LIMIT_TRUSTED_PROXIES is set.
func (k KeyConfig) LogStartup(service string) {
	if k.HopsIgnored() {
		log.Warn("RATE_LIMIT_TRUSTED_HOPS is ignored because RATE_LIMIT_TRUSTED_PROXIES is set", "service", service)
	}
	msg, warn, attrs := k.StartupNote(service)
	if warn {
		log.Warn(msg, attrs...)
		return
	}
	log.Info(msg, attrs...)
}
