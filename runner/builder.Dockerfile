# syntax=docker/dockerfile:1.29.0@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

# Cross-compile the same kura binary as the server and runner images.
# web/dist/.gitkeep stands in for the web app because the build worker serves no UI.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine3.25@sha256:373193bcdbf03ded14f4fce730caddd5fd877bebf719d7829c50a75589e45c8d AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /out/kura ./cmd/kura
RUN mkdir -p /out/work/projects /out/work/tmp /out/run/kura-build /out/run/kura-proxy \
    && chmod 0700 /out/work /out/work/projects /out/work/tmp /out/run/kura-build /out/run/kura-proxy

# Debian 13.7 (released 2026-11-05), matching runner/Dockerfile.
# Ships git, a C toolchain, python3, curl, file, ripgrep, pinned mise (v2026.12.6, released 2026-12-09),
# and Debian's chromium-headless-shell (156.0.8078.159-1~deb13u1, security update) with
# fonts-liberation (1:2.1.5-3) for rendering UI screenshots without Node.
# Go and Node are not baked in; build_setup installs needed toolchains into /work via mise.
FROM debian:13.7-slim@sha256:a72b4433de1cf7d6bae0c4cee74d0547f58601a643b3375f070c51600d63b6b2
ARG TARGETARCH
# mise v2026.12.6 published 2026-12-09; SHA-256 values from upstream SHASUMS256.txt.
ARG MISE_VERSION=v2026.12.6
ARG MISE_SHA256_AMD64=073b574ef96a105ce36b0a7cfd714f5f2030b4da6639a5189e08cf95d32377a8
ARG MISE_SHA256_ARM64=b9feb492d97f0005cb26c6f3be4a7f217cd14937be6d3eae1214254e1cf2a8b6
# Debian trixie-security update (newer than 14 days for browser security fixes).
ARG CHROMIUM_VERSION=156.0.8078.159-1~deb13u1
ARG FILE_VERSION=1:5.46-5
ARG FONTS_LIBERATION_VERSION=1:2.1.5-3
ARG RIPGREP_VERSION=14.1.1-1+b4

RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        build-essential \
        ca-certificates \
        chromium-headless-shell=${CHROMIUM_VERSION} \
        curl \
        file=${FILE_VERSION} \
        fonts-liberation=${FONTS_LIBERATION_VERSION} \
        git \
        pkg-config \
        python3 \
        ripgrep=${RIPGREP_VERSION} \
        xz-utils \
    && case "$TARGETARCH" in \
        amd64) mise_arch=x64; mise_sha="$MISE_SHA256_AMD64" ;; \
        arm64) mise_arch=arm64; mise_sha="$MISE_SHA256_ARM64" ;; \
        *) echo "unsupported arch: $TARGETARCH" >&2; exit 1 ;; \
    esac \
    && curl -fsSL -o /tmp/mise.tar.gz "https://github.com/jdx/mise/releases/download/${MISE_VERSION}/mise-${MISE_VERSION}-linux-${mise_arch}.tar.gz" \
    && echo "${mise_sha}  /tmp/mise.tar.gz" | sha256sum -c - \
    && tar -xzf /tmp/mise.tar.gz -C /usr/local --strip-components=1 mise/bin/mise \
    && rm /tmp/mise.tar.gz \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 65532 --system kura \
    && useradd --uid 65532 --gid 65532 --system --home-dir /work --no-create-home --shell /bin/sh kura

COPY --from=build /out/kura /usr/local/bin/kura
# New named volumes take their owner and mode from these directories.
COPY --from=build --chown=65532:65532 /out/work /work
COPY --from=build --chown=65532:65532 /out/run/kura-build /run/kura-build
COPY --from=build --chown=65532:65532 /out/run/kura-proxy /run/kura-proxy
RUN chmod 0700 /work /work/projects /work/tmp /run/kura-build /run/kura-proxy
COPY LICENSE THIRD_PARTY_NOTICES.md /

ENV HOME=/work \
    MISE_DISABLE_UPDATE_WARNING=1 \
    KURA_BUILD_DIR=/work \
    KURA_BUILD_SOCKET=/run/kura-build/build.sock \
    PATH=/usr/local/bin:/usr/bin:/bin \
    TMPDIR=/work/tmp \
    GOTMPDIR=/work/tmp \
    LANG=C.UTF-8

USER 65532:65532
WORKDIR /work
VOLUME ["/work", "/run/kura-build"]
ENTRYPOINT ["/usr/local/bin/kura"]
CMD ["build-worker"]
