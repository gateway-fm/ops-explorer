// Package ratelimit is the per-client request limiter shared by the explorer
// API (on GET /transactions/{hash}/flow) and the public API (on every route).
// It keys each request on the client's address, read from X-Forwarded-For only
// as far as the configured proxies are trusted (see KeyConfig).
package ratelimit

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"explorer/pkg/log"
)

type clientEntry struct {
	// mu guards count and windowEnd. The entry is shared across request
	// goroutines via the sync.Map, and the cleanup goroutine also reads
	// windowEnd, so every read-modify-write of these fields must hold mu.
	// (Audit W-4, counter-race half: the previous unguarded entry.count++ was a
	// data race that undercounted under load, weakening the only DoS control.)
	mu        sync.Mutex
	count     int
	windowEnd time.Time
}

// defaultProxyPeers are the peers the default settings accept as a proxy:
// loopback, private (RFC 1918, RFC 4193) and shared (RFC 6598) addresses,
// where the frontend's nginx and in-cluster ingresses run. From such a peer
// the limiter trusts one hop: the address that proxy appended to
// X-Forwarded-For. Any other peer is keyed on its own address, so a caller
// that reaches the service's port directly from a public address cannot
// choose its key.
//
// The default is wrong when anything appends to X-Forwarded-For before the
// proxy this service sees (a CDN, a cloud load balancer, a TLS proxy): the
// rightmost entry is then that edge's address, and every client behind it
// shares one bucket. Those deployments must list every such proxy in
// RATE_LIMIT_TRUSTED_PROXIES; KeyConfig.LogStartup says so at startup.
var defaultProxyPeers = mustParseTrustedProxies("127.0.0.0/8,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,100.64.0.0/10,::1/128,fc00::/7")

func mustParseTrustedProxies(list string) []netip.Prefix {
	p, err := ParseTrustedProxies(list)
	if err != nil {
		panic(err)
	}
	return p
}

// Limiter is a per-client fixed-window rate limiter: each key may make limit
// requests in a window that starts at its first request.
type Limiter struct {
	limit   int
	window  time.Duration
	store   sync.Map
	maxKeys int
	countMu sync.Mutex
	keys    int
	// trustedHops is how many proxies in front of this service append to
	// X-Forwarded-For. The client is the entry the outermost of them appended:
	// the trustedHops-th from the RIGHT. Entries left of it were sent by the
	// client and are never trusted. 0 means no proxy: key on the TCP peer.
	// Ignored when trustedProxies is set.
	trustedHops int
	// hopPeers, when non-nil, applies the hop count only to requests whose
	// TCP peer is in one of these prefixes; any other peer is the key. Set by
	// default (defaultProxyPeers); an explicit hop count clears it.
	hopPeers []netip.Prefix
	// trustedProxies, when non-empty, replaces the hop count: X-Forwarded-For
	// is read only when the TCP peer is in one of these prefixes, and is walked
	// right to left past trusted entries (nginx's set_real_ip_from +
	// real_ip_recursive). The first untrusted entry is the client.
	trustedProxies []netip.Prefix
	// ignoredXFF is set the first time a request's X-Forwarded-For is ignored
	// because its peer is not a trusted proxy (logged once).
	ignoredXFF atomic.Bool
}

// New creates a rate limiter with the given request limit per window
// duration. It trusts one proxy hop, only from loopback, private and
// shared-address peers (defaultProxyPeers), until SetTrustedHops or
// SetTrustedProxies says otherwise.
func New(limit int, window time.Duration) *Limiter {
	rl := &Limiter{
		limit:       limit,
		window:      window,
		trustedHops: 1,
		hopPeers:    defaultProxyPeers,
	}
	go rl.cleanup(context.Background())
	return rl
}

// NewBounded limits the number of active address buckets and ends cleanup
// with the service. It keys clients like New: one proxy hop, trusted only from
// loopback, private and shared-address peers, until a KeyConfig says otherwise.
func NewBounded(ctx context.Context, limit int, window time.Duration, maxKeys int) *Limiter {
	rl := &Limiter{limit: limit, window: window, maxKeys: maxKeys, trustedHops: 1, hopPeers: defaultProxyPeers}
	go rl.cleanup(ctx)
	return rl
}

// SetTrustedHops sets how many proxies in front of the service append to
// X-Forwarded-For (0 = clients connect directly), whatever the peer's address:
// it replaces the default, which trusts one hop from loopback, private and
// shared-address peers only. Negative values become 0. Call before serving.
func (rl *Limiter) SetTrustedHops(n int) {
	if n < 0 {
		n = 0
	}
	rl.trustedHops = n
	rl.hopPeers = nil
}

