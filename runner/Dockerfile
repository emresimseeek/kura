# syntax=docker/dockerfile:1.29.0@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

# Cross-compile the same kura binary as the server image on the build machine.
# web/dist/.gitkeep stands in for the web app because the runner serves no UI.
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
RUN mkdir -p /out/data/runner /out/data/.local/bin /out/data/.local/share /out/data/.local/state /out/data/.config /out/data/.cache /out/run/kura-build /out/run/kura-proxy \
    && chmod 0700 /out/data /out/data/runner /out/run/kura-build /out/run/kura-proxy

# Debian 13.7 (released 2026-11-05) provides glibc, required by Antigravity CLI.
# All four agent programs distribute native Linux binaries and are NOT included
# in this image; install them into /data with "kura runner install <program>".
# bubblewrap and socat support the programs' own OS sandboxes when the container
# runtime allows unprivileged user namespaces.
FROM debian:13.7-slim@sha256:a72b4433de1cf7d6bae0c4cee74d0547f58601a643b3375f070c51600d63b6b2
RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        bubblewrap \
        ca-certificates \
        git \
        socat \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 65532 --system kura \
    && useradd --uid 65532 --gid 65532 --system --home-dir /data --no-create-home --shell /bin/sh kura

COPY --from=build /out/kura /usr/local/bin/kura
# A new named volume takes its owner and mode from /data and /run/kura-build.
COPY --from=build --chown=65532:65532 /out/data /data
COPY --from=build --chown=65532:65532 /out/run/kura-build /run/kura-build
COPY --from=build --chown=65532:65532 /out/run/kura-proxy /run/kura-proxy
RUN chmod 0700 /data /data/runner /run/kura-build /run/kura-proxy
COPY LICENSE THIRD_PARTY_NOTICES.md /

ENV HOME=/data \
    KURA_RUNNER_DIR=/data/runner \
    XDG_CONFIG_HOME=/data/.config \
    XDG_DATA_HOME=/data/.local/share \
    XDG_STATE_HOME=/data/.local/state \
    XDG_CACHE_HOME=/data/.cache \
    PATH=/data/.local/bin:/usr/local/bin:/usr/bin:/bin \
    TMPDIR=/tmp \
    LANG=C.UTF-8

USER 65532:65532
WORKDIR /data
VOLUME /data
ENTRYPOINT ["/usr/local/bin/kura"]
CMD ["runner"]
