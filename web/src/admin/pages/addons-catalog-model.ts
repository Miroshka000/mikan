// The catalog tab without its screen: the entries of both catalogs as one kind of item, in their
// order, the search over them, how the two catalogs were read and what a card's button does.
import type { Schemas } from "../../api/client";
import { t } from "../../i18n";
import { localized } from "../../lib/localized";
import { stillLoading, type Kind, type ListRead, type Market, type MarketEntry } from "./market-common";

type Payments = Schemas["AddonsView"];
type ItemKind = Kind | "payment";

/** One entry of either catalog, as a card shows it. */
export type Item = {
  id: string;
  kind: ItemKind;
  name: string;
  text: string;
  version: string;
  homepage: string;
  installed: boolean;
  update: boolean;
  /** Protocol 2 only: what it asks for, and the entry the approval shows. */
  market?: MarketEntry;
};

const KIND_ORDER: ItemKind[] = ["bot", "payment", "ui", "generic"];

export function kindLabel(k: ItemKind): string {
  return k === "payment" ? t("addons.kindPayment") : t(`market.kind.${k}`);
}

export function toItem(e: Schemas["AddonCatalogEntry"] | MarketEntry, kind: ItemKind, market?: MarketEntry): Item {
  return { id: e.id, kind, name: localized(e.name, e.id), text: localized(e.description, ""), version: e.version, homepage: e.homepage, installed: e.installed, update: e.update, market };
}

/** Which catalog failed (not read, or read with its catalog's error), and whether one has not come yet. */
export function catalogLoad(market: ListRead<Market>, pay: ListRead<Payments>) {
  const m = market.data;
  const p = pay.data;
  return {
    payFailed: (pay.isError && !p) || !!p?.catalog_error,
    marketFailed: (market.isError && !m) || !!m?.catalog_error,
    loading: stillLoading(market, pay),
  };
}

/** Both catalogs as items: by kind, then by name. */
export function catalogItems(m: Market | undefined, p: Payments | undefined): Item[] {
  return [...(p?.catalog ?? []).map((e) => toItem(e, "payment")), ...(m?.catalog ?? []).map((e) => toItem(e, e.kind, e))].sort((a, b) => KIND_ORDER.indexOf(a.kind) - KIND_ORDER.indexOf(b.kind) || a.name.localeCompare(b.name));
}

/** The items with the search in their name, text, id, kind or source, whatever the case; all of them without one. */
export function searchItems(items: Item[], q: string): Item[] {
  const needle = q.trim().toLowerCase();
  return needle ? items.filter((i) => [i.name, i.text, i.id, kindLabel(i.kind), i.market?.origin?.title ?? ""].some((s) => s.toLowerCase().includes(needle))) : items;
}

/** What a card's button does: installs the addon, or updates it, or shows what its new build asks for beyond what it was allowed. */
export function actionLabel(i: Pick<Item, "installed" | "market">): string {
  if (!i.installed) return t("addons.install");
  return i.market?.wider ? t("addons.reviewPerms") : t("addons.update");
}
