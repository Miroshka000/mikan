import type { Inbox } from "./inbox.ts";
import type { Logger } from "./log.ts";
import { now, Scope, sleep } from "./time.ts";

/** A lease kept alive while its items are handled. */
export class Lease {
  /** By now(). */
  ends: number;
  readonly #scope: Scope;
  readonly #kept: Promise<void>;

  /**
   * Extends the lease each time half of it has passed, until release or until longest from now,
   * past which the panel extends nothing. lost is called when an extension fails and the lease is
   * to be given up.
   */
  constructor(inbox: Inbox, work: Scope, log: Logger, item: { readonly lease: string; readonly deadline: number }, longest: number, lost?: () => void) {
    this.ends = item.deadline;
    this.#scope = new Scope([work], longest);
    this.#kept = this.#keep(inbox, log, item.lease, item.deadline - now(), lost);
  }

  async #keep(inbox: Inbox, log: Logger, lease: string, whole: number, lost?: () => void): Promise<void> {
    try {
      for (;;) {
        await sleep((this.ends - now()) / 2, this.#scope.signal);
        const left = await inbox.extend(this.#scope, lease, Math.round(whole));
        if (left <= 0) throw new Error("the panel extends the lease by nothing");
        this.ends = now() + left;
        if (left <= whole / 2) return; // the lease has lived as long as the lane lets it
      }
    } catch (err) {
      if (this.#scope.aborted) return;
      log.warn("a lease is not extended", { reason: err });
      lost?.();
    }
  }

  /** Stops the extensions and gives when the lease ends by itself. */
  async release(): Promise<number> {
    this.#scope.abort();
    await this.#kept;
    return this.ends;
  }
}
