<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/banner-ru-dark.svg">
  <img alt="mikan — VPN-панель на ядре Citrus" src=".github/assets/banner-ru-light.svg" width="100%">
</picture>

<br>

**VPN-панель, которая не требует присмотра.**

[![Документация](https://img.shields.io/badge/документация-miroshka000.github.io%2Fmikan-f07a2e?style=flat-square)](https://miroshka000.github.io/mikan/)
[![Релиз](https://img.shields.io/github/v/release/Miroshka000/mikan?color=f07a2e&label=релиз&style=flat-square)](https://github.com/Miroshka000/mikan/releases)
[![Образ](https://img.shields.io/badge/ghcr.io-miroshka000%2Fmikan-2b8c9e?style=flat-square&logo=docker&logoColor=white)](https://github.com/Miroshka000/mikan/pkgs/container/mikan)
[![Лицензия](https://img.shields.io/badge/лицензия-GPL--3.0-2f9e6b?style=flat-square)](LICENSE)
[![Citrus](https://img.shields.io/badge/ядро-Citrus-9e8eff?style=flat-square)](https://github.com/getmikan/Citrus)
[![Telegram](https://img.shields.io/badge/Telegram-канал-26a5e4?style=flat-square&logo=telegram&logoColor=white)](https://t.me/mikanvpn)
[![Telegram](https://img.shields.io/badge/Telegram-форум-26a5e4?style=flat-square&logo=telegram&logoColor=white)](https://t.me/+I2JFR7DbPow1ZmQy)

[English](README.md) · **Русский** · [简体中文](README.zh-CN.md) · [فارسی](README.fa.md) · [Türkçe](README.tr.md) · [Español](README.es.md)

</div>

---

Поставьте mikan одной командой — дальше она справится сама: подберёт маскировку, уйдёт от
блокировок и выдаст каждому приложению настройки, которые у него заработают. Вы занимаетесь
людьми, а не конфигами. Панель бесплатная, код открыт.

## Установка

Нужен сервер с Ubuntu 22.04+ или Debian 12+ (amd64 или arm64) и от 400 МБ памяти.

```bash
curl -fsSL https://github.com/Miroshka000/mikan/releases/latest/download/install.sh | sudo bash
```

Установщик спросит язык панели и домен, если он у вас есть. Он сам поставит Docker, найдёт
рядом с сервером сайты для маскировки REALITY и в конце выдаст ссылку на админку. Потом меню
управления открывается командой `mikan`.

- **Только панель**, когда VPN работает на других серверах: выберите в установщике
  **Panel only** или добавьте `--panel-only` (`… | sudo bash -s -- --panel-only`). Свою ноду
  на сервер панели можно добавить позже командой `mikan local-node add`.
- **Нода для работающей панели**: команду выдаёт страница **Серверы** в панели. Ключ ноды
  установщик спросит сам, поэтому он не останется в истории команд:

  ```bash
  curl -fsSL https://github.com/Miroshka000/mikan/releases/latest/download/install.sh | sudo bash -s -- --join
  ```

- **Без вопросов**, для скриптов: `… | sudo bash -s -- --yes --lang ru --domain vpn.example.com --email you@example.com`
  (все флаги: `mikan install --help`).

Подробнее на странице [«Установка»](https://miroshka000.github.io/mikan/start/install/).

## Что mikan берёт на себя

<table>
<tr>
<td width="50%" valign="top">

### 🚀 Ставится без ручной настройки
Установщик сам ставит Docker, получает HTTPS-сертификат, даже если домена нет, находит сайты
для маскировки рядом с сервером и поднимает готовые подключения. Админка открывается только
по секретной ссылке: посторонний её даже не найдёт.
[Установка →](https://miroshka000.github.io/mikan/start/install/)

</td>
<td width="50%" valign="top">

### 🛡️ Переживает блокировки
Если клиенты из разных сетей перестают доходить до протокола, панель сама переносит его на
свободный порт или меняет сайт маскировки. Приложения подхватят это при следующем обновлении
подписки.
[Автоподбор →](https://miroshka000.github.io/mikan/protocols/autotune/)

</td>
</tr>
<tr>
<td valign="top">

### 🔄 Обновляется без страха
Перед каждым обновлением панель делает бэкап, а если новая версия не поднялась, откатывается.
Упадёт нода или не продлится сертификат — сразу напишет вам в Telegram.
[Обновления →](https://miroshka000.github.io/mikan/operations/updates/)

</td>
<td valign="top">

### 🤖 Клиенты справляются без вас
В Telegram-боте и Mini App клиенты сами покупают и продлевают подписку, видят свои устройства
и получают напоминания до конца срока. Пробный период, промокоды и пакеты трафика работают
там же.
[Telegram →](https://miroshka000.github.io/mikan/billing/telegram/)

</td>
</tr>
<tr>
<td valign="top">

### 🌐 Растёт вместе с вами
Новый сервер подключается командой с ключом из панели и дальше обновляется прямо из неё.
Трафик можно выпускать через другой сервер или через Cloudflare WARP.
[Ноды →](https://miroshka000.github.io/mikan/nodes/nodes/)

</td>
<td valign="top">

### 🧳 Переезд без новых ссылок
Пользователи из Marzban, PasarGuard, Remnawave и 3x-ui переезжают вместе со сроком и
трафиком. Переключите старый домен на mikan, и их прежние ссылки на подписку продолжат
работать.
[Переезд на mikan →](https://miroshka000.github.io/mikan/start/migrate/)

</td>
</tr>
</table>

## 🍋 Своё ядро — Citrus

Большинство панелей строятся вокруг Xray. У mikan своё ядро —
[Citrus](https://github.com/getmikan/Citrus), наш форк mihomo, который мы развиваем вместе с
панелью. Нода встраивает его как библиотеку, а не запускает отдельной программой. Поэтому:

- трафик считается внутри ядра, по каждому соединению каждого пользователя, включая UDP;
- скорость, число соединений и квоты ограничивает сама нода, и клиентский конфиг их не обойдёт;
- новый пользователь подключается сразу, у удалённого соединения закрываются сразу, а
  остальные ничего не замечают;
- автотесты гоняют протоколы Citrus против настоящих клиентов Xray и mihomo, поэтому подписка
  работает и в Happ, и в Clash-приложениях.

[Подробнее о Citrus](https://miroshka000.github.io/mikan/start/citrus/) ·
[Сайт Citrus](https://getmikan.github.io/Citrus/)

## Каждому приложению — то, что у него заработает

Подписка узнаёт приложение по запросу и отдаёт только те протоколы, которые оно умеет
запускать. Ключа, который «почему-то не работает», у ваших клиентов не будет. Каждый протокол
добавляется из пресета, ключи создаются сами.

<!-- Повторяет «Кто что получает» в site/src/content/docs/protocols/presets.mdx. -->

| Протокол | Clash-приложения | Happ, v2RayTun | Hiddify, Karing |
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

<sub>¹ Один ключ на всех: учёта и лимитов по пользователям на этих протоколах нет. ² Hiddify получает AnyTLS с версии 4.</sub>

Порты, настройки и тонкости для отдельных приложений:
[«Пресеты протоколов»](https://miroshka000.github.io/mikan/protocols/presets/).

## Скриншоты

<table>
<tr>
<td width="50%"><img src=".github/assets/screens/ru/dashboard.webp" alt="Обзор"></td>
<td width="50%"><img src=".github/assets/screens/ru/users.webp" alt="Пользователи"></td>
</tr>
<tr>
<td><img src=".github/assets/screens/ru/inbounds.webp" alt="Подключения"></td>
<td><img src=".github/assets/screens/ru/telegram.webp" alt="Telegram-бот"></td>
</tr>
</table>

<p align="center">
<img src=".github/assets/screens/ru/phone-subscription.webp" alt="Страница подписки" width="260">
&nbsp;&nbsp;
<img src=".github/assets/screens/ru/phone-dashboard.webp" alt="Обзор на телефоне" width="260">
</p>

## Как это устроено

```mermaid
flowchart LR
    A[Браузер] -- HTTPS, секретная ссылка --> P[панель mikan<br>пользователи · тарифы · подписки]
    P -- unix-сокет / TLS с пиннингом --> N1[нода mikan<br>внутри Citrus]
    P -- TLS с пиннингом --> N2[удалённая нода]
    C[VPN-приложения] -- REALITY · QUIC · … --> N1
    C --> N2
    C -. подписка .-> P
```

Панель и нода — два процесса из одного образа, поэтому обновление или перезапуск панели не
обрывает VPN. Удалённые ноды подключаются ключом со страницы **Серверы**. На рабочем сервере с
клиентами панель занимает около 14 МБ памяти, база около 50 МБ, ядро около 40 МБ. Подписки
можно раздавать и с отдельного сервера через [mikan-sub](cmd/mikan-sub/README.md), а боты,
биллинг и мониторинг работают с панелью через [REST API](https://miroshka000.github.io/mikan/api/).

## Управление сервером

Команда `mikan` без аргументов открывает меню в терминале. Те же действия есть и командами:

| Команда | Что делает |
|---|---|
| `mikan status` | контейнеры, версии, состояние, доступное обновление |
| `mikan doctor` | проверка сервера: Docker, порты, файрвол, часы, DNS, диск |
| `mikan logs [panel\|node]` | логи в реальном времени |
| `mikan update` | обновить сейчас: сначала бэкап, при сбое откат |
| `mikan backup` · `restore FILE` | бэкапы в `/opt/mikan/backups` |
| `mikan url` · `reset-password` · `reset-path` · `disable-2fa` | вернуть доступ к панели |

Все команды: [«Команда mikan»](https://miroshka000.github.io/mikan/operations/cli/).

## Обновления

Раз в день панель проверяет новый релиз и показывает, что изменилось. Нажмите **Обновить** или
включите автообновление в настройках. Каждый релиз подписан, и сервер ставит только
подписанные релизы.

С 13 декабря 2026 года релизы подписаны вторым ключом, которому серверы ниже 0.5.2.0 не
доверяют. Такие серверы, и на 0.4.x тоже, один раз обновляются вручную, как написано на
странице [«Обновления»](https://miroshka000.github.io/mikan/operations/updates/#смена-ключа-подписи-релизов).

## Доступ для поддержки

Если нужна помощь, вы можете пустить официальную поддержку в свою панель на 2, 6 или 24 часа:
«Настройки → Поддержка». Без этой кнопки никто, включая разработчиков mikan, в панель не
попадёт: у проекта нет постоянного доступа к вашим серверам. Каждое действие пишется в журнал,
а доступ закрывается одной кнопкой. Команда `mikan support-access off` на сервере запрещает его
совсем. Подробнее: [«Доступ для поддержки»](https://miroshka000.github.io/mikan/operations/support-access/),
[платная поддержка](https://miroshka000.github.io/mikan/support/paid/).

## Сборка из исходников

```bash
docker buildx build -t mikan:dev .            # образ панели и ноды
cd web && pnpm install && pnpm dev            # админка с горячей перезагрузкой
MIKAN_TEST_DATABASE_URL=postgres://… go test ./...   # Go 1.27, тестовая PostgreSQL 18 и pg_dump
cd installer && cargo test                    # установщик (Rust)
```

Пулл-реквесты идут в ветку `dev`. Релизы собираются из `main` и публикуются по тегам.

## ⛔ Форки и чужие сборки

> [!CAUTION]
> **Официальный mikan есть только здесь:** репозиторий `Miroshka000/mikan`, образ
> `ghcr.io/miroshka000/mikan` и релизы, подписанные ключом mikan. Официальные аддоны берутся
> только из каталога `getmikan/marketplace`. В реестре `getmikan/marketplace-community` лежат
> сторонние аддоны: mikan их не проверяет и за них не отвечает. Всё остальное — не mikan, как
> бы оно ни называлось.
>
> Проект mikan считает любой форк и любую сборку не из официальных источников потенциально
> небезопасными:
>
> - **Официальные сборки можно проверить.** Каждый релиз собирается автоматически из открытого
>   кода этого репозитория и подписывается, а панель и установщик принимают обновления только с
>   этой подписью. Из чего собрана чужая сборка, знает только её автор.
> - **Форк не получает наших обновлений.** Подписать релиз ключом mikan он не может, поэтому
>   исправления ошибок и уязвимостей доходят до него, только если их перенесёт автор форка.
> - **Форки мы не поддерживаем.** Мы не проверяем их и не отвечаем за ошибки, уязвимости и
>   потерю данных в них. Вопросы о чужих сборках в чате и в issues не рассматриваются.
> - **Название не входит в лицензию.** GPL v3 даёт права на код, но не на название mikan и
>   логотип (п. 7 GPL v3, подробнее в [NOTICE.md](NOTICE.md) и [TRADEMARK.md](TRADEMARK.md)).
>   Форк должен называться по-другому и не выдавать себя за mikan.

## Лицензия

mikan — свободная программа под [GNU GPL v3](LICENSE) с дополнительными условиями из
[NOTICE.md](NOTICE.md): сохранять указание авторства, не выдавать изменённую версию за
оригинал, права на название и логотип не передаются. Copyright (C) 2026 Miroshka and Mikan.
Внутри [Citrus](https://github.com/getmikan/Citrus), форк [mihomo](https://github.com/MetaCubeX/mihomo)
(GPL-3.0), часть кода взята из [3x-ui](https://github.com/MHSanaei/3x-ui) (GPL-3.0). Шрифты:
Unbounded, Onest, JetBrains Mono (SIL OFL 1.1).

<div align="center">
<sub>Сделано с 🍊</sub>
</div>
