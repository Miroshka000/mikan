import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { dirname, join, posix } from "node:path";
import { ApiError, FatalError, NoAnswerError, passes } from "./error.ts";
import { ADDON_API_VERSIONS, PANEL_FEATURES, POLL_WAIT_MAX_MS } from "./gen/contract.ts";
import { parseObject, send, type Network } from "./http.ts";
import type { Limits } from "./limiter.ts";
import type { Logger } from "./log.ts";
import { Secret } from "./secret.ts";
import { Backoff, now, Pulse, Scope, sleep } from "./time.ts";
import type { Credentials } from "./transport.ts";

/** Where the host puts the files of an installation into its container. */
const HOST_DIR = "/run/mikan";
const HANDSHAKE_TIMEOUT_MS = 15_000;
/** The panel's limit; one more gets 429. */
const HANDSHAKES_PER_MINUTE = 6;
/** The least between a session and the next handshake. */
const HANDSHAKE_GAP_MS = 10_000;
/** The host waits a minute for the first handshake of a container, so the pause while the panel is down is short. */
const HANDSHAKE_PAUSE_MAX_MS = 10_000;
/** How long a call waits for a new token before it gives up. */
const RENEW_WAIT_MS = 30_000;
const TOKEN_LIFE_MAX_S = 24 * 3600;
/**
 * The pauses after bootstrap_invalid. The panel reads what the host started a moment later than the
 * container runs, so the first refusals mean nothing yet.
 */
const LATE_BOOTSTRAP_MS = [1000, 3000, 6000, 10_000, 15_000];
/** The refusals nothing but the admin or the author lifts. */
const FINAL = new Set(["not_approved", "grant_suspended", "grant_digest", "api_unsupported", "protocol_removed", "wrong_listener"]);

/** One approved scope with the admin's choice for it. */
interface GrantedScope {
  readonly scope: string;
  readonly objects?: string;
}

/** What the last handshake said of the installation. */
export interface State {
  /** The newest minor both sides speak. */
  readonly addonApi: string;
  readonly epoch: number;
  readonly features: readonly string[];
  readonly grantRev: number;
  readonly scopes: readonly GrantedScope[];
  /** The scopes the panel took and did not turn on. */
  readonly inactive: readonly string[];
  readonly limits: Limits;
  readonly lanes: readonly string[];
  readonly maxWaitMs: number;
  /** The panel asks for the bundle of the pages. */
  readonly wantsBundle: boolean;
}

/** What the addon says of itself in the handshake, and where its bootstrap is. */
export interface SessionConfig {
  readonly sdk: string;
  readonly ref: string;
  readonly version: string;
  /** contributes.ui.bundle, absent without pages. */
  readonly uiBundle?: string | undefined;
  readonly bootstrapFile: string;
  readonly log: Logger;
}

/** The file with the bootstrap: the host's, or the one a process outside a container has from mikan addon credentials. */
export const defaultBootstrapFile = (): string => process.env["MIKAN_BOOTSTRAP_FILE"] || `${HOST_DIR}/bootstrap`;

/** Tells whether file is the host's, and so the process a container, which Docker starts again when it exits by itself. */
export const isContained = (file: string): boolean => posix.dirname(file.replaceAll("\\", "/")) === HOST_DIR;

/** What this package says of itself in the handshake, such as ts/1.0.0. An addon bundled into one file does not know. */
export function sdkVersion(): string {
  try {
    const own = createRequire(import.meta.url)("../package.json") as { name?: string; version?: string };
    if (own.name === "@getmikan/addon-sdk") return `ts/${own.version}`;
  } catch {
    // Bundled: there is no such file beside the program.
  }
  return "ts/devel";
}

/** The one word in file that fits pattern. The errors name the file and never what is in it. */
export function readCredential(file: string, what: string, pattern: RegExp): Secret {
  let text: string;
  try {
    text = readFileSync(file, "utf8").trim();
  } catch (err) {
    throw new Error(`the ${what} file ${file}: ${(err as NodeJS.ErrnoException).code ?? "it cannot be read"}`);
  }
  if (!pattern.test(text)) throw new Error(`the ${what} file ${file} has no ${what} in it`);
  return new Secret(text);
}

/** The token of the bot's holder, which the host writes beside the bootstrap; MIKAN_BOT_TOKEN_FILE names another place. */
export function readBotToken(bootstrapFile: string): Secret {
  const file = process.env["MIKAN_BOT_TOKEN_FILE"] || join(dirname(bootstrapFile), "bot_token");
  return readCredential(file, "bot token", /^\S*:mbt_\S+$/);
}

/** The session of the addon with the panel. It works while run does. */
export class Session implements Credentials {
  readonly #network: Network;
  readonly #config: SessionConfig;
  readonly #log: Logger;
  /** Each session, and the end of them. */
  readonly news = new Pulse();
  #state: State | undefined;
  #fatal: FatalError | undefined;
  #token: Secret | undefined;
  #renewAt = 0;
  #notBefore = 0;
  /** When the handshakes went that the panel may have counted in the last minute. */
  #sent: number[] = [];
  /** The token somebody asked to replace. */
  #stale: Secret | undefined;
  readonly #asked = new Pulse();
  readonly #warned = new Set<string>();

