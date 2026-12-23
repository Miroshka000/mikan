# The image of the example: mikan addon build on the server of the panel, or mikan-addon pack.
FROM --platform=$BUILDPLATFORM golang:1.27.5@sha256:6db9523eb7ed8157357b9730693b4f860d7b087b22b3beda68c31f222a90f3c4 AS build
WORKDIR /src
COPY . .
# The version of the SDK, or a folder of this one with the module in it, such as ./sdk.
ARG SDK=github.com/Miroshka000/mikan/sdk/addon-go@v1.0.0-rc.1
ARG TARGETOS TARGETARCH
# go.mod in the repository points at the module the example lies in.
RUN go mod edit -replace="github.com/Miroshka000/mikan/sdk/addon-go=$SDK" && \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -mod=mod -trimpath -ldflags "-s -w" -o /holder-bot .

FROM scratch
# For the TLS of the addon's own requests outside.
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /holder-bot /holder-bot
ENTRYPOINT ["/holder-bot"]
