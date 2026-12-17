# Пример держателя бота на Python

Держатель бота для протокола аддонов Mikan v3. Python 3.11 или новее, только стандартная библиотека: `urllib.request`, `json`, `threading`. Пример написан по спецификации v3 до выхода беты. Ссылки в таблицах ведут на страницы документации аддонов v3.

Тот же бот есть на Go (`sdk/addon-go/examples/holder-bot`) и TypeScript. Настройки и права у примеров одинаковые.

## Что делает пример

| Сценарий | Как сделан | Раздел |
|---|---|---|
| Меню подписки | один запрос `GET /api/v1/accounts/{account}?expand=subscriptions,offers,balance` с заголовком `Mikan-Interaction` | [бот](https://miroshka000.github.io/mikan/addons-v3/bot/), [рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/) |
| Покупка | кнопка оффера → выбор способа оплаты → `POST /api/v1/accounts/{account}/invoices` → кнопка-ссылка на `pay_url` из ответа. Ответ 202 `confirmation_pending` значит оплату с баланса: её подтверждает кнопка панели | [переход с v2](https://miroshka000.github.io/mikan/addons-v3/migrate-v2/), [бот](https://miroshka000.github.io/mikan/addons-v3/bot/) |
| Ссылка подписки | бот ссылку не видит, он шлёт плейсхолдер `{{mikan:sub_link:<user>}}`, а панель подставляет значение. Кнопка «Скопировать» — `copy_text` с плейсхолдером, кнопка «Открыть в Happ» — `url` с `{{mikan:import:happ:<user>}}` | [бот](https://miroshka000.github.io/mikan/addons-v3/bot/) |
| Итог привязки | код привязки разбирает панель. Держатель получает `/start` без кода и поле `mikan.link` в апдейте: `linked`, `already`, `expired`, `invalid`, `limit` или `asked` | [бот](https://miroshka000.github.io/mikan/addons-v3/bot/) |
| Уведомления | элементы `bot.notice` в полосе `events`: текст собирается из переменных `vars` (`name`, `tariff`, `until`, `amount`…), сумма приходит как `{minor, currency, exp}` | [бот](https://miroshka000.github.io/mikan/addons-v3/bot/) |
| Пост в чат персонала | об оплате бот пишет в чаты, которые админ выдал аддону на его странице. Список — `GET /api/v1/bot/chats`, в теме форума ставится `message_thread_id`. В пост не попадают Telegram ID и плейсхолдеры с данными подписчика | [бот](https://miroshka000.github.io/mikan/addons-v3/bot/) |
| Настройки | форма из `settings` манифеста; `configure` проверяет значения до сохранения, «Проверить» (`check`) открывает страницу статуса через egress-прокси | [манифест](https://miroshka000.github.io/mikan/addons-v3/manifest/), [рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/) |

Что делает рантайм:

- **Сессия.** Bootstrap-токен `mab_` читается из файла, `POST /api/v1/addon/session` меняет его на `mat_` на 15 минут. Фоновый поток обновляет сессию на 2/3 срока; при 401 `token_expired` запрос повторяется один раз с новым токеном ([рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/)).
- **Очередь.** Поток опрашивает `POST /api/v1/addon/inbox/poll` по полосам `events` и `control`. События обрабатываются по порядку id, `ack` двигает курсор только до последнего удачного. Остальное панель доставит снова после аренды в 60 секунд. На элемент `control` бот отвечает по его `lease` ([рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/)).
- **Бот.** Апдейты бот читает через прокси панели `<MIKAN_BOT_API>/bot<n>:mbt_…/getUpdates`. Токен бота берётся из файла. В `api.telegram.org` аддон не ходит: egress закрыт ([бот](https://miroshka000.github.io/mikan/addons-v3/bot/), [прокси](https://miroshka000.github.io/mikan/addons-v3/proxy/)).
- **Внешние запросы.** Обращения к панели идут напрямую: прокси для них выключен явно. Внешние запросы идут только через `HTTPS_PROXY`: в контейнере нет DNS, и запрос мимо прокси просто не выйдет ([прокси](https://miroshka000.github.io/mikan/addons-v3/proxy/)).
- **Идемпотентность.** Каждое изменение несёт `Idempotency-Key`: счёт — `itx:<взаимодействие>:<update_id>.<n>`, `ack` — `ack:events:<id>`, ответ на элемент — `lease:<lease>`. Повтор после обрыва сети поэтому безопасен ([рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/)).
- **Ошибки.** У операций `/api/v1` код ошибки берётся из `detail` (RFC 9457).
- **Отказы прокси Bot API.** Они приходят в формате Bot API: `error_code` — статус HTTP, код панели — первое слово `description` до двоеточия, при 429 есть `parameters.retry_after`. На `rate_limited` и 5xx бот повторяет запрос с паузой по `Retry-After`. `budget_exhausted`, `scope_denied` и подобные возвращаются вызывающему коду. Отказы `epoch_stale`, `grant_suspended`, `grant_digest`, `not_approved` и `bootstrap_invalid` завершают процесс с причиной ([справочник ошибок](https://miroshka000.github.io/mikan/addons-v3/reference/errors/)).

## Файлы

| Файл | Что в нём |
|---|---|
| `bot.py` | вход: потоки, сигналы, `--dry-run` |
| `app.py` | сборка частей; общая для настоящего запуска и `--dry-run` |
| `config.py` | переменные окружения и файлы токенов |
| `transport.py` | HTTP на urllib: напрямую к панели, через egress-прокси наружу |
| `panel.py` | клиент API аддонов: рукопожатие, обновление `mat_`, повторы |
| `problems.py` | коды ошибок [справочник ошибок](https://miroshka000.github.io/mikan/addons-v3/reference/errors/) |
| `bot_api.py` | прокси Bot API держателя |
| `holder.py` | апдейты: `/start`, меню, покупка, ссылка, итог привязки |
| `screens.py` | тексты и клавиатуры экранов, без ввода-вывода |
| `texts.py` | все тексты для подписчиков и персонала |
| `inbox.py` | очередь `inbox`: события и `control` |
| `notices.py` | уведомления `bot:notices` |
| `staff.py` | посты в выданные чаты |
| `control.py` | `configure`, `check`, `settings.changed`, `grant.changed`, `stop` |
| `settings_store.py` | значения настроек админа: читаются при старте и после каждого `settings.changed` |
| `egress.py` | проверка страницы статуса через egress-прокси |
| `dry_run.py` | панель-заглушка для `--dry-run` |
| `tests/` | тесты против заглушки панели: настройки и `ref` из манифеста |
| `mikan.addon.json` | манифест v3 |
| `Dockerfile` | образ аддона |

## Окружение и файлы

Всё это хост кладёт в контейнер сам ([рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/)). Портов наружу у аддона нет.

| Что | Пример | Зачем |
|---|---|---|
| `MIKAN_API` | `http://172.30.0.1:8081` | слушатель аддонов на шлюзе моста |
| `MIKAN_BOT_API` | `http://172.30.0.1:8081` | база прокси Bot API держателя |
| `MIKAN_IID` | `holder-bot-py` | id установки, для журнала |
| `HTTPS_PROXY`, `NO_PROXY` | `http://172.30.0.1:3128`, `172.30.0.1` | egress-прокси и исключение для панели |
| `/run/mikan/bootstrap` | `mab_…` | обменивается на `mat_` |
| `/run/mikan/bot_token` | `<n>:mbt_…` | токен прокси Bot API на эпоху контейнера |
| `MIKAN_BOOTSTRAP_FILE`, `MIKAN_BOT_TOKEN_FILE` | путь | только для своего процесса вне контейнера: где лежат файлы, которые записал `mikan addon credentials` |

Токенов в переменных окружения нет, только в файлах ([рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/)). В журнал токены не попадают: их держит тип `Secret`.

## Права и настройки

Права в `mikan.addon.json`:

- `bot:holder` — вести бота; опасность `crit`, в реестре ручное ревью;
- `bot:notices` — уведомления об оплатах, сроках и трафике тех, кто писал боту;
- `bot:chats` — посты в выданные чаты. Право необязательное: без него бот работает, только без постов персоналу;
- `accounts:read` — меню собеседника;
- `billing:invoice` — счета через кассу панели.

Настройки:

- `welcome` — приветствие над меню;
- `staff_posts` — писать ли об оплатах в чат персонала;
- `status_url` — страница статуса. Поле с `x-mikan-egress` и `x-mikan-links`: после согласия админа хост попадает и в egress, и в разрешённые ссылки сообщений. Поэтому кнопка «Статус сервиса» проходит проверку ссылок, а «Проверить» может открыть страницу.

Ссылки в приветствии проверяются по [бот](https://miroshka000.github.io/mikan/addons-v3/bot/). Ссылка на хост не из списка даёт 403 `link_host_denied`.

## Проверка без панели

```sh
python -m py_compile bot.py
python bot.py --dry-run
python -m unittest discover -s tests
```

`--dry-run` запускает тот же код против заглушки панели и печатает каждый запрос: метод, адрес, `Mikan-Interaction`, `Idempotency-Key`, тело. Токены не печатаются. В сеть ничего не уходит. Сценарий: рукопожатие, настройки, выданные чаты, четыре апдейта (`/start` после привязки, выбор оффера, счёт, ссылка), затем три опроса очереди (`configure` с уведомлением об оплате, `check`, `settings.changed`). Тесты в `tests/` проверяют против такой же заглушки настройки и `ref` в рукопожатии, тоже без сети.

## Запуск против панели после беты

Бета панели с v3 ещё не вышла, поэтому команды ниже взяты из спецификации ([рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/), [примеры](https://miroshka000.github.io/mikan/addons-v3/examples/)) и могут уточниться.

**В контейнере.**
1. Создайте свой ключ издателя и пространство имён и замените `example` в `ref` и `publisher` манифеста ([манифест](https://miroshka000.github.io/mikan/addons-v3/manifest/)).
2. `mikan-addon pack` соберёт образ и запишет его digest в `runtime.digest`, `mikan-addon sign` подпишет манифест.
3. Поставьте аддон в панели как `local` или через свой источник. Админ увидит окно согласия: `bot:holder` критичный, нужны пароль и код 2FA, если 2FA включена.
4. На странице аддона выдайте чат персонала, если нужны посты ([бот](https://miroshka000.github.io/mikan/addons-v3/bot/)).

**Своим процессом на сервере панели** (уровень `local`, [рантайм](https://miroshka000.github.io/mikan/addons-v3/runtime/), [свой бот](https://miroshka000.github.io/mikan/addons-v3/own-bot/)):
1. В манифесте поставьте `"runtime": {"type": "external"}`.
2. `mikan addon credentials <iid> --owner <uid>` запишет bootstrap и токен бота в файлы, которые может читать этот пользователь.
3. Запустите:

```sh
MIKAN_API=http://127.0.0.1:<порт> MIKAN_BOT_API=http://127.0.0.1:<порт> \
MIKAN_BOOTSTRAP_FILE=<файл bootstrap> MIKAN_BOT_TOKEN_FILE=<файл токена> \
python bot.py
```

Для своего процесса egress-прокси хост не ставит. Без `HTTPS_PROXY` проверка страницы статуса идёт напрямую.

`mikan addon rotate <iid>` открывает новую эпоху. Старые токены гаснут, процесс получает `epoch_stale` и завершается; перезапустите его с новыми файлами.

## Что пример предполагает

Формы ответов взяты из [справочника операций](https://miroshka000.github.io/mikan/addons-v3/reference/operations/). Где там только пример, пример бота читает так, как написано ниже, и переносит отсутствие поля без падения:

- `GET /api/v1/accounts/{account}?expand=…`: `subscriptions[]` с `user`, `name`, `tariff`, `until`; `offers[]` с `id`, `kind`, `user`, `title`, `price`, `methods[]`; `balance` как сумма;
- `POST …/invoices`: `pay_url` и `amount`;
- `GET /api/v1/bot/chats`: `items[]` с `id`, `type`, `title`, `thread_id`, `granted_at`;
- `GET /api/v1/addon/settings`: значения в `values`;
- вердикт `configure` лежит в `result` ответа на элемент: `{"ok": true, "result": {"ok": false, "problems": [...]}}`;
- `configure` только проверяет значения, а сохранённые бот перечитывает по `settings.changed`: админ может сохранить и принудительно;
- `ref` и версию для рукопожатия бот берёт из своего `mikan.addon.json`;
- после уведомления об оплате бот берёт из него `account` и `interaction` и сразу присылает свежее меню.
