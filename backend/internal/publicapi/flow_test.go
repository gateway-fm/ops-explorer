package publicapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"explorer/internal/api"
	"explorer/internal/txflow"
	"explorer/internal/types"
)

type flowProvider struct {
	api.DataProvider
	tx    *types.Transaction
	txErr error
}

func (p *flowProvider) GetTransaction(context.Context, string) (*types.Transaction, error) {
	return p.tx, p.txErr
}
func (p *flowProvider) GetAllInternalTransactionsByTx(context.Context, string) ([]types.InternalTransaction, error) {
	return nil, nil
}
func (p *flowProvider) GetAllLogsByTransaction(context.Context, string) ([]types.Log, error) {
	return nil, nil
}
func (p *flowProvider) GetAllTransfersByTransaction(context.Context, string) ([]types.TokenTransfer, error) {
	return nil, nil
}
func (p *flowProvider) GetContract(context.Context, string) (*types.Contract, error) { return nil, nil }
func (p *flowProvider) GetToken(context.Context, string) (*types.Token, error)       { return nil, nil }

func TestTransactionFlowRoute(t *testing.T) {
	hash := "0x" + strings.Repeat("ab", 32)
	to := "0x2222222222222222222222222222222222222222"
	s := tcServer(&flowProvider{tx: &types.Transaction{Hash: hash, From: to, To: &to, Value: "2000000000000000000", Status: 1}})
	s.SetSiteInfo(SiteInfo{CurrencySymbol: "tTEST"})

	w := tcReq(s, "/api/v1/transactions/"+hash+"/flow", "10.9.0.1:1")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "sent 2 tTEST") {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if w := tcReq(s, "/api/v1/transactions/0xzz/flow", "10.9.0.2:1"); w.Code != http.StatusBadRequest {
		t.Fatalf("bad hash status %d", w.Code)
	}
	s = tcServer(&flowProvider{})
	if w := tcReq(s, "/api/v1/transactions/"+hash+"/flow", "10.9.0.3:1"); w.Code != http.StatusNotFound {
		t.Fatalf("missing tx status %d", w.Code)
	}
}

// A transaction the indexer answered from the node gets the note that steps may be missing.
func TestTransactionFlowRouteServedFromNode(t *testing.T) {
	hash := "0x" + strings.Repeat("ab", 32)
	to := "0x2222222222222222222222222222222222222222"
	tx := &types.Transaction{Hash: hash, From: to, To: &to, Value: "0", InputData: "0xa9059cbb", Status: 1}
	s := tcServer(&flowProvider{tx: tx})
	if w := tcReq(s, "/api/v1/transactions/"+hash+"/flow", "10.9.1.1:1"); strings.Contains(w.Body.String(), txflow.PrunedNote) {
		t.Fatalf("indexed transaction carries the pruned note: %s", w.Body.String())
	}
	tx.ServedFromNode = true
	w := tcReq(s, "/api/v1/transactions/"+hash+"/flow", "10.9.1.2:1")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), txflow.PrunedNote) {
		t.Fatalf("status %d, want the pruned note: %s", w.Code, w.Body.String())
	}
}

// A provider failure is logged, not echoed: its text can quote internal URLs.
func TestTransactionFlowRouteDoesNotEchoProviderError(t *testing.T) {
	hash := "0x" + strings.Repeat("ab", 32)
	secret := errors.New(`Get "http://indexer.internal:8080/v1/tx/` + hash + `?as=alice@org": connection refused`)
	s := tcServer(&flowProvider{txErr: secret})
	w := tcReq(s, "/api/v1/transactions/"+hash+"/flow", "10.9.2.1:1")
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500", w.Code)
	}
	for _, leak := range []string{"indexer.internal", "alice", hash} {
		if strings.Contains(w.Body.String(), leak) {
			t.Errorf("body echoes %q: %s", leak, w.Body.String())
		}
	}
	if !strings.Contains(w.Body.String(), txflow.ErrFlowUnavailable) {
		t.Errorf("body %s, want the generic message", w.Body.String())
	}
}
