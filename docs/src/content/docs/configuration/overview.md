---
title: Configuration Overview
description: Every environment variable that configures the block explorer — ports, RPC, indexer tuning, and where to find the rest.
---

The explorer is configured entirely through **environment variables** — no config files to
edit, no code to change. This page covers the core variables; the deeper topics
(branding, network switching, and deployment/auth) each have their own page.

## Configuration by topic

| Topic | What it covers | Page |
|-------|----------------|------|
| **Ports** | Host ports for each service | [below](#ports) |
| **Chain data** | RPC URL, indexer connection, deployment mode | [Deployment Modes](../deployment-modes/) |
| **Branding** | Name, logo, colours, footer links | [Branding & Whitelabel](../branding/) |
| **Network switcher** | Single- vs multi-network deployments | [Network Modes](../network-modes/) |
| **Public API** | Rate limits and the standalone API service | [API Reference](../../api/public-api/) |
| **API rate limit** | Per-client limit on the transaction flow endpoint | [below](#api-rate-limit) |

## Ports

These control the host ports exposed by Docker Compose. Internal container ports are
fixed; only the host-side mappings change.

| Variable | Default | Description |
|----------|---------|-------------|
| `API_PORT` | `8081` | API server |
| `FRONTEND_PORT` | `3001` | Frontend dev server |
| `POSTGRES_PORT` | `5433` | PostgreSQL |
| `ANVIL_PORT` | `8546` | Anvil RPC (dev only) |
| `PUBLIC_API_PORT` | `8082` | Public API server |

:::tip[Running parallel stacks]
For multiple stacks side by side (e.g. git worktrees), generate a `.env` with
non-conflicting ports automatically:

```bash
./scripts/stack-ports.sh auto > .env
```

`make dev-stack` does this for you when the directory name differs from `block-explorer`.
:::

## Core data sources

| Variable | Required | Description |
|----------|----------|-------------|
| `RPC_URL` | Yes | EVM JSON-RPC endpoint the explorer (and contract verifier) reads from. |
| `DATABASE_URL` | Yes | PostgreSQL connection string. Use `sslmode=require` for managed Postgres in production. |
| `INDEXER_URL` | One of these | Standalone mode — `host:port` of a chain-indexer gRPC endpoint. |
| `PRIVACY_PROXY_URL` | One of these | Privacy mode — internal URL of the Open Privacy Suite backend. |

:::caution
You must set **exactly one** of `INDEXER_URL` or `PRIVACY_PROXY_URL`. Setting both (or
neither) makes the API exit at startup. See [Deployment Modes](../deployment-modes/) for
the full reasoning and the auth/SSO variables that go with privacy mode.
:::

## Indexer tuning

These are read by the [chain-indexer](https://github.com/gateway-fm/ops-indexer) and are
commented out by default in `.env`:

| Variable | Description |
|----------|-------------|
| `CATCHUP_WORKERS` | Number of workers used when catching up on historical blocks. |
| `RPC_WORKERS` | Concurrent RPC request workers. |
| `RPC_RATE_LIMIT` | Maximum RPC requests per second. |
| `LOG_LEVEL` | Log verbosity (`debug`, `info`, `warn`, `error`). |

## Frontend & wallet (MetaMask)

The frontend reads these `VITE_*` variables at container startup (injected into
`window.__runtimeConfig`). They configure the **Add Network** button that adds the chain to a
wallet like MetaMask. The authoritative `chainId` always comes from `GET /api/v1/chain-info`;
the values below are deploy-time fallbacks.

| Variable | Required | Description |
|----------|----------|-------------|
| `VITE_API_URL` | No | Path/URL to the internal API. Default: `/api` (proxied by nginx/ingress). |
| `VITE_RPC_URL` | Standalone | The node's **browser-facing public JSON-RPC URL** a wallet connects to directly in standalone mode. A node concern, **not** the Open Privacy Suite. Falls back to `http://localhost:8545`. |
| `VITE_CHAIN_ID` | Recommended | Chain ID in **decimal** (e.g. `4242`) for the Add Network button. Used only when the backend doesn't supply `chainId`. A wrong value here is what makes MetaMask add the network with the wrong chain. |
| `VITE_NETWORK_NAME` | No | Network name shown in MetaMask. |
| `VITE_NETWORK_CURRENCY` | No | Native currency symbol shown in MetaMask. Default: `ETH`. |

The frontend image's nginx also reads these at startup:

| Variable | Default | Description |
|----------|---------|-------------|
| `AGENT_ENDPOINTS` | `false` | `true` proxies the [Markdown pages](../../api/llm-md/) (`/llm.md`, `/llms.txt`) and the [MCP server](../../api/mcp/) (`/mcp`) to the public API. Otherwise those paths answer `404`. Any other value stops the container. The public API has its own `AGENT_ENDPOINTS` switch (see [Public API configuration](../../api/public-api/#configuration)); set both to serve these paths. |
| `PRIVACY_MODE` | `false` | Set by `docker-compose.privacy.yml`. Any value other than `false`, or `VITE_PRIVACY_MODE=true`, makes `AGENT_ENDPOINTS=true` a startup error: the public API reads the indexer directly, past the Open Privacy Suite. |

:::caution[Wallets in privacy mode]
In **standalone** mode a wallet uses `VITE_RPC_URL` to talk to the node directly. In
**privacy** mode the wallet cannot reach the chain directly; it connects through a locally-run
[jwt-injector](../../privacy/wallet-access/) helper instead, so `VITE_RPC_URL` is not the
wallet's target there. See [Wallet Access](../../privacy/wallet-access/).
:::

## Optional integrations

| Variable | Default | Description |
|----------|---------|-------------|
| `ENABLE_PRICE` | `true` (standalone) | Enables the CoinGecko price refresher and `/price` data source. |
| `PRICE_COIN_ID` | `ethereum` | CoinGecko coin id to price (set per chain). |
| `PRICE_CURRENCY` | `usd` | Fiat currency for the price quote. |
| `NETWORK_CURRENCY` | `ETH` | Native currency symbol in transaction flow text (api and public-api). Set it to the same value as the frontend's `VITE_NETWORK_CURRENCY`. |
| `SSO_CLIENT_ID` | `explorer` | OAuth client id (privacy mode — must match the Open Privacy Suite). |

## API rate limit

The API limits one endpoint per client: the transaction flow
(`GET /api/v1/transactions/{hash}/flow`), which the Flow tab calls when it is
opened. Each call reads the transaction with all of its logs, token transfers
and internal calls from the Open Privacy Suite or the indexer, so the limit
keeps one client from multiplying that load. Other API routes are not limited.
The limit applies in both standalone and privacy mode.

| Variable | Default | Description |
|----------|---------|-------------|
| `FLOW_RATE_LIMIT` | `60` | Flow requests one client (a signed-in account, or an anonymous caller's address) may make per window. A whole number above 0. |
| `FLOW_RATE_LIMIT_WINDOW` | `1m` | Length of the window, at least `1s` (for example `30s`, `1m`, `5m`). |
| `RATE_LIMIT_TRUSTED_PROXIES` | — | Comma-separated CIDRs (or single IPs) of the proxies in front of the API, used to find an anonymous caller's address. `X-Forwarded-For` is read only from these peers. Same meaning as on the [public API](../../api/public-api/#rate-limiting). |
| `RATE_LIMIT_TRUSTED_HOPS` | — | Number of proxies in front of the API that append to `X-Forwarded-For`, trusted from any peer; `0` keys on the TCP peer. Ignored when `RATE_LIMIT_TRUSTED_PROXIES` is set. Same meaning as on the [public API](../../api/public-api/#rate-limiting). |

An invalid value in any of these stops the API at startup. An empty value means
the default.

The default lets one person open the Flow tab once a second for a whole
minute, far more than anyone reads. Over the limit the API answers
`429 Too Many Requests` with a `Retry-After` header (seconds until the limit
resets) and the body `{"error":"rate limit exceeded"}`, and the Flow tab shows
that the flow is not available.

**Who counts as one client.**

- **Signed-in users (privacy mode).** Each signed-in account has its own limit,
  whatever address it comes from, so users behind one load balancer, ingress or
  office network never share one. In View as, requests count against the admin's
  own account, not the user being viewed. A request counts against an account
  only after the Open Privacy Suite has accepted its session, so a made-up
  session is refused and never uses up, or reveals, an account's limit. An
  expired or unreadable session counts as anonymous. With `SSO_JWKS_URL` set,
  the API also checks the session's signature itself; a session that fails that
  check counts as anonymous too.
- **Anonymous callers, and everyone in standalone mode.** These are told apart by
  address, with the same rules as the public API (see
  [Rate limiting](../../api/public-api/#rate-limiting)). People who reach the
  explorer anonymously from one address (an office network, a VPN) share that
  address's limit.

How the API finds an anonymous caller's address:

- **Default.** With neither `RATE_LIMIT_TRUSTED_*` variable set, the API trusts
  the one address the proxy in front of it (the frontend's nginx, or an ingress
  that routes `/api` to the API) appends to `X-Forwarded-For`, and only when the
  request comes from a loopback, private or shared address. The appended
  address must be the client's address for this rule to distinguish clients.
- **Anything else that appends to `X-Forwarded-For`.** If anything appends to
  `X-Forwarded-For` before the proxy the API sees (a CDN, a cloud load
  balancer, a TLS proxy on the host, another ingress), the default rule is not
  enough, even when the proxy the API sees is private. For example, with a CDN,
  then a load balancer, then a private ingress that routes `/api` to the API,
  the default rule may use an upstream proxy address. Anonymous visitors
  routed through that proxy then share one limit. Signed-in privacy-mode
  visitors have a separate limit per account. Set `RATE_LIMIT_TRUSTED_PROXIES`
  to the addresses of the API's immediate proxy and the upstream proxies
  that append to the header. Include the CDN's published ranges, load balancer
  addresses, and any ingress or nginx network ranges reserved for those proxies.
  Use ranges dedicated to proxy traffic. If the immediate proxy is absent
  from the list, the API ignores its header and uses the proxy's own bucket.
- **Direct access.** The base Compose file publishes the API's port. A caller
  that reaches that port directly from a loopback or private address, or through
  something that rewrites the source address (Docker's userland proxy, a
  Kubernetes `LoadBalancer` with `externalTrafficPolicy: Cluster`), can send its
  own `X-Forwarded-For` and choose its key. Do not publish the API's port in
  production: only the frontend needs to be reachable.

The API logs the rule it uses at startup: `rate-limit key: default one-hop rule in effect ...`
(a warning that repeats the advice above), or `rate-limit key: configured
RATE_LIMIT_TRUSTED_PROXIES list in effect ... trustedProxies=...`, followed by
`transaction flow rate limit ... key=... perAccount=...`. The public API logs
the same `rate-limit key:` line.

**Action required on upgrade.**

- **Proxy list.** For deployments with more than one proxy appending to
  `X-Forwarded-For`, review the proxy list on both APIs before upgrading.
  Flow needs no switch: the `/flow` route is always mounted and
  `FLOW_RATE_LIMIT` defaults to 60 per `1m`, so with a wrong list every
  anonymous caller behind the same proxy shares one bucket from the first
  request. Verify that the proxies preserve the original client address and
  check the startup log for the configured list.
- **Agent endpoints.** `/llm.md`, `/llms.txt` and `/mcp` on the public API
  now return `404` unless `AGENT_ENDPOINTS=true` is set there. Before, the
  public API served them without a switch. A deployment that uses them must
  set `AGENT_ENDPOINTS=true` on the public API, and on the frontend if it
  proxies them (see `AGENT_ENDPOINTS` above).
