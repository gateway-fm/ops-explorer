package cache

import (
	"context"
	"errors"
	"testing"

	"explorer/internal/api"
	"explorer/internal/types"
)

type contractErrFake struct {
	*api.DirectDBProvider
	calls    int
	contract *types.Contract
	err      error
}

func (f *contractErrFake) GetContract(_ context.Context, _ string) (*types.Contract, error) {
	f.calls++
	return f.contract, f.err
}

// During a verification-store outage, list pages poll and look up every
// address in their rows. A failed verification read must be answered from
// memory for a short while instead of reaching the indexer and the database
// again on every poll.
func TestGetContract_VerificationUnavailableIsRememberedBriefly(t *testing.T) {
	inner := &contractErrFake{err: api.ErrVerificationUnavailable}
	p := NewProvider(inner)
	ctx := context.Background()
	const addr = "0x6B7FED77A857E39510D19dD96a553B1387120D3E"

	for i := 0; i < 3; i++ {
		if _, err := p.GetContract(ctx, addr); !errors.Is(err, api.ErrVerificationUnavailable) {
			t.Fatalf("call %d: err = %v, want ErrVerificationUnavailable", i, err)
		}
	}
	if inner.calls != 1 {
		t.Fatalf("inner calls = %d, want 1 (later calls answered from memory)", inner.calls)
	}

	// A verification was just written: the next read must go through and see it.
	inner.err, inner.contract = nil, &types.Contract{IsVerified: true}
	p.InvalidateContract(addr)
	got, err := p.GetContract(ctx, addr)
	if err != nil || got == nil || !got.IsVerified {
		t.Fatalf("after invalidation = %v, %v; want the verified contract", got, err)
	}
	if inner.calls != 2 {
		t.Fatalf("inner calls = %d, want 2 after invalidation", inner.calls)
	}
}

// Only "verification unavailable" is remembered. Any other failure, including
// a cancelled or timed-out request (a client that went away), is still retried
// on the next call, so it never reaches other callers.
func TestGetContract_OtherErrorsAreNotRemembered(t *testing.T) {
	for _, innerErr := range []error{errors.New("indexer down"), context.Canceled, context.DeadlineExceeded} {
		inner := &contractErrFake{err: innerErr}
		p := NewProvider(inner)
		ctx := context.Background()

		for i := 0; i < 2; i++ {
			if _, err := p.GetContract(ctx, "0xabc"); !errors.Is(err, innerErr) {
				t.Fatalf("%v, call %d: err = %v, want %v", innerErr, i, err, innerErr)
			}
		}
		if inner.calls != 2 {
			t.Fatalf("%v: inner calls = %d, want 2 (not remembered)", innerErr, inner.calls)
		}
	}
}
