# syntax=docker/dockerfile:1
#
# THOR Lens as a service: the network receiver for THOR scans, MCP for AI
# clients and the web interface in one container.
#
#   docker build -t thor-lens .
#   docker run -p 8080:8080 -p 9443:9443 -v thor-lens-data:/data thor-lens
#
# The build follows .github/scripts/build-release.sh: the web UI from a clean
# `npm ci`, the third-party notices, and both binaries with cgo (DuckDB and
# SQLite) and the Go toolchain that go.mod names. See README.md, "Container
# image".

ARG GO_VERSION=1.26
ARG NODE_VERSION=22
ARG DEBIAN_RELEASE=bookworm

FROM node:${NODE_VERSION}-${DEBIAN_RELEASE}-slim AS node

FROM golang:${GO_VERSION}-${DEBIAN_RELEASE} AS build
COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=node /usr/local/lib/node_modules /usr/local/lib/node_modules
RUN ln -s ../lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm \
    && ln -s ../lib/node_modules/npm/bin/npx-cli.js /usr/local/bin/npx
WORKDIR /src

# The dependencies change less often than the sources.
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    GOTOOLCHAIN="$(sed -n 's/^toolchain //p' go.mod)" go mod download
COPY web/package.json web/package-lock.json web/
RUN --mount=type=cache,target=/root/.npm \
    cd web && npm ci --no-audit --no-fund

COPY . .

# The version the binaries and the web UI show, such as 0.11.0. The default is
# the release line of internal/version/VERSION with the suffix -container.
ARG THORLENS_VERSION=
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    set -eu; \
    export GOTOOLCHAIN="$(sed -n 's/^toolchain //p' go.mod)" CGO_ENABLED=1; \
    version="${THORLENS_VERSION:-$(cat internal/version/VERSION)-container}"; \
    export THORLENS_VERSION="${version}"; \
    mkdir -p /out; \
    (cd web && npm run build); \
    node .github/scripts/third-party.mjs --notices /out/THIRD_PARTY_NOTICES.txt --version "${version}"; \
    cp /out/THIRD_PARTY_NOTICES.txt internal/server/static/dist/; \
    ldflags="-X github.com/NextronSystems/thor-lens/internal/version.Version=${version}"; \
    go build -trimpath -ldflags "${ldflags}" -o /out/thorlens ./cmd/thorlens; \
    go build -trimpath -ldflags "${ldflags}" -o /out/thorlens-agents ./cmd/thorlens-agents; \
    /out/thorlens --version

FROM debian:${DEBIAN_RELEASE}-slim AS runtime

# ca-certificates: the AI workers call model providers over HTTPS. tzdata: the
# IANA names of --ingest-log-timezone. curl: the health check below.
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl tzdata \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --system --gid 10001 thorlens \
    && useradd --system --uid 10001 --gid thorlens --home-dir /data --shell /usr/sbin/nologin thorlens \
    && install -d -o thorlens -g thorlens -m 0700 /data

COPY --from=build /out/thorlens /out/thorlens-agents /usr/local/bin/
COPY --from=build /out/THIRD_PARTY_NOTICES.txt /src/LICENSE /usr/share/doc/thor-lens/

LABEL org.opencontainers.image.title="THOR Lens" \
      org.opencontainers.image.description="Receives THOR scan logs, serves them to AI clients over MCP and shows them as a forensic timeline" \
      org.opencontainers.image.vendor="Nextron Systems"

# serve reads the flags its command line leaves out from THORLENS_<FLAG>.
# These make the container a service: cases, scenarios, agent configuration
# and the access token below /data, the web interface and MCP reachable
# through a published port, and the network receiver on.
ENV THORLENS_DATA_DIR=/data \
    THORLENS_BIND_ADDRESS=0.0.0.0 \
    THORLENS_INGEST_LISTEN=0.0.0.0:9443

USER 10001:10001
WORKDIR /data
VOLUME /data

# 8080: web interface and MCP, with the access token. 9443: THOR senders.
EXPOSE 8080 9443

# /healthz needs no access token and answers requests for 127.0.0.1.
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 \
    CMD curl -fsS -o /dev/null "http://127.0.0.1:${THORLENS_PORT:-8080}/healthz" || exit 1

ENTRYPOINT ["thorlens"]
CMD ["serve"]
