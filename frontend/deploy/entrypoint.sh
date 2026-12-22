#!/bin/sh
# Generate runtime config from environment variables.
# All VITE_* env vars are exposed to the browser via window.__runtimeConfig.
#
# SECURITY: Values are sanitized to prevent XSS. Only VITE_* prefixed
# variables are included — never put secrets in VITE_* env vars.

CONFIG_FILE="/usr/share/nginx/html/config.js"

echo "window.__runtimeConfig = {" > "$CONFIG_FILE"

# Iterate all env vars starting with VITE_
env | grep '^VITE_' | sort | while IFS='=' read -r key value; do
  # Sanitize value to prevent XSS:
  #   1. Escape backslashes first (\ → \\)
  #   2. Escape double quotes (" → \")
  #   3. Remove newlines/carriage returns (break JS string literals)
  #   4. Escape </script> sequences (break out of script tag)
  sanitized=$(printf '%s' "$value" | \
    sed 's/\\/\\\\/g' | \
    sed 's/"/\\"/g' | \
    tr -d '\n\r' | \
    sed 's/<\/script>/<\\\/script>/gi')
  echo "  \"$key\": \"$sanitized\"," >> "$CONFIG_FILE"
done

echo "};" >> "$CONFIG_FILE"

echo "Runtime config generated with $(grep -c '"VITE_' "$CONFIG_FILE") variables"

# Agent endpoints (/llm.md pages, /llms.txt, /mcp) are proxied to the
# public-api only on AGENT_ENDPOINTS=true. The public-api reads the indexer
# directly, so a privacy-mode deployment (PRIVACY_MODE set, or the frontend's
# own VITE_PRIVACY_MODE=true) must never route to it: the combination is a
# startup error rather than a silent bypass of redaction.
AGENT_CONF_DIR="/etc/nginx/agent-endpoints"
AGENT_CONF_SRC="/etc/nginx/agent-endpoints.d"
rm -f "$AGENT_CONF_DIR"/*.conf
case "${AGENT_ENDPOINTS:-false}" in
  true)
    if [ "${PRIVACY_MODE:-false}" != "false" ] || [ "${VITE_PRIVACY_MODE:-false}" = "true" ] ||
       [ "${VITE_AUTH_PROTOCOL:-}" = "ops-v2" ] || [ "${EXPLORER_AUTH_PROTOCOL:-}" = "ops-v2" ]; then
      echo "AGENT_ENDPOINTS=true is not allowed in privacy mode" >&2
      exit 1
    fi
    cp "$AGENT_CONF_SRC/agent-endpoints-on.conf" "$AGENT_CONF_DIR/agent-endpoints.conf"
    echo "Agent endpoints: on"
    ;;
  false)
    cp "$AGENT_CONF_SRC/agent-endpoints-off.conf" "$AGENT_CONF_DIR/agent-endpoints.conf"
    echo "Agent endpoints: off"
    ;;
  *)
    echo "AGENT_ENDPOINTS must be true or false, got: ${AGENT_ENDPOINTS}" >&2
    exit 1
    ;;
esac

# The native privacy API already logs route patterns. The edge must not
# record browser locations or OAuth callback query parameters.
if [ "${VITE_AUTH_PROTOCOL:-}" = "ops-v2" ] || [ "${EXPLORER_AUTH_PROTOCOL:-}" = "ops-v2" ]; then
  printf '%s\n' 'access_log off;' > /etc/nginx/conf.d/00-native-access-log.conf || exit 1
else
  rm -f /etc/nginx/conf.d/00-native-access-log.conf
fi

# Start nginx
exec nginx -g "daemon off;"
