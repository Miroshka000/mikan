import type { Ctx } from "./context.ts";
import type { Kind } from "./gen/contract.ts";
import type { EventData, EventType, Gap, Notice } from "./gen/events.ts";
import type { Item } from "./inbox.ts";
import type { PageHandler } from "./page-rpc.ts";
import type { Text } from "./status.ts";

type Awaitable<T> = T | Promise<T>;

/** One event of the feed. Its id grows in the order the panel sends events in, and a redelivery has the same one. */
export interface Event<T extends EventType = EventType> {
  readonly id: number;
  readonly type: T;
  /** The version of the form of data. */
  readonly v: number;
  /** RFC 3339. */
  readonly at: string;
  readonly subject: EventSubject;
  readonly data: EventData[T];
}

/** The subscriber an event is about: an event of a node has none. */
export interface EventSubject {
  /** The subscription. */
  readonly user?: number;
  /** The handle of the account in this installation. */
  readonly account?: string;
  /** Only where the grant has pii in fields. */
  readonly tg_id?: number;
}

/** Something wrong with a value, which the admin sees at its field. */
export interface Problem {
  /** A field of the form by its name; without it the problem is of the whole form. */
  readonly field?: string;
  /** The addon's own: a-z, 0-9, _ and ., up to 64 characters. */
  readonly code: string;
  readonly message?: Text;
}

/** What the addon answers to the button Check. */
export interface Verdict {
  /** warn: it works, and something is not right. Without it: ok when there are no problems and fail when there are. */
  readonly status?: "ok" | "warn" | "fail";
  readonly problems?: readonly Problem[];
}

/** The kinds handle takes: those of the queue but stop, which the SDK answers itself. */
export type HandledKind = Exclude<Kind, "stop">;

/**
 * The handlers of an addon. They run in parallel, but for the events, the notices and the gaps,
 * which come one by one in the order of the feed.
 */
export interface Handlers<S extends object = Record<string, unknown>> {
  /**
   * The events the manifest subscribes to. A refusal of the panel that no repeat lifts, and a
   * Failure without retry, pass the event over. After any other error it comes again in a minute,
   * ten times or an hour in all, and holds up those behind it meanwhile.
   */
  readonly events?: { readonly [T in EventType]?: (event: Event<T>, ctx: Ctx<S>) => unknown };
  /** The notices for subscribers, which the holder of the bot writes out and sends. They come as the events do. */
  readonly notice?: (notice: Notice, ctx: Ctx<S>) => unknown;
  /**
   * The addon was away for longer than the feed keeps the events, a week: those between are gone,
   * and lists catch up with what they said.
   */
  readonly gap?: (gap: Gap, ctx: Ctx<S>) => unknown;
  readonly settings?: {
    /**
     * Checks what the admin is about to save, after the panel has checked it by the manifest.
     * Without problems the values are saved; with them the admin sees each at its field, and may
     * save all the same. When it fails, the values are saved as unchecked. fetch and verify of
     * ctx.secrets take the secrets from the same form already.
     */
    readonly check?: (values: Readonly<Partial<S>>, ctx: Ctx<S>) => Awaitable<readonly Problem[] | undefined | void>;
    /** The admin has saved the settings: ctx.settings has the new ones. */
    readonly changed?: (ctx: Ctx<S>) => unknown;
  };
  /** The button Check on the addon's card. */
  readonly check?: (ctx: Ctx<S>) => Awaitable<Verdict | undefined | void>;
  /**
   * The admin has changed the grant or the chats of the bot: can and the calls go by the new one
   * already. Any error but a Failure without retry brings it again, three times in all.
   */
  readonly grantChanged?: (ctx: Ctx<S>) => unknown;
  /**
   * Brings the addon's data to this version after an update or a rollback; from is the version they
   * are of. It comes before anything else of the lane and may take 10 minutes. After an error it
   * comes again, three times in all, so it has to go on from where it stopped. A Failure without
   * retry, and the third error, leave the addon degraded until the next update.
   */
  readonly migrate?: (from: string, ctx: Ctx<S>) => unknown;
  /**
   * Serves the calls of the addon's pages: a function from a Request to a Response, such as
   * app.fetch of Hono, or nodeHandler(app) for Express with fromRequest(req) for the Ctx. A call panel.fetch() comes as the request
   * it is, any other as POST /<method> with the params for its body.
   */
  readonly pageRpc?: PageHandler<S>;
  /**
   * The addon's own work beside the items, by name: the loop of getUpdates, a timetable. It starts
   * once the addon has a session. ctx.signal is aborted when the addon is to stop, and the work has
   * 8 seconds to end. An error stops the addon.
   */
  readonly background?: Readonly<Record<string, (ctx: Ctx<S>) => unknown>>;
  /** The items of any other kind as they come. What the handler gives is the result of the answer; a Failure says its code. */
  readonly handle?: { readonly [K in HandledKind]?: (item: Item, ctx: Ctx<S>) => unknown };
}
