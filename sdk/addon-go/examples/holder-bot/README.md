# Пример держателя бота на Go (протокол аддонов v3)

> Предварительно. Протокол v3 описан в спецификации, панели с ним ещё нет. Имена полей в ответах `/api/v1/accounts/*`, `/api/v1/bot/chats` и `/api/v1/addon/settings` здесь черновые: окончательные будут в справочнике API аддонов.

Аддон с правом `bot:holder` ведёт бота сервиса вместо официального. С панелью пример говорит только стандартной библиотекой Go: весь протокол виден в одном месте, без SDK. Из модуля `sdk/addon-go` он берёт один пакет `manifest`: тот читает `mikan.addon.json` по тем же правилам, что панель.

## Что делает пример

| Сценарий | Как | Страница документации |
|---|---|---|
| Меню подписки | `GET /api/v1/accounts/{account}?expand=subscriptions,offers,balance` с `Mikan-Interaction`: весь экран одним запросом | [бот](https://miroshka000.github.io/mikan/addons-v3/bot/) |
| Покупка | `POST /api/v1/accounts/{account}/invoices` (`billing:invoice`), кнопка «Оплатить» ведёт на `pay_url` из ответа | [бот](https://miroshka000.github.io/mikan/addons-v3/bot/), [переход с v2](https://miroshka000.github.io/mikan/addons-v3/migrate-v2/) |
| Ссылка подписки | текст `{{mikan:sub_link:<user>}}` отдельной строкой, кнопки `copy_text` и `{{mikan:import:happ:<user>}}`; саму ссылку аддон не видит | [бот](https://miroshka000.github.io/mikan/addons-v3/bot/) |
| Итог привязки | подписчик прислал код или адрес подписки, панель привязала её сама и положила итог в `mikan.link` апдейта `/start` | [бот](https://miroshka000.github.io/mikan/addons-v3/bot/) |
| Уведомления | элементы `bot.notice` полосы `events` (`bot:notices`): текст собирается из переменных панели, курсор двигает `ack` | [бот](https://miroshka000.github.io/mikan/addons-v3/bot/), [рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/) |
| Пост в чат персонала | после `payment.paid` пишет в чаты из `GET /api/v1/bot/chats` (`bot:chats`), без плейсхолдеров подписчика | [бот](https://miroshka000.github.io/mikan/addons-v3/bot/) |
| Настройки | поля `settings` в манифесте; `configure` и `check` в полосе `control`; сохранённые значения бот перечитывает по `settings.changed`, а значения из `configure` только проверяет; «Проверить» открывает страницу статуса через egress-прокси | [манифест](https://miroshka000.github.io/mikan/addons-v3/manifest/), [рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/), [прокси](https://miroshka000.github.io/mikan/addons-v3/proxy/) |

Рантайм:
- bootstrap `mab_` из файла меняется на `mat_` в `POST /api/v1/addon/session`; токен обновляется на 2/3 срока, одновременно идёт только одно рукопожатие ([рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/));
- три цикла: `getUpdates` через прокси бота, опрос полосы `events`, опрос полосы `control` ([рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/));
- прокси Bot API: `MIKAN_BOT_API` + `/bot<n>:mbt_…/<метод>`, токен из файла; в журнал адрес с токеном не попадает ([бот](https://miroshka000.github.io/mikan/addons-v3/bot/), [примеры](https://miroshka000.github.io/mikan/addons-v3/examples/));
- исходящие запросы наружу только через `HTTPS_PROXY`, запросы к панели напрямую ([прокси](https://miroshka000.github.io/mikan/addons-v3/proxy/));
- `Idempotency-Key` у счёта: `itx:<взаимодействие>:<n>`, повтор апдейта не выставит второй счёт ([рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/));
- ошибки API аддонов в формате RFC 9457 (код в `detail`): повтор по `Retry-After` для `rate_limited`, `budget_exhausted`, `idempotency_in_progress` и 5xx; при `token_expired` новое рукопожатие; при `not_approved`, `grant_suspended`, `grant_digest`, `epoch_stale` процесс завершается с причиной;
- отказы прокси Bot API приходят в формате Bot API: `error_code` — статус HTTP, код панели — первое слово `description` до двоеточия, при 429 есть `parameters.retry_after` ([справочник ошибок](https://miroshka000.github.io/mikan/addons-v3/reference/errors/), [рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/)).

## Файлы

| Файл | Что в нём |
|---|---|
| `mikan.addon.json` | манифест v3: права, настройки, `contributes.bot.holder` |
| `main.go`, `config.go` | запуск, флаг `--dry-run`, окружение |
| `session.go`, `panel.go`, `apierror.go`, `idempotency.go` | рукопожатие, клиент API, ошибки, ключи идемпотентности |
| `inbox.go`, `control.go` | опрос полос, `ack`, ответы на элементы |
| `telegram.go`, `updates.go`, `menu.go`, `account.go` | прокси Bot API, апдейты, меню, счёт, ссылка |
| `notices.go`, `staff.go`, `settings.go`, `egress.go` | уведомления, чат персонала, настройки, egress |
| `settings_test.go` | тесты настроек против заглушки панели: `configure` и `settings.changed` |

## Окружение и файлы

| Что | Откуда | По умолчанию |
|---|---|---|
| `MIKAN_API` | хост кладёт в env контейнера: слушатель аддонов на шлюзе моста | обязательно |
| `MIKAN_BOT_API` | хост кладёт в env держателя: адрес прокси Bot API | обязательно |
| `MIKAN_BOOTSTRAP_FILE` | файл с `mab_…` | `/run/mikan/bootstrap` |
| `MIKAN_BOT_TOKEN_FILE` | файл с `<n>:mbt_…` | `/run/mikan/bot_token` |
| `HTTPS_PROXY`, `NO_PROXY` | хост: egress-прокси и шлюз | ставит хост |

Токенов в env нет: живые учётные данные лежат только в файлах ([рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/)).

## Запуск

Проверить сборку, посмотреть план запросов и прогнать тесты без сети и без файлов:

```sh
go run . --dry-run
go test ./...
```

Манифест с ошибкой пример не примет уже здесь и назовёт поле. В своей копии примера уберите из `go.mod` строку `replace` и возьмите модуль командой `go get github.com/Miroshka000/mikan/sdk/addon-go@dev`.

После беты v3, в контейнере: соберите образ, впишите digest в `runtime.digest`, подпишите манифест (`mikan-addon sign`) и поставьте аддон. Хост сам положит файлы и переменные.

Своим процессом на сервере панели (уровень `local`, [рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/), [свой бот](https://miroshka000.github.io/mikan/addons-v3/own-bot/)):

```sh
mikan addon credentials <iid> --owner "$(id -u)"
MIKAN_API=http://127.0.0.1:<порт> \
MIKAN_BOT_API=http://127.0.0.1:<порт> \
MIKAN_BOOTSTRAP_FILE=<путь из вывода команды> \
MIKAN_BOT_TOKEN_FILE=<путь из вывода команды> \
go run .
```

После установки админ выдаёт чат персонала на странице аддона в панели; пример узнаёт об этом элементом `grant.changed`.

## Чего в примере нет

- Маршрутизатор бота (`bot.command`, `bot.callback`) выйдет после релиза v3: держатель получает всё через `getUpdates`.
- Тексты уведомлений зашиты в коде; настоящий бот берёт тексты админа из `GET /api/v1/bot/config`.
- «Чистый чат» и правка меню вместо нового сообщения опущены ради краткости.
