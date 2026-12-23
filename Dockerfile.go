# Audiograft (Go + Svelte). Build:  docker build -f Dockerfile.go -t audiograft .
# Three stages: the page is built with Node, the program with Go, and only the result is kept.

# 1) The Svelte page
FROM node:22-slim AS web
WORKDIR /web
COPY web/package.json ./
RUN npm install --no-audit --no-fund
COPY web/ ./
RUN npm run build

# 2) The Go program. SQLite is the C library, linked through cgo (no third-party Go module needed).
FROM golang:1.24-bookworm AS build
RUN apt-get update && apt-get install -y --no-install-recommends gcc libc6-dev libsqlite3-dev \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /src/go
COPY go/ ./
COPY --from=web /web/dist/ ./internal/web/ui/
ARG VERSION=next
RUN go vet ./... && CGO_ENABLED=1 go build -trimpath -ldflags "-s -w -X github.com/flipou83/audiograft/internal/web.Version=${VERSION}" \
    -o /out/audiograft ./cmd/audiograft

# 2b) Only the program, used by the CI to publish the in-app update (not part of the image)
FROM scratch AS binary
COPY --from=build /out/audiograft /audiograft

# 2c) dovi_tool (tells a full Dolby Vision enhancement layer, FEL, from a minimal one, MEL): its published program
FROM debian:bookworm-slim AS dovi
ARG TARGETARCH
ARG DOVI=2.3.4
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl \
    && case "${TARGETARCH:-amd64}" in arm64) A=aarch64 ;; *) A=x86_64 ;; esac \
    && curl -fsSL "https://github.com/quietvoid/dovi_tool/releases/download/${DOVI}/dovi_tool-${DOVI}-${A}-unknown-linux-musl.tar.gz" -o /tmp/dovi.tar.gz \
    && mkdir /out && tar -xzf /tmp/dovi.tar.gz -C /out && /out/dovi_tool --version

# 3) What runs: the program + SQLite's library + the tools it calls (they are not rewritten, only called)
FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates ffmpeg mediainfo mkvtoolnix libsqlite3-0 xz-utils \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/audiograft /usr/local/bin/audiograft
COPY --from=dovi /out/dovi_tool /usr/local/bin/dovi_tool
# Runs as root by default so an existing /config keeps working. For a non-root run, set the user in your TrueNAS app
# (e.g. 568) and give that user the /config folder.
ENV AUDIOGRAFT_CONFIG_DIR=/config AUDIOGRAFT_PORT=8201 TMPDIR=/tmp
VOLUME /config
EXPOSE 8201
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s CMD ["/usr/local/bin/audiograft", "-healthcheck"]
ENTRYPOINT ["/usr/local/bin/audiograft"]
