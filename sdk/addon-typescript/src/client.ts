import { KeyError, ScopeError, UnsupportedError } from "./error.ts";
import { OPERATIONS, type Call, type Caller, type Operation, type OperationId, type Raw } from "./gen/api.ts";
import type { WireAnswer } from "./http.ts";
import { Keys } from "./keys.ts";
import type { Logger } from "./log.ts";
import { grants, grantsByEvent, speaks, type Session } from "./session.ts";
import { Scope } from "./time.ts";
import type { PanelCall, Transport } from "./transport.ts";

/** What the calls of a handler end with, and the item it handles, undefined outside of one. */
export interface Work {
  readonly scope: Scope;
  readonly keys: Keys | undefined;
}

/** A call with headers of its operation alone, such as If-Match. */
export interface ClientCall extends Call {
  readonly headers?: Readonly<Record<string, string>>;
}

/** An operation of the runtime, which the areas of the API leave out. */
export const operation = (id: OperationId): Operation => OPERATIONS[id];

/** Calls the panel for an addon by the contract of each operation. */
export class Client {
  readonly #transport: Transport;
  readonly #session: Session;
  readonly #log: Logger;
  /** The deprecated operations in the journal already. */
  readonly #warned = new Set<string>();

  constructor(transport: Transport, session: Session, log: Logger) {
    this.#transport = transport;
    this.#session = session;
    this.#log = log;
  }

  /** What the areas of the API call by in a handler. */
  caller(work: Work): Caller {
    return {
      json: async <T>(call: Call) => jsonOf(call.op, await this.do(work, call)) as T,
      raw: async (call): Promise<Raw> => this.do(work, call),
      send: async (call) => void (await this.do(work, call)),
    };
  }

  /** The JSON of the answer to call. */
  async json(work: Work, call: ClientCall): Promise<Record<string, unknown>> {
    return jsonOf(call.op, await this.do(work, call)) as Record<string, unknown>;
  }

  /** The JSON of the answer to call as it is written, for what JSON.parse would change: 1.10 or a number of 19 digits. */
  async jsonText(work: Work, call: ClientCall): Promise<string> {
    const answer = await this.do(work, call);
    jsonOf(call.op, answer);
    return new TextDecoder().decode(answer.body);
  }

  /** Makes call. The number of its key is taken at once, in the order of the calls. */
  async do(work: Work, call: ClientCall): Promise<WireAnswer> {
    const { op } = call;
    const wire = wireOf(work.keys, call);
    const namesEvent = op.idempotency === true && call.key !== undefined && work.keys?.isEvent === true;
    const scope = call.signal === undefined ? work.scope : new Scope([work.scope, call.signal]);
    try {
      await this.#session.token(scope); // waits for the first session
      const state = this.#session.state!;
      if (!speaks(state, op.since)) throw new UnsupportedError(`${op.id}: the panel is older than the operation: it takes addon-api ${op.since}`);
      for (const needed of scopesOf(op, call.body)) {
        if (!grants(state, needed)) throw new ScopeError(`${op.id}: the grant does not have the scope ${needed}`);
        if (namesEvent && grantsByEvent(state, needed)) throw new KeyError(`${op.id}: the scope ${needed} is granted by the event, and its call takes no key`);
      }
      const answer = await this.#transport.do(scope, { ...wire, headers: { ...wire.headers, "mikan-api": state.addonApi } });
      this.#noteDeprecated(op, answer.headers);
      return answer;
    } finally {
      if (scope !== work.scope) scope.release();
    }
  }

  /** Tells the author once that an operation he calls is going to go. */
  #noteDeprecated(op: Operation, headers: Headers): void {
    if (!headers.has("deprecation") || this.#warned.has(op.id)) return;
    this.#warned.add(op.id);
    this.#log.warn("the addon calls an operation the panel is going to drop", { op: op.id, sunset: headers.get("sunset") });
  }
}

