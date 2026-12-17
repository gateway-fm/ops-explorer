package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// In privacy mode, a read the Open Privacy Suite rejects as invalid (400) is
// the caller's error here too: the explorer answers 400, not 500. A suite
// failure (5xx) stays a 500. Neither answer carries the suite's error text.
func TestPrivacyModeOPSStatusIsPassedThrough(t *testing.T) {
	cases := []struct {
		name   string
		opsSts int
		want   int
	}{
		{"suite rejects the query", http.StatusBadRequest, http.StatusBadRequest},
		{"suite fails", http.StatusInternalServerError, http.StatusInternalServerError},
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
			s := &Server{provider: NewProxyDataProvider(ops.URL)}
			w := httptest.NewRecorder()
			s.handleGetLogs(w, httptest.NewRequest(http.MethodGet, "/api/logs", nil))
			if w.Code != c.want {
				t.Fatalf("status %d, want %d (body %q)", w.Code, c.want, w.Body.String())
			}
			if strings.Contains(w.Body.String(), "suite detail") {
				t.Fatalf("the suite's error text reached the client: %q", w.Body.String())
			}
		})
	}
}
