<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/banner-en-dark.svg">
  <img alt="mikan — VPN panel on the Citrus core" src=".github/assets/banner-en-light.svg" width="100%">
</picture>

<br>

**A VPN panel that looks after itself.**

[![Docs](https://img.shields.io/badge/docs-miroshka000.github.io%2Fmikan-f07a2e?style=flat-square)](https://miroshka000.github.io/mikan/en/)
[![Release](https://img.shields.io/github/v/release/Miroshka000/mikan?color=f07a2e&label=release&style=flat-square)](https://github.com/Miroshka000/mikan/releases)
[![Image](https://img.shields.io/badge/ghcr.io-miroshka000%2Fmikan-2b8c9e?style=flat-square&logo=docker&logoColor=white)](https://github.com/Miroshka000/mikan/pkgs/container/mikan)
[![License](https://img.shields.io/badge/license-GPL--3.0-2f9e6b?style=flat-square)](LICENSE)
[![Citrus](https://img.shields.io/badge/core-Citrus-9e8eff?style=flat-square)](https://github.com/getmikan/Citrus)
[![Telegram](https://img.shields.io/badge/Telegram-channel-26a5e4?style=flat-square&logo=telegram&logoColor=white)](https://t.me/mikanvpn)
[![Telegram](https://img.shields.io/badge/Telegram-forum-26a5e4?style=flat-square&logo=telegram&logoColor=white)](https://t.me/+I2JFR7DbPow1ZmQy)

**English** · [Русский](README.ru.md) · [简体中文](README.zh-CN.md) · [فارسی](README.fa.md) · [Türkçe](README.tr.md) · [Español](README.es.md)

</div>

---

Install mikan with one command and it takes it from there: it picks the camouflage, dodges
blocking and gives every app settings it can actually run. You look after people, not
configs. The panel is free and the code is open.

## Install

You need a server with Ubuntu 22.04+ or Debian 12+ (amd64 or arm64) and at least 400 MB of memory.

```bash
curl -fsSL https://github.com/Miroshka000/mikan/releases/latest/download/install.sh | sudo bash
```

The installer asks for the panel language and, if you have one, a domain. It sets up Docker,
finds REALITY camouflage sites near the server and prints your admin link at the end. Later,
`mikan` opens the management menu.

- **Panel only**, when the VPN runs on other servers: choose **Panel only** in the installer
  or add `--panel-only` (`… | sudo bash -s -- --panel-only`). A node can join the panel's
  server later with `mikan local-node add`.
- **A node for a running panel**: the panel's **Servers** page gives the command. The
  installer asks for the node key itself, so the key stays out of the shell history:

  ```bash
  curl -fsSL https://github.com/Miroshka000/mikan/releases/latest/download/install.sh | sudo bash -s -- --join
  ```

- **Without questions**, for scripts: `… | sudo bash -s -- --yes --lang en --domain vpn.example.com --email you@example.com`
  (all flags: `mikan install --help`).

More in [Installation](https://miroshka000.github.io/mikan/en/start/install/).

## What mikan takes off your hands

<table>
<tr>
<td width="50%" valign="top">

### 🚀 Installs without the fiddling
The installer sets up Docker, gets an HTTPS certificate even without a domain, finds camouflage
sites near the server and brings up ready-made protocols. The admin panel opens only from a
secret link, so strangers cannot even find it.
[Installation →](https://miroshka000.github.io/mikan/en/start/install/)

</td>
<td width="50%" valign="top">

### 🛡️ Survives blocking
When users from different networks stop reaching a protocol, the panel moves it to a free
port or swaps its camouflage site on its own. Apps pick up the change at their next
subscription update.
[Automatic fixes →](https://miroshka000.github.io/mikan/en/protocols/autotune/)

</td>
</tr>
<tr>
<td valign="top">

### 🔄 Updates without fear
The panel takes a backup before every update and rolls back if the new version does not come
up. If a node goes down or a certificate fails to renew, it messages you in Telegram right away.
[Updates →](https://miroshka000.github.io/mikan/en/operations/updates/)

</td>
<td valign="top">

### 🤖 Users manage without you
In the Telegram bot and Mini App users buy and renew their subscription, see their devices
and get reminders before the term runs out. Free trials, promo codes and traffic packs work
there too.
[Telegram →](https://miroshka000.github.io/mikan/en/billing/telegram/)

</td>
</tr>
<tr>
<td valign="top">

### 🌐 Grows with you
A new server joins with a command and a key from the panel, and from then on it updates from
the panel. Traffic can leave through another server or through Cloudflare WARP.
[Nodes →](https://miroshka000.github.io/mikan/en/nodes/nodes/)

</td>
<td valign="top">

### 🧳 Move in, keep your links
Users from Marzban, PasarGuard, Remnawave and 3x-ui come over with their term and traffic.
Point the old domain at mikan and their old subscription links keep working.
[Moving to mikan →](https://miroshka000.github.io/mikan/en/start/migrate/)

</td>
</tr>
</table>

## 🍋 Its own core: Citrus

Most panels are built around Xray. mikan has its own core,
[Citrus](https://github.com/getmikan/Citrus): our fork of mihomo, developed together with the
panel. The node embeds it as a library instead of running it as a separate program, so:

- traffic is counted inside the core, per user and per connection, UDP included;
- speed, connection count and quotas are enforced by the node itself, and no client config
  gets around them;
- a new user connects at once, a removed one is cut off at once, and nobody else notices;
- automated tests run Citrus protocols against real Xray and mihomo clients, so the
  subscription works in Happ and in Clash apps alike.

[More about Citrus](https://miroshka000.github.io/mikan/en/start/citrus/) ·
[Citrus website](https://getmikan.github.io/Citrus/en/)

## Every app gets what it can run

The subscription recognises the app asking for it and sends only the protocols that app can
start. Your users never end up with a key that just will not work. Each protocol comes from a
preset, with its keys made for you.

<!-- Mirrors "Who gets what" in site/src/content/docs/en/protocols/presets.mdx. -->

| Protocol | Clash apps | Happ, v2RayTun | Hiddify, Karing |
|---|:---:|:---:|:---:|
| VLESS · REALITY · Vision | ✅ | ✅ | ✅ |
| VLESS · REALITY · XHTTP | ✅ | ✅ | — |
| VLESS · REALITY · gRPC | ✅ | ✅ | ✅ |
| VLESS PQ | ✅ | ✅ | — |
| Trojan · REALITY | ✅ | ✅ | ✅ |
| VLESS · TLS · WebSocket | ✅ | ✅ | ✅ |
| CDN · VLESS · XHTTP | ✅ | ✅ | — |
| Hysteria2 | ✅ | ✅ | ✅ |
| TUIC v5 | ✅ | — | ✅ |
| AnyTLS | ✅ | — | ✅ ² |
| TrustTunnel | ✅ | — | — |
| ShadowQUIC | ✅ | — | — |
| Mieru | ✅ | — | — |
| Shadowsocks-2022 | ✅ | ✅ | ✅ |
| Sudoku ¹ | ✅ | — | — |
| Snell ¹ | ✅ | — | — |

<sub>¹ One key for all users: no per-user accounting or limits on these. ² Hiddify gets AnyTLS from version 4 on.</sub>

Ports, settings and the finer points for each app:
[Protocol presets](https://miroshka000.github.io/mikan/en/protocols/presets/).

## Screenshots

<table>
<tr>
<td width="50%"><img src=".github/assets/screens/en/dashboard.webp" alt="Overview"></td>
<td width="50%"><img src=".github/assets/screens/en/users.webp" alt="Users"></td>
</tr>
<tr>
<td><img src=".github/assets/screens/en/inbounds.webp" alt="Protocols"></td>
<td><img src=".github/assets/screens/en/telegram.webp" alt="Telegram bot"></td>
</tr>
</table>

<p align="center">
<img src=".github/assets/screens/en/phone-subscription.webp" alt="Subscription page" width="260">
&nbsp;&nbsp;
<img src=".github/assets/screens/en/phone-dashboard.webp" alt="Overview on a phone" width="260">
</p>

## How it works

```mermaid
flowchart LR
    A[Browser] -- HTTPS, secret link --> P[mikan panel<br>users · plans · subscriptions]
    P -- unix socket / pinned TLS --> N1[mikan node<br>Citrus inside]
    P -- pinned TLS --> N2[remote node]
    C[VPN apps] -- REALITY · QUIC · … --> N1
    C --> N2
    C -. subscription .-> P
```

The panel and the node are two processes from one image, so updating or restarting the panel
does not drop the VPN. Remote nodes join with a key from the **Servers** page. On a live server
with users the panel takes about 14 MB of memory, the database about 50 MB and the core about
40 MB. Subscriptions can also be served from a separate server with
[mikan-sub](cmd/mikan-sub/README.md), and bots, billing and monitoring talk to the panel
through its [REST API](https://miroshka000.github.io/mikan/en/api/).

## Managing the server

`mikan` with no arguments opens a menu in the terminal. The same actions are commands:

| Command | What it does |
|---|---|
| `mikan status` | containers, versions, health, available update |
| `mikan doctor` | check the server: Docker, ports, firewall, clock, DNS, disk |
| `mikan logs [panel\|node]` | live logs |
| `mikan update` | update now: a backup first, a rollback on failure |
| `mikan backup` · `restore FILE` | backups in `/opt/mikan/backups` |
| `mikan url` · `reset-password` · `reset-path` · `disable-2fa` | get back into the panel |

All the commands: [The mikan command](https://miroshka000.github.io/mikan/en/operations/cli/).

## Updates

Once a day the panel checks for a new release and shows what changed. Press **Update** or turn
on auto-update in the settings. Every release is signed, and a server installs only signed
releases.

Since 13 December 2026 releases are signed with a second key, which servers below 0.5.2.0 do
not trust. Such servers, 0.4.x included, are updated by hand once, as
[Updates](https://miroshka000.github.io/mikan/en/operations/updates/#release-signing-key-change)
explains.

## Support access

When you need help, you can let the official support into your panel for 2, 6 or 24 hours,
from **Settings → Support**. Without that button nobody, mikan's developers included, gets in:
the project has no standing access to your servers. Every action goes into the audit log, and
the access closes with one button. `mikan support-access off` on the server forbids it for
good. Details: [Support access](https://miroshka000.github.io/mikan/en/operations/support-access/),
[paid support](https://miroshka000.github.io/mikan/en/support/paid/).

## Building from source

```bash
docker buildx build -t mikan:dev .            # panel + node image
cd web && pnpm install && pnpm dev            # admin UI with hot reload
MIKAN_TEST_DATABASE_URL=postgres://… go test ./...   # Go 1.27, a test PostgreSQL 18 and pg_dump
cd installer && cargo test                    # the installer (Rust)
```

Pull requests go to the `dev` branch. Releases come from `main` and are published from tags.

## ⛔ Forks and third-party builds

> [!CAUTION]
> **The official mikan lives only here:** the repository `Miroshka000/mikan`, the image
> `ghcr.io/miroshka000/mikan` and releases signed with the mikan key. Official addons come
> only from the `getmikan/marketplace` catalog. The community registry
> `getmikan/marketplace-community` lists third-party addons that mikan does not review and is
> not responsible for. Anything else is not mikan, whatever it calls itself.
>
> The mikan project considers every fork and every build from other sources potentially unsafe:
>
> - **Official builds can be checked.** Every release is built automatically from the open
>   code of this repository and signed, and the panel and the installer accept updates only
>   with that signature. What someone else's build is made of, only its author knows.
> - **A fork does not get our updates.** It cannot sign releases with the mikan key, so bug
>   and vulnerability fixes reach it only if its author carries them over.
> - **We do not support forks.** We do not review them and are not responsible for bugs,
>   vulnerabilities or lost data in them. Questions about someone else's build are not
>   handled in the chat or in issues.
> - **The name is not part of the license.** GPL v3 covers the code, not the name mikan or
>   its logo (GPL v3 section 7, see [NOTICE.md](NOTICE.md) and [TRADEMARK.md](TRADEMARK.md)).
>   A fork must use another name and must not pass itself off as mikan.

## License

mikan is free software under the [GNU GPL v3](LICENSE) with the additional terms in
[NOTICE.md](NOTICE.md): keep the attribution, do not pass a modified version off as the
original, no rights to the name and the logo. Copyright (C) 2026 Miroshka and Mikan. It embeds
[Citrus](https://github.com/getmikan/Citrus), a fork of [mihomo](https://github.com/MetaCubeX/mihomo)
(GPL-3.0), and adapts parts of [3x-ui](https://github.com/MHSanaei/3x-ui) (GPL-3.0). Fonts:
Unbounded, Onest, JetBrains Mono (SIL OFL 1.1).

<div align="center">
<sub>Made with 🍊</sub>
</div>
