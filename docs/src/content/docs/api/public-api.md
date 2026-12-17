---
title: Public REST API
description: A read-only, rate-limited REST API for programmatic access to indexed blockchain data — blocks, transactions, addresses, tokens, search, and stats.
---

The block explorer exposes a read-only public REST API for programmatic access to indexed
blockchain data. It runs as a separate service with its own rate limiting, isolated from
the explorer frontend API.

## Architecture

The public API is a standalone Go binary (`cmd/public-api`) that connects directly to the
same PostgreSQL database and RPC node as the explorer. Running it as a separate service
provides crash isolation, independent scaling, zero-downtime deploys, and dedicated rate
limiting. See [System Architecture](../../architecture/overview/) for the full picture.

## Privacy mode

The public API reads the indexer directly, past the Open Privacy Suite, so it
applies no per-viewer redaction. In a privacy deployment it serves no chain
data: with `PRIVACY_MODE` set to anything but `false`, or `PRIVACY_PROXY_URL`
set, it answers only `/health`, `/version`, `/api/v1/version` and
`/api/v1/chain-info` (node metadata the explorer API gives every caller too).
Every other path answers `404` (other methods `405`), it never connects to the indexer
(`INDEXER_URL` is ignored), and `AGENT_ENDPOINTS=true` stops it at startup.

`docker-compose.privacy.yml` sets `PRIVACY_MODE=true` on the public API and
does not publish its port. The explorer's data comes from the explorer API,
through the Open Privacy Suite, and the frontend's API docs page sends its
requests there too.

:::caution
Do not run the public API without `PRIVACY_MODE` in a privacy deployment, and
do not route traffic to it: it would serve every block, transaction and
address unredacted.
:::

## Quick start

```bash
make dev    # dev mode (includes public API automatically)
make run    # production
```

The public API is available at `http://localhost:8082` by default.

## Configuration

