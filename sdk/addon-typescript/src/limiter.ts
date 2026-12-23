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

interface Waiter {
  readonly mutates: boolean;
  readonly go: Pulse;
  ready: boolean;
}

/**
 * Holds a request back until the rate has room for it, so that the panel has nothing to refuse. The
 * calls of the protocol go before those of the author: a poll that waits behind a hundred reads
 * leaves the addon silent, and the panel shows it as unavailable.
 */
export class Limiter {
  #limits: Limits = { rps: 0, mutations: 0 };
  /** When the requests of the last second went, oldest first. */
  #all: number[] = [];
  #mutations: number[] = [];
  readonly #protocol: Waiter[] = [];
  readonly #ordinary: Waiter[] = [];
  #timer: NodeJS.Timeout | undefined;

  /** Resolves once the request may go. */
  async wait(signal: AbortSignal, limits: Limits, protocol: boolean, mutates: boolean): Promise<void> {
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
    for (const queue of [this.#protocol, this.#ordinary]) {
      const at = queue.findIndex((w) => !w.mutates || !full);
      if (at >= 0) return queue.splice(at, 1)[0];
    }
    return this.#mutations[this.#mutations.length - mutations]! + WINDOW_MS;
  }
}
