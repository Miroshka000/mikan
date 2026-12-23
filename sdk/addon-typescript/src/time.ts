/** Milliseconds of a clock nobody sets back. */
export const now = (): number => performance.now();

/** Something that happens again and again: whoever waits for it is woken by the next time. */
export class Pulse {
  readonly #listeners = new Set<() => void>();

  fire(): void {
    for (const listener of [...this.#listeners]) listener();
  }

  /** Calls listener each time, until the function it gives is called. */
  on(listener: () => void): () => void {
    this.#listeners.add(listener);
    return () => this.#listeners.delete(listener);
  }

  /** Resolves at the next time or after ms, and rejects with the reason of signal once that is aborted. */
  wait(signal: AbortSignal, ms = Infinity): Promise<void> {
    return new Promise((resolve, reject) => {
      if (signal.aborted) {
        reject(signal.reason);
        return;
      }
      let timer: NodeJS.Timeout | undefined;
      const end = (): void => {
        off();
        clearTimeout(timer);
        signal.removeEventListener("abort", abort);
      };
      const done = (): void => {
        end();
        resolve();
      };
      const abort = (): void => {
        end();
        reject(signal.reason);
      };
      const off = this.on(done);
      signal.addEventListener("abort", abort);
      if (ms !== Infinity) timer = setTimeout(done, Math.ceil(ms));
    });
  }
}

const never = new Pulse();

/** Waits for ms, and rejects with the reason of signal once that is aborted. */
export async function sleep(ms: number, signal: AbortSignal): Promise<void> {
  if (ms <= 0) {
    signal.throwIfAborted();
    return;
  }
  await never.wait(signal, ms);
}

/** Resolves once signal is aborted. */
export async function ended(signal: AbortSignal): Promise<void> {
  await never.wait(signal).catch(() => undefined);
}

/** What work ends with: a signal that is aborted with any of its parents or at its own deadline. */
export class Scope {
  readonly signal: AbortSignal;
  /** By now(), Infinity without one. */
  readonly deadline: number;
  readonly #controller = new AbortController();
  readonly #parents: AbortSignal[] = [];
  readonly #inherit = (): void => this.abort(this.#parents.find((p) => p.aborted)?.reason);
  readonly #timer: NodeJS.Timeout | undefined;

  constructor(parents: readonly (Scope | AbortSignal | undefined)[], ms = Infinity) {
    this.signal = this.#controller.signal;
    let deadline = Infinity;
    for (const parent of parents) {
      if (parent === undefined) continue;
      this.#parents.push(parent instanceof Scope ? parent.signal : parent);
      if (parent instanceof Scope) deadline = Math.min(deadline, parent.deadline);
    }
    this.deadline = Math.min(deadline, now() + ms);
    if (this.#parents.some((p) => p.aborted)) {
      this.#inherit();
      return;
    }
    for (const p of this.#parents) p.addEventListener("abort", this.#inherit);
    if (ms !== Infinity) {
      this.#timer = setTimeout(() => this.abort(new DOMException("the time is over", "TimeoutError")), Math.max(Math.ceil(ms), 0));
    }
  }

  get aborted(): boolean {
    return this.signal.aborted;
  }

  abort(reason: unknown = new DOMException("the addon stops", "AbortError")): void {
    this.release();
    this.#controller.abort(reason);
  }

  /** Lets go of the parents and the deadline; the signal stays as it is. */
  release(): void {
    clearTimeout(this.#timer);
    for (const p of this.#parents) p.removeEventListener("abort", this.#inherit);
  }
}

const BACKOFF_FIRST_MS = 500;

/** A pause that doubles from half a second to max. */
export class Backoff {
  readonly max: number;
  #next = 0;

  constructor(max: number) {
    this.max = max;
  }

  /** The pause after one more failure. */
  next(): number {
    const pause = Math.min(Math.max(this.#next, BACKOFF_FIRST_MS), this.max);
    this.#next = 2 * pause;
    return pause;
  }

  /** For a success. */
  reset(): void {
    this.#next = 0;
  }
}
