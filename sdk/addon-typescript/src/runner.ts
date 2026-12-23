import { BundleUpload, type Bundle } from "./bundle.ts";
import { serveControl } from "./control.ts";
import { ApiError, Failure } from "./error.ts";
import { EventsLane } from "./events.ts";
import { LANES } from "./gen/contract.ts";
import { Inbox, interactionOf, type Delivery, type Item, type Outcome } from "./inbox.ts";
import { Keys } from "./keys.ts";
import { Lease } from "./lease.ts";
import type { Logger } from "./log.ts";
import type { Session } from "./session.ts";
import { Status } from "./status.ts";
import { Backoff, ended, now, Pulse, Scope, sleep } from "./time.ts";
import type { Transport } from "./transport.ts";

/** What a handler leaves of the deadline for its answer to arrive. */
export const ANSWER_TIME_MS = 500;
/** How many polls of a synchronous lane wait at once: while one brings an item, the other takes the next. */
const SYNC_POLLS = 2;
/**
 * Bounds the pause after a failed poll of a synchronous lane: past 5 seconds without one the panel
 * counts the addon as unavailable.
 */
const SYNC_PAUSE_MAX_MS = 3000;
const PAUSE_MAX_MS = 30_000;
/**
 * How many times the lane's limit of handlers may run. The panel gives no more items than the
 * limit, so past it are only handlers that ignore the end of their signal.
 */
const CROWD = 2;
/**
 * An empty answer that did not wait: a panel about to stop lets its polls go, and without a pause
 * they would all come back at once.
 */
const HASTY_MS = 500;
/** What the handlers get to finish: docker stop -t 10 kills after ten seconds. */
const STOP_GRACE_MS = 8000;
/** What is left for the last answers once the handlers were told to end. */
const STOP_REST_MS = 1000;
/**
 * How long a container that was asked to stop waits for its SIGTERM. Were it to exit by itself,
 * Docker would start it again before the host stops it.
 */
const KILL_WAIT_MS = 30_000;

/** The lanes the runtime serves. Their polls together are 6 of the 8 the panel lets wait. */
const SERVED = ["control", "interactive", "payments", "events"] as const;
type ServedLane = (typeof SERVED)[number];

/** Takes an item of its kind. What it gives is the result of the answer; an event has none. */
export type Handler = (work: { readonly scope: Scope; readonly keys: Keys }, item: Item) => unknown;

export interface RunnerOptions {
  readonly log: Logger;
  readonly bundle?: Bundle | undefined;
  /** The process is a container of the host. */
  readonly contained: boolean;
  /** Called once there is a session, before any item and any loop, with what bounds the handlers. */
  readonly started?: (handling: Scope) => void;
  /**
   * The author's own work beside the items. Their scope ends when the addon takes no more work, and
   * a stop waits for them as it does for the handlers. An error of one before that ends the run.
   */
  readonly loops?: readonly ((scope: Scope) => Promise<void>)[];
}

/** The polls of one lane; done resolves once they have ended. */
interface Service {
  readonly scope: Scope;
  readonly done: Promise<void>;
}

/** One run of an addon. */
export class Runner {
  readonly session: Session;
  readonly log: Logger;
  readonly status: Status;
  readonly inbox: Inbox;
  /** Bounds the handlers: on a stop it lives on until they had their time to finish. */
  readonly handling: Scope;
  /** The life of the run: the requests of the runtime go with it. */
  readonly #work = new Scope([]);
  readonly #transport: Transport;
  readonly #handlers: ReadonlyMap<string, Handler>;
  readonly #options: RunnerOptions;
  /** The polls and the handlers on their way. */
  readonly #tasks = new Set<Promise<unknown>>();
  /** What the run is to look at: a session, a stop, the failure of a loop. */
  readonly #turn = new Pulse();
  /** The item stop the panel has asked the addon to stop with. */
  #asked: Delivery | undefined;
  #failure: { readonly error: unknown } | undefined;

