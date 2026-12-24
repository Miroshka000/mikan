// What came of the update of the addons to v3, without its screen: which addons went over and which did
// not, the keys of the API found in their data with the admin's decision on each, and when the summary closes.
import { apiCodeText, type Schemas } from "../../../api/client";
import type { AddonBrief, AddonMigration } from "../../../api/hooks";
import { t, tMaybe } from "../../../i18n";
import { localized } from "../../../lib/localized";
import { reasonsOf, stateOf as installStateOf } from "../addon-install-model";

export type Moved = AddonMigration["addons"][number];
type Found = AddonMigration["found"][number];
type Outcome = Moved["outcome"];

/** Whether there is a summary to show: nothing was moved, or the admin has closed it. */
export const isShown = (m: AddonMigration | undefined): m is AddonMigration => !!m && m.state !== "none" && !m.dismissed;

const GROUPS = {
  moved: ["moved", "pending_consent", "replaced"],
  pending: ["pending"],
  stopped: ["stopped"],
  failed: ["failed"],
  leftover: ["leftover"],
  removed: ["removed"],
} as const satisfies Record<string, readonly Outcome[]>;
export type MovedGroup = keyof typeof GROUPS;

export const inGroup = (addons: readonly Moved[], group: MovedGroup): Moved[] => addons.filter((a) => (GROUPS[group] as readonly Outcome[]).includes(a.outcome));

/** The name of an addon among the installations; its id where it is none of them. */
export const nameOf = (iid: string, installs: readonly Pick<AddonBrief, "iid" | "name">[] | undefined): string => localized(installs?.find((i) => i.iid === iid)?.name, iid);

/** The versions an addon went between; an addon of the admin's own told none before v3. */
export const versionsOf = ({ from_version: from, to_version: to }: Moved): string => [from, to].filter(Boolean).join(" → ");

type Installed = Pick<AddonBrief, "iid" | "state" | "state_reason" | "degraded">;

/**
 * How an addon that went over stands where it does not work. The move is over once the panel has the
 * installation, whether or not the server could start it, and its way of paying is off all the same.
 */
export function troubleOf({ iid, outcome }: Moved, installs: readonly Installed[] | undefined): { state: string; why: string } | undefined {
  const install = outcome === "moved" || outcome === "replaced" ? installs?.find((i) => i.iid === iid) : undefined;
  if (!install) return undefined;
  const { tone, text } = installStateOf(install);
  return tone === "bad" ? { state: text, why: reasonsOf(install).join(" ") } : undefined;
}

/** What did not go over with an addon, and why. */
export function warningText({ code, field = "", reason }: Schemas["AddonMoveWarning"]): string {
  const text = t(`addonsMoved.warnings.${code}`, { field });
  return reason ? `${text} (${tMaybe(`addonsMoved.warningReason.${reason}`) ?? apiCodeText(reason)})` : text;
}

// The keys of the API.

/** A key wherever it was found: the decision is on the key, so its places are decided on together. */
export type FoundKey = Omit<Schemas["AddonFoundKey"], "decision"> & {
  /** The rows of all of its places, by which the panel takes the decision. */
  ids: number[];
  places: Pick<Found, "iid" | "source">[];
  /** `pending` holds the summary open; `open` may be decided on or not. */
  state: "pending" | "open" | "revoked" | "kept" | "gone";
};

function stateOf(rows: readonly Schemas["AddonFoundKey"][]): FoundKey["state"] {
  const decided = (decision: string) => rows.some((k) => k.decision === decision);
  if (!rows.some((k) => k.live)) return decided("revoked") ? "revoked" : "gone";
  if (decided("pending")) return "pending";
  return decided("kept") ? "kept" : "open";
}

function grouped<T>(list: readonly T[], keyOf: (item: T) => string): [string, T[]][] {
  const groups = new Map<string, T[]>();
  for (const item of list) groups.set(keyOf(item), [...(groups.get(keyOf(item)) ?? []), item]);
  return [...groups];
}

/** The keys among what was found, each once, those that wait for a decision first. */
export function foundKeys(found: readonly Found[]): FoundKey[] {
  const rows = found.flatMap(({ id, iid, source, key }) => (key ? [{ id, iid, source, key }] : []));
  // A key that is gone may have nothing left to tell it from another by.
  const byKey = grouped(rows, ({ id, key }) => (key.prefix ? JSON.stringify([key.prefix, key.name, key.scope]) : String(id)));
  const keys = byKey.flatMap(([, places]) => {
    const [first] = places;
    if (!first) return [];
    const { name, prefix, scope, live } = first.key;
    return [{ name, prefix, scope, live, ids: places.map((f) => f.id), places: places.map(({ iid, source }) => ({ iid, source })), state: stateOf(places.map((f) => f.key)) }];
  });
  const isWaiting = (k: FoundKey) => (k.state === "pending" ? 0 : k.state === "open" ? 1 : 2);
  return keys.sort((a, b) => isWaiting(a) - isWaiting(b));
}

/** Whether the admin may decide on a key: one that is gone, or that he has decided on, he may not here. */
export const isUndecided = (k: FoundKey): boolean => k.state === "pending" || k.state === "open";

/** What the admin ticked and unticked, by the first row of a key. */
export type Ticks = Readonly<Record<number, boolean>>;
export const tickId = (k: FoundKey): number => k.ids[0] ?? 0;

/** Ticked for him is a key that opens the whole API and lay in the data of an addon. One found by its address alone may be of his own script. */
export const isTicked = (k: FoundKey, ticks: Ticks): boolean => isUndecided(k) && (ticks[tickId(k)] ?? (k.scope === "full" && k.places.some((p) => p.source !== "address")));

/** The rows of the ticked keys and of the rest, among those still to be decided on. */
export function decisionOf(keys: readonly FoundKey[], ticks: Ticks): { revoke: number[]; keep: number[] } {
  const idsOf = (ticked: boolean) => keys.filter((k) => isUndecided(k) && isTicked(k, ticks) === ticked).flatMap((k) => k.ids);
  return { revoke: idsOf(true), keep: idsOf(false) };
}

/** Why the summary does not close yet, undefined when it does. */
export function openBecause(m: AddonMigration): "moving" | "keys" | undefined {
  if (m.state !== "done") return "moving";
  return foundKeys(m.found).some((k) => k.state === "pending") ? "keys" : undefined;
}

// The other credentials.

/** The other credentials of the panel that were found, by what they are. */
export function otherFound(found: readonly Found[]): { kind: string; iids: string[] }[] {
  const others = found.filter((f) => !f.key);
  return grouped(others, (f) => f.kind).map(([kind, rows]) => ({ kind, iids: [...new Set(rows.flatMap((f) => f.iid ?? []))] }));
}

export const kindText = (kind: string): string => tMaybe(`addonsMoved.kind.${kind}`) ?? kind;
