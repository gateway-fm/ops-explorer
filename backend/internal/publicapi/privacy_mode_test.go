package publicapi

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"explorer/internal/api"

	"github.com/go-chi/chi/v5"
)

// privacyModeAllowed are the only routes the public-api serves in privacy
// mode: health, build identity, and node metadata the Explorer API serves to
// every caller too. None of them reads the indexer.
var privacyModeAllowed = map[string]bool{
	"/health":            true,
	"/version":           true,
	"/api/v1/version":    true,
	"/api/v1/chain-info": true,
}

// unreachableProvider implements no method: any call panics on the nil
// interface and the server answers 500, which fails the status checks. In
// privacy mode no request may reach the indexer through this service.
type unreachableProvider struct{ api.DataProvider }

var routeParam = regexp.MustCompile(`\{[^}]+\}`)

// concretePath turns a route pattern into a request path.
func concretePath(route string) string {
	p := routeParam.ReplaceAllStringFunc(route, func(m string) string {
		switch m {
		case "{hash}":
			return mdTxHash
		case "{address}":
			return "0x1111111111111111111111111111111111111111"
		default:
			return "1"
		}
	})
	p = strings.ReplaceAll(p, "/*", "/x")
	if len(p) > 1 {
		p = strings.TrimSuffix(p, "/")
	}
	return p
}

// routes lists every GET route registered on the server.
func routes(t *testing.T, s *Server) []string {
	t.Helper()
	var out []string
	err := chi.Walk(s.router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if method == http.MethodGet {
			out = append(out, route)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func privacyGet(s *Server, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.RemoteAddr = "203.0.113.50:1"
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, req)
	return w
}

// In privacy mode every route that is not in privacyModeAllowed answers 404
// without touching the provider — routes added later included, since the
// list comes from the router — and the agent endpoints stay off even if
// something turned them on.
func TestPrivacyMode_ServesNoChainData(t *testing.T) {
	s := NewServer(unreachableProvider{}, nil, nil, 0, 1_000_000, time.Minute)
	s.SetAgentEndpoints(true)
	if err := s.SetMCPKeyHashes(mcpKeyHash(mcpTestKey)); err != nil {
		t.Fatal(err)
	}
	s.SetPrivacyMode(true)

	denied := 0
	for _, route := range routes(t, s) {
		path := concretePath(route)
		w := privacyGet(s, path)
		if privacyModeAllowed[path] {
			// chain-info answers 503 here (no chain-info service); the rest
			// must work without the indexer.
			want := http.StatusOK
			if path == "/api/v1/chain-info" {
				want = http.StatusServiceUnavailable
			}
			if w.Code != want {
				t.Errorf("%s (%s): status %d, want %d in privacy mode", path, route, w.Code, want)
			}
			continue
		}
		denied++
		if w.Code != http.StatusNotFound {
			t.Errorf("%s (%s): status %d, want 404 in privacy mode", path, route, w.Code)
		}
	}
	// The JSON API, the /llm.md pages and /llms.txt: a walk that found only a
	// handful of routes did not test anything.
	if denied < 40 {
		t.Fatalf("only %d chain-data routes checked; the route walk is broken", denied)
	}

	if s.MCPEnabled() {
		t.Error("MCP enabled in privacy mode")
	}
	ts := httptest.NewServer(s.router)
	defer ts.Close()
	if resp := mcpPost(t, ts.URL, "Bearer "+mcpTestKey); resp.StatusCode != http.StatusNotFound {
		t.Errorf("/mcp with a valid key in privacy mode: status %d, want 404", resp.StatusCode)
	}
}

// Outside privacy mode the same routes are served: the gate is not a blanket
// 404 that would also break the standalone deployment.
func TestPrivacyMode_OffServesChainRoutes(t *testing.T) {
	s := NewServer(&mdProvider{}, nil, nil, 0, 1_000_000, time.Minute)
	for _, path := range []string{"/api/v1/openapi.json", "/api/v1/blocks", "/api/v1/transactions/" + mdTxHash + "/flow"} {
		if w := privacyGet(s, path); w.Code == http.StatusNotFound {
			t.Errorf("%s: 404 outside privacy mode", path)
		}
	}
}

func TestPrivacyModeFromEnv(t *testing.T) {
	cases := []struct {
		env  map[string]string
		want bool
	}{
		{nil, false},
		{map[string]string{"PRIVACY_MODE": "false"}, false},
		{map[string]string{"PRIVACY_MODE": " "}, false},
		{map[string]string{"PRIVACY_MODE": "true"}, true},
		{map[string]string{"PRIVACY_MODE": "1"}, true},
		{map[string]string{"PRIVACY_PROXY_URL": "http://privacy-proxy-backend:8080"}, true},
		{map[string]string{"PRIVACY_MODE": "false", "PRIVACY_PROXY_URL": "http://x"}, true},
	}
	for _, c := range cases {
		if got := PrivacyModeFromEnv(func(k string) string { return c.env[k] }); got != c.want {
			t.Errorf("%v: got %v, want %v", c.env, got, c.want)
		}
	}
}
