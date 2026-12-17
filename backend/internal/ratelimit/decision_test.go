package ratelimit

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Take counts one request against a key for callers that decide the key, or
// the moment to count, themselves; WriteHeaders and Reject answer the way
// Middleware does.
func TestLimiterTake(t *testing.T) {
	rl := New(2, time.Minute)

	for i := 1; i <= 2; i++ {
		d := rl.Take("acct:a")
		if !d.Allowed() {
			t.Fatalf("request %d: not allowed", i)
		}
		w := httptest.NewRecorder()
		d.WriteHeaders(w)
		if got := w.Header().Get("X-RateLimit-Remaining"); got != strconv.Itoa(2-i) {
			t.Errorf("request %d: X-RateLimit-Remaining %q", i, got)
		}
		if got := w.Header().Get("X-RateLimit-Limit"); got != "2" {
			t.Errorf("request %d: X-RateLimit-Limit %q", i, got)
		}
	}

	d := rl.Take("acct:a")
	if d.Allowed() {
		t.Fatal("third request allowed")
	}
	w := httptest.NewRecorder()
	d.WriteHeaders(w)
	d.Reject(w)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("Reject wrote %d", w.Code)
	}
	if secs, err := strconv.Atoi(w.Header().Get("Retry-After")); err != nil || secs < 1 || secs > 60 {
		t.Errorf("Retry-After %q", w.Header().Get("Retry-After"))
	}
	if body := strings.TrimSpace(w.Body.String()); body != `{"error":"rate limit exceeded"}` {
		t.Errorf("body %q", body)
	}

	// Keys are independent, and Take shares buckets with Middleware's keys.
	if !rl.Take("acct:b").Allowed() {
		t.Fatal("another key: not allowed")
	}
	h := rl.Middleware(tcOKHandler())
	if w := tcDoReq(h, "203.0.113.7:1"); w.Code != http.StatusOK {
		t.Fatalf("address key through Middleware: %d", w.Code)
	}
	if !rl.Take("203.0.113.7").Allowed() {
		t.Fatal("the same address through Take: second of two should be allowed")
	}
	if w := tcDoReq(h, "203.0.113.7:1"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("third request for that address: %d, want 429", w.Code)
	}
}
