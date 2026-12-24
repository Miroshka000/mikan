# The fakes of the outside services, for the stands. Build from the repository root:
#   docker build -f test/fakes/Dockerfile -t fakes-telegram .
# On a stand's network: docker run --network-alias telegram fakes-telegram, and
# MIKAN_TG_API=http://telegram:8081; as api.telegram.org itself: -listen :443 -cert … -key ….
FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY test/addons-net/command/ ./test/addons-net/command/
COPY test/fakes/ ./test/fakes/
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /fakes-telegram ./test/fakes/cmd/telegram

FROM scratch
COPY --from=build /fakes-telegram /fakes-telegram
EXPOSE 8081
ENTRYPOINT ["/fakes-telegram"]
CMD ["-listen", ":8081"]
