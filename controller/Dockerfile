FROM --platform=$BUILDPLATFORM node:22-alpine AS web-builder
WORKDIR /web
ARG NPM_REGISTRY=
COPY web/package.json web/package-lock.json ./
RUN if [ -n "$NPM_REGISTRY" ]; then npm config set registry "$NPM_REGISTRY"; fi && npm ci
COPY web/ .
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS builder
WORKDIR /src/controller
ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=${GOPROXY}
COPY controller/go.mod controller/go.sum ./
RUN go mod download
COPY controller/ .
COPY --from=web-builder /web/dist ./internal/web/static
ARG PROJECT_VERSION=dev
ARG GIT_COMMIT=unknown
ARG BUILD_TIME=unknown
ARG MOSDNS_BASE=9cfb7ce
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w -X github.com/managed-dns/controller/internal/version.ProjectVersion=${PROJECT_VERSION} -X github.com/managed-dns/controller/internal/version.GitCommit=${GIT_COMMIT} -X github.com/managed-dns/controller/internal/version.MosdnsBase=${MOSDNS_BASE} -X github.com/managed-dns/controller/internal/version.BuildTime=${BUILD_TIME}" -o /out/controller ./cmd/controller

FROM alpine:3.22
RUN apk add --no-cache ca-certificates wget nftables && addgroup -S controller && adduser -S -G controller -u 10001 controller && mkdir -p /var/lib/mosdns-controller && chown controller:controller /var/lib/mosdns-controller
COPY --from=builder /out/controller /usr/local/bin/controller
USER controller
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/controller"]
