import assert from "node:assert/strict";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { inspect } from "node:util";
import manifest from "../../../testdata/addons-v3/manifests/valid/referrals.json" with { type: "json" };
import { App } from "../src/addon.ts";
import { defineAddon, type Addon, type Handlers, type Manifest } from "../src/index.ts";
import { redacting } from "../src/log.ts";
import { Pulse, sleep } from "../src/time.ts";
import { play, type World } from "./play.ts";
import type { Case, Reply, Step } from "./scenario.ts";

const { ui: _pages, ...contributes } = manifest.contributes;
/** The example of the specification without its pages. */
const REFERRALS: Manifest = { ...manifest, contributes };

interface Form {
  bonus_days: number;
}

const appOf = (world: World, handlers: Handlers<Form>, of = REFERRALS): App<Form> =>
  new App(of, handlers, { panel: "panel.invalid", bootstrapFile: world.bootstrap, logger: world.logger }, world.panel.network, [world.dir]);

const step = (method: string, path: string, body?: unknown, reply: Reply = {}): Step => ({ expect: { method, path, body }, reply });
const poll = (lane: string, ...items: object[]): Step => step("POST", "/api/v1/addon/inbox/poll", { lanes: [lane] }, { body: { items } });
const answer = (lease: string, body: object): Step => step("POST", `/api/v1/addon/inbox/${lease}`, body, { status: 204 });
const control = (kind: string, body: object = {}): object => ({ id: "it_1", lease: "l_1", kind, deadline_ms: 30000, body });
const event = (id: number, type: string, data: unknown): object => ({
  ...{ id, lease: "l_e", kind: "event", deadline_ms: 60000 },
  body: { id, type, v: 1, at: "2026-12-13T19:40:07Z", subject: { user: 1042 }, data },
});
const lanes = (...names: string[]): object => ({ inbox: { lanes: names, max_wait_ms: 25000 } });

async function run(c: Case, handlers: Handlers<Form> | ((app: () => Addon<Form>) => Handlers<Form>)): Promise<unknown> {
  return play(c, (world, stop) => {
    const app: App<Form> = appOf(world, typeof handlers === "function" ? handlers(() => app) : handlers);
    return app.work(stop);
  });
}

test("events: the keys, a value of a later panel, a field the grant hides, a body that is none", async () => {
  const paid = { payment: 1, kind: "of_3_9", amount: { minor: 19900, currency: "RUB", exp: 2 }, method: "yookassa" };
  const keyed = (days: number, key: string): Step => ({
    expect: { method: "POST", path: "/api/v1/users/1042/extend", body: { days }, headers: { "Idempotency-Key": key } },
    reply: { body: { id: 1042, state: "of_3_9" } },
  });
  const steps = [
    poll("events", event(80, "payment.paid", 5), event(81, "payment.paid", paid), event(82, "user.of_3_9", null)),
    keyed(3, "evt:81:0"),
    step("POST", "/api/v1/addon/inbox/ack", { upto: 82 }, { body: { upto: 82 } }),
  ];
  const seen: unknown[] = [];
  const failure = await run(
    { name: "", steps, session: { ...lanes("control", "events"), grant: { rev: 7, scopes: [{ scope: "users:grant", objects: "event" }] } } },
    {
      events: {
        "payment.paid": async (e, ctx) => {
          const user = await ctx.api.users.extendUser(e.subject.user!, { days: 3 });
          await assert.rejects(ctx.api.users.extendUser(e.subject.user!, { days: 1 }, { key: "bonus" }), { name: "KeyError" });
          seen.push(e.data.kind, user?.name, user?.state);
        },
      },
    },
  );
  assert.equal(failure, undefined);
  assert.deepEqual(seen, ["of_3_9", undefined, "of_3_9"]);
});

test("outside of an item a name is the whole key, and a call without one has its own", async () => {
  const session = { grant: { rev: 7, scopes: [{ scope: "users:grant", objects: "event" }] } };
  const extended = (key: string): Step => ({ expect: { method: "POST", path: "/api/v1/users/7/extend", headers: { "Idempotency-Key": key } }, reply: { body: {} } });
  const steps = [extended("run:daily_2026_12_23"), extended("run:daily_2026_12_23"), extended("run:*")];
  await run({ name: "", session, steps }, {
    background: {
      once: async ({ api }) => {
        for (const options of [{ key: "daily_2026_12_23" }, { key: "daily_2026_12_23" }, {}]) await api.users.extendUser(7, { days: 1 }, options);
      },
    },
  });
});

