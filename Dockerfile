# syntax=docker/dockerfile:1

# Both build stages run on the build machine's platform. Go cross-compiles, so
# no emulation is needed for the other architecture.
FROM --platform=$BUILDPLATFORM node:26-alpine AS web
RUN npm install --global pnpm@12.30.1
WORKDIR /src/web
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yam[l] ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist ./web/dist
ARG VERSION=dev
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /out/kura ./cmd/kura
RUN mkdir /out/data

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/kura /usr/local/bin/kura
# A new named volume takes its owner from this folder.
COPY --from=build --chown=65532:65532 /out/data /data
COPY LICENSE /LICENSE
ENV KURA_ADDR=0.0.0.0:8080 KURA_DATA_DIR=/data
USER 65532:65532
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 CMD ["/usr/local/bin/kura", "health"]
ENTRYPOINT ["/usr/local/bin/kura"]
CMD ["serve"]
