//go:build !privacy

package indexerclient

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"testing"

	indexerv1 "explorer/gen/go/chain_indexer/v1"
	"explorer/internal/api"
	"explorer/internal/types"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	spb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/types/known/anypb"
)

// pagedLogs serves total logs for one transaction in pages of the requested size,
// with a numeric cursor, the way the indexer pages a by_tx_hash read.
func pagedLogs(total int, calls *int) func(*indexerv1.ListLogsRequest) (*indexerv1.ListLogsResponse, error) {
	return func(req *indexerv1.ListLogsRequest) (*indexerv1.ListLogsResponse, error) {
		*calls++
		start, _ := strconv.Atoi(req.GetPage().GetCursor())
		size := int(req.GetPage().GetPageSize())
		if size <= 0 || size > 100 {
			size = 25
		}
		end := min(start+size, total)
		logs := make([]*indexerv1.Log, 0, end-start)
		for i := start; i < end; i++ {
			logs = append(logs, &indexerv1.Log{LogIndex: uint32(i), Address: "0xc"})
		}
		next := ""
		if end < total {
			next = strconv.Itoa(end)
		}
		return &indexerv1.ListLogsResponse{Logs: logs, Page: &indexerv1.PageResponse{NextCursor: next}}, nil
	}
}

func TestTxScopedReadsFollowTheCursor(t *testing.T) {
	for _, c := range []struct{ total, want, calls int }{
		{total: 0, want: 0, calls: 1},
		{total: 25, want: 25, calls: 1},
		{total: 260, want: 260, calls: 3},
		{total: maxTxScopedRows + 250, want: maxTxScopedRows, calls: maxTxScopedRows / txScopedPageSize},
	} {
		t.Run(fmt.Sprint(c.total), func(t *testing.T) {
			calls := 0
			p := setupProvider(t, &fakeIndexer{listLogs: pagedLogs(c.total, &calls)})
			logs, err := p.GetAllLogsByTransaction(context.Background(), "0xtx")
			if err != nil {
				t.Fatalf("err: %v", err)
			}
			if len(logs) != c.want || calls != c.calls {
				t.Errorf("got %d logs in %d calls, want %d in %d", len(logs), calls, c.want, c.calls)
			}
			for i, l := range logs {
				if l.LogIndex != i {
					t.Fatalf("log %d has index %d: pages out of order", i, l.LogIndex)
				}
			}
		})
	}
}

func TestTxScopedReadsStopOnARepeatedCursor(t *testing.T) {
	calls := 0
	p := setupProvider(t, &fakeIndexer{
		listTransfers: func(*indexerv1.ListTokenTransfersRequest) (*indexerv1.ListTokenTransfersResponse, error) {
			calls++
			return &indexerv1.ListTokenTransfersResponse{
				Transfers: []*indexerv1.TokenTransfer{{LogIndex: 1}},
				Page:      &indexerv1.PageResponse{NextCursor: "same"},
			}, nil
		},
	})
	rows, err := p.GetAllTransfersByTransaction(context.Background(), "0xtx")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(rows) != 2 || calls != 2 {
		t.Errorf("got %d rows in %d calls, want 2 in 2", len(rows), calls)
	}
}

func TestInternalTxsByTxPagesAndKeepsCreateTarget(t *testing.T) {
	var cursors []string
	p := setupProvider(t, &fakeIndexer{
		listInternal: func(req *indexerv1.ListInternalTransactionsRequest) (*indexerv1.ListInternalTransactionsResponse, error) {
			cursors = append(cursors, req.GetPage().GetCursor())
			if req.GetPage().GetCursor() == "" {
				return &indexerv1.ListInternalTransactionsResponse{
					InternalTransactions: []*indexerv1.InternalTransaction{{TraceAddress: "0", CallType: "call", To: "0xa"}},
					Page:                 &indexerv1.PageResponse{NextCursor: "p2"},
				}, nil
			}
			return &indexerv1.ListInternalTransactionsResponse{
				InternalTransactions: []*indexerv1.InternalTransaction{{TraceAddress: "1", CallType: "create2", ContractAddress: "0xnew"}},
			}, nil
		},
	})
	rows, err := p.GetAllInternalTransactionsByTx(context.Background(), "0xtx")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(rows) != 2 || fmt.Sprint(cursors) != "[ p2]" {
		t.Fatalf("got %d rows, cursors %q", len(rows), cursors)
	}
	if rows[1].To == nil || *rows[1].To != "0xnew" {
		t.Errorf("CREATE2 target = %v, want the new contract's address", rows[1].To)
	}
}

