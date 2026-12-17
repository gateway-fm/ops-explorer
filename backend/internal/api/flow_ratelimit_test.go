package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"explorer/internal/config"
	"explorer/internal/ratelimit"
	"explorer/internal/types"
)

// One /flow call fans out to many reads (the transaction, every page of its
// logs, transfers and internal calls, and a lookup per token and contract), so
// the route has its own per-client limit. These tests drive the real router.

// flowLimitStub serves the flow and the transaction detail page.
type flowLimitStub struct{ flowStub }

func (s *flowLimitStub) GetTransactionWithCategories(context.Context, string) (*types.Transaction, error) {
	return s.tx, nil
}

func newFlowLimitServer(t *testing.T, cfg *ServerConfig) *Server {
	t.Helper()
	to := "0x2222222222222222222222222222222222222222"
	tx := &types.Transaction{Hash: flowTestHash, From: "0x1111111111111111111111111111111111111111", To: &to, Value: "1", Status: 1}
	return New(nil, nil, nil, nil, nil, 0, cfg, nil, nil, &flowLimitStub{flowStub{tx: tx}})
}

// get sends a request through the router from peer, with X-Forwarded-For xff
// when it is not empty (what the frontend's nginx appends).
func get(s *Server, path, peer, xff string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.RemoteAddr = peer
	if xff != "" {
		r.Header.Set("X-Forwarded-For", xff)
	}
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, r)
	return w
}

const (
	flowPath  = "/api/transactions/" + flowTestHash + "/flow"
	nginxPeer = "172.18.0.4:40000" // the frontend's nginx on the Compose network
)

