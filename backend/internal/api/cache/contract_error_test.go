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

// A failed contract read is never cached, whatever the error: there is no
// "unavailable" state that a read finishing after a verification write could
// store, and the first call after the store recovers sees the verified contract.
func TestGetContract_ErrorsAreNotCached(t *testing.T) {
	for _, innerErr := range []error{
		api.ErrVerificationUnavailable,
		errors.New("indexer down"),
		context.Canceled,
		context.DeadlineExceeded,
	} {
		inner := &contractErrFake{err: innerErr}
		p := NewProvider(inner)
		ctx := context.Background()
		const addr = "0x6B7FED77A857E39510D19dD96a553B1387120D3E"

		for i := 0; i < 2; i++ {
			if _, err := p.GetContract(ctx, addr); !errors.Is(err, innerErr) {
				t.Fatalf("%v, call %d: err = %v, want %v", innerErr, i, err, innerErr)
			}
		}
		if inner.calls != 2 {
			t.Fatalf("%v: inner calls = %d, want 2 (errors are not cached)", innerErr, inner.calls)
		}

		inner.err, inner.contract = nil, &types.Contract{IsVerified: true}
		got, err := p.GetContract(ctx, addr)
		if err != nil || got == nil || !got.IsVerified {
			t.Fatalf("%v: after recovery = %v, %v; want the verified contract", innerErr, got, err)
		}
	}
}
