# Build from the repository root: docker build -f cmd/mikan-sub/Dockerfile -t mikan-sub .
# The Go of the release image's build (the Dockerfile at the root), the same line: the relay
# a server runs comes from that image, and CI holds the two to each other.
FROM golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5 AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY cmd/mikan-sub/ ./cmd/mikan-sub/
COPY internal/subrelay/ ./internal/subrelay/
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /mikan-sub ./cmd/mikan-sub

FROM alpine:3.25@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc
RUN apk add --no-cache ca-certificates libcap && \
    addgroup -S -g 65532 mikan && adduser -S -D -H -u 65532 -G mikan mikan && \
    mkdir -p /data/acme && chown -R 65532:65532 /data && chmod 700 /data/acme
COPY --chmod=755 --from=build /mikan-sub /usr/local/bin/mikan-sub
RUN setcap cap_net_bind_service=+ep /usr/local/bin/mikan-sub
USER 65532:65532
EXPOSE 80 443
ENTRYPOINT ["/usr/local/bin/mikan-sub"]
