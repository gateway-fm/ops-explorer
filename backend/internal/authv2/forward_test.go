package authv2

import (
	"context"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestForwardClientSendsOnlyTheResolvedClient(t *testing.T) {
	for _, c := range []struct {
		name, resolved string
		want           []string
	}{
		{"resolved IPv4", "203.0.113.7", []string{"203.0.113.7"}},
		{"IPv4-mapped", "::ffff:203.0.113.7", []string{"203.0.113.7"}},
		{"IPv6 with zone", "fe80::1%eth0", []string{"fe80::1"}},
		{"unresolved peer", "pipe", nil},
		{"no ingress", "", nil},
	} {
		out := httptest.NewRequest("GET", "https://ops.test/api/v2/self", nil).WithContext(withClient(context.Background(), c.resolved))
		out.Header.Add("X-Forwarded-For", "198.51.100.9")
		out.Header.Add("X-Forwarded-For", "198.51.100.10")
		ForwardClient(out)
		if got := out.Header.Values("X-Forwarded-For"); !slices.Equal(got, c.want) {
			t.Errorf("%s: X-Forwarded-For = %q, want %q", c.name, got, c.want)
		}
	}
}
