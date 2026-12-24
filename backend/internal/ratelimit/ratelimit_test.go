package ratelimit

// TDD for the shared rate limiter (audit W-4, counter-race half).
//
// These tests assert the CORRECT behavior of the limiter:
//   - enforcement: the first `limit` requests in a window pass; the next is 429.
//   - window reset: once the window elapses, the bucket resets and requests pass.
//   - per-key isolation: distinct RemoteAddr values get INDEPENDENT buckets
//     (driven via RemoteAddr).
//   - client key behind proxies: the key is the X-Forwarded-For entry the
//     outermost trusted proxy appended, never the client-supplied leftmost one
//     (the W-4 XFF-trust half).
//   - concurrency safety: many concurrent requests for the SAME key must be
//     counted without a data race.
//
// The concurrency test is RED under `go test -race` against the original
// ratelimit.go because entry.count++ / entry.count = 0 / entry.windowEnd are
// unsynchronized read-modify-writes on a *clientEntry shared via sync.Map (and
// the cleanup goroutine reads windowEnd concurrently). The minimal fix — guard
// the per-entry mutation with a mutex — turns it green. Helpers use the `tc`
// prefix per the coexistence contract.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// tcOKHandler is a trivial 200 handler used as the limiter's `next`.
func tcOKHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
}

// tcDoReq sends one request through the limiter middleware with the given
// RemoteAddr and returns the response recorder.
func tcDoReq(h http.Handler, remoteAddr string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/blocks", nil)
	req.RemoteAddr = remoteAddr
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestRateLimiterEnforcesLimit(t *testing.T) {
	// Contract: with limit=3, requests 1..3 pass (200) and request 4 is 429.
	rl := New(3, time.Minute)
	h := rl.Middleware(tcOKHandler())

	const addr = "203.0.113.7:5555"
	for i := 1; i <= 3; i++ {
		if w := tcDoReq(h, addr); w.Code != http.StatusOK {
			t.Fatalf("request %d: status %d, want 200 (within limit)", i, w.Code)
		}
	}
	if w := tcDoReq(h, addr); w.Code != http.StatusTooManyRequests {
		t.Fatalf("request 4: status %d, want 429 (over limit)", w.Code)
	}
}

func TestRateLimiterWindowReset(t *testing.T) {
	// Contract: once the window elapses, the bucket resets and requests pass
	// again. Use a short window and sleep past it.
	const window = 40 * time.Millisecond
	rl := New(1, window)
	h := rl.Middleware(tcOKHandler())

	const addr = "203.0.113.8:5555"
	if w := tcDoReq(h, addr); w.Code != http.StatusOK {
		t.Fatalf("first request: status %d, want 200", w.Code)
	}
	if w := tcDoReq(h, addr); w.Code != http.StatusTooManyRequests {
		t.Fatalf("second request within window: status %d, want 429", w.Code)
	}

	time.Sleep(window + 30*time.Millisecond)

	if w := tcDoReq(h, addr); w.Code != http.StatusOK {
		t.Fatalf("post-window request: status %d, want 200 (window reset)", w.Code)
	}
}

func TestRateLimiterPerKeyIsolation(t *testing.T) {
	// Contract: distinct RemoteAddr values get independent buckets. Exhausting
	// one key's bucket must not affect another key.
	rl := New(1, time.Minute)
	h := rl.Middleware(tcOKHandler())

	const addrA = "198.51.100.1:1111"
	const addrB = "198.51.100.2:2222"

	if w := tcDoReq(h, addrA); w.Code != http.StatusOK {
		t.Fatalf("A first: status %d, want 200", w.Code)
	}
	if w := tcDoReq(h, addrA); w.Code != http.StatusTooManyRequests {
		t.Fatalf("A second: status %d, want 429 (A exhausted)", w.Code)
	}
	// B must still have its own fresh bucket.
	if w := tcDoReq(h, addrB); w.Code != http.StatusOK {
		t.Fatalf("B first: status %d, want 200 (independent bucket)", w.Code)
	}
}

func TestRateLimiterConcurrentSameKey(t *testing.T) {
	// W-4 counter-race exercise: many concurrent requests for the SAME key.
	// Under -race this trips the data race on entry.count until the counter is
	// synchronized. Functionally: with limit=N and M>N concurrent requests, the
	// number of 200s must not EXCEED the limit (a lost-update race would let
	// extra requests through). We assert <= limit (and, since all requests fall
	// in one window, exactly limit succeed once the counter is correct).
	const limit = 50
	const concurrent = 400
	rl := New(limit, time.Minute)
	h := rl.Middleware(tcOKHandler())

	const addr = "192.0.2.50:9999"
	var ok200, got429 int64

	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < concurrent; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			w := tcDoReq(h, addr)
			switch w.Code {
			case http.StatusOK:
				atomic.AddInt64(&ok200, 1)
			case http.StatusTooManyRequests:
				atomic.AddInt64(&got429, 1)
			}
		}()
	}
	close(start)
	wg.Wait()

	total := atomic.LoadInt64(&ok200) + atomic.LoadInt64(&got429)
	if total != concurrent {
		t.Fatalf("accounted %d responses, want %d", total, concurrent)
	}
	if ok200 := atomic.LoadInt64(&ok200); ok200 > limit {
		t.Fatalf("allowed %d requests, want <= limit %d (counter lost updates under concurrency)", ok200, limit)
	}
	// With a correct counter, exactly `limit` requests succeed in the single
	// window and the rest are throttled.
	if ok200 := atomic.LoadInt64(&ok200); ok200 != limit {
		t.Fatalf("allowed %d requests, want exactly limit %d", ok200, limit)
	}
}

