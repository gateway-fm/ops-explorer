//go:build !privacy

package indexerclient

import (
	"context"
	"errors"
	"testing"

	indexerv1 "explorer/gen/go/chain_indexer/v1"
	"explorer/internal/types"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// An address's transaction and token-transfer feeds, a block and a block's
// transactions and internal calls answer HISTORY_PRUNED once they reach history
// the indexer has pruned (indexer #93 and later). Each read reports it as
// types.ErrHistoryPruned, as the per-transaction lists do, so the handlers can
// end the list or answer 404 instead of a 500 carrying the gRPC text (RD-1718).
func TestPrunedHistoryReadsReportErrHistoryPruned(t *testing.T) {
	pruned := historyPruned(t)
	p := setupProvider(t, &fakeIndexer{
		getBlock: func(*indexerv1.GetBlockRequest) (*indexerv1.Block, error) { return nil, pruned },
		listTxs: func(*indexerv1.ListTransactionsRequest) (*indexerv1.ListTransactionsResponse, error) {
			return nil, pruned
		},
		listTransfers: func(*indexerv1.ListTokenTransfersRequest) (*indexerv1.ListTokenTransfersResponse, error) {
			return nil, pruned
		},
		listInternal: func(*indexerv1.ListInternalTransactionsRequest) (*indexerv1.ListInternalTransactionsResponse, error) {
			return nil, pruned
		},
		getTransaction: func(*indexerv1.GetTransactionRequest) (*indexerv1.Transaction, error) { return nil, pruned },
	})
	ctx := context.Background()
	const addr = "0x00000000000000000000000000000000000000aa"

	txs, next, err := p.GetTransactionsByAddress(ctx, addr, 25, "terminal", nil)
	check(t, "GetTransactionsByAddress", err, len(txs) == 0 && next == "")
	transfers, next, err := p.GetTransfersByAddress(ctx, addr, 25, "terminal", nil)
	check(t, "GetTransfersByAddress", err, len(transfers) == 0 && next == "")
	block, err := p.GetBlock(ctx, 1)
	check(t, "GetBlock", err, block == nil)
	block, err = p.GetBlockByHash(ctx, "0xbb")
	check(t, "GetBlockByHash", err, block == nil)
	blockTxs, err := p.GetTransactionsByBlock(ctx, 1)
	check(t, "GetTransactionsByBlock", err, len(blockTxs) == 0)
	internal, err := p.GetInternalTransactionsByBlock(ctx, 1)
	check(t, "GetInternalTransactionsByBlock", err, len(internal) == 0)
	tx, err := p.GetTransaction(ctx, "0xcc")
	check(t, "GetTransaction", err, tx == nil)
}

func check(t *testing.T, read string, err error, empty bool) {
	t.Helper()
	if !errors.Is(err, types.ErrHistoryPruned) || !empty {
		t.Errorf("%s: err %v, empty %v; want types.ErrHistoryPruned and no rows", read, err, empty)
	}
}

// Other failures keep their gRPC status, so the handlers can still tell a
// rejected request (InvalidArgument: 400) from a source failure (500).
func TestOtherReadErrorsKeepTheirStatus(t *testing.T) {
	p := setupProvider(t, &fakeIndexer{
		listTxs: func(*indexerv1.ListTransactionsRequest) (*indexerv1.ListTransactionsResponse, error) {
			return nil, status.Error(codes.InvalidArgument, "bad cursor")
		},
		listLogs: func(*indexerv1.ListLogsRequest) (*indexerv1.ListLogsResponse, error) {
			return nil, status.Error(codes.InvalidArgument, "at least one filter must be set")
		},
		getBlock: func(*indexerv1.GetBlockRequest) (*indexerv1.Block, error) {
			return nil, status.Error(codes.Unavailable, "down")
		},
	})
	ctx := context.Background()
	if _, _, err := p.GetTransactionsByAddress(ctx, "0xaa", 25, "junk", nil); status.Code(err) != codes.InvalidArgument || errors.Is(err, types.ErrHistoryPruned) {
		t.Errorf("address feed: err %v, want the InvalidArgument as is", err)
	}
	if _, err := p.GetLogs(ctx, nil, nil, nil, nil, 100); status.Code(err) != codes.InvalidArgument {
		t.Errorf("unfiltered logs: err %v, want the InvalidArgument as is", err)
	}
	if _, err := p.GetBlock(ctx, 1); status.Code(err) != codes.Unavailable || errors.Is(err, types.ErrHistoryPruned) {
		t.Errorf("block: err %v, want the Unavailable as is", err)
	}
}
