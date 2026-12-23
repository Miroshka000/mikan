import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { App } from "../src/addon.ts";
import { ARCHIVE } from "../src/bundle.ts";
import { Client } from "../src/client.ts";
import type { Ctx } from "../src/context.ts";
import { ApiError, Failure, FatalError, KeyError, ScopeError, UnsupportedError } from "../src/error.ts";
import type { Handlers, Problem } from "../src/handlers.ts";
import { ConflictError, type BatchOp, type WriteConditions } from "../src/kv.ts";
import type { Manifest } from "../src/manifest.ts";
import { redacting } from "../src/log.ts";
import { Runner, type Handler } from "../src/runner.ts";
import { Session } from "../src/session.ts";
import { sleep } from "../src/time.ts";
import { Transport } from "../src/transport.ts";
import { fits } from "./panel.ts";
import { play, type World } from "./play.ts";
import { readCases, readManifest, type Action, type ApiCall, type Case, type KvUse, type Use } from "./scenario.ts";

/** The scenario of the handshake was written with the Go SDK, whose name it wants. */
const SDK = "go/1.0.0";
const PAGES = "the archive of the pages";

for (const [name, c] of readCases()) {
  test(name, async () => {
    const author = new Author(c);
    const failure = await play(c, (world, stop) => (c.manifest ? wholeAddon(c, author, world).work(stop) : runtimeAlone(c, author, world).run(stop)));
    if (failure !== undefined && !(failure instanceof FatalError)) throw failure;
    assert.equal(failure?.code ?? "", c.want?.exit ?? "");
    assert.deepEqual(author.mistakes, []);
    for (const [kind, want] of Object.entries(c.want?.handled ?? {})) assert.equal(author.handled.get(kind) ?? 0, want, `${kind} is handled`);
  });
}

/** The addon of a case without a manifest: the runtime with plain handlers. */
function runtimeAlone(c: Case, author: Author, { panel, bootstrap, logger }: World): Runner {
  const log = redacting(logger);
  const bundle = c.bundle === undefined ? undefined : { sha256: "sha256:test", data: new TextEncoder().encode(c.bundle) };
  const session = new Session(panel.network, { sdk: SDK, ref: "acme/referrals", version: "1.4.0", uiBundle: bundle?.sha256, bootstrapFile: bootstrap, log });
  const transport = new Transport(panel.network, session);
  const client = new Client(transport, session, log);
  const handler: Handler = (work, item) => author.act(item.kind, work.scope.signal, (call) => client.json(work, call));
  return new Runner(session, transport, new Map(Object.keys(c.handlers ?? {}).map((kind) => [kind, handler])), { log, bundle, contained: !c.external });
}

/** The addon of a case with a manifest: each handler is given by the SDK's own means for its kind. */
function wholeAddon(c: Case, author: Author, { panel, bootstrap, dir, logger }: World): App<Record<string, unknown>> {
  const manifest = readManifest();
  const contributes = manifest["contributes"] as { ui?: { bundle: string } };
  if (c.handlers?.["ui.rpc"]) contributes.ui!.bundle = `sha256:${createHash("sha256").update(PAGES).digest("hex")}`;
  else delete contributes.ui;
  Object.assign(manifest, c.manifest);
  writeFileSync(join(dir, ARCHIVE), PAGES);
  const app: App<Record<string, unknown>> = new App(manifest as unknown as Manifest, author.handlers(() => app), { panel: "panel.invalid", bootstrapFile: bootstrap, logger }, panel.network, [dir]);
  return app;
}

type Call = (call: { op: ApiCall["op"] & { since: string }; body?: unknown; key?: string }) => Promise<unknown>;

/** The handlers of a case. */
class Author {
  readonly handled = new Map<string, number>();
  readonly mistakes: string[] = [];
  readonly #case: Case;

  constructor(c: Case) {
    this.#case = c;
  }

