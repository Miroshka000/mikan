// What an addon did, as the panel counted it, without its screen: the hours put together into the
// reader's days, the hosts in their order, and the limit of the traffic outside he types.
import { ApiError, codeText, type Schemas } from "../../api/client";
import { ADDON_SCOPES } from "../../gen/addons";
import { t, tMaybe } from "../../i18n";
import { inputDateTime, num } from "../../lib/format";
import { localized } from "../../lib/localized";

export type Activity = Schemas["AddonActivityView"];
export type EgressLimit = Schemas["AddonEgressLimitView"];
type Words = { ru: string; en: string };
type Hour = Schemas["AddonHourView"];
type Host = Schemas["AddonHostView"];

export const PERIODS = [1, 7, 30] as const;
export type Period = (typeof PERIODS)[number];

export type Day = Pick<Hour, "objects" | "refused" | "messages" | "bytes"> & {
  /** The local date, and the last hour of it with anything in it. */
  date: string;
  at: string;
};

/** The hours by the days of the reader's own clock, the latest first; a day with nothing in it is not there. */
export function daysOf(hours: readonly Hour[]): Day[] {
  const days = new Map<string, Day>();
  for (const { hour, objects, refused, messages, bytes } of hours) {
    if (objects + refused + messages + bytes === 0) continue;
    const date = inputDateTime(hour).slice(0, "yyyy-mm-dd".length);
    const day = days.get(date) ?? { date, at: hour, objects: 0, refused: 0, messages: 0, bytes: 0 };
    days.set(date, {
      date,
      at: hour > day.at ? hour : day.at,
      objects: day.objects + objects,
      refused: day.refused + refused,
      messages: day.messages + messages,
      bytes: day.bytes + bytes,
    });
  }
  return [...days.values()].sort((a, b) => (a.date < b.date ? 1 : -1));
}

/** Nothing at all was counted: what only one card shows, a change or a refused host, counts as well. */
export const isIdle = (a: Pick<Activity, "hours" | "changes" | "reads" | "refusals" | "messages" | "hosts">): boolean =>
  daysOf(a.hours).length + a.changes.items.length + a.reads.length + a.refusals.length + a.messages.length + a.hosts.length === 0;

/** What is read of payments goes under the point of the adapter, which is no permission. */
const PAYMENTS = "payment.provider";

/** What the addon read under: the contract's words for a permission, the name itself for one a later panel brings. */
export const readTitle = (scope: string): string =>
  scope === PAYMENTS ? t("addonActivity.people.payments") : localized((ADDON_SCOPES as Record<string, { title: Words } | undefined>)[scope]?.title, scope);

const traffic = (h: Host) => h.up + h.down;

/** The hosts with the most traffic first, then those the addon was refused the most, then by name. */
export const hostsInOrder = (hosts: readonly Host[]): Host[] =>
  [...hosts].sort((a, b) => traffic(b) - traffic(a) || b.failed - a.failed || a.host.localeCompare(b.host, "en") || a.port - b.port);

/** A host as its row names it. */
export function hostText({ host, port }: Pick<Host, "host" | "port">): string {
  if (host === "other") return t("addonActivity.hosts.other");
  return port === 0 || port === 443 ? host : `${host}:${port}`;
}

/** Why a connection did not go through; the code itself for one a later panel brings. */
export const failureText = (code: string): string => tMaybe(`addonActivity.failure.${code}`) ?? code;

/** The operation of a refusal as its row names it. */
export const operationText = (operation: string): string => (operation === "other" ? t("addonActivity.refusals.other") : operation);

const REFUSED = "refused:";

/** What the addon did as the bot. */
export const messageText = (kind: string): string =>
  kind.startsWith(REFUSED) ? t("addonActivity.messages.refused", { code: kind.slice(REFUSED.length) }) : (tMaybe(`addonActivity.messages.${kind}`) ?? kind);

/** Reads the limit the admin typed; an error in words for one the panel would not take. */
export function readLimit(text: string, { tier_mib_per_day: tier }: EgressLimit): { mib: number } | { error: string } {
  const typed = text.replace(/\s/g, "");
  const mib = Number(typed);
  if (!/^\d+$/.test(typed) || mib > tier) return { error: t("addonActivity.limit.range", { max: num(tier) }) };
  return { mib };
}

/** Whether the panel asks the password for the change: for more than the admin left, of critical permissions. `null` is all the tier gives. */
export const limitAsksPassword = ({ lowered_to: left, requires_reauth }: EgressLimit, mib: number | null): boolean =>
  requires_reauth && left != null && (mib === null || mib > left);

export type LimitRefusal = { limit?: string; reauth: { password?: string; totp?: string }; loose?: string };

export function limitRefusalOf(e: unknown): LimitRefusal {
  const out: LimitRefusal = { reauth: {} };
  if (!(e instanceof ApiError)) return { ...out, loose: codeText(e) };
  if (e.detail === "permissions_changed") return { ...out, loose: t("addonActivity.limit.changed") };
  for (const { field, text } of e.refusals) {
    if (field === "password" || field === "totp") out.reauth[field] = text;
    else out.limit = text;
  }
  return e.refusals.length === 0 ? { ...out, loose: codeText(e) } : out;
}
