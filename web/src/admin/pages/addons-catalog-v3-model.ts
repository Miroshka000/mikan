// The catalog of addons v3 without its screen: which of its places a tab shows, how fresh they are, and
// what may be installed. The panel judges each version; the browser only passes that on.
import type { Schemas } from "../../api/client";
import type { ListedAddon } from "../../api/hooks/addons-v3";
import { localized } from "../../lib/localized";

export type CatalogV3 = Schemas["AddonCatalogView"];
export type CatalogV3Item = Schemas["AddonCatalogItem"];
export type CatalogPlace = Schemas["AddonPlaceView"];
type PlaceKind = CatalogPlace["kind"];

/** The registry has a tab of its own: mikan does not vouch for what is in it. */
const PLACES: Record<"catalog" | "community", readonly PlaceKind[]> = { catalog: ["catalog", "source"], community: ["registry"] };
export type CatalogV3Tab = keyof typeof PLACES;

const isAt = (p: CatalogPlace, i: CatalogV3Item): boolean => p.kind === i.kind && (p.source_id ?? 0) === (i.source_id ?? 0);

export const placeOf = (view: CatalogV3, item: CatalogV3Item): CatalogPlace | undefined => view.places.find((p) => isAt(p, item));

/** What a tab offers, by name, with the search in the name, the text, the ref or the source's title. */
export function itemsV3(view: CatalogV3, tab: CatalogV3Tab, q: string): CatalogV3Item[] {
  const needle = q.trim().toLowerCase();
  const holds = (i: CatalogV3Item) => [localized(i.name, i.ref), localized(i.description, ""), i.ref, placeOf(view, i)?.title ?? ""].some((s) => s.toLowerCase().includes(needle));
  return view.addons.filter((i) => PLACES[tab].includes(i.kind) && holds(i)).sort((a, b) => localized(a.name, a.ref).localeCompare(localized(b.name, b.ref)));
}

/**
 * What a tab says of its places: those out of date, those that could not be read, and whether its main
 * one has no addons v3 yet. A source with none is nothing to tell: most hold those of the older protocols.
 */
export function placesV3(view: CatalogV3, tab: CatalogV3Tab): { stale: CatalogPlace[]; failed: CatalogPlace[]; absent: boolean; reading: boolean } {
  const places = view.places.filter((p) => PLACES[tab].includes(p.kind));
  return {
    stale: places.filter((p) => p.state === "stale"),
    failed: places.filter((p) => p.state === "unread" && !!p.error),
    absent: places.some((p) => p.state === "absent" && p.kind !== "source"),
    reading: places.some((p) => p.state === "unread" && !p.error),
  };
}

/** Whether the place of an addon lets a version of it in now: only a fresh one does. */
export const isOpenPlace = (view: CatalogV3, item: CatalogV3Item): boolean => placeOf(view, item)?.state === "fresh";

/** The version of an addon to ask consent for: where the catalog shows it, or for the installation it updates. */
export function targetOf(item: CatalogV3Item, version: string, iid?: string): ListedAddon {
  return { kind: "listed", ref: item.ref, version, from: item.kind, source_id: item.source_id, iid };
}

/** The installations of an addon that are not of its last version. */
export const behind = (item: CatalogV3Item): CatalogV3Item["installed"] => item.installed.filter((own) => own.version !== item.version);
