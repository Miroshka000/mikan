import { now, Pulse } from "./time.ts";

/** The requests an installation may make in a second: rps in all, mutations of those changing something. 0 is no limit. */
export interface Limits {
  readonly rps: number;
  readonly mutations: number;
}

/**
 * The panel counts by whole seconds of its clock, and a sliding second here never passes the count
 * of any of them, however the clocks differ.
 */
const WINDOW_MS = 1000;

/** How many calls of the protocol go in a row while one of the author's waits. */
const IN_A_ROW = 4;

interface Waiter {
  readonly mutates: boolean;
  readonly go: Pulse;
  ready: boolean;
}

/**
 * Holds a request back until the rate has room for it, so that the panel has nothing to refuse. The
 * calls of the protocol go before those of the author: a poll that waits behind a hundred reads
 * leaves the addon silent, and the panel shows it as unavailable. After IN_A_ROW of them one of the
 * author's goes: a flood of items, each with its poll and its answer, stops no handler halfway.
 */
export class Limiter {
  #limits: Limits = { rps: 0, mutations: 0 };
  /** When the requests of the last second went, oldest first. */
  #all: number[] = [];
  #mutations: number[] = [];
  readonly #protocol: Waiter[] = [];
  readonly #ordinary: Waiter[] = [];
  /** Calls of the protocol since the last of the author's. */
  #inARow = 0;
  #timer: NodeJS.Timeout | undefined;

  /** Resolves once the request may go. */
  async wait(signal: AbortSignal, limits: Limits, protocol: boolean, mutates: boolean): Promise<void> {
    signal.throwIfAborted(); // or a call that goes nowhere would take the room of another
    const waiter: Waiter = { mutates, go: new Pulse(), ready: false };
    const queue = protocol ? this.#protocol : this.#ordinary;
    this.#limits = limits;
    queue.push(waiter);
    this.#admit();
    if (waiter.ready) return;
    try {
      await waiter.go.wait(signal);
    } catch (err) {
      const at = queue.indexOf(waiter);
      if (at >= 0) queue.splice(at, 1);
      throw err;
    }
  }

  /** Lets go everyone the rate has room for, and looks again when the oldest request leaves the window. */
  #admit(): void {
    const at = now();
    const recent = (t: number): boolean => at - t < WINDOW_MS;
    this.#all = this.#all.filter(recent);
    this.#mutations = this.#mutations.filter(recent);
    for (;;) {
      const next = this.#pick();
      if (typeof next !== "object") {
        clearTimeout(this.#timer);
        this.#timer = next === undefined ? undefined : setTimeout(() => this.#admit(), Math.ceil(next - at));
        return;
      }
      this.#all.push(at);
      if (next.mutates) this.#mutations.push(at);
      next.ready = true;
      next.go.fire();
    }
  }

  /** The next waiter there is room for, off its queue; without one when to look again, or nothing when nobody waits. */
  #pick(): Waiter | number | undefined {
    const { rps, mutations } = this.#limits;
    if (this.#protocol.length + this.#ordinary.length === 0) return undefined;
    if (rps > 0 && this.#all.length >= rps) return this.#all[this.#all.length - rps]! + WINDOW_MS;
    const full = mutations > 0 && this.#mutations.length >= mutations;
    const queues = [this.#protocol, this.#ordinary];
    if (this.#inARow >= IN_A_ROW) queues.reverse();
    for (const queue of queues) {
      const at = queue.findIndex((w) => !w.mutates || !full);
      if (at < 0) continue;
      this.#inARow = queue === this.#protocol ? this.#inARow + 1 : 0;
      return queue.splice(at, 1)[0];
    }
    return this.#mutations[this.#mutations.length - mutations]! + WINDOW_MS;
  }
}
