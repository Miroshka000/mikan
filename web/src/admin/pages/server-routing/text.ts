// The words of the server's routing: a way out and a member of a group by name, a condition of
// a rule in short, what still refers to something the admin deletes. Kept apart from model.ts,
// which stays free of runtime imports so the tests run in node.
import { ApiError, type Inbound, type Schemas } from "../../../api/client";
import { t, tMaybe } from "../../../i18n";
import { nodeLabel } from "../../../lib/node-label";
import { probeReason } from "../node-cascade-exit";
import { firstCondition, parseMember, type Chip, type ChipKind, type ExtType, type Group, type Member, type Outbound, type Rule, type RuleMatch, type Target } from "./model";

type Node = Schemas["NodeInfo"];

/** What the names of the routing's ways out and of a rule's conditions are read from. */
export type Names = {
  nodes: readonly Node[];
  groups: readonly Group[];
  outbounds: readonly Outbound[];
  inbounds?: readonly Inbound[];
  /** The names of clients the page knows, by id: the API gives a rule's clients by id alone. */
  users?: Readonly<Record<string, string>>;
  tariffs?: readonly { id: number; name: string }[];
  clientGroups?: readonly { id: number; name: string }[];
};

/** A rule's name for the admin: its own, or its place in the profile. */
export const ruleName = (r: Pick<Rule, "name">, place: number): string => r.name || t("serverRouting.rules.numbered", { n: place });

/** Where an external proxy is: «proxy.example.com:1080», an IPv6 address in brackets. */
export const extAddress = (o: Pick<Outbound, "server" | "port">): string => `${o.server.includes(":") ? `[${o.server}]` : o.server}:${o.port}`;

/**
 * Why the check of an external proxy found no way out: what to look at among the proxy's
 * fields where the node names it, the words of every check else. A server that closed the
 * connection points at other fields by the type.
 */
export function extProbeReason(type: ExtType, code: string | undefined): string {
  if (code === "proxy_closed") return t(`serverRouting.outbounds.probeErr.proxy_closed.${type}`);
  return (code ? tMaybe(`serverRouting.outbounds.probeErr.${code}`) : undefined) ?? probeReason(code);
}

/** What a rule's row shows: its own name, else its conditions in short. */
export const ruleLabel = (r: Pick<Rule, "name" | "match">, n: Names): string => r.name || conditionShort(r.match, n);

/** Something a rule or a group names that is gone: «#12». */
const gone = (id: number | undefined) => t("serverRouting.gone", { id: id ?? 0 });

export function nodeName(nodes: readonly Node[], id: number | undefined): string {
  const n = nodes.find((x) => x.id === id);
  return n ? nodeLabel(n) : gone(id);
}

/** A way out in a word or two: «Напрямую», «WARP», «Блокировать», a node's, a group's or a proxy's name. */
export function targetLabel(target: Target, n: Names): string {
  switch (target.kind) {
    case "direct":
      return t("serverRouting.target.direct");
    case "warp":
      return "WARP";
    case "reject":
      return t("serverRouting.target.reject");
    case "node":
      return nodeName(n.nodes, target.id);
    case "group":
      return n.groups.find((g) => g.id === target.id)?.name ?? gone(target.id);
    case "ext":
      return n.outbounds.find((o) => o.id === target.id)?.name ?? gone(target.id);
  }
}

export function memberLabel(m: Member, n: Names): string {
  switch (m.kind) {
    case "warp":
      return "WARP";
    case "direct":
      return t("serverRouting.target.direct");
    case "node":
      return nodeName(n.nodes, m.id);
    case "ext":
      return n.outbounds.find((o) => o.id === m.id)?.name ?? gone(m.id);
  }
}

/** A group's members in their order, by name: «Нидерланды-1 → EU-proxy → Напрямую». */
export const membersText = (g: Group, n: Names): string =>
  g.members
    .map((m) => {
      const p = parseMember(m);
      return p ? memberLabel(p, n) : m;
    })
    .join(" → ");

/** One entry of a condition as the page shows it: an id by its name, the network in capitals. */
function entryText(kind: ChipKind, v: string | number, n: Names): string {
  const id = Number(v);
  switch (kind) {
    case "network":
      return String(v).toUpperCase();
    case "inbound":
      return n.inbounds?.find((i) => i.id === id)?.name ?? gone(id);
    case "user":
      return n.users?.[String(id)] ?? gone(id);
    case "group":
      return n.clientGroups?.find((g) => g.id === id)?.name ?? gone(id);
    case "tariff":
      return n.tariffs?.find((x) => x.id === id)?.name ?? gone(id);
    default:
      return String(v);
  }
}

/** A chip in words: «с поддоменами: youtube.com, googlevideo.com +3»; the network alone: «UDP». */
export function chipText(c: Chip, n: Names): string {
  const values = c.shown.map((v) => entryText(c.kind, v, n)).join(", ") + (c.more ? ` +${c.more}` : "");
  return c.kind === "network" ? values : `${t(`serverRouting.chip.${c.kind}`)}: ${values}`;
}

/** A rule's conditions in a few characters, for a line of the topology: «geosite:youtube +2», «не :25», «всё». */
export function conditionShort(m: RuleMatch, n: Names): string {
  const first = firstCondition(m);
  if (!first) return t("serverRouting.chip.all");
  const value = entryText(first.kind, first.value, n);
  const head = first.kind === "geosite" || first.kind === "geoip" ? `${first.kind}:${value}` : first.kind === "port" ? `:${value}` : value;
  const text = first.rest ? `${head} +${first.rest}` : head;
  return m.invert ? t("serverRouting.chip.not", { what: text }) : text;
}

/**
 * What still names the thing the admin deletes (409 routing_in_use), in words, one line a
 * reference: a rule, a group, a node. Null for any other refusal.
 */
export function inUseRefs(e: unknown): string[] | null {
  return e instanceof ApiError && e.status === 409 && e.detail === "routing_in_use" ? e.messages : null;
}
