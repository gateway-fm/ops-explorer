//go:build privacy

package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// The V1 /health route reports the V1 chain data source, which the V2 API
// does not have. V2 serves only its own liveness and readiness probes.
func TestV2ServesOnlyItsOwnProbes(t *testing.T) {
	f := newWalletAppFixture(t)
	for path, want := range map[string]int{"/health": 404, "/health/live": 200, "/health/ready": 200} {
		if got := f.call("GET", path, "").Code; got != want {
			t.Errorf("GET %s = %d, want %d", path, got, want)
		}
	}
}

// Orchestrators reach the pod by its own address, so a probe carries the pod's
// host, never the app's public host, and must not wait behind the private
// request slots. The probes skip the app ingress; every other route keeps it.
func TestV2ProbesAnswerOnThePodAddress(t *testing.T) {
	f := newWalletAppFixture(t)
	for path, want := range map[string]int{"/health/live": 200, "/health/ready": 200, "/version": 400, "/api/auth/status": 400} {
		r := f.request("GET", path, nil)
		r.Host = "10.0.0.5:8080"
		w := httptest.NewRecorder()
		f.server.Handler().ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("GET %s with the pod host = %d, want %d", path, w.Code, want)
		}
	}
}

// A probe answers while one client has used up its request budget, and
// readiness follows the session store while liveness does not. An encoded
// probe path is not a probe: it goes through the app ingress.
func TestV2ProbesSkipIngressLimits(t *testing.T) {
	f := newWalletAppFixture(t)
	limited := false
	for i := 0; i < 1000 && !limited; i++ {
		limited = f.call("GET", "/version", "").Code == http.StatusTooManyRequests
	}
	if !limited {
		t.Fatal("the ingress request limit never applied")
	}
	for path, want := range map[string]int{"/health/live": 200, "/health/ready": 200, "/version": http.StatusTooManyRequests} {
		if got := f.call("GET", path, "").Code; got != want {
			t.Errorf("GET %s after the limit = %d, want %d", path, got, want)
		}
	}
	encoded := f.request("GET", "/health%2Flive", nil)
	encoded.Host = "10.0.0.5:8080"
	w := httptest.NewRecorder()
	f.server.Handler().ServeHTTP(w, encoded)
	if w.Code != http.StatusBadRequest {
		t.Errorf("encoded probe path on the pod host = %d, want 400 from the app ingress", w.Code)
	}
	f.server.v2.Close()
	for path, want := range map[string]int{"/health/live": 200, "/health/ready": http.StatusServiceUnavailable} {
		if got := f.call("GET", path, "").Code; got != want {
			t.Errorf("GET %s with the session store closed = %d, want %d", path, got, want)
		}
	}
}
