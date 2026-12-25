#!/usr/bin/env bash
# Integration test for the frontend image's agent-endpoint routing.
#
# Builds the image's nginx runtime (without the app build), runs it next to a
# stub that answers as both `api` and `public-api`, and checks:
#   - by default, and in privacy mode, /llm.md pages, /llms.txt and /mcp
#     answer 404 and nothing reaches the public-api, although one is running;
#   - with AGENT_ENDPOINTS=true they reach the public-api, and Accept:
#     text/markdown requests for HTML pages are rewritten to /llm.md;
#   - HTML routes and Markdown responses carry Vary: Accept when it is on;
#   - AGENT_ENDPOINTS=true in privacy mode (PRIVACY_MODE, or the frontend's own
#     VITE_PRIVACY_MODE=true), or an unknown
#     AGENT_ENDPOINTS value, stops the container at startup.
#
# Usage: frontend/deploy/test-nginx.sh   (needs Docker)
set -euo pipefail

here="$(cd "$(dirname "$0")/.." && pwd)"
run_id="nginx-test-$$"
image="explorer-frontend-runtime:$run_id"
net="$run_id"
stub="$run_id-stub"
fails=0

cleanup() {
  docker ps -aq --filter "name=$run_id" | xargs -r docker rm -f >/dev/null 2>&1 || true
  docker network rm "$net" >/dev/null 2>&1 || true
  docker image rm "$base_image" "$base_image-v2" >/dev/null 2>&1 || true
}
trap cleanup EXIT
base_image="$image"

docker build --quiet --target runtime -t "$image" "$here" >/dev/null
docker network create "$net" >/dev/null

# The stub echoes the path it was asked for, so a response that reached the
# public-api is recognisable.
docker run -d --name "$stub" --network "$net" \
  --network-alias api --network-alias public-api \
  --entrypoint sh "$image" -c '
    printf "%s\n" "server { listen 8080; listen 8082; location / { default_type text/plain; return 200 \"stub-upstream \$uri\"; } }" \
      > /etc/nginx/conf.d/default.conf
    exec nginx -g "daemon off;"' >/dev/null

# start_frontend NAME [ENV...]: starts the frontend and prints its host port.
start_frontend() {
  local name="$run_id-$1"; shift
  local envs=()
  for e in "$@"; do envs+=(-e "$e"); done
  docker run -d --name "$name" --network "$net" -p 127.0.0.1::80 "${envs[@]}" "$image" >/dev/null
  local port=""
  for _ in $(seq 1 50); do
    port="$(docker port "$name" 80/tcp 2>/dev/null | head -1 | sed 's/.*://')"
    if [ -n "$port" ] && curl -s -o /dev/null "http://127.0.0.1:$port/"; then
      echo "$port"
      return 0
    fi
    sleep 0.2
  done
  echo "frontend $name did not start:" >&2
  docker logs "$name" >&2 || true
  return 1
}

# expect PORT METHOD PATH ACCEPT WANT_STATUS WANT_BODY_REGEX|!REGEX
expect() {
  local port="$1" method="$2" path="$3" accept="$4" want_status="$5" want_body="$6"
  local out status body
  out="$(curl -s -X "$method" -H "Accept: $accept" -w '\n%{http_code}' "http://127.0.0.1:$port$path")"
  status="${out##*$'\n'}"
  body="${out%$'\n'*}"
  local ok=1
  [ "$status" = "$want_status" ] || ok=0
  if [ "${want_body#!}" != "$want_body" ]; then
    if printf '%s' "$body" | grep -Eq -- "${want_body#!}"; then ok=0; fi
  elif ! printf '%s' "$body" | grep -Eq -- "$want_body"; then
    ok=0
  fi
  if [ "$ok" = 1 ]; then
    echo "  ok   $method $path (Accept: $accept) -> $status"
  else
    echo "  FAIL $method $path (Accept: $accept) -> $status, want $want_status and body ${want_body}; body: ${body:0:120}"
    fails=$((fails + 1))
  fi
}

# expect_vary PORT PATH ACCEPT WANT: the response's Vary header is WANT
# ("" = no Vary header).
expect_vary() {
  local port="$1" path="$2" accept="$3" want="$4" got
  got="$(curl -s -o /dev/null -D - -H "Accept: $accept" "http://127.0.0.1:$port$path" \
    | tr -d '\r' | awk -F': ' 'tolower($1) == "vary" { print $2 }' | paste -sd, -)"
  if [ "$got" = "$want" ]; then
    echo "  ok   GET $path (Accept: $accept) -> Vary: ${got:-<none>}"
  else
    echo "  FAIL GET $path (Accept: $accept) -> Vary: ${got:-<none>}, want ${want:-<none>}"
    fails=$((fails + 1))
  fi
}

expect_closed() {
  local port="$1"
  expect "$port" GET /llm.md '*/*' 404 '!stub-upstream'
  expect "$port" GET /tx/0xabc/llm.md '*/*' 404 '!stub-upstream'
  expect "$port" GET /llms.txt '*/*' 404 '!stub-upstream'
  expect "$port" POST /mcp 'application/json' 404 '!stub-upstream'
  expect "$port" GET /blocks 'text/markdown' 200 '!stub-upstream'
  expect "$port" GET /api/stats '*/*' 200 'stub-upstream /api/stats'
  expect_vary "$port" /blocks 'text/html' ''
}

