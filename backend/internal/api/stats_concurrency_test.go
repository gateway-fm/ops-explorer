package api

// Contract: in privacy mode handleGetStats asks the privacy proxy for stats and
// the node (RPC) for public chain facts at the same time, under one safety cap,
// so the worst case is the cap, not twice the cap. Slow answers within the cap
// are used.
//
// The provider below answers only once the RPC server has seen eth_blockNumber.
// If the handler called RPC after the provider returned, the provider would
// wait for its own deadline and the proxy's counts would be lost.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"explorer/internal/rpc"
	"explorer/internal/types"
)

type statsAfterRPCProvider struct {
	DataProvider
	rpcSeen <-chan struct{}
	stats   *types.ChainStats
}

func (p *statsAfterRPCProvider) GetChainStats(ctx context.Context) (*types.ChainStats, error) {
	select {
	case <-p.rpcSeen:
		return p.stats, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestHandleGetStats_PrivacyQueriesProxyAndRPCConcurrently(t *testing.T) {
	rpcSeen := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env struct {
			ID     uint64 `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&env)
		w.Header().Set("Content-Type", "application/json")
		id := itoaU(env.ID)
		if env.Method != "eth_blockNumber" {
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":`+id+`,"error":{"code":-32601,"message":"method not found"}}`)
			return
		}
		once.Do(func() { close(rpcSeen) })
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":`+id+`,"result":"0x1"}`)
	}))
	t.Cleanup(srv.Close)
	rpcClient, err := rpc.New(srv.URL)
	if err != nil {
		t.Fatalf("rpc.New: %v", err)
	}

	s := &Server{
		provider: &statsAfterRPCProvider{rpcSeen: rpcSeen, stats: &types.ChainStats{
			TotalTransactions: 100, TotalAddresses: 20, Unavailable: []string{"totalBlocks", "avgBlockTime"},
		}},
		privacyClient: hpFakePrivacyClient(t),
		rpc:           rpcClient,
	}
	w := httptest.NewRecorder()
	s.handleGetStats(w, httptest.NewRequest(http.MethodGet, "/api/stats", nil))
	var stats types.ChainStats
	if err := json.Unmarshal(w.Body.Bytes(), &stats); err != nil {
		t.Fatal(err)
	}
	if stats.TotalTransactions != 100 || stats.TotalAddresses != 20 {
		t.Fatalf("proxy counts lost (RPC was not queried concurrently): %s", w.Body)
	}
	if stats.TotalBlocks != 2 {
		t.Errorf("TotalBlocks = %d, want 2 from RPC (latest 0x1 + 1)", stats.TotalBlocks)
	}
}

// statsTestTimeout replaces the safety cap in tests with stuck calls, so they
// finish quickly. statsTimeoutMargin is the scheduling slack allowed on top of
// it; it is smaller than the cap, so a handler that waited for the proxy and the
// node one after the other (twice the cap) fails.
const (
	statsTestTimeout   = 300 * time.Millisecond
	statsTimeoutMargin = 150 * time.Millisecond
)

// shortenStatsTimeout sets the stats safety cap to statsTestTimeout for one test.
func shortenStatsTimeout(t *testing.T) {
	t.Helper()
	saved := statsTimeout
	statsTimeout = statsTestTimeout
	t.Cleanup(func() { statsTimeout = saved })
}

// slowStatsProvider answers correctly, but only after delay.
type slowStatsProvider struct {
	DataProvider
	delay time.Duration
	stats *types.ChainStats
}

