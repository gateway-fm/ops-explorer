package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"explorer/internal/rpc"
	"explorer/internal/txflow"
)

// In privacy mode the Flow tab reads only through the Open Privacy Suite, as
// the viewer: every read the flow makes (the transaction, its lists, the
// contract and token lookups) carries the viewer's bearer and, in View as,
// goes under the impersonation prefix, so the suite redacts each one for the
// impersonated user. A read outside that scope fails the test.
func TestHandleGetTransactionFlowThroughPrivacyProxy(t *testing.T) {
	const (
		from  = "0x1111111111111111111111111111111111111111"
		to    = "0x2222222222222222222222222222222222222222"
		token = "0x3333333333333333333333333333333333333333"
	)
	viewAs := ImpersonationSession{TargetDID: "did:test:target", OrgID: "org-1"}
	cases := []struct {
		name    string
		session *ImpersonationSession
		prefix  string
		hidden  bool // the suite hides the transaction from this viewer
		want    int
	}{
		{"viewer", nil, "/api/v1/explorer/", false, http.StatusOK},
		{"view as", &viewAs, "/api/v1/admin/impersonate/did:test:target/in/org-1/api/v1/explorer/", false, http.StatusOK},
		{"view as, hidden from the target", &viewAs, "/api/v1/admin/impersonate/did:test:target/in/org-1/api/v1/explorer/", true, http.StatusNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var mu sync.Mutex
			var reads []string
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				reads = append(reads, r.URL.Path)
				mu.Unlock()
				if got := r.Header.Get("Authorization"); got != "Bearer viewer-jwt" {
					t.Errorf("%s: Authorization %q, want the viewer's bearer", r.URL.Path, got)
				}
				rest, ok := strings.CutPrefix(r.URL.Path, c.prefix)
				if !ok {
					t.Errorf("read outside the viewer's scope: %s", r.URL.Path)
					http.Error(w, "unscoped", http.StatusTeapot)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				switch {
				case rest == "transactions/"+flowTestHash && c.hidden:
					http.NotFound(w, r)
				case rest == "transactions/"+flowTestHash:
					_ = json.NewEncoder(w).Encode(map[string]any{"hash": flowTestHash, "from": from, "to": token, "value": "0", "status": 1})
				case rest == "transactions/"+flowTestHash+"/transfers":
					_ = json.NewEncoder(w).Encode([]map[string]any{{"txHash": flowTestHash, "tokenAddress": token, "from": from, "to": to, "value": "5", "tokenType": "ERC20", "transferType": "transfer"}})
				case rest == "transactions/"+flowTestHash+"/logs", rest == "transactions/"+flowTestHash+"/internal":
					_, _ = w.Write([]byte("[]"))
				case rest == "tokens/"+token:
					_ = json.NewEncoder(w).Encode(map[string]any{"address": token, "symbol": "TKN", "decimals": 0, "tokenType": "ERC20"})
				default:
					http.NotFound(w, r)
				}
			}))
			defer proxy.Close()

			req := hpChiReq(http.MethodGet, "/", map[string]string{"hash": flowTestHash})
			ctx := context.WithValue(req.Context(), rpc.ContextKeyAuthToken, "viewer-jwt")
			if c.session != nil {
				ctx = WithImpersonation(ctx, *c.session)
			}
			s := &Server{provider: NewProxyDataProvider(proxy.URL)}
			w := httptest.NewRecorder()
			s.handleGetTransactionFlow(w, req.WithContext(ctx))

			if w.Code != c.want {
				t.Fatalf("status %d, want %d: %s", w.Code, c.want, w.Body.String())
			}
			if len(reads) == 0 {
				t.Fatal("the flow made no reads through the suite")
			}
			if c.want != http.StatusOK {
				return
			}
			var f txflow.Flow
			if err := json.Unmarshal(w.Body.Bytes(), &f); err != nil {
				t.Fatal(err)
			}
			text := ""
			for _, st := range f.Steps {
				text += st.Text + "\n"
			}
			if !strings.Contains(text, "TKN") {
				t.Errorf("flow does not use the scoped token read: %s", text)
			}
			for _, want := range []string{"transactions/" + flowTestHash, "/transfers", "/logs", "/internal"} {
				found := false
				for _, p := range reads {
					if strings.HasSuffix(p, want) {
						found = true
					}
				}
				if !found {
					t.Errorf("no scoped read ending in %s; reads: %v", want, reads)
				}
			}
		})
	}
}