# expect_refused NAME WANT_LOG [ENV...]: the container must exit by itself,
# non-zero, within 10 s, logging WANT_LOG.
expect_refused() {
  local name="$run_id-$1" want_log="$2"; shift 2
  local envs=()
  for e in "$@"; do envs+=(-e "$e"); done
  docker run -d --name "$name" --network "$net" "${envs[@]}" "$image" >/dev/null
  local running=true
  for _ in $(seq 1 50); do
    running="$(docker inspect -f '{{.State.Running}}' "$name")"
    [ "$running" = false ] && break
    sleep 0.2
  done
  local code logs
  code="$(docker inspect -f '{{.State.ExitCode}}' "$name")"
  logs="$(docker logs "$name" 2>&1)"
  if [ "$running" = false ] && [ "$code" != 0 ] && printf '%s' "$logs" | grep -Fq -- "$want_log"; then
    echo "  ok   refused to start ($*), exit $code"
  else
    echo "  FAIL with $*: running=$running exit=$code, want exit != 0 and log \"$want_log\"; log: ${logs:0:160}"
    fails=$((fails + 1))
  fi
}

echo "default (no AGENT_ENDPOINTS):"
expect_closed "$(start_frontend default)"

echo "PRIVACY_MODE=true:"
expect_closed "$(start_frontend privacy PRIVACY_MODE=true)"

echo "VITE_PRIVACY_MODE=true:"
expect_closed "$(start_frontend vite-privacy VITE_PRIVACY_MODE=true)"

echo "AGENT_ENDPOINTS=false:"
expect_closed "$(start_frontend off AGENT_ENDPOINTS=false)"

echo "AGENT_ENDPOINTS=true:"
port="$(start_frontend on AGENT_ENDPOINTS=true)"
expect "$port" GET /llm.md '*/*' 200 'stub-upstream /llm.md$'
expect "$port" GET /tx/0xabc/llm.md '*/*' 200 'stub-upstream /tx/0xabc/llm.md$'
expect "$port" GET /llms.txt '*/*' 200 'stub-upstream /llms.txt$'
expect "$port" POST /mcp 'application/json' 200 'stub-upstream /mcp$'
expect "$port" GET /blocks 'text/markdown' 200 'stub-upstream /blocks/llm.md$'
expect "$port" GET / 'text/markdown' 200 'stub-upstream /llm.md$'
expect "$port" GET /blocks 'text/html' 200 '!stub-upstream'
expect "$port" GET /assets/app.js 'text/markdown' 404 '!stub-upstream'
# The same URL answers HTML or Markdown by Accept: both say so.
expect_vary "$port" /blocks 'text/html' 'Accept'
expect_vary "$port" /blocks 'text/markdown' 'Accept'
expect_vary "$port" /tx/0xabc/llm.md '*/*' 'Accept'

echo "refused configurations:"
expect_refused privacy-on 'not allowed in privacy mode' AGENT_ENDPOINTS=true PRIVACY_MODE=true
expect_refused privacy-on-1 'not allowed in privacy mode' AGENT_ENDPOINTS=true PRIVACY_MODE=1
expect_refused vite-privacy-on 'not allowed in privacy mode' AGENT_ENDPOINTS=true VITE_PRIVACY_MODE=true
expect_refused ops-v2-on 'not allowed in privacy mode' AGENT_ENDPOINTS=true VITE_AUTH_PROTOCOL=ops-v2
expect_refused unknown 'must be true or false' AGENT_ENDPOINTS=yes

# One image carries both browser entries; EXPLORER_AUTH_PROTOCOL=ops-v2 serves
# the OPS V2 one. The runtime target has no app build, so a stand-in V2 entry
# is layered on top of it here.
printf 'FROM %s\nUSER root\nRUN printf "<html><meta name=\\"explorer-entry\\" content=\\"ops-v2\\">v2-entry</html>" > /usr/share/nginx/ui-v2/index-v2.html && mkdir -p /usr/share/nginx/ui-v2/assets && printf "v2-asset" > /usr/share/nginx/ui-v2/assets/app-v2.js\nUSER nginx\n' "$base_image" \
  | docker build --quiet -t "$base_image-v2" - >/dev/null
image="$base_image-v2"

echo "EXPLORER_AUTH_PROTOCOL=ops-v2:"
port="$(start_frontend v2 EXPLORER_AUTH_PROTOCOL=ops-v2)"
expect "$port" GET / 'text/html' 200 'v2-entry'
expect "$port" GET /tx/0xabc 'text/html' 200 'v2-entry'
expect "$port" GET /assets/app-v2.js '*/*' 200 'v2-asset'
expect "$port" GET /config.js '*/*' 200 '__runtimeConfig'
expect "$port" GET /api/stats '*/*' 200 'stub-upstream /api/stats'
expect "$port" GET /llms.txt '*/*' 404 '!stub-upstream'

echo "same image without EXPLORER_AUTH_PROTOCOL:"
port="$(start_frontend v1-default)"
expect "$port" GET / 'text/html' 200 '!v2-entry'

echo "refused protocol configurations:"
expect_refused unknown-protocol 'EXPLORER_AUTH_PROTOCOL must be unset or ops-v2' EXPLORER_AUTH_PROTOCOL=ops-v1
expect_refused v2-agent-on 'not allowed in privacy mode' EXPLORER_AUTH_PROTOCOL=ops-v2 AGENT_ENDPOINTS=true
# The runtime target alone has no V2 entry: the swap fails and the container
# must not fall back to serving something else.
image="$base_image"
expect_refused v2-entry-missing 'V2 browser entry is missing' EXPLORER_AUTH_PROTOCOL=ops-v2

if [ "$fails" != 0 ]; then
  echo "$fails check(s) failed"
  exit 1
fi
echo "all checks passed"
