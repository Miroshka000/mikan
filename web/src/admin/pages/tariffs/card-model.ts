// The words of a tariff's card: how long its term runs, its limits in a line, when its traffic
// is reset, and what it includes by name (its groups apart from the main traffic, its servers,
// the packages it gives). Pure, so the tests run in node.
import type { Inbound, Schemas, Tariff } from "../../../api/client";
import { t } from "../../../i18n";
import { bytes, days, months, termMonths } from "../../../lib/format";
import { nodeLabel } from "../../../lib/node-label";
import { modeShort } from "../pools";
import { modeOf } from "../user/device-mode";

type Node = Schemas["NodeInfo"];
type Package = Schemas["PackageView"];

/** What the cards name a tariff's groups, servers and gifts from; a list is undefined while it loads. */
export type TariffNames = {
  /** The server groups' names by id. */
  pools: Map<number, string>;
  packages: Package[] | undefined;
  nodes: Node[] | undefined;
  inbounds: Inbound[] | undefined;
};

/** How long a term on the tariff runs: days, or months up to the billing day. */
export function tariffTerm(tr: Tariff): string {
  if (!tr.duration_days) return t("time.forever");
  if (tr.billing_day != null) return t("tariffs.termToDay", { months: months(termMonths(tr.duration_days)), d: tr.billing_day });
  return days(tr.duration_days);
}

/** A tariff's limits in a line, as its card says them: the traffic, the term, the devices and a speed limit. */
export function tariffSummary(tr: Tariff): string {
  const parts = [
    tr.traffic_limit != null ? bytes(tr.traffic_limit) : t("users.unlimited"),
    tariffTerm(tr),
    tr.device_limit != null ? t(modeOf(tr) === "online" ? "deviceMode.shortOnline" : "userDrawer.devicesShort", { n: tr.device_limit }) : t("tariffs.devicesUnlimitedShort"),
    ...(modeOf(tr) === "bound" && tr.ip_limit != null && tr.ip_limit !== tr.device_limit ? [t("tariffs.ipLimitShort", { n: tr.ip_limit })] : []),
    ...(tr.speed_limit != null ? [t("tariffs.speedShort", { n: tr.speed_limit })] : []),
  ];
  return parts.join(" · ");
}

export function resetLabel(tr: Tariff): string {
  if (tr.reset_strategy === "month_start" && tr.billing_day != null) return t("tariffs.resetOnDay", { d: tr.billing_day });
  return t(`tariffs.resetLabel.${tr.reset_strategy}`);
}

/** A tariff's groups apart from the main traffic, by name: "WL 100 GB · Premium not included"; the ones on the main traffic are left out. */
export function groupsText(tr: Tariff, names: Map<number, string>): string {
  return tr.pools
    .filter((p) => p.mode !== "main" && names.has(p.pool_id))
    .map((p) => `${names.get(p.pool_id)} ${modeShort(p.mode, p.traffic_limit)}`)
    .join(" · ");
}

/**
 * The chosen servers by name: the nodes whole, then the single protocols. Nothing while the
 * lists load ("none chosen" would be untrue); one that is gone is named by its id.
 */
export function serversText(tr: Tariff, nodes: Node[] | undefined, inbounds: Inbound[] | undefined): string | null {
  if (!nodes || !inbounds) return null;
  const names = [
    ...tr.servers.nodes.map((id) => {
      const n = nodes.find((x) => x.id === id);
      return n ? nodeLabel(n) : `#${id}`;
    }),
    ...tr.servers.inbounds.map((id) => {
      const i = inbounds.find((x) => x.id === id);
      return i ? i.sub_name || i.title : `#${id}`;
    }),
  ];
  return names.length ? names.join(", ") : t("servers.none");
}

/** The names of the packages the tariff gives with every payment; one not in the list (gone, or not loaded) is left out. */
export function giftNames(tr: Tariff, packages: Package[] | undefined): string {
  return tr.gifts.map((id) => packages?.find((p) => p.id === id)?.name).filter(Boolean).join(", ");
}
