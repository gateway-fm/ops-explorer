package api

// RD-1718: the handlers answer pruned history, a transaction the indexer does
// not have, and a request the indexer rejects without a 500, and never send a
// source's error text to the client. The stub returns the errors exactly as the
// indexer client produces them (types.ErrHistoryPruned wrapped with the
// indexer's message, gRPC statuses, DirectDBProvider.IndexBlock's own error).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"explorer/internal/types"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// prunedErr is what the indexer client returns for a HISTORY_PRUNED answer.
var prunedErr = fmt.Errorf("%w: history pruned before block 2560", types.ErrHistoryPruned)

// leakErr carries text that must never reach a client.
var leakErr = status.Error(codes.Unavailable, "dial tcp 10.0.0.7:50051: connection refused")

type paStub struct {
	DataProvider

	listErr    error
	block      *types.Block
	blockErr   error
	blockTxErr error
	internalEr error
	tx         *types.Transaction
	txErr      error
	rpcBlock   *uint64
	indexErr   error
	logsErr    error
}

func (s *paStub) GetTransactionsByAddress(context.Context, string, int, string, *uint64) ([]types.Transaction, string, error) {
	return nil, "", s.listErr
}
func (s *paStub) GetTransfersByAddress(context.Context, string, int, string, *uint64) ([]types.TokenTransfer, string, error) {
	return nil, "", s.listErr
}
func (s *paStub) GetBlock(context.Context, uint64) (*types.Block, error) { return s.block, s.blockErr }
func (s *paStub) GetTransactionsByBlock(context.Context, uint64) ([]types.Transaction, error) {
	return nil, s.blockTxErr
}
func (s *paStub) GetInternalTransactionsByBlock(context.Context, uint64) ([]types.InternalTransaction, error) {
	return nil, s.internalEr
}
func (s *paStub) GetTransactionWithCategories(context.Context, string) (*types.Transaction, error) {
	return s.tx, s.txErr
}
func (s *paStub) GetTransactionByHashRPC(context.Context, string) (*types.Transaction, *uint64, error) {
	return nil, s.rpcBlock, nil
}
func (s *paStub) IndexBlock(context.Context, uint64) error { return s.indexErr }
func (s *paStub) GetLogs(context.Context, *string, *string, *uint64, *uint64, int) ([]types.Log, error) {
	return nil, s.logsErr
}

// noLeak fails when the body carries a source's error text.
func noLeak(t *testing.T, body string) {
	t.Helper()
	for _, s := range []string{"rpc error", "10.0.0.7", "2560", "does not own the indexer"} {
		if strings.Contains(body, s) {
			t.Errorf("body %q leaks %q", body, s)
		}
	}
}

const paAddr = "0x00000000000000000000000000000000000000aa"

