FROM node:24.24.0-alpine3.24 AS builder

# Upgrade system packages
RUN apk update --no-cache && apk upgrade --no-cache

# Install build dependencies for native modules
RUN apk add --no-cache python3 make g++

WORKDIR /app

COPY package*.json ./
RUN npm ci --legacy-peer-deps

COPY . .

# Build-time args are no longer needed for deployment configuration.
# All VITE_* vars are injected at container startup via entrypoint.sh.
# These ARGs are kept only for backward compatibility with CI builds
# that pass --build-arg.
ARG VITE_CHAIN_ID=
ARG VITE_NETWORK_NAME=
ARG VITE_NETWORK_CURRENCY=
ARG VITE_RPC_URL=
ENV VITE_CHAIN_ID=$VITE_CHAIN_ID
ENV VITE_NETWORK_NAME=$VITE_NETWORK_NAME
ENV VITE_NETWORK_CURRENCY=$VITE_NETWORK_CURRENCY
ENV VITE_RPC_URL=$VITE_RPC_URL

# Both browser entries: the V1 app in dist/ and the OPS V2 entry in dist-v2/.
# EXPLORER_AUTH_PROTOCOL selects one at container startup (deploy/entrypoint.sh).
RUN npm run build && node node_modules/vite/bin/vite.js build --config vite.v2.config.ts

# The nginx runtime without the built app; frontend/deploy/test-nginx.sh
# builds this target alone to test the routing.
FROM nginx:1.31.11-alpine@sha256:05bbdd396baa23e1a0d84ea5d8794b5fc2ff3f1039570159041fd859d7fec96e AS runtime

# Refresh runtime packages and fail if the Brotli security fix is unavailable.
RUN apk update --no-cache && apk upgrade --no-cache \
    && apk add --no-cache "brotli-libs>=1.2.1-r0"

COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY nginx/agent-endpoints-on.conf nginx/agent-endpoints-off.conf /etc/nginx/agent-endpoints.d/

# Create nginx cache/pid directories writable by non-root
RUN mkdir -p /var/cache/nginx /var/run /etc/nginx/agent-endpoints /usr/share/nginx/ui-v2 && \
    chown -R nginx:nginx /var/cache/nginx /var/run /usr/share/nginx/html /etc/nginx/conf.d /etc/nginx/agent-endpoints && \
    sed -i 's|/run/nginx.pid|/tmp/nginx.pid|' /etc/nginx/nginx.conf

# Copy entrypoint script
COPY deploy/entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh

EXPOSE 80

USER nginx

ENTRYPOINT ["/entrypoint.sh"]

FROM runtime

COPY --from=builder --chown=nginx:nginx /app/dist /usr/share/nginx/html
COPY --from=builder /app/dist-v2 /usr/share/nginx/ui-v2
