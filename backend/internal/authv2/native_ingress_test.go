package authv2

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNativeIngressKeepsProbesAvailable(t *testing.T) {
	s, _, _, _ := fixture(t)
	for i := 0; i < cap(s.slots); i++ {
		s.slots <- struct{}{}
	}
	boundary := s.Boundary(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}), nil)
	for path, want := range map[string]int{
		"/health/live": http.StatusNoContent, "/health/ready": http.StatusNoContent, "/api/auth/status": http.StatusServiceUnavailable,
	} {
		out := httptest.NewRecorder()
		boundary.ServeHTTP(out, req("GET", path, nil, nil))
		if out.Code != want {
			t.Fatalf("GET %s returned %d, want %d", path, out.Code, want)
		}
	}
	request := req("GET", "/api/eth/addresses", neverRead{t}, nil)
	request.ContentLength = -1
	out := httptest.NewRecorder()
	boundary.ServeHTTP(out, request)
	if out.Code != http.StatusBadRequest {
		t.Fatal("expected body-bearing read to be refused before admission")
	}
}

type neverRead struct{ t *testing.T }

func (r neverRead) Read([]byte) (int, error) {
	r.t.Fatal("read request body was not refused at ingress")
	return 0, io.EOF
}
