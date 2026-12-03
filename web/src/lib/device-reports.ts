// What the mikan apps report of a node's inbounds (#304), as the admin reads it: a network's
// operator and place, the failures in the panel's order of outcomes, the networks the most
// cut off first, and why the detector made an automatic change.
import type { Schemas } from "../api/client";
import { t } from "../i18n";
import { num } from "./format";

type ReportCounts = Schemas["ReportCounts"];
type NetworkReports = Schemas["NetworkReports"];
type AutoWhy = Schemas["AutoWhy"];

/** How a check ended, in the order the panel keeps them (devreport.Outcomes). */
export const OUTCOMES = ["ok", "timeout", "reset", "refused", "tls", "dns", "other"] as const;
export type Failure = Exclude<(typeof OUTCOMES)[number], "ok">;
const FAILURES = OUTCOMES.filter((o): o is Failure => o !== "ok");

/** The ways the checks failed and how many of each, in the panel's order; those with none are left out. */
export function failures(c: ReportCounts): { outcome: Failure; n: number }[] {
  return FAILURES.map((outcome) => ({ outcome, n: c[outcome] })).filter((f) => f.n > 0);
}

/** The same as the admin reads it: "timeout 5", "TLS 1". */
export function failureItems(c: ReportCounts): string[] {
  return failures(c).map((f) => `${t(`nodeReports.outcome.${f.outcome}`)} ${num(f.n)}`);
}

/** An operator key made of codes: MCC-MNC or an AS number. A key made of the name says no more than the name. */
const CODED_OPERATOR = /^(\d{3}-\d{2,3}|AS\d+)$/;

/**
 * An operator as the admin reads it, in two parts: the name (the key when the app gave none)
 * and the code beside it when the key is one; "" for what is not known.
 */
export function operatorParts(n: { operator: string; name?: string }): { name: string; code: string } {
  const name = n.name?.trim() ?? "";
  if (!n.operator || !CODED_OPERATOR.test(n.operator)) return { name: name || n.operator, code: "" };
  return name ? { name, code: n.operator } : { name: n.operator, code: "" };
}

/** An operator on one line: the name with its code, the name alone, or the key; "" when the app named none. */
export function operatorLabel(n: { operator: string; name?: string }): string {
  const { name, code } = operatorParts(n);
  return code ? `${name} (${code})` : name;
}

/** Where a network is, as its apps said: the region ("RU-MOW") when they named one, else the country ("RU"); "" unknown. */
export function placeLabel(n: { country?: string; region?: string }): string {
  return n.region || n.country || "";
}

const byText = (a = "", b = "") => (a < b ? -1 : a > b ? 1 : 0);

/** The panel's order of networks: the most cut off first, then the most failing, then the most working; ties by operator and place. */
export function compareNetworks(a: NetworkReports, b: NetworkReports): number {
  return (
    b.counts.blocked - a.counts.blocked ||
    b.counts.failed - a.counts.failed ||
    b.counts.ok - a.counts.ok ||
    byText(a.operator, b.operator) ||
    byText(a.country, b.country) ||
    byText(a.region, b.region)
  );
}

/** n of total in whole percent; 0 of nothing. */
export function percent(n: number, total: number): number {
  return total > 0 ? Math.round((100 * n) / total) : 0;
}

/** Why the detector made a change, a line each: what the devices' activity showed, what the apps reported, and the networks they reported from. None for a change it did not make. */
export function whyLines(w: AutoWhy | undefined): string[] {
  const lines: string[] = [];
  const a = w?.activity;
  if (a) lines.push(t("inbounds.why.activity", { n: a.blocked, total: a.blocked + a.reached, networks: a.networks }));
  const r = w?.reports;
  if (r) {
    const reports = t("inbounds.why.reports", { n: r.blocked, total: r.blocked + r.ok, networks: r.networks });
    lines.push(r.handshake > 0 ? `${reports} · ${t("inbounds.why.handshake", { pct: percent(r.handshake, r.blocked) })}` : reports);
    if (r.top.length > 0) {
      const list = r.top.map((n) => {
        const place = placeLabel(n);
        return `${operatorLabel(n)}${place ? ` · ${place}` : ""}: ${n.blocked}`;
      });
      lines.push(t("inbounds.why.top", { list: list.join("; ") }));
    }
  }
  return lines;
}
