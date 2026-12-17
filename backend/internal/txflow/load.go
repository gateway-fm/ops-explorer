package txflow

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"explorer/internal/types"
	"explorer/pkg/log"

	"golang.org/x/sync/errgroup"
)

// Source is the read-only data Load needs. api.DataProvider satisfies it.
type Source interface {
	GetTransaction(ctx context.Context, hash string) (*types.Transaction, error)
	GetAllInternalTransactionsByTx(ctx context.Context, txHash string) ([]types.InternalTransaction, error)
	GetAllLogsByTransaction(ctx context.Context, txHash string) ([]types.Log, error)
	GetAllTransfersByTransaction(ctx context.Context, txHash string) ([]types.TokenTransfer, error)
	GetContract(ctx context.Context, address string) (*types.Contract, error)
	GetToken(ctx context.Context, address string) (*types.Token, error)
}

// ErrNotFound means the transaction is not indexed. Load never indexes on demand.
var ErrNotFound = errors.New("transaction not found")

// maxLookups bounds the contract and token lookups for one flow, so a trace that
// touches hundreds of contracts costs a bounded number of reads. Addresses past the
// bound are shown by their short form.
const (
	maxLookups       = 64
	lookupConcurrent = 8
)

// Load reads a transaction's stored data and builds its flow. A missing transaction
// returns an error from the source or ErrNotFound. Internal calls that cannot be read
// degrade the flow to events and transfers instead of failing it.
//
// Load makes no trace or RPC call of its own. An indexer that serves pruned history
// from the node can answer the transaction itself from there; its internal calls,
// events and token transfers are then not stored, and Build notes that the flow may
// be missing steps (types.Transaction.ServedFromNode).
func Load(ctx context.Context, src Source, hash string, opts Options) (*Flow, error) {
	tx, err := src.GetTransaction(ctx, hash)
	if err != nil {
		return nil, err
	}
	if tx == nil {
		return nil, ErrNotFound
	}

	in := Input{Tx: *tx}
	// A list the indexer pruned part of ends there: keep the rows read and
	// note that the flow is partial (types.ErrHistoryPruned).
	var pruned atomic.Bool
	keepPruned := func(e error) error {
		if errors.Is(e, types.ErrHistoryPruned) {
			pruned.Store(true)
			return nil
		}
		return e
	}
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		var e error
		in.Internal, e = src.GetAllInternalTransactionsByTx(gctx, tx.Hash)
		e = keepPruned(e)
		if e != nil && gctx.Err() == nil {
			// Degrade to events and transfers, but leave the operator a trace of why.
			// P-3: no transaction hash, and no address or hash left in the error
			// text either (a transport error quotes the request URL, which carries it).
			// In privacy mode that URL can also name an impersonated user and their
			// organisation, so only the error's type is logged there.
			log.Warn("transaction flow: internal calls could not be read", "error", RedactedError(e))
			in.InternalUnavailable, in.Internal = true, nil
			return nil
		}
		return e
	})
	g.Go(func() error {
		var e error
		in.Logs, e = src.GetAllLogsByTransaction(gctx, tx.Hash)
		return keepPruned(e)
	})
	g.Go(func() error {
		var e error
		in.Transfers, e = src.GetAllTransfersByTransaction(gctx, tx.Hash)
		return keepPruned(e)
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}
	in.HistoryPruned = pruned.Load()
	return FromData(ctx, src, in, opts), nil
}

// RedactedError is a provider error in a form safe to log: no address or hash
// left in its text (a transport error quotes the request URL, which carries
// them), and, in privacy mode (log.RedactHTTPPaths), only the error's type,
// since that URL can also name an impersonated user and their organisation.
func RedactedError(err error) string {
	if log.RedactHTTPPaths {
		return fmt.Sprintf("%T", err)
	}
	return log.RedactIdentifiers(err.Error())
}

// ErrFlowUnavailable is the message a /flow handler returns for a data-source
// failure. The failure itself is logged (RedactedError), never echoed.
const ErrFlowUnavailable = "the transaction flow could not be read just now; try again in a few seconds"

// FromData builds the flow from a transaction's internal calls, logs and token
// transfers that the caller has already read (Tx, Internal, Logs, Transfers and
// InternalUnavailable), so a page that shows those lists does not read them twice.
// It looks up contract and token metadata itself, except for tokens already in
// in.Tokens: a caller that looked tokens up for its own page passes that map
// (lower-case address keys; a nil value means looked up and not found) and those
// addresses are not read again.
func FromData(ctx context.Context, src Source, in Input, opts Options) *Flow {
	// The indexer reads stop at exactly MaxTxScopedRows; a source that returns more did
	// not cut anything.
	in.Partial = len(in.Internal) == types.MaxTxScopedRows || len(in.Logs) == types.MaxTxScopedRows ||
		len(in.Transfers) == types.MaxTxScopedRows
	in.Contracts, in.Tokens = lookupMetadata(ctx, src, in)
	return Build(in, opts)
}

// lookupMetadata fetches contract metadata for the addresses in the flow, and token
// metadata for token contracts. Lookup failures leave the address unnamed.
func lookupMetadata(ctx context.Context, src Source, in Input) (map[string]*types.Contract, map[string]*types.Token) {
	var addrs []string
	tokenAddrs := map[string]bool{}
	seen := map[string]bool{}
	add := func(a string, token bool) {
		k := strings.ToLower(a)
		if !isHexAddress(k) || k == zeroAddress {
			return
		}
		if token {
			tokenAddrs[k] = true
		}
		if !seen[k] {
			seen[k] = true
			addrs = append(addrs, k)
		}
	}
	// Token contracts first: their symbols name the most important steps.
	for _, t := range in.Transfers {
		add(t.TokenAddress, true)
	}
	if in.Tx.To != nil {
		add(*in.Tx.To, false)
	}
	for _, it := range in.Internal {
		if it.To != nil {
			add(*it.To, false)
		}
	}
	for _, l := range in.Logs {
		add(l.Address, false)
	}
	if len(addrs) > maxLookups {
		addrs = addrs[:maxLookups]
	}

	var mu sync.Mutex
	contracts := map[string]*types.Contract{}
	tokens := map[string]*types.Token{}
	known := map[string]bool{}
	for k, t := range in.Tokens {
		k = strings.ToLower(k)
		known[k] = true
		if t != nil {
			tokens[k] = t
		}
	}
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(lookupConcurrent)
	for _, a := range addrs {
		g.Go(func() error {
			c, err := src.GetContract(gctx, a)
			if err == nil && c != nil {
				mu.Lock()
				contracts[a] = c
				mu.Unlock()
			}
			if !tokenAddrs[a] || known[a] {
				return nil
			}
			t, err := src.GetToken(gctx, a)
			if err == nil && t != nil {
				mu.Lock()
				tokens[a] = t
				mu.Unlock()
			}
			return nil
		})
	}
	_ = g.Wait()
	return contracts, tokens
}