func (p *slowStatsProvider) GetChainStats(ctx context.Context) (*types.ChainStats, error) {
	select {
	case <-time.After(p.delay):
		return p.stats, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// A proxy that is slow but answers (a large chain on modest hardware) is
// waited for: its counts are shown, not replaced by "unavailable".
func TestHandleGetStats_PrivacyWaitsForASlowProxy(t *testing.T) {
	s := &Server{
		provider: &slowStatsProvider{delay: time.Second, stats: &types.ChainStats{
			TotalTransactions: 100, TotalAddresses: 20, Unavailable: []string{"totalBlocks", "avgBlockTime"},
		}},
		privacyClient: hpFakePrivacyClient(t),
	}
	w := httptest.NewRecorder()
	s.handleGetStats(w, httptest.NewRequest(http.MethodGet, "/api/stats", nil))
	var stats types.ChainStats
	if err := json.Unmarshal(w.Body.Bytes(), &stats); err != nil {
		t.Fatal(err)
	}
	if stats.TotalTransactions != 100 || stats.TotalAddresses != 20 {
		t.Fatalf("slow proxy answer was dropped: %s", w.Body)
	}
	if slices.Contains(stats.Unavailable, "totalTransactions") {
		t.Fatalf("totalTransactions reported unavailable for a slow but working proxy: %s", w.Body)
	}
}

// The cap is a safety net against hung calls, not a performance target, and it
// must stay above the privacy proxy's own stats cap (5 s), so the proxy
// answers before the explorer gives up on it.
func TestStatsTimeoutIsASafetyNetAboveTheProxyCap(t *testing.T) {
	if statsTimeout <= 5*time.Second {
		t.Fatalf("statsTimeout = %v, want more than the proxy's 5 s cap", statsTimeout)
	}
}

// stuckStatsProvider never answers on its own: it returns only when the
// handler's deadline cancels the call (or the test ends).
type stuckStatsProvider struct {
	DataProvider
	release <-chan struct{}
}

func (p *stuckStatsProvider) GetChainStats(ctx context.Context) (*types.ChainStats, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.release:
		return nil, errors.New("test ended")
	}
}

// stuckRPCClient is a node whose JSON-RPC calls return only when the client
// gives up (or the test ends).
func stuckRPCClient(t *testing.T) *rpc.Client {
	t.Helper()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	// Cleanups run last-registered first: release stuck handlers, then close.
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	c, err := rpc.New(srv.URL)
	if err != nil {
		t.Fatalf("rpc.New: %v", err)
	}
	return c
}

// testRelease returns a channel closed when the test ends, so a stuck
// provider call never outlives it.
func testRelease(t *testing.T) <-chan struct{} {
	t.Helper()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	return release
}

// getStatsBounded calls handleGetStats and fails the test if it does not
// return within the safety cap plus margin.
func getStatsBounded(t *testing.T, s *Server) (types.ChainStats, *httptest.ResponseRecorder) {
	t.Helper()
	w := httptest.NewRecorder()
	done := make(chan struct{})
	start := time.Now()
	go func() {
		defer close(done)
		s.handleGetStats(w, httptest.NewRequest(http.MethodGet, "/api/stats", nil))
	}()
	limit := statsTimeout + statsTimeoutMargin
	select {
	case <-done:
	case <-time.After(limit + time.Second):
		t.Fatalf("handleGetStats still running after %v: a stuck call has no deadline", limit+time.Second)
	}
	if elapsed := time.Since(start); elapsed > limit {
		t.Fatalf("handleGetStats took %v, want at most %v (one cap, not proxy + RPC)", elapsed, limit)
	}
	var stats types.ChainStats
	if err := json.Unmarshal(w.Body.Bytes(), &stats); err != nil {
		t.Fatalf("decode %q: %v", w.Body, err)
	}
	return stats, w
}

func TestHandleGetStats_PrivacyStuckCallsHitTheirDeadlines(t *testing.T) {
	answeringNode := func(t *testing.T) *rpc.Client {
		// latest 0x65 (101): totalBlocks 102, average (2200-1000)/100 = 12 s.
		return hpRPCClient(t, "0x65", map[string]string{"0x65": "0x" + toHexU(2200), "0x1": "0x" + toHexU(1000)}, false)
	}
	answeringProxy := func() DataProvider {
		return &hpStub{chainStats: &types.ChainStats{
			TotalTransactions: 100, TotalAddresses: 20, Unavailable: []string{"totalBlocks", "avgBlockTime"},
		}}
	}
	tests := []struct {
		name             string
		provider         func(release <-chan struct{}) DataProvider
		node             func(t *testing.T) *rpc.Client
		wantUnavailable  []string
		wantTransactions int64
		wantBlocks       int64
		wantAverage      float64
	}{
		{
			name:     "stuck proxy",
			provider: func(release <-chan struct{}) DataProvider { return &stuckStatsProvider{release: release} },
			node:     answeringNode,
			// The proxy's per-viewer counts are lost; the node's public facts are not.
			wantUnavailable: []string{"totalTransactions", "totalAddresses", "totalTokens"},
			wantBlocks:      102,
			wantAverage:     12,
		},
		{
			name:     "stuck node",
			provider: func(<-chan struct{}) DataProvider { return answeringProxy() },
			node:     stuckRPCClient,
			// The node's public facts stay unavailable; the proxy's counts are kept.
			wantUnavailable:  []string{"totalBlocks", "avgBlockTime", "totalTokens"},
			wantTransactions: 100,
		},
		{
			name:            "stuck proxy and node",
			provider:        func(release <-chan struct{}) DataProvider { return &stuckStatsProvider{release: release} },
			node:            stuckRPCClient,
			wantUnavailable: []string{"totalBlocks", "totalTransactions", "totalAddresses", "totalTokens", "avgBlockTime"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			shortenStatsTimeout(t)
			release := testRelease(t)
			s := &Server{
				provider:      tt.provider(release),
				privacyClient: hpFakePrivacyClient(t),
				rpc:           tt.node(t),
			}
			stats, w := getStatsBounded(t, s)
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", w.Code)
			}
			if got := w.Header().Get("Cache-Control"); got != "private, no-store" {
				t.Errorf("Cache-Control = %q, want private, no-store", got)
			}
			if !stats.PrivacyEnabled {
				t.Error("privacyEnabled = false, want true")
			}
			if !slices.Equal(stats.Unavailable, tt.wantUnavailable) {
				t.Errorf("unavailable = %v, want %v", stats.Unavailable, tt.wantUnavailable)
			}
			if stats.TotalTransactions != tt.wantTransactions || stats.TotalBlocks != tt.wantBlocks || stats.AvgBlockTime != tt.wantAverage {
				t.Errorf("values: totalTransactions=%d totalBlocks=%d avgBlockTime=%v, want %d %d %v",
					stats.TotalTransactions, stats.TotalBlocks, stats.AvgBlockTime,
					tt.wantTransactions, tt.wantBlocks, tt.wantAverage)
			}
		})
	}
}
