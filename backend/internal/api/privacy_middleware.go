package api

import (
	"bufio"
	"errors"
	"net"
	"net/http"
	"strings"
)

// addressPrivacyMiddleware is a no-op pass-through. Address-level privacy
// filtering is handled by the ProxyDataProvider — all data requests go through
// the privacy-proxy which applies per-user visibility. The check-address
// endpoint was removed (PR #97) as it was superseded by inlined addressMetadata.
func (s *Server) addressPrivacyMiddleware(next http.Handler) http.Handler {
	return next
}

// privacyCacheControl is the caching policy of every /api response in privacy
// mode. In privacy mode each response is scoped to the viewer — their session
// cookie, or the View-as token — so no browser cache, CDN or reverse proxy may
// store it: OPS is the privacy perimeter and the explorer must not let
// per-viewer chain data be kept outside it.
const privacyCacheControl = "private, no-store"

// privacyVary names the request headers a privacy-mode response depends on.
// With no-store nothing should be cached at all; Vary keeps a cache that
// ignores no-store from serving one viewer's response to another.
var privacyVary = []string{"Cookie", ImpersonateHeader}

// privacyNoStore applies privacyCacheControl and privacyVary to every /api
// response, errors included. The headers are set before the request is
// handled (a handler that writes nothing still sends them) and enforced again
// when the response is written, so a handler that sets its own Cache-Control
// cannot widen it. Mounted first on the router in privacy mode only (see
// setupRoutes), so it also covers responses written by other middlewares
// (CORS preflight, CSRF, View-as, timeouts, recovered panics) and by chi's
// not-found / method-not-allowed handlers.
func privacyNoStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api" && !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		applyPrivacyCacheHeaders(w.Header())
		next.ServeHTTP(&noStoreWriter{ResponseWriter: w}, r)
	})
}

// noStoreWriter sets the privacy caching headers just before the status line
// is written. Hijacker and Flusher are forwarded, and Unwrap lets
// http.ResponseController reach the underlying writer.
type noStoreWriter struct {
	http.ResponseWriter
	wroteHeader bool
}

func (w *noStoreWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		applyPrivacyCacheHeaders(w.ResponseWriter.Header())
		// Other 1xx responses are informational; the final status still
		// follows. 101 is final, as net/http treats it.
		w.wroteHeader = code >= 200 || code == http.StatusSwitchingProtocols
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *noStoreWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

func (w *noStoreWriter) Flush() {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *noStoreWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("api: underlying ResponseWriter does not implement http.Hijacker")
	}
	return h.Hijack()
}

func (w *noStoreWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func applyPrivacyCacheHeaders(h http.Header) {
	h.Set("Cache-Control", privacyCacheControl)
	present := map[string]bool{}
	for _, v := range h.Values("Vary") {
		for _, field := range strings.Split(v, ",") {
			present[strings.ToLower(strings.TrimSpace(field))] = true
		}
	}
	for _, field := range privacyVary {
		if !present[strings.ToLower(field)] {
			h.Add("Vary", field)
		}
	}
}
