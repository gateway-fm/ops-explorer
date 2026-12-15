package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"explorer/internal/auth"
	"explorer/internal/privacy"
	"explorer/internal/types"

	"github.com/golang-jwt/jwt/v5"
)

// With sign-in, the /flow limit is per signed-in viewer: behind a load
// balancer or ingress every request reaches the API from the same proxy
// address, so an address key would put every user in one bucket. Anonymous
// callers keep the address key.

// opsStub stands in for the Open Privacy Suite's explorer API. It serves one
// transaction (empty lists) to the bearers in valid and answers 401 to any
// other bearer, as the suite's OptionalJWTAuthMiddleware does, and 200 to a
// request with no bearer (anonymous). It records every read.
type opsStub struct {
	srv    *httptest.Server
	mu     sync.Mutex
	reads  []string
	reject int // status for an unknown bearer (401 or 403)
	valid  map[string]bool
}

func newOPSStub(t *testing.T, reject int, valid ...string) *opsStub {
	t.Helper()
	o := &opsStub{reject: reject, valid: map[string]bool{}}
	for _, v := range valid {
		o.valid[v] = true
	}
	o.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o.mu.Lock()
		o.reads = append(o.reads, r.URL.Path)
		o.mu.Unlock()
		if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && !o.valid[bearer] {
			http.Error(w, `{"error":"invalid token"}`, o.reject)
			return
		}
		path := r.URL.Path
		if i := strings.Index(path, "/api/v1/explorer/"); i >= 0 {
			path = path[i+len("/api/v1/explorer/"):]
		}
		w.Header().Set("Content-Type", "application/json")
		switch path {
		case "transactions/" + flowTestHash:
			_ = json.NewEncoder(w).Encode(map[string]any{"hash": flowTestHash, "from": "0x1111111111111111111111111111111111111111", "to": "0x2222222222222222222222222222222222222222", "value": "1", "status": 1})
		case "transactions/" + flowTestHash + "/logs", "transactions/" + flowTestHash + "/transfers", "transactions/" + flowTestHash + "/internal":
			_, _ = w.Write([]byte("[]"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(o.srv.Close)
	return o
}

func (o *opsStub) readCount() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.reads)
}

func (o *opsStub) readPaths() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.reads...)
}

// newSignInServer is the explorer API in privacy mode with sign-in, reading
// through the suite stub, limited to two flows per window.
func newSignInServer(t *testing.T, ops *opsStub, cfg *ServerConfig) *Server {
	t.Helper()
	if cfg == nil {
		cfg = &ServerConfig{}
	}
	cfg.FlowRateLimit, cfg.FlowRateLimitWindow = 2, time.Minute
	cfg.PrivacyMode = true
	sso := auth.NewSSOClient(ops.srv.URL, "", "explorer", "", "http://localhost/api/auth/callback")
	return New(nil, nil, nil, nil, nil, 0, cfg, privacy.NewClient(ops.srv.URL), sso, NewProxyDataProvider(ops.srv.URL))
}

// session is a signed-in browser: its auth cookie, and optionally a View as
// token.
type session struct {
	cookie string
	viewAs string
}

// flow sends GET /flow through the router as the given session (zero value:
// anonymous), from the frontend's nginx, with X-Forwarded-For xff.
func (s *Server) flowAs(sess session, xff string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, flowPath, nil)
	r.RemoteAddr = nginxPeer
	r.Header.Set("X-Forwarded-For", xff)
	if sess.cookie != "" {
		r.AddCookie(&http.Cookie{Name: AuthCookieName, Value: sess.cookie})
	}
	if sess.viewAs != "" {
		r.Header.Set(ImpersonateHeader, sess.viewAs)
	}
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, r)
	return w
}

// Every user's browser reaches the API through the same load balancer: nginx
// appends the balancer's address, so that is the rightmost entry.
const viaLB = "198.51.100.77, 203.0.113.10"

