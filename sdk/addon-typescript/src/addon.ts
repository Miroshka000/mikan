import { dirname } from "node:path";
import { readBundle } from "./bundle.ts";
import { Client, type Work } from "./client.ts";
import { Ctx, type PageCaller, type Runtime, type Subject } from "./context.ts";
import { useProxy } from "./egress.ts";
import { ApiError, Failure, Unseen } from "./error.ts";
import { KINDS, type Kind } from "./gen/contract.ts";
import type { Gap, Notice } from "./gen/events.ts";
import type { Event, Handlers, Problem } from "./handlers.ts";
import { readBotApi, readUpdate, type BotApi, type TelegramUpdate } from "./holder.ts";
import { panelNetwork, type Network } from "./http.ts";
import type { Body, Item } from "./inbox.ts";
import { redacting, stderrLogger, type Logger } from "./log.ts";
import { hasForm, type Manifest } from "./manifest.ts";
import { callerOf, requestOf, resultOf } from "./page-rpc.ts";
import { Runner, type Handler } from "./runner.ts";
import { redact } from "./secret.ts";
import { defaultBootstrapFile, isContained, sdkVersion, Session } from "./session.ts";
import { SettingsStore, type Saved } from "./settings.ts";
import type { Text } from "./status.ts";
import { Backoff, sleep, type Scope } from "./time.ts";
import { Transport } from "./transport.ts";

/** Bounds the pause before a background task is started again without the settings. */
const TASK_PAUSE_MAX_MS = 30_000;

/** What the addon does otherwise than by the environment the host gives. */
export interface AddonOptions {
  /** The address of the panel for addons, host:port or a URL, instead of MIKAN_API. */
  readonly panel?: string;
  /** The file with the bootstrap instead of the host's. The token of the bot is beside it. */
  readonly bootstrapFile?: string;
  /** The journal, console for one, instead of lines on stderr. The credentials of the addon are cut out of what goes into it. */
  readonly logger?: Logger;
}

export interface Addon<S extends object = Record<string, unknown>> {
  /**
   * Works until the process gets SIGTERM or an interrupt, or the panel asks the addon to stop. It
   * takes no new work then, gives the handlers 8 seconds to finish and resolves with 0.
   *
   * It resolves with 1 when the addon cannot work: a mistake in it, a refusal of the panel only the
   * admin or the author can lift, or an error of a background task. The reason is on stderr then,
   * where the admin finds it. An addon runs once:
   *
   *     process.exit(await addon.run());
   */
  run(): Promise<number>;
  /** The Bot API for a framework, undefined when the addon is not the holder of the bot; the journal says what is missing. */
  botApi(): BotApi | undefined;
  /**
   * The context to handle an update of Telegram with, as the panel gave it by getUpdates or to a
   * framework. By its interaction the calls reach the subscriber's account; the keys of the changes
   * are made of update_id, so an update that is handled again changes nothing twice.
   *
   * subject is undefined for an update of a group, which the panel says nothing of. The context
   * lives on while the addon stops, for the time a handler has. Before run has a session it rejects.
   */
  fromUpdate(update: TelegramUpdate): Promise<Ctx<S>>;
}

/**
 * An addon by its manifest and its handlers. Nothing starts until run. S is the form of the settings:
 *
 *     import manifest from "./mikan.addon.json" with { type: "json" };
 *
 *     export const addon = defineAddon<{ bonus_days: number }>(manifest, {
 *       events: {
 *         "payment.paid": async (event, ctx) => {
 *           await ctx.api.users.extendUser(event.subject.user!, { days: ctx.settings.bonus_days ?? 7 });
 *         },
 *       },
 *     });
 */
export function defineAddon<S extends object = Record<string, unknown>>(manifest: Manifest, handlers: Handlers<S>, options: AddonOptions = {}): Addon<S> {
  return new App<S>(manifest, handlers, options);
}

/** Runs the author's handler of a kind; the context is of the item. */
type AuthorHandler<S extends object> = (ctx: Ctx<S>, item: Item) => unknown;