func TestFlowRateLimit(t *testing.T) {
	cfg := func() *ServerConfig { return &ServerConfig{FlowRateLimit: 2, FlowRateLimitWindow: time.Minute} }

	t.Run("under the limit the flow is served", func(t *testing.T) {
		s := newFlowLimitServer(t, cfg())
		for i := 1; i <= 2; i++ {
			w := get(s, flowPath, nginxPeer, "198.51.100.1")
			if w.Code != http.StatusOK {
				t.Fatalf("request %d: %d %s", i, w.Code, w.Body.String())
			}
			if got := w.Header().Get("X-RateLimit-Limit"); got != "2" {
				t.Errorf("request %d: X-RateLimit-Limit %q, want 2", i, got)
			}
		}
	})

	t.Run("over the limit: 429 with Retry-After and an opaque body", func(t *testing.T) {
		s := newFlowLimitServer(t, cfg())
		get(s, flowPath, nginxPeer, "198.51.100.1")
		get(s, flowPath, nginxPeer, "198.51.100.1")
		w := get(s, flowPath, nginxPeer, "198.51.100.1")
		if w.Code != http.StatusTooManyRequests {
			t.Fatalf("third request: %d, want 429", w.Code)
		}
		if secs, err := strconv.Atoi(w.Header().Get("Retry-After")); err != nil || secs < 1 || secs > 60 {
			t.Errorf("Retry-After %q, want whole seconds in [1, 60]", w.Header().Get("Retry-After"))
		}
		body := w.Body.String()
		if strings.TrimSpace(body) != `{"error":"rate limit exceeded"}` {
			t.Errorf("body %q, want the opaque error", body)
		}
		for _, leak := range []string{flowTestHash, "198.51.100.1", "172.18.0.4"} {
			if strings.Contains(body, leak) {
				t.Errorf("body quotes %q", leak)
			}
		}
	})

	t.Run("each client behind the proxy has its own bucket", func(t *testing.T) {
		s := newFlowLimitServer(t, cfg())
		get(s, flowPath, nginxPeer, "198.51.100.1")
		get(s, flowPath, nginxPeer, "198.51.100.1")
		if w := get(s, flowPath, nginxPeer, "198.51.100.2"); w.Code != http.StatusOK {
			t.Fatalf("another client: %d, want 200", w.Code)
		}
	})

	t.Run("a forged X-Forwarded-For entry does not rotate the key", func(t *testing.T) {
		s := newFlowLimitServer(t, cfg())
		// The client prepends its own entry; nginx appends the real address.
		for i, forged := range []string{"1.1.1.1", "1.1.1.2"} {
			if w := get(s, flowPath, nginxPeer, forged+", 198.51.100.1"); w.Code != http.StatusOK {
				t.Fatalf("request %d: %d", i+1, w.Code)
			}
		}
		if w := get(s, flowPath, nginxPeer, "1.1.1.3, 198.51.100.1"); w.Code != http.StatusTooManyRequests {
			t.Fatalf("third request with a new forged entry: %d, want 429", w.Code)
		}
	})

	t.Run("a direct caller from a public address cannot choose its key", func(t *testing.T) {
		s := newFlowLimitServer(t, cfg())
		const public = "203.0.113.50:5555"
		get(s, flowPath, public, "1.1.1.1")
		get(s, flowPath, public, "1.1.1.2")
		if w := get(s, flowPath, public, "1.1.1.3"); w.Code != http.StatusTooManyRequests {
			t.Fatalf("third request with a new X-Forwarded-For: %d, want 429", w.Code)
		}
	})

	t.Run("the /api, /api/v1 and /api/v2 mounts share one bucket", func(t *testing.T) {
		s := newFlowLimitServer(t, cfg())
		get(s, flowPath, nginxPeer, "198.51.100.1")
		get(s, "/api/v1/transactions/"+flowTestHash+"/flow", nginxPeer, "198.51.100.1")
		if w := get(s, "/api/v2/transactions/"+flowTestHash+"/flow", nginxPeer, "198.51.100.1"); w.Code != http.StatusTooManyRequests {
			t.Fatalf("third request on another mount: %d, want 429", w.Code)
		}
	})

	t.Run("other routes are not limited", func(t *testing.T) {
		s := newFlowLimitServer(t, cfg())
		for i := 0; i < 3; i++ {
			get(s, flowPath, nginxPeer, "198.51.100.1")
		}
		for _, path := range []string{
			"/api/transactions/" + flowTestHash,
			"/api/v1/transactions/" + flowTestHash,
			"/api/version",
		} {
			for i := 0; i < 5; i++ {
				w := get(s, path, nginxPeer, "198.51.100.1")
				if w.Code != http.StatusOK {
					t.Fatalf("%s request %d: %d, want 200", path, i+1, w.Code)
				}
				if w.Header().Get("X-RateLimit-Limit") != "" {
					t.Fatalf("%s carries rate-limit headers", path)
				}
			}
		}
	})

	t.Run("configured trusted proxies reach the limiter", func(t *testing.T) {
		key, err := ratelimit.ParseKeyConfig("203.0.113.0/24", "")
		if err != nil {
			t.Fatal(err)
		}
		c := cfg()
		c.RateLimitKey = key
		s := newFlowLimitServer(t, c)
		// A load balancer with a public address, listed as a trusted proxy.
		const lb = "203.0.113.10:443"
		get(s, flowPath, lb, "198.51.100.1")
		get(s, flowPath, lb, "198.51.100.1")
		if w := get(s, flowPath, lb, "198.51.100.2"); w.Code != http.StatusOK {
			t.Fatalf("another client behind the listed proxy: %d, want 200", w.Code)
		}
		if w := get(s, flowPath, lb, "198.51.100.1"); w.Code != http.StatusTooManyRequests {
			t.Fatalf("the first client again: %d, want 429", w.Code)
		}
	})
}

// Built without a limit (zero config), the server applies the default, the
// same one config.Load gives a deployment.
func TestFlowRateLimitDefault(t *testing.T) {
	if defaultFlowRateLimit != config.DefaultFlowRateLimit || defaultFlowRateLimitWindow != config.DefaultFlowRateLimitWindow {
		t.Fatalf("api default %d per %s, config default %d per %s", defaultFlowRateLimit, defaultFlowRateLimitWindow, config.DefaultFlowRateLimit, config.DefaultFlowRateLimitWindow)
	}
	for name, cfg := range map[string]*ServerConfig{"nil config": nil, "zero values": {}} {
		s := newFlowLimitServer(t, cfg)
		w := get(s, flowPath, nginxPeer, "198.51.100.1")
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d", name, w.Code)
		}
		if got, want := w.Header().Get("X-RateLimit-Limit"), strconv.Itoa(config.DefaultFlowRateLimit); got != want {
			t.Errorf("%s: X-RateLimit-Limit %q, want %s", name, got, want)
		}
	}
}
