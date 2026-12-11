package publicapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
		var logs []types.Log
		if err := json.Unmarshal(w.Body.Bytes(), &logs); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%q: status %d, body %s", c.query, w.Code, w.Body)
		}
		next, has := w.Header()[api.NextCursorHeader]
		if len(logs) != c.rows || p.limits[len(p.limits)-1] != c.limit || (c.next == "") == has || (has && next[0] != c.next) {
			t.Errorf("%q: %d rows, limit %d, next %v; want %d rows, limit %d, next %q",
				c.query, len(logs), p.limits[len(p.limits)-1], next, c.rows, c.limit, c.next)
		}
	}
}

// Browser clients on other origins can read the next cursor.
func TestCORSExposesNextCursor(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/transactions/0xabc/logs", nil)
	req.RemoteAddr = "198.51.100.21:1"
	req.Header.Set("Origin", "https://wallet.example")
	w := httptest.NewRecorder()
	tcServer(&pagedLogsProvider{total: 120}).router.ServeHTTP(w, req)
	if got := w.Header().Get("Access-Control-Expose-Headers"); !strings.Contains(got, api.NextCursorHeader) {
		t.Errorf("Access-Control-Expose-Headers = %q, want it to list %s", got, api.NextCursorHeader)
	}
}