func TestRateLimiterConcurrentDistinctKeys(t *testing.T) {
	// -race exercise across DISTINCT keys: concurrent requests for many
	// different RemoteAddr values must each get their own bucket without racing
	// the sync.Map / per-entry state.
	const limit = 1
	rl := New(limit, time.Minute)
	h := rl.Middleware(tcOKHandler())

	const keys = 200
	var ok200 int64
	var wg sync.WaitGroup
	for i := 0; i < keys; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			addr := tcAddrForIndex(idx)
			if w := tcDoReq(h, addr); w.Code == http.StatusOK {
				atomic.AddInt64(&ok200, 1)
			}
		}(i)
	}
	wg.Wait()

	// Each distinct key has its own fresh bucket (limit=1), so all `keys`
	// first-requests should succeed.
	if got := atomic.LoadInt64(&ok200); got != keys {
		t.Fatalf("allowed %d of %d distinct-key first requests, want all (per-key isolation)", got, keys)
	}
}

// tcAddrForIndex produces a unique RemoteAddr per index without colliding.
func tcAddrForIndex(i int) string {
	return "10." + itoa3(i>>16&0xff) + "." + itoa3(i>>8&0xff) + "." + itoa3(i&0xff) + ":1234"
}

func itoa3(n int) string {
	if n == 0 {
		return "0"
	}
	var b [3]byte
	pos := len(b)
	for n > 0 {
		pos--
		b[pos] = byte('0' + n%10)
		n /= 10
	}
	return string(b[pos:])
}

// --- Client key behind proxies (X-Forwarded-For trust) ---

// tcKey returns the limiter key for a request from peer with the given
// X-Forwarded-For header lines.
func tcKey(hops int, peer string, xff ...string) string {
	rl := &Limiter{limit: 1, window: time.Minute, trustedHops: hops}
	req := httptest.NewRequest(http.MethodGet, "/llm.md", nil)
	req.RemoteAddr = peer
	for _, v := range xff {
		req.Header.Add("X-Forwarded-For", v)
	}
	return rl.clientIP(req)
}

func TestRateLimiterKeyIgnoresForgedLeftmostXFF(t *testing.T) {
	const gw = "10.1.2.3:4567" // the ingress gateway pod: the TCP peer
	// Envoy appends the client it saw (198.51.100.7) after whatever the client sent.
	honest := tcKey(1, gw, "198.51.100.7")
	forged := tcKey(1, gw, "203.0.113.99, 198.51.100.7")
	forgedMany := tcKey(1, gw, "1.1.1.1, 2.2.2.2", "198.51.100.7")
	if honest != "198.51.100.7" || forged != honest || forgedMany != honest {
		t.Fatalf("keys: honest %q forged %q forgedMany %q; want all 198.51.100.7", honest, forged, forgedMany)
	}
}

func TestRateLimiterKeyHops(t *testing.T) {
	cases := []struct {
		name string
		hops int
		peer string
		xff  []string
		want string
	}{
		{"direct deployment ignores XFF", 0, "192.0.2.5:1", []string{"203.0.113.99"}, "192.0.2.5"},
		{"no XFF falls back to peer", 1, "192.0.2.5:1", nil, "192.0.2.5"},
		{"two proxies: second from the right", 2, "10.0.0.2:1", []string{"203.0.113.99, 198.51.100.7, 10.0.0.1"}, "198.51.100.7"},
		{"fewer entries than hops: peer", 2, "10.0.0.2:1", []string{"198.51.100.7"}, "10.0.0.2"},
		{"non-IP entry: peer", 1, "10.0.0.2:1", []string{"203.0.113.99, not-an-ip"}, "10.0.0.2"},
		{"IPv6 entry", 1, "10.0.0.2:1", []string{"2001:db8::1"}, "2001:db8::1"},
	}
	for _, c := range cases {
		if got := tcKey(c.hops, c.peer, c.xff...); got != c.want {
			t.Errorf("%s: key %q, want %q", c.name, got, c.want)
		}
	}
}

