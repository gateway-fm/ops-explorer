package cache

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"explorer/internal/api"
	"explorer/internal/types"
)

// coldStatsFake answers GetChainStats once release is closed, or fails with
// its context's error if that context ends first, as a real upstream does.
type coldStatsFake struct {
	*api.DirectDBProvider
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
}

func (f *coldStatsFake) GetChainStats(ctx context.Context) (*types.ChainStats, error) {
	if f.calls.Add(1) == 1 {
		close(f.started)
	}
	select {
	case <-f.release:
		return &types.ChainStats{TotalBlocks: 7}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// A short-deadline caller that starts the stats fetch on a cold cache gives up
// at its own deadline without cancelling the fetch: a longer caller that
// joined still gets the value, the upstream is read once, and the value is
// cached for the next caller.
func TestGetChainStats_ShortCallerDoesNotCancelTheSharedFetch(t *testing.T) {
	f := &coldStatsFake{started: make(chan struct{}), release: make(chan struct{})}
	p := NewProvider(f)

	shortCtx, cancelShort := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancelShort()
	shortErr := make(chan error, 1)
	go func() {
		_, err := p.GetChainStats(shortCtx)
		shortErr <- err
	}()
	<-f.started

	type result struct {
		st  *types.ChainStats
		err error
	}
	long := make(chan result, 1)
	go func() {
		st, err := p.GetChainStats(context.Background())
		long <- result{st, err}
	}()

	select {
	case err := <-shortErr:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("short caller: err %v, want DeadlineExceeded", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("short caller waited past its own deadline")
	}
	// Past the short caller's deadline: the fetch must still be running.
	time.Sleep(20 * time.Millisecond)
	close(f.release)

	select {
	case r := <-long:
		if r.err != nil || r.st == nil || r.st.TotalBlocks != 7 {
			t.Fatalf("joined caller: stats %+v err %v, want the fetched stats", r.st, r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("joined caller did not get the stats")
	}

	st, err := p.GetChainStats(context.Background())
	if err != nil || st == nil || st.TotalBlocks != 7 {
		t.Fatalf("next caller: stats %+v err %v, want the cached stats", st, err)
	}
	if n := f.calls.Load(); n != 1 {
		t.Errorf("upstream read %d times, want 1 (shared, then cached)", n)
	}
}

// A caller whose context is already done gets its error without starting a
// fetch.
func TestGetChainStats_DoneCallerStartsNoFetch(t *testing.T) {
	f := &coldStatsFake{started: make(chan struct{}), release: make(chan struct{})}
	close(f.release)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewProvider(f).GetChainStats(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v, want Canceled", err)
	}
	if n := f.calls.Load(); n != 0 {
		t.Errorf("upstream read %d times, want 0", n)
	}
}

// A panicking fetch fails the callers with an error instead of stopping the
// process from DoChan's own goroutine.
func TestTTLCacheGetCtxPanicBecomesError(t *testing.T) {
	c := New[string](8, time.Minute)
	_, err := c.GetCtx(context.Background(), "k", func() (string, error) { panic("boom") })
	if err == nil {
		t.Fatal("want an error from a panicking fetch")
	}
	if v, err := c.GetCtx(context.Background(), "k", func() (string, error) { return "v", nil }); err != nil || v != "v" {
		t.Fatalf("after a panic: %q, %v; want a fresh fetch", v, err)
	}
}
