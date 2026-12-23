import { ApiError, Failure, isAbort, isCode, KeyError, ScopeError, UnsupportedError } from "./error.ts";
import { ANSWER_BODY_MAX, POLL_MAX_ITEMS } from "./gen/contract.ts";
import { parseObject } from "./http.ts";
import type { LogFields, Logger } from "./log.ts";
import type { State } from "./session.ts";
import { now, Scope } from "./time.ts";
import type { PanelCall, Transport } from "./transport.ts";

const INBOX = "/api/v1/addon/inbox";
/** How much longer than its wait a poll may take on the way. */
const POLL_SLACK_MS = 10_000;
/** Bounds deadline_ms. */
const DEADLINE_MAX_MS = 24 * 3600 * 1000;

export type Body = Readonly<Record<string, unknown>>;

/** An item of the queue. */
export interface Item {
  /** The same in every delivery. */
  readonly id: string;
  /** The number of an item of the events lane, its place in the feed; 0 in the other lanes. */
  readonly seq: number;
  readonly lane: string;
  readonly kind: string;
  /** What the panel says of the item. */
  readonly ctx: Body;
  /** The item itself, by the kind's entry in the reference of the queue. */
  readonly body: Body;
}

/** One delivery of an item. */
export interface Delivery extends Item {
  readonly lease: string;
  /** By now(): when the panel stops waiting for the answer, or the lease of the batch ends. */
  readonly deadline: number;
}

/** JSON as text, which goes into an answer as it is. */
export class RawJson {
  readonly text: string;

  constructor(text: string) {
    this.text = text;
  }
}

/** A POST of the protocol itself, which is harmless to repeat. */
export const protocolCall = (op: string, path: string, body: unknown): PanelCall => ({
  op,
  method: "POST",
  path,
  body: Buffer.from(body instanceof RawJson ? body.text : JSON.stringify(body)),
  contentType: "application/json",
  rate: "protocol",
  repeat: true,
});

/** The requests of the queue. */
export class Inbox {
  readonly #transport: Transport;
  readonly #work: Scope;
  readonly #log: Logger;

  constructor(transport: Transport, work: Scope, log: Logger) {
    this.#transport = transport;
    this.#work = work;
    this.#log = log;
  }

  /** Waits for items of lane, up to most of them. It goes once: the lane itself decides when to poll again. */
  async poll(scope: Scope, state: State, lane: string, most: number): Promise<Delivery[]> {
    const call = protocolCall("poll-addon-inbox", `${INBOX}/poll`, { lanes: [lane], max: Math.min(most, POLL_MAX_ITEMS), wait_ms: state.maxWaitMs });
    const { body } = await this.#transport.do(scope, { ...call, attempts: 1, timeoutMs: state.maxWaitMs + POLL_SLACK_MS });
    const { items } = parseObject(body);
    if (!Array.isArray(items)) throw new Error("the answer to a poll is not one of the inbox");
    const at = now();
    return items.map((item: unknown) => deliveryOf(objectOf(item), lane, at));
  }

