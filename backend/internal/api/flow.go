package api

import (
	"errors"
	"net/http"
	"regexp"
	"time"

	"explorer/internal/ratelimit"
	"explorer/internal/txflow"
	"explorer/pkg/log"

	"github.com/go-chi/chi/v5"
)

var txHashPattern = regexp.MustCompile(`^0x[0-9a-fA-F]{64}$`)

// NormalizeTxHash adds a missing 0x prefix and reports whether the result is a
// well-formed transaction hash.
func NormalizeTxHash(hash string) (string, bool) {
	if len(hash) == 64 {
		hash = "0x" + hash
	}
	return hash, txHashPattern.MatchString(hash)
}

// IsNotFound reports whether a provider error means the resource does not exist
// (or, in privacy mode, is outside the caller's visibility).
func IsNotFound(err error) bool {
	return errors.Is(err, errProviderNotFound) || errors.Is(err, txflow.ErrNotFound)
}

// The /flow limit a server built without one gets (tests, nil config). The
// deployed defaults are config.DefaultFlowRateLimit and
// config.DefaultFlowRateLimitWindow, which a test keeps equal to these.
const (
	defaultFlowRateLimit       = 60
	defaultFlowRateLimitWindow = time.Minute
)

// flowRateLimiter returns the limiter for GET /transactions/{hash}/flow,
// building it on first use from s.cfg (zero values take the defaults).
// setupAPIRoutes runs once per mount (/api, /api/v1, /api/v2) and every mount
// gets this one limiter, so a client has one bucket whichever path it calls.
func (s *Server) flowRateLimiter() *ratelimit.Limiter {
	if s.flowLimiter != nil {
		return s.flowLimiter
	}
	limit, window := defaultFlowRateLimit, defaultFlowRateLimitWindow
	var key ratelimit.KeyConfig
	if s.cfg != nil {
		if s.cfg.FlowRateLimit > 0 {
			limit = s.cfg.FlowRateLimit
		}
		if s.cfg.FlowRateLimitWindow > 0 {
			window = s.cfg.FlowRateLimitWindow
		}
		key = s.cfg.RateLimitKey
	}
	s.flowLimiter = ratelimit.New(limit, window)
	key.Apply(s.flowLimiter)
	return s.flowLimiter
}

// handleGetTransactionFlow returns the transaction as ordered plain-language steps.
// It reads the indexer's stored data through the provider and never triggers a trace
// or an on-demand index of the block. For a transaction whose block is pruned from the
// index, the flow notes that steps may be missing (see txflow.Load).
func (s *Server) handleGetTransactionFlow(w http.ResponseWriter, r *http.Request) {
	hash, ok := NormalizeTxHash(chi.URLParam(r, "hash"))
	if !ok {
		http.Error(w, "invalid transaction hash", http.StatusBadRequest)
		return
	}
	currency := ""
	if s.cfg != nil {
		currency = s.cfg.NetworkCurrency
	}
	flow, err := txflow.Load(r.Context(), s.provider, hash, txflow.Options{Currency: currency})
	if err != nil {
		if IsNotFound(err) {
			http.Error(w, "transaction not found", http.StatusNotFound)
			return
		}
		// In privacy mode a provider error can quote the proxy URL, including
		// the impersonated user and org: log it redacted, never echo it.
		log.Error("transaction flow failed", "error", txflow.RedactedError(err))
		http.Error(w, txflow.ErrFlowUnavailable, http.StatusInternalServerError)
		return
	}
	writeJSON(w, flow)
}
