#!/usr/bin/env bash
# Checks the privacy overlay's public-api settings, alone and under the prod
# overlay. The public-api reads the indexer directly, past the Open Privacy
# Suite, so with docker-compose.privacy.yml it must:
#   - run with PRIVACY_MODE=true (it then serves no chain data),
#   - have AGENT_ENDPOINTS off,
#   - publish no host port;
# and the frontend's API docs page must not point at it. The standalone stack
# keeps publishing the port.
#
# Usage: scripts/test-privacy-compose.sh   (needs Docker Compose v2.24+, python3)
set -euo pipefail

cd "$(dirname "$0")/.."
fails=0

# The prod overlay requires these; dummy values are enough to render the config.
export DATABASE_URL=postgres://u:p@db:5432/x RPC_URL=http://node:8545 INDEXER_URL=indexer:50051 \
  INDEXER_POSTGRES_PASSWORD=x CORS_ALLOWED_ORIGINS=https://explorer.example

check() {
  local name=$1 expect=$2
  shift 2
  local out
  if ! out=$(docker compose "$@" config --format json | python3 -c '
import json, sys
expect = sys.argv[1]
svc = json.load(sys.stdin)["services"]
pub, fe = svc["public-api"], svc["frontend"]
env = pub.get("environment") or {}
problems = []
if expect == "privacy":
    if pub.get("ports"):
        problems.append("public-api publishes %s" % pub["ports"])
    if env.get("PRIVACY_MODE") != "true":
        problems.append("public-api PRIVACY_MODE=%r" % env.get("PRIVACY_MODE"))
    if env.get("AGENT_ENDPOINTS", "false") != "false":
        problems.append("public-api AGENT_ENDPOINTS=%r" % env.get("AGENT_ENDPOINTS"))
    if (fe.get("environment") or {}).get("VITE_PUBLIC_API_URL"):
        problems.append("frontend VITE_PUBLIC_API_URL=%r" % fe["environment"]["VITE_PUBLIC_API_URL"])
else:
    if not pub.get("ports"):
        problems.append("standalone public-api publishes no port")
print("; ".join(problems))
sys.exit(1 if problems else 0)
' "$expect"); then
    echo "FAIL $name: $out"
    fails=$((fails + 1))
  else
    echo "ok   $name"
  fi
}

check "privacy overlay" privacy -f docker-compose.yml -f docker-compose.privacy.yml
check "privacy + prod overlays" privacy -f docker-compose.yml -f docker-compose.privacy.yml -f docker-compose.prod.yml
check "standalone" standalone -f docker-compose.yml

if [ "$fails" -gt 0 ]; then
  echo "$fails check(s) failed"
  exit 1
fi
