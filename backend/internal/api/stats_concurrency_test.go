package api

// Contract: in privacy mode handleGetStats asks the privacy proxy for stats and
// the node (RPC) for public chain facts at the same time, so the worst case is
// the slower of the two budgets, not their sum.
//
// The provider below answers only once the RPC server has seen eth_blockNumber.
// If the handler called RPC after the provider returned, the provider would
// wait for its own deadline and the proxy's counts would be lost.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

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