| Variable | Default | Description |
|----------|---------|-------------|
| `PUBLIC_API_PORT` | `8082` | Port for the public API server |
| `RATE_LIMIT` | `100` | Maximum requests per time window |
| `RATE_LIMIT_WINDOW` | `1m` | Rate limit time window (e.g. `1m`, `30s`, `5m`) |
| `RATE_LIMIT_TRUSTED_PROXIES` | — | Comma-separated CIDRs (or single IPs) of the proxies in front of the API, for example `10.0.0.0/8,fd00::/8`. `X-Forwarded-For` is read only from these peers. An invalid entry stops the service at startup. See [Rate limiting](#rate-limiting) |
| `RATE_LIMIT_TRUSTED_HOPS` | — | Number of proxies in front of the API that append to `X-Forwarded-For`, trusted from any peer; `0` keys on the TCP peer. Ignored when `RATE_LIMIT_TRUSTED_PROXIES` is set. See [Rate limiting](#rate-limiting) |
| `PRIVACY_MODE` | `false` | Any value other than `false`, or `PRIVACY_PROXY_URL` set, turns on [privacy mode](#privacy-mode): only health, version and chain info are served. Set by `docker-compose.privacy.yml` |
| `NETWORK_NAME` | — | Chain name in the title of the [Markdown pages](../llm-md/). The Compose files pass the same value the frontend gets as `VITE_NETWORK_NAME` |
| `NETWORK_CURRENCY` | `ETH` | Native currency shown on the Markdown pages and in transaction flow text (`/api/v1/transactions/{hash}/flow`). The Compose files pass the same value the frontend gets as `VITE_NETWORK_CURRENCY` |
| `EXPLORER_PUBLIC_URL` | — | Public origin used in Markdown page links. When unset, the request's host is used |
| `AGENT_ENDPOINTS` | `false` | `true` serves the [Markdown pages](../llm-md/) (`/llm.md`, `/llms.txt`) and the [MCP server](../mcp/) (`/mcp`). Otherwise those paths answer `404`. Any other value, or `true` in privacy mode (`PRIVACY_MODE` set to anything but `false`, or `PRIVACY_PROXY_URL` set), stops the service at startup |
| `MCP_API_KEY_SHA256` | — | SHA-256 hex digests of the API keys the [MCP server](../mcp/) accepts, comma-separated. Unset = `/mcp` is off. Needs `AGENT_ENDPOINTS=true` |
| `ENABLE_PROVIDER_CACHE` | `true` | Caches indexer reads that do not depend on the caller: verified contracts (5 minutes), other contract lookups (30 seconds, so a new verification shows up here within that), chain stats, the latest blocks and transactions, and gas prices (seconds). `false` turns the cache off |
| `DATABASE_URL` | — | PostgreSQL connection string |
| `RPC_URL` | — | Ethereum JSON-RPC endpoint |

## Rate limiting

All requests are rate-limited by client IP address, in a fixed window that
starts at each client's first request. **Default: 100 requests per minute.**

The client IP is chosen in one of three ways.

**Default: one hop from a local peer.** With neither variable below set, the
API trusts one proxy, and only when the TCP peer has a loopback, private or
shared address (`127.0.0.0/8`, `10.0.0.0/8`, `172.16.0.0/12`,
`192.168.0.0/16`, `100.64.0.0/10`, `::1`, `fc00::/7`), where the frontend's
nginx and in-cluster ingresses run. The key is the address that proxy appended
to `X-Forwarded-For`; entries further left are set by the client and ignored.
A caller that reaches the API from a public address is keyed on its own
address. A caller on one of those local ranges that reaches the API directly
(not through the proxy), or arrives through something that rewrites the source
address (Docker's userland proxy, a Kubernetes `LoadBalancer` with
`externalTrafficPolicy: Cluster`), can still choose its key: list your proxies
in `RATE_LIMIT_TRUSTED_PROXIES`, or do not publish the API's port. If your
proxy has a public address, every client behind it shares its bucket until you
list it; the API logs a warning the first time it ignores `X-Forwarded-For`
from a peer it does not trust. If anything appends to `X-Forwarded-For` before
the proxy the API sees (a CDN, a cloud load balancer, a TLS proxy), the
default rule can use an upstream proxy's address even when the immediate peer
is private. Clients then share that proxy's bucket. Include the immediate peer and
all forwarding proxy addresses in `RATE_LIMIT_TRUSTED_PROXIES`, using ranges
reserved for those proxies. At startup the API logs which rule is
in effect (`rate-limit key: default one-hop rule in effect ...` as a warning,
or the configured list).

**Trusted proxies.** With `RATE_LIMIT_TRUSTED_PROXIES` set, the
API reads `X-Forwarded-For` only when the TCP peer is in one of the listed
ranges. It then walks the header from the right, skipping entries that are
trusted proxies too, and uses the first address that is not (the model of
nginx's `set_real_ip_from` with `real_ip_recursive on`). A caller that reaches
the API directly is keyed on its own address, whatever it sends, so the API
can be both published and proxied. List every proxy that appends to the header
(ingress gateway, frontend nginx, any load balancer in front of them) and
nothing else: a range that also holds clients lets those clients choose their
key.

**Hop count.** With `RATE_LIMIT_TRUSTED_HOPS` set (and no proxy list), the
client IP comes from `X-Forwarded-For`, counted from the right: the API trusts
that many proxies and uses the address the outermost one appended. Entries
further left are set by the client and are ignored. `0` uses the TCP peer
address. With too high a value, clients can choose their own key; with too low
a value, every client shares the proxy's bucket. This mode cannot tell a proxy
from a client: if the API is also reachable directly, a direct caller can send
its own `X-Forwarded-For` and choose its key.

| Response header | Description |
|--------|-------------|
| `X-RateLimit-Limit` | Maximum requests allowed per window |
| `X-RateLimit-Remaining` | Requests remaining in current window |
| `X-RateLimit-Reset` | Unix timestamp when the window resets |

When the limit is exceeded, the API returns `429 Too Many Requests` with a
`Retry-After` header (seconds until the window resets):

```json
{ "error": "rate limit exceeded" }
```

## Base URL

All endpoints are prefixed with `/api/v1`.

```
http://localhost:8082/api/v1/blocks
```

## Endpoints

### Blocks

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/v1/blocks` | List blocks |
| GET | `/api/v1/blocks/latest` | Get latest block |
| GET | `/api/v1/blocks/{number}` | Get block by number (includes transactions) |

**Query parameters for list:** `limit` (int, default 25, max 100), `before` (int — cursor:
return blocks before this number).

### Transactions

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/v1/transactions` | List transactions |
| GET | `/api/v1/transactions/{hash}` | Get transaction by hash |
| GET | `/api/v1/transactions/{hash}/logs` | Get transaction event logs |
| GET | `/api/v1/transactions/{hash}/transfers` | Get token transfers in transaction |
| GET | `/api/v1/transactions/{hash}/internal` | Get internal transactions |
| GET | `/api/v1/transactions/{hash}/flow` | Get the transaction as ordered plain-language steps |

**Query parameters for list:** `page` (int, default 1), `pageSize` (int, default 25, max 100).

`/logs`, `/transfers` and `/internal` return one page of the transaction's rows, `limit` rows (default 50, max 100), in the same envelope as the other cursor-paged lists: `{"data": [...], "nextCursor": "50", "hasMore": true}`. Pass `nextCursor` back as `cursor` for the next page. On the last page `nextCursor` is absent and `hasMore` is `false`. When the indexer keeps only recent history (`PRUNE_RETAIN_BLOCKS`) and the list reaches the pruned part, the list ends there: `hasMore` is `false` and `historyPruned` is `true`, and the rows past that point are gone rather than absent. `/flow` and the Markdown transaction page are then built from the rows that remain and say so.

:::caution[Breaking change]
These three endpoints used to return the transaction's whole list as a plain JSON array. They now return one page in the envelope above, so a client that reads the body as an array, or that expects every row in one response, must follow `nextCursor`.
:::

**Transaction flow.** `/flow` returns `summary`, `participants` (one per address, with a contract name or token symbol when known) and `steps` in execution order. Each step has a `kind` (`call`, `create`, `value_transfer`, `token_transfer`, `event`), `from`, `to`, a decoded `method` and `args` when the contract is verified or the function is a standard token one (otherwise the 4-byte selector or event topic), and `text`, the step in plain words. Identical consecutive steps (the same call with the same input, or the same event with the same data) are merged (`repeat`), and at most 250 steps are returned; when `truncated` is set, `totalSteps` counts every call and event before merging. Decoded `string` and `bytes` values are cut at 256 bytes and then end in `…`. The flow is built from the indexer's stored data, with no trace call, from all of the transaction's rows that `/logs`, `/transfers` and `/internal` page through, up to 5,000 of each (when one of them is cut there, `notes` says so and the summary's counts read "at least"). When the transaction's block is pruned from the index, those rows are gone: `notes` says so, and only the transaction itself is shown. Otherwise, internal calls appear only when the indexer ran with tracing on for that block, and each event is placed inside a call made by or for the contract that emitted it. Its exact position is not recorded, so it is estimated from the order of events and calls.

### Addresses

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/v1/addresses/{address}` | Get address info (balance, tx count, contract flag) |
| GET | `/api/v1/addresses/{address}/transactions` | Get address transactions |
| GET | `/api/v1/addresses/{address}/transfers` | Get address token transfers |
| GET | `/api/v1/addresses/{address}/balances` | Get address token balances |
| GET | `/api/v1/addresses/{address}/internal` | Get address internal transactions |
| GET | `/api/v1/addresses/{address}/logs` | Get address event logs |
| GET | `/api/v1/addresses/{address}/contract` | Get contract details + ABI |

**Address transactions** use cursor pagination (`limit`, `before`). Other sub-endpoints use
offset pagination (`page`, `pageSize`).

### Tokens

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/v1/tokens` | List tokens |
| GET | `/api/v1/tokens/{address}` | Get token detail |
| GET | `/api/v1/tokens/{address}/holders` | Get token holders |
| GET | `/api/v1/tokens/{address}/transfers` | Get token transfers |

**Query parameters for list:** `page` (int, default 1), `pageSize` (int, default 25, max
100), `type` (string — filter by token type: `erc20`, `erc721`).

### Token transfers

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/v1/token-transfers` | List all token transfers |

### Accounts

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/v1/accounts` | List top accounts by balance |

### Search

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/v1/search` | Search blocks, transactions, addresses |
| GET | `/api/v1/search/suggestions` | Get autocomplete suggestions |

**Query parameter:** `q` (string, required) — the search query.

### Stats

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/v1/stats` | Chain statistics (total blocks, txs, addresses) |
| GET | `/api/v1/stats/tx-history` | Transaction history chart data |
| GET | `/api/v1/gas` | Current gas prices |
| GET | `/api/v1/chain-info` | Chain info (chain ID, client version, peers) |
| GET | `/api/v1/sync` | Indexer sync status |

`/api/v1/stats` lists any value it cannot provide in `unavailable` (`totalBlocks`, `totalTransactions`,
`totalAddresses`, `totalTokens`, `avgBlockTime`); a listed value is a `0` placeholder, not a count. Totals are
unavailable while the indexer's stats backfill is still counting history, and every value is unavailable when the
data source cannot be reached. `totalTokens` needs ops-indexer v0.5.0 or later; older indexers do not send it, so a
token total of `0` is also reported as unavailable, including on a chain that has no tokens yet.

### Meta

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/v1/openapi.json` | OpenAPI 3.0 specification |
| GET | `/health` | Health check |

## Pagination

The API uses two pagination styles depending on the endpoint.

**Cursor pagination** (blocks, address transactions):

```json
{
  "data": [],
  "nextCursor": "12345",
  "hasMore": true
}
```

Pass the `nextCursor` value as the `before` parameter to get the next page.

When the indexer keeps only recent history (`PRUNE_RETAIN_BLOCKS`) and an address's transactions or token transfers reach the pruned part, the list ends there: `hasMore` is `false` and `historyPruned` is `true`. A block the indexer has pruned answers 404.

**Offset pagination** (transactions, tokens, accounts, etc.):

```json
{
  "data": [],
  "total": 1000,
  "page": 1,
  "pageSize": 25,
  "totalPages": 40
}
```

## Error responses

All errors return a JSON object with an `error` field:

```json
{ "error": "block not found" }
```

| Status | Description |
|--------|-------------|
| 400 | Bad request (invalid parameters) |
| 404 | Resource not found |
| 429 | Rate limit exceeded |
| 500 | Internal server error |

## Examples

```bash
# Get latest block
curl http://localhost:8082/api/v1/blocks/latest

# List recent transactions
curl "http://localhost:8082/api/v1/transactions?page=1&pageSize=10"

# Get address info
curl http://localhost:8082/api/v1/addresses/0xf39Fd6e51aad88F6F4ce6aB8827279cffFb92266

# Search suggestions
curl "http://localhost:8082/api/v1/search/suggestions?q=0xf39"

# Chain info and gas
curl http://localhost:8082/api/v1/chain-info
curl http://localhost:8082/api/v1/gas
```

## Interactive docs

The explorer includes an interactive API documentation page at **`/api-docs`** in the
frontend. It documents all endpoints with example requests and responses, and includes a
"Try it" feature for making live requests.

## Docker

The public API runs as the `public-api` service in Docker Compose:

```yaml
services:
  public-api:
    build:
      context: ./backend
      dockerfile: Dockerfile.public-api
    ports:
      - "8082:8082"
    environment:
      DATABASE_URL: postgres://postgres:postgres@postgres:5432/explorer?sslmode=disable
      RPC_URL: http://your-rpc-node:8545
      RATE_LIMIT: "100"
      RATE_LIMIT_WINDOW: "1m"
```