test("what a handler has begun ends with it, and nothing of a handled item is kept", async (t) => {
  const COUNT = 20;
  const signals: AbortSignal[] = [];
  const listening = new Set<object>();
  const on = Pulse.prototype.on;
  t.mock.method(Pulse.prototype, "on", function (this: Pulse, listener: () => void) {
    const off = on.call(this, listener);
    listening.add(off);
    return () => {
      listening.delete(off);
      off();
    };
  });
  const steps = Array.from({ length: COUNT }, (_, i) => [poll("interactive", { ...control("check"), id: `it_${i}`, lease: `l_${i}` }), answer(`l_${i}`, { ok: true })]).flat();
  await run({ name: "", session: lanes("interactive"), steps }, { check: (ctx) => void signals.push(ctx.signal) });
  assert.deepEqual(signals.map((signal) => signal.aborted), Array.from({ length: COUNT }, () => true));
  assert.equal(listening.size, 0);
});

test("a change by the event alone has no answer, and no other operation may do without one", async () => {
  const grant = { rev: 7, scopes: [{ scope: "users:grant", objects: "event" }, { scope: "users:read", objects: "all" }] };
  const steps = [
    poll("events", event(81, "payment.paid", {})),
    step("POST", "/api/v1/users/1042/extend", { days: 3 }, { status: 204 }),
    step("GET", "/api/v1/users/1042", undefined, { status: 204 }),
    step("POST", "/api/v1/addon/inbox/ack", { upto: 81 }, { body: { upto: 81 } }),
  ];
  const seen: unknown[] = [];
  await run(
    { name: "", steps, session: { ...lanes("events"), grant } },
    {
      events: {
        "payment.paid": async (e, ctx) => {
          seen.push(await ctx.api.users.extendUser(e.subject.user!, { days: 3 }));
          await assert.rejects(ctx.api.users.getUser(e.subject.user!), /without a body/);
        },
      },
    },
  );
  assert.deepEqual(seen, [undefined]);
});

test("a field of the body with a scope of its own takes that scope alone", async () => {
  const session = { grant: { rev: 7, scopes: [{ scope: "users:moderate", objects: "all" }] } };
  await run({ name: "", session, steps: [step("PATCH", "/api/v1/users/7", { disabled: true }, { body: {} })] }, {
    background: {
      once: async ({ api }) => {
        await api.users.updateUser(7, { disabled: true });
        await assert.rejects(api.users.updateUser(7, { disabled: true, name: "a" }), { name: "ScopeError", message: /users:write/ });
      },
    },
  });
});

test("a handler that ignores its signal is answered for at the deadline", async () => {
  let aborted: unknown;
  const call = { id: "c", lease: "l_c", kind: "payment.check", deadline_ms: 10000, body: {} };
  const late = { ...answer("l_c", { ok: false, error: { code: "timeout", retry: true } }), at_ms: [9500, 9500] as [number, number] };
  await run({ name: "", session: lanes("payments"), steps: [poll("payments", call), late] }, {
    handle: {
      "payment.check": (_, ctx) => {
        ctx.signal.addEventListener("abort", () => (aborted = ctx.signal.reason));
        return new Promise(() => undefined);
      },
    },
  });
  assert.equal((aborted as DOMException).name, "TimeoutError");
});

test("a background task is told to stop, and what it has begun of an update it may finish", async () => {
  const value = step("GET", "/api/v1/addon/kv/later", undefined, { body: "value", headers: { etag: '"1"' } });
  let text: string | undefined;
  await run({ name: "", steps: [value] }, (app) => ({
    background: {
      updates: async (task) => {
        const ctx = await app().fromUpdate({ update_id: 1 });
        text = (await ctx.kv.get("later"))?.text();
        await new Promise((resolve) => task.signal.addEventListener("abort", resolve));
        await sleep(3000, ctx.signal);
        assert.equal(ctx.signal.aborted, false);
      },
    },
  }));
  assert.equal(text, "value");
});