  handlers(app: () => App<Record<string, unknown>>): Handlers {
    const act = (kind: string) => (ctx: Ctx) => this.#use(kind, ctx);
    const given: Record<string, Handlers> = {
      configure: { settings: { check: (_, ctx) => this.#problems("configure", ctx) } },
      "settings.changed": { settings: { changed: act("settings.changed") } },
      check: {
        check: async (ctx) => {
          const problems = await this.#problems("check", ctx);
          const { status } = this.#last("check");
          return { ...(status && { status }), problems };
        },
      },
      "lifecycle.migrate": {
        migrate: async (from, ctx) => {
          const migrated = this.#use("lifecycle.migrate", ctx);
          this.#same("the version before", from, this.#last("lifecycle.migrate").from ?? from);
          await migrated;
        },
      },
      "grant.changed": { grantChanged: act("grant.changed") },
      "bot.notice": { notice: (_, ctx) => this.#use("bot.notice", ctx) },
      "ui.rpc": { pageRpc: (request, ctx) => this.#serve(request, ctx) },
      update: {
        background: {
          update: async () => {
            for (const update of this.#case.updates ?? []) await this.#use("update", await app().fromUpdate(update));
          },
        },
      },
    };
    const all = Object.keys(this.#case.handlers ?? {}).map((kind): Handlers => given[kind] ?? { handle: { [kind]: (_: unknown, ctx: Ctx) => this.#use(kind, ctx) } });
    return Object.assign({}, ...all, { settings: Object.assign({}, ...all.map((h) => h.settings)) as object }) as Handlers;
  }

  /** The action the handler of kind did last. */
  #last(kind: string): Action {
    const actions = this.#case.handlers![kind]!;
    return actions[Math.min(this.handled.get(kind)!, actions.length) - 1]!;
  }

  #same(what: string, got: unknown, want: unknown): void {
    if (got !== want) this.mistakes.push(`${what} is ${String(got)}, want ${String(want)}`);
  }

  async act(kind: string, signal: AbortSignal, call: Call, uses?: (uses: Use[]) => Promise<void>): Promise<unknown> {
    this.handled.set(kind, (this.handled.get(kind) ?? 0) + 1);
    const action = this.#last(kind);
    await uses?.(action.do ?? []);
    for (const { op, body, key, times = 1, error } of action.calls ?? []) {
      const { scope, since = "", ...rest } = op;
      for (let i = 0; i < times; i++) {
        await this.#expected(op.id, error, call({ op: { ...rest, since, ...(scope && { scope }) }, body, ...(key !== undefined && { key }) }));
      }
    }
    await sleep(action.sleep_ms ?? 0, signal);
    if (action.panic) throw new TypeError("the proxy http://mbt_test@10.0.0.1");
    if (action.fail) throw new Error("the partner does not answer: mat_test_1");
    if (action.error) throw new Failure(action.error.code, { retry: action.error.retry ?? false, cause: new Error("the author's reason") });
    return action.result;
  }

  #use(kind: string, ctx: Ctx): Promise<unknown> {
    return this.act(kind, ctx.signal, (call) => ctx.call(call), async (uses) => {
      for (const use of uses) await this.#useOne(ctx, use);
    });
  }

  async #problems(kind: string, ctx: Ctx): Promise<Problem[]> {
    await this.#use(kind, ctx);
    return this.#last(kind).problems ?? [];
  }

  /** The application behind the pages. */
  async #serve(request: Request, ctx: Ctx): Promise<Response> {
    assert.deepEqual(ctx.caller, { page: "stats", adminRef: "adm_1", role: "owner", lang: "ru" });
    await this.#use("ui.rpc", ctx);
    const { want, status, headers, body } = this.#last("ui.rpc").http!;
    const { pathname, search } = new URL(request.url);
    const text = await request.text();
    if (want && !fits(want, { method: request.method, path: pathname + search, headers: request.headers, text, body: text && (JSON.parse(text) as unknown) })) {
      this.mistakes.push(`the application got ${request.method} ${pathname}${search} ${JSON.stringify([...request.headers])} ${text}`);
    }
    if (body === undefined) return new Response(null, { status, headers: headers ?? {} });
    return typeof body === "string" ? new Response(body, { status, headers: headers ?? {} }) : Response.json(body, { status, headers: headers ?? {} });
  }

  /** What done resolves with, undefined for the error the case wants. */
  async #expected<T>(what: string, want: string | undefined, done: Promise<T>): Promise<T | undefined> {
    if (!want) return done;
    const got = await done.then(() => "none", codeOf);
    this.#same(`the error of ${what}`, got, want);
    return undefined;
  }

