# Пример: бот-держатель на TypeScript

Бот сервиса на протоколе аддонов Mikan v3 без SDK и без зависимостей: Node 24 сам снимает типы с `.ts`, `fetch` встроен. Пример написан до беты v3 по спецификации, поэтому против панели его ещё не запускали; `--dry-run` показывает, какие запросы он отправит.

## Что делает

| Сценарий | Как | Страница документации |
|---|---|---|
| Меню подписки | один запрос `GET /api/v1/accounts/{account}?expand=subscriptions,offers,balance` с `Mikan-Interaction` из апдейта | [бот](https://miroshka000.github.io/mikan/addons-v3/bot/), [рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/) |
| Покупка | кнопка «Продлить» → выбор способа → `POST /api/v1/accounts/{account}/invoices` → кнопка «Оплатить» с `pay_url` счёта | [переход с v2](https://miroshka000.github.io/mikan/addons-v3/migrate-v2/), [бот](https://miroshka000.github.io/mikan/addons-v3/bot/) |
| Ссылка подписки | текст и кнопка копирования с `{{mikan:sub_link:<user>}}`: ссылку подставляет панель, бот её не видит | [бот](https://miroshka000.github.io/mikan/addons-v3/bot/) |
| Итог привязки | подписчик прислал код, панель привязала подписку и положила итог в `update.mikan.link` | [бот](https://miroshka000.github.io/mikan/addons-v3/bot/) |
| Уведомления | элементы `bot.notice` в полосе `events`: оплата, возврат, срок, трафик, пополнение; тексты из переменных, которые считает панель | [бот](https://miroshka000.github.io/mikan/addons-v3/bot/) |
| Пост персоналу | об оплате пишет в чат, который админ выдал аддону; список — `GET /api/v1/bot/chats` | [бот](https://miroshka000.github.io/mikan/addons-v3/bot/) |
| Настройки | форма из `settings` манифеста; `configure` проверяет значения, `check` — кнопка «Проверить», по `settings.changed` бот перечитывает сохранённые значения | [манифест](https://miroshka000.github.io/mikan/addons-v3/manifest/), [рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/) |

Код и привязку по коду, адреса подписок, платежи Stars и кнопки подтверждений панели (`~…`) бот не получает: их обрабатывает панель ([бот](https://miroshka000.github.io/mikan/addons-v3/bot/)).

## Файлы

| Файл | Что в нём |
|---|---|
| `bot.ts` | запуск: два цикла длинного опроса, остановка по SIGTERM |
| `mikan.addon.json` | манифест v3: права, настройки, `contributes.bot.holder` |
| `src/session.ts` | обмен `mab_` на `mat_` и обновление на 2/3 срока |
| `src/panel.ts` | вызовы `/api/v1`: токен, `Mikan-Interaction`, `Idempotency-Key`, повторы |
| `src/telegram.ts` | Bot API через прокси панели |
| `src/inbox.ts` | опрос `inbox`, `ack` событий, ответы на элементы `control` |
| `src/updates-worker.ts` | `getUpdates` и сдвиг `offset` |
| `src/handlers/` | апдейты, уведомления, `configure`, `check` и `settings.changed` |
| `src/screens.ts` | тексты и клавиатуры |
| `src/egress.ts` | проверка прокси и запрос к странице статуса |
| `src/dry-run.ts` | `--dry-run`: те же обработчики на заготовленных ответах |
| `test/` | тесты обработчиков против заглушки панели (`node:test`) |

## Переменные окружения и файлы

Всё это ставит хост в контейнер аддона ([рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/)). Своего в коде нет: ни адресов, ни токенов.

| Что | Откуда | Зачем |
|---|---|---|
| `MIKAN_API` | хост | адрес слушателя аддонов; на нём `/api/v1` |
| `MIKAN_BOT_API` | хост, только у держателя | прокси Bot API: `<MIKAN_BOT_API>/bot<n>:mbt_…/<метод>` |
| `/run/mikan/bootstrap` | хост | `mab_…`, меняется на `mat_` при рукопожатии; файл читается при каждом обновлении сессии |
| `/run/mikan/bot_token` | хост | `<n>:mbt_…`, живёт всю эпоху контейнера |
| `HTTPS_PROXY`, `NO_PROXY`, `NODE_USE_ENV_PROXY=1` | хост | выход наружу только через egress-прокси ([прокси](https://miroshka000.github.io/mikan/addons-v3/proxy/)) |
| `MIKAN_BOOTSTRAP_FILE`, `MIKAN_BOT_TOKEN_FILE` | вы, по желанию | другие пути к тем же файлам для своего процесса (рантайм `external`) |

## Права

| Область | Зачем |
|---|---|
| `bot:holder` | вести бота: апдейты, ответы, прокси Bot API |
| `bot:notices` | уведомления об оплате, сроке и трафике |
| `accounts:read` (`subject`) | меню: подписки, предложения, баланс собеседника |
| `billing:invoice` (`subject`) | счёт через кассу панели |
| `bot:chats`, необязательное | пост об оплате в чат персонала |

Без `bot:chats` бот работает, только не пишет персоналу. Имя подписки относится к ПДн: без `users:read` с `pii` панель может его не отдать, тогда в меню стоит «Подписка №1042».

## Проверка без панели

```sh
node bot.ts --dry-run
node --test "test/*.test.ts"
```

Обработчики проходят все сценарии на заготовленных ответах и печатают каждый запрос: метод, адрес, заголовки и тело. Токены видны только видом (`mat_…`), сеть и файлы токенов не используются. `node --check` с `.ts` не работает: проверка синтаксиса — тот же `--dry-run`. Тесты (`npm test`) проверяют обработчики против заглушки панели, тоже без сети.

## Запуск против панели (после беты v3)

**В контейнере.** Dockerfile:

```dockerfile
FROM node:24-slim
WORKDIR /app
COPY package.json mikan.addon.json bot.ts ./
COPY src ./src
USER node
CMD ["node", "bot.ts"]
```

Дальше `mikan-addon pack` собирает образ и вписывает `digest` в манифест, `mikan-addon sign` подписывает манифест вашим ключом (замените `publisher.ns`, `publisher.key` и `ref` на свои), `mikan-addon publish` отправляет его в реестр ([примеры](https://miroshka000.github.io/mikan/addons-v3/examples/)). Админ ставит аддон, видит окно согласия и выдаёт чат персонала на странице аддона.

**Своим процессом.** Админ заводит установку `local` с рантаймом `external` и правом `bot:holder`, затем:

```sh
mikan addon credentials <iid> --owner <пользователь>
MIKAN_API=… MIKAN_BOT_API=… MIKAN_BOOTSTRAP_FILE=… MIKAN_BOT_TOKEN_FILE=… node bot.ts
```

`MIKAN_API` и `MIKAN_BOT_API` для своего процесса — адрес слушателя аддонов на `127.0.0.1` ([свой бот](https://miroshka000.github.io/mikan/addons-v3/own-bot/)).

## Как устроено

- **Сессия.** `POST /api/v1/addon/session` с `Authorization: Bootstrap mab_…` даёт `mat_` на 15 минут и грант. Бот обновляет токен на 2/3 срока, а на `token_expired` — сразу и один раз повторяет запрос. Отказы, которые повтором не лечатся (`bootstrap_invalid`, `not_approved`, `grant_digest`, `epoch_stale`, `api_unsupported`), останавливают процесс с причиной в журнале ([рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/)).
- **Очередь.** `POST /api/v1/addon/inbox/poll` по полосам `events` и `control`. События подтверждаются `ack` до последнего обработанного id; на элемент `control` бот отвечает `POST /api/v1/addon/inbox/{lease}` ([рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/)).
- **Апдейты.** `getUpdates` через прокси; `offset` сдвигается после обработки апдейта.
- **Идемпотентность.** У каждого изменяющего вызова `Idempotency-Key` вида `upd:<update_id>:<n>`. Апдейт, пришедший повторно после сбоя, несёт тот же `update_id`, поэтому второй счёт не появится: панель вернёт сохранённый ответ ([рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/)).
- **Ошибки.** Операции `/api/v1` отвечают в формате RFC 9457, код в `detail`.
- **Отказы прокси Bot API.** Они приходят в формате Bot API: `error_code` — статус HTTP, код панели — первое слово `description` до двоеточия, при 429 есть `parameters.retry_after` ([справочник ошибок](https://miroshka000.github.io/mikan/addons-v3/reference/errors/)). 429 и 503 повторяются после `Retry-After`, `budget_exhausted` — нет: следующее окно бюджета может быть через часы. Подписчик видит понятный текст, в журнал идут код и подсказка `hint`.
- **Egress.** Наружу бот ходит только на страницу статуса из настроек (поле с `x-mikan-egress`, хост одобряет админ). Встроенный `fetch` берёт прокси из окружения только при `NODE_USE_ENV_PROXY=1` и только в Node 24; иначе «Проверить» назовёт причину, а не будет ждать таймаута.

## Ограничения примера

- Телеграм-сообщения не идемпотентны. Если процесс упал после отправки уведомления, но до `ack`, подписчик получит его ещё раз. В пределах одного процесса бот помнит обработанные id и повторов не шлёт.
- Поля ответа `/api/v1/accounts/{account}` в `src/types.ts` взяты из [справочника операций](https://miroshka000.github.io/mikan/addons-v3/reference/operations/) и могут уточниться до беты.
- Своих страниц админки, команд и Mini App у примера нет: они выйдут после релиза v3 ([бот](https://miroshka000.github.io/mikan/addons-v3/bot/)).