test("an error of a background task stops the addon", async () => {
  const failure = await run({ name: "", steps: [poll("control")] }, {
    background: {
      done: () => undefined,
      updates: async (ctx) => {
        await sleep(100, ctx.signal);
        throw new Error("the bot is gone");
      },
    },
  });
  assert.match(String(failure), /updates: the bot is gone/);
});

test("a secret is not printed", async () => {
  const secret = "wss_4f1c";
  const steps = [
    step("GET", "/api/v1/addon/settings", undefined, { body: { values: {}, secrets: { partner_token: { set: true }, other: { set: false } } } }),
    poll("control", control("check")),
    step("GET", "/api/v1/addon/secrets/partner_token", undefined, { body: { value: secret } }),
    step("POST", "/api/v1/addon/secrets/partner_token/hmac", { data_base64: "YQ==", alg: "hmac-sha256" }, { body: { mac: "7c1e" } }),
    answer("l_1", { ok: true, result: { status: "ok" } }),
  ];
  await run({ name: "", steps }, {
    check: async ({ secrets }) => {
      const value = await secrets.value("partner_token");
      assert.equal(value.reveal(), secret);
      assert.equal(await secrets.sign("partner_token", "hmac-sha256", "a"), "7c1e");
      assert.deepEqual([secrets.isSet("partner_token"), secrets.isSet("other")], [true, false]);
      assert.deepEqual([`${value}`, JSON.stringify({ value }), inspect({ value })], ["***", '{"value":"***"}', "{ value: *** }"]);
    },
  });
});

test("the journal has no credentials", () => {
  const token = "7:mbt_secret";
  const lines: unknown[] = [];
  const write = (...line: unknown[]): void => void lines.push(...line);
  const log = redacting({ debug: write, info: write, warn: write, error: write }, { base: token });
  const cause = new Error("fetch failed", { cause: new Error(`http://10.7.0.17/bot${token}/getMe`) });
  log.info(`the token ${token}`, { cause, deep: { list: [token] }, bytes: new TextEncoder().encode(token), count: 3 });
  assert.doesNotMatch(inspect(lines, { depth: 9 }), /mbt_/);
  assert.equal((lines[1] as { count: number }).count, 3);
  // However deep it is: a journal of JSON writes all there is.
  let deep: object = { token };
  for (let i = 0; i < 20; i++) deep = { deep };
  log.info("deep", deep as Record<string, unknown>);
  assert.doesNotMatch(JSON.stringify(lines), /mbt_/);
});

test("what the author has mistaken is told before the panel is asked for anything", async () => {
  const { settings: _form, secrets: _secrets, ...bare } = REFERRALS;
  const none = (): undefined => undefined;
  const mistakes: [RegExp, Handlers][] = [
    [/evnet is no kind/, { handle: { evnet: none } as object }],
    [/answers stop itself/, { handle: { stop: none } as object }],
    [/check has two handlers/, { check: none, handle: { check: none } }],
    [/has no settings/, { settings: { check: none } }],
    [/no contributes.ui/, { pageRpc: () => new Response() }],
    [/user.created, and contributes.events.subscribe/, { events: { "user.created": none } }],
  ];
  for (const [want, handlers] of mistakes) {
    const app = new App(bare, handlers, { panel: "panel.invalid", logger: console }, () => Promise.reject(new Error("the panel is asked")));
    const never = new AbortController().signal;
    await assert.rejects(app.work(never), want);
    await assert.rejects(app.work(never), /runs once/);
  }
});

test("run gives 1 and the reason on stderr, and an import starts nothing", async (t) => {
  const written: string[] = [];
  t.mock.method(process.stderr, "write", (line: string) => written.push(line) > 0);
  const addon = defineAddon(REFERRALS, {}, { panel: "127.0.0.1:1", bootstrapFile: "no-such-file" });
  assert.deepEqual(written, []);
  const code = await addon.run();
  t.mock.restoreAll();
  assert.equal(code, 1);
  assert.equal(process.exitCode, 1);
  process.exitCode = 0;
  assert.match(written.at(-1)!, /^mikan: bootstrap_invalid: the bootstrap file no-such-file: ENOENT\n$/);
});