  constructor(network: Network, config: SessionConfig) {
    this.#network = network;
    this.#config = config;
    this.#log = config.log;
  }

  /** Keeps the session until scope ends or the panel refuses it for good, with a FatalError then. */
  async run(scope: Scope): Promise<never> {
    for (;;) {
      await this.#connect(scope);
      while (now() < this.#renewAt && this.#stale !== this.#token) {
        this.#throwIfOver();
        await this.#asked.wait(scope.signal, this.#renewAt - now());
      }
      this.#throwIfOver();
    }
  }

  /** What the last handshake said, undefined before the first. */
  get state(): State | undefined {
    return this.#state;
  }

  /** Why the session ended for good. */
  get fatal(): FatalError | undefined {
    return this.#fatal;
  }

  get limits(): Limits {
    return this.#state?.limits ?? { rps: 0, mutations: 0 };
  }

  async token(scope: Scope): Promise<Secret> {
    for (;;) {
      this.#throwIfOver();
      if (this.#token !== undefined) return this.#token;
      await this.#next(scope);
    }
  }

  /**
   * Whoever comes with a token that is not in force any more has the next one already: two sessions
   * in a row put out a token under a waiting poll.
   */
  async renew(scope: Scope, used: Secret): Promise<void> {
    this.#throwIfOver();
    if (used !== this.#token) return;
    this.#stale = used;
    this.#asked.fire();
    await this.#next(scope);
  }

  refused(refusal: ApiError): void {
    if (FINAL.has(refusal.code)) this.#end(fatalOf(refusal));
  }

  /** Has the grant of revision rev or a later one in state. The first handshake may have begun before the change. */
  async refresh(scope: Scope, rev: number): Promise<void> {
    for (let tries = 0; tries < 2 && !(this.#state && this.#state.grantRev >= rev); tries++) {
      await this.renew(scope, await this.token(scope));
    }
  }

  #throwIfOver(): void {
    if (this.#fatal !== undefined) throw this.#fatal;
  }

  /** Waits for the next session, but not for a panel that is gone. */
  async #next(scope: Scope): Promise<void> {
    const [state, until] = [this.#state, now() + RENEW_WAIT_MS];
    while (this.#state === state) {
      this.#throwIfOver();
      if (now() >= until) throw new NoAnswerError("no session with the panel", true);
      await this.news.wait(scope.signal, until - now());
    }
  }

  #end(fatal: FatalError): FatalError {
    if (this.#fatal === undefined) {
      this.#fatal = fatal;
      this.#asked.fire();
      this.news.fire();
    }
    return this.#fatal;
  }

  /** Makes handshakes until one succeeds, for as long as the panel is silent or the refusal may pass. */
  async #connect(scope: Scope): Promise<void> {
    const refusals = new Refusals();
    for (;;) {
      await this.#pace(scope);
      let pause: number;
      try {
        this.#accept(await this.#handshake(scope));
        return;
      } catch (err) {
        scope.signal.throwIfAborted();
        try {
          pause = refusals.after(err);
        } catch (final) {
          throw final instanceof FatalError ? this.#end(final) : final;
        }
        this.#log.warn("the handshake failed", { reason: err, again_in_ms: pause });
      }
      await sleep(pause, scope.signal);
    }
  }

  /** Waits until the panel takes one more handshake: not sooner than the gap after a session, nor the seventh of a minute. */
  async #pace(scope: Scope): Promise<void> {
    this.#sent = this.#sent.slice(-HANDSHAKES_PER_MINUTE);
    const room = this.#sent.length < HANDSHAKES_PER_MINUTE ? 0 : this.#sent[0]! + 60_000;
    await sleep(Math.max(this.#notBefore, room) - now(), scope.signal);
  }

  /**
   * One handshake with the bootstrap as the file has it now: mikan addon rotate writes another one
   * into the file of a running process. An addon that never had one is started wrong; under a
   * running one the file is being written anew.
   */
  async #handshake(scope: Scope): Promise<Record<string, unknown>> {
    const { sdk, ref, version, uiBundle, bootstrapFile } = this.#config;
    let bootstrap: Secret;
    try {
      bootstrap = readCredential(bootstrapFile, "bootstrap", /^mab_\S+$/);
    } catch (err) {
      throw this.#state ? err : new FatalError("bootstrap_invalid", (err as Error).message);
    }
    const body = Buffer.from(JSON.stringify({ sdk, addon_api: ADDON_API_VERSIONS, ref, version, ui_bundle: uiBundle, features: PANEL_FEATURES }));
    const call = { op: "create-addon-session", method: "POST", path: "/api/v1/addon/session", body, contentType: "application/json", timeoutMs: HANDSHAKE_TIMEOUT_MS };
    let sent = true;
    try {
      const answer = parseObject((await send(this.#network, scope, call, "Bootstrap", bootstrap)).body);
      if (!answer["token"] || typeof answer["token"] !== "string" || !(Number(answer["expires_in"]) > 0)) {
        // Something between the addon and the panel answered.
        throw new Error("the answer to the handshake has no token in it");
      }
      return answer;
    } catch (err) {
      sent = !(err instanceof NoAnswerError && err.unsent);
      throw err;
    } finally {
      if (sent) this.#sent.push(now());
    }
  }

  /**
   * Takes the session of a handshake into use. The token before it lives on for the requests on
   * their way: the panel keeps two.
   */
  #accept(answer: Record<string, unknown>): void {
    this.#state = stateOf(answer);
    this.#token = new Secret(answer["token"] as string);
    const renewIn = (Math.min(Number(answer["expires_in"]), TOKEN_LIFE_MAX_S) * 1000 * 2) / 3;
    this.#renewAt = now() + renewIn;
    this.#notBefore = now() + Math.min(HANDSHAKE_GAP_MS, renewIn);
    const { epoch, grantRev, addonApi } = this.#state;
    this.#log.debug("session", { epoch, grant_rev: grantRev, addon_api: addonApi });
    for (const { what, sunset } of listOf(answer["deprecations"]) as { what?: string; sunset?: string }[]) {
      if (what === undefined || this.#warned.has(what)) continue;
      this.#warned.add(what);
      this.#log.warn("the addon uses what the panel is going to drop", { what, sunset });
    }
    this.news.fire();
  }
}

/** What one #connect has seen of failed handshakes. */
class Refusals {
  readonly #pauses = new Backoff(HANDSHAKE_PAUSE_MAX_MS);
  #early = 0;
  #stale = false;

  /** How long to wait before the next handshake; it throws the FatalError that there is none. */
  after(err: unknown): number {
    if (err instanceof FatalError) throw err;
    if (!(err instanceof ApiError)) return this.#pauses.next();
    if (FINAL.has(err.code)) throw fatalOf(err);
    if (err.code === "epoch_stale") {
      // mikan addon rotate writes the bootstrap of the new epoch into the same file.
      if (this.#stale) throw fatalOf(err);
      this.#stale = true;
      return LATE_BOOTSTRAP_MS[0]!;
    }
    if (passes(err.status, err.code)) return Math.max(this.#pauses.next(), err.retryAfterMs);
    const pause = LATE_BOOTSTRAP_MS[this.#early++];
    if (pause === undefined) throw fatalOf(err);
    return pause;
  }
}

const fatalOf = (refusal: ApiError): FatalError => new FatalError(refusal.code || `http_${refusal.status}`, refusal.hint);

const listOf = (value: unknown): unknown[] => (Array.isArray(value) ? value : []);
const objectOf = (value: unknown): Record<string, unknown> => (typeof value === "object" && value !== null ? (value as Record<string, unknown>) : {});

function stateOf(answer: Record<string, unknown>): State {
  const [grant, inbox, limits, pages] = [objectOf(answer["grant"]), objectOf(answer["inbox"]), objectOf(answer["limits"]), objectOf(answer["ui_bundle"])];
  const maxWaitMs = Number(inbox["max_wait_ms"]) || 0;
  return {
    addonApi: String(answer["addon_api"] ?? ""),
    epoch: Number(objectOf(answer["addon"])["epoch"]) || 0,
    features: listOf(answer["features"]) as string[],
    grantRev: Number(grant["rev"]) || 0,
    scopes: listOf(grant["scopes"]) as GrantedScope[],
    inactive: (listOf(grant["inactive"]) as { scope?: string }[]).flatMap((i) => i.scope || []),
    limits: { rps: Number(limits["rps"]) || 0, mutations: Number(limits["mutations"]) || 0 },
    lanes: listOf(inbox["lanes"]) as string[],
    maxWaitMs: maxWaitMs > 0 ? Math.min(maxWaitMs, POLL_WAIT_MAX_MS) : POLL_WAIT_MAX_MS,
    wantsBundle: pages["have"] === false,
  };
}

/** Tells whether scope is approved and on. */
export const grants = (state: State, scope: string): boolean => state.scopes.some((s) => s.scope === scope) && !state.inactive.includes(scope);

/** Tells whether scope is approved with the selector event alone. */
export const grantsByEvent = (state: State, scope: string): boolean => state.scopes.some((s) => s.scope === scope && s.objects === "event");

/** Tells whether the panel has what came with the minor since. */
export function speaks(state: State, since: string): boolean {
  if (since === "") return true;
  const [major, minor] = since.split(".").map(Number);
  const [haveMajor, haveMinor] = state.addonApi.split(".").map(Number);
  return minor !== undefined && haveMinor !== undefined && major === haveMajor && minor <= haveMinor;
}
