# syntax=docker/dockerfile:1.7
# The relay for an addon without the SDK (spec 12.6), to be copied into the addon's own image:
#   COPY --from=ghcr.io/getmikan/addon-relay:<version>@sha256:… /relay /relay
# The context is the module, sdk/addon-go:
#   docker buildx build --platform linux/amd64,linux/arm64 --build-arg VERSION=1.0.0 \
#     -f sdk/addon-go/cmd/addon-relay/Dockerfile sdk/addon-go
FROM --platform=$BUILDPLATFORM golang:1.27.5@sha256:6db9523eb7ed8157357b9730693b4f860d7b087b22b3beda68c31f222a90f3c4 AS build
WORKDIR /src
COPY . .
ARG VERSION=devel
# BuildKit fills these in for each platform; a default here would win over it.
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -buildvcs=false -ldflags "-s -w -X main.version=${VERSION}" -o /relay ./cmd/addon-relay

FROM scratch
COPY --from=build /relay /relay
ENTRYPOINT ["/relay"]
