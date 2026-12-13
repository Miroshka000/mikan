<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/banner-en-dark.svg">
  <img alt="mikan：基于 Citrus 内核的 VPN 面板" src=".github/assets/banner-en-light.svg" width="100%">
</picture>

<br>

**基于 [Citrus](https://github.com/getmikan/Citrus) 内核的 VPN 面板：快速、好看，一条命令安装，无需照看。**

[![发布版本](https://img.shields.io/github/v/release/Miroshka000/mikan?color=f07a2e&label=发布版本&style=flat-square)](https://github.com/Miroshka000/mikan/releases)
[![镜像](https://img.shields.io/badge/ghcr.io-miroshka000%2Fmikan-2b8c9e?style=flat-square&logo=docker&logoColor=white)](https://github.com/Miroshka000/mikan/pkgs/container/mikan)
[![许可证](https://img.shields.io/badge/许可证-GPL--3.0-2f9e6b?style=flat-square)](LICENSE)
[![Citrus](https://img.shields.io/badge/内核-Citrus-9e8eff?style=flat-square)](https://github.com/getmikan/Citrus)
[![Telegram](https://img.shields.io/badge/Telegram-频道-26a5e4?style=flat-square&logo=telegram&logoColor=white)](https://t.me/mikanvpn)
[![Telegram](https://img.shields.io/badge/Telegram-论坛-26a5e4?style=flat-square&logo=telegram&logoColor=white)](https://t.me/+I2JFR7DbPow1ZmQy)

[English](README.md) · [Русский](README.ru.md) · **简体中文** · [فارسی](README.fa.md) · [Türkçe](README.tr.md) · [Español](README.es.md)

</div>

---

## 安装

在全新的 Ubuntu 22.04+ 或 Debian 12+ 服务器上（amd64 或 arm64）：

```bash
curl -fsSL https://github.com/Miroshka000/mikan/releases/latest/download/install.sh | sudo bash
```

安装程序会询问面板语言和可选的域名，检查域名是否指向本服务器，按需安装 Docker，在服务器附近挑选 REALITY 伪装站点，并输出管理员链接。之后随时再运行 `mikan` 即可打开管理菜单。

只装面板，VPN 运行在其他服务器上：在安装程序中选择 **Panel only**，或加上 `--panel-only`（`… | sudo bash -s -- --panel-only`）。之后可以用 `mikan local-node add` 在面板服务器上加上它自己的节点。

为已有面板添加节点：在面板的 **服务器** 页面（或用 `mikan node add`）获取命令。安装程序会自己询问节点密钥，因此密钥不会留在 shell 历史中：

```bash
curl -fsSL https://github.com/Miroshka000/mikan/releases/latest/download/install.sh | sudo bash -s -- --join
```

脚本中可免交互安装：`… | sudo bash -s -- --yes --lang en --domain vpn.example.com --email you@example.com`（全部参数见 `mikan install --help`）。

## 为什么选择 mikan

<table>
<tr>
<td width="50%" valign="top">

### 🛡️ 自动应对封锁
mikan 会检查真实客户端是否仍能连上各个协议。端口在途中被封时，它会把协议换到空闲的 HTTPS 端口；REALITY 伪装站点失效时，它会在服务器附近重新挑选一个。

</td>
<td width="50%" valign="top">

### 📱 每个应用拿到它能用的
订阅会识别客户端应用，如 Happ、v2RayTun、Koala Clash、SlothClash、Clash Verge、FlClash、ClashFest、Hiddify、Shadowrocket 等，只下发它真正支持的协议。再也没有“我这里用不了”。

</td>
</tr>
<tr>
<td valign="top">

### 📊 精确到字节的计量
[Citrus](https://github.com/getmikan/Citrus)（我们的 mihomo 分支）以库的形式嵌入，所以每个连接的流量都按用户统计，而不是抽样。支持按时间和 GB 的套餐、计费天数、设备数量限制，以及防止共享密钥的设备绑定。

</td>
<td valign="top">

### 🤖 内置 Telegram 机器人和 Mini App
订阅用户可以在你于面板中设置的机器人里查看套餐、设备和连接指南，把订阅页面作为 Telegram Mini App 打开，并在到期前收到通知。他们还可以自行购买和续费：通过 Telegram Stars、YooKassa 的银行卡和 SBP，或通过 CryptoBot 用加密货币，面板会自动发放链接。群发消息遵守 Telegram 的限制。

</td>
</tr>
<tr>
<td valign="top">

### 🪶 像橘子一样轻
Go 和 PostgreSQL，三个小容器。在带客户端的实际运行服务器上：面板约 **14 MB** 内存，数据库约 **50 MB**，VPN 内核约 **40 MB**。

</td>
<td valign="top">

### 🔒 默认即加固
随机端口上的秘密管理员链接，Let's Encrypt 的 HTTPS（纯 IP 也支持），argon2id，TOTP 双因素认证，CSRF 防护，严格的 CSP，审计日志。容器以非 root 用户只读运行，并丢弃所有 capabilities。

</td>
</tr>
<tr>
<td valign="top">

### 🌐 WARP 与服务器级联
每个节点都可以有自己的 WARP，一键注册或使用你的 WireGuard 配置；协议还可以经由面板中的另一个节点出口（客户端 → 节点 A → 节点 B → 互联网）。选定的协议、域名和网络走这些出口，其余流量直连。

</td>
<td valign="top">

### 🧩 面向集成的 API 与密钥
面板内置完整的 REST API 文档，并提供只读或完全访问的密钥，供机器人、计费和监控使用。

</td>
</tr>
</table>

## 优惠码

管理员可以创建折扣码，以及赠送天数或流量的奖励码。订阅用户在 Telegram Mini App 中使用
优惠码，这里也会显示兑换记录。奖励流量可以计入主余额，也可以计入指定的流量池。带折扣的账单
只能通过支持退款的支付方式支付：Telegram Stars，以及声明支持退款的适配器。这样，如果优惠码的预留
在支付服务商确认之前过期，mikan 就能把款项退回。

## 支持访问

需要帮助时，由你自己开启临时访问：设置 → 支持，时长 2、6 或 24 小时，级别为「查看」「修改」或「终端」。没有这个按钮，任何人（包括 mikan 的开发者）都进不了面板：项目对你的服务器没有常驻访问，面板也不会自行连接任何地方。操作员的每个操作都写入审计日志，一键即可撤销访问，终端需要你的密码和 2FA 才能开启，并且全程录制。要彻底关闭此功能，可使用同一卡片上的开关，或在服务器上运行 `mikan support-access off`。付费支持规则：[见网站](https://miroshka000.github.io/mikan/support/paid/)。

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

## 协议

十七种协议，每种都是预设，密钥自动生成。订阅只给每个应用下发它能运行的协议：

| 协议 | Clash 类应用<br><sub>mihomo 内核</sub> | Xray 类应用<br><sub>Happ, v2RayTun</sub> | sing-box 类应用<br><sub>Hiddify, Karing</sub> |
|---|:---:|:---:|:---:|
| VLESS · REALITY · Vision | ✅ | ✅ | ✅ |
| VLESS · REALITY · XHTTP | ✅ | ✅ | — |
| VLESS · REALITY · gRPC | ✅ | ✅ | ✅ |
| VLESS PQ（后量子加密） | ✅ | ✅ | — |
| Trojan · REALITY | ✅ | ✅ | ✅ |
| VLESS · TLS · XHTTP | ✅ | ✅ | — |
| VLESS · TLS · Vision | ✅ | ✅ | ✅ |
| Hysteria2 | ✅ | ✅ | ✅ |
| TUIC v5 | ✅ | — | ✅ |
| AnyTLS | ✅ | — | ✅ |
| TrustTunnel | ✅ | — | — |
| ShadowQUIC | ✅ | — | — |
| Mieru | ✅ | — | — |
| Shadowsocks-2022 ¹ | ✅ | ✅ | ✅ |
| Sudoku ¹ | ✅ | — | — |
| Snell ¹ | ✅ | — | — |
| VMess（自定义配置） | ✅ | ✅ | ✅ |

<sub>¹ 在 mihomo 中所有用户共用一个密钥，因此这些协议没有按用户的计量和限制。较新的协议只会在 Clash 类应用的内核足够新时才下发给它们。</sub>

## 工作原理

```mermaid
flowchart LR
    A[Browser] -- HTTPS, secret link --> P[mikan panel<br>users · plans · subscriptions]
    P -- unix socket / pinned TLS --> N1[mikan node<br>Citrus inside]
    P -- pinned TLS --> N2[remote node]
    C[VPN apps] -- REALITY · QUIC · … --> N1
    C --> N2
    C -. subscription .-> P
```

面板和节点是同一个镜像里的两个进程。更新或重启面板时，VPN 不会中断。通过 **服务器** 页面的加入密钥可以添加远程节点。

## 管理服务器

运行 `mikan` 打开菜单，或直接使用命令：

| 命令 | 作用 |
|---|---|
| `mikan status` | 容器、版本、健康状态、可用更新 |
| `mikan logs [panel\|node]` | 实时日志 |
| `mikan url` | 管理员链接 |
| `mikan reset-password` · `reset-path` · `disable-2fa` | 找回访问权限 |
| `mikan update` | 立即更新（先备份，失败自动回滚） |
| `mikan backup` · `restore FILE` | 备份存放在 `/opt/mikan/backups` |
| `mikan node …` · `mikan inbound …` | 节点和协议 |
| `mikan local-node add` | 在未装自带节点的面板服务器上：装上面板自己的节点 |
| `mikan local-node remove` | 在带自带节点的面板服务器上：撤下这个节点，面板单独运行 |
| `mikan targets scan` · `apply` | 服务器附近的 REALITY 伪装站点 |
| `mikan join` | 在节点上执行：从面板获取新密钥（会询问密钥） |
| `mikan restart` | 重启容器 |
| `mikan doctor` | 检查服务器：Docker、端口、防火墙、时钟、DNS、磁盘 |
| `mikan support 代码` | 面板无法访问时，把诊断发送到支持工单 |
| `mikan support-access on\|off` | 允许或禁止本服务器的支持访问 |
| `mikan api-lockdown [status\|off]` | 在节点上：查看「节点 API 仅限面板 IP」规则的状态，或立即解除 |
| `mikan uninstall` | 停止并删除该命令，保留数据 |

## 更新

面板每天检查一次新版本，并显示更新内容。在设置中开启 **自动更新**，或点击 **更新**：宿主机上的更新程序会从 GitHub Packages 拉取镜像、备份、迁移数据库并重启，如果新版本没有正常启动，则自动回滚。每个发布清单都有签名。

如果是 0.4.4 或更早版本，请先更新到 0.4.5；之后升级到 0.5 和 PostgreSQL 同样通过“更新”按钮完成。如果你跳过了 0.4.5，上面的安装命令可以更新已有的服务器。

自 2026 年 12 月 27 日起，发布版本改用第二个发布签名密钥签名，低于 0.5.2.0 的服务器不信任该密钥：请在此日期之前更新这些服务器（包括 0.4.x）。此后，这类服务器需要按照[更新页面](https://miroshka000.github.io/mikan/en/operations/updates/#release-signing-key-change)的说明手动更新。

## 从源码构建

```bash
docker buildx build -t mikan:dev .            # panel + node image
cd web && pnpm install && pnpm dev            # admin UI with hot reload
MIKAN_TEST_DATABASE_URL=postgres://… go test ./...   # Go 1.27, a test PostgreSQL 18 and pg_dump
cd installer && cargo test                    # the installer (Rust)
```

开发在 `dev` 分支进行；合并到 `main` 的拉取请求会被构建和测试，发布版本由标签生成。

## ⛔ 分叉与第三方构建

> [!CAUTION]
> **官方 mikan 只在这里**：仓库 `Miroshka000/mikan`、镜像 `ghcr.io/miroshka000/mikan`，以及用 mikan 密钥签名的发布版本。官方插件只来自 `getmikan/marketplace` 目录；社区注册表 `getmikan/marketplace-community` 收录的是第三方插件，mikan 不审查也不为其负责。其他一切，无论叫什么名字，都不是 mikan。
>
> **mikan 项目认为，所有分叉以及所有来自其他来源的构建都存在潜在的安全风险。**
>
> **官方构建可以验证**。每个版本都由本仓库的开源代码自动构建并签名，面板和安装程序只接受带有此签名的更新。别人的构建由什么组成，只有其作者知道。
>
> **分叉收不到我们的更新**。分叉无法用 mikan 密钥签名其版本，因此错误和漏洞的修复不会到达它，除非其作者自行移植。
>
> **我们不支持分叉**。我们不审查它们，也不对其中的错误、漏洞或数据丢失负责。关于他人构建的问题在聊天和 issues 中不予处理。
>
> **名称不属于许可证**。GPL v3 涵盖代码，不涵盖 mikan 的名称和标志（GPL v3 第 7 条，见 [NOTICE.md](NOTICE.md) 和 [TRADEMARK.md](TRADEMARK.md)）。分叉必须使用其他名称，且不得冒充 mikan。

## 许可证

mikan 是基于 [GNU GPL v3](LICENSE) 的自由软件，并附有 [NOTICE.md](NOTICE.md) 中的附加条款：保留署名、不得将修改版冒充原版、不授予名称和标志的权利。Copyright (C) 2026 Miroshka and Mikan。内嵌 [Citrus](https://github.com/getmikan/Citrus)（[mihomo](https://github.com/MetaCubeX/mihomo) 的分支）（GPL-3.0），部分代码改编自 [3x-ui](https://github.com/MHSanaei/3x-ui)（GPL-3.0）。字体：Unbounded、Onest、JetBrains Mono（SIL OFL 1.1）。

<div align="center">
<sub>用 🍊 制作</sub>
</div>
