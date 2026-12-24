<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/banner-en-dark.svg">
  <img alt="mikan：基于 Citrus 内核的 VPN 面板" src=".github/assets/banner-en-light.svg" width="100%">
</picture>

<br>

**一个不用你操心的 VPN 面板。**

[![Docs](https://img.shields.io/badge/docs-miroshka000.github.io%2Fmikan-f07a2e?style=flat-square)](https://miroshka000.github.io/mikan/en/)
[![Release](https://img.shields.io/github/v/release/Miroshka000/mikan?color=f07a2e&label=release&style=flat-square)](https://github.com/Miroshka000/mikan/releases)
[![Image](https://img.shields.io/badge/ghcr.io-miroshka000%2Fmikan-2b8c9e?style=flat-square&logo=docker&logoColor=white)](https://github.com/Miroshka000/mikan/pkgs/container/mikan)
[![License](https://img.shields.io/badge/license-GPL--3.0-2f9e6b?style=flat-square)](LICENSE)
[![Citrus](https://img.shields.io/badge/core-Citrus-9e8eff?style=flat-square)](https://github.com/getmikan/Citrus)
[![Telegram](https://img.shields.io/badge/Telegram-channel-26a5e4?style=flat-square&logo=telegram&logoColor=white)](https://t.me/mikanvpn)
[![Telegram](https://img.shields.io/badge/Telegram-forum-26a5e4?style=flat-square&logo=telegram&logoColor=white)](https://t.me/+I2JFR7DbPow1ZmQy)

[English](README.md) · [Русский](README.ru.md) · **简体中文** · [فارسی](README.fa.md) · [Türkçe](README.tr.md) · [Español](README.es.md)

</div>

---

一条命令装好 mikan，剩下的交给它：它会挑选伪装站点、绕开封锁，并给每个客户端一份真正能用的配置。
你只需要照顾用户，不必再折腾配置文件。面板免费，代码开源。

文档有[英文](https://miroshka000.github.io/mikan/en/)和[俄文](https://miroshka000.github.io/mikan/)两种，面板界面也是这两种语言。

## 安装

需要一台装有 Ubuntu 22.04+ 或 Debian 12+（amd64 或 arm64）、内存不少于 400 MB 的服务器。

```bash
curl -fsSL https://github.com/Miroshka000/mikan/releases/latest/download/install.sh | sudo bash
```

安装程序会询问面板语言，以及域名（如果你有的话）。它会安装 Docker，在服务器附近找到 REALITY
伪装站点，最后打印出你的管理链接。之后运行 `mikan` 即可打开管理菜单。

- **只装面板**，VPN 跑在其他服务器上时：在安装程序中选择 **Panel only**，或加上 `--panel-only`
  （`… | sudo bash -s -- --panel-only`）。以后可以用 `mikan local-node add` 在面板服务器上加一个节点。
- **为已运行的面板添加节点**：面板的 **Servers** 页面会给出命令。安装程序会自己询问节点密钥，
  所以密钥不会留在 shell 历史里：

  ```bash
  curl -fsSL https://github.com/Miroshka000/mikan/releases/latest/download/install.sh | sudo bash -s -- --join
  ```

- **无交互**，用于脚本：`… | sudo bash -s -- --yes --lang en --domain vpn.example.com --email you@example.com`
  （全部参数：`mikan install --help`）。

详见 [Installation](https://miroshka000.github.io/mikan/en/start/install/)。

## mikan 替你做的事

<table>
<tr>
<td width="50%" valign="top">

### 🚀 安装无需手动调整
安装程序会装好 Docker，即使没有域名也能拿到 HTTPS 证书，在服务器附近找到伪装站点，并开好可直接使用的协议。
管理面板只能通过秘密链接打开，陌生人连找都找不到。
[安装 →](https://miroshka000.github.io/mikan/en/start/install/)

</td>
<td width="50%" valign="top">

### 🛡️ 扛得住封锁
当来自不同网络的用户都连不上某个协议时，面板会自动把它迁到空闲端口，或更换伪装站点。
客户端在下次更新订阅时就会拿到新配置。
[自动修复 →](https://miroshka000.github.io/mikan/en/protocols/autotune/)

</td>
</tr>
<tr>
<td valign="top">

### 🔄 放心更新
每次更新前面板都会先备份，新版本起不来就自动回滚。节点宕机或证书续期失败时，它会立刻在 Telegram 上通知你。
[更新 →](https://miroshka000.github.io/mikan/en/operations/updates/)

</td>
<td valign="top">

### 🤖 用户自己就能搞定
在 Telegram 机器人和 Mini App 里，用户可以自己购买和续订订阅、查看自己的设备，并在到期前收到提醒。
试用期、优惠码和流量包也都在那里使用。
[Telegram →](https://miroshka000.github.io/mikan/en/billing/telegram/)

</td>
</tr>
<tr>
<td valign="top">

### 🌐 随你一起扩展
新服务器用一条命令加上面板给的密钥即可加入，之后直接从面板更新。流量可以经由另一台服务器或 Cloudflare WARP 出站。
[节点 →](https://miroshka000.github.io/mikan/en/nodes/nodes/)

</td>
<td valign="top">

### 🧳 迁移不换链接
Marzban、PasarGuard、Remnawave 和 3x-ui 的用户连同到期时间和流量一起迁过来。把旧域名指向 mikan，
他们原来的订阅链接照样能用。
[迁移到 mikan →](https://miroshka000.github.io/mikan/en/start/migrate/)

</td>
</tr>
</table>

## 🍋 自己的内核：Citrus

大多数面板都围绕 Xray 构建。mikan 有自己的内核 [Citrus](https://github.com/getmikan/Citrus)：
我们和面板一起开发的 mihomo 分支。节点把它作为库嵌入，而不是作为单独的程序运行。因此：

- 流量在内核内部统计，按用户、按连接，包括 UDP；
- 速度、连接数和配额由节点自己限制，任何客户端配置都绕不过去；
- 新用户立刻就能连上，被删除的用户连接立刻断开，其他人毫无察觉；
- 自动化测试让 Citrus 的协议对接真实的 Xray 和 mihomo 客户端，所以订阅在 Happ 和 Clash 类客户端里都能用。

[了解 Citrus](https://miroshka000.github.io/mikan/en/start/citrus/) ·
[Citrus 网站](https://getmikan.github.io/Citrus/en/)

## 每个客户端只拿到它能用的

订阅会识别请求它的客户端，只下发该客户端能启动的协议。你的用户不会拿到一个怎么都连不上的密钥。
每个协议都来自预设，密钥自动生成。

<!-- Mirrors "Who gets what" in site/src/content/docs/en/protocols/presets.mdx. -->

| 协议 | Clash 类客户端 | Happ、v2RayTun | Hiddify、Karing |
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

<sub>¹ 所有用户共用一个密钥：这些协议没有按用户的统计和限制。² Hiddify 从第 4 版起才会收到 AnyTLS。</sub>

端口、设置以及各客户端的细节：[Protocol presets](https://miroshka000.github.io/mikan/en/protocols/presets/)。

## 截图

<table>
<tr>
<td width="50%"><img src=".github/assets/screens/en/dashboard.webp" alt="概览"></td>
<td width="50%"><img src=".github/assets/screens/en/users.webp" alt="用户"></td>
</tr>
<tr>
<td><img src=".github/assets/screens/en/inbounds.webp" alt="协议"></td>
<td><img src=".github/assets/screens/en/telegram.webp" alt="Telegram 机器人"></td>
</tr>
</table>

<p align="center">
<img src=".github/assets/screens/en/phone-subscription.webp" alt="订阅页面" width="260">
&nbsp;&nbsp;
<img src=".github/assets/screens/en/phone-dashboard.webp" alt="手机上的概览" width="260">
</p>

## 工作原理

```mermaid
flowchart LR
    A[浏览器] -- HTTPS，秘密链接 --> P[mikan 面板<br>用户 · 套餐 · 订阅]
    P -- unix 套接字 / 固定证书的 TLS --> N1[mikan 节点<br>内置 Citrus]
    P -- 固定证书的 TLS --> N2[远程节点]
    C[VPN 客户端] -- REALITY · QUIC · … --> N1
    C --> N2
    C -. 订阅 .-> P
```

面板和节点是同一镜像里的两个进程，所以更新或重启面板不会中断 VPN。远程节点用 **Servers**
页面上的密钥加入。在有用户在用的服务器上，面板约占 14 MB 内存，数据库约 50 MB，内核约 40 MB。
订阅也可以通过 [mikan-sub](cmd/mikan-sub/README.md) 从另一台服务器下发；机器人、计费和监控系统通过
[REST API](https://miroshka000.github.io/mikan/en/api/) 与面板对接。

## 管理服务器

不带参数运行 `mikan` 会在终端里打开菜单。同样的操作也可以直接用命令：

| 命令 | 作用 |
|---|---|
| `mikan status` | 容器、版本、健康状态、可用更新 |
| `mikan doctor` | 检查服务器：Docker、端口、防火墙、时钟、DNS、磁盘 |
| `mikan logs [panel\|node]` | 实时日志 |
| `mikan update` | 立即更新：先备份，失败则回滚 |
| `mikan backup` · `restore FILE` | 备份存放在 `/opt/mikan/backups` |
| `mikan url` · `reset-password` · `reset-path` · `disable-2fa` | 找回面板访问权限 |

全部命令：[The mikan command](https://miroshka000.github.io/mikan/en/operations/cli/)。

## 更新

面板每天检查一次新版本，并显示改了什么。点 **Update**，或在设置里打开自动更新。每个版本都有签名，
服务器只安装带签名的版本。

自 2026 年 12 月 13 日起，版本改用第二把密钥签名，低于 0.5.2.0 的服务器不信任这把密钥。这些服务器
（包括 0.4.x）需要手动更新一次，方法见
[Updates](https://miroshka000.github.io/mikan/en/operations/updates/#release-signing-key-change)。

## 支持访问

需要帮助时，你可以在 **Settings → Support** 中让官方支持进入你的面板 2、6 或 24 小时。不按这个按钮，
任何人都进不来，包括 mikan 的开发者：项目对你的服务器没有常驻访问权限。每个操作都会记入审计日志，
访问一键即可关闭。在服务器上运行 `mikan support-access off` 可以彻底禁止。详见
[Support access](https://miroshka000.github.io/mikan/en/operations/support-access/)、
[付费支持](https://miroshka000.github.io/mikan/en/support/paid/)。

## 从源码构建

```bash
docker buildx build -t mikan:dev .            # 面板 + 节点镜像
cd web && pnpm install && pnpm dev            # 支持热重载的管理界面
MIKAN_TEST_DATABASE_URL=postgres://… go test ./...   # Go 1.27、测试用 PostgreSQL 18 和 pg_dump
cd installer && cargo test                    # 安装程序（Rust）
```

拉取请求提交到 `dev` 分支。版本从 `main` 构建，并通过标签发布。

## ⛔ 分支与第三方构建

> [!CAUTION]
> **官方 mikan 只在这里：** 仓库 `Miroshka000/mikan`、镜像 `ghcr.io/miroshka000/mikan`，以及用
> mikan 密钥签名的版本。官方插件只来自 `getmikan/marketplace` 目录。社区登记处
> `getmikan/marketplace-community` 收录的是第三方插件，mikan 不审查也不对其负责。除此之外的任何东西，
> 无论叫什么名字，都不是 mikan。
>
> mikan 项目认为任何分支和任何来自其他来源的构建都可能不安全：
>
> - **官方构建可以核验。** 每个版本都由本仓库的开源代码自动构建并签名，面板和安装程序只接受带有该签名的更新。
>   别人的构建由什么组成，只有作者自己知道。
> - **分支收不到我们的更新。** 它无法用 mikan 密钥签名版本，所以错误和漏洞修复只有在作者自己移植时才会到达它。
> - **我们不支持分支。** 我们不审查它们，也不对其中的错误、漏洞或数据丢失负责。关于他人构建的问题不会在聊天群或
>   issues 中处理。
> - **名称不属于许可证。** GPL v3 覆盖的是代码，而不是 mikan 这个名称或其标志（GPL v3 第 7 条，见
>   [NOTICE.md](NOTICE.md) 和 [TRADEMARK.md](TRADEMARK.md)）。分支必须使用其他名称，不得冒充 mikan。

## 许可证

mikan 是自由软件，采用 [GNU GPL v3](LICENSE) 许可，并附有 [NOTICE.md](NOTICE.md) 中的附加条款：保留署名，
不得把修改版冒充原版，不授予名称和标志的权利。Copyright (C) 2026 Miroshka and Mikan。它内嵌
[Citrus](https://github.com/getmikan/Citrus)（[mihomo](https://github.com/MetaCubeX/mihomo) 的分支，GPL-3.0），
并改编了 [3x-ui](https://github.com/MHSanaei/3x-ui)（GPL-3.0）的部分代码。字体：Unbounded、Onest、
JetBrains Mono（SIL OFL 1.1）。

<div align="center">
<sub>用 🍊 制作</sub>
</div>
