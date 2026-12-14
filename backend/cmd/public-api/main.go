//go:build !privacy

package main

import (
	"context"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"explorer/internal/api"
	"explorer/internal/api/cache"
	"explorer/internal/api/indexerclient"
	"explorer/internal/chaininfo"
	"explorer/internal/db"
	"explorer/internal/publicapi"
	"explorer/internal/rpc"
	"explorer/internal/version"
	"explorer/pkg/log"
)

func main() {
	// Emit the build identity first thing so every deployment's logs say
	// exactly which binary is running. Values are injected via -ldflags at
	// build time; a plain `go build` logs version=dev.
	log.Info("build info", "version", version.Version, "commit", version.Commit, "built", version.BuildTime)

	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		log.Fatal("DATABASE_URL is required")
	}

	rpcURL := os.Getenv("RPC_URL")
	if rpcURL == "" {
		log.Fatal("RPC_URL is required")
	}

	port := 8082
	if p := os.Getenv("PUBLIC_API_PORT"); p != "" {
		if v, err := strconv.Atoi(p); err == nil {
			port = v
		}
	}

	rateLimit := 100
	if rl := os.Getenv("RATE_LIMIT"); rl != "" {
		if v, err := strconv.Atoi(rl); err == nil {
			rateLimit = v
		}
	}

	rateWindow := 1 * time.Minute
	if rw := os.Getenv("RATE_LIMIT_WINDOW"); rw != "" {
		if d, err := time.ParseDuration(rw); err == nil {
			rateWindow = d
		}
	}

	// Proxies in front of the service that append to X-Forwarded-For (an
	// ingress gateway, the frontend's nginx). The rate limiter keys on the
	// address the outermost one appended; 0 = key on the TCP peer.
	trustedHops := publicapi.DefaultTrustedHops
	if v := os.Getenv("RATE_LIMIT_TRUSTED_HOPS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			trustedHops = n
		} else {
			log.Fatal("RATE_LIMIT_TRUSTED_HOPS must be a whole number >= 0", "value", v)
		}
	}

	// RATE_LIMIT_TRUSTED_PROXIES: comma-separated CIDRs (or IPs) of the
	// proxies in front of the service. When set, X-Forwarded-For is read only
	// from those peers and walked right to left past them; the hop count
	// above is then ignored. Unset keeps the hop-count behaviour.
	trustedProxies, err := publicapi.ParseTrustedProxies(os.Getenv("RATE_LIMIT_TRUSTED_PROXIES"))
	if err != nil {
		log.Fatal("RATE_LIMIT_TRUSTED_PROXIES is not valid", "error", err)
	}
	if len(trustedProxies) > 0 && os.Getenv("RATE_LIMIT_TRUSTED_HOPS") != "" {
		log.Warn("RATE_LIMIT_TRUSTED_HOPS is ignored because RATE_LIMIT_TRUSTED_PROXIES is set")
	}

	// Agent endpoints (/llm.md pages, /llms.txt, /mcp): off unless
	// AGENT_ENDPOINTS=true, and refused in privacy mode (PRIVACY_MODE or
	// PRIVACY_PROXY_URL set), since this service reads the indexer directly.
	// The frontend's nginx applies the same switch in front of it.
	agentEndpoints, err := publicapi.AgentEndpointsFromEnv(os.Getenv)
	if err != nil {
		log.Fatal("refusing to start", "error", err)
	}

	database, err := db.New(databaseURL)
	if err != nil {
		log.Fatal("failed to connect to database", "error", err)
	}
	defer database.Close()

	if err := database.Migrate(); err != nil {
		log.Fatal("failed to run migrations", "error", err)
	}

	rpcClient, err := rpc.New(rpcURL)
	if err != nil {
		log.Fatal("failed to create rpc client", "error", err)
	}

	indexerURL := os.Getenv("INDEXER_URL")
	if indexerURL == "" {
		log.Fatal("INDEXER_URL is required — public-api reads chain data from chain-indexer (RD-855 Phase 6)")
	}
	fallback := api.NewDirectDBProvider(database, rpcClient, nil)
	dataProvider, err := indexerclient.New(indexerclient.Config{IndexerURL: indexerURL}, fallback)
	if err != nil {
		log.Fatal("failed to construct indexerclient provider", "error", err)
	}
	// The public-api reads the indexer directly, never a caller-scoped
	// (privacy-mode) provider, so the argument-keyed cache the api uses in
	// standalone mode is safe here too: contract lookups, stats, the
	// latest blocks and transactions, and gas prices are read once per TTL
	// instead of once per request. ENABLE_PROVIDER_CACHE=false turns it off,
	// as for the api.
	var provider api.DataProvider = dataProvider
	if providerCacheEnabled() {
		// This process never sees a verification happen (the api serves
		// them), so answers that are not a verified contract live only 30 s:
		// a new verification shows up here within that, not 5 minutes.
		provider = cache.NewProvider(dataProvider, cache.WithUnverifiedContractTTL(30*time.Second))
	}
	log.Info("provider cache", "enabled", providerCacheEnabled())
	chainInfo := chaininfo.NewService(rpcClient, 10*time.Minute)
	// RD-1031 (Option B): surface the privacy-proxy public base URL only as a
	// hint for the MetaMask setup dialog's jwt-injector --upstream field — NOT
	// a wallet RPC target. Stored WITHOUT a "/rpc" suffix; omitted when unset.
	if publicURL := strings.TrimSpace(os.Getenv("PRIVACY_PROXY_PUBLIC_URL")); publicURL != "" {
		chainInfo.SetPrivacyProxyPublicURL(strings.TrimSuffix(publicURL, "/"))
	}

	server := publicapi.NewServer(provider, nil, chainInfo, port, rateLimit, rateWindow)
	server.SetTrustedProxyHops(trustedHops)
	server.SetTrustedProxies(trustedProxies)
	// Title, currency and link origin of the `/llm.md` pages; the currency also
	// names the native coin in transaction flow text. All optional.
	// NETWORK_NAME / NETWORK_CURRENCY are the compose inputs the frontend's
	// VITE_NETWORK_NAME / VITE_NETWORK_CURRENCY come from, passed to this
	// service too; without EXPLORER_PUBLIC_URL, links use the request's host.
	server.SetSiteInfo(publicapi.SiteInfo{
		NetworkName:    os.Getenv("NETWORK_NAME"),
		CurrencySymbol: os.Getenv("NETWORK_CURRENCY"),
		PublicURL:      os.Getenv("EXPLORER_PUBLIC_URL"),
	})
	server.SetAgentEndpoints(agentEndpoints)
	log.Info("agent endpoints", "enabled", agentEndpoints)
	// MCP server at /mcp: comma-separated SHA-256 hex digests of the accepted
	// API keys. Unset (or AGENT_ENDPOINTS off) = /mcp is off. The keys
	// themselves are never configured.
	if err := server.SetMCPKeyHashes(os.Getenv("MCP_API_KEY_SHA256")); err != nil {
		log.Fatal("MCP_API_KEY_SHA256 is not valid", "error", err)
	}
	log.Info("mcp server", "enabled", server.MCPEnabled())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		<-sigCh
		log.Info("shutting down public API server")
		cancel()
	}()

	log.Info("starting public API server", "port", port, "rateLimit", rateLimit, "rateWindow", rateWindow.String(), "trustedHops", trustedHops, "trustedProxies", len(trustedProxies))
	if err := server.Start(ctx); err != nil {
		log.Fatal("server error", "error", err)
	}
}

// providerCacheEnabled reads ENABLE_PROVIDER_CACHE: on unless set to a false
// value, like the api's setting of the same name.
func providerCacheEnabled() bool {
	v := strings.TrimSpace(os.Getenv("ENABLE_PROVIDER_CACHE"))
	if v == "" {
		return true
	}
	on, err := strconv.ParseBool(v)
	if err != nil {
		log.Fatal("ENABLE_PROVIDER_CACHE must be true or false", "value", v)
	}
	return on
}
