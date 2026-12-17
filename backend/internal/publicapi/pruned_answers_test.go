package publicapi

// RD-1718: the public API answers pruned history without a 500 and never sends
// a source's error text; the Markdown block page says a pruned block is gone
// (404) instead of "Temporarily unavailable" (503).

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"explorer/internal/api"
	"explorer/internal/types"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var paPruned = fmt.Errorf("%w: history pruned before block 2560", types.ErrHistoryPruned)

var paLeak = status.Error(codes.Unavailable, "dial tcp 10.0.0.7:50051: connection refused")

type paProvider struct {
	api.DataProvider
	listErr  error
	blockErr error
	txErr    error
}

func (p *paProvider) GetTransactionsByAddress(context.Context, string, int, string, *uint64) ([]types.Transaction, string, error) {
	return nil, "", p.listErr
}
func (p *paProvider) GetTransfersByAddress(context.Context, string, int, string, *uint64) ([]types.TokenTransfer, string, error) {
	return nil, "", p.listErr
}
func (p *paProvider) GetBlock(context.Context, uint64) (*types.Block, error) { return nil, p.blockErr }
func (p *paProvider) GetBlockByHash(context.Context, string) (*types.Block, error) {
	return nil, p.blockErr
}
func (p *paProvider) GetTransactionWithCategories(context.Context, string) (*types.Transaction, error) {
	return nil, p.txErr
}

func paNoLeak(t *testing.T, body string) {
	t.Helper()
	for _, s := range []string{"rpc error", "10.0.0.7", "2560"} {
		if strings.Contains(body, s) {
			t.Errorf("body %q leaks %q", body, s)
		}
	}
}

const paAddr = "0x00000000000000000000000000000000000000aa"

func TestPublicAddressListsEndAtPrunedHistory_RD1718(t *testing.T) {
	s := tcServer(&paProvider{listErr: paPruned})
	for i, path := range []string{
		"/api/v1/addresses/" + paAddr + "/transactions?cursor=terminal",
		"/api/v1/addresses/" + paAddr + "/transfers?page=2",
	} {
		w := tcReq(s, path, fmt.Sprintf("203.0.113.%d:1", 10+i))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status %d, want 200 (body %s)", path, w.Code, w.Body.String())
		}
		var page struct {
			Data          []json.RawMessage `json:"data"`
			NextCursor    *string           `json:"nextCursor"`
			HasMore       bool              `json:"hasMore"`
			HistoryPruned bool              `json:"historyPruned"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if page.Data == nil || len(page.Data) != 0 || page.NextCursor != nil || page.HasMore || !page.HistoryPruned {
			t.Errorf("%s: page %+v, want empty data, no cursor, historyPruned", path, page)
		}
	}
	// A source failure is a 500 without the source's text.
	w := tcReq(tcServer(&paProvider{listErr: paLeak}), "/api/v1/addresses/"+paAddr+"/transactions", "203.0.113.20:1")
	if w.Code != http.StatusInternalServerError {
		t.Errorf("source failure: status %d, want 500", w.Code)
	}
	paNoLeak(t, w.Body.String())
}

func TestPublicPrunedBlockAndTxAre404_RD1718(t *testing.T) {
	for i, c := range []struct {
		p    *paProvider
		path string
		want int
	}{
		{&paProvider{blockErr: paPruned}, "/api/v1/blocks/1", http.StatusNotFound},
		{&paProvider{blockErr: paLeak}, "/api/v1/blocks/1", http.StatusInternalServerError},
		{&paProvider{txErr: paPruned}, "/api/v1/transactions/0x" + strings.Repeat("ab", 32), http.StatusNotFound},
		{&paProvider{txErr: paLeak}, "/api/v1/transactions/0x" + strings.Repeat("ab", 32), http.StatusInternalServerError},
	} {
		w := tcReq(tcServer(c.p), c.path, fmt.Sprintf("203.0.113.%d:1", 30+i))
		if w.Code != c.want {
			t.Errorf("%s (%v): status %d, want %d (body %s)", c.path, c.p, w.Code, c.want, w.Body.String())
		}
		paNoLeak(t, w.Body.String())
	}
}

func TestMarkdownPrunedBlockIs404_RD1718(t *testing.T) {
	for _, id := range []string{"1", "0x" + strings.Repeat("cd", 32)} {
		w := mdGet(mdServer(&paProvider{blockErr: paPruned}, 100000), "/block/"+id+"/llm.md")
		if w.Code != http.StatusNotFound {
			t.Errorf("block %s: status %d, want 404 (body %s)", id, w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "pruned") {
			t.Errorf("block %s: body %q, want it to say the block's history is pruned", id, w.Body.String())
		}
		paNoLeak(t, w.Body.String())
	}
}

// mdPrunedLists is the normal Markdown fixture whose address feeds end at
// pruned history (a cursor past the indexer's pruning line).
type mdPrunedLists struct{ *mdProvider }

func (p mdPrunedLists) GetTransactionsByAddress(context.Context, string, int, string, *uint64) ([]types.Transaction, string, error) {
	return nil, "", paPruned
}
func (p mdPrunedLists) GetTransfersByAddress(context.Context, string, int, string, *uint64) ([]types.TokenTransfer, string, error) {
	return nil, "", paPruned
}

func TestMarkdownAddressListsEndAtPrunedHistory_RD1718(t *testing.T) {
	s := mdServer(mdPrunedLists{&mdProvider{}}, 100000)
	for _, path := range []string{
		"/address/" + mdAddrA + "/llm.md?cursor=terminal",
		"/address/" + mdAddrA + "/llm.md?tab=transfers&cursor=terminal",
	} {
		w := mdGet(s, path)
		if w.Code != http.StatusOK {
			t.Errorf("%s: status %d, want 200 (body %s)", path, w.Code, w.Body.String())
			continue
		}
		if !strings.Contains(w.Body.String(), "older history is pruned") || strings.Contains(w.Body.String(), "Older transactions](") {
			t.Errorf("%s: body should end the list at pruned history:\n%s", path, w.Body.String())
		}
		paNoLeak(t, w.Body.String())
	}
}
