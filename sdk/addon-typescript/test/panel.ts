import { writeFileSync } from "node:fs";
import { isDeepStrictEqual } from "node:util";
import { PENDING_POLLS_MAX } from "../src/gen/contract.ts";
import type { WireAnswer, WireRequest } from "../src/http.ts";
import { now, Pulse, sleep } from "../src/time.ts";
import type { Case, Expect, Reply, Step } from "./scenario.ts";

const SESSION = "/api/v1/addon/session";
const POLL = "/api/v1/addon/inbox/poll";
const STATUS = "/api/v1/addon/status";
/** Asked by an SDK before the first handler, whatever the case is about. */
const SETTINGS = "/api/v1/addon/settings";

interface Asked {
  readonly method: string;
  readonly path: string;
  readonly headers: Headers;
  readonly text: string;
  readonly body: unknown;
}

/**
 * The panel of a case, as the network of the SDK. What no step takes it answers as a panel with
 * nothing to say; any other request fails the case (testdata/addons-v3/sdk/README.md).
 */
export class Panel {
  readonly failures: string[] = [];
  readonly #case: Case;
  readonly #bootstrap: string;
  readonly #began = now();
  /** How many requests each step has taken. */
  readonly #served: number[];
  /** The ids of the steps served whole. */
  readonly #ids = new Set<string>();
  readonly #moved = new Pulse();
  #pending = 0;
  #sessions = 0;
  #rotated = 0;
  /** A step that revokes is served. */
  #revoked = false;

  /** bootstrap is the file the SDK reads its bootstrap from. */
  constructor(c: Case, bootstrap: string) {
    this.#case = c;
    this.#bootstrap = bootstrap;
    this.#served = c.steps.map(() => 0);
    this.#rotate();
  }

  #rotate(): void {
    writeFileSync(this.#bootstrap, `mab_test_${++this.#rotated}\n`);
  }

  /** Resolves once every step is served. */
  async done(signal: AbortSignal): Promise<void> {
    while (this.#left().length > 0) await this.#moved.wait(signal);
  }

  #left(): string[] {
    return this.#case.steps.flatMap((s, i) => (this.#served[i]! < (s.times ?? 1) ? [`step ${i + 1} ${s.expect.method} ${s.expect.path}`] : []));
  }