func TestTxScopedReadsStopOnAnEmptyPage(t *testing.T) {
	calls := 0
	p := setupProvider(t, &fakeIndexer{
		listLogs: func(*indexerv1.ListLogsRequest) (*indexerv1.ListLogsResponse, error) {
			calls++
			// No rows, but always a fresh cursor: without the empty-page stop this never ends.
			return &indexerv1.ListLogsResponse{Page: &indexerv1.PageResponse{NextCursor: strconv.Itoa(calls)}}, nil
		},
	})
	rows, err := p.GetAllLogsByTransaction(context.Background(), "0xtx")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(rows) != 0 || calls != 1 {
		t.Errorf("got %d rows in %d calls, want 0 in 1", len(rows), calls)
	}
}

// The JSON list endpoints read one page per request: exactly one indexer call,
// with the requested size and cursor.
func TestTxScopedPageReadsOnePage(t *testing.T) {
	calls := 0
	p := setupProvider(t, &fakeIndexer{listLogs: pagedLogs(120, &calls)})
	for _, c := range []struct {
		cursor     string
		rows       int
		first      int
		next       string
		totalCalls int
	}{
		{cursor: "", rows: 50, first: 0, next: "50", totalCalls: 1},
		{cursor: "50", rows: 50, first: 50, next: "100", totalCalls: 2},
		{cursor: "100", rows: 20, first: 100, next: "", totalCalls: 3},
	} {
		logs, next, err := p.GetLogsByTransactionPage(context.Background(), "0xtx", c.cursor, 50)
		if err != nil {
			t.Fatalf("cursor %q: %v", c.cursor, err)
		}
		if len(logs) != c.rows || logs[0].LogIndex != c.first || next != c.next || calls != c.totalCalls {
			t.Errorf("cursor %q: %d rows from %d, next %q after %d calls; want %d from %d, next %q after %d",
				c.cursor, len(logs), logs[0].LogIndex, next, calls, c.rows, c.first, c.next, c.totalCalls)
		}
	}
}

func TestTxScopedPageEndsOnARepeatedCursor(t *testing.T) {
	p := setupProvider(t, &fakeIndexer{
		listTransfers: func(*indexerv1.ListTokenTransfersRequest) (*indexerv1.ListTokenTransfersResponse, error) {
			return &indexerv1.ListTokenTransfersResponse{
				Transfers: []*indexerv1.TokenTransfer{{LogIndex: 1}},
				Page:      &indexerv1.PageResponse{NextCursor: "same"},
			}, nil
		},
	})
	_, next, err := p.GetTransfersByTransactionPage(context.Background(), "0xtx", "same", 50)
	if err != nil || next != "" {
		t.Errorf("next %q, err %v; want no next page", next, err)
	}
}

// Released indexers return a transaction's whole list for a by_tx_hash read and
// ignore the page: the client cuts the pages itself, with its own offset cursor.
func TestTxScopedPageCutsAWholeList(t *testing.T) {
	calls := 0
	p := setupProvider(t, &fakeIndexer{
		listInternal: func(*indexerv1.ListInternalTransactionsRequest) (*indexerv1.ListInternalTransactionsResponse, error) {
			calls++
			rows := make([]*indexerv1.InternalTransaction, 120)
			for i := range rows {
				rows[i] = &indexerv1.InternalTransaction{TraceAddress: strconv.Itoa(i)}
			}
			return &indexerv1.ListInternalTransactionsResponse{InternalTransactions: rows, Page: &indexerv1.PageResponse{}}, nil
		},
	})
	ctx := context.Background()
	var got []string
	cursor := ""
	for range 5 {
		rows, next, err := p.GetInternalTransactionsByTxPage(ctx, "0xtx", cursor, 50)
		if err != nil {
			t.Fatalf("cursor %q: %v", cursor, err)
		}
		if len(rows) > 50 {
			t.Fatalf("cursor %q: %d rows, want at most 50", cursor, len(rows))
		}
		for _, r := range rows {
			got = append(got, r.TraceAddress)
		}
		if next == "" {
			break
		}
		cursor = next
	}
	if len(got) != 120 || got[0] != "0" || got[119] != "119" || calls != 3 {
		t.Errorf("read %d rows in %d calls, want 120 in order in 3", len(got), calls)
	}
	for _, bad := range []string{"offset:500", "offset:", "bogus"} {
		if _, _, err := p.GetInternalTransactionsByTxPage(ctx, "0xtx", bad, 50); !errors.Is(err, api.ErrBadCursor) {
			t.Errorf("cursor %q: err %v, want ErrBadCursor", bad, err)
		}
	}
}

