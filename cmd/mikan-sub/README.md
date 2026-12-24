# mikan-sub

A subscription edge for [#281](https://github.com/Miroshka000/mikan/issues/281).
Run it on a separate server or behind a CDN. It needs no database, administrator
password, secret admin path or panel TLS keys. The relay uses the existing subscription
path on the panel listener; the subscription key cannot access the administrative API. Multiple instances can share one
subscription domain; each can have its own revocable subscription API key.

## Panel setup

1. Build/update the panel with this change (migration 0080 adds the key scope).
2. In **API → New key**, select **Subscriptions**. Store the key securely: it is
   shown once. Ordinary read/full API keys are deliberately refused by the edge API.
   Put the edge's public IP in **Works from**: a stolen key then opens no subscription
   from another server.
3. In subscription settings, enable **External mikan-sub** and set `sub.example.com`.
   This keeps the existing subscription path and puts new links on HTTPS port 443.
   DNS need not point to the panel. The panel no longer orders this domain's certificate.
   Existing links to the panel continue to work. Links already handed out with a different
   port on this subscription domain need that port forwarded on the edge, or replacement
   links. Payment callback URLs stay on the panel’s own subscription listener.

The equivalent session-authenticated settings patch is:

```json
{"sub_domain":"sub.example.com","sub_external":true}
```

## Install from the panel

Open **Settings → Subscription → Main → A domain of its own for subscriptions →
Serve subscriptions from another server**. The wizard builds an SSH command for
the panel's release and gives you the DNS and key setup steps. The regular
`install.sh --sub --release VERSION` verifies and runs the host installer from
that release. This also works for a beta. The `mikan sub` command verifies the
release image and reads the subscription key without echoing it to the terminal.

Use a Linux host with Docker, curl, and free, reachable TCP ports 80 and 443. Point
the domain at the new host so the relay can obtain a certificate. The installer
checks the subscription key with the panel, then starts the relay with a
persistent ACME directory. Enable the external address in the wizard after
checking a test subscription.

If the initial HTTPS check fails, the relay stays running so it can issue a
certificate once DNS and the ports are ready. Check `docker logs mikan-sub`
and retry a subscription URL after fixing connectivity.

After updating the panel, reopen the wizard and run the newly generated command
on the same subscription server. The same `install.sh --sub --release VERSION`
command replaces the managed container and reuses the saved API key in
`/etc/mikan-sub/token` and the certificates in `/etc/mikan-sub/acme/`. If the
new container fails to start or pass the local HTTPS check, the installer
restores the previous container.

The key file is readable only by the relay's user (UID 65532, mode 0400). The
installer mounts it read-only at `/run/secrets/mikan_sub_token` and gives the
container only `MIKAN_SUB_TOKEN_FILE` with that path, so `docker inspect mikan-sub`
does not show the key. A relay set up before 0.5.2.1-rc.17 kept the key in
`/etc/mikan-sub/relay.env` and in the container's environment: the next run of
the command moves the key into `/etc/mikan-sub/token` and removes `relay.env`
once the new container runs on the file. An installer of 0.5.2.1-rc.17 or later
refuses to set up an older relay, which cannot read a key file; the panel's
command of an older release runs that release's own installer.

To replace the saved key, for example after revoking it, add `--new-key` to the
command: the installer asks for a new Subscriptions key, checks it with the panel
and saves it before it replaces the container. `MIKAN_SUB_TOKEN` in the
installer's environment replaces it the same way.

## Run on another server

Build with Go 1.27 (or use `/usr/local/bin/mikan-sub` from the project's Docker image):

```sh
go build -o mikan-sub ./cmd/mikan-sub
# MIKAN_SUB_TOKEN_FILE names a file with the key, readable only by the service account;
# MIKAN_SUB_TOKEN, the key itself, works too. With both set the file wins.
./mikan-sub -upstream 'https://panel.example.com:2053' \
  -path YOUR_EXISTING_SUB_PATH -domain sub.example.com \
  -email admin@example.com -data /var/lib/mikan-sub/acme
```

Point the domain's A/AAAA records at the edge. Allow inbound TCP 80 and 443 and
outbound HTTPS to the panel and Let's Encrypt. The panel's HTTPS certificate must
be trusted by the edge's OS; for a private CA, install that CA in its trust store.
Keep the ACME directory persistent and writable only by the service account.
Run under a supervisor with a dedicated account; grant binding to low ports or
forward 80/443 to the service. SIGTERM gracefully shuts down both listeners.

The edge keeps its restricted API token, opaque diagnostic ticket, public assets and saved profiles in memory, and its
own ACME account/certificates on disk. With a panel origin as `-upstream`, the edge derives
`/<path>/relay` automatically. An explicit relay URL can also be supplied. Resetting the
admin path does not affect edges. The relay is available on the panel listener only. Ordinary requests without a valid subscription key get the same 404/OwnSite
response as unknown paths. Only an authenticated diagnostic ticket lets a previously
authorized edge confirm that its key was revoked, without granting data access.
A valid key used outside its addresses gets 403 `key_address_denied`, and a previously
authorized edge learns there that its key is refused as if it were revoked.
Revoke an edge's key in the panel to disconnect it. Do not share ACME directories
between concurrently running instances: terminate TLS centrally or provision each
instance separately. Moving the edge requires changing DNS, not subscription links.

## Small standalone container

This image builds only the edge: no panel, web build, PostgreSQL client, or database.
Build from the repository root and give the container the key as a read-only file:

```sh
docker build -f cmd/mikan-sub/Dockerfile -t mikan-sub .
# /etc/mikan-sub/key holds the key on one line; only the container's user reads it.
chown 65532:65532 /etc/mikan-sub/key && chmod 0400 /etc/mikan-sub/key
docker run -d --name mikan-sub --restart unless-stopped \
  -v /etc/mikan-sub/key:/run/secrets/mikan-sub-key:ro \
  -e MIKAN_SUB_TOKEN_FILE=/run/secrets/mikan-sub-key -p 80:80 -p 443:443 \
  -v mikan-sub-acme:/data/acme mikan-sub \
  -upstream 'https://panel.example.com:2053' \
  -path YOUR_EXISTING_SUB_PATH -domain sub.example.com -email admin@example.com
```

The key file is a regular file of at most 4 KiB. `MIKAN_SUB_TOKEN` in an environment
file works too, but `docker inspect` shows a container's variables, the key among
them. The container runs as UID 65532; keep `NET_BIND_SERVICE` available for its low
ports. Use a separate ACME volume for each independent instance.

## Behind a CDN or reverse proxy

```sh
./mikan-sub -http -listen 127.0.0.1:8080 \
  -upstream 'https://panel.example.com:2053' \
  -path YOUR_EXISTING_SUB_PATH
```

Terminate public HTTPS for `sub.example.com` on the CDN/proxy and forward the
subscription path to this listener. Bind to a private interface when the proxy is
on another host and restrict origin access to that proxy. Disable CDN caching for
personalized pages/profiles, `/info`, and POST requests. By default, device IPs record the direct peer. To trust your reverse proxy, set
`-trusted-proxies 10.0.0.0/24 -client-ip-header X-Forwarded-For`, or select
`CF-Connecting-IP` and supply Cloudflare’s current CIDRs. No ranges are trusted by
default; restrict the origin to your proxies. For X-Forwarded-For the edge walks
right to left past trusted hops; untrusted peers cannot spoof this address.
Custom rule headers pass through, except credentials, cookies, forwarding metadata,
`X-Mikan-*` (except the client’s `X-Mikan-Features` and `X-Mikan-App`) and hop-by-hop headers.

## Behavior and limits

- The existing panel renders formats, branding, HWID-bound profiles and subscriber
  actions. Telegram Mini App requests retain Telegram's signature and origin checks.
- Only known subscription paths/methods are forwarded. Payment provider webhooks
  remain on the panel. The API of mikan's own apps (`GET <token>/app/state` and
  `app/changes`, `POST <token>/app/report` and `app/devices/<id>/unbind`) is forwarded and
  never served offline; the panel answers `app/changes` at once through the edge instead of
  holding it. Legacy imported subscription paths are not served by the edge;
  existing legacy links continue to use the panel.
- Every profile request first goes to the panel. If the panel is unreachable, returns
  500/502/503/504, or sends an incomplete response, the edge can return a previously successful
  GET profile for the exact same subscription, query, forwarded headers, host and client
  IP. A 500 is one request failing (one subscription's profile, say), so it does not count
  towards the circuit breaker below. Optional `-offline-roaming` allows a matching nonempty HWID to reuse its saved copy
  after an IP change. Enable it only if response rules and access policies do not depend
  on IP; the actual new IP is still forwarded to the panel. Requests without HWID keep
  strict IP matching. Browser pages, subscriber information and POST actions are not served offline.
- Saved profiles expire one hour after the last successful fetch, or at the subscription's
  declared expiry, whichever comes first. Configure `-offline-ttl 15m`, for example;
  `-offline-ttl 0` disables this fallback. Offline responses include `X-Mikan-Offline: true`
  and `Cache-Control: private, no-store`. Serving a saved copy does not extend its lifetime.
- Explicit 4xx refusals never use a saved copy and invalidate saved variants of that
  subscription. A response from the panel confirms successful key authentication privately.
  After successful authentication the edge receives a token-bound diagnostic ticket,
  signed with a secret which stays in the panel DB. Unmarked replies trigger a fixed,
  nonce-based HEAD probe using that ticket, with no subscriber inputs. Only an explicit
  revocation signal on that authenticated diagnostic clears everybody's profiles.
  Ordinary WAF/OwnSite replies, outages, rate limits and redirects are inconclusive. Invalid keys receive the ordinary 404/OwnSite
  without special headers; probe metadata is stripped from public responses.
  Ordinary Mini App 401s and device/rule 403s affect no other subscription. Intentional
  response-rule drops close the client connection and never trigger offline delivery.
  Successful subscriber mutations clear affected profiles; authenticated Mini App mutations
  name the account’s subscriptions to invalidate. Read-only Mini App POSTs
  (session, shop, promo history) keep them. A response already
  in flight cannot restore a profile after such invalidation.
- During an outage the edge cannot learn about new blocks, link changes, exhausted
  quotas or revoked device access. The offline TTL bounds this delay. Unknown devices,
  uncached request variants and expired copies still receive 502 when the panel is down.
- Profile storage is in memory only: at most 256 entries, 64 MiB total and 1 MiB per
  profile by default. Configure `-cache-entries 2000 -cache-bytes 268435456` for
  a larger fleet. A linked-list LRU evicts variants without scanning the whole cache;
  expired entries are swept once per minute. Restarting clears it. Public assets use a separate five-minute cache
  (128 entries, 1 MiB each). No subscriber profiles are written to disk.
- The panel’s existing address follower updates the Telegram menu, including port-only
  and external-mode changes. It checks settings every five seconds; a move Telegram
  refuses is tried again once a minute until it goes through. Addon startup retries
  unavailable panel settings without replacing the menu with an empty URL.
- The dedicated token cannot list users or call the normal panel API. Subscriber
  tokens and Telegram authentication still govern subscriber actions.
- Requests are limited to 1 MiB before forwarding; responses to 8 MiB. Slow request bodies use a separate 16-upload budget;
  at most 16 upstream requests run concurrently after body reads complete; overload returns 503 with `Retry-After: 1`. Upstream requests time out after
  30 seconds. Redirects are refused so the credential cannot follow another host.

## Fast offline mode and monitoring

After three consecutive failed profile requests (no answer, 502, 503 or 504), the circuit breaker stops contacting
an unavailable panel for ten seconds and immediately serves matching saved profiles.
After that delay, exactly one request probes recovery; other requests keep using the
cache. A successful/authoritative response closes the circuit; another failure opens
it again. Explicit 4xx responses still invalidate profiles and are not masked by cache.
Subscriber POST actions continue reaching the panel and never execute from cache.
Configure `-failure-threshold 3 -retry-delay 10s`; threshold `0` disables the breaker.
The initial failed requests can still take the normal upstream timeout. Upstream-unavailable
warnings are limited to one per minute; failure counters still count every failed request.
`-version` prints the build version without requiring configuration (source builds default
to `dev`; Docker builds accept `--build-arg VERSION=...`).

Metrics are opt-in, on a separate loopback-only listener:

```sh
./mikan-sub ... -metrics-listen 127.0.0.1:9091
curl http://127.0.0.1:9091/metrics
```

The Prometheus counters cover requests, upstream attempts/failures, offline responses,
circuit skips and overload rejections. Gauges report valid cached profiles, their bytes,
the oldest valid profile age and circuit state. No subscriber tokens, HWID, IP or URL labels are exported. `/metrics`
is never installed on the public listener. In containers, scrape inside the network
namespace (for example with an agent sharing that namespace); publishing a port does
not expose a loopback-bound metrics server.

## Integration checks

```sh
docker build --build-arg VERSION=ci -t mikan:ci .
python3 test/subrelay/run.py --image mikan:ci
```

The dedicated CI job runs the relay from the panel's release image, as `mikan sub` installs
it: the same container options, no capabilities (a namespaced sysctl opens the low ports),
the key as a read-only file of the relay's user. It also builds the standalone image above.
Then it runs real ACME HTTP-01 orders against a digest-pinned local Pebble CA, using a
trusted temporary TLS fixture.
It verifies two edges for the same subscription domain, persisted certificates after
restart, both nodes' offline delivery and recovery, and private metrics. To issue each
node's certificate, the test deliberately moves the domain's Docker DNS alias to that
node. Production deployments likewise need centralized TLS/challenge routing or staged
certificate provisioning; randomly routing HTTP-01 challenges across independent
instances does not work. Each edge keeps its own certificate volume and memory cache.

`-acme-directory https://.../dir` selects a staging/private CA; its HTTPS certificate
must be trusted by the OS. Empty uses Let's Encrypt. The test never disables TLS
verification and never sends an order to a public CA.

The ACME test makes TLS-ALPN unreachable, so success requires HTTP-01. Its
`--break-http-01` negative control also breaks HTTP-01. It requires a running, reachable
edge listener and CA logs proving that an HTTP-01 challenge was attempted and failed.
Connection refusal cannot make it pass, and any trusted successful TLS handshake fails it.

Update panel and edge together: the private authentication confirmation is part of
the relay protocol, and only confirmed responses may populate its caches.
