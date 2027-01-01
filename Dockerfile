# Stage 1: Build Vue 3 frontend
FROM node:22-alpine AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
COPY internal/server/inbound_combinations.json /src/internal/server/inbound_combinations.json
RUN npm run build

# Stage 2: Build single static Go binary with embedded frontend
FROM golang:1.26-alpine AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY --from=web-builder /src/internal/webui/dist ./internal/webui/dist
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/3x-ui-portal ./cmd/server

# Stage 3: Minimal runtime image
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata wget setpriv nftables \
    && adduser -D -u 10001 portal \
    && mkdir -p /data/downloads \
    && chown -R portal:portal /data

WORKDIR /app
COPY --from=go-builder /out/3x-ui-portal /app/3x-ui-portal
COPY scripts/docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
RUN chmod 0755 /usr/local/bin/docker-entrypoint.sh

USER portal
ENV PORTAL_LISTEN=:8080 \
    PORTAL_DATA_DIR=/data

EXPOSE 8080
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null 2>&1 || exit 1

ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh"]
CMD ["/app/3x-ui-portal"]