  async #useOne(ctx: Ctx, use: Use): Promise<void> {
    for (const [name, want] of Object.entries(use.settings ?? {})) this.#same(`the setting ${name}`, ctx.settings[name] ?? null, want);
    for (const [asked, want] of Object.entries(use.can ?? {})) {
      const [scope, ...objects] = asked.split(" ");
      this.#same(`can(${asked})`, ctx.can(scope!, ...objects), want);
    }
    if (use.degraded) ctx.degraded(use.degraded.code, use.degraded.message ?? {});
    if (use.recovered) ctx.recovered(use.recovered);
    if (use.subject !== undefined) {
      this.#same("the subject", ctx.subject?.account ?? "", use.subject);
      this.#same("the linked subscription", ctx.subject?.link?.user ?? 0, use.linked ?? 0);
    }
    if (use.fetch) {
      const { url, status, answer, ...init } = use.fetch;
      const response = await this.#expected("fetch", use.error, ctx.secrets.fetch(url, init));
      if (response) {
        this.#same("the host's status", response.status, status);
        this.#same("the host's answer", await response.text(), answer);
      }
    }
    if (use.verify) {
      const { secret, alg, data, mac, valid = false } = use.verify;
      this.#same(`the signature by ${alg}`, await ctx.secrets.verify(secret, alg, data, mac), valid);
    }
    if (use.kv) this.#same(`kv ${use.kv.op} ${use.kv.key}`, (await this.#expected(`kv ${use.kv.op}`, use.error, this.#store(ctx, use.kv))) ?? "", use.error ? "" : (use.kv.want ?? ""));
  }

  async #store({ kv }: Ctx, use: KvUse): Promise<string> {
    switch (use.op) {
      case "get": {
        const entry = await kv.get(use.key);
        if (entry === undefined) throw new NotFound();
        this.#same(`the version of ${use.key}`, entry.version, use.version);
        return entry.text();
      }
      case "put":
        await kv.put(use.key, use.value ?? "", conditions(use));
        return "";
      case "delete":
        await kv.delete(use.key, conditions(use));
        return "";
      case "incr":
        this.#same(`the count of ${use.key}`, await kv.incr(use.key, use.by), use.version);
        return "";
      case "list": {
        const got: string[] = [];
        for await (const entry of kv.all(use.key)) got.push(`${entry.key}=${entry.text()}`);
        return got.join(" ");
      }
      case "batch": {
        const ops = use.batch!.map((op): BatchOp => ({ op: op.op as "put", key: op.key, value: op.value && (JSON.parse(op.value) as unknown), ...conditions(op) }));
        const results = await kv.batch(ops.map((op) => (op.op === "get" ? { op: "get", key: op.key } : op)));
        return results.map(({ key, entry, error }) => (error ? `${key}:${codeOf(error)}` : entry ? `${key}=${entry.text()}` : key)).join(" ");
      }
    }
  }
}

class NotFound extends Error {}

const conditions = (use: KvUse): WriteConditions => ({
  ...(use.ttl_s && { ttl: use.ttl_s }),
  ...(use.if_absent && { ifAbsent: true }),
  ...(use.if_version && { ifVersion: use.if_version }),
});

function codeOf(err: unknown): string {
  if (err instanceof NotFound) return "not_found";
  if (err instanceof ConflictError) return "conflict";
  if (err instanceof ScopeError) return "scope";
  if (err instanceof UnsupportedError) return "unsupported";
  if (err instanceof KeyError) return "key";
  return err instanceof ApiError ? err.code : "broken";
}
