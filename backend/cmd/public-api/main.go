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

	// Rate-limit key. RATE_LIMIT_TRUSTED_PROXIES: comma-separated CIDRs (or
	// IPs) of the proxies in front of the service; X-Forwarded-For is read only
	// from those peers and walked right to left past them.
	// RATE_LIMIT_TRUSTED_HOPS: the number of proxies that append to
	// X-Forwarded-For (0 = key on the TCP peer), ignored when the list is set.
	// Neither set: one hop, trusted only from loopback, private and
	// shared-address peers (the frontend's nginx, an in-cluster ingress).
	trustedProxies, err := publicapi.ParseTrustedProxies(os.Getenv("RATE_LIMIT_TRUSTED_PROXIES"))
	if err != nil {
		log.Fatal("RATE_LIMIT_TRUSTED_PROXIES is not valid", "error", err)
	}
	trustedHops := -1 // unset
	if v := os.Getenv("RATE_LIMIT_TRUSTED_HOPS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			trustedHops = n
		} else {
			log.Fatal("RATE_LIMIT_TRUSTED_HOPS must be a whole number >= 0", "value", v)
		}
		if len(trustedProxies) > 0 {
			log.Warn("RATE_LIMIT_TRUSTED_HOPS is ignored because RATE_LIMIT_TRUSTED_PROXIES is set")
		}
	}
	rateLimitKey := "X-Forwarded-For, one hop, from loopback/private/shared-address peers"
	switch {
	case len(trustedProxies) > 0:
		rateLimitKey = "X-Forwarded-For from RATE_LIMIT_TRUSTED_PROXIES"
	case trustedHops == 0:
		rateLimitKey = "TCP peer"
	case trustedHops > 0:
		rateLimitKey = "X-Forwarded-For, RATE_LIMIT_TRUSTED_HOPS from the right"
	}

	// Privacy mode (PRIVACY_MODE or PRIVACY_PROXY_URL set): the explorer
	// reads chain data through the Open Privacy Suite, and this service,
	// which reads the indexer directly, serves no chain data at all.
	privacyMode := publicapi.PrivacyModeFromEnv(os.Getenv)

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

	var provider api.DataProvider
	if privacyMode {
		// Privacy mode serves no chain data: never connect to the indexer,
		// so nothing here can read it past the Open Privacy Suite.
		if os.Getenv("INDEXER_URL") != "" {
			log.Warn("INDEXER_URL is ignored in privacy mode")
		}
		provider = noChainData{}
	} else {
		provider = indexerProvider(database, rpcClient)
	}
	chainInfo := chaininfo.NewService(rpcClient, 10*time.Minute)
	// RD-1031 (Option B): surface the privacy-proxy public base URL only as a
	// hint for the MetaMask setup dialog's jwt-injector --upstream field — NOT
	// a wallet RPC target. Stored WITHOUT a "/rpc" suffix; omitted when unset.
	if publicURL := strings.TrimSpace(os.Getenv("PRIVACY_PROXY_PUBLIC_URL")); publicURL != "" {
		chainInfo.SetPrivacyProxyPublicURL(strings.TrimSuffix(publicURL, "/"))
	}

	server := publicapi.NewServer(provider, nil, chainInfo, port, rateLimit, rateWindow)
	switch {
	case len(trustedProxies) > 0:
		server.SetTrustedProxies(trustedProxies)
	case trustedHops >= 0:
		server.SetTrustedProxyHops(trustedHops)
	}
	server.SetPrivacyMode(privacyMode)
	if privacyMode {
		log.Info("privacy mode: chain data is not served here; only /health, /version and /api/v1/chain-info")
	}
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

	log.Info("starting public API server", "port", port, "rateLimit", rateLimit, "rateWindow", rateWindow.String(), "rateLimitKey", rateLimitKey, "privacyMode", privacyMode)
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

// indexerProvider reads chain data from the indexer (INDEXER_URL, required),
// with the database as fallback, behind the provider cache unless
// ENABLE_PROVIDER_CACHE=false.
func indexerProvider(database *db.DB, rpcClient *rpc.Client) api.DataProvider {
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
	return provider
}

// noChainData is the provider in privacy mode. The server answers 404 before
// any chain-data handler runs; a call that got past it anyway panics
// (recovered as a 500) instead of reading anything.
type noChainData struct{ api.DataProvider }
