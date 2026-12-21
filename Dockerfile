# Multi-stage Dockerfile for Koda Go backend (Railway / Cloud Run / Container runtime)
# Stage 1: Build static Go binary
FROM golang:1.24-alpine AS builder

WORKDIR /app

# Install ca-certificates and git
RUN apk add --no-cache ca-certificates git

# Copy dependency manifests
COPY go.mod go.sum ./
RUN go mod download

# Copy source code, migrations, and embedded web distribution assets
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY web/ ./web/
COPY migrations/ ./migrations/

# Compile static binary for Linux amd64
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-w -s" -o /koda ./cmd/koda

# Stage 2: Minimal runtime image
FROM alpine:3.20

WORKDIR /app

# CA certificates for outbound TLS connections and timezones
RUN apk add --no-cache ca-certificates tzdata wget

# Create unprivileged non-root service user
RUN addgroup -S koda && adduser -S -G koda -u 10001 koda

# Copy compiled binary from builder
COPY --from=builder /koda /app/koda
COPY --from=builder /app/migrations /app/migrations

# Setup runtime data directory owned by non-root user
RUN mkdir -p /app/.koda/data && chown -R koda:koda /app

USER koda:koda

# Platform defaults (Railway / Cloud Run injects PORT)
ENV PORT=8080
ENV KODA_HOST=0.0.0.0
ENV KODA_DATA_DIR=/app/.koda/data

EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD wget --no-verbose --tries=1 --spider http://127.0.0.1:${PORT}/healthz || exit 1

ENTRYPOINT ["/app/koda"]
