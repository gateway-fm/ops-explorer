package authv2

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// With every private request slot taken, a request waits for none: it is
// refused. A read that carries a body is refused before admission and before
// its body is read.
func TestNativeIngressRefusesReadBodiesBeforeAdmission(t *testing.T) {
	s, _, _, _ := fixture(t)
	for i := 0; i < cap(s.slots); i++ {
		s.slots <- struct{}{}
	}
	boundary := s.Boundary(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}), nil)
	out := httptest.NewRecorder()
	boundary.ServeHTTP(out, req("GET", "/api/auth/status", nil, nil))
	if out.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /api/auth/status with every slot taken returned %d, want 503", out.Code)
	}
	request := req("GET", "/api/eth/addresses", neverRead{t}, nil)
	request.ContentLength = -1
	out = httptest.NewRecorder()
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