// A client rotating a forged leftmost XFF entry stays in one bucket.
func TestRateLimiterForgedXFFDoesNotEscapeLimit(t *testing.T) {
	rl := New(2, time.Minute)
	h := rl.Middleware(tcOKHandler())
	codes := []int{}
	for i, forged := range []string{"203.0.113.1", "203.0.113.2", "203.0.113.3"} {
		req := httptest.NewRequest(http.MethodGet, "/llm.md", nil)
		req.RemoteAddr = "10.1.2.3:" + string(rune('1'+i))
		req.Header.Set("X-Forwarded-For", forged+", 198.51.100.7")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		codes = append(codes, w.Code)
	}
	if codes[2] != http.StatusTooManyRequests {
		t.Fatalf("codes %v: the third request from the same client must be limited", codes)
	}
}

// --- Client key with configured trusted proxies (RATE_LIMIT_TRUSTED_PROXIES) ---

func tcKeyProxies(t *testing.T, proxies, peer string, xff ...string) string {
	t.Helper()
	p, err := ParseTrustedProxies(proxies)
	if err != nil {
		t.Fatalf("ParseTrustedProxies(%q): %v", proxies, err)
	}
	// trustedHops is deliberately non-zero: the proxy list must win over it.
	rl := &Limiter{limit: 1, window: time.Minute, trustedHops: 1, trustedProxies: p}
	req := httptest.NewRequest(http.MethodGet, "/llm.md", nil)
	req.RemoteAddr = peer
	for _, v := range xff {
		req.Header.Add("X-Forwarded-For", v)
	}
	return rl.clientIP(req)
}

func TestRateLimiterKeyTrustedProxies(t *testing.T) {
	const nets = "10.0.0.0/8, 192.0.2.10, fd00::/8"
	cases := []struct {
		name string
		peer string
		xff  []string
		want string
	}{
		{"direct caller: XFF ignored", "198.51.100.9:1", []string{"203.0.113.99"}, "198.51.100.9"},
		{"direct caller, no XFF", "198.51.100.9:1", nil, "198.51.100.9"},
		{"trusted peer, no XFF: peer", "10.0.0.2:1", nil, "10.0.0.2"},
		{"one proxy", "10.0.0.2:1", []string{"198.51.100.7"}, "198.51.100.7"},
		{"spoofed prefix ignored (IPv4)", "10.0.0.2:1", []string{"203.0.113.99, 198.51.100.7"}, "198.51.100.7"},
		{"chain of trusted proxies skipped", "10.0.0.2:1", []string{"203.0.113.99, 198.51.100.7, 192.0.2.10, 10.9.9.9"}, "198.51.100.7"},
		{"across header lines", "10.0.0.2:1", []string{"203.0.113.99", "198.51.100.7, 10.0.0.1"}, "198.51.100.7"},
		{"spoofed prefix ignored (IPv6)", "[fd00::2]:1", []string{"2001:db8::bad, 2001:db8::1"}, "2001:db8::1"},
		{"IPv4-mapped peer is trusted", "[::ffff:10.0.0.2]:1", []string{"198.51.100.7"}, "198.51.100.7"},
		{"non-IP entry stops at last trusted", "10.0.0.2:1", []string{"203.0.113.99, not-an-ip, 10.0.0.1"}, "10.0.0.1"},
		{"all trusted: leftmost", "10.0.0.2:1", []string{"10.0.0.5, 10.0.0.1"}, "10.0.0.5"},
	}
	for _, c := range cases {
		if got := tcKeyProxies(t, nets, c.peer, c.xff...); got != c.want {
			t.Errorf("%s: key %q, want %q", c.name, got, c.want)
		}
	}
}

