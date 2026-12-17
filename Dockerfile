# syntax=docker/dockerfile:1.7
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
ARG TARGETOS
ARG TARGETARCH
ARG TARGETVARIANT
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH GOARM=${TARGETVARIANT#v} \
    go build -trimpath -ldflags="-s -w -X main.version=$VERSION" -o /out/nexus-copy-cli ./cmd

FROM gcr.io/distroless/static-debian12:nonroot
# Default config path: /config/nexus-copy-cli/config.yaml
ENV XDG_CONFIG_HOME=/config
ARG REPOSITORY_URL
LABEL org.opencontainers.image.source=$REPOSITORY_URL
LABEL org.opencontainers.image.description="Copy maven artifacts by GAV between Nexus Repository Manager 2/3 servers"
LABEL org.opencontainers.image.licenses=MIT
COPY --from=build /out/nexus-copy-cli /nexus-copy-cli
ENTRYPOINT ["/nexus-copy-cli"]
