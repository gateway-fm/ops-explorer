package api

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"explorer/internal/auth"
	"explorer/internal/privacy"

	"github.com/go-chi/chi/v5"
)

// In privacy mode every /api response is scoped to the viewer (their session
// cookie, or the View-as token). None of it may be stored by a browser cache,
// a CDN or a reverse proxy: OPS is the privacy perimeter and the explorer must
// not let per-viewer chain data be kept outside it.

const testOrigin = "https://explorer.example"

// noStoreUpstream answers every privacy-proxy / SSO call with an empty JSON
// object, so the walk below reaches success paths, not-found paths and
// decode-error paths without leaving the test process.
func noStoreUpstream(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// newPrivacyModeServer wires the server the way cmd/api does in privacy mode:
// privacy client, SSO client and the proxy data provider all point at the
// privacy proxy, and View-as is enabled.
func newPrivacyModeServer(t *testing.T) *Server {
	t.Helper()
	upstream := noStoreUpstream(t)
	cfg := &ServerConfig{PrivacyMode: true, CORSAllowedOrigins: []string{testOrigin}}
	sso := auth.NewSSOClient(upstream, "", "explorer", "", testOrigin+"/api/auth/callback")
	return New(nil, nil, nil, nil, nil, 0, cfg, privacy.NewClient(upstream), sso, NewProxyDataProvider(upstream))
}

var noStoreRouteParam = regexp.MustCompile(`\{[^}]+\}`)

// noStorePath turns a route pattern into a request path.
func noStorePath(route string) string {
	p := noStoreRouteParam.ReplaceAllStringFunc(route, func(m string) string {
		switch m {
		case "{hash}":
			return "0x" + strings.Repeat("ab", 32)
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

func assertNoStore(t *testing.T, label string, w *httptest.ResponseRecorder) {
	t.Helper()
	assertNoStoreHeaders(t, label, w.Code, w.Header())
}

func assertNoStoreHeaders(t *testing.T, label string, status int, h http.Header) {
	t.Helper()
	if got := h.Values("Cache-Control"); len(got) != 1 || got[0] != "private, no-store" {
		t.Errorf("%s (status %d): Cache-Control = %q, want exactly \"private, no-store\"", label, status, got)
	}
	vary := map[string]bool{}
	for _, v := range h.Values("Vary") {
		for _, field := range strings.Split(v, ",") {
			vary[strings.ToLower(strings.TrimSpace(field))] = true
		}
	}
	for _, want := range []string{"cookie", strings.ToLower(ImpersonateHeader)} {
		if !vary[want] {
			t.Errorf("%s (status %d): Vary = %q, missing %s", label, status, h.Values("Vary"), want)
		}
	}
}

func serve(s *Server, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, r)
	return w
}

// Every GET route the privacy-mode server registers under /api answers
// "private, no-store", whatever its status. The list comes from the router,
// so a route added later is covered without editing this test.
func TestPrivacyMode_EveryAPIResponseIsNoStore(t *testing.T) {
	s := newPrivacyModeServer(t)

	var routes []string
	err := chi.Walk(s.router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if method == http.MethodGet && (route == "/api" || strings.HasPrefix(route, "/api/")) {
			routes = append(routes, route)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	statuses := map[int]int{}
	for _, route := range routes {
		path := noStorePath(route)
		w := serve(s, httptest.NewRequest(http.MethodGet, path, nil))
		statuses[w.Code]++
		assertNoStore(t, "GET "+path+" ("+route+")", w)
	}

	t.Logf("walked %d /api GET routes; statuses %v", len(routes), statuses)
	// /api, /api/v1 and /api/v2 each carry the chain-data routes, plus the
	// auth, View-as, disclosure and eth-link routes: a walk that found only a
	// handful did not test anything.
	if len(routes) < 90 {
		t.Fatalf("only %d /api GET routes walked; the route walk is broken", len(routes))
	}
	ok, failed := 0, 0
	for code, n := range statuses {
		if code < 400 {
			ok += n
		} else {
			failed += n
		}
	}
	if ok == 0 || failed == 0 {
		t.Fatalf("walk reached only one kind of response (statuses %v); both success and error responses must be covered", statuses)
	}
}

// Responses that never reach a route handler are covered too: unknown paths,
// wrong methods, CORS preflights, the CSRF guard and the View-as middleware.
func TestPrivacyMode_NoStoreCoversErrorsOutsideHandlers(t *testing.T) {
	s := newPrivacyModeServer(t)

	preflight := httptest.NewRequest(http.MethodOptions, "/api/transactions", nil)
	preflight.Header.Set("Origin", testOrigin)
	preflight.Header.Set("Access-Control-Request-Method", http.MethodGet)

	badViewAs := httptest.NewRequest(http.MethodGet, "/api/transactions", nil)
	badViewAs.Header.Set(ImpersonateHeader, "not-a-session")

	crossSiteLogout := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	crossSiteLogout.Header.Set("Origin", "https://evil.example")

	cases := []struct {
		name       string
		req        *http.Request
		wantStatus int
	}{
		{"unknown path", httptest.NewRequest(http.MethodGet, "/api/does-not-exist", nil), http.StatusNotFound},
		{"wrong method", httptest.NewRequest(http.MethodPut, "/api/transactions", nil), http.StatusMethodNotAllowed},
		{"cors preflight", preflight, 0},
		{"unknown View-as token", badViewAs, http.StatusUnauthorized},
		{"cross-site logout", crossSiteLogout, http.StatusForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := serve(s, c.req)
			if c.wantStatus != 0 && w.Code != c.wantStatus {
				t.Fatalf("status = %d, want %d", w.Code, c.wantStatus)
			}
			assertNoStore(t, c.req.Method+" "+c.req.URL.Path, w)
		})
	}
}

// A handler that sets its own caching policy cannot widen it in privacy mode:
// the header is enforced when the response is written, not only before the
// handler runs. A handler that writes nothing still gets it.
func TestPrivacyNoStore_OverridesHandlerCachePolicy(t *testing.T) {
	r := chi.NewRouter()
	r.Use(privacyNoStore)
	r.Get("/api/explicit", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=300")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("svg"))
	})
	r.Get("/api/implicit", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=300")
		_, _ = w.Write([]byte("svg"))
	})
	// Writes nothing: net/http then sends an implicit 200 itself.
	r.Get("/api/silent", func(http.ResponseWriter, *http.Request) {})
	ts := httptest.NewServer(r)
	defer ts.Close()
	for _, path := range []string{"/api/explicit", "/api/implicit", "/api/silent"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		assertNoStoreHeaders(t, path, resp.StatusCode, resp.Header)
	}
}

// Standalone mode serves public chain data and keeps its existing behaviour:
// no blanket no-store.
func TestStandaloneMode_APIResponsesKeepDefaultCaching(t *testing.T) {
	s := New(nil, nil, nil, nil, nil, 0, &ServerConfig{}, nil, nil, nil)
	w := serve(s, httptest.NewRequest(http.MethodGet, "/api/version", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if got := w.Header().Get("Cache-Control"); got != "" {
		t.Errorf("standalone Cache-Control = %q, want none", got)
	}
	for _, v := range w.Header().Values("Vary") {
		if strings.Contains(strings.ToLower(v), "cookie") {
			t.Errorf("standalone Vary = %q, want no Cookie", v)
		}
	}
}
