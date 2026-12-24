import { ApiError, Unseen } from "./error.ts";
import { LANES } from "./gen/contract.ts";
import { comesAgain, type Delivery } from "./inbox.ts";
import type { Runner } from "./runner.ts";
import { now, Scope, sleep } from "./time.ts";

/** An event that fails again and again holds up all after it, so it is passed over after so many deliveries or so long. */
const TRIES_MAX = 10;
const FAILING_MAX_MS = 3600_000;
/** The longest the lane waits for a spent budget before it looks again. */
const BUDGET_PAUSE_MAX_MS = 15 * 60_000;

const SKIPPED = "event_skipped";
const BUDGET = "budget_exhausted";
const WAITING = "events_waiting";
/** What the admin reads on the card of the addon. */
const MESSAGES = {
  [SKIPPED]: {
    ru: "Аддон не смог обработать событие и пропустил его. Причина — в журнале аддона",
    en: "The addon could not handle an event and passed it over. The reason is in its journal",
  },
  [BUDGET]: {
    ru: "Бюджет прав исчерпан: события ждут, пока он откроется снова",
    en: "A budget of the grant is used up: the events wait until it opens again",
  },
};

/** What becomes of an event after its handler: "done", or how long to wait for it besides the lease. */
type Verdict = "done" | { readonly pauseMs: number };

/** The events lane: the items in the order of the feed, one after the other. */
export class EventsLane {
  readonly #runner: Runner;
  /** The last event handled and not acked yet, 0 for none. */
  #handled = 0;
  /** The event at the head that failed, and since when, later by the time it waited since then. */
  #failing = { seq: 0, tries: 0, since: 0 };
  /** Since when the event at the head waits, undefined when it does not. */
  #waits: number | undefined;

  constructor(runner: Runner) {
    this.#runner = runner;
  }

  /** Takes the events until intake ends. */
  async run(intake: Scope): Promise<void> {
    const pacer = this.#runner.pacer("events");
    while (!intake.aborted) {
      // An ack that failed goes before the next poll: the panel would give what was handled again.
      if (this.#handled > 0 && !(await pacer.passed(intake, () => this.#ack()))) continue;
      const items = await pacer.poll(intake, LANES.events.inFlight);
      if (items.length === 0) continue;
      const again = await this.#takeBatch(intake, items);
      await this.#ack().catch((err: unknown) => this.#runner.log.warn("the events are not acked yet", { upto: this.#handled, reason: err }));
      await sleep(again - now(), intake.signal).catch(() => undefined);
    }
  }

  /** Acks what was handled. It goes on past the end of intake: a stop waits for it. */
  async #ack(): Promise<void> {
    if (this.#handled === 0) return;
    await this.#runner.inbox.ack(this.#handled);
    this.#handled = 0;
  }

  /** Handles the items of one lease in order, up to the first that is to come again, and gives when to poll next. */
  async #takeBatch(intake: Scope, items: readonly Delivery[]): Promise<number> {
    const longest = LANES.events.extendMaxMs;
    const scope = new Scope([this.#runner.handling], longest);
    const lease = this.#runner.keep(items[0]!, longest);
    try {
      for (const [i, item] of items.entries()) {
        if (intake.aborted) return 0;
        const verdict = await this.#take(scope, item);
        // Nothing comes before the lease of the batch ends.
        if (verdict !== "done") return Math.max(now() + verdict.pauseMs, await lease.release());
        // An event and its notice have one id, and one ack is of both.
        if (items[i + 1]?.seq !== item.seq) this.#handled = item.seq;
      }
      return 0;
    } finally {
      scope.release();
      await lease.release();
    }
  }

  async #take(scope: Scope, item: Delivery): Promise<Verdict> {
    const { log, status } = this.#runner;
    const about = { kind: item.kind, item: item.id };
    if (!this.#runner.handles(item.kind)) {
      if (item.kind === "gap") log.warn("events are gone before the addon took them, and it does not handle the gap", { item: item.id });
      return "done";
    }
    const outcome = await this.#runner.handle(scope, item);
    if (!("error" in outcome)) {
      status.clear(BUDGET);
      status.clear(WAITING);
      return "done";
    }
    // The addon stops: the event is for its next start.
    if (this.#runner.handling.aborted || this.#runner.session.fatal !== undefined) return { pauseMs: 0 };
    const { error } = outcome;
    if (error instanceof Unseen) {
      log.warn("the event waits for its handler", { ...about, reason: error });
      status.report(WAITING, error.told);
      this.#waits ??= now();
      return { pauseMs: 0 };
    }
    status.clear(WAITING);
    const isOverBudget = error instanceof ApiError && error.code === BUDGET;
    const waitsForBudget = isOverBudget && error.status === 429 && error.retryAfterMs > 0;
    if (!waitsForBudget) status.clear(BUDGET);
    if (!comesAgain(error)) {
      log.error("the event is refused for good and passed over", { ...about, reason: error });
      if (isOverBudget) status.report(SKIPPED, MESSAGES[SKIPPED]); // the admin alone changes it
      return "done";
    }
    if (waitsForBudget) {
      log.warn("the event waits for a spent budget", { ...about, reason: error });
      status.report(BUDGET, MESSAGES[BUDGET]);
      this.#waits ??= now();
      return { pauseMs: Math.min(error.retryAfterMs, BUDGET_PAUSE_MAX_MS) };
    }
    return this.#failed(item, error);
  }

  /** Counts a failure that may pass. The count is of the process: a restart begins anew. */
  #failed(item: Delivery, reason: unknown): Verdict {
    if (this.#failing.seq !== item.seq) this.#failing = { seq: item.seq, tries: 0, since: now() };
    else if (this.#waits !== undefined) this.#failing.since += now() - this.#waits;
    this.#waits = undefined;
    const tries = ++this.#failing.tries;
    const about = { kind: item.kind, item: item.id, tries, reason };
    if (tries < TRIES_MAX && now() - this.#failing.since < FAILING_MAX_MS) {
      this.#runner.log.warn("the event failed and comes again", about);
      return { pauseMs: 0 };
    }
    this.#runner.log.error("the event fails again and again and is passed over", about);
    this.#runner.status.report(SKIPPED, MESSAGES[SKIPPED]);
    return "done";
  }
}
