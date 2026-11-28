# syntax=docker/dockerfile:1
ARG NODE_VERSION=22
ARG GO_VERSION=1.26
ARG ALPINE_VERSION=3.23

FROM --platform=$BUILDPLATFORM node:${NODE_VERSION}-alpine AS web
WORKDIR /src/web/platform
COPY web/platform/package.json web/platform/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci
COPY web/platform/index.html web/platform/tsconfig.json web/platform/vite.config.ts ./
COPY web/platform/src ./src
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS build
ARG TARGETOS
ARG TARGETARCH
ARG VCS_REF
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY main.go ./
COPY internal ./internal
COPY pkg ./pkg
COPY www ./www
COPY --from=web /src/internal/platform/ui ./internal/platform/ui
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w -X github.com/AlexxIT/go2rtc/internal/app.BuildRevision=${VCS_REF}" -o /out/jianjia-nvr .

FROM alpine:${ALPINE_VERSION} AS runtime
RUN apk add --no-cache ca-certificates tzdata ffmpeg tini curl jq \
    && mkdir -p /config /data /usr/share/jianjia-nvr
COPY --from=build /out/jianjia-nvr /usr/local/bin/jianjia-nvr
COPY --chmod=755 docker/jianjia-entrypoint.sh /usr/local/bin/jianjia-entrypoint
COPY --chmod=755 docker/jianjia-init.sh /usr/local/bin/jianjia-init
COPY docker/jianjia.default.yaml /usr/share/jianjia-nvr/default.yaml
COPY LICENSE /usr/share/jianjia-nvr/LICENSE
WORKDIR /config
VOLUME ["/config", "/data"]
EXPOSE 11984 11555 11555/udp
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 \
    CMD curl --noproxy '*' --fail --silent --output /dev/null http://127.0.0.1:11984/api/platform/auth/status || exit 1
ENTRYPOINT ["/sbin/tini", "--", "/usr/local/bin/jianjia-entrypoint"]
CMD ["jianjia-nvr", "-config", "/config/jianjia-nvr.yaml"]