// ParseTrustedProxies parses a comma-separated list of CIDR prefixes or bare
// IP addresses (a bare address is a single-host prefix). Empty entries are
// skipped; an empty list returns nil.
func ParseTrustedProxies(list string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, raw := range strings.Split(list, ",") {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if strings.Contains(v, "/") {
			p, err := netip.ParsePrefix(v)
			if err != nil {
				return nil, fmt.Errorf("trusted proxy %q: %w", v, err)
			}
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(v)
		if err != nil {
			return nil, fmt.Errorf("trusted proxy %q: not an IP address or CIDR prefix", v)
		}
		a = a.Unmap()
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}
	return out, nil
}

// SetTrustedProxies sets the proxies whose X-Forwarded-For entries are
// trusted. A non-empty list takes precedence over the hop count, the default
// one included; nil restores the hop count. Call before serving.
func (rl *Limiter) SetTrustedProxies(p []netip.Prefix) {
	rl.trustedProxies = p
}

// Middleware returns an HTTP middleware that enforces rate limiting, keyed on
// the client's address (see clientIP).
func (rl *Limiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d := rl.TakeRequest(r)
		d.WriteHeaders(w)
		if !d.Allowed() {
			d.Reject(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Decision is the result of counting one request against a key. Only Take
// makes one; the zero value is not a decision.
type Decision struct {
	limit      int
	remaining  int
	reset      time.Time
	retryAfter int // whole seconds until the window resets; 0 when allowed
}

// Allowed reports whether the request is within the limit.
func (d Decision) Allowed() bool { return d.retryAfter == 0 }

// WriteHeaders sets the X-RateLimit-* response headers.
func (d Decision) WriteHeaders(w http.ResponseWriter) {
	w.Header().Set("X-RateLimit-Limit", strconv.Itoa(d.limit))
	w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(d.remaining))
	w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(d.reset.Unix(), 10))
}

// Reject writes the over-limit response: 429, Retry-After and an opaque body.
func (d Decision) Reject(w http.ResponseWriter) {
	w.Header().Set("Retry-After", strconv.Itoa(max(d.retryAfter, 1)))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusTooManyRequests)
	json.NewEncoder(w).Encode(map[string]string{
		"error": "rate limit exceeded",
	})
}

// Take counts one request against key and reports whether it is within the
// limit. Middleware uses it with the client's address; a caller that chooses
// its own key (for example a signed-in account) must not choose one that
// looks like an address, so the two never share a bucket.
func (rl *Limiter) Take(key string) Decision {
	now := time.Now()

	if rl.maxKeys > 0 {
		rl.countMu.Lock()
		defer rl.countMu.Unlock()
		if _, exists := rl.store.Load(key); !exists {
			if rl.keys >= rl.maxKeys {
				return Decision{limit: rl.limit, reset: now.Add(rl.window), retryAfter: max(int(rl.window.Seconds()), 1)}
			}
			rl.keys++
		}
	}
	val, _ := rl.store.LoadOrStore(key, &clientEntry{
		count:     0,
		windowEnd: now.Add(rl.window),
	})
	entry := val.(*clientEntry)

	// Mutate count/windowEnd under the entry lock and snapshot the values
	// for use after unlocking. Without this the read-modify-write races
	// across concurrent requests for the same key (W-4).
	entry.mu.Lock()
	// Reset window if expired.
	if now.After(entry.windowEnd) {
		entry.count = 0
		entry.windowEnd = now.Add(rl.window)
	}
	entry.count++
	count := entry.count
	windowEnd := entry.windowEnd
	entry.mu.Unlock()

	d := Decision{limit: rl.limit, remaining: max(rl.limit-count, 0), reset: windowEnd}
	if count > rl.limit {
		// Whole seconds until this key's window resets, at least 1.
		d.retryAfter = max(int((windowEnd.Sub(now)+time.Second-1)/time.Second), 1)
	}
	return d
}

// TakeRequest counts a request against its configured client address.
func (rl *Limiter) TakeRequest(r *http.Request) Decision { return rl.Take(rl.clientIP(r)) }

// ClientKey is the key TakeRequest would charge for r: the client address as
// configured (see clientIP). It is the TCP peer text when that is not an IP.
func (rl *Limiter) ClientKey(r *http.Request) string { return rl.clientIP(r) }

// clientIP is the rate-limit key.
//
// With trusted proxies configured, see clientIPFromTrustedProxies.
//
// Otherwise, behind trustedHops proxies it is the address the outermost
// trusted proxy appended to X-Forwarded-For (the trustedHops-th entry from
// the right); a client can prepend anything it likes to the header, so
// entries left of that one are never used. When the header has fewer
// entries, or that entry is not an IP, the TCP peer is used.
//
// The hop count cannot tell a proxy from a client: a caller that reaches the
// service directly while trustedHops > 0 can send its own header and choose
// its key. By default (hopPeers set) the hop is therefore trusted only from
// loopback, private and shared-address peers; a public peer is the key.
func (rl *Limiter) clientIP(r *http.Request) string {
	if len(rl.trustedProxies) > 0 {
		return rl.clientIPFromTrustedProxies(r)
	}
	if rl.trustedHops > 0 && rl.hopPeers != nil {
		peer := peerHost(r)
		if a, err := netip.ParseAddr(peer); err != nil || !inPrefixes(a, rl.hopPeers) {
			rl.noteIgnoredXFF(r, peer)
			return peer
		}
	}
	if rl.trustedHops > 0 {
		hops := forwardedFor(r)
		if i := len(hops) - rl.trustedHops; i >= 0 && i < len(hops) {
			if ip := net.ParseIP(hops[i]); ip != nil {
				return ip.String()
			}
		}
	}
	return peerHost(r)
}

// clientIPFromTrustedProxies keys on the TCP peer unless the peer is a
// trusted proxy. Then it walks X-Forwarded-For from the right, skipping
// entries that are trusted proxies too; the first untrusted entry is the
// client. A direct caller (untrusted peer) never has its header read, so it
// cannot choose its key. If the walk hits an entry that is not an IP, the
// last address it trusted is used (a proxy's bucket, never a key the client
// picked). If every entry is trusted, the leftmost one is the client.
func (rl *Limiter) clientIPFromTrustedProxies(r *http.Request) string {
	peer := peerHost(r)
	addr, err := netip.ParseAddr(peer)
	if err != nil || !rl.isTrustedProxy(addr) {
		rl.noteIgnoredXFF(r, peer)
		return peer
	}
	client := addr
	hops := forwardedFor(r)
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(hops[i])
		if err != nil {
			break
		}
		client = a.Unmap()
		if !rl.isTrustedProxy(client) {
			break
		}
	}
	return client.String()
}

