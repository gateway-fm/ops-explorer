package config

import (
	"os"
	"testing"
	"time"
)

// GET /api/transactions/{hash}/flow is rate limited per client:
// FLOW_RATE_LIMIT requests per FLOW_RATE_LIMIT_WINDOW, the client told apart
// by RATE_LIMIT_TRUSTED_PROXIES / RATE_LIMIT_TRUSTED_HOPS (the public API's
// settings). An invalid value stops startup.

func TestLoadFlowRateLimitDefaults(t *testing.T) {
	tcIsolate(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.FlowRateLimit != DefaultFlowRateLimit || cfg.FlowRateLimitWindow != DefaultFlowRateLimitWindow {
		t.Fatalf("got %d per %s, want %d per %s", cfg.FlowRateLimit, cfg.FlowRateLimitWindow, DefaultFlowRateLimit, DefaultFlowRateLimitWindow)
	}
	if DefaultFlowRateLimit != 60 || DefaultFlowRateLimitWindow != time.Minute {
		t.Fatalf("documented default is 60 per minute, got %d per %s", DefaultFlowRateLimit, DefaultFlowRateLimitWindow)
	}
	k := cfg.RateLimitKey
	if len(k.TrustedProxies) != 0 || k.HopsSet {
		t.Fatalf("RateLimitKey %+v, want the default", k)
	}
}

func TestLoadFlowRateLimitOverrides(t *testing.T) {
	tcIsolate(t)
	t.Setenv("FLOW_RATE_LIMIT", "15")
	t.Setenv("FLOW_RATE_LIMIT_WINDOW", "30s")
	t.Setenv("RATE_LIMIT_TRUSTED_PROXIES", "10.0.0.0/8, 192.0.2.1")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.FlowRateLimit != 15 || cfg.FlowRateLimitWindow != 30*time.Second {
		t.Fatalf("got %d per %s", cfg.FlowRateLimit, cfg.FlowRateLimitWindow)
	}
	if len(cfg.RateLimitKey.TrustedProxies) != 2 {
		t.Fatalf("RateLimitKey %+v", cfg.RateLimitKey)
	}

	tcIsolate(t)
	t.Setenv("RATE_LIMIT_TRUSTED_PROXIES", "")
	t.Setenv("RATE_LIMIT_TRUSTED_HOPS", "2")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.RateLimitKey.HopsSet || cfg.RateLimitKey.TrustedHops != 2 {
		t.Fatalf("RateLimitKey %+v, want 2 hops", cfg.RateLimitKey)
	}
}

func TestLoadRejectsInvalidFlowRateLimit(t *testing.T) {
	for _, c := range []struct{ key, value string }{
		{"FLOW_RATE_LIMIT", "0"},
		{"FLOW_RATE_LIMIT", "-5"},
		{"FLOW_RATE_LIMIT", "lots"},
		{"FLOW_RATE_LIMIT", "1.5"},
		{"FLOW_RATE_LIMIT_WINDOW", "0s"},
		{"FLOW_RATE_LIMIT_WINDOW", "-1m"},
		{"FLOW_RATE_LIMIT_WINDOW", "60"},
		{"FLOW_RATE_LIMIT_WINDOW", "500ms"},
		{"RATE_LIMIT_TRUSTED_PROXIES", "10.0.0.0/40"},
		{"RATE_LIMIT_TRUSTED_HOPS", "-1"},
		{"RATE_LIMIT_TRUSTED_HOPS", "two"},
	} {
		t.Run(c.key+"="+c.value, func(t *testing.T) {
			tcIsolate(t)
			t.Setenv(c.key, c.value)
			if _, err := Load(); err == nil {
				t.Fatalf("Load with %s=%q: want an error", c.key, c.value)
			}
		})
	}
}

// Compose passes these through as empty strings when the operator sets
// nothing; empty must mean the default, not an error.
func TestLoadFlowRateLimitEmptyIsDefault(t *testing.T) {
	tcIsolate(t)
	for _, k := range []string{"FLOW_RATE_LIMIT", "FLOW_RATE_LIMIT_WINDOW", "RATE_LIMIT_TRUSTED_PROXIES", "RATE_LIMIT_TRUSTED_HOPS"} {
		t.Setenv(k, "")
	}
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.FlowRateLimit != DefaultFlowRateLimit || cfg.FlowRateLimitWindow != DefaultFlowRateLimitWindow || cfg.RateLimitKey.HopsSet {
		t.Fatalf("got %d per %s, key %+v", cfg.FlowRateLimit, cfg.FlowRateLimitWindow, cfg.RateLimitKey)
	}
}

// An empty line in a .env file means the default too (viper does not apply
// its empty-environment rule to config-file values).
func TestLoadFlowRateLimitEmptyInDotEnvIsDefault(t *testing.T) {
	tcIsolate(t)
	env := "FLOW_RATE_LIMIT=\nFLOW_RATE_LIMIT_WINDOW=\nRATE_LIMIT_TRUSTED_PROXIES=\nRATE_LIMIT_TRUSTED_HOPS=\n"
	if err := os.WriteFile(".env", []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.FlowRateLimit != DefaultFlowRateLimit || cfg.FlowRateLimitWindow != DefaultFlowRateLimitWindow || cfg.RateLimitKey.HopsSet {
		t.Fatalf("got %d per %s, key %+v", cfg.FlowRateLimit, cfg.FlowRateLimitWindow, cfg.RateLimitKey)
	}
}

// A .env value is honoured like an environment variable.
func TestLoadFlowRateLimitFromDotEnv(t *testing.T) {
	tcIsolate(t)
	if err := os.WriteFile(".env", []byte("FLOW_RATE_LIMIT=7\nFLOW_RATE_LIMIT_WINDOW=10s\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.FlowRateLimit != 7 || cfg.FlowRateLimitWindow != 10*time.Second {
		t.Fatalf("got %d per %s", cfg.FlowRateLimit, cfg.FlowRateLimitWindow)
	}
}
