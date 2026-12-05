// How an ingress list fares and the words for what the API says of it in codes. Apart from the
// requests (filter-lists.ts), so that it runs in the unit tests, which have no API client.
import type { Schemas } from "../../api/client";
import { tMaybe } from "../../i18n";
import { num } from "../../lib/format";

export type IngressList = Schemas["IngressListView"];
export type IngressLists = Schemas["IngressListsView"];

/** How a list fares: off, not downloaded yet, its last attempt failed, or downloaded. */
export type ListStatus = "off" | "waiting" | "failing" | "ok";

export function listStatus(l: IngressList): ListStatus {
  if (!l.enabled) return "off";
  if (!l.checked_at) return "waiting";
  return l.error ? "failing" : "ok";
}

export const STATUS_TONE: Record<ListStatus, "ok" | "warn" | "bad" | "off"> = { off: "off", waiting: "warn", failing: "bad", ok: "ok" };

/** Why the last download of a list failed, in words; a code this version has no text for as it is. */
export function failureText(l: IngressList, v: Pick<IngressLists, "max_networks" | "max_total">): string {
  if (!l.error) return "";
  return tMaybe(`filters.lists.fail.${l.error}`, { code: l.response_code, max: num(v.max_networks), total: num(v.max_total) }) ?? l.error;
}