/** What there is once an addon has a session. */
interface Live {
  readonly handling: Scope;
  readonly runtime: Runtime;
  readonly settings: SettingsStore;
}

/** An Addon with its way to the panel, which the tests give. */
export class App<S extends object> implements Addon<S> {
  readonly #manifest: Manifest;
  readonly #handlers: Handlers<S>;
  readonly #panel: string;
  readonly #bootstrapFile: string;
  readonly #logger: Logger;
  readonly #log: Logger;
  readonly #network: Network | undefined;
  /** Where the archive of the pages is looked for. */
  readonly #dirs: readonly string[];
  #started = false;
  #live: Live | undefined;

  constructor(manifest: Manifest, handlers: Handlers<S>, options: AddonOptions, network?: Network, dirs = besideProgram()) {
    this.#manifest = manifest;
    this.#handlers = handlers;
    this.#panel = options.panel ?? process.env["MIKAN_API"] ?? "";
    this.#bootstrapFile = options.bootstrapFile ?? defaultBootstrapFile();
    this.#logger = options.logger ?? stderrLogger();
    this.#log = redacting(this.#logger);
    this.#network = network;
    this.#dirs = dirs;
  }

  async run(): Promise<number> {
    const stop = new AbortController();
    const onSignal = (): void => stop.abort();
    // A promise the author forgot to await must not end the work of every other handler.
    const onRejection = (reason: unknown): void => this.#log.error("a promise of the addon was rejected and nobody waited for it", { reason });
    process.on("SIGTERM", onSignal).on("SIGINT", onSignal).on("unhandledRejection", onRejection);
    try {
      await this.work(stop.signal);
      return 0;
    } catch (err) {
      process.stderr.write(`mikan: ${redact(err instanceof Error ? err.message : String(err))}\n`);
      process.exitCode = 1;
      return 1;
    } finally {
      process.off("SIGTERM", onSignal).off("SIGINT", onSignal).off("unhandledRejection", onRejection);
    }
  }