func TestFlowRateLimitPerSignedInViewer(t *testing.T) {
	exp := time.Now().Add(time.Hour)
	alice := makeTestJWT("did:test:alice", exp)
	bob := makeTestJWT("did:test:bob", exp)

	t.Run("users behind one proxy address have separate buckets", func(t *testing.T) {
		ops := newOPSStub(t, http.StatusUnauthorized, alice, bob)
		s := newSignInServer(t, ops, nil)
		for i := 1; i <= 2; i++ {
			w := s.flowAs(session{cookie: alice}, viaLB)
			if w.Code != http.StatusOK {
				t.Fatalf("alice request %d: %d %s", i, w.Code, w.Body.String())
			}
			if got, want := w.Header().Get("X-RateLimit-Remaining"), string(rune('0'+2-i)); got != want || w.Header().Get("X-RateLimit-Limit") != "2" {
				t.Fatalf("alice request %d: X-RateLimit-Limit %q, -Remaining %q, want 2 and %s", i, w.Header().Get("X-RateLimit-Limit"), got, want)
			}
		}
		before := ops.readCount()
		w := s.flowAs(session{cookie: alice}, viaLB)
		if w.Code != http.StatusTooManyRequests {
			t.Fatalf("alice third request: %d, want 429", w.Code)
		}
		if w.Header().Get("Retry-After") == "" || strings.TrimSpace(w.Body.String()) != `{"error":"rate limit exceeded"}` {
			t.Fatalf("alice's 429: Retry-After %q, body %q", w.Header().Get("Retry-After"), w.Body.String())
		}
		if w.Header().Get("X-RateLimit-Limit") != "2" || w.Header().Get("X-RateLimit-Remaining") != "0" {
			t.Fatalf("alice's 429: X-RateLimit-Limit %q, -Remaining %q", w.Header().Get("X-RateLimit-Limit"), w.Header().Get("X-RateLimit-Remaining"))
		}
		// Over the limit, the flow stops after the transaction read.
		if reads := ops.readPaths()[before:]; len(reads) != 1 || reads[0] != "/api/v1/explorer/transactions/"+flowTestHash {
			t.Fatalf("reads for the rejected request: %v, want only the transaction", reads)
		}
		// Alice is out of requests; Bob, same proxy address, is not.
		for i := 1; i <= 2; i++ {
			if w := s.flowAs(session{cookie: bob}, viaLB); w.Code != http.StatusOK {
				t.Fatalf("bob request %d after alice hit the limit: %d", i, w.Code)
			}
		}
		// Neither used the anonymous bucket of that address.
		if w := s.flowAs(session{}, viaLB); w.Code != http.StatusOK {
			t.Fatalf("anonymous caller after both users: %d, want 200", w.Code)
		}
	})

	t.Run("a user keeps one bucket from any address", func(t *testing.T) {
		ops := newOPSStub(t, http.StatusUnauthorized, alice)
		s := newSignInServer(t, ops, nil)
		s.flowAs(session{cookie: alice}, "198.51.100.1")
		s.flowAs(session{cookie: alice}, "198.51.100.2")
		if w := s.flowAs(session{cookie: alice}, "198.51.100.3"); w.Code != http.StatusTooManyRequests {
			t.Fatalf("third request from a new address: %d, want 429", w.Code)
		}
	})

	t.Run("anonymous callers keep the address key", func(t *testing.T) {
		ops := newOPSStub(t, http.StatusUnauthorized, alice)
		s := newSignInServer(t, ops, nil)
		s.flowAs(session{}, viaLB)
		s.flowAs(session{}, viaLB)
		if w := s.flowAs(session{}, viaLB); w.Code != http.StatusTooManyRequests {
			t.Fatalf("third anonymous request: %d, want 429", w.Code)
		}
		// A forged entry left of the proxy's does not rotate it.
		if w := s.flowAs(session{}, "1.1.1.1, "+viaLB); w.Code != http.StatusTooManyRequests {
			t.Fatalf("anonymous request with a forged entry: %d, want 429", w.Code)
		}
		if w := s.flowAs(session{}, "198.51.100.9"); w.Code != http.StatusOK {
			t.Fatalf("anonymous caller from another address: %d, want 200", w.Code)
		}
		// The anonymous bucket is not a signed-in user's.
		if w := s.flowAs(session{cookie: alice}, viaLB); w.Code != http.StatusOK {
			t.Fatalf("alice behind the exhausted address: %d, want 200", w.Code)
		}
	})

	t.Run("View as is keyed on the admin, not the target", func(t *testing.T) {
		admin := makeTestJWT("did:test:admin", exp)
		target := makeTestJWT("did:test:target", exp)
		ops := newOPSStub(t, http.StatusUnauthorized, admin, target)
		s := newSignInServer(t, ops, nil)
		tok, _, err := s.impersonations.Mint(context.Background(), ImpersonationSession{AdminDID: "did:test:admin", TargetDID: "did:test:target", OrgID: "org-1"}, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if w := s.flowAs(session{cookie: admin}, viaLB); w.Code != http.StatusOK {
			t.Fatalf("admin as themselves: %d", w.Code)
		}
		if w := s.flowAs(session{cookie: admin, viewAs: tok}, viaLB); w.Code != http.StatusOK {
			t.Fatalf("admin viewing as the target: %d %s", w.Code, w.Body.String())
		}
		if w := s.flowAs(session{cookie: admin, viewAs: tok}, viaLB); w.Code != http.StatusTooManyRequests {
			t.Fatalf("third request, in View as: %d, want 429 (one bucket for the admin)", w.Code)
		}
		if w := s.flowAs(session{cookie: target}, viaLB); w.Code != http.StatusOK {
			t.Fatalf("the target's own request: %d, want 200 (View as must not spend it)", w.Code)
		}
		impersonated := false
		for _, p := range ops.readPaths() {
			if strings.Contains(p, "/admin/impersonate/did:test:target/in/org-1/") {
				impersonated = true
			}
		}
		if !impersonated {
			t.Fatalf("no read went through View as: %v", ops.readPaths())
		}
	})
}

// Without JWKS (SSO_JWKS_URL unset) the DID comes from the cookie unverified,
// so anyone can mint a new key per request. That buys nothing: the cookie is
// also the bearer, and the suite rejects it on the first read, the
// transaction, before the flow reads its lists or any token.
func TestFlowForgedViewerStopsAtFirstRead(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			ops := newOPSStub(t, status) // no bearer is valid
			s := newSignInServer(t, ops, nil)
			const forged = 5
			for i := 0; i < forged; i++ {
				cookie := makeTestJWT("did:forged:"+string(rune('a'+i)), time.Now().Add(time.Hour))
				w := s.flowAs(session{cookie: cookie}, viaLB)
				if w.Code == http.StatusOK || w.Code == http.StatusTooManyRequests {
					t.Fatalf("forged viewer %d: %d, want the flow refused", i, w.Code)
				}
				if strings.Contains(w.Body.String(), "invalid token") {
					t.Fatalf("forged viewer %d: the suite's error is echoed: %s", i, w.Body.String())
				}
				if v := w.Header().Get("X-RateLimit-Limit"); v != "" {
					t.Fatalf("forged viewer %d was counted (X-RateLimit-Limit %q)", i, v)
				}
			}
			reads := ops.readPaths()
			if len(reads) != forged {
				t.Fatalf("%d upstream reads for %d forged requests, want one each: %v", len(reads), forged, reads)
			}
			for _, p := range reads {
				if p != "/api/v1/explorer/transactions/"+flowTestHash {
					t.Fatalf("a forged request reached %s; only the transaction read may happen", p)
				}
			}
		})
	}
}

