# Build from the repository root: docker build -f cmd/mikan-sub/Dockerfile -t mikan-sub .
# The Go of the release image's build (the Dockerfile at the root), the same line: the relay
# a server runs comes from that image, and CI holds the two to each other.
FROM golang:1.27.4@sha256:5f1b98fa02fe396ebce2a0227a0e08309e11792915b9dd2e1f71053d7e7e6666 AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY cmd/mikan-sub/ ./cmd/mikan-sub/
COPY internal/subrelay/ ./internal/subrelay/
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /mikan-sub ./cmd/mikan-sub

FROM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf
RUN apk add --no-cache ca-certificates libcap && \
    addgroup -S -g 65532 mikan && adduser -S -D -H -u 65532 -G mikan mikan && \
    mkdir -p /data/acme && chown -R 65532:65532 /data && chmod 700 /data/acme
COPY --chmod=755 --from=build /mikan-sub /usr/local/bin/mikan-sub
RUN setcap cap_net_bind_service=+ep /usr/local/bin/mikan-sub
USER 65532:65532
EXPOSE 80 443
ENTRYPOINT ["/usr/local/bin/mikan-sub"]
