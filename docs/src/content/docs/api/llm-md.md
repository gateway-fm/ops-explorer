---
title: Markdown pages for AI agents
description: Every explorer page is also served as Markdown at its URL followed by /llm.md, with an index at /llms.txt, so AI agents can read the explorer without running JavaScript.
---

The explorer frontend is a JavaScript app, so an agent that fetches a page gets an
empty HTML shell. Every page therefore also has a Markdown version: take the page URL
and append `/llm.md`.

```
https://explorer.example/tx/0x5c50…e1a9            # HTML page
https://explorer.example/tx/0x5c50…e1a9/llm.md     # same page as Markdown
```

The index of pages and URL patterns is at `/llms.txt` (the [llms.txt](https://llmstxt.org/)
convention). Behind the frontend image's nginx with `AGENT_ENDPOINTS=true` (see
[How it is served](#how-it-is-served)), a request for an HTML page with
`Accept: text/markdown` gets the Markdown version too.

## Pages

| Page | Markdown URL | Contents |
|------|--------------|----------|
| Home | `/llm.md` | Chain ID, totals, latest blocks and transactions |
| Blocks | `/blocks/llm.md` | Latest blocks; older ones with `?before=<block number>` |
| Block | `/block/<number or hash>/llm.md` | Header fields and the block's transactions |
| Transactions | `/transactions/llm.md` | Latest transactions; more with `?page=<n>` |
| Transaction | `/tx/<hash>/llm.md` | Status, value, fee, gas, a step-by-step flow, token transfers and internal transactions (first 100 each), logs (first 50), input |
| Address | `/address/<address>/llm.md` | Balance, counts, token holdings, recent transactions; older ones with the page's `?cursor=` link |
| Address tabs | `/address/<address>/llm.md?tab=transfers`, `tab=internal`, `tab=logs` | Token transfers (older ones via the page's `?cursor=` link); the latest 25 internal transactions; the latest 25 logs |
| Contract | `/address/<address>/llm.md?tab=contract` | Verification details, ABI, source code, bytecode |
| Tokens | `/tokens/llm.md` | Tokens; more with `?page=<n>` |
| Token | `/token/<contract address>/llm.md` | Supply, holders with their share of supply (more with `?page=<n>`), the latest 25 transfers |
| Statistics | `/stats/llm.md` | Totals, gas prices, daily activity for the last 30 days |

Links between pages point at their `/llm.md` versions, so an agent can follow them.
Unknown pages return `404` with a short Markdown body. Malformed hashes, addresses or
paging values return `400`. A value the data source cannot provide is left out or
marked unavailable, never shown as zero.

The pages carry the same data as the HTML pages. They need no key and count against
the [public API's rate limit](../public-api/#rate-limiting).

Token names, symbols, revert reasons and contract source come from the chain and from
users. The pages escape them as Markdown text, but an agent should still treat them as
data, not instructions.

## How it is served

The [public API](../public-api/) service renders the pages, but only with
`AGENT_ENDPOINTS=true` set on it; otherwise every agent path answers `404`. The
public API refuses to start with `AGENT_ENDPOINTS=true` in privacy mode
(`PRIVACY_MODE` set to anything but `false`, or `PRIVACY_PROXY_URL` set): it reads
the indexer directly, past the Open Privacy Suite. The Docker Compose files turn it
on for local runs (`docker-compose.yml`, `docker-compose.dev.yml`,
`docker-compose.multi.yml`) and off in `docker-compose.prod.yml` and
`docker-compose.privacy.yml` unless `AGENT_ENDPOINTS=true` is exported.

The edge forwards any path
ending in `/llm.md`, and `/llms.txt`, to it unchanged:

- **Docker Compose:** with `AGENT_ENDPOINTS=true` on the frontend, its nginx does this,
  to the `public-api` service. It also rewrites requests that send `Accept: text/markdown`
  to the page's `/llm.md` URL (paths with a file extension excepted). It finds
  `public-api` through Docker's DNS; on other runtimes, route these paths at the
  ingress, or those requests get `502`. Without `AGENT_ENDPOINTS=true` these paths
  answer `404`. Privacy mode refuses `AGENT_ENDPOINTS=true`: the public API reads the
  indexer directly, past the Open Privacy Suite.
- **Kubernetes / other ingress:** route those paths to the public API before the
  catch-all route to the frontend. With Istio, for example:

  ```yaml
  - match:
      - uri:
          regex: ^(/.*)?/llm\.md$
      - uri:
          exact: /llms.txt
    route:
      - destination:
          host: public-api
          port:
            number: 8082
  ```

The edge switch and the service switch are independent layers: set
`AGENT_ENDPOINTS=true` on both the frontend and the public API to serve the pages.

Set `NETWORK_NAME`, `NETWORK_CURRENCY` and, if links should not use the request's
host, `EXPLORER_PUBLIC_URL` on the public API (see
[Configuration](../public-api/#configuration)).
