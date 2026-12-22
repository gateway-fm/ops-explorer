package log

import (
	"bufio"
	"errors"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// RedactHTTPPaths controls whether HTTPMiddleware masks on-chain identifiers in
// the logged request path. It must be enabled in privacy mode (set from
// cmd/api/main.go: log.RedactHTTPPaths = cfg.PrivacyProxyURL != "") so access
// logs cannot correlate an authenticated DID with the addresses/grants it
// viewed (PROD_READINESS_AUDIT §P-3). Standalone keeps it false: that data is
// public and full paths aid debugging.
var RedactHTTPPaths bool

// hexIdentifier matches a 0x-prefixed hex run long enough to be an on-chain
// identifier (address = 40 hex chars, tx hash = 64). The {6,} floor avoids
// masking short hex like "0x0" while still catching any real address/hash.
var hexIdentifier = regexp.MustCompile(`(?i)0x[0-9a-f]{6,}`)

const redactedSegment = "[redacted]"

// RedactIdentifiers masks every on-chain identifier (address or hash) in s the same
// way privacy-mode access logs do. Use it on text that reaches a log line from a
// request path, e.g. an upstream error that quotes the URL (PROD_READINESS_AUDIT §P-3).
func RedactIdentifiers(s string) string {
	return hexIdentifier.ReplaceAllString(s, redactedSegment)
}

// redactPath masks privacy-sensitive identifiers in a request path so that
// privacy-mode access logs cannot correlate an authenticated DID with the real
// addresses / grants it viewed (PROD_READINESS_AUDIT §P-3). It masks:
//
//   - any 0x-hex run of >= 6 hex digits (covers both addresses and tx hashes),
//     wherever it appears in the path; and
//   - the two opaque segments immediately following a "/grant/" segment,
//     regardless of their textual format (grant/address IDs are UUIDs today but
//     are equally sensitive in any format);
//   - the address alias in /grant/{grant}/resolve/{alias}; and
//   - the case ID in /disclosure/cases/{case}.
//
// Query strings are not handled here because HTTPMiddleware logs r.URL.Path
// (path only), so no query parameters reach the log line.
func redactPath(path string) string {
	// Mask the two segments after /grant/ first (positional redaction), then
	// run the hex-identifier mask over what remains.
	segs := strings.Split(path, "/")
	for i := 0; i+1 < len(segs); i++ {
		if segs[i+1] == "" {
			continue
		}
		if segs[i] == "cases" && i > 0 && segs[i-1] == "disclosure" || segs[i] == "resolve" && i > 1 && segs[i-2] == "grant" {
			segs[i+1] = redactedSegment
		}
	}
	for i := 0; i < len(segs); i++ {
		if segs[i] != "grant" {
			continue
		}
		// Redact the next up-to-two non-empty segments (grantId, addressId).
		// We redact whatever occupies those positions even if a trailing
		// sub-resource like "activity" follows, so single-id grant routes
		// still mask both positions deterministically.
		for n, j := 0, i+1; j < len(segs) && n < 2; j++ {
			if segs[j] == "" {
				continue
			}
			segs[j] = redactedSegment
			n++
		}
	}
	out := strings.Join(segs, "/")
	return hexIdentifier.ReplaceAllString(out, redactedSegment)
}

// HTTPMiddleware records completed requests using the configured V1 path
// redaction policy.
func HTTPMiddleware(next http.Handler) http.Handler {
	return logRequests(next, false)
}

// RouteHTTPMiddleware records only registered route patterns. Paths to which
// routing never dispatched are classified as unmatched.
func RouteHTTPMiddleware(next http.Handler) http.Handler {
	return logRequests(next, true)
}

func logRequests(next http.Handler, patternsOnly bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &responseRecorder{ResponseWriter: w, status: http.StatusOK}
		start := time.Now()
		next.ServeHTTP(rec, r)
		path := r.URL.Path
		if patternsOnly {
			path = "unmatched"
			if route := chi.RouteContext(r.Context()); route != nil && route.RoutePattern() != "" {
				path = route.RoutePattern()
			}
		} else if RedactHTTPPaths {
			path = redactPath(path)
		}
		Info("http request",
			"method", r.Method,
			"path", path,
			"status", rec.status,
			"bytes", rec.bytes,
			"duration", time.Since(start),
			"remote", r.RemoteAddr,
		)
	})
}

// responseRecorder is a thin http.ResponseWriter wrapper that captures the
// status code and number of bytes written. Hijacker and Flusher are forwarded
// so websocket upgrades and SSE streams keep working through the middleware.
type responseRecorder struct {
	http.ResponseWriter
	status      int
	bytes       int
	wroteHeader bool
}

// Unwrap preserves real socket deadline control through access logging. The
// private V2 response gate itself intentionally has no Unwrap method.
func (r *responseRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (r *responseRecorder) WriteHeader(code int) {
	if r.wroteHeader {
		return
	}
	r.status = code
	r.wroteHeader = true
	r.ResponseWriter.WriteHeader(code)
}

func (r *responseRecorder) Write(b []byte) (int, error) {
	r.wroteHeader = true
	n, err := r.ResponseWriter.Write(b)
	r.bytes += n
	return n, err
}

func (r *responseRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := r.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("log: underlying ResponseWriter does not implement http.Hijacker")
	}
	return h.Hijack()
}

func (r *responseRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
