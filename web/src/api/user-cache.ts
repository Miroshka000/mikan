// What a change of users does to the views of them kept in the cache: the rows and the card
// take the user an answer carries, and what is read again is only what the change can move.
// The keys are qk's (hooks.ts): ["users", view, id] for one user's views, ["users", "list",
// filter, limit] for a short list, ["users", "pages", filter, limit, "head" | "more"] for the
// users page's first page and the pages after it, which follow where the first one ends.
import type { InfiniteData } from "@tanstack/react-query";
import type { Schemas, User } from "./client";

export type UsersPage = Schemas["ListUsersOutputBody"];

/** A page after the first: `after` is where the first page ended when it was read (boundaryOf). */
export type MorePage = UsersPage & { after: string };

/** Where the first page of a list ends: how many the filter holds and the last row it shows. */
export function boundaryOf(head: UsersPage | undefined): string {
  return head ? `${head.total}:${head.items[head.items.length - 1]?.id ?? 0}` : "";
}

/**
 * Whether the pages after the first no longer follow it, so they are read again: a client added
 * at the top (the list is newest first) moves the end of the first page down, and the row it
 * pushed over is in no page; one gone moves it up, and a row shows twice or a deleted one stays.
 * Both change the total or the last row; one added and one gone above the end move nothing.
 */
export function moreStale(head: UsersPage | undefined, pages: readonly Pick<MorePage, "after">[] | undefined): boolean {
  if (!head || !pages?.length) return false;
  const at = boundaryOf(head);
  return pages.some((p) => p.after !== at);
}

/** The views of one user, their key ["users", view, id]. */
export const USER_VIEWS: ReadonlySet<string> = new Set(["one", "traffic", "devices", "bound", "bans", "online", "nodes", "pools", "grants", "sub-log", "app-reports"]);
/**
 * Of them, what a change of the user's devices moves: the card (its device count), the device
 * lists, where it is online and the app reports (each names the device it came from).
 */
export const DEVICE_VIEWS: ReadonlySet<string> = new Set(["one", "devices", "bound", "bans", "online", "app-reports"]);

/** The page with the user's row as given; a page without the user is the same object. */
function withRow(page: UsersPage, u: User): UsersPage {
  return page.items.some((x) => x.id === u.id) ? { ...page, items: page.items.map((x) => (x.id === u.id ? u : x)) } : page;
}

/** A cached list of users (a page, or the pages loaded after the first) with the user's row as given. */
export function withUserRow<T extends UsersPage | InfiniteData<UsersPage, number>>(data: T, u: User): T {
  if (!("pages" in data)) return withRow(data, u) as T;
  const pages = data.pages.map((p) => withRow(p, u));
  return (pages.some((p, i) => p !== data.pages[i]) ? { ...data, pages } : data) as T;
}

/** The user an answer carries: a user's view, a new link's (without how the bot sent it), a next tariff's. */
export function userOf(answer: unknown): User | undefined {
  if (!answer || typeof answer !== "object") return undefined;
  if ("user" in answer) return userOf(answer.user);
  if (!("id" in answer) || !("sub_url" in answer)) return undefined;
  const { telegram_error: _error, telegram_notified: _notified, ...user } = answer as User & { telegram_error?: unknown; telegram_notified?: unknown };
  return user;
}

/** The user a mutation is about: the id it is given, alone or in its arguments. */
export function userIdOf(args: unknown): number | undefined {
  if (typeof args === "number") return args;
  const id = args && typeof args === "object" && "id" in args ? args.id : undefined;
  return typeof id === "number" ? id : undefined;
}

/**
 * Whether a change of one user reads the view of `key` again: the first page of every list
 * (the counts, and who is in it at the top) and the user's own `views`, its card left out
 * when the answer gave it. The pages loaded after the first take the user's row from the
 * answer instead: a change of one user does not ask them all again.
 */
export function touchedByUser(key: readonly unknown[], id: number, views: ReadonlySet<string>, cardTold: boolean): boolean {
  const [, view, at] = key;
  if (view === "list") return true;
  if (view === "pages") {
    if (key[4] === "head") return true;
    const sort = at && typeof at === "object" && "sort" in at ? (at as { sort?: unknown }).sort : undefined;
    return key[4] === "more" && (sort === "traffic" || sort === "expiry" || sort === "name");
  }
  return typeof view === "string" && views.has(view) && at === id && !(cardTold && view === "one");
}
