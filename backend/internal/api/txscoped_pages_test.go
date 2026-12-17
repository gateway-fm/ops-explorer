package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"explorer/internal/types"
)

func TestPageLocally(t *testing.T) {
	rows := make([]int, 120)
	for i := range rows {
		rows[i] = i
	}
	for _, c := range []struct {
		cursor    string
		limit     int
		first, n  int
		next      string
		badCursor bool
	}{
		{cursor: "", limit: 50, first: 0, n: 50, next: "50"},
		{cursor: "50", limit: 50, first: 50, n: 50, next: "100"},
		{cursor: "100", limit: 50, first: 100, n: 20, next: ""},
		{cursor: "120", limit: 50, n: 0, next: ""},
		{cursor: "121", limit: 50, badCursor: true},
		{cursor: "-1", limit: 50, badCursor: true},
		{cursor: "abc", limit: 50, badCursor: true},
	} {
		page, next, err := PageLocally(rows, c.cursor, c.limit)
		if c.badCursor {
			if err != ErrBadCursor {
				t.Errorf("cursor %q: err %v, want ErrBadCursor", c.cursor, err)
			}
			continue
		}
		if err != nil || len(page) != c.n || next != c.next || (c.n > 0 && page[0] != c.first) {
			t.Errorf("cursor %q: got %d rows, next %q, err %v; want %d from %d, next %q", c.cursor, len(page), next, err, c.n, c.first, c.next)
		}
	}
}

func TestTxScopedPageParams(t *testing.T) {
	for q, want := range map[string]int{"": 50, "?limit=30": 30, "?limit=100": 100, "?limit=500": 100, "?limit=0": 50, "?limit=-5": 50, "?limit=x": 50} {
		if _, got := TxScopedPageParams(httptest.NewRequest(http.MethodGet, "/x"+q, nil)); got != want {
			t.Errorf("%q: limit %d, want %d", q, got, want)
		}
	}
	if c, _ := TxScopedPageParams(httptest.NewRequest(http.MethodGet, "/x?cursor=abc", nil)); c != "abc" {
		t.Errorf("cursor %q, want abc", c)
	}
}

// In privacy mode the proxy returns a transaction's lists whole; the BFF still
// answers one page at a time, in the PaginatedResponse envelope.
func TestPrivacyTxListsArePagedLocally(t *testing.T) {
	const total = 120
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rows := make([]string, total)
		for i := range rows {
			switch {
			case strings.HasSuffix(r.URL.Path, "/logs"):
				rows[i] = fmt.Sprintf(`{"logIndex":%d}`, i)
			case strings.HasSuffix(r.URL.Path, "/transfers"):
				rows[i] = fmt.Sprintf(`{"logIndex":%d}`, i)
			default:
				rows[i] = fmt.Sprintf(`{"traceAddress":"%d"}`, i)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("[" + strings.Join(rows, ",") + "]"))
	}))
	t.Cleanup(proxy.Close)
	s := &Server{provider: NewProxyDataProvider(proxy.URL)}

	handlers := map[string]http.HandlerFunc{
		"logs":      s.handleGetTransactionLogs,
		"transfers": s.handleGetTransactionTransfers,
		"internal":  s.handleGetTransactionInternalTxs,
	}
	for name, h := range handlers {
		for _, c := range []struct {
			query  string
			status int
			rows   int
			next   string
		}{
			{query: "", status: 200, rows: 50, next: "50"},
			{query: "?cursor=50", status: 200, rows: 50, next: "100"},
			{query: "?cursor=100", status: 200, rows: 20, next: ""},
			{query: "?limit=500", status: 200, rows: 100, next: "100"},
			{query: "?cursor=bogus", status: 400},
		} {
			w := httptest.NewRecorder()
			h(w, hpChiReq(http.MethodGet, "/api/transactions/0xabc/"+name+c.query, map[string]string{"hash": "0xabc"}))
			if w.Code != c.status {
				t.Errorf("%s%s: status %d, want %d (%s)", name, c.query, w.Code, c.status, w.Body)
				continue
			}
			if c.status != 200 {
				continue
			}
			var page types.PaginatedResponse[json.RawMessage]
			if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
				t.Fatalf("%s%s: body is not a paginated envelope: %v", name, c.query, err)
			}
			next := ""
			if page.NextCursor != nil {
				next = *page.NextCursor
			}
			if len(page.Data) != c.rows || next != c.next || page.HasMore != (c.next != "") {
				t.Errorf("%s%s: %d rows, next %q, hasMore %v; want %d rows, next %q", name, c.query, len(page.Data), next, page.HasMore, c.rows, c.next)
			}
		}
	}
}

// prunedListsStub answers every page read of a transaction's lists with the
// end of pruned history.
type prunedListsStub struct{ DataProvider }

func (prunedListsStub) GetLogsByTransactionPage(context.Context, string, string, int) ([]types.Log, string, error) {
	return nil, "", types.ErrHistoryPruned
}
func (prunedListsStub) GetTransfersByTransactionPage(context.Context, string, string, int) ([]types.TokenTransfer, string, error) {
	return nil, "", types.ErrHistoryPruned
}
func (prunedListsStub) GetInternalTransactionsByTxPage(context.Context, string, string, int) ([]types.InternalTransaction, string, error) {
	return nil, "", types.ErrHistoryPruned
}

// "Show more" past pruned history is the end of the list, not a 500.
func TestTxListsEndAtPrunedHistory(t *testing.T) {
	s := &Server{provider: prunedListsStub{}}
	for name, h := range map[string]http.HandlerFunc{
		"logs":      s.handleGetTransactionLogs,
		"transfers": s.handleGetTransactionTransfers,
		"internal":  s.handleGetTransactionInternalTxs,
	} {
		w := httptest.NewRecorder()
		h(w, hpChiReq(http.MethodGet, "/api/transactions/0xabc/"+name+"?cursor=terminal", map[string]string{"hash": "0xabc"}))
		if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"data":[],"hasMore":false,"historyPruned":true}` {
			t.Errorf("%s: status %d, body %s", name, w.Code, w.Body)
		}
	}
}