  /**
   * Sends the answer to item until the panel has it or stops waiting for it. The answer the panel
   * would not take, too large or with problems over the limits, gives way to a failure: whoever
   * waits for the item learns of it at once and not at the deadline.
   */
  async answer(item: Delivery, outcome: Outcome): Promise<void> {
    const about = { kind: item.kind, item: item.id };
    const body = "error" in outcome ? this.#refused(about, outcome.error) : this.#accepted(about, outcome.result);
    try {
      await this.#send(item, body).catch(async (err: unknown) => {
        if (!(err instanceof ApiError) || err.status !== 422) throw err;
        this.#log.error("the panel does not take the answer", { ...about, code: err.code, at: err.errors.map((e) => e.location) });
        await this.#send(item, failed("problems_invalid"));
      });
    } catch (err) {
      this.#log.warn("the item is not answered", { ...about, reason: err });
    }
  }

  #accepted(about: LogFields, result: unknown): RawJson {
    let text: string | undefined;
    try {
      text = result instanceof RawJson ? result.text : (JSON.stringify(result ?? {}) as string | undefined);
    } catch {
      // A cycle or a bigint: no JSON either.
    }
    if (text === undefined) {
      this.#log.error("the handler's result is no JSON", about);
      return failed("bad_result");
    }
    const body = new RawJson(`{"ok":true,"result":${text}}`);
    const bytes = Buffer.byteLength(body.text);
    if (bytes <= ANSWER_BODY_MAX) return body;
    this.#log.error("the handler's result is over the limit", { ...about, bytes });
    return failed("result_too_large");
  }

  /** The reason goes to the journal alone. */
  #refused(about: LogFields, err: unknown): RawJson {
    const error = refusalOf(err);
    this.#log.warn("the item failed", { ...about, code: error.code, reason: err });
    return new RawJson(JSON.stringify({ ok: false, error }));
  }

  /** A lease unknown on a repeat was answered by the attempt whose own answer got lost. */
  async #send(item: Delivery, body: RawJson): Promise<void> {
    const scope = new Scope([this.#work], item.deadline - now());
    try {
      await this.#transport.do(scope, { ...protocolCall("answer-addon-inbox", `${INBOX}/${encodeURIComponent(item.lease)}`, body), attempts: Infinity });
    } catch (err) {
      if (!(err instanceof ApiError && err.code === "lease_unknown" && err.attempt > 1)) throw err;
    } finally {
      scope.release();
    }
  }

  /** Counts the events up to upTo as handled. */
  async ack(upTo: number): Promise<void> {
    await this.#transport.do(this.#work, protocolCall("ack-addon-inbox", `${INBOX}/ack`, { lane: "events", upto: upTo }));
  }

  /** Asks for a lease to live for ms from now and gives how long it does. */
  async extend(scope: Scope, lease: string, ms: number): Promise<number> {
    const { body } = await this.#transport.do(scope, protocolCall("extend-addon-inbox", `${INBOX}/${encodeURIComponent(lease)}/extend`, { ms }));
    const left = parseObject(body)["deadline_ms"];
    if (typeof left !== "number") throw new Error("the answer to an extension has no deadline_ms");
    return Math.min(left, DEADLINE_MAX_MS);
  }
}

/** What came of an item: the result of its handler or the error it failed with. */
export type Outcome = { readonly result: unknown } | { readonly error: unknown };

interface Refusal {
  readonly code: string;
  readonly retry: boolean;
}

/** The answer of a failure that comes back the same however often the item is tried. */
const failed = (code: string): RawJson => new RawJson(JSON.stringify({ ok: false, error: { code, retry: false } satisfies Refusal }));

/** What an answer says of the error a handler failed with. */
function refusalOf(err: unknown): Refusal {
  let refusal: Refusal = { code: "failed", retry: true };
  if (err instanceof Failure) refusal = { code: err.code, retry: err.retry };
  else if (err instanceof ApiError && err.code !== "") refusal = { code: err.code, retry: err.temporary };
  else if (isAbort(err) && (err as DOMException).name === "TimeoutError") refusal = { code: "timeout", retry: true };
  return isCode(refusal.code) ? refusal : { ...refusal, code: "failed" };
}

/** Tells a failure another delivery of an event may not meet. */
export function comesAgain(err: unknown): boolean {
  if (err instanceof Failure) return err.retry;
  if (err instanceof ApiError) return err.temporary;
  return !(err instanceof ScopeError || err instanceof UnsupportedError || err instanceof KeyError);
}

const objectOf = (value: unknown): Body => (typeof value === "object" && value !== null ? (value as Body) : {});

function deliveryOf(wire: Body, lane: string, at: number): Delivery {
  const { id } = wire;
  const seq = lane === "events" && Number.isSafeInteger(id) && (id as number) > 0 ? (id as number) : 0;
  if (lane === "events" ? seq === 0 : typeof id !== "string" || id === "") throw new Error(`an item of the ${lane} lane has no id`);
  const deadline = at + Math.min(Number(wire["deadline_ms"]) || 0, DEADLINE_MAX_MS);
  return { id: String(id), seq, lane, kind: String(wire["kind"]), lease: String(wire["lease"]), deadline, ctx: objectOf(wire["ctx"]), body: objectOf(wire["body"]) };
}

/**
 * The interaction the panel gave the item: in its ctx, or in the body of a notice. The body of any
 * other kind comes from whoever called, and is not asked.
 */
export function interactionOf(item: Item): string {
  const given = (item.kind === "bot.notice" ? item.body : item.ctx)["interaction"];
  return typeof given === "string" ? given : "";
}