// With JWKS the DID is signature-verified: a verified cookie gets its own
// key, a cookie that fails verification is keyed on the address like an
// anonymous caller, so forging a DID does not even buy a new bucket.
func TestFlowRateLimitVerifiedViewer(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "kid": "k1", "alg": "RS256", "use": "sig",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	}))
	t.Cleanup(jwks.Close)
	sign := func(did string) string {
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"sub": did, "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix()})
		tok.Header["kid"] = "k1"
		s, err := tok.SignedString(key)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	alice, bob := sign("did:test:alice"), sign("did:test:bob")
	ops := newOPSStub(t, http.StatusUnauthorized, alice, bob)
	s := newSignInServer(t, ops, &ServerConfig{SSOJWKSURL: jwks.URL})

	s.flowAs(session{cookie: alice}, viaLB)
	s.flowAs(session{cookie: alice}, viaLB)
	if w := s.flowAs(session{cookie: alice}, viaLB); w.Code != http.StatusTooManyRequests {
		t.Fatalf("verified alice, third request: %d, want 429", w.Code)
	}
	if w := s.flowAs(session{cookie: bob}, viaLB); w.Code != http.StatusOK {
		t.Fatalf("verified bob behind the same proxy: %d, want 200", w.Code)
	}

	// Unsigned cookies naming new DIDs share the proxy address's bucket.
	s.flowAs(session{cookie: makeTestJWT("did:forged:1", time.Now().Add(time.Hour))}, viaLB)
	s.flowAs(session{cookie: makeTestJWT("did:forged:2", time.Now().Add(time.Hour))}, viaLB)
	if w := s.flowAs(session{cookie: makeTestJWT("did:forged:3", time.Now().Add(time.Hour))}, viaLB); w.Code != http.StatusTooManyRequests {
		t.Fatalf("third unverified cookie behind one address: %d, want 429 (address key)", w.Code)
	}
}

