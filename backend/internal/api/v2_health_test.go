//go:build privacy

package api

import "testing"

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
