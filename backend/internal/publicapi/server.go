package publicapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"explorer/internal/api"
	"explorer/internal/chaininfo"
	"explorer/pkg/log"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/rs/cors"
)

// Server is the public API server that exposes read-only endpoints.
type Server struct {
	provider    api.DataProvider
	chainInfo   *chaininfo.Service
	port        int
	rateLimiter *RateLimiter
	router      *chi.Mux
	site        SiteInfo
	mcpKeys     [][]byte // SHA-256 digests of the accepted MCP keys
	// agentEndpoints turns on /llm.md, /llms.txt and /mcp (AGENT_ENDPOINTS).
	// Off by default: those paths answer 404 until it is set.
	agentEndpoints bool
	// privacyMode: the deployment reads chain data through the Open Privacy
	// Suite. This service reads the indexer directly, past it, so it then
	// serves no chain data at all (see SetPrivacyMode).
	privacyMode bool
	// mdStatsTimeout overrides the stats read bound in tests; 0 = default.
	mdStatsTimeout time.Duration
}

// NewServer creates a new public API server. The gasTracker parameter
// is retained for call-site compatibility but is ignored — gas prices
// are served via provider.GetGasPrices now.
func NewServer(provider api.DataProvider, gasTracker any, chainInfo *chaininfo.Service, port int, rateLimit int, rateWindow time.Duration) *Server {
	_ = gasTracker
	s := &Server{
		provider:    provider,
		chainInfo:   chainInfo,
		port:        port,
		rateLimiter: NewRateLimiter(rateLimit, rateWindow),
		router:      chi.NewRouter(),
	}
	s.setupRoutes()
	return s
}

func (s *Server) setupRoutes() {
	s.router.Use(log.HTTPMiddleware)
	s.router.Use(middleware.Recoverer)
	s.router.Use(middleware.Timeout(30 * time.Second))

	// `/llm.md` pages are read by agents, not browsers: they also allow GET from
	// any origin, like the JSON API below.
	corsOpts := cors.Options{
		AllowOriginFunc: func(origin string) bool { return true },
		AllowedMethods:  []string{"GET", "OPTIONS"},
		AllowedHeaders:  []string{"Accept", "Content-Type"},
	}
	c := cors.New(corsOpts)
	s.router.Use(c.Handler)

	s.router.Use(s.rateLimiter.Middleware)

	s.router.Get("/health", s.handleHealthCheck)
	// Agent endpoints: 404 unless AGENT_ENDPOINTS=true (SetAgentEndpoints).
	s.router.Group(func(r chi.Router) {
		r.Use(s.requireAgentEndpoints)
		s.setupMarkdownRoutes(r)
		// MCP for AI agents: API key required, 404 while no key is configured.
		r.Handle("/mcp", s.mcpHandler())
	})
	s.router.NotFound(s.handleNotFound)
	s.router.Get("/version", s.handleVersion)

	s.router.Route("/api/v1", func(r chi.Router) {
		r.Get("/version", s.handleVersion)
		// Node metadata (chain ID, latest block, client version); the Explorer
		// API serves the same to every caller, so it stays on in privacy mode.
		r.Get("/chain-info", s.handleGetChainInfo)

		// Everything below reads the indexer: 404 in privacy mode.
		r.Group(func(r chi.Router) {
			r.Use(s.requireStandalone)
			s.setupChainDataRoutes(r)
		})
	})
}

// setupChainDataRoutes registers the /api/v1 routes that read the indexer.
func (s *Server) setupChainDataRoutes(r chi.Router) {
	r.Get("/openapi.json", s.handleOpenAPISpec)

	// Blocks
	r.Get("/blocks", s.handleGetBlocks)
	r.Get("/blocks/latest", s.handleGetLatestBlock)
	r.Get("/blocks/{number}", s.handleGetBlock)

	// Transactions
	r.Get("/transactions", s.handleGetTransactions)
	r.Get("/transactions/{hash}", s.handleGetTransaction)
	r.Get("/transactions/{hash}/logs", s.handleGetTransactionLogs)
	r.Get("/transactions/{hash}/transfers", s.handleGetTransactionTransfers)
	r.Get("/transactions/{hash}/internal", s.handleGetTransactionInternalTxs)
	r.Get("/transactions/{hash}/flow", s.handleGetTransactionFlow)

	// Addresses
	r.Get("/addresses/{address}", s.handleGetAddress)
	r.Get("/addresses/{address}/transactions", s.handleGetAddressTransactions)
	r.Get("/addresses/{address}/transfers", s.handleGetAddressTransfers)
	r.Get("/addresses/{address}/balances", s.handleGetAddressTokenBalances)
	r.Get("/addresses/{address}/internal", s.handleGetAddressInternalTxs)
	r.Get("/addresses/{address}/logs", s.handleGetAddressLogs)
	r.Get("/addresses/{address}/contract", s.handleGetContract)

	// Tokens
	r.Get("/tokens", s.handleGetTokens)
	r.Get("/tokens/{address}", s.handleGetToken)
	r.Get("/tokens/{address}/holders", s.handleGetTokenHolders)
	r.Get("/tokens/{address}/transfers", s.handleGetTokenTransfers)

	// Token Transfers
	r.Get("/token-transfers", s.handleGetAllTransfers)

	// Accounts
	r.Get("/accounts", s.handleGetAccounts)

	// Search
	r.Get("/search", s.handleSearch)
	r.Get("/search/suggestions", s.handleSearchSuggestions)

	// Stats
	r.Get("/stats", s.handleGetStats)
	r.Get("/stats/tx-history", s.handleGetTransactionHistory)
	r.Get("/gas", s.handleGetGasPrices)
	r.Get("/sync", s.handleGetSyncStatus)

	// Charts
	r.Route("/charts", func(r chi.Router) {
		r.Get("/counters", s.handleGetChartCounters)
		r.Get("/lines", s.handleGetChartLines)
		r.Get("/lines/{id}", s.handleGetChartLine)
	})
}