// Without sign-in (standalone) nothing upstream checks the cookie, so it must
// not choose the key: a cookie naming a new DID per request stays in the
// caller's address bucket.
func TestFlowRateLimitIgnoresCookieWithoutSignIn(t *testing.T) {
	s := newFlowLimitServer(t, &ServerConfig{FlowRateLimit: 2, FlowRateLimitWindow: time.Minute})
	for i := 0; i < 3; i++ {
		w := s.flowAs(session{cookie: makeTestJWT("did:test:"+string(rune('a'+i)), time.Now().Add(time.Hour))}, "198.51.100.1")
		if i < 2 && w.Code != http.StatusOK {
			t.Fatalf("request %d: %d", i+1, w.Code)
		}
		if i == 2 && w.Code != http.StatusTooManyRequests {
			t.Fatalf("third request with a new DID cookie: %d, want 429", w.Code)
		}
	}
}

// Without JWKS anyone can put a known user's DID in an unsigned cookie. That
// must not spend or reveal that user's budget: a signed-in request counts
// only once the suite has accepted its session (returned the transaction).
func TestFlowForgedViewerCannotSpendAnothersBudget(t *testing.T) {
	alice := makeTestJWT("did:test:alice", time.Now().Add(time.Hour))
	ops := newOPSStub(t, http.StatusUnauthorized, alice)
	s := newSignInServer(t, ops, nil)

	if w := s.flowAs(session{cookie: alice}, viaLB); w.Code != http.StatusOK {
		t.Fatalf("alice, first request: %d", w.Code)
	}
	for i := 0; i < 3; i++ {
		// Same DID, different (unsigned) token: the suite rejects it.
		forged := makeTestJWT("did:test:alice", time.Now().Add(time.Hour+time.Duration(i+1)*time.Second))
		w := s.flowAs(session{cookie: forged}, "192.0.2.1")
		if w.Code == http.StatusOK || w.Code == http.StatusTooManyRequests {
			t.Fatalf("forged request %d: %d, want the flow refused", i+1, w.Code)
		}
		for _, h := range []string{"X-RateLimit-Limit", "X-RateLimit-Remaining", "X-RateLimit-Reset", "Retry-After"} {
			if v := w.Header().Get(h); v != "" {
				t.Fatalf("forged request %d reveals %s: %q", i+1, h, v)
			}
		}
	}
	if w := s.flowAs(session{cookie: alice}, viaLB); w.Code != http.StatusOK {
		t.Fatalf("alice, second request after the forgeries: %d, want 200 (budget untouched)", w.Code)
	}
	if w := s.flowAs(session{cookie: alice}, viaLB); w.Code != http.StatusTooManyRequests {
		t.Fatalf("alice, third request: %d, want 429", w.Code)
	}
}

// A user's DID is one key however it is cased.
func TestFlowRateLimitViewerKeyIgnoresCase(t *testing.T) {
	lower := makeTestJWT("did:test:alice", time.Now().Add(time.Hour))
	upper := makeTestJWT("did:test:ALICE", time.Now().Add(time.Hour))
	ops := newOPSStub(t, http.StatusUnauthorized, lower, upper)
	s := newSignInServer(t, ops, nil)
	s.flowAs(session{cookie: lower}, viaLB)
	s.flowAs(session{cookie: upper}, viaLB)
	if w := s.flowAs(session{cookie: lower}, viaLB); w.Code != http.StatusTooManyRequests {
		t.Fatalf("third request across case variants: %d, want 429", w.Code)
	}
}

// An expired or malformed session cookie is no viewer: the address is the key.
func TestFlowRateLimitInvalidCookieIsAnonymous(t *testing.T) {
	for name, cookie := range map[string]string{
		"expired":   makeTestJWT("did:test:alice", time.Now().Add(-time.Hour)),
		"malformed": "not-a-jwt",
	} {
		t.Run(name, func(t *testing.T) {
			ops := newOPSStub(t, http.StatusUnauthorized)
			s := newSignInServer(t, ops, nil)
			s.flowAs(session{}, viaLB)
			s.flowAs(session{}, viaLB)
			if w := s.flowAs(session{cookie: cookie}, viaLB); w.Code != http.StatusTooManyRequests {
				t.Fatalf("%s cookie behind the exhausted address: %d, want 429", name, w.Code)
			}
		})
	}
}