test("a rejection nobody waited for does not end the process", async (t) => {
  const steps = [poll("control", control("check")), answer("l_1", { ok: true })];
  // The runner of the tests has one of its own, which fails the test.
  const others = process.listeners("unhandledRejection");
  process.removeAllListeners("unhandledRejection");
  const failure = await play({ name: "", steps }, async (world, stop) => {
    const app = appOf(world, { check: () => void Promise.reject(new Error("forgotten")) });
    stop.addEventListener("abort", () => process.emit("SIGTERM"));
    t.mock.method(process.stderr, "write", () => true);
    assert.equal(await app.run(), 0);
  });
  t.mock.restoreAll();
  const left = process.listenerCount("unhandledRejection");
  for (const listener of others) process.on("unhandledRejection", listener);
  assert.equal(failure, undefined);
  assert.equal(left, 0);
});

test("the bot's address and token", (t) => {
  const logged: string[] = [];
  const log = (message: string): void => void logged.push(message);
  const dir = mkdtempSync(join(tmpdir(), "mikan-sdk-test-"));
  t.after(() => {
    delete process.env["MIKAN_BOT_API"];
    rmSync(dir, { recursive: true });
  });
  const addon = defineAddon(REFERRALS, {}, { panel: "10.7.0.17:2000", bootstrapFile: join(dir, "bootstrap"), logger: { debug: log, info: log, warn: log, error: log } });
  assert.equal(addon.botApi(), undefined);
  assert.match(logged[0]!, /has no bot/);
  writeFileSync(join(dir, "bot_token"), "7:mbt_test\n");
  assert.deepEqual(addon.botApi(), { base: "http://10.7.0.17:2000", token: "7:mbt_test" });
  process.env["MIKAN_BOT_API"] = "http://10.7.0.18:1/";
  assert.equal(addon.botApi()?.base, "http://10.7.0.18:1");
  return assert.rejects(addon.fromUpdate({ update_id: 1 }), /does not run yet/);
});

test("a secret that is the whole address, and answers fetch itself would not take", async () => {
  const fetched = (url: string, body: object): Step => step("POST", "/api/v1/addon/net/fetch", { method: "POST", url, secrets: ["webhook"] }, { body });
  const steps = [
    fetched("", { status: 204, headers: {} }),
    fetched("?wait=true", { status: 200, headers: { "Content-Disposition": ["отчёт.csv"], "Foo Bar": ["1"] }, body: "ok" }),
    fetched("https://hooks.acme.dev/", { status: 999, body: "{}" }),
  ];
  await run({ name: "", steps }, {
    background: {
      once: async ({ secrets }) => {
        const post = { method: "POST", secrets: ["webhook"] };
        assert.equal((await secrets.fetch("", post)).status, 204);
        const named = await secrets.fetch("?wait=true", post);
        assert.equal(Buffer.from(named.headers.get("content-disposition")!, "latin1").toString(), "отчёт.csv");
        assert.equal(await named.text(), "ok");
        const unusual = await secrets.fetch("https://hooks.acme.dev", post);
        assert.deepEqual([unusual.status, unusual.ok, await unusual.json()], [999, false, {}]);
      },
    },
  });
});

test("all and batch give the values as they were written", async () => {
  const values = ["1234567890123456789", "1.10", '{"2":[1.0,"a\\\\\\"]},"],"1":{}}', "null", '""', "[]"];
  const written = (list: string, more: string): Reply => ({
    headers: { "content-type": "application/json" },
    body: `{"${list}": [${values.map((value, i) => `{"key":"k${i}","status":200,"version":1,"value": ${value}}`).join(", ")}]${more}}`,
  });
  const steps = [step("GET", "/api/v1/addon/kv?limit=1000", undefined, written("items", ',"next_cursor":null')), step("POST", "/api/v1/addon/kv-batch", undefined, written("results", ""))];
  await run({ name: "", steps }, {
    background: {
      once: async ({ kv }) => {
        const all: string[] = [];
        for await (const entry of kv.all()) all.push(entry.text());
        assert.deepEqual(all, values);
        const got = await kv.batch(values.map((_, i) => ({ op: "get", key: `k${i}` })));
        assert.deepEqual(got.map(({ entry }) => entry?.text()), values);
      },
    },
  });
});
