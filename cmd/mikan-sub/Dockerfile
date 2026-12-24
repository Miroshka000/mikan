# Build from the repository root: docker build -f cmd/mikan-sub/Dockerfile -t mikan-sub .
# The Go of the release image's build (the Dockerfile at the root), the same line: the relay
# a server runs comes from that image, and CI holds the two to each other.
FROM golang:1.27.5@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY cmd/mikan-sub/ ./cmd/mikan-sub/
COPY internal/subrelay/ ./internal/subrelay/
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /mikan-sub ./cmd/mikan-sub

FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
RUN apk add --no-cache ca-certificates libcap && \
    addgroup -S -g 65532 mikan && adduser -S -D -H -u 65532 -G mikan mikan && \
    mkdir -p /data/acme && chown -R 65532:65532 /data && chmod 700 /data/acme
COPY --chmod=755 --from=build /mikan-sub /usr/local/bin/mikan-sub
RUN setcap cap_net_bind_service=+ep /usr/local/bin/mikan-sub
USER 65532:65532
EXPOSE 80 443
ENTRYPOINT ["/usr/local/bin/mikan-sub"]
