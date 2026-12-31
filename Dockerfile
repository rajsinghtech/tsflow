# Multi-stage build for TSFlow
# Produces a single binary with embedded SvelteKit frontend

# Frontend build stage
FROM node:26-alpine AS frontend-build

WORKDIR /app/frontend

COPY frontend/package*.json ./
RUN npm ci

COPY frontend/ ./

# SvelteKit builds to ../backend/frontend/dist via adapter config
RUN mkdir -p ../backend/frontend && npm run build

# Backend build stage
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS backend-build

ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev

WORKDIR /app/backend

RUN apk add --no-cache git ca-certificates

COPY backend/go.mod backend/go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY backend/ ./
COPY --from=frontend-build /app/backend/frontend/dist ./frontend/dist

# Cross-compile with optimizations and inject version
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -ldflags="-w -s -X main.Version=${VERSION}" -trimpath -o tsflow .

# Create data directory (including tsnet state) owned by nonroot user (65532)
RUN mkdir -p /data/tsnet-state && chown -R 65532:65532 /data

# Runtime stage - minimal distroless image
FROM gcr.io/distroless/static:nonroot

WORKDIR /app

COPY --from=backend-build /app/backend/tsflow .

# Data directory for SQLite, pre-created with nonroot ownership
COPY --from=backend-build --chown=65532:65532 /data /app/data
VOLUME /app/data

ENV ENVIRONMENT=production
ENV PORT=8080
# Inside a container the listener must accept traffic from outside it.
# Publish the port on 127.0.0.1 to keep tsflow private.
ENV TSFLOW_LISTEN_ADDR=0.0.0.0

EXPOSE 8080

USER 65532:65532

ENTRYPOINT ["/app/tsflow"]