func (rl *Limiter) isTrustedProxy(a netip.Addr) bool {
	return inPrefixes(a, rl.trustedProxies)
}

func inPrefixes(a netip.Addr, prefixes []netip.Prefix) bool {
	a = a.Unmap()
	for _, p := range prefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// noteIgnoredXFF logs, once per process, that a request carried
// X-Forwarded-For from a peer that is not a trusted proxy: either a client
// sending its own header, or a proxy that is not configured, in which case
// every client behind it shares its bucket. Only the peer address is logged,
// never the header.
func (rl *Limiter) noteIgnoredXFF(r *http.Request, peer string) {
	if r.Header.Get("X-Forwarded-For") == "" || !rl.ignoredXFF.CompareAndSwap(false, true) {
		return
	}
	log.Warn("rate limit: ignoring X-Forwarded-For from a peer that is not a trusted proxy; if it is your proxy, list it in RATE_LIMIT_TRUSTED_PROXIES", "peer", peer)
}

// forwardedFor returns every X-Forwarded-For entry, across header lines, in
// order, trimmed.
func forwardedFor(r *http.Request) []string {
	var hops []string
	for _, v := range r.Header.Values("X-Forwarded-For") {
		for _, h := range strings.Split(v, ",") {
			hops = append(hops, strings.TrimSpace(h))
		}
	}
	return hops
}

// peerHost is the TCP peer's address without the port.
func peerHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (rl *Limiter) cleanup(ctx context.Context) {
	ticker := time.NewTicker(rl.window)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			rl.expire(now)
		}
	}
}

func (rl *Limiter) expire(now time.Time) {
	if rl.maxKeys > 0 {
		rl.countMu.Lock()
		defer rl.countMu.Unlock()
	}
	rl.store.Range(func(key, value any) bool {
		entry := value.(*clientEntry)
		entry.mu.Lock()
		expired := !now.Before(entry.windowEnd)
		if expired {
			rl.store.Delete(key)
			if rl.maxKeys > 0 {
				rl.keys--
			}
		}
		entry.mu.Unlock()
		return true
	})
}
