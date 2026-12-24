# prepare.sh puts the relay and the application, both static, beside this file.
FROM scratch
WORKDIR /app
COPY relay app mikan.addon.json ./
ENTRYPOINT ["/app/relay", "--app", "http://127.0.0.1:8080", "--", "/app/app"]
