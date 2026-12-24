package authv2

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"explorer/internal/ratelimit"
)

// An HTTP/1 request that declares a body and is refused before the ingress
// reads that body gets its refusal at once, with Connection: close, and its
// connection ends: the server never waits for body bytes the client may not
// send. A request whose body was read, or that has none, keeps its connection.
func TestBoundaryClosesConnectionsOfRefusedUnreadBodies(t *testing.T) {
	src, _, _ := testSource(t, "https://app.test", "https://ops.test")
	post := func(headers string) string {
		return "POST /api/auth/login HTTP/1.1\r\nHost: app.test\r\nContent-Type: application/json\r\n" + headers + "\r\n"
	}
	fillBodySlots := func(s *Service) {
		for i := 0; i < cap(s.bodySlots); i++ {
			s.bodySlots <- struct{}{}
		}
	}
	exhaustLimit := func(s *Service) {
		key := s.ingress.ClientKey(&http.Request{RemoteAddr: "127.0.0.1:1", Header: http.Header{}})
		s.ingress.Take(key)
	}
	cases := []struct {
		name    string
		prepare func(*Service)
		request string
		status  int
		closes  bool
	}{
		{"read that declares a body", nil, "GET /api/auth/status HTTP/1.1\r\nHost: app.test\r\nContent-Length: 1\r\n\r\n", 400, true},
		{"origin not allowed", nil, post("Origin: https://other.test\r\nContent-Length: 1\r\n"), 403, true},
		{"over the request limit", exhaustLimit, post("Origin: https://app.test\r\nContent-Length: 1\r\n"), 429, true},
		{"over the request limit, chunked", exhaustLimit, post("Origin: https://app.test\r\nTransfer-Encoding: chunked\r\n"), 429, true},
		{"body pool full", fillBodySlots, post("Origin: https://app.test\r\nContent-Length: 1\r\n"), 503, true},
		{"body read", nil, post("Origin: https://app.test\r\nContent-Length: 1\r\n") + "x", 204, false},
		{"no body", nil, "GET /api/auth/status HTTP/1.1\r\nHost: app.test\r\n\r\n", 204, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s := &Service{source: src, store: &store{source: src}, slots: make(chan struct{}, 4), bodySlots: make(chan struct{}, 4), ingress: ratelimit.NewBounded(ctx, 1, time.Minute, 16)}
			if tc.prepare != nil {
				tc.prepare(s)
			}
			srv := httptest.NewUnstartedServer(s.Boundary(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}), func(string, string) bool { return true }))
			srv.Config.ReadTimeout = 10 * time.Second
			srv.Start()
			defer srv.Close()
			conn, err := net.Dial("tcp", srv.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err = conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err = io.WriteString(conn, tc.request); err != nil {
				t.Fatal(err)
			}
			in := bufio.NewReader(conn)
			resp, err := http.ReadResponse(in, nil)
			if err != nil {
				t.Fatalf("no response while the declared body is unsent: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != tc.status {
				t.Fatalf("status %d, want %d", resp.StatusCode, tc.status)
			}
			if resp.Close != tc.closes {
				t.Fatalf("Connection: close = %v, want %v", resp.Close, tc.closes)
			}
			if !tc.closes {
				return
			}
			if _, err = in.ReadByte(); err != io.EOF {
				t.Fatalf("connection still open after the refusal: %v", err)
			}
		})
	}
}