func TestParseTrustedProxies(t *testing.T) {
	p, err := ParseTrustedProxies(" 10.1.2.3/8 ,, 192.0.2.1, 2001:db8::1 ")
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, x := range p {
		got = append(got, x.String())
	}
	want := []string{"10.0.0.0/8", "192.0.2.1/32", "2001:db8::1/128"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	if p, err := ParseTrustedProxies(""); err != nil || p != nil {
		t.Fatalf("empty: %v %v, want nil nil", p, err)
	}
	for _, bad := range []string{"10.0.0.0/33", "proxy.local", "10.0.0.0/8,nope"} {
		if _, err := ParseTrustedProxies(bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}

// With trusted proxies set, a direct caller rotating XFF stays in its own bucket.
func TestRateLimiterTrustedProxiesDirectCallerCannotRotateKey(t *testing.T) {
	rl := New(2, time.Minute)
	p, _ := ParseTrustedProxies("10.0.0.0/8")
	rl.SetTrustedProxies(p)
	h := rl.Middleware(tcOKHandler())
	var last int
	for _, forged := range []string{"203.0.113.1", "203.0.113.2", "203.0.113.3"} {
		req := httptest.NewRequest(http.MethodGet, "/llm.md", nil)
		req.RemoteAddr = "198.51.100.9:4444"
		req.Header.Set("X-Forwarded-For", forged)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		last = w.Code
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("third request: %d, want 429", last)
	}
}

// --- Default client key (neither RATE_LIMIT_TRUSTED_PROXIES nor _HOPS set) ---

func tcKeyFrom(rl *Limiter, peer string, xff ...string) string {
	req := httptest.NewRequest(http.MethodGet, "/llm.md", nil)
	req.RemoteAddr = peer
	for _, v := range xff {
		req.Header.Add("X-Forwarded-For", v)
	}
	return rl.clientIP(req)
}

// By default the limiter trusts one proxy hop, and only from a peer with a
// loopback, private or shared (CGNAT) address: the frontend's nginx on the
// compose network, an in-cluster ingress. It keys on the address that proxy
// appended, never on anything further left, so a client behind it cannot
// choose its key whatever its own address. A caller that reaches the
// published port from a public address is keyed on its own address.
func TestRateLimiterDefaultKey(t *testing.T) {
	rl := New(1, time.Minute)
	cases := []struct {
		name string
		peer string
		xff  []string
		want string
	}{
		{"public direct caller: XFF ignored", "198.51.100.9:1", []string{"203.0.113.99"}, "198.51.100.9"},
		{"public IPv6 direct caller: XFF ignored", "[2001:db8::9]:1", []string{"203.0.113.99"}, "2001:db8::9"},
		{"nginx on a compose network", "172.18.0.5:1", []string{"203.0.113.99, 198.51.100.7"}, "198.51.100.7"},
		{"private client behind nginx", "172.18.0.5:1", []string{"203.0.113.99, 10.8.0.7"}, "10.8.0.7"},
		{"in-cluster ingress", "10.1.2.3:1", []string{"198.51.100.7"}, "198.51.100.7"},
		{"CGNAT-range proxy", "100.64.1.2:1", []string{"198.51.100.7"}, "198.51.100.7"},
		{"loopback proxy", "127.0.0.1:1", []string{"198.51.100.7"}, "198.51.100.7"},
		{"IPv6 unique-local proxy", "[fd12::1]:1", []string{"2001:db8::1"}, "2001:db8::1"},
		{"IPv4-mapped private peer", "[::ffff:10.0.0.2]:1", []string{"198.51.100.7"}, "198.51.100.7"},
		{"private peer, no XFF", "192.168.1.4:1", nil, "192.168.1.4"},
		{"private peer, non-IP entry", "192.168.1.4:1", []string{"not-an-ip"}, "192.168.1.4"},
	}
	for _, c := range cases {
		if got := tcKeyFrom(rl, c.peer, c.xff...); got != c.want {
			t.Errorf("%s: key %q, want %q", c.name, got, c.want)
		}
	}
}

// A private-network client behind the frontend's nginx rotating forged
// X-Forwarded-For entries stays in one bucket under the default settings.
func TestRateLimiterDefaultPrivateClientCannotRotateKey(t *testing.T) {
	rl := New(2, time.Minute)
	h := rl.Middleware(tcOKHandler())
	var last int
	for _, forged := range []string{"203.0.113.1", "203.0.113.2", "203.0.113.3"} {
		req := httptest.NewRequest(http.MethodGet, "/llm.md", nil)
		req.RemoteAddr = "172.18.0.5:4444"
		req.Header.Set("X-Forwarded-For", forged+", 10.8.0.7")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		last = w.Code
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("third request: %d, want 429", last)
	}
}

// X-Forwarded-For from a peer the limiter does not trust is noted, so an
// operator whose proxy has a public address learns to list it; a trusted
// proxy's header is not.
func TestRateLimiterNotesIgnoredXFF(t *testing.T) {
	rl := New(1, time.Minute)
	tcKeyFrom(rl, "172.18.0.5:1", "198.51.100.7")
	if rl.ignoredXFF.Load() {
		t.Fatal("noted a trusted proxy's header")
	}
	tcKeyFrom(rl, "198.51.100.9:1")
	if rl.ignoredXFF.Load() {
		t.Fatal("noted a request without the header")
	}
	tcKeyFrom(rl, "198.51.100.9:1", "203.0.113.99")
	if !rl.ignoredXFF.Load() {
		t.Fatal("ignored header from an untrusted peer was not noted")
	}
}

// A public direct caller rotating X-Forwarded-For stays in one bucket under
// the default settings.
func TestRateLimiterDefaultDirectCallerCannotRotateKey(t *testing.T) {
	rl := New(2, time.Minute)
	h := rl.Middleware(tcOKHandler())
	var last int
	for _, forged := range []string{"203.0.113.1", "203.0.113.2", "203.0.113.3"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/blocks", nil)
		req.RemoteAddr = "198.51.100.9:4444"
		req.Header.Set("X-Forwarded-For", forged)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		last = w.Code
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("third request: %d, want 429", last)
	}
}

// An explicit hop count (RATE_LIMIT_TRUSTED_HOPS) replaces the default list.
func TestRateLimiterSetTrustedHopsReplacesDefault(t *testing.T) {
	rl := New(1, time.Minute)
	rl.SetTrustedHops(0)
	if got := tcKeyFrom(rl, "172.18.0.5:1", "198.51.100.7"); got != "172.18.0.5" {
		t.Errorf("hops 0: key %q, want the peer", got)
	}
	rl.SetTrustedHops(1)
	if got := tcKeyFrom(rl, "198.51.100.9:1", "203.0.113.99"); got != "203.0.113.99" {
		t.Errorf("hops 1: key %q, want the entry the proxy appended", got)
	}
}

// Over the limit the response says when to come back (Retry-After, whole
// seconds until the window resets) and nothing about the request or the key.
func TestRateLimiterRejectionHasRetryAfterAndOpaqueBody(t *testing.T) {
	rl := New(1, time.Minute)
	h := rl.Middleware(tcOKHandler())

	const addr = "203.0.113.7:5555"
	ok := tcDoReq(h, addr)
	if ok.Code != http.StatusOK {
		t.Fatalf("first request: %d", ok.Code)
	}
	if v := ok.Header().Get("Retry-After"); v != "" {
		t.Errorf("Retry-After %q on an allowed request", v)
	}

	w := tcDoReq(h, addr)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("second request: %d, want 429", w.Code)
	}
	secs, err := strconv.Atoi(w.Header().Get("Retry-After"))
	if err != nil || secs < 1 || secs > 60 {
		t.Errorf("Retry-After %q, want whole seconds in [1, 60]", w.Header().Get("Retry-After"))
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type %q", ct)
	}
	if body := strings.TrimSpace(w.Body.String()); body != `{"error":"rate limit exceeded"}` {
		t.Errorf("body %q, want the opaque error", body)
	}
}

// The Explorer V2 ingress limiter sits behind the frontend's nginx. Clients
// behind that private proxy get their own buckets; a public peer's
// X-Forwarded-For never selects a bucket, and an operator can key on the TCP
// peer alone.
func TestBoundedLimiterKeysClientsBehindAPrivateProxy(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	take := func(rl *Limiter, peer, xff string) bool {
		r := httptest.NewRequest(http.MethodGet, "/api/auth/status", nil)
		r.RemoteAddr = peer
		if xff != "" {
			r.Header.Set("X-Forwarded-For", xff)
		}
		return rl.TakeRequest(r).Allowed()
	}
	rl := NewBounded(ctx, 1, time.Minute, 16)
	if !take(rl, "172.18.0.5:1", "198.51.100.7") || !take(rl, "172.18.0.5:1", "198.51.100.8") {
		t.Fatal("two clients behind one private proxy share a bucket")
	}
	if take(rl, "172.18.0.5:1", "198.51.100.7") {
		t.Fatal("a client's second request in the window was allowed")
	}
	if !take(rl, "203.0.113.9:1", "198.51.100.20") || take(rl, "203.0.113.9:1", "198.51.100.21") {
		t.Fatal("X-Forwarded-For from a public peer selected the bucket")
	}
	peerOnly := NewBounded(ctx, 1, time.Minute, 16)
	KeyConfig{TrustedHops: 0, HopsSet: true}.Apply(peerOnly)
	if !take(peerOnly, "172.18.0.5:1", "198.51.100.7") || take(peerOnly, "172.18.0.5:1", "198.51.100.8") {
		t.Fatal("RATE_LIMIT_TRUSTED_HOPS=0 did not key on the TCP peer")
	}
}