  /** What went otherwise than the case says. */
  verdict(): string[] {
    const { sessions } = this.#case.want ?? {};
    return [
      ...this.failures,
      ...this.#left().map((step) => `never asked: ${step}`),
      ...(sessions && sessions !== this.#sessions ? [`${this.#sessions} handshakes, want ${sessions}`] : []),
    ];
  }

  readonly network = async (request: WireRequest): Promise<WireAnswer> => {
    request.signal.throwIfAborted();
    const text = new TextDecoder().decode(request.body);
    const reply = await this.#answer({ method: request.method, path: request.path, headers: new Headers(request.headers), text, body: parsed(text) }, request.signal);
    if (reply.broken) throw Object.assign(new Error("other side closed 10.77.0.1:9443"), { code: "UND_ERR_SOCKET" });
    const headers = new Headers(typeof reply.body === "object" ? { "content-type": "application/json" } : {});
    for (const [name, value] of Object.entries(reply.headers ?? {})) headers.set(name, value);
    const body = reply.body === undefined ? "" : typeof reply.body === "string" ? reply.body : JSON.stringify(reply.body);
    return { status: reply.status || 200, headers, body: new TextEncoder().encode(body) };
  };

  async #answer(asked: Asked, signal: AbortSignal): Promise<Reply> {
    if (this.#revoked) return { status: 401, body: { status: 401, detail: "unauthorized" } };
    if (asked.path === SESSION) this.#sessions++;
    if (asked.path === POLL) return this.#poll(asked, signal);
    const i = this.#match(asked);
    if (i >= 0) return this.#serve(i, asked, signal);
    if (asked.path === SESSION) return this.#session({});
    if (asked.path === STATUS && includes(asked.body, { status: "ok" })) return { status: 204 };
    if (asked.path === SETTINGS) return { body: { values: {}, secrets: {}, rev: 0, verified: "unchecked" } };
    this.failures.push(`unexpected ${asked.method} ${asked.path} ${JSON.stringify([...asked.headers])} ${asked.text}`);
    return { status: 418 };
  }

  /** Holds a poll until a step has something for it or its wait is over. */
  async #poll(asked: Asked, signal: AbortSignal): Promise<Reply> {
    if (++this.#pending > PENDING_POLLS_MAX) this.failures.push("more polls wait than the panel lets");
    try {
      const over = now() + (asked.body as { wait_ms: number }).wait_ms;
      for (;;) {
        const i = this.#match(asked);
        const step = this.#case.steps[i];
        const early = step?.at_ms ? this.#began + step.at_ms[0] - now() : 0;
        if (step && early <= 0 && (!step.after || this.#ids.has(step.after))) return await this.#serve(i, asked, signal);
        if (now() >= over) return { body: { items: [] } };
        await this.#moved.wait(signal, Math.min(over - now(), early > 0 ? early : Infinity));
      }
    } finally {
      this.#pending--;
    }
  }

  /** The first step not served yet that asked is, -1 for none. */
  #match(asked: Asked): number {
    return this.#case.steps.findIndex((s, i) => this.#served[i]! < (s.times ?? 1) && fits(s.expect, asked));
  }

  async #serve(i: number, asked: Asked, signal: AbortSignal): Promise<Reply> {
    const step = this.#case.steps[i] as Step;
    // Taken before anything else happens: two polls that wait at once must not both get it.
    const count = ++this.#served[i]!;
    const at = now() - this.#began;
    if (step.after && !this.#ids.has(step.after)) this.failures.push(`step ${i + 1} came before ${step.after}`);
    if (step.at_ms && (at < step.at_ms[0] || at > step.at_ms[1])) this.failures.push(`step ${i + 1} came at ${at}, want ${step.at_ms.join("-")} ms`);
    if (step.after_ms) await sleep(step.after_ms, signal);
    if (step.rotate) this.#rotate();
    if (step.revokes) this.#revoked = true;
    if (step.id && count === (step.times ?? 1)) this.#ids.add(step.id);
    this.#moved.fire();
    const reply = step.reply ?? {};
    return asked.path === SESSION && !reply.status && !reply.broken ? this.#session(reply) : reply;
  }

  /** The usual answer to a handshake with the case's own fields over it and those of the step over both. */
  #session(reply: Reply): Reply {
    const usual = {
      token: `mat_test_${this.#sessions}`,
      expires_in: 900,
      addon_api: "3.0",
      addon: { iid: "referrals", ref: "acme/referrals", version: "1.4.0", epoch: 7 },
      features: ["inbox.batch"],
      grant: { rev: 7, state: "active", scopes: [], contacts: { window_days: 180 }, denied_optional: [], inactive: [] },
      limits: { rps: 20, mutations: 5 },
      inbox: { lanes: ["control"], max_wait_ms: 25000 },
      deprecations: [],
    };
    return { body: { ...usual, ...this.#case.session, ...(reply.body as object | undefined) } };
  }
}

function parsed(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return undefined; // an archive is no JSON
  }
}

/** Tells whether asked has all that expect says: a header of null must be absent, and one that ends with * is a prefix. */
export function fits(expect: Expect, asked: Asked): boolean {
  if (expect.method !== asked.method || expect.path !== asked.path) return false;
  for (const [name, want] of Object.entries(expect.headers ?? {})) {
    const got = asked.headers.get(name);
    if (want === null ? got !== null : want.endsWith("*") ? !got?.startsWith(want.slice(0, -1)) : got !== want) return false;
  }
  if (typeof expect.body === "string") return expect.body === asked.text;
  return expect.body === undefined || expect.body === null || includes(asked.body, expect.body);
}

/** Tells whether got has everything of want: the fields of objects, lists and values as they are. */
function includes(got: unknown, want: unknown): boolean {
  if (typeof want !== "object" || want === null || Array.isArray(want)) return isDeepStrictEqual(got, want);
  if (typeof got !== "object" || got === null) return false;
  return Object.entries(want).every(([name, value]) => name in got && includes((got as Record<string, unknown>)[name], value));
}