// The viewer key applies only when the suite checks the session on every
// read: with sign-in AND the caller-scoped suite provider. Either alone, a
// cookie naming a new DID per request stays in the address bucket.
func TestFlowRateLimitViewerKeyNeedsSignInAndSuite(t *testing.T) {
	cfg := func() *ServerConfig { return &ServerConfig{FlowRateLimit: 2, FlowRateLimitWindow: time.Minute} }
	ops := newOPSStub(t, http.StatusUnauthorized)
	servers := map[string]*Server{
		// The suite provider, but no sign-in (nothing forwards the cookie).
		"no sign-in": New(nil, nil, nil, nil, nil, 0, cfg(), privacy.NewClient(ops.srv.URL), nil, NewProxyDataProvider(ops.srv.URL)),
		// Sign-in, but a provider that does not read through the suite.
		"no suite provider": newFlowLimitServerWithSSO(t, cfg(), auth.NewSSOClient(ops.srv.URL, "", "explorer", "", "http://localhost/cb")),
	}
	for name, s := range servers {
		t.Run(name, func(t *testing.T) {
			for i := 0; i < 3; i++ {
				w := s.flowAs(session{cookie: makeTestJWT("did:test:"+string(rune('a'+i)), time.Now().Add(time.Hour))}, "198.51.100.1")
				if i == 2 && w.Code != http.StatusTooManyRequests {
					t.Fatalf("third request with a new DID cookie: %d, want 429", w.Code)
				}
			}
		})
	}
}

func newFlowLimitServerWithSSO(t *testing.T, cfg *ServerConfig, sso *auth.SSOClient) *Server {
	t.Helper()
	to := "0x2222222222222222222222222222222222222222"
	tx := &types.Transaction{Hash: flowTestHash, From: "0x1111111111111111111111111111111111111111", To: &to, Value: "1", Status: 1}
	return New(nil, nil, nil, nil, nil, 0, cfg, nil, sso, &flowLimitStub{flowStub{tx: tx}})
}

// The key does not grow with the DID: a huge sub claim is stored as a fixed
// size digest.
func TestFlowViewerKeyIsBounded(t *testing.T) {
	ops := newOPSStub(t, http.StatusUnauthorized)
	s := newSignInServer(t, ops, nil)
	huge := "did:test:" + strings.Repeat("x", 6000)
	r := httptest.NewRequest(http.MethodGet, flowPath, nil)
	r.AddCookie(&http.Cookie{Name: AuthCookieName, Value: makeTestJWT(huge, time.Now().Add(time.Hour))})
	key := s.flowViewerKey(r)
	if !strings.HasPrefix(key, "did:") || len(key) > 40 {
		t.Fatalf("key %q (%d bytes), want a short did: digest", key[:min(len(key), 60)], len(key))
	}
	r2 := httptest.NewRequest(http.MethodGet, flowPath, nil)
	r2.AddCookie(&http.Cookie{Name: AuthCookieName, Value: makeTestJWT(strings.ToUpper(huge[:20])+huge[20:], time.Now().Add(time.Hour))})
	if s.flowViewerKey(r2) != key {
		t.Fatal("case variant of the DID gave another key")
	}
}

// A signed-in viewer's request that does not get the transaction (hidden or
// missing: 404) is not counted and carries no rate-limit headers.
func TestFlowViewerNotFoundIsNotCounted(t *testing.T) {
	alice := makeTestJWT("did:test:alice", time.Now().Add(time.Hour))
	ops := newOPSStub(t, http.StatusUnauthorized, alice)
	s := newSignInServer(t, ops, nil)
	missing := "/api/transactions/0x" + strings.Repeat("cd", 32) + "/flow"
	for i := 0; i < 3; i++ {
		r := httptest.NewRequest(http.MethodGet, missing, nil)
		r.RemoteAddr = nginxPeer
		r.Header.Set("X-Forwarded-For", viaLB)
		r.AddCookie(&http.Cookie{Name: AuthCookieName, Value: alice})
		w := httptest.NewRecorder()
		s.router.ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Fatalf("missing transaction %d: %d, want 404", i+1, w.Code)
		}
		if v := w.Header().Get("X-RateLimit-Limit"); v != "" {
			t.Fatalf("missing transaction %d was counted (X-RateLimit-Limit %q)", i+1, v)
		}
	}
	for i := 1; i <= 2; i++ {
		if w := s.flowAs(session{cookie: alice}, viaLB); w.Code != http.StatusOK {
			t.Fatalf("alice, flow %d after the misses: %d, want 200 (budget untouched)", i, w.Code)
		}
	}
}
