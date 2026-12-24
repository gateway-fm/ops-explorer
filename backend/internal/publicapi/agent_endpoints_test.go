package publicapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The agent endpoints are off unless SetAgentEndpoints(true): every path
// answers a plain 404, /mcp included even with keys configured, while the
// JSON API keeps working.
func TestAgentEndpoints_OffByDefault(t *testing.T) {
	s := NewServer(&mdProvider{}, nil, nil, 0, 100000, time.Minute)
	if err := s.SetMCPKeyHashes(mcpKeyHash(mcpTestKey)); err != nil {
		t.Fatal(err)
	}
	if s.AgentEndpointsEnabled() || s.MCPEnabled() {
		t.Fatal("agent endpoints on by default")
	}
	for _, path := range []string{"/llms.txt", "/llm.md", "/tx/" + mdTxHash + "/llm.md", "/stats/llm.md", "/nope/llm.md"} {
		w := mdGet(s, path)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", path, w.Code)
		}
		if ct := w.Header().Get("Content-Type"); strings.HasPrefix(ct, "text/markdown") {
			t.Errorf("%s: Markdown 404 while off (%s), want the plain one", path, ct)
		}
	}
	ts := httptest.NewServer(s.router)
	defer ts.Close()
	if resp := mcpPost(t, ts.URL, "Bearer "+mcpTestKey); resp.StatusCode != http.StatusNotFound {
		t.Errorf("/mcp with a valid key while off: status %d, want 404", resp.StatusCode)
	}
	if w := mdGet(s, "/health"); w.Code == http.StatusNotFound {
		t.Error("/health: 404, the JSON API must not be gated")
	}

	s.SetAgentEndpoints(true)
	if w := mdGet(s, "/llms.txt"); w.Code != http.StatusOK {
		t.Errorf("/llms.txt when on: status %d, want 200", w.Code)
	}
	if !s.MCPEnabled() {
		t.Error("MCP off with agent endpoints on and a key configured")
	}
}

func TestAgentEndpointsFromEnv(t *testing.T) {
	cases := []struct {
		env     map[string]string
		want    bool
		wantErr string
	}{
		{nil, false, ""},
		{map[string]string{"AGENT_ENDPOINTS": "false"}, false, ""},
		{map[string]string{"AGENT_ENDPOINTS": "true"}, true, ""},
		{map[string]string{"AGENT_ENDPOINTS": "true", "PRIVACY_MODE": "false"}, true, ""},
		{map[string]string{"AGENT_ENDPOINTS": "yes"}, false, "must be true or false"},
		{map[string]string{"AGENT_ENDPOINTS": "true", "PRIVACY_MODE": "true"}, false, "privacy mode"},
		{map[string]string{"AGENT_ENDPOINTS": "true", "PRIVACY_MODE": "1"}, false, "privacy mode"},
		{map[string]string{"AGENT_ENDPOINTS": "true", "PRIVACY_PROXY_URL": "http://privacy-proxy-backend:8080"}, false, "privacy mode"},
		{map[string]string{"AGENT_ENDPOINTS": "true", "EXPLORER_AUTH_PROTOCOL": "ops-v2"}, false, "privacy mode"},
		{map[string]string{"AGENT_ENDPOINTS": "true", "VITE_AUTH_PROTOCOL": "ops-v2"}, false, "privacy mode"},
		// Off is always allowed, privacy mode or not.
		{map[string]string{"PRIVACY_MODE": "true", "PRIVACY_PROXY_URL": "http://x"}, false, ""},
	}
	for _, c := range cases {
		got, err := AgentEndpointsFromEnv(func(k string) string { return c.env[k] })
		if c.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("%v: err %v, want one containing %q", c.env, err, c.wantErr)
			}
			if err != nil && strings.Contains(err.Error(), "privacy-proxy-backend") {
				t.Errorf("%v: error echoes the proxy URL: %v", c.env, err)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%v: got %v, %v; want %v, nil", c.env, got, err, c.want)
		}
	}
}
