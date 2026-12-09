package publicapi

// Contract: GET /api/v1/stats follows the explorer API's ChainStats contract.
// A value the source cannot provide is listed in `unavailable` and carries a
// zero placeholder; a failed source marks every value unavailable instead of
// returning zeros that read as real counts.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"

	"explorer/internal/types"
)

type tcStatsProvider struct {
	tcProvider
	stats *types.ChainStats
	err   error
}

func (p *tcStatsProvider) GetChainStats(context.Context) (*types.ChainStats, error) {
	return p.stats, p.err
}

func tcGetStats(t *testing.T, p *tcStatsProvider, remote string) types.ChainStats {
	t.Helper()
	w := tcReq(tcServer(p), "/api/v1/stats", remote)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200 (body=%s)", w.Code, w.Body.String())
	}
	var stats types.ChainStats
	if err := json.Unmarshal(w.Body.Bytes(), &stats); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return stats
}

func TestHandleGetStats_SourceErrorMarksEverythingUnavailable(t *testing.T) {
	stats := tcGetStats(t, &tcStatsProvider{err: errors.New("indexer down")}, "203.0.113.90:1")
	want := []string{"totalBlocks", "totalTransactions", "totalAddresses", "totalTokens", "avgBlockTime"}
	if !slices.Equal(stats.Unavailable, want) {
		t.Fatalf("unavailable = %v, want %v", stats.Unavailable, want)
	}
	if stats.TotalBlocks != 0 || stats.TotalTransactions != 0 || stats.TotalAddresses != 0 ||
		stats.TotalTokens != 0 || stats.AvgBlockTime != 0 {
		t.Errorf("placeholders must be zero: %+v", stats)
	}
}

func TestHandleGetStats_PassesPartialAvailabilityThrough(t *testing.T) {
	upstream := &types.ChainStats{
		TotalBlocks: 9, TotalTransactions: 40, TotalAddresses: 6, TotalTokens: 3, AvgBlockTime: 2,
		Unavailable: []string{"totalTokens"},
	}
	stats := tcGetStats(t, &tcStatsProvider{stats: upstream}, "203.0.113.91:1")
	if !slices.Equal(stats.Unavailable, []string{"totalTokens"}) {
		t.Fatalf("unavailable = %v, want [totalTokens]", stats.Unavailable)
	}
	if stats.TotalTokens != 0 {
		t.Errorf("totalTokens = %d, want a zero placeholder for an unavailable value", stats.TotalTokens)
	}
	if stats.TotalBlocks != 9 || stats.TotalTransactions != 40 || stats.TotalAddresses != 6 || stats.AvgBlockTime != 2 {
		t.Errorf("available values must pass through: %+v", stats)
	}
	if upstream.TotalTokens != 3 {
		t.Errorf("handler mutated the provider's (possibly cached) stats: %+v", upstream)
	}
}
