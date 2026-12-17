FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS builder
ARG TARGETARCH
ARG TARGETOS=linux
ARG VERSION=dev
ARG COMMIT=unknown

# git is needed to fetch the private aros-utveckling Go modules directly;
# GOPRIVATE tells `go` to bypass the proxy and checksum DB for them.
RUN apk add --no-cache git
ENV GOPRIVATE=github.com/aros-utveckling/*

WORKDIR /src
COPY go.mod go.sum ./
# The PAT arrives as a BuildKit secret. It is injected only via a per-command
# git http.extraheader through GIT_CONFIG_* env — never written to disk and
# never in the fetched repos' remote URLs — so it can't leak into a cached
# layer (this stage is cached with mode=max). Requires BuildKit
# (DOCKER_BUILDKIT=1); the release workflow passes the secret as go_modules_pat.
RUN --mount=type=secret,id=go_modules_pat \
    GIT_CONFIG_COUNT=1 \
    GIT_CONFIG_KEY_0=http.https://github.com/.extraheader \
    GIT_CONFIG_VALUE_0="Authorization: Basic $(printf 'x-access-token:%s' "$(cat /run/secrets/go_modules_pat)" | base64 | tr -d '\n')" \
    go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build \
      -ldflags "-X github.com/aros-utveckling/factory-hub/internal/version.Version=${VERSION} -X github.com/aros-utveckling/factory-hub/internal/version.Commit=${COMMIT}" \
      -o /out/factory-hub ./cmd/factory-hub

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata

COPY --from=builder /out/factory-hub /usr/bin/factory-hub

EXPOSE 8080
VOLUME ["/data"]
ENV FACTORY_HUB_DATA_DIR=/data

ENTRYPOINT ["/usr/bin/factory-hub"]
