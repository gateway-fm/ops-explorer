//go:build privacy

package api

import (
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
