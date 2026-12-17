package cache

import (
	"context"
	"testing"
	"time"

	"explorer/internal/api"
	"explorer/internal/types"
)

type contractFake struct {
	*api.DirectDBProvider
	calls    int
	contract *types.Contract
}

func (f *contractFake) GetContract(_ context.Context, _ string) (*types.Contract, error) {
	f.calls++
	return f.contract, nil
}

func TestInvalidateContractDropsCachedNotVerified(t *testing.T) {
	inner := &contractFake{}
	p := NewProvider(inner)
	ctx := context.Background()
	const checksummed = "0x6B7FED77A857E39510D19dD96a553B1387120D3E"

	got, err := p.GetContract(ctx, checksummed)
	if err != nil || got != nil {
		t.Fatalf("first GetContract = %v, %v; want nil, nil", got, err)
	}

	inner.contract = &types.Contract{IsVerified: true}
	if got, _ := p.GetContract(ctx, checksummed); got != nil {
		t.Fatalf("second GetContract should be served from cache, got %v", got)
	}
	if inner.calls != 1 {
		t.Fatalf("inner calls = %d, want 1 before invalidation", inner.calls)
	}

	p.InvalidateContract(checksummed)

	got, err = p.GetContract(ctx, checksummed)
	if err != nil || got == nil || !got.IsVerified {
		t.Fatalf("GetContract after invalidation = %v, %v; want verified contract", got, err)
	}
	if inner.calls != 2 {
		t.Fatalf("inner calls = %d, want 2 after invalidation", inner.calls)
	}
}

// With WithUnverifiedContractTTL, an answer that is not a verified contract
// expires after the short TTL, so a verification made by another process shows
// up then; a verified contract keeps the long TTL.
func TestUnverifiedContractShortTTL(t *testing.T) {
	inner := &contractFake{contract: &types.Contract{Address: "0xabc"}}
	p := NewProvider(inner, WithUnverifiedContractTTL(40*time.Millisecond))
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		if got, err := p.GetContract(ctx, "0xABC"); err != nil || got == nil || got.IsVerified {
			t.Fatalf("read %d: %v, %v; want the unverified contract", i, got, err)
		}
	}
	if inner.calls != 1 {
		t.Fatalf("inner calls = %d, want 1 within the short TTL", inner.calls)
	}

	inner.contract = &types.Contract{Address: "0xabc", IsVerified: true}
	time.Sleep(60 * time.Millisecond)
	if got, _ := p.GetContract(ctx, "0xabc"); got == nil || !got.IsVerified {
		t.Fatalf("after the short TTL: %v, want the verified contract", got)
	}
	time.Sleep(60 * time.Millisecond)
	if got, _ := p.GetContract(ctx, "0xabc"); got == nil || !got.IsVerified || inner.calls != 2 {
		t.Fatalf("verified contract: %v, inner calls %d; want it cached past the short TTL (2 calls)", got, inner.calls)
	}

	// Not a contract (nil) is short-lived too.
	inner.contract = nil
	if got, err := p.GetContract(ctx, "0xdef"); err != nil || got != nil {
		t.Fatalf("nil answer: %v, %v", got, err)
	}
	if _, err := p.GetContract(ctx, "0xdef"); err != nil || inner.calls != 3 {
		t.Fatalf("nil answer not cached: inner calls %d, want 3", inner.calls)
	}
}
