package api

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"explorer/pkg/log"
)

// In privacy mode, a read the Open Privacy Suite rejects as invalid (400) is
// the caller's error here too: the explorer answers 400, not 500. A suite
// failure (5xx) stays a 500. Neither answer carries the suite's error text;
// both log it server-side, without the suite's address.
func TestPrivacyModeOPSStatusIsPassedThrough(t *testing.T) {
	cases := []struct {
		name     string
		opsSts   int
		want     int
		wantBody string
	}{
		{"suite rejects the query", http.StatusBadRequest, http.StatusBadRequest, "invalid logs query"},
		{"suite fails", http.StatusInternalServerError, http.StatusInternalServerError, "internal error"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ops := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/explorer/logs" {
					t.Errorf("unexpected read %s", r.URL.Path)
				}
				http.Error(w, `{"error":"suite detail"}`, c.opsSts)
			}))
			defer ops.Close()
			var logged bytes.Buffer
			prev := log.Default()
			log.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
			t.Cleanup(func() { log.SetDefault(prev) })
			s := &Server{provider: NewProxyDataProvider(ops.URL)}
			w := httptest.NewRecorder()
			s.handleGetLogs(w, httptest.NewRequest(http.MethodGet, "/api/logs", nil))
			if w.Code != c.want {
				t.Fatalf("status %d, want %d (body %q)", w.Code, c.want, w.Body.String())
			}
			if got := strings.TrimSpace(w.Body.String()); got != c.wantBody {
				t.Fatalf("response body %q, want %q", got, c.wantBody)
			}
			if !strings.Contains(logged.String(), "suite detail") {
				t.Fatalf("the suite's error text was not logged: %q", logged.String())
			}
			if strings.Contains(logged.String(), strings.TrimPrefix(ops.URL, "http://")) {
				t.Fatalf("the log carries the suite's address: %q", logged.String())
			}
		})
	}
}

func TestPrivacyModeOPSTransactionLogs400IsOpaque(t *testing.T) {
	const hash = "0x" + "1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef"
	ops := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if want := "/api/v1/explorer/transactions/" + hash + "/logs"; r.URL.Path != want {
			t.Errorf("upstream path %q, want %q", r.URL.Path, want)
		}
		http.Error(w, "suite detail", http.StatusBadRequest)
	}))
	t.Cleanup(ops.Close)

	s := &Server{provider: NewProxyDataProvider(ops.URL)}
	w := httptest.NewRecorder()
	s.handleGetTransactionLogs(w, hpChiReq(http.MethodGet, "/api/transactions/"+hash+"/logs", map[string]string{"hash": hash}))
	if got := strings.TrimSpace(w.Body.String()); w.Code != http.StatusBadRequest || got != "invalid request" {
		t.Fatalf("got status %d and body %q, want 400 with a fixed message", w.Code, got)
	}
}