// An offset cursor is refused once the indexer pages by_tx_hash reads, rather
// than read as an offset into its first page.
func TestTxScopedOffsetCursorOnAPagingIndexer(t *testing.T) {
	calls := 0
	p := setupProvider(t, &fakeIndexer{listLogs: pagedLogs(120, &calls)})
	if _, _, err := p.GetLogsByTransactionPage(context.Background(), "0xtx", "offset:50", 50); !errors.Is(err, api.ErrBadCursor) {
		t.Errorf("err %v, want ErrBadCursor", err)
	}
}

// historyPruned is the status the indexer returns when a read reaches history
// it has pruned (PRUNE_RETAIN_BLOCKS).
func historyPruned(t *testing.T) error {
	t.Helper()
	st, err := status.New(codes.OutOfRange, "history pruned before block 900").WithDetails(&errdetails.ErrorInfo{
		Reason: "HISTORY_PRUNED", Domain: "indexer.ops", Metadata: map[string]string{"history_from_block": "900"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return st.Err()
}

// Following the indexer's last "pruned" cursor answers HISTORY_PRUNED: the
// whole-list read keeps what it read and reports the end of history.
func TestTxScopedReadsStopAtPrunedHistory(t *testing.T) {
	pruned := historyPruned(t)
	p := setupProvider(t, &fakeIndexer{
		listLogs: func(req *indexerv1.ListLogsRequest) (*indexerv1.ListLogsResponse, error) {
			if req.GetPage().GetCursor() == "" {
				return &indexerv1.ListLogsResponse{
					Logs: []*indexerv1.Log{{LogIndex: 0}, {LogIndex: 1}},
					Page: &indexerv1.PageResponse{NextCursor: "terminal"},
				}, nil
			}
			return nil, pruned
		},
		listTransfers: func(*indexerv1.ListTokenTransfersRequest) (*indexerv1.ListTokenTransfersResponse, error) {
			return nil, pruned // an empty list below the floor
		},
	})
	logs, err := p.GetAllLogsByTransaction(context.Background(), "0xtx")
	if !errors.Is(err, types.ErrHistoryPruned) || len(logs) != 2 {
		t.Fatalf("logs: %d rows, err %v; want 2 rows and ErrHistoryPruned", len(logs), err)
	}
	transfers, err := p.GetAllTransfersByTransaction(context.Background(), "0xtx")
	if !errors.Is(err, types.ErrHistoryPruned) || len(transfers) != 0 {
		t.Fatalf("transfers: %d rows, err %v; want 0 rows and ErrHistoryPruned", len(transfers), err)
	}

	rows, next, err := p.GetLogsByTransactionPage(context.Background(), "0xtx", "terminal", 50)
	if !errors.Is(err, types.ErrHistoryPruned) || len(rows) != 0 || next != "" {
		t.Fatalf("page: %d rows, next %q, err %v; want none and ErrHistoryPruned", len(rows), next, err)
	}
}

// Other OutOfRange reasons and other codes stay errors.
func TestTxScopedOtherErrorsAreNotPruned(t *testing.T) {
	other, _ := status.New(codes.OutOfRange, "x").WithDetails(&errdetails.ErrorInfo{Reason: "SOMETHING_ELSE"})
	for _, e := range []error{other.Err(), status.Error(codes.Unavailable, "down"), errors.New("plain")} {
		p := setupProvider(t, &fakeIndexer{listLogs: func(*indexerv1.ListLogsRequest) (*indexerv1.ListLogsResponse, error) { return nil, e }})
		if _, err := p.GetAllLogsByTransaction(context.Background(), "0xtx"); err == nil || errors.Is(err, types.ErrHistoryPruned) {
			t.Errorf("%v: err %v, want a plain failure", e, err)
		}
		if _, _, err := p.GetLogsByTransactionPage(context.Background(), "0xtx", "", 50); err == nil || errors.Is(err, types.ErrHistoryPruned) {
			t.Errorf("%v: page err %v, want a plain failure", e, err)
		}
	}
	// A bare OutOfRange (no details attached) is the pruned answer too.
	p := setupProvider(t, &fakeIndexer{listLogs: func(*indexerv1.ListLogsRequest) (*indexerv1.ListLogsResponse, error) {
		return nil, status.Error(codes.OutOfRange, "history pruned before block 900")
	}})
	if _, err := p.GetAllLogsByTransaction(context.Background(), "0xtx"); !errors.Is(err, types.ErrHistoryPruned) {
		t.Errorf("bare OutOfRange: err %v, want ErrHistoryPruned", err)
	}
}

// rawOutOfRange is an OutOfRange status whose one detail is a
// google.rpc.ErrorInfo carrying reason, written as raw wire bytes in an Any,
// the way it arrives from the indexer. Nothing here builds an
// errdetails.ErrorInfo, so the result does not depend on which packages the
// test binary happens to register.
func rawOutOfRange(reason string) error {
	b := protowire.AppendTag(nil, 1, protowire.BytesType) // ErrorInfo.reason
	b = protowire.AppendString(b, reason)
	b = protowire.AppendTag(b, 2, protowire.BytesType) // ErrorInfo.domain
	b = protowire.AppendString(b, "indexer.ops")
	return status.ErrorProto(&spb.Status{
		Code:    int32(codes.OutOfRange),
		Message: "out of range",
		Details: []*anypb.Any{{TypeUrl: "type.googleapis.com/google.rpc.ErrorInfo", Value: b}},
	})
}

// asHistoryPruned reads the reason from the detail itself: HISTORY_PRUNED is
// pruned history, any other reason (or an unreadable ErrorInfo) is a plain
// OutOfRange, and other details are skipped.
func TestAsHistoryPrunedReadsTheReason(t *testing.T) {
	if err := asHistoryPruned(rawOutOfRange("HISTORY_PRUNED")); !errors.Is(err, types.ErrHistoryPruned) {
		t.Errorf("HISTORY_PRUNED: err %v, want ErrHistoryPruned", err)
	}
	for _, reason := range []string{"SOMETHING_ELSE", "CURSOR_OUT_OF_RANGE", ""} {
		if err := asHistoryPruned(rawOutOfRange(reason)); errors.Is(err, types.ErrHistoryPruned) || status.Code(err) != codes.OutOfRange {
			t.Errorf("reason %q: err %v, want the OutOfRange as is", reason, err)
		}
	}
	garbled := status.ErrorProto(&spb.Status{
		Code:    int32(codes.OutOfRange),
		Details: []*anypb.Any{{TypeUrl: "type.googleapis.com/google.rpc.ErrorInfo", Value: []byte{0xff, 0xff}}},
	})
	if err := asHistoryPruned(garbled); errors.Is(err, types.ErrHistoryPruned) {
		t.Errorf("unreadable ErrorInfo: err %v, want the OutOfRange as is", err)
	}
	other := status.ErrorProto(&spb.Status{
		Code:    int32(codes.OutOfRange),
		Details: []*anypb.Any{{TypeUrl: "type.googleapis.com/google.rpc.DebugInfo", Value: nil}},
	})
	if err := asHistoryPruned(other); !errors.Is(err, types.ErrHistoryPruned) {
		t.Errorf("OutOfRange with only a non-ErrorInfo detail: err %v, want ErrHistoryPruned", err)
	}
}