  constructor(session: Session, transport: Transport, handlers: ReadonlyMap<string, Handler>, options: RunnerOptions) {
    this.session = session;
    this.log = options.log;
    this.handling = new Scope([this.#work]);
    this.status = new Status(transport, session, options.log);
    this.inbox = new Inbox(transport, this.#work, options.log);
    this.#transport = transport;
    this.#handlers = handlers;
    this.#options = options;
  }

  /**
   * Works until stop, the panel asks the addon to stop or the session ends for good, with its
   * FatalError then. On a stop the items at hand are finished first. It runs once.
   */
  async run(stop: AbortSignal): Promise<void> {
    const off = this.session.news.on(() => (this.session.fatal === undefined ? this.#turn.fire() : this.#fail(this.session.fatal)));
    const life = [this.#live(this.session.run(this.#work))];
    try {
      if (!(await this.#awaitSession(stop))) return;
      const upload = new BundleUpload(this.#transport, this.session, this.status, this.log, this.#options.bundle);
      life.push(this.#live(this.status.run(this.#work)), this.#live(upload.run(this.#work)));
      this.#options.started?.(this.handling);
      await this.#serve(stop);
    } finally {
      off();
      this.handling.abort();
      this.#work.abort();
      await Promise.all(life);
    }
  }

  /** A part of the runtime that goes on until the run ends. One that fails before ends the run. */
  async #live(part: Promise<void>): Promise<void> {
    try {
      await part;
    } catch (error) {
      if (!this.#work.aborted) this.#fail(error);
    }
  }

  #fail(error: unknown): void {
    this.#failure ??= { error: this.session.fatal ?? error }; // the end of the session is why the rest fails
    this.#turn.fire();
  }

  /** Waits for the first session for as long as the panel is silent; false: stop came before. */
  async #awaitSession(stop: AbortSignal): Promise<boolean> {
    while (!stop.aborted && this.session.state === undefined) {
      if (this.#failure !== undefined) throw this.#failure.error;
      await this.#turn.wait(stop).catch(() => undefined);
    }
    return !stop.aborted;
  }

  /** Polls the lanes of the grant, whatever they come to be, until the run is over. */
  async #serve(stop: AbortSignal): Promise<void> {
    const intake = new Scope([stop]);
    const served = new Map<ServedLane, Service>();
    for (const loop of this.#options.loops ?? []) this.#track(this.#loop(loop, intake));
    try {
      while (!stop.aborted && this.#asked === undefined && this.#failure === undefined) {
        this.#serveLanes(intake, served, this.session.state!.lanes);
        await this.#turn.wait(intake.signal).catch(() => undefined);
      }
    } finally {
      intake.abort();
    }
    if (this.#failure === undefined && this.#asked !== undefined) return this.#agreeToStop(this.#asked, stop);
    await this.#drain(this.session.fatal === undefined ? STOP_GRACE_MS : 0);
    if (this.#failure !== undefined) throw this.#failure.error;
  }

  /**
   * Answers the item stop once the handlers are done, or as late as its deadline lets: with the
   * answer the panel ends the tokens, and no ack or answer of theirs would get through. The process
   * of a container stays up until its SIGTERM then.
   */
  async #agreeToStop(item: Delivery, stop: AbortSignal): Promise<void> {
    await this.#drain(Math.min(STOP_GRACE_MS, item.deadline - now() - STOP_REST_MS - ANSWER_TIME_MS));
    await this.inbox.answer(item, { result: {} });
    if (this.#options.contained) await sleep(KILL_WAIT_MS, stop).catch(() => undefined);
  }

  async #loop(loop: (scope: Scope) => Promise<void>, intake: Scope): Promise<void> {
    try {
      await loop(intake);
    } catch (error) {
      if (!intake.aborted) this.#fail(error);
    }
  }

  #track(task: Promise<unknown>): void {
    const settled = task.then(
      () => undefined,
      (err: unknown) => this.log.error("the addon SDK failed", { reason: err }),
    );
    this.#tasks.add(settled);
    void settled.then(() => this.#tasks.delete(settled));
  }

  /** Starts the polls of the lanes given that have none and ends those of the others. */
  #serveLanes(intake: Scope, served: Map<ServedLane, Service>, given: readonly string[]): void {
    for (const lane of SERVED) {
      const current = served.get(lane);
      if (!given.includes(lane)) {
        current?.scope.abort();
      } else if (current === undefined || current.scope.aborted) {
        // The polls before have to end first: two loops of the events lane would break its order.
        const scope = new Scope([intake]);
        const done = (current?.done ?? Promise.resolve()).then(() => this.#serveLane(scope, lane)).finally(() => scope.release());
        served.set(lane, { scope, done: done.catch(() => undefined) });
        this.#track(done);
      }
    }
  }

  async #serveLane(scope: Scope, lane: ServedLane): Promise<void> {
    if (lane === "events") {
      await new EventsLane(this).run(scope);
    } else if (lane === "control") {
      const asked = await serveControl(this, scope);
      if (asked !== undefined) {
        this.#asked = asked;
        this.#turn.fire();
      }
    } else {
      const running = { count: 0 };
      await Promise.all(Array.from({ length: SYNC_POLLS }, () => this.#pollSync(scope, lane, running)));
    }
  }

  /** Polls a synchronous lane until intake ends; the items are handled in parallel. */
  async #pollSync(intake: Scope, lane: "interactive" | "payments", running: { count: number }): Promise<void> {
    const limit = LANES[lane].inFlight;
    const pacer = this.pacer(lane, SYNC_PAUSE_MAX_MS);
    while (!intake.aborted) {
      // With no room a poll still waits, or the panel would take the addon for a silent one.
      for (const item of await pacer.poll(intake, Math.max(limit - running.count, 1))) {
        if (running.count >= CROWD * limit) {
          this.#track(this.inbox.answer(item, { error: new Failure("busy", { retry: true }) }));
          continue;
        }
        running.count++;
        const { answered, over } = this.takeSync(item);
        this.#track(answered);
        void over.then(() => running.count--);
      }
    }
  }

  /**
   * Has the handler take item and answers it, at the end of its time at the latest. over resolves
   * once the handler has ended: one that ignores its signal may outlive the answer.
   */
  takeSync(item: Delivery): { readonly answered: Promise<void>; readonly over: Promise<unknown> } {
    const left = item.deadline - now();
    const scope = new Scope([this.handling], left - Math.min(ANSWER_TIME_MS, left / 4));
    const over = this.handle(scope, item);
    const late = ended(scope.signal).then((): Outcome => ({ error: scope.signal.reason }));
    const answered = Promise.race([over, late]).then((outcome) => this.inbox.answer(item, outcome));
    void over.then(() => scope.abort()); // and not release: late listens to the signal until it is aborted
    return { answered, over };
  }

  handles(kind: string): boolean {
    return this.#handlers.has(kind);
  }

  /**
   * Has the author's handler take item, or answers for a kind without one. It never rejects. What
   * the handler has begun and not waited for ends with it.
   */
  async handle(bounds: Scope, item: Item): Promise<Outcome> {
    const handler = this.#handlers.get(item.kind);
    if (handler === undefined) return unhandled(item.kind);
    const keys = item.lane === "events" ? Keys.event(item.seq, interactionOf(item)) : Keys.of(item.id, interactionOf(item));
    const scope = new Scope([bounds]);
    try {
      return { result: await handler({ scope, keys }, item) };
    } catch (error) {
      return { error };
    } finally {
      scope.abort(new DOMException("the handler has ended", "AbortError"));
    }
  }

  /** Keeps the lease of item alive while it is handled. */
  keep(item: Delivery, longest: number, lost?: () => void): Lease {
    return new Lease(this.inbox, this.#work, this.log, item, longest, lost);
  }

  pacer(lane: string, longest = PAUSE_MAX_MS): Pacer {
    return new Pacer(this, lane, longest);
  }

  /** Waits for the handlers and their answers: for grace as they are, then a moment more with their signals aborted. */
  async #drain(grace: number): Promise<void> {
    for (const ms of [grace, STOP_REST_MS]) {
      const time = new Scope([], ms);
      const idle = this.#idle();
      const over = await Promise.race([idle.then(() => true), ended(time.signal).then(() => false)]);
      time.abort();
      if (over) return;
      this.handling.abort();
    }
    this.log.warn("some handlers did not end in time");
  }

  async #idle(): Promise<void> {
    while (this.#tasks.size > 0) await Promise.all(this.#tasks);
  }
}

/** Keeps the polls of a lane going, with a growing pause while they fail. */
export class Pacer {
  readonly #runner: Runner;
  readonly #lane: string;
  readonly #pauses: Backoff;

  constructor(runner: Runner, lane: string, longest: number) {
    this.#runner = runner;
    this.#lane = lane;
    this.#pauses = new Backoff(longest);
  }

  /** The items of one poll, none after a failure and its pause. */
  async poll(scope: Scope, most: number): Promise<Delivery[]> {
    const began = now();
    let items: Delivery[] = [];
    const passed = await this.passed(scope, async () => {
      items = await this.#runner.inbox.poll(scope, this.#runner.session.state!, this.#lane, most);
    });
    if (passed && items.length === 0 && now() - began < HASTY_MS) await sleep(HASTY_MS, scope.signal).catch(() => undefined);
    return items;
  }

  /** Tells whether task went well; if not, it resolves after the pause. */
  async passed(scope: Scope, task: () => Promise<void>): Promise<boolean> {
    try {
      await task();
      this.#pauses.reset();
      return true;
    } catch (err) {
      if (this.#runner.session.fatal !== undefined) await ended(scope.signal); // the run ends with the session
      if (scope.aborted) return false;
      const pause = Math.min(Math.max(this.#pauses.next(), err instanceof ApiError ? err.retryAfterMs : 0), this.#pauses.max);
      this.#runner.log.warn("the lane is not served", { lane: this.#lane, reason: err, again_in_ms: pause });
      await sleep(pause, scope.signal).catch(() => undefined);
      return false;
    }
  }
}

/**
 * The answer to a kind the author does not handle: what the panel may take for nothing to do, and a
 * refusal for a call somebody waits a result of.
 */
function unhandled(kind: string): Outcome {
  switch (kind) {
    case "configure":
      return { result: { ok: true } };
    case "check":
      return { result: { status: "ok" } };
    case "settings.changed":
    case "grant.changed":
    case "lifecycle.migrate":
      return { result: {} };
    default:
      return { error: new Failure("unsupported_kind") };
  }
}