// SetTrustedProxyHops sets how many proxies in front of the public API append
// the caller's address to X-Forwarded-For; the rate limiter keys on the entry
// the outermost one appended. 0 = clients connect directly (key on the peer).
// Applies to every peer, replacing the default (one hop, trusted only from
// loopback, private and shared-address peers).
func (s *Server) SetTrustedProxyHops(n int) { s.rateLimiter.SetTrustedHops(n) }

// SetTrustedProxies sets the proxy prefixes whose X-Forwarded-For entries the
// rate limiter trusts; a non-empty list takes precedence over the hop count.
func (s *Server) SetTrustedProxies(p []netip.Prefix) { s.rateLimiter.SetTrustedProxies(p) }

// SetAgentEndpoints turns the agent endpoints (/llm.md pages, /llms.txt and
// /mcp) on or off. Off by default. Call before serving; see
// AgentEndpointsFromEnv for the startup checks.
func (s *Server) SetAgentEndpoints(on bool) { s.agentEndpoints = on }

// AgentEndpointsEnabled reports whether the agent endpoints are served: never
// in privacy mode.
func (s *Server) AgentEndpointsEnabled() bool { return s.agentEndpoints && !s.privacyMode }

// requireAgentEndpoints answers 404 while the agent endpoints are off, or in
// privacy mode, the same answer as a path that does not exist.
func (s *Server) requireAgentEndpoints(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.AgentEndpointsEnabled() {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// SetPrivacyMode marks a deployment that reads chain data through the Open
// Privacy Suite. This service reads the indexer directly, past the suite's
// redaction, so in privacy mode it serves only /health, /version,
// /api/v1/version and /api/v1/chain-info; every other path, the agent
// endpoints included, answers 404. Call before serving; see
// PrivacyModeFromEnv.
func (s *Server) SetPrivacyMode(on bool) { s.privacyMode = on }

// requireStandalone answers 404 in privacy mode, the same answer as a path
// that does not exist.
func (s *Server) requireStandalone(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.privacyMode {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// PrivacyModeFromEnv reports privacy mode: PRIVACY_MODE set to anything but
// "false", or PRIVACY_PROXY_URL set (the same rule as the frontend image's
// entrypoint).
func PrivacyModeFromEnv(getenv func(string) string) bool {
	if pm := strings.TrimSpace(getenv("PRIVACY_MODE")); pm != "" && pm != "false" {
		return true
	}
	return strings.TrimSpace(getenv("PRIVACY_PROXY_URL")) != ""
}

// AgentEndpointsFromEnv reads AGENT_ENDPOINTS ("true" or "false", unset =
// false). It refuses "true" in privacy mode (PRIVACY_MODE set to anything but
// "false", or PRIVACY_PROXY_URL set): the public-api reads the indexer
// directly, past the Open Privacy Suite, so serving these pages there would
// bypass redaction. Same rule as the frontend image's entrypoint.
func AgentEndpointsFromEnv(getenv func(string) string) (bool, error) {
	switch v := strings.TrimSpace(getenv("AGENT_ENDPOINTS")); v {
	case "", "false":
		return false, nil
	case "true":
	default:
		return false, fmt.Errorf("AGENT_ENDPOINTS must be true or false, got %q", v)
	}
	if pm := strings.TrimSpace(getenv("PRIVACY_MODE")); pm != "" && pm != "false" {
		return false, fmt.Errorf("AGENT_ENDPOINTS=true is not allowed in privacy mode (PRIVACY_MODE=%s)", pm)
	}
	if strings.TrimSpace(getenv("PRIVACY_PROXY_URL")) != "" {
		return false, errors.New("AGENT_ENDPOINTS=true is not allowed in privacy mode (PRIVACY_PROXY_URL is set)")
	}
	return true, nil
}

// Start starts the HTTP server, blocking until the context is cancelled.
func (s *Server) Start(ctx context.Context) error {
	if s.chainInfo != nil {
		go s.chainInfo.Start(ctx)
	}

	srv := &http.Server{
		Addr:    fmt.Sprintf(":%d", s.port),
		Handler: s.router,
		// Aikido SAST (severity 65 / medium): the public-API listener is
		// internet-facing once deployed; without a header-read deadline it's
		// vulnerable to slowloris-style header-trickle DoS where a client
		// holds a TCP connection by sending one byte at a time. 5s is
		// generous for any legitimate client (HTTP headers are <1KB in
		// practice) and tight enough that slow attackers get pruned. We
		// don't set ReadTimeout / WriteTimeout because some explorer
		// endpoints stream large block ranges and would tail off legit
		// long reads; ReadHeaderTimeout alone closes the slowloris path
		// without affecting payload throughput.
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shutdownCtx)
	}()

	return srv.ListenAndServe()
}
