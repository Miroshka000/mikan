<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/banner-en-dark.svg">
  <img alt="mikan: پنل VPN روی هستهٔ Citrus" src=".github/assets/banner-en-light.svg" width="100%">
</picture>

<br>

<div dir="rtl">

**پنل VPN‌ای که خودش از خودش مراقبت می‌کند.**

</div>

[![Docs](https://img.shields.io/badge/docs-miroshka000.github.io%2Fmikan-f07a2e?style=flat-square)](https://miroshka000.github.io/mikan/en/)
[![Release](https://img.shields.io/github/v/release/Miroshka000/mikan?color=f07a2e&label=release&style=flat-square)](https://github.com/Miroshka000/mikan/releases)
[![Image](https://img.shields.io/badge/ghcr.io-miroshka000%2Fmikan-2b8c9e?style=flat-square&logo=docker&logoColor=white)](https://github.com/Miroshka000/mikan/pkgs/container/mikan)
[![License](https://img.shields.io/badge/license-GPL--3.0-2f9e6b?style=flat-square)](LICENSE)
[![Citrus](https://img.shields.io/badge/core-Citrus-9e8eff?style=flat-square)](https://github.com/getmikan/Citrus)
[![Telegram](https://img.shields.io/badge/Telegram-channel-26a5e4?style=flat-square&logo=telegram&logoColor=white)](https://t.me/mikanvpn)
[![Telegram](https://img.shields.io/badge/Telegram-forum-26a5e4?style=flat-square&logo=telegram&logoColor=white)](https://t.me/+I2JFR7DbPow1ZmQy)

[English](README.md) · [Русский](README.ru.md) · [简体中文](README.zh-CN.md) · **فارسی** · [Türkçe](README.tr.md) · [Español](README.es.md)

</div>

---

<div dir="rtl">

mikan را با یک دستور نصب کنید و بقیه‌اش با خودش: سایت استتار را انتخاب می‌کند، از مسدودسازی عبور می‌کند و به هر برنامه تنظیماتی می‌دهد که واقعاً روی آن کار می‌کند. شما به آدم‌ها می‌رسید، نه به فایل‌های پیکربندی. پنل رایگان است و کدش باز.

مستندات به [انگلیسی](https://miroshka000.github.io/mikan/en/) و [روسی](https://miroshka000.github.io/mikan/) است و رابط پنل هم به همین دو زبان.

## نصب

به یک سرور با Ubuntu 22.04 یا بالاتر یا Debian 12 یا بالاتر (amd64 یا arm64) و دست‌کم ۴۰۰ مگابایت حافظه نیاز دارید.

</div>

```bash
curl -fsSL https://github.com/Miroshka000/mikan/releases/latest/download/install.sh | sudo bash
```

<div dir="rtl">

نصب‌کننده زبان پنل و، اگر دامنه دارید، دامنه را می‌پرسد. Docker را نصب می‌کند، نزدیک سرور سایت‌های استتار REALITY پیدا می‌کند و در پایان لینک مدیر را چاپ می‌کند. بعد از آن، دستور <span dir="ltr">`mikan`</span> منوی مدیریت را باز می‌کند.

- **فقط پنل**، وقتی VPN روی سرورهای دیگر کار می‌کند: در نصب‌کننده **Panel only** را انتخاب کنید یا <span dir="ltr">`--panel-only`</span> را اضافه کنید (<span dir="ltr">`… | sudo bash -s -- --panel-only`</span>). بعداً می‌توان با <span dir="ltr">`mikan local-node add`</span> روی سرور پنل یک نود گذاشت.
- **نود برای پنلی که در حال کار است**: صفحهٔ **Servers** در پنل دستور را می‌دهد. نصب‌کننده کلید نود را خودش می‌پرسد، پس کلید در تاریخچهٔ شل نمی‌ماند:

</div>

```bash
curl -fsSL https://github.com/Miroshka000/mikan/releases/latest/download/install.sh | sudo bash -s -- --join
```

<div dir="rtl">

- **بدون پرسش**، برای اسکریپت‌ها: <span dir="ltr">`… | sudo bash -s -- --yes --lang en --domain vpn.example.com --email you@example.com`</span> (همهٔ گزینه‌ها: <span dir="ltr">`mikan install --help`</span>).

جزئیات بیشتر: [Installation](https://miroshka000.github.io/mikan/en/start/install/).

## کارهایی که mikan بر عهده می‌گیرد

</div>

<table dir="rtl">
<tr>
<td width="50%" valign="top">

### 🚀 بدون تنظیم دستی نصب می‌شود
نصب‌کننده Docker را نصب می‌کند، حتی بدون دامنه گواهی HTTPS می‌گیرد، نزدیک سرور سایت‌های استتار پیدا می‌کند و پروتکل‌های آماده را راه می‌اندازد. پنل مدیریت فقط از یک لینک مخفی باز می‌شود، پس غریبه‌ها حتی پیدایش نمی‌کنند.
[نصب ←](https://miroshka000.github.io/mikan/en/start/install/)

</td>
<td width="50%" valign="top">

### 🛡️ در برابر مسدودسازی دوام می‌آورد
وقتی کاربرانی از شبکه‌های مختلف دیگر به یک پروتکل نمی‌رسند، پنل خودش آن را به یک پورت آزاد می‌برد یا سایت استتارش را عوض می‌کند. برنامه‌ها تغییر را در به‌روزرسانی بعدی اشتراک می‌گیرند.
[اصلاح خودکار ←](https://miroshka000.github.io/mikan/en/protocols/autotune/)

</td>
</tr>
<tr>
<td valign="top">

### 🔄 بی‌دغدغه به‌روز می‌شود
پنل پیش از هر به‌روزرسانی پشتیبان می‌گیرد و اگر نسخهٔ جدید بالا نیاید، برمی‌گردد. اگر نودی از کار بیفتد یا گواهی‌ای تمدید نشود، فوراً در Telegram به شما خبر می‌دهد.
[به‌روزرسانی‌ها ←](https://miroshka000.github.io/mikan/en/operations/updates/)

</td>
<td valign="top">

### 🤖 کاربران بدون شما کارشان را پیش می‌برند
در ربات Telegram و Mini App، کاربران خودشان اشتراک می‌خرند و تمدید می‌کنند، دستگاه‌هایشان را می‌بینند و پیش از پایان مدت یادآوری می‌گیرند. دورهٔ آزمایشی، کدهای تخفیف و بسته‌های ترافیک هم همان‌جا کار می‌کنند.
[Telegram ←](https://miroshka000.github.io/mikan/en/billing/telegram/)

</td>
</tr>
<tr>
<td valign="top">

### 🌐 همراه شما بزرگ می‌شود
سرور جدید با یک دستور و کلیدی از پنل وصل می‌شود و از آن به بعد از خود پنل به‌روز می‌شود. ترافیک می‌تواند از سرور دیگری یا از Cloudflare WARP خارج شود.
[نودها ←](https://miroshka000.github.io/mikan/en/nodes/nodes/)

</td>
<td valign="top">

### 🧳 مهاجرت بدون لینک‌های تازه
کاربران Marzban، PasarGuard، Remnawave و 3x-ui همراه با مدت و ترافیکشان منتقل می‌شوند. دامنهٔ قدیمی را به mikan اشاره دهید تا لینک‌های اشتراک قبلی‌شان همچنان کار کند.
[مهاجرت به mikan ←](https://miroshka000.github.io/mikan/en/start/migrate/)

</td>
</tr>
</table>

<div dir="rtl">

## 🍋 هستهٔ خودش: Citrus

بیشتر پنل‌ها حول Xray ساخته می‌شوند. mikan هستهٔ خودش را دارد: [Citrus](https://github.com/getmikan/Citrus)، فورک ما از mihomo که همراه با پنل توسعه‌اش می‌دهیم. نود آن را به‌صورت کتابخانه درون خودش دارد، نه به‌صورت برنامه‌ای جدا. به همین دلیل:

- ترافیک درون هسته شمرده می‌شود، برای هر کاربر و هر اتصال، از جمله UDP؛
- سرعت، تعداد اتصال‌ها و سهمیه‌ها را خود نود محدود می‌کند و هیچ پیکربندی‌ای در سمت کاربر آن‌ها را دور نمی‌زند؛
- کاربر جدید فوراً وصل می‌شود، اتصال‌های کاربر حذف‌شده فوراً قطع می‌شود و بقیه چیزی حس نمی‌کنند؛
- تست‌های خودکار پروتکل‌های Citrus را در برابر کلاینت‌های واقعی Xray و mihomo اجرا می‌کنند، پس اشتراک هم در Happ کار می‌کند و هم در برنامه‌های Clash.

[دربارهٔ Citrus](https://miroshka000.github.io/mikan/en/start/citrus/) · [سایت Citrus](https://getmikan.github.io/Citrus/en/)

## هر برنامه همان را می‌گیرد که می‌تواند اجرا کند

اشتراک، برنامه‌ای را که آن را درخواست می‌کند می‌شناسد و فقط پروتکل‌هایی را می‌فرستد که آن برنامه می‌تواند اجرا کند. کاربران شما هیچ‌وقت با کلیدی که «معلوم نیست چرا کار نمی‌کند» روبه‌رو نمی‌شوند. هر پروتکل از یک پیش‌تنظیم می‌آید و کلیدهایش خودکار ساخته می‌شوند.

</div>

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

<div dir="rtl">

<sub>¹ یک کلید برای همهٔ کاربران: در این پروتکل‌ها شمارش و محدودیت جداگانه برای هر کاربر وجود ندارد. ² Hiddify از نسخهٔ ۴ به بعد AnyTLS را دریافت می‌کند.</sub>

پورت‌ها، تنظیمات و نکته‌های هر برنامه: [Protocol presets](https://miroshka000.github.io/mikan/en/protocols/presets/).

## تصاویر محیط

</div>

<table>
<tr>
<td width="50%"><img src=".github/assets/screens/en/dashboard.webp" alt="نمای کلی"></td>
<td width="50%"><img src=".github/assets/screens/en/users.webp" alt="کاربران"></td>
</tr>
<tr>
<td><img src=".github/assets/screens/en/inbounds.webp" alt="پروتکل‌ها"></td>
<td><img src=".github/assets/screens/en/telegram.webp" alt="ربات Telegram"></td>
</tr>
</table>

<p align="center">
<img src=".github/assets/screens/en/phone-subscription.webp" alt="صفحهٔ اشتراک" width="260">
&nbsp;&nbsp;
<img src=".github/assets/screens/en/phone-dashboard.webp" alt="نمای کلی روی گوشی" width="260">
</p>

<div dir="rtl">

## نحوهٔ کار

</div>

```mermaid
flowchart LR
    A[Browser] -- HTTPS, secret link --> P[mikan panel<br>users · plans · subscriptions]
    P -- unix socket / pinned TLS --> N1[mikan node<br>Citrus inside]
    P -- pinned TLS --> N2[remote node]
    C[VPN apps] -- REALITY · QUIC · … --> N1
    C --> N2
    C -. subscription .-> P
```

<div dir="rtl">

پنل و نود دو فرایند از یک ایمیج‌اند، پس به‌روزرسانی یا راه‌اندازی دوبارهٔ پنل VPN را قطع نمی‌کند. نودهای راه‌دور با کلیدی از صفحهٔ **Servers** وصل می‌شوند. روی سروری که کاربران از آن استفاده می‌کنند، پنل حدود ۱۴ مگابایت حافظه می‌گیرد، پایگاه داده حدود ۵۰ مگابایت و هسته حدود ۴۰ مگابایت. اشتراک‌ها را می‌توان با [mikan-sub](cmd/mikan-sub/README.md) از سروری جداگانه هم ارائه داد، و ربات‌ها، سیستم‌های پرداخت و پایش از راه [REST API](https://miroshka000.github.io/mikan/en/api/) با پنل کار می‌کنند.

## مدیریت سرور

<span dir="ltr">`mikan`</span> بدون آرگومان، منویی در ترمینال باز می‌کند. همین کارها به‌صورت دستور هم هست:

| دستور | کار |
|---|---|
| <span dir="ltr">`mikan status`</span> | کانتینرها، نسخه‌ها، وضعیت سلامت، به‌روزرسانی موجود |
| <span dir="ltr">`mikan doctor`</span> | بررسی سرور: Docker، پورت‌ها، فایروال، ساعت، DNS، دیسک |
| <span dir="ltr">`mikan logs [panel\|node]`</span> | لاگ‌های زنده |
| <span dir="ltr">`mikan update`</span> | به‌روزرسانی همین حالا: اول پشتیبان، در صورت خطا بازگشت |
| <span dir="ltr">`mikan backup` · `restore FILE`</span> | پشتیبان‌ها در <span dir="ltr">`/opt/mikan/backups`</span> |
| <span dir="ltr">`mikan url` · `reset-password` · `reset-path` · `disable-2fa`</span> | بازگرداندن دسترسی به پنل |

همهٔ دستورها: [The mikan command](https://miroshka000.github.io/mikan/en/operations/cli/).

## به‌روزرسانی‌ها

پنل روزی یک بار نسخهٔ جدید را بررسی می‌کند و نشان می‌دهد چه چیزی عوض شده. **Update** را بزنید یا به‌روزرسانی خودکار را در تنظیمات روشن کنید. هر نسخه امضا شده است و سرور فقط نسخه‌های امضاشده را نصب می‌کند.

از ۱۳ دسامبر ۲۰۲۶ نسخه‌ها با کلید دوم امضا می‌شوند که سرورهای پایین‌تر از 0.5.2.0 به آن اعتماد ندارند. این سرورها، از جمله 0.4.x، یک بار دستی به‌روز می‌شوند، همان‌طور که صفحهٔ [Updates](https://miroshka000.github.io/mikan/en/operations/updates/#release-signing-key-change) توضیح می‌دهد.

## دسترسی پشتیبانی

وقتی به کمک نیاز دارید، می‌توانید از **Settings → Support** به پشتیبانی رسمی برای ۲، ۶ یا ۲۴ ساعت اجازهٔ ورود به پنل بدهید. بدون این دکمه هیچ‌کس، حتی توسعه‌دهندگان mikan، وارد نمی‌شود: پروژه هیچ دسترسی دائمی به سرورهای شما ندارد. هر کار در گزارش ممیزی ثبت می‌شود و دسترسی با یک دکمه بسته می‌شود. <span dir="ltr">`mikan support-access off`</span> روی سرور آن را به‌کلی ممنوع می‌کند. جزئیات: [Support access](https://miroshka000.github.io/mikan/en/operations/support-access/)، [پشتیبانی پولی](https://miroshka000.github.io/mikan/en/support/paid/).

## ساخت از سورس

</div>

```bash
docker buildx build -t mikan:dev .            # panel + node image
cd web && pnpm install && pnpm dev            # admin UI with hot reload
MIKAN_TEST_DATABASE_URL=postgres://… go test ./...   # Go 1.27, a test PostgreSQL 18 and pg_dump
cd installer && cargo test                    # the installer (Rust)
```

<div dir="rtl">

pull requestها به شاخهٔ `dev` فرستاده می‌شوند. نسخه‌ها از `main` ساخته و از روی تگ‌ها منتشر می‌شوند.

## ⛔ فورک‌ها و بیلدهای شخص ثالث

> [!CAUTION]
> **mikan رسمی فقط اینجاست:** مخزن `Miroshka000/mikan`، ایمیج `ghcr.io/miroshka000/mikan` و نسخه‌هایی که با کلید mikan امضا شده‌اند. افزونه‌های رسمی فقط از کاتالوگ `getmikan/marketplace` می‌آیند. فهرست جامعه `getmikan/marketplace-community` افزونه‌های شخص ثالثی را نشان می‌دهد که mikan آن‌ها را بررسی نمی‌کند و مسئولیتشان را ندارد. هر چیز دیگری، با هر نامی، mikan نیست.
>
> پروژهٔ mikan هر فورک و هر بیلدی از منابع دیگر را بالقوه ناامن می‌داند:
>
> - **بیلدهای رسمی قابل بررسی‌اند.** هر نسخه به‌طور خودکار از کد باز همین مخزن ساخته و امضا می‌شود و پنل و نصب‌کننده فقط به‌روزرسانی‌هایی با این امضا را می‌پذیرند. اینکه بیلد دیگران از چه ساخته شده، فقط سازنده‌اش می‌داند.
> - **فورک به‌روزرسانی‌های ما را نمی‌گیرد.** نمی‌تواند نسخه‌هایش را با کلید mikan امضا کند، پس رفع اشکال‌ها و آسیب‌پذیری‌ها فقط وقتی به آن می‌رسد که سازنده‌اش آن‌ها را منتقل کند.
> - **ما از فورک‌ها پشتیبانی نمی‌کنیم.** آن‌ها را بررسی نمی‌کنیم و مسئول اشکال‌ها، آسیب‌پذیری‌ها یا از دست رفتن داده در آن‌ها نیستیم. پرسش‌ها دربارهٔ بیلدهای دیگران در چت و issues بررسی نمی‌شوند.
> - **نام بخشی از مجوز نیست.** GPL v3 کد را پوشش می‌دهد، نه نام mikan یا لوگوی آن را (بخش ۷ GPL v3، ببینید [NOTICE.md](NOTICE.md) و [TRADEMARK.md](TRADEMARK.md)). فورک باید نام دیگری داشته باشد و خود را mikan جا نزند.

## مجوز

mikan نرم‌افزار آزاد تحت [GNU GPL v3](LICENSE) با شرایط تکمیلی [NOTICE.md](NOTICE.md) است: حفظ نام سازنده، معرفی نکردن نسخهٔ تغییریافته به‌عنوان نسخهٔ اصلی، و عدم اعطای حق بر نام و لوگو. Copyright (C) 2026 Miroshka and Mikan. [Citrus](https://github.com/getmikan/Citrus)، فورکی از [mihomo](https://github.com/MetaCubeX/mihomo) (GPL-3.0)، در آن تعبیه شده و بخش‌هایی از [3x-ui](https://github.com/MHSanaei/3x-ui) (GPL-3.0) در آن اقتباس شده است. فونت‌ها: Unbounded، Onest، JetBrains Mono (SIL OFL 1.1).

</div>

<div align="center">
<sub>ساخته‌شده با 🍊</sub>
</div>