  /** Runs until stop, and rejects with why the addon cannot work. */
  async work(stop: AbortSignal): Promise<void> {
    if (this.#started) throw new Error("an addon runs once");
    this.#started = true;
    const manifest = this.#manifest;
    const mistakes = mistakesOf(manifest, this.#handlers as Handlers);
    if (mistakes.length > 0) throw new Error(mistakes.join("; "));
    const pages = manifest.contributes?.ui;
    const bundle = pages && (await readBundle(this.#dirs, pages.bundle));
    const contained = isContained(this.#bootstrapFile);
    const network = this.#network ?? panelNetwork(this.#panel);
    useProxy(manifest, contained, this.#log);
    const { ref, version } = manifest;
    const session = new Session(network, { sdk: sdkVersion(), ref, version, uiBundle: bundle?.sha256, bootstrapFile: this.#bootstrapFile, log: this.#log });
    const transport = new Transport(network, session);
    const client = new Client(transport, session, this.#log);
    const settings = new SettingsStore(client, hasForm(manifest));
    const live = (handling: Scope): Live => ({ handling, settings, runtime: { client, session, status: runner.status } });
    const runner: Runner = new Runner(session, transport, this.#byKind(settings, () => this.#live!), {
      log: this.#log,
      bundle,
      contained,
      started: (handling) => (this.#live = live(handling)),
      loops: Object.entries(this.#handlers.background ?? {}).map(([name, task]) => (scope: Scope) => this.#background(name, task, scope)),
    });
    await runner.run(stop);
  }

  botApi(): BotApi | undefined {
    try {
      return readBotApi(this.#panel, this.#bootstrapFile);
    } catch (err) {
      this.#log.error("the addon has no bot: the manifest asks for bot:holder and the admin chooses the holder", { reason: (err as Error).message });
      return undefined;
    }
  }

  async fromUpdate(update: TelegramUpdate): Promise<Ctx<S>> {
    const live = this.#live;
    if (live === undefined) throw new Error("fromUpdate: the addon does not run yet");
    const { keys, subject } = readUpdate(update);
    const work: Work = { scope: live.handling, keys };
    const saved = await live.settings.load(work);
    return this.#context(live, work, { update: update.update_id }, () => saved, { subject });
  }

  #context(live: Live, work: Work, fields: Record<string, unknown>, saved: () => Saved, about?: { subject?: Subject | undefined; caller?: PageCaller | undefined }): Ctx<S> {
    return new Ctx<S>(live.runtime, work, redacting(this.#logger, fields), saved, about);
  }

  /**
   * The handlers for the runner by the kind of the item. The change of the settings is always
   * taken, so that the handlers after it have the new ones.
   */
  #byKind(settings: SettingsStore, live: () => Live): Map<string, Handler> {
    const out = new Map<string, Handler>();
    for (const [kind, handler] of authorHandlers(this.#handlers)) {
      out.set(kind, async (work, item) => {
        if (kind === "settings.changed") settings.forget();
        let saved: Saved;
        try {
          saved = await settings.load(work);
        } catch (err) {
          throw new Unseen(NO_SETTINGS, triedAgain(err));
        }
        const ctx = this.#context(live(), work, { kind: item.kind, item: item.id }, () => saved, aboutOf(item));
        return handler(ctx, item);
      });
    }
    return out;
  }

  /**
   * One background task. It waits for the settings for as long as the panel does not give them:
   * nothing is wrong with the addon then.
   */
  async #background(name: string, task: (ctx: Ctx<S>) => unknown, scope: Scope): Promise<void> {
    const live = this.#live!;
    const work: Work = { scope, keys: undefined };
    const pauses = new Backoff(TASK_PAUSE_MAX_MS);
    for (;;) {
      try {
        await live.settings.load(work);
        break;
      } catch (err) {
        if (scope.aborted) return;
        this.#log.warn("a background task waits for the settings", { task: name, reason: err });
        await sleep(pauses.next(), scope.signal);
      }
    }
    try {
      await task(this.#context(live, work, { task: name }, () => live.settings.current));
    } catch (err) {
      if (!scope.aborted) this.#log.error("a background task failed", { task: name, reason: err });
      throw new Error(`${name}: ${err instanceof Error ? err.message : String(err)}`, { cause: err });
    }
  }
}

/** What the admin reads while the events wait for the settings. */
const NO_SETTINGS: Text = {
  ru: "Аддон не может прочитать свои настройки: события ждут, пока это не пройдёт",
  en: "The addon cannot read its settings: the events wait until it can",
};

/** The folder of the program and the working one. */
const besideProgram = (): string[] => [...(process.argv[1] ? [dirname(process.argv[1])] : []), process.cwd()];

/** Who an item is about: the subscriber of a notice in an interaction, the admin at a page. */
function aboutOf(item: Item): { subject?: Subject; caller?: PageCaller } {
  if (item.kind === "ui.rpc") return { caller: callerOf(item.ctx) };
  const { account, interaction } = item.body as Partial<Notice>;
  return item.kind === "bot.notice" && account !== undefined && interaction !== undefined ? { subject: { account } } : {};
}

/** Has the item come again after any error but a Failure, which says itself whether. */
const triedAgain = (err: unknown): Failure =>
  err instanceof Failure ? err : new Failure((err instanceof ApiError && err.code) || "failed", { retry: true, cause: err });

/** A body that is not of its kind would come the same again. The error does not quote it: the bodies are about people. */
const badItem = (): Failure => new Failure("bad_item", { cause: new Error("the item is not of its kind") });

function authorHandlers<S extends object>(handlers: Handlers<S>): Map<Kind, AuthorHandler<S>> {
  const { events, notice, gap, settings, check, grantChanged, migrate, pageRpc, handle } = handlers;
  const out = new Map<Kind, AuthorHandler<S>>(Object.entries(handle ?? {}).map(([kind, h]) => [kind as Kind, (ctx, item) => h(item, ctx)]));
  const nothing = async (done: unknown): Promise<object> => {
    await done;
    return {};
  };
  const retried = async (run: () => unknown): Promise<object> => {
    try {
      await run();
    } catch (err) {
      throw triedAgain(err);
    }
    return {};
  };
  if (events && Object.keys(events).length > 0) out.set("event", (ctx, item) => handleEvent(events, ctx, item.body));
  if (notice) out.set("bot.notice", (ctx, item) => notice(item.body as unknown as Notice, ctx));
  if (gap) out.set("gap", (ctx, item) => gap(item.body as unknown as Gap, ctx));
  if (grantChanged) out.set("grant.changed", (ctx) => retried(() => grantChanged(ctx)));
  if (pageRpc) out.set("ui.rpc", async (ctx, item) => resultOf(await pageRpc(requestOf(item, ctx.signal), ctx), ctx.signal));
  if (!out.has("settings.changed")) out.set("settings.changed", (ctx) => nothing(settings?.changed?.(ctx)));
  if (settings?.check) {
    const checkForm = settings.check;
    out.set("configure", async (ctx, item) => {
      const values = item.body["settings"];
      if (typeof values !== "object" || values === null) throw badItem();
      const problems = problemsOf(await checkForm(values as Partial<S>, ctx));
      return { ok: problems === undefined, problems };
    });
  }
  if (check) {
    out.set("check", async (ctx) => {
      const verdict = (await check(ctx)) || {};
      const problems = problemsOf(verdict.problems);
      return { status: verdict.status ?? (problems === undefined ? "ok" : "fail"), problems };
    });
  }
  if (migrate) {
    out.set("lifecycle.migrate", async (ctx, item) => {
      const { from } = item.body;
      if (typeof from !== "string") throw badItem();
      return retried(() => migrate(from, ctx));
    });
  }
  return out;
}

const problemsOf = (found: readonly Problem[] | undefined | void): object[] | undefined =>
  found && found.length > 0 ? found.map(({ field = "", code, message }) => ({ field, code, message })) : undefined;

/** Hands an event to the handler of its type. One without a handler is passed over. */
async function handleEvent<S extends object>(events: NonNullable<Handlers<S>["events"]>, ctx: Ctx<S>, body: Body): Promise<void> {
  const { type, data, subject } = body;
  if (typeof type !== "string") throw badItem();
  if (!Object.hasOwn(events, type)) return;
  if (typeof data !== "object" || data === null) throw badItem();
  const handler = events[type as keyof typeof events] as ((event: Event, ctx: Ctx<S>) => unknown) | undefined;
  await handler?.({ ...body, subject: subject ?? {} } as unknown as Event, ctx);
}

/** What the author has mistaken: handlers nothing would ever come to, and two of one kind. */
function mistakesOf(manifest: Manifest, handlers: Handlers): string[] {
  const { events = {}, notice, gap, settings, check, grantChanged, migrate, pageRpc, handle = {} } = handlers;
  const mistakes: string[] = [];
  if (typeof manifest.ref !== "string" || typeof manifest.version !== "string") mistakes.push("the manifest is none of an addon: it has no ref and version");
  if ((settings?.check || settings?.changed || check) && !hasForm(manifest)) mistakes.push("there is a handler of the settings, and the manifest has no settings");
  if ((pageRpc || "ui.rpc" in handle) && !manifest.contributes?.ui) mistakes.push("there is a handler of the pages' calls, and the manifest has no contributes.ui");
  for (const type of Object.keys(events)) {
    if (!manifest.contributes?.events?.subscribe?.includes(type)) mistakes.push(`there is a handler of ${type}, and contributes.events.subscribe of the manifest does not have it`);
  }
  const own: Record<string, unknown> = {
    event: Object.keys(events).length > 0,
    "bot.notice": notice,
    gap,
    configure: settings?.check,
    "settings.changed": settings?.changed,
    check,
    "grant.changed": grantChanged,
    "lifecycle.migrate": migrate,
    "ui.rpc": pageRpc,
  };
  for (const kind of Object.keys(handle)) {
    if (!Object.hasOwn(KINDS, kind)) mistakes.push(`handle: ${kind} is no kind of the queue`);
    else if (kind === "stop") mistakes.push("handle: the SDK answers stop itself: watch ctx.signal");
    else if (own[kind]) mistakes.push(`${kind} has two handlers`);
  }
  return mistakes;
}
