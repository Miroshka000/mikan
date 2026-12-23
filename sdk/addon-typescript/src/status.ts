import { ApiError } from "./error.ts";
import { protocolCall } from "./inbox.ts";
import type { Logger } from "./log.ts";
import type { Session } from "./session.ts";
import { Pulse, sleep, type Scope } from "./time.ts";
import type { Transport } from "./transport.ts";

/** A plain text up to 500 characters by language, ru and en. */
export type Text = Readonly<Record<string, string>>;

/** The least between two reports; the panel refuses one that comes sooner. */
const REPORT_EVERY_MS = 10_000;

interface Trouble {
  readonly code: string;
  readonly message: Text;
}

const same = (a: Trouble | undefined, b: Trouble | undefined): boolean => JSON.stringify(a) === JSON.stringify(b);

/**
 * Tells the panel what is wrong with the addon. The panel keeps one report of an installation, so
 * of several troubles it hears the latest, and ok once none is left.
 */
export class Status {
  readonly #transport: Transport;
  readonly #session: Session;
  readonly #log: Logger;
  #troubles: Trouble[] = [];
  readonly #news = new Pulse();

  constructor(transport: Transport, session: Session, log: Logger) {
    this.#transport = transport;
    this.#session = session;
    this.#log = log;
  }

  /** Adds a trouble by the addon's own code, or puts its message anew. */
  report(code: string, message: Text): void {
    this.#troubles = [...this.#troubles.filter((t) => t.code !== code), { code, message }];
    this.#news.fire();
  }

  /** Ends a trouble. */
  clear(code: string): void {
    this.#troubles = this.#troubles.filter((t) => t.code !== code);
    this.#news.fire();
  }

  /**
   * Sends the reports until scope ends. The first goes out even when all is well: a container that
   * starts again is in the same epoch, and what it said before it ended is still on the card. The
   * panel forgets a report with its epoch, so a trouble that goes on is told again in the next one.
   */
  async run(scope: Scope): Promise<void> {
    let told: Trouble | undefined;
    let first = true;
    let epoch = this.#session.state?.epoch;
    const off = this.#session.news.on(() => this.#news.fire());
    try {
      while (!scope.aborted) {
        const current = this.#session.state?.epoch;
        if (current !== epoch) [told, epoch] = [undefined, current];
        const latest = this.#troubles.at(-1);
        if (!first && same(latest, told)) {
          await this.#news.wait(scope.signal);
          continue;
        }
        if (await this.#send(scope, latest)) [told, first] = [latest, false];
        await sleep(REPORT_EVERY_MS, scope.signal);
      }
    } finally {
      off();
    }
  }

  /** Gives false for a report worth sending again. */
  async #send(scope: Scope, trouble: Trouble | undefined): Promise<boolean> {
    const body = trouble === undefined ? { status: "ok" } : { status: "degraded", ...trouble };
    try {
      await this.#transport.do(scope, protocolCall("report-addon-status", "/api/v1/addon/status", body));
      return true;
    } catch (err) {
      this.#log.warn("the panel is not told of the addon's status", { code: trouble?.code, reason: err });
      return err instanceof ApiError && err.status === 422;
    }
  }
}
