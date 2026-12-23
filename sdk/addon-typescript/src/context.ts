import { Client, type Work } from "./client.ts";
import { isCode } from "./error.ts";
import { Areas, type Call } from "./gen/api.ts";
import { Store } from "./kv.ts";
import type { Logger } from "./log.ts";
import { Secrets } from "./secrets.ts";
import { grants, type Session } from "./session.ts";
import type { Saved } from "./settings.ts";
import type { Status, Text } from "./status.ts";

/** What became of a code or a subscription address the subscriber sent: the panel has linked it before the bot gets the update. */
export interface Link {
  /** One of linked, already, expired, invalid and others of the bot's page of the documentation; a later panel may have more. */
  readonly result: string;
  /** The subscription, absent when the result names none. */
  readonly user?: number;
}

/** A subscriber who has turned to the bot. */
export interface Subject {
  /** The handle of the account, for /api/v1/accounts and as the key of the addon's data. */
  readonly account: string;
  /** What the panel linked by this update. */
  readonly link?: Link;
}

/** The admin, or an operator of the support, who has a page of the addon open. */
export interface PageCaller {
  /** By its id in the manifest. */
  readonly page: string;
  /** His handle in this installation. */
  readonly adminRef: string;
  readonly role: "owner" | "support" | (string & {});
  /** Of the admin panel, ru or en. */
  readonly lang: string;
}

/** What the runtime lends the contexts of its handlers. */
export interface Runtime {
  readonly client: Client;
  readonly session: Session;
  readonly status: Status;
}

/** What a handler works with. Its calls carry the item's key and interaction and end with the handler. S is the form of the settings. */
export class Ctx<S extends object = Record<string, unknown>> {
  /** The operations of the panel. One outside the grant is a ScopeError without a request. */
  readonly api: Areas;
  readonly kv: Store;
  readonly secrets: Secrets;
  /** Who the interaction is with, undefined without one. */
  readonly subject: Subject | undefined;
  /** Who opened the page, undefined outside of the pages' calls. */
  readonly caller: PageCaller | undefined;
  /** The journal. The credentials of the addon are cut out of it, the partners' are not. */
  readonly log: Logger;
  /** Aborted when the handler has ended or its time is over: give it to whatever may take long. */
  readonly signal: AbortSignal;
  readonly #runtime: Runtime;
  readonly #work: Work;
  readonly #saved: () => Saved;

  /** The SDK makes them. */
  constructor(runtime: Runtime, work: Work, log: Logger, saved: () => Saved, about: { readonly subject?: Subject | undefined; readonly caller?: PageCaller | undefined } = {}) {
    this.#runtime = runtime;
    this.#work = work;
    this.#saved = saved;
    this.api = new Areas(runtime.client.caller(work));
    this.kv = new Store(runtime.client, work);
    this.secrets = new Secrets(runtime.client, work, saved);
    this.subject = about.subject;
    this.caller = about.caller;
    this.log = log;
    this.signal = work.scope.signal;
  }

  /**
   * The settings the admin saved, without the fields he left empty. In settings.check they are still
   * the ones before, and in a background task always those in force.
   */
  get settings(): Readonly<Partial<S>> {
    return this.#saved().values as Readonly<Partial<S>>;
  }

  /**
   * Calls one operation that answers JSON, for those api leaves out:
   * ctx.call({ op: OPERATIONS["get-addon-openapi"] }).
   */
  async call<T = unknown>(call: Call): Promise<T> {
    return (await this.#runtime.client.json(this.#work, call)) as T;
  }

  /**
   * Tells whether the admin has granted scope and the panel has it on. Of objects, such as
   * contacts, all are to be in the grant: "all" of the grant covers any, and so does a scope without
   * objects. One call may be refused for its object all the same.
   */
  can(scope: string, ...objects: string[]): boolean {
    const { state } = this.#runtime.session;
    if (state === undefined || !grants(state, scope)) return false;
    return state.scopes.some((s) => s.scope === scope && objects.every((o) => !s.objects || s.objects === "all" || s.objects === o));
  }

  /** Tells whether the panel has a capability, such as kv.batch. */
  has(feature: string): boolean {
    return this.#runtime.session.state?.features.includes(feature) ?? false;
  }

  /**
   * Shows the admin on the addon's card that something is wrong which it cannot mend itself, until
   * recovered with the same code. code is the addon's own, such as partner_api_down: a-z, 0-9, _
   * and ., up to 64 characters. Of several troubles the card shows the latest. The panel hears of
   * them no more than once in 10 seconds, and again after the addon has started anew.
   */
  degraded(code: string, message: Text): void {
    if (isCode(code)) this.#runtime.status.report(code, message);
    else this.log.error("degraded: the code is not one the panel takes", { code });
  }

  /** Ends a trouble of degraded. */
  recovered(code: string): void {
    this.#runtime.status.clear(code);
  }
}
