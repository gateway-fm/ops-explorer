package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"explorer/internal/ratelimit"
	"explorer/internal/txflow"
	"explorer/internal/types"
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

// The /flow limit has two keys.
//
// Anonymous callers are keyed on their address and counted before anything
// is read (flowRateLimit).
//
// A signed-in viewer is keyed on their account. Behind a load balancer or
// ingress every request reaches the API from the same proxy address, so an
// address key would give all users one bucket. The viewer key applies only
// with sign-in against the Open Privacy Suite (flowViewerKey), where the
// session cookie is also the bearer of every read the flow makes. It is
// counted only once the suite has accepted that session, by returning the
// transaction, and before the flow reads the transaction's lists or any token
// (viewerCountedSource). Without SSO_JWKS_URL the DID comes from the cookie
// unverified, so anyone can name any DID; counting after the suite's check
// means a forged session never touches a bucket (it cannot spend or read
// another user's budget, nor add keys): it is refused at its first read. In
// View as the cookie is the admin's, so the admin's budget is spent. Over the
// limit, a signed-in request still costs that one transaction read (an
// anonymous one costs none); the flow's other reads are not made.

// flowViewerKeyCtx carries a signed-in viewer's key from flowRateLimit to the
// handler.
type flowViewerKeyCtx struct{}

// errFlowRateLimited stops txflow.Load when a signed-in viewer is over the
// limit.
var errFlowRateLimited = errors.New("transaction flow: rate limit exceeded")

// flowViewerKey is the /flow limiter key of the signed-in viewer making r:
// "did:" and a digest of the caller's DID (fixed size, case-insensitive), or
// "" when there is none. GetAuthDID verifies the cookie's signature when
// SSO_JWKS_URL is set; a cookie that fails, expired or malformed, is no
// viewer. Without sign-in (standalone) nothing upstream checks the cookie, so
// it never chooses the key.
func (s *Server) flowViewerKey(r *http.Request) string {
	if s.ssoClient == nil || !s.ssoClient.IsEnabled() {
		return ""
	}
	if _, scoped := s.provider.(CallerScopedProvider); !scoped {
		return ""
	}
	did := s.GetAuthDID(r)
	if did == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.ToLower(did)))
	return "did:" + hex.EncodeToString(sum[:16])
}

// flowRateLimit is the /flow limiter middleware: anonymous callers are counted
// here, by address; a signed-in viewer's key is handed to the handler, which
// counts it after the suite has accepted the session.
func (s *Server) flowRateLimit(next http.Handler) http.Handler {
	byAddress := s.flowRateLimiter().Middleware(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if key := s.flowViewerKey(r); key != "" {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), flowViewerKeyCtx{}, key)))
			return
		}
		byAddress.ServeHTTP(w, r)
	})
}

// viewerCountedSource counts a signed-in viewer's flow once the transaction
// read has succeeded, and stops the flow there when they are over the limit.
// txflow.Load reads the transaction first and nothing else until it has it.
type viewerCountedSource struct {
	txflow.Source
	limiter  *ratelimit.Limiter
	key      string
	decision *ratelimit.Decision
}

func (v *viewerCountedSource) GetTransaction(ctx context.Context, hash string) (*types.Transaction, error) {
	tx, err := v.Source.GetTransaction(ctx, hash)
	if err != nil || tx == nil {
		return tx, err
	}
	d := v.limiter.Take(v.key)
	v.decision = &d
	if !d.Allowed() {
		return nil, errFlowRateLimited
	}
	return tx, nil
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
	var src txflow.Source = s.provider
	var counted *viewerCountedSource
	if key, ok := r.Context().Value(flowViewerKeyCtx{}).(string); ok {
		counted = &viewerCountedSource{Source: s.provider, limiter: s.flowRateLimiter(), key: key}
		src = counted
	}
	flow, err := txflow.Load(r.Context(), src, hash, txflow.Options{Currency: currency})
	if counted != nil && counted.decision != nil {
		counted.decision.WriteHeaders(w)
	}
	if err != nil {
		if errors.Is(err, errFlowRateLimited) && counted != nil && counted.decision != nil {
			counted.decision.Reject(w)
			return
		}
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
