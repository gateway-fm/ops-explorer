package publicapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"explorer/internal/api"
	"explorer/internal/types"
)

// pagedLogsProvider serves total logs a page at a time with a numeric cursor,
// and records the page size each request asked for.
type pagedLogsProvider struct {
	api.DataProvider
	total  int
	limits []int
}

func (p *pagedLogsProvider) GetLogsByTransactionPage(_ context.Context, _ string, cursor string, limit int) ([]types.Log, string, error) {
	p.limits = append(p.limits, limit)
	start, _ := strconv.Atoi(cursor)
	end := min(start+limit, p.total)
	logs := make([]types.Log, 0, end-start)
	for i := start; i < end; i++ {
		logs = append(logs, types.Log{LogIndex: i})
	}
	next := ""
	if end < p.total {
		next = strconv.Itoa(end)
	}
	return logs, next, nil
}

func TestTransactionLogsArePaged(t *testing.T) {
	p := &pagedLogsProvider{total: 120}
	s := tcServer(p)
	for _, c := range []struct {
		query string
		rows  int
		limit int
		next  string
	}{
		{query: "", rows: 50, limit: 50, next: "50"},
		{query: "?cursor=50", rows: 50, limit: 50, next: "100"},
		{query: "?cursor=100", rows: 20, limit: 50, next: ""},
		{query: "?limit=500", rows: 100, limit: 100, next: "100"},
	} {
		w := tcReq(s, "/api/v1/transactions/0xabc/logs"+c.query, "198.51.100.20:1")
		var page types.PaginatedResponse[types.Log]
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%q: status %d, body %s", c.query, w.Code, w.Body)
		}
		next := ""
		if page.NextCursor != nil {
			next = *page.NextCursor
		}
		if len(page.Data) != c.rows || p.limits[len(p.limits)-1] != c.limit || next != c.next || page.HasMore != (c.next != "") {
			t.Errorf("%q: %d rows, limit %d, next %q, hasMore %v; want %d rows, limit %d, next %q",
				c.query, len(page.Data), p.limits[len(p.limits)-1], next, page.HasMore, c.rows, c.limit, c.next)
		}
		if w.Header().Get("X-Next-Cursor") != "" {
			t.Errorf("%q: X-Next-Cursor header set; the cursor belongs in the body", c.query)
		}
	}
}

// An empty list is an empty data array, not null, with hasMore false.
func TestTransactionLogsEmptyPage(t *testing.T) {
	w := tcReq(tcServer(&pagedLogsProvider{total: 0}), "/api/v1/transactions/0xabc/logs", "198.51.100.21:1")
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"data":[],"hasMore":false}` {
		t.Errorf("status %d, body %s; want 200 {\"data\":[],\"hasMore\":false}", w.Code, w.Body)
	}
}

// prunedListsProvider answers every page read of a transaction's lists with
// the end of pruned history.
type prunedListsProvider struct{ api.DataProvider }

func (prunedListsProvider) GetLogsByTransactionPage(context.Context, string, string, int) ([]types.Log, string, error) {
	return nil, "", types.ErrHistoryPruned
}
func (prunedListsProvider) GetTransfersByTransactionPage(context.Context, string, string, int) ([]types.TokenTransfer, string, error) {
	return nil, "", types.ErrHistoryPruned
}
func (prunedListsProvider) GetInternalTransactionsByTxPage(context.Context, string, string, int) ([]types.InternalTransaction, string, error) {
	return nil, "", types.ErrHistoryPruned
}

// A page read that reaches pruned history ends the list: 200, no rows, no
// next page, and historyPruned set.
func TestTransactionListsEndAtPrunedHistory(t *testing.T) {
	s := tcServer(prunedListsProvider{})
	for _, list := range []string{"logs", "transfers", "internal"} {
		w := tcReq(s, "/api/v1/transactions/0xabc/"+list+"?cursor=terminal", "198.51.100.22:1")
		if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"data":[],"hasMore":false,"historyPruned":true}` {
			t.Errorf("%s: status %d, body %s", list, w.Code, w.Body)
		}
	}
}
