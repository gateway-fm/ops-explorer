package cache

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	lru "github.com/hashicorp/golang-lru/v2/expirable"

	"explorer/internal/api"
	"explorer/internal/types"
)

// contractUnavailableTTL is how long a contract whose verification status could
// not be read answers api.ErrVerificationUnavailable from memory. Errors are
// otherwise never cached, and list pages poll every few seconds and look up
// every address in their rows: during a verification-store outage that would
// repeat an indexer call, a database read and a warning per contract per poll.
const contractUnavailableTTL = 15 * time.Second

// SECURITY INVARIANT: cache keys are derived purely from method arguments —
// request context (auth identity, scope) is NOT part of the key. This is
// correct iff the wrapped provider returns the same value for the same
// arguments regardless of caller. Holds for indexerclient.Provider and
// DirectDBProvider. Does NOT hold for ProxyDataProvider (privacy mode
// applies per-caller RBAC redaction). cmd/api/provider_standalone.go
// enforces the wiring; do not wrap a caller-scoped provider here.
//
// This invariant is now ALSO enforced structurally (P-1): NewProvider rejects
// any provider implementing api.CallerScopedProvider (see below), so a future
// refactor cannot silently reintroduce the cross-tenant leak.
type CachingProvider struct {
	api.DataProvider

	chainStats *TTLCache[*types.ChainStats]
	blocks     *TTLCache[[]types.Block]
	txs        *TTLCache[[]types.Transaction]
	history    *TTLCache[[]types.TxHistoryPoint]
	contract   *TTLCache[*types.Contract]
	gas        *TTLCache[gasResult]

	// contractUnavailable remembers, briefly, addresses whose last lookup
	// returned api.ErrVerificationUnavailable (see contractUnavailableTTL).
	contractUnavailable *lru.LRU[string, struct{}]
}

type gasResult struct {
	Slow, Normal, Fast, BaseFee *uint64
}

func NewProvider(inner api.DataProvider) *CachingProvider {
	// P-1: structurally refuse to cache a caller-scoped provider. The
	// CachingProvider keys entries purely on method arguments, so wrapping a
	// per-caller (RBAC-redacted) provider here would serve one caller's view to
	// another for the TTL. This is a startup-only wiring mistake; we crash
	// fail-closed (panic, recoverable so it is unit-testable) rather than ship a
	// cross-tenant leak. Any decorator wrapping a caller-scoped provider must
	// promote CallerScoped() (embed the inner provider) so it is caught here too.
	if _, ok := inner.(api.CallerScopedProvider); ok {
		panic("cache.NewProvider: refusing to wrap a caller-scoped DataProvider — " +
			"its responses are per-caller (privacy-mode RBAC redaction) and an " +
			"argument-keyed cache would leak one user's view to another. Do not " +
			"enable the provider cache in privacy mode (ENABLE_PROVIDER_CACHE must be off).")
	}
	return &CachingProvider{
		DataProvider: inner,
		chainStats:   New[*types.ChainStats](16, 2*time.Second),
		blocks:       New[[]types.Block](16, 1*time.Second),
		txs:          New[[]types.Transaction](16, 1*time.Second),
		history:      New[[]types.TxHistoryPoint](64, 15*time.Second),
		contract:     New[*types.Contract](10_000, 5*time.Minute),
		gas:          New[gasResult](8, 3*time.Second),

		contractUnavailable: lru.NewLRU[string, struct{}](10_000, nil, contractUnavailableTTL),
	}
}

func (p *CachingProvider) GetChainStats(ctx context.Context) (*types.ChainStats, error) {
	return p.chainStats.Get("stats", func() (*types.ChainStats, error) {
		return p.DataProvider.GetChainStats(ctx)
	})
}

func (p *CachingProvider) GetBlocks(ctx context.Context, limit int, beforeBlock *uint64) ([]types.Block, error) {
	if beforeBlock != nil {
		return p.DataProvider.GetBlocks(ctx, limit, beforeBlock)
	}
	key := fmt.Sprintf("blocks:%d", limit)
	return p.blocks.Get(key, func() ([]types.Block, error) {
		return p.DataProvider.GetBlocks(ctx, limit, nil)
	})
}

func (p *CachingProvider) GetTransactionsWithCategories(ctx context.Context, limit int, beforeBlock *uint64) ([]types.Transaction, error) {
	if beforeBlock != nil {
		return p.DataProvider.GetTransactionsWithCategories(ctx, limit, beforeBlock)
	}
	key := fmt.Sprintf("txs-cat:%d", limit)
	return p.txs.Get(key, func() ([]types.Transaction, error) {
		return p.DataProvider.GetTransactionsWithCategories(ctx, limit, nil)
	})
}

func (p *CachingProvider) GetTransactionHistory(ctx context.Context, intervalSeconds int, limit int) ([]types.TxHistoryPoint, error) {
	key := fmt.Sprintf("history:%d:%d", intervalSeconds, limit)
	return p.history.Get(key, func() ([]types.TxHistoryPoint, error) {
		return p.DataProvider.GetTransactionHistory(ctx, intervalSeconds, limit)
	})
}

func (p *CachingProvider) GetContract(ctx context.Context, address string) (*types.Contract, error) {
	key := strings.ToLower(address)
	if _, ok := p.contractUnavailable.Get(key); ok {
		return nil, api.ErrVerificationUnavailable
	}
	c, err := p.contract.Get(key, func() (*types.Contract, error) {
		return p.DataProvider.GetContract(ctx, address)
	})
	if errors.Is(err, api.ErrVerificationUnavailable) {
		p.contractUnavailable.Add(key, struct{}{})
	}
	return c, err
}

// InvalidateContract drops both the cached contract and any remembered
// "verification unavailable" for it: a verification was just written, so the
// next read should see it.
func (p *CachingProvider) InvalidateContract(address string) {
	key := strings.ToLower(address)
	p.contract.Delete(key)
	p.contractUnavailable.Remove(key)
}

func (p *CachingProvider) GetGasPrices(ctx context.Context, numBlocks int) (*uint64, *uint64, *uint64, *uint64, error) {
	key := fmt.Sprintf("gas:%d", numBlocks)
	r, err := p.gas.Get(key, func() (gasResult, error) {
		slow, normal, fast, baseFee, err := p.DataProvider.GetGasPrices(ctx, numBlocks)
		if err != nil {
			return gasResult{}, err
		}
		return gasResult{Slow: slow, Normal: normal, Fast: fast, BaseFee: baseFee}, nil
	})
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return r.Slow, r.Normal, r.Fast, r.BaseFee, nil
}

var (
	_ api.DataProvider             = (*CachingProvider)(nil)
	_ api.ContractCacheInvalidator = (*CachingProvider)(nil)
)