// Case 1: an address list that reaches pruned history ends there: no rows,
// no next page, historyPruned set, as a transaction's lists do.
func TestAddressListsEndAtPrunedHistory_RD1718(t *testing.T) {
	s := &Server{provider: &paStub{listErr: prunedErr}}
	for name, h := range map[string]http.HandlerFunc{
		"transactions": s.handleGetAddressTransactions,
		"transfers":    s.handleGetAddressTransfers,
	} {
		w := httptest.NewRecorder()
		h(w, hpChiReq(http.MethodGet, "/api/addresses/"+paAddr+"/"+name+"?cursor=terminal", map[string]string{"address": paAddr}))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status %d, want 200 (body %s)", name, w.Code, w.Body.String())
		}
		var page struct {
			Data          []json.RawMessage `json:"data"`
			NextCursor    *string           `json:"nextCursor"`
			HasMore       bool              `json:"hasMore"`
			HistoryPruned bool              `json:"historyPruned"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if page.Data == nil || len(page.Data) != 0 || page.NextCursor != nil || page.HasMore || !page.HistoryPruned {
			t.Errorf("%s: page %+v (body %s), want empty data, no cursor, historyPruned", name, page, w.Body.String())
		}
	}
}

// Other address-list failures: a cursor the indexer rejects is 400, a source
// failure is 500, and neither carries the source's text.
func TestAddressListsOtherErrors_RD1718(t *testing.T) {
	for _, c := range []struct {
		err  error
		want int
	}{
		{status.Error(codes.InvalidArgument, "cursor 10.0.0.7 is bad"), http.StatusBadRequest},
		{leakErr, http.StatusInternalServerError},
	} {
		s := &Server{provider: &paStub{listErr: c.err}}
		w := httptest.NewRecorder()
		s.handleGetAddressTransactions(w, hpChiReq(http.MethodGet, "/api/addresses/"+paAddr+"/transactions", map[string]string{"address": paAddr}))
		if w.Code != c.want {
			t.Errorf("%v: status %d, want %d", c.err, w.Code, c.want)
		}
		noLeak(t, w.Body.String())
	}
}

// Case 2: a pruned block, its transactions and its internal calls are 404 with
// a fixed message; a source failure is a 500 without the source's text.
func TestBlockAtPrunedHistoryIs404_RD1718(t *testing.T) {
	for _, c := range []struct {
		name string
		stub *paStub
		h    func(*Server) http.HandlerFunc
		want int
	}{
		{"block", &paStub{blockErr: prunedErr}, func(s *Server) http.HandlerFunc { return s.handleGetBlock }, 404},
		{"block txs", &paStub{block: &types.Block{Number: 1}, blockTxErr: prunedErr}, func(s *Server) http.HandlerFunc { return s.handleGetBlock }, 404},
		{"block internal", &paStub{internalEr: prunedErr}, func(s *Server) http.HandlerFunc { return s.handleGetBlockInternalTxs }, 404},
		{"block source failure", &paStub{blockErr: leakErr}, func(s *Server) http.HandlerFunc { return s.handleGetBlock }, 500},
		{"block internal source failure", &paStub{internalEr: leakErr}, func(s *Server) http.HandlerFunc { return s.handleGetBlockInternalTxs }, 500},
	} {
		s := &Server{provider: c.stub}
		w := httptest.NewRecorder()
		c.h(s)(w, hpChiReq(http.MethodGet, "/api/blocks/1", map[string]string{"number": "1"}))
		if w.Code != c.want {
			t.Errorf("%s: status %d, want %d (body %s)", c.name, w.Code, c.want, w.Body.String())
		}
		noLeak(t, w.Body.String())
	}
}

// Case 3: a transaction the indexer does not have, on a provider that cannot
// index on demand (DirectDBProvider and the indexer client), is a 404 like the
// public API's, not a 500 "failed to index block".
func TestTransactionNotInIndexIs404WhenProviderCannotIndex_RD1718(t *testing.T) {
	n := uint64(5)
	indexErr := NewDirectDBProvider(nil, nil, nil).IndexBlock(context.Background(), n)
	s := &Server{provider: &paStub{rpcBlock: &n, indexErr: indexErr}}
	w := httptest.NewRecorder()
	s.handleGetTransaction(w, hpChiReq(http.MethodGet, "/api/transactions/0xabc", map[string]string{"hash": "0xabc"}))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404 (body %s)", w.Code, w.Body.String())
	}
	noLeak(t, w.Body.String())

	// A provider that can index but fails: still a 500, without the cause.
	s = &Server{provider: &paStub{rpcBlock: &n, indexErr: leakErr}}
	w = httptest.NewRecorder()
	s.handleGetTransaction(w, hpChiReq(http.MethodGet, "/api/transactions/0xabc", map[string]string{"hash": "0xabc"}))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("index failure: status %d, want 500", w.Code)
	}
	noLeak(t, w.Body.String())

	// A transaction read that reaches pruned history is 404 too.
	s = &Server{provider: &paStub{txErr: prunedErr}}
	w = httptest.NewRecorder()
	s.handleGetTransaction(w, hpChiReq(http.MethodGet, "/api/transactions/0xabc", map[string]string{"hash": "0xabc"}))
	if w.Code != http.StatusNotFound {
		t.Fatalf("pruned tx: status %d, want 404", w.Code)
	}
	noLeak(t, w.Body.String())
}

// Case 4: a logs query the indexer rejects (no filter) is a 400; a source
// failure is a 500; neither carries the source's text.
func TestLogsRejectedQueryIs400_RD1718(t *testing.T) {
	for _, c := range []struct {
		err  error
		want int
	}{
		{status.Error(codes.InvalidArgument, "at least one filter must be set"), http.StatusBadRequest},
		{leakErr, http.StatusInternalServerError},
	} {
		s := &Server{provider: &paStub{logsErr: c.err}}
		w := httptest.NewRecorder()
		s.handleGetLogs(w, httptest.NewRequest(http.MethodGet, "/api/logs", nil))
		if w.Code != c.want {
			t.Errorf("%v: status %d, want %d", c.err, w.Code, c.want)
		}
		noLeak(t, w.Body.String())
	}
}

// A transport error names the request URL, and in privacy mode its path names
// the viewer's addresses: the logged form keeps the cause, not the URL.
func TestLogSafeErrorDropsTheRequestURL_RD1718(t *testing.T) {
	err := &url.Error{Op: "Get", URL: "http://ops:8080/api/v1/explorer/addresses/" + paAddr + "/transactions", Err: errors.New("dial tcp: connection refused")}
	got := LogSafeError(fmt.Errorf("read: %w", err)).Error()
	if strings.Contains(got, paAddr) || !strings.Contains(got, "connection refused") {
		t.Errorf("logged %q, want the cause without the URL", got)
	}
	if LogSafeError(leakErr) != leakErr {
		t.Errorf("a non-URL error should pass through unchanged")
	}
}
