<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/banner-en-dark.svg">
  <img alt="mikan: Citrus çekirdeği üzerinde VPN paneli" src=".github/assets/banner-en-light.svg" width="100%">
</picture>

<br>

**Kendi başının çaresine bakan bir VPN paneli.**

[![Docs](https://img.shields.io/badge/docs-miroshka000.github.io%2Fmikan-f07a2e?style=flat-square)](https://miroshka000.github.io/mikan/en/)
[![Release](https://img.shields.io/github/v/release/Miroshka000/mikan?color=f07a2e&label=release&style=flat-square)](https://github.com/Miroshka000/mikan/releases)
[![Image](https://img.shields.io/badge/ghcr.io-miroshka000%2Fmikan-2b8c9e?style=flat-square&logo=docker&logoColor=white)](https://github.com/Miroshka000/mikan/pkgs/container/mikan)
[![License](https://img.shields.io/badge/license-GPL--3.0-2f9e6b?style=flat-square)](LICENSE)
[![Citrus](https://img.shields.io/badge/core-Citrus-9e8eff?style=flat-square)](https://github.com/getmikan/Citrus)
[![Telegram](https://img.shields.io/badge/Telegram-channel-26a5e4?style=flat-square&logo=telegram&logoColor=white)](https://t.me/mikanvpn)
[![Telegram](https://img.shields.io/badge/Telegram-forum-26a5e4?style=flat-square&logo=telegram&logoColor=white)](https://t.me/+I2JFR7DbPow1ZmQy)

[English](README.md) · [Русский](README.ru.md) · [简体中文](README.zh-CN.md) · [فارسی](README.fa.md) · **Türkçe** · [Español](README.es.md)

</div>

---

mikan'ı tek bir komutla kurun, gerisini o halleder: kamuflajı seçer, engellemelerden kaçar ve
her uygulamaya gerçekten çalıştırabileceği ayarları verir. Siz yapılandırma dosyalarıyla değil,
insanlarla ilgilenirsiniz. Panel ücretsizdir, kodu açıktır.

Belgeler [İngilizce](https://miroshka000.github.io/mikan/en/) ve
[Rusça](https://miroshka000.github.io/mikan/); panelin dili de bu ikisi.

## Kurulum

Ubuntu 22.04+ veya Debian 12+ (amd64 ya da arm64) ve en az 400 MB belleği olan bir sunucu gerekir.

```bash
curl -fsSL https://github.com/Miroshka000/mikan/releases/latest/download/install.sh | sudo bash
```

Kurulum aracı panelin dilini ve, varsa, bir alan adını sorar. Docker'ı kurar, sunucunun
yakınında REALITY kamuflaj siteleri bulur ve sonunda yönetici bağlantınızı yazdırır. Sonrasında
`mikan` komutu yönetim menüsünü açar.

- **Yalnızca panel**, VPN başka sunucularda çalışıyorsa: kurulumda **Panel only** seçin ya da
  `--panel-only` ekleyin (`… | sudo bash -s -- --panel-only`). Panelin sunucusuna daha sonra
  `mikan local-node add` ile kendi düğümü eklenebilir.
- **Çalışan bir panel için düğüm**: komutu panelin **Servers** sayfası verir. Kurulum aracı
  düğüm anahtarını kendisi sorar, böylece anahtar kabuk geçmişinde kalmaz:

  ```bash
  curl -fsSL https://github.com/Miroshka000/mikan/releases/latest/download/install.sh | sudo bash -s -- --join
  ```

- **Soru sormadan**, betikler için: `… | sudo bash -s -- --yes --lang en --domain vpn.example.com --email you@example.com`
  (tüm seçenekler: `mikan install --help`).

Ayrıntılar: [Installation](https://miroshka000.github.io/mikan/en/start/install/).

## mikan neleri üstlenir

<table>
<tr>
<td width="50%" valign="top">

### 🚀 Elle ayar gerektirmeden kurulur
Kurulum aracı Docker'ı kurar, alan adı olmasa bile bir HTTPS sertifikası alır, sunucunun
yakınında kamuflaj siteleri bulur ve kullanıma hazır protokoller açar. Yönetim paneli yalnızca
gizli bir bağlantıdan açılır, yabancılar onu bulamaz bile.
[Kurulum →](https://miroshka000.github.io/mikan/en/start/install/)

</td>
<td width="50%" valign="top">

### 🛡️ Engellemelere dayanır
Farklı ağlardaki kullanıcılar bir protokole ulaşamaz olduğunda panel onu kendiliğinden boş bir
porta taşır ya da kamuflaj sitesini değiştirir. Uygulamalar değişikliği bir sonraki abonelik
güncellemesinde alır.
[Otomatik düzeltmeler →](https://miroshka000.github.io/mikan/en/protocols/autotune/)

</td>
</tr>
<tr>
<td valign="top">

### 🔄 Korkmadan güncellenir
Panel her güncellemeden önce yedek alır ve yeni sürüm ayağa kalkmazsa geri döner. Bir düğüm
çökerse ya da bir sertifika yenilenemezse size hemen Telegram'dan yazar.
[Güncellemeler →](https://miroshka000.github.io/mikan/en/operations/updates/)

</td>
<td valign="top">

### 🤖 Kullanıcılar sizsiz idare eder
Telegram botunda ve Mini App'te kullanıcılar aboneliklerini kendileri satın alır ve yeniler,
cihazlarını görür, süre bitmeden hatırlatma alır. Deneme süresi, promosyon kodları ve trafik
paketleri de orada çalışır.
[Telegram →](https://miroshka000.github.io/mikan/en/billing/telegram/)

</td>
</tr>
<tr>
<td valign="top">

### 🌐 Sizinle birlikte büyür
Yeni bir sunucu, panelden alınan bir anahtar ve tek komutla katılır, sonra güncellemelerini
panelden alır. Trafik başka bir sunucu ya da Cloudflare WARP üzerinden çıkabilir.
[Düğümler →](https://miroshka000.github.io/mikan/en/nodes/nodes/)

</td>
<td valign="top">

### 🧳 Bağlantılar değişmeden taşınma
Marzban, PasarGuard, Remnawave ve 3x-ui kullanıcıları süreleri ve trafikleriyle birlikte gelir.
Eski alan adını mikan'a yönlendirin, eski abonelik bağlantıları çalışmaya devam etsin.
[mikan'a taşınma →](https://miroshka000.github.io/mikan/en/start/migrate/)

</td>
</tr>
</table>

## 🍋 Kendi çekirdeği: Citrus

Çoğu panel Xray etrafında kurulur. mikan'ın kendi çekirdeği var:
[Citrus](https://github.com/getmikan/Citrus), panelle birlikte geliştirdiğimiz mihomo çatalı.
Düğüm onu ayrı bir program olarak çalıştırmak yerine bir kütüphane olarak gömer. Bu sayede:

- trafik çekirdeğin içinde, her kullanıcı ve her bağlantı için sayılır, UDP dahil;
- hız, bağlantı sayısı ve kotaları düğümün kendisi sınırlar, hiçbir istemci yapılandırması
  bunları aşamaz;
- yeni bir kullanıcı hemen bağlanır, silinen birinin bağlantıları hemen kesilir ve diğerleri
  hiçbir şey fark etmez;
- otomatik testler Citrus protokollerini gerçek Xray ve mihomo istemcilerine karşı çalıştırır,
  bu yüzden abonelik hem Happ'te hem de Clash uygulamalarında çalışır.

[Citrus hakkında daha fazlası](https://miroshka000.github.io/mikan/en/start/citrus/) ·
[Citrus sitesi](https://getmikan.github.io/Citrus/en/)

## Her uygulama çalıştırabildiğini alır

Abonelik, onu isteyen uygulamayı tanır ve yalnızca o uygulamanın başlatabildiği protokolleri
gönderir. Kullanıcılarınızın elinde bir türlü çalışmayan bir anahtar kalmaz. Her protokol bir
hazır ayardan gelir, anahtarları sizin için üretilir.

<!-- Mirrors "Who gets what" in site/src/content/docs/en/protocols/presets.mdx. -->

| Protokol | Clash uygulamaları | Happ, v2RayTun | Hiddify, Karing |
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

<sub>¹ Tüm kullanıcılar için tek anahtar: bunlarda kullanıcı başına sayım ve sınır yok. ² Hiddify, AnyTLS'i 4. sürümden itibaren alır.</sub>

Portlar, ayarlar ve her uygulamaya özgü ayrıntılar:
[Protocol presets](https://miroshka000.github.io/mikan/en/protocols/presets/).

## Ekran görüntüleri

<table>
<tr>
<td width="50%"><img src=".github/assets/screens/en/dashboard.webp" alt="Genel bakış"></td>
<td width="50%"><img src=".github/assets/screens/en/users.webp" alt="Kullanıcılar"></td>
</tr>
<tr>
<td><img src=".github/assets/screens/en/inbounds.webp" alt="Protokoller"></td>
<td><img src=".github/assets/screens/en/telegram.webp" alt="Telegram botu"></td>
</tr>
</table>

<p align="center">
<img src=".github/assets/screens/en/phone-subscription.webp" alt="Abonelik sayfası" width="260">
&nbsp;&nbsp;
<img src=".github/assets/screens/en/phone-dashboard.webp" alt="Telefonda genel bakış" width="260">
</p>

## Nasıl çalışır

```mermaid
flowchart LR
    A[Tarayıcı] -- HTTPS, gizli bağlantı --> P[mikan paneli<br>kullanıcılar · planlar · abonelikler]
    P -- unix soketi / sabitlenmiş TLS --> N1[mikan düğümü<br>içinde Citrus]
    P -- sabitlenmiş TLS --> N2[uzak düğüm]
    C[VPN uygulamaları] -- REALITY · QUIC · … --> N1
    C --> N2
    C -. abonelik .-> P
```

Panel ve düğüm aynı imajdan iki süreçtir, bu yüzden paneli güncellemek ya da yeniden başlatmak
VPN'i kesmez. Uzak düğümler **Servers** sayfasındaki bir anahtarla katılır. Kullanıcıları olan,
çalışan bir sunucuda panel yaklaşık 14 MB, veritabanı yaklaşık 50 MB, çekirdek yaklaşık 40 MB
bellek kullanır. Abonelikler [mikan-sub](cmd/mikan-sub/README.md) ile ayrı bir sunucudan da
sunulabilir; botlar, faturalama ve izleme panelle [REST API](https://miroshka000.github.io/mikan/en/api/)
üzerinden konuşur.

## Sunucuyu yönetme

Argümansız `mikan` terminalde bir menü açar. Aynı işlemler komut olarak da vardır:

| Komut | Ne yapar |
|---|---|
| `mikan status` | konteynerler, sürümler, sağlık durumu, mevcut güncelleme |
| `mikan doctor` | sunucuyu denetler: Docker, portlar, güvenlik duvarı, saat, DNS, disk |
| `mikan logs [panel\|node]` | canlı günlükler |
| `mikan update` | şimdi güncelle: önce yedek, hata olursa geri dönüş |
| `mikan backup` · `restore FILE` | `/opt/mikan/backups` içinde yedekler |
| `mikan url` · `reset-password` · `reset-path` · `disable-2fa` | panele erişimi geri kazanma |

Tüm komutlar: [The mikan command](https://miroshka000.github.io/mikan/en/operations/cli/).

## Güncellemeler

Panel günde bir kez yeni sürüm olup olmadığına bakar ve nelerin değiştiğini gösterir.
**Update** düğmesine basın ya da ayarlardan otomatik güncellemeyi açın. Her sürüm imzalıdır ve
sunucu yalnızca imzalı sürümleri kurar.

13 Aralık 2026'dan beri sürümler ikinci bir anahtarla imzalanıyor; 0.5.2.0'dan eski sunucular bu
anahtara güvenmez. Bu sunucular, 0.4.x dahil, bir kez elle güncellenir:
[Updates](https://miroshka000.github.io/mikan/en/operations/updates/#release-signing-key-change)
sayfası nasıl yapılacağını anlatır.

## Destek erişimi

Yardıma ihtiyacınız olduğunda resmî desteği panelinize 2, 6 veya 24 saatliğine
**Settings → Support** bölümünden alabilirsiniz. Bu düğme olmadan mikan geliştiricileri dahil
kimse içeri giremez: projenin sunucularınıza kalıcı bir erişimi yoktur. Her işlem denetim
günlüğüne yazılır ve erişim tek düğmeyle kapanır. Sunucuda `mikan support-access off` bunu
tamamen yasaklar. Ayrıntılar: [Support access](https://miroshka000.github.io/mikan/en/operations/support-access/),
[ücretli destek](https://miroshka000.github.io/mikan/en/support/paid/).

## Kaynaktan derleme

```bash
docker buildx build -t mikan:dev .            # panel ve düğüm imajı
cd web && pnpm install && pnpm dev            # anında yenilenen yönetim arayüzü
MIKAN_TEST_DATABASE_URL=postgres://… go test ./...   # Go 1.27, test için PostgreSQL 18 ve pg_dump
cd installer && cargo test                    # kurulum aracı (Rust)
```

Pull request'ler `dev` dalına gönderilir. Sürümler `main` dalından çıkar ve etiketlerden yayımlanır.

## ⛔ Çatallar ve üçüncü taraf derlemeler

> [!CAUTION]
> **Resmî mikan yalnızca burada:** `Miroshka000/mikan` deposu, `ghcr.io/miroshka000/mikan`
> imajı ve mikan anahtarıyla imzalanmış sürümler. Resmî eklentiler yalnızca `getmikan/marketplace`
> kataloğundan gelir. Topluluk kaydı `getmikan/marketplace-community`, mikan'ın incelemediği ve
> sorumluluğunu almadığı üçüncü taraf eklentileri listeler. Başka her şey, adı ne olursa olsun,
> mikan değildir.
>
> mikan projesi her çatalı ve başka kaynaklardan gelen her derlemeyi potansiyel olarak güvensiz
> sayar:
>
> - **Resmî derlemeler doğrulanabilir.** Her sürüm bu deponun açık kodundan otomatik olarak
>   derlenir ve imzalanır; panel ve kurulum aracı yalnızca bu imzayı taşıyan güncellemeleri kabul
>   eder. Başkasının derlemesinin neyden yapıldığını yalnızca onu yapan bilir.
> - **Bir çatal güncellemelerimizi almaz.** Sürümlerini mikan anahtarıyla imzalayamaz, bu yüzden
>   hata ve güvenlik açığı düzeltmeleri ona ancak yazarı onları taşırsa ulaşır.
> - **Çatalları desteklemiyoruz.** Onları incelemiyoruz; içlerindeki hatalardan, güvenlik
>   açıklarından ya da veri kaybından sorumlu değiliz. Başkasının derlemesiyle ilgili sorular
>   sohbette ve issues'da ele alınmaz.
> - **Ad lisansın parçası değildir.** GPL v3 kodu kapsar, mikan adını ya da logosunu değil (GPL
>   v3 bölüm 7, bkz. [NOTICE.md](NOTICE.md) ve [TRADEMARK.md](TRADEMARK.md)). Bir çatal başka bir
>   ad kullanmalı ve kendini mikan olarak tanıtmamalıdır.

## Lisans

mikan, [NOTICE.md](NOTICE.md) içindeki ek koşullarla [GNU GPL v3](LICENSE) altında özgür bir
yazılımdır: atfı koruyun, değiştirilmiş bir sürümü orijinal gibi sunmayın, ad ve logo üzerinde hak
verilmez. Copyright (C) 2026 Miroshka and Mikan. İçinde [mihomo](https://github.com/MetaCubeX/mihomo)
çatalı olan [Citrus](https://github.com/getmikan/Citrus) (GPL-3.0) gömülüdür ve
[3x-ui](https://github.com/MHSanaei/3x-ui) (GPL-3.0) kodunun bazı kısımlarını uyarlar. Yazı
tipleri: Unbounded, Onest, JetBrains Mono (SIL OFL 1.1).

<div align="center">
<sub>🍊 ile yapıldı</sub>
</div>