/** The request of call, less what the session adds. */
function wireOf(keys: Keys | undefined, call: ClientCall): PanelCall {
  const { op } = call;
  const headers: Record<string, string> = { ...call.headers };
  if (keys?.item) headers["mikan-item"] = keys.item;
  // A grant by the selector subject reads it too, though its operation does not ask for one.
  if (keys?.interaction && (op.interaction || op.scope)) headers["mikan-interaction"] = keys.interaction;
  if (op.idempotency) headers["idempotency-key"] = (keys ?? Keys.outside(call.key !== undefined)).take(op.event ?? false, call.key);
  const body = bodyOf(op, call.body);
  return { op: op.id, method: op.method, path: pathOf(op, call.path ?? []) + queryOf(call.query), headers, rate: op.rate, repeat: repeats(op, call), ...body };
}

function bodyOf(op: Operation, body: unknown): Pick<PanelCall, "body" | "contentType"> {
  if (body === undefined) return {};
  if (body instanceof Uint8Array) return { body, contentType: "application/octet-stream" };
  const text = JSON.stringify(body) as string | undefined;
  if (text === undefined) throw new TypeError(`${op.id}: the body is no JSON`);
  return { body: Buffer.from(text), contentType: "application/json" };
}

/**
 * Tells a call that may go again when nobody knows whether the panel did it: a read, one with a
 * key, one of the protocol, and a write that sets the same value whatever was before. A counter
 * would count twice, and a conditional write would refuse what it wrote itself.
 */
function repeats(op: Operation, call: ClientCall): boolean {
  if (op.idempotency || op.rate === "protocol") return true;
  if (op.method === "GET" || op.method === "HEAD") return true;
  return (op.method === "PUT" || op.method === "DELETE") && call.headers?.["if-match"] === undefined && call.query?.["if_absent"] === undefined;
}

/** Fills the parameters of an operation's path, each one segment whatever it holds. */
function pathOf(op: Operation, values: readonly string[]): string {
  let next = 0;
  const path = op.path.replace(/\{[^}]*\}/g, () => {
    const value = values[next++];
    if (value === undefined || value === "" || value === "." || value === "..") throw new Error(`${op.id}: an empty value, . and .. are no part of the path ${op.path}`);
    return encodeURIComponent(value);
  });
  if (next !== values.length) throw new Error(`${op.id}: ${values.length} values for the path ${op.path}`);
  return path;
}

function queryOf(query: Call["query"]): string {
  const given = Object.entries(query ?? {}).filter(([, value]) => value !== undefined && value !== "");
  if (given.length === 0) return "";
  const params = new URLSearchParams(given.map(([name, value]) => [name, String(value)]));
  params.sort();
  return `?${params}`;
}

/** The scopes a call with body takes, as the panel decides it. */
function scopesOf(op: Operation, body: unknown): string[] {
  if (op.scope === undefined) return [];
  const { scope, bodyScopes } = op;
  if (bodyScopes === undefined || typeof body !== "object" || body === null) return [scope];
  const set = Object.entries(body).filter(([, value]) => value !== undefined);
  return set.length === 0 ? [scope] : [...new Set(set.map(([field]) => bodyScopes[field] ?? scope))].sort();
}

/**
 * The JSON of an answer, undefined for a silent operation's success without one. One that is not what
 * the operation gives is an error and never an empty value; the error does not quote it.
 */
function jsonOf(op: Operation, answer: WireAnswer): unknown {
  if (answer.status === 204 && op.silent) return undefined;
  if (answer.status === 204) throw new Error(`${op.id}: the panel answered without a body`);
  const type = (answer.headers.get("content-type") ?? "").split(";")[0]!.trim().toLowerCase();
  if (type !== "application/json" && !type.endsWith("+json")) throw new Error(`${op.id}: the panel's answer is not JSON`);
  try {
    return JSON.parse(new TextDecoder().decode(answer.body)) as unknown;
  } catch {
    throw new Error(`${op.id}: the panel's answer is cut or is no JSON`);
  }
}
