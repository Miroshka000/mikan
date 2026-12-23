# @getmikan/addon-sdk

The runtime of an addon for the [mikan](https://github.com/Miroshka000/mikan) panel (protocol v3): it keeps the session, takes the work from the panel's queue and answers it, and gives the handlers the panel's API, the store, the settings and the secrets by what the admin has approved. The types are of the panel's own contract.

It needs Node 22 or later and has one dependency, [undici](https://github.com/nodejs/undici). How an addon is made, signed and installed: <https://miroshka000.github.io/mikan/addons-v3/>.

```sh
npm install @getmikan/addon-sdk
```

## An addon

```ts
import { defineAddon } from "@getmikan/addon-sdk";
import manifest from "./mikan.addon.json" with { type: "json" };

const addon = defineAddon<{ bonus_days: number }>(manifest, {
  events: {
    "payment.paid": async (event, ctx) => {
      if (event.subject.user === undefined) return;
      await ctx.api.users.extendUser(event.subject.user, { days: ctx.settings.bonus_days ?? 7 });
      ctx.log.info("the bonus is given", { event: event.id });
    },
  },
});

process.exit(await addon.run());
```

The type in the angle brackets is the form of the settings. An import starts nothing: `run` does. It works until SIGTERM or until the panel asks the addon to stop, gives the handlers 8 seconds to finish and resolves with the exit code. With 1 the reason is on stderr, where the admin finds it.

## The handlers

| Handler | When it is called |
|---|---|
| `events` | an event of a type in `contributes.events.subscribe` |
| `notice` | a notice to a subscriber, for the holder of the bot |
| `gap` | the addon was away for longer than the panel keeps the events |
| `settings.check`, `settings.changed` | the admin saves the settings, and has saved them |
| `check` | the button Check on the addon's card |
| `grantChanged` | the admin has changed the permissions or the chats of the bot |
| `migrate` | the addon starts after an update or a rollback |
| `pageRpc` | a page of the addon calls it |
| `background` | once, when there is a session: a loop of the addon's own |
| `handle` | an item of any other kind, by its name in the queue |

Events, notices and gaps come one by one, in the order of the feed. The rest runs in parallel.

An event may come more than once. The changes made through `ctx.api` carry a key made of the event's id, so a repeat of the handler changes nothing twice, as long as it makes the same calls in the same order. Name a call whose place may vary: `createPromocode(body, { key: "bonus" })`. A call of a scope the admin has granted for the event alone (`objects: event`) takes no name and rejects with a `KeyError`.

In a background task the name is of the whole installation: a call repeated under it within a day does nothing more, so put the date or another mark of the action into it, `{ key: "daily_2026_12_23" }`. Without a name each call there is a new one, and a repeat of yours does it twice.

`throw new Failure("provider_unavailable", { retry: true, cause: err })` chooses the code the panel gets. An event refused without `retry` is passed over; after any other error it comes again in a minute, ten times or an hour in all.

## The context

- `ctx.api`: the operations of the panel by their section, `ctx.api.users.extendUser`. One outside the grant rejects with a `ScopeError` and is not sent; a refusal of the panel is an `ApiError` with its `code`. A field the grant does not open is `undefined`, and so is the answer of a change the grant opens by the event alone. A value of an enumeration may be one of a later panel.
- `ctx.kv`: `get`, `put`, `delete`, `incr`, `all`, `batch`. A write with `ifAbsent` or `ifVersion` that finds another value rejects with a `ConflictError`.
- `ctx.secrets`: `fetch` sends a request with the secrets put in by the panel, `verify` checks a partner's signature, `sign` makes one, `value` reads a secret. A secret that is printed is `***`. For one that is the whole address (`inject: url`, a webhook of Discord) the address of the request is `""` or the parameters alone: `fetch("?wait=true", { method: "POST", secrets: ["webhook"], body })`.
- `ctx.settings`: the values the admin saved.
- `ctx.subject` and `ctx.caller`: the subscriber of the interaction, and the admin at the page.
- `ctx.can(scope)` and `ctx.has(feature)`: what the grant and the panel allow.
- `ctx.degraded(code, { ru, en })` and `ctx.recovered(code)`: a trouble on the addon's card.
- `ctx.signal`: aborted when the handler has ended or its time is over. Give it to whatever may take long.

## The bot

The holder of the bot takes the updates with a framework of its choice, through the panel's proxy:

```ts
const addon = defineAddon(manifest, {
  background: {
    bot: async ({ signal }) => {
      const api = addon.botApi();
      if (!api) return;
      const bot = new Bot(api.token, { client: { apiRoot: api.base } }); // grammY
      bot.command("start", async (c) => {
        const ctx = await addon.fromUpdate(c.update);
        await ctx.kv.put(`seen:${ctx.subject?.account}`, "1");
      });
      signal.addEventListener("abort", () => void bot.stop());
      await bot.start();
    },
  },
});
```

`fromUpdate` gives the calls the interaction of the update, and keys made of its `update_id`.

## The pages

`pageRpc` takes a function from a `Request` to a `Response`: `pageRpc: (request) => app.fetch(request)` for Hono. For Express, or any handler of `node:http`, wrap it: `pageRpc: nodeHandler(app)`. The application is called through a unix socket nobody else may open, and a route gets the context of the call by `fromRequest`:

```ts
import { fromRequest, nodeHandler } from "@getmikan/addon-sdk";

app.get("/orders", async (req, res) => {
  const ctx = fromRequest(req);
  if (!ctx) return res.sendStatus(404); // not a call of a page
  res.json((await ctx.kv.get("orders"))?.json() ?? []);
});
```

`panel.fetch("/orders")` of [`@getmikan/addon-ui`](https://www.npmjs.com/package/@getmikan/addon-ui) comes as `GET /orders`, and `panel.call("orders.list", params)` as `POST /orders.list`. An answer 2xx is the result, any other an error with the `code` of its JSON body. Who calls is in the headers `Mikan-Admin-Ref` and `Mikan-Role`, which the page cannot set.

The archive with the pages, `ui.tar.gz`, is looked for beside the program and in the working folder.

## The network

A container goes out through the proxy of `HTTPS_PROXY` and to the hosts of `egress` alone. `run` has the global `fetch` go through it; the calls of the panel never do. A client with a network stack of its own (axios, the `http` of Node) has to be told of the proxy.

## Outside a container

`mikan addon credentials` gives the files. Name them in the environment: `MIKAN_API`, the address of the panel for addons, and `MIKAN_BOOTSTRAP_FILE`; or give `defineAddon` a third argument, `{ panel, bootstrapFile, logger }`.
