# mikan-addon-sdk

The runtime of an addon for the [mikan](https://github.com/Miroshka000/mikan) panel, on asyncio. It keeps the session with the panel, takes the work from its queue and answers it, and gives your handlers the panel's API, a store, the settings and the secrets by what the admin has approved.

For a script that works with the panel by an API key, take [mikan-sdk](https://pypi.org/project/mikan-sdk/) instead.

## Install

```sh
pip install mikan-addon-sdk==<version>
```

It needs Python 3.11 or later, and depends on `httpx2` alone.

## An addon

```python
from mikan_addon import Addon, Problem
from mikan_addon.gen.api import ExtendInputBody

addon = Addon()  # reads mikan.addon.json beside the program


@addon.on("payment.paid")
async def paid(event, ctx):
    await ctx.api.users.extend_user(event.subject.user, ExtendInputBody(days=ctx.settings.bonus_days))


@addon.settings_check
async def check(values, ctx):
    if values["bonus_days"] > 8:
        return [Problem(field="bonus_days", code="too_big", message={"ru": "Не больше 8", "en": "At most 8"})]


if __name__ == "__main__":
    addon.run()
```

The host gives the address of the panel and the credentials to the container. Outside of one, set `MIKAN_API` to the panel's address for addons and `MIKAN_BOOTSTRAP_FILE` to the file `mikan addon credentials` wrote.

`run()` ends on SIGTERM and when the panel asks the addon to stop: the handlers have 8 seconds to finish. When the addon cannot work, it writes `mikan: <code>: <hint>` to stderr and exits with 1. In a program with an event loop of its own, `await addon.serve()` does the same without touching the signals and raises instead; cancel its task to stop it.

## Handlers

Each is an `async def`. They share one event loop, so a call that blocks stops the panel's queue too: run it by `asyncio.to_thread`, with a timeout of its own: nothing stops a thread, and the process does not wait for it when the addon stops. The SDK writes a warning when the loop has stood still for 5 seconds.

| Decorator | Handler | When |
| --- | --- | --- |
| `@addon.on("payment.paid")` | `(event, ctx)` | an event the manifest subscribes to, in the order of the feed |
| `@addon.notice` | `(notice, ctx)` | a notice the holder of the bot writes out and sends |
| `@addon.gap` | `(gap, ctx)` | events are gone, as the addon was away for longer than a week |
| `@addon.settings_check` | `(values, ctx)` | the admin saves the settings: a list of `Problem`, or `None` |
| `@addon.settings_changed` | `(ctx)` | the settings are saved |
| `@addon.check` | `(ctx)` | the button Check: a list of `Problem`, `None` or a `CheckResult` |
| `@addon.grant_changed` | `(ctx)` | the admin has changed the permissions or the chats of the bot |
| `@addon.migrate` | `(version, ctx)` | an update or a rollback, with the version the data are of |
| `@addon.background` | `(ctx)` | runs beside the items; it is cancelled when the addon stops |
| `@addon.handle(kind)` | `(item, ctx)` | an item of any other kind; what it returns is the answer |

`raise Fail("code", retry=False)` answers an item with a code of your own; for an event it means to pass it over. Any other exception has the event come again, ten times or an hour in all.

An event may come more than once. The changes made by `ctx.api` carry a key made of the event's id, so a repeat of the handler changes nothing twice, as long as it makes the same calls in the same order. `key="bonus"` names a call whose place may vary, such as one of several made at once. One name is one action.

- A call of a scope the admin granted by the event, such as `users:grant` for the payer alone, takes no `key=`: it raises `NamedKeyError` without a request, as the panel opens the object of the event to the numbered key alone.
- Outside of an item, such as in `@addon.background`, the name is of the whole installation: a call repeated under it within a day does nothing more, so put into it what makes the action one, `key="daily_2026_12_23"`. Without a name each call has a key of its own, and a repeat does it twice.

Several calls at once fit in an `asyncio.TaskGroup`: the SDK looks into the `ExceptionGroup` it raises. When one of the failures may pass, the item comes again.

## Ctx

- `ctx.api` — the operations of the panel by section, with typed bodies and answers. An operation outside the grant raises `ScopeError` without a request; `ctx.can("bot:send")` asks before. A refusal of the panel is an `ApiError` with its `code`. A field the grant does not open is `None`, and so is the answer of a change the grant opens by the event alone.
- `ctx.kv` — the store: `get`, `put`, `delete`, `incr`, `all` and `batch`.
- `ctx.settings.bonus_days` — what the admin saved, `None` for an empty field.
- `ctx.secrets` — `fetch` has the panel send a request with a secret in it, `verify` checks a signature by one. The addon never sees the value.
- `ctx.net` — an `httpx2.AsyncClient` to the hosts of the manifest's `egress`. In a container the only way out is the proxy of `HTTPS_PROXY`, which this client uses; another one has to use it too, such as aiohttp with `trust_env=True`.
- `ctx.log` — the journal, without the credentials of the addon.
- `ctx.degraded(code, message)` and `ctx.recovered(code)` — a trouble on the addon's card.

## Pages

```python
addon.page_rpc(app)  # any ASGI application: FastAPI, Starlette, Quart
```

The calls of the addon's pages come to it as requests, without a server. The application gets no lifespan events, so open what it needs before `run()`. The page has its answer as soon as the application has sent it; a `BackgroundTask` goes on after that, and has the same 8 seconds when the addon stops. `request.scope["mikan"]` is the `ctx`, and its `caller` says who has the page open.

## The bot

The addon the admin has made the holder of the bot runs it with any framework:

```python
import asyncio

from aiogram import BaseMiddleware, Bot, Dispatcher
from aiogram.client.session.aiohttp import AiohttpSession
from aiogram.client.telegram import TelegramAPIServer

dispatcher = Dispatcher()
at_work = set()  # aiogram handles each update in a task of its own, which the SDK does not see


class WithCtx(BaseMiddleware):
    async def __call__(self, handler, update, data):
        task = asyncio.current_task()
        at_work.add(task)
        task.add_done_callback(at_work.discard)
        data["ctx"] = await addon.from_update(update)
        return await handler(update, data)


dispatcher.update.outer_middleware(WithCtx())


@addon.background
async def updates(ctx):
    base, token = addon.bot_api()
    async with Bot(token, session=AiohttpSession(api=TelegramAPIServer.from_base(base))) as bot:
        polling = asyncio.create_task(dispatcher.start_polling(bot, handle_signals=False, close_bot_session=False))
        try:
            await asyncio.shield(polling)
        except asyncio.CancelledError:  # the addon stops: it takes no new updates and finishes those begun
            await dispatcher.stop_polling()
            if at_work:
                await asyncio.wait(at_work)
            raise
```

A stop cancels `updates` and waits 8 seconds for it. Were it to end at once, the updates begun would be cut in the middle, and those aiogram has confirmed do not come again.

`from_update` takes the dict of `getUpdates`, or the `Update` of aiogram or python-telegram-bot. The calls made by its `ctx` reach the subscriber's account, and their keys are made of `update_id`.
