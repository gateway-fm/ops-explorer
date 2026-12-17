package cache

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"explorer/internal/api"
	"explorer/internal/types"
)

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

	// unverified, when set (WithUnverifiedContractTTL), holds GetContract
	// answers that are not a verified contract (nil included) for a shorter
	// TTL than contract, so a process that cannot see verifications happen
	// (the public-api) shows a new verification within that TTL.
	unverified *TTLCache[*types.Contract]
}

// Option configures a CachingProvider.
type Option func(*CachingProvider)

// WithUnverifiedContractTTL keeps GetContract answers that are not a verified
// contract for ttl instead of the 5-minute contract TTL. For a process that
// does not serve verifications itself and so never calls InvalidateContract.
func WithUnverifiedContractTTL(ttl time.Duration) Option {
	return func(p *CachingProvider) { p.unverified = New[*types.Contract](10_000, ttl) }
}

type gasResult struct {
	Slow, Normal, Fast, BaseFee *uint64
}

func NewProvider(inner api.DataProvider, opts ...Option) *CachingProvider {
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
	p := &CachingProvider{
		DataProvider: inner,
		chainStats:   New[*types.ChainStats](16, 2*time.Second),
		blocks:       New[[]types.Block](16, 1*time.Second),
		txs:          New[[]types.Transaction](16, 1*time.Second),
		history:      New[[]types.TxHistoryPoint](64, 15*time.Second),
		contract:     New[*types.Contract](10_000, 5*time.Minute),
		gas:          New[gasResult](8, 3*time.Second),
	}
	for _, o := range opts {
		o(p)
	}
	return p
}

// chainStatsFetchTimeout bounds the shared upstream chain-stats fetch. It is
// the explorer API router's 30 s request timeout, the longest any caller of
// GetChainStats waits.
const chainStatsFetchTimeout = 30 * time.Second

// GetChainStats serves the chain stats from the cache. Callers wait with
// different deadlines (the public API's /api/v1/stats has the router's 30 s,
// its Markdown pages and MCP tool 6 s), so the upstream fetch does not run on
// the context of whichever caller happens to start it: it runs on a detached
// context bounded by chainStatsFetchTimeout. A short-deadline caller that
// starts the fetch on a cold cache gives up at its own deadline without
// cancelling the fetch, and the callers that joined it still get the value,
// which is cached as usual.
func (p *CachingProvider) GetChainStats(ctx context.Context) (*types.ChainStats, error) {
	detached := context.WithoutCancel(ctx)
	return p.chainStats.GetCtx(ctx, "stats", func() (*types.ChainStats, error) {
		fetchCtx, cancel := context.WithTimeout(detached, chainStatsFetchTimeout)
		defer cancel()
		return p.DataProvider.GetChainStats(fetchCtx)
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
	if p.unverified == nil {
		return p.contract.Get(key, func() (*types.Contract, error) {
			return p.DataProvider.GetContract(ctx, address)
		})
	}
	if c, ok := p.unverified.lru.Get(key); ok {
		return c, nil
	}
	c, err := p.contract.Get(key, func() (*types.Contract, error) {
		c, err := p.DataProvider.GetContract(ctx, address)
		if err == nil && (c == nil || !c.IsVerified) {
			// An error keeps it out of the long-TTL cache; unwrapped below.
			return nil, notVerified{c}
		}
		return c, err
	})
	var nv notVerified
	if errors.As(err, &nv) {
		p.unverified.lru.Add(key, nv.c)
		return nv.c, nil
	}
	return c, err
}

// notVerified carries a GetContract answer past the contract cache unstored.
type notVerified struct{ c *types.Contract }

func (notVerified) Error() string { return "contract not verified" }

func (p *CachingProvider) InvalidateContract(address string) {
	key := strings.ToLower(address)
	p.contract.Delete(key)
	if p.unverified != nil {
		p.unverified.Delete(key)
	}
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
