package ratelimit

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParseKeyConfig(t *testing.T) {
	t.Run("both empty is the default", func(t *testing.T) {
		k, err := ParseKeyConfig("", "")
		if err != nil {
			t.Fatal(err)
		}
		if len(k.TrustedProxies) != 0 || k.HopsSet || k.HopsIgnored() {
			t.Fatalf("got %+v, want the zero value", k)
		}
	})

	t.Run("proxy list", func(t *testing.T) {
		k, err := ParseKeyConfig(" 10.0.0.0/8 , 192.0.2.1 ", "")
		if err != nil {
			t.Fatal(err)
		}
		if len(k.TrustedProxies) != 2 || k.HopsSet {
			t.Fatalf("got %+v", k)
		}
	})

	t.Run("hop count", func(t *testing.T) {
		for in, want := range map[string]int{"0": 0, "2": 2} {
			k, err := ParseKeyConfig("", in)
			if err != nil {
				t.Fatalf("%q: %v", in, err)
			}
			if !k.HopsSet || k.TrustedHops != want {
				t.Fatalf("%q: got %+v, want %d hops", in, k, want)
			}
		}
	})

	t.Run("hops beside a proxy list are ignored", func(t *testing.T) {
		k, err := ParseKeyConfig("10.0.0.0/8", "2")
		if err != nil {
			t.Fatal(err)
		}
		if !k.HopsIgnored() {
			t.Fatalf("got %+v, want HopsIgnored", k)
		}
	})

	t.Run("invalid values are errors", func(t *testing.T) {
		for _, c := range []struct{ proxies, hops string }{
			{"10.0.0.0/33", ""},
			{"not-an-ip", ""},
			{"", "-1"},
			{"", "one"},
			{"", "1.5"},
			{"", " 1 "},
			{"", " "},
		} {
			if _, err := ParseKeyConfig(c.proxies, c.hops); err == nil {
				t.Errorf("ParseKeyConfig(%q, %q): want an error", c.proxies, c.hops)
			}
		}
	})
}

// keyedSeparately sends two requests from peer, with X-Forwarded-For xffA and
// then xffB, through a limiter of one request per key configured by k, and
// reports whether the second got its own bucket (a different key).
func keyedSeparately(t *testing.T, k KeyConfig, peer string, xffA, xffB string) bool {
	t.Helper()
	rl := New(1, time.Minute)
	k.Apply(rl)
	h := rl.Middleware(tcOKHandler())
	send := func(xff string) int {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = peer
		req.Header.Set("X-Forwarded-For", xff)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	if code := send(xffA); code != http.StatusOK {
		t.Fatalf("first request: %d", code)
	}
	return send(xffB) == http.StatusOK
}

func TestKeyConfigApply(t *testing.T) {
	const publicProxy = "203.0.113.10:443"

	// Default: a public peer is its own key, whatever X-Forwarded-For says.
	if keyedSeparately(t, KeyConfig{}, publicProxy, "198.51.100.1", "198.51.100.2") {
		t.Error("default: a public peer rotated its key through X-Forwarded-For")
	}

	// A proxy list that names the public proxy: the client it appended is the key.
	k, err := ParseKeyConfig("203.0.113.0/24", "")
	if err != nil {
		t.Fatal(err)
	}
	if !keyedSeparately(t, k, publicProxy, "198.51.100.1", "198.51.100.2") {
		t.Error("trusted proxy list: clients behind the proxy share one bucket")
	}

	// An explicit hop count trusts any peer.
	k, err = ParseKeyConfig("", "1")
	if err != nil {
		t.Fatal(err)
	}
	if !keyedSeparately(t, k, publicProxy, "198.51.100.1", "198.51.100.2") {
		t.Error("RATE_LIMIT_TRUSTED_HOPS=1: clients behind the proxy share one bucket")
	}

	// Zero hops: the TCP peer, even from a private address.
	k, err = ParseKeyConfig("", "0")
	if err != nil {
		t.Fatal(err)
	}
	if keyedSeparately(t, k, "10.0.0.5:1234", "198.51.100.1", "198.51.100.2") {
		t.Error("RATE_LIMIT_TRUSTED_HOPS=0: X-Forwarded-For chose the key")
	}
}

// The startup log line names the key rule; the text is the public API's.
func TestKeyConfigString(t *testing.T) {
	for _, c := range []struct{ proxies, hops, want string }{
		{"", "", "X-Forwarded-For, one hop, from loopback/private/shared-address peers"},
		{"10.0.0.0/8", "", "X-Forwarded-For from RATE_LIMIT_TRUSTED_PROXIES"},
		{"10.0.0.0/8", "2", "X-Forwarded-For from RATE_LIMIT_TRUSTED_PROXIES"},
		{"", "0", "TCP peer"},
		{"", "2", "X-Forwarded-For, RATE_LIMIT_TRUSTED_HOPS from the right"},
	} {
		k, err := ParseKeyConfig(c.proxies, c.hops)
		if err != nil {
			t.Fatal(err)
		}
		if got := k.String(); got != c.want {
			t.Errorf("(%q, %q): %q, want %q", c.proxies, c.hops, got, c.want)
		}
	}
}

// The startup line names the rule in effect; only the default warns, and it
// tells the operator to list a CDN or load balancer in RATE_LIMIT_TRUSTED_PROXIES.
func TestKeyConfigStartupNote(t *testing.T) {
	for _, c := range []struct {
		proxies, hops string
		wantMsg       string
		wantWarn      bool
		wantAttr      string
	}{
		{"", "", "default one-hop rule in effect", true, ""},
		{"10.0.0.0/8, 203.0.113.7", "", "configured RATE_LIMIT_TRUSTED_PROXIES list in effect", false, "10.0.0.0/8,203.0.113.7/32"},
		{"", "2", "configured RATE_LIMIT_TRUSTED_HOPS in effect", false, "2"},
	} {
		k, err := ParseKeyConfig(c.proxies, c.hops)
		if err != nil {
			t.Fatal(err)
		}
		msg, warn, attrs := k.StartupNote("api")
		if !strings.Contains(msg, c.wantMsg) || warn != c.wantWarn {
			t.Errorf("(%q, %q): %q warn=%v, want %q warn=%v", c.proxies, c.hops, msg, warn, c.wantMsg, c.wantWarn)
		}
		if c.wantWarn && !strings.Contains(msg, "RATE_LIMIT_TRUSTED_PROXIES") {
			t.Errorf("default note does not name RATE_LIMIT_TRUSTED_PROXIES: %q", msg)
		}
		if c.wantAttr != "" && fmt.Sprint(attrs[len(attrs)-1]) != c.wantAttr {
			t.Errorf("(%q, %q): attrs %v, want last %q", c.proxies, c.hops, attrs, c.wantAttr)
		}
	}
}
