# WapiX in one image: gateway, dashboard and landing page.
# Three stages: dashboard build, Go build, small runtime.

# Dashboard (React + Ant Design)
FROM node:20-alpine AS web
WORKDIR /build/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# Go gateway
FROM golang:1.26-alpine AS server
WORKDIR /build
COPY go.mod go.sum ./
COPY third_party/ ./third_party/
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /wapix ./cmd/server

# Runtime
FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata ffmpeg \
 && addgroup -S wapix && adduser -S wapix -G wapix \
 && mkdir -p /app/data/media && chown -R wapix:wapix /app
WORKDIR /app
COPY --from=server /wapix /app/wapix
COPY --from=web /build/web/dist /app/web/dist
COPY landing/ /app/landing/
USER wapix
ENV WAPIX_ADDR=:8080 \
    WAPIX_WEB_DIR=/app/web/dist \
    WAPIX_LANDING_DIR=/app/landing \
    WAPIX_MEDIA_DIR=/app/data/media
EXPOSE 8080
VOLUME ["/app/data"]
HEALTHCHECK --interval=30s --timeout=5s --start-period=15s \
  CMD wget -qO- http://127.0.0.1:${PORT:-8080}/health || exit 1
ENTRYPOINT ["/app/wapix"]
