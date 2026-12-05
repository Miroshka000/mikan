// The form of a node's settings without its screen: what it starts from, which tab each field is
// on, what Save sends and what the form refuses before it sends anything; and the node's SNI
// router as the panel sets it up. The tabs (edit-*.tsx, cert-tab.tsx, sni-summary.tsx) draw it.
import type { NodeMode, Schemas } from "../../../api/client";
import { MAX_TAGS, parseTags } from "../../../components/tags";
import { t, type Key } from "../../../i18n";
import { maskedAs } from "../../../lib/format";
import { billingBody, billingForm, type BillingForm } from "./billing";
import { countryValid, ipv6Form, ipv6Patch, nodeCountry, type IPv6Form } from "./ipv6-fields";

type Node = Schemas["NodeInfo"];
type Inbound = Schemas["InboundView"];
type Patch = Schemas["PatchNodeInputBody"];
type Balance = Schemas["SetNodeBalanceInputBody"];
export type FrontPage = Node["front_page"];

/** The tabs of a node's settings in their order. */
export const NODE_TABS = ["main", "network", "cert", "balance"] as const;
export type NodeTab = (typeof NODE_TABS)[number];

export const MODE_OPTIONS: { value: NodeMode; labelKey: Key }[] = [
  { value: "auto", labelKey: "nodes.mode.auto" },
  { value: "manual", labelKey: "nodes.mode.manual" },
  { value: "expert", labelKey: "nodes.mode.expert" },
];

/** As many addresses and ports as the API takes (maxItems of api_allow and own_ports). */
const MAX_API_ALLOW = 16;
const MAX_OWN_PORTS = 16;
/** The widest channel the API takes, Mbit/s each way. */
const CHANNEL_MAX_MBPS = 100_000;
const PORT_MAX = 65_535;
/** The key prefix of the admin's own fields in the API's errors. */
export const CUSTOM_FIELDS = "custom_fields.";

/** The form as it is edited: numbers and lists as typed; custom holds only the own fields the admin touched. */
export type NodeForm = IPv6Form & {
  name: string;
  public_name: string;
  host: string;
  domain: string;
  enabled: boolean;
  mode: NodeMode;
  create_defaults: boolean;
  in_auto: boolean;
  tags: string;
  custom: Record<string, string>;
  fair_share: boolean;
  channel: string;
  http_redirect: boolean;
  sni_router: boolean;
  sni_by_key: boolean;
  front_page: FrontPage;
  api_lockdown: boolean;
  api_allow: string;
  own_ports: string;
  group: string;
  capacity: string;
  billing: BillingForm;
};

/** What each tab of the form gets. */
export type TabProps = {
  form: NodeForm;
  /** Changes the form and drops the errors of the fields named, and of those under them. */
  edit: (patch: Partial<NodeForm> | ((f: NodeForm) => Partial<NodeForm>), ...clear: string[]) => void;
  errors: Record<string, string>;
  /** The node the form started from: what Save compares the form with. */
  start: Node;
  /** The node as the panel reports it now: its states and the problems of its ports. */
  node: Node;
};

export function nodeForm(n: Node): NodeForm {
  return {
    name: n.name,
    public_name: n.public_name,
    // The server as it was given, not the address for clients (its domain when it has one):
    // the field saves the server.
    host: n.server_host,
    domain: n.domain,
    enabled: n.enabled,
    mode: n.mode,
    create_defaults: false,
    in_auto: n.in_auto,
    tags: n.tags.join(", "),
    custom: {},
    fair_share: n.fair_share,
    channel: n.channel_mbps != null ? String(n.channel_mbps) : "",
    http_redirect: n.http_redirect,
    sni_router: n.sni_router,
    sni_by_key: n.sni_by_key,
    front_page: n.front_page,
    api_lockdown: n.api_lockdown,
    api_allow: n.api_allow.join(", "),
    own_ports: n.own_ports.join(", "),
    group: n.balance_group,
    capacity: n.capacity != null ? String(n.capacity) : "",
    billing: billingForm(n.billing),
    ...ipv6Form(n),
  };
}

/** The tab of each field the form or the API may name, by the first part of its key. */
const FIELD_TABS = new Map<string, NodeTab>(
  Object.entries({
    name: "main",
    public_name: "main",
    tags: "main",
    custom_fields: "main",
    host: "main",
    mode: "main",
    create_defaults: "main",
    country: "main",
    enabled: "main",
    in_auto: "main",
    channel_mbps: "network",
    fair_share: "network",
    http_redirect: "network",
    sni_router: "network",
    sni_by_key: "network",
    front_page: "network",
    api_lockdown: "network",
    api_allow: "network",
    own_ports: "network",
    ipv6_host: "network",
    egress_ip_version: "network",
    domain: "cert",
    cert: "cert",
    key: "cert",
    group: "balance",
    capacity: "balance",
    billing: "balance",
  } satisfies Record<string, NodeTab>),
);

/** The tab a field is on, by the key the API gives it ("billing.pay_date", "custom_fields.ram", "own_ports[2]"); null for none of the form's. */
export function fieldTab(key: string): NodeTab | null {
  return FIELD_TABS.get(key.split(/[.[]/, 1)[0] ?? key) ?? null;
}

/** The API's field errors keyed as the form keys them: an item's index dropped ("own_ports[2]" is own_ports), the first error of a field kept. */
export function formErrors(fields: Record<string, string>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(fields)) out[k.replace(/\[\d+\]/g, "")] ??= v;
  return out;
}

/** The tabs with an error, in their order. */
export function errorTabs(errors: Record<string, string>): NodeTab[] {
  const marked = new Set(Object.keys(errors).map(fieldTab));
  return NODE_TABS.filter((tab) => marked.has(tab));
}

/** The tab to show once errors came: the one on screen while it has one of them, else the first that has one. */
export function tabForErrors(errors: Record<string, string>, current: NodeTab): NodeTab {
  const tabs = errorTabs(errors);
  return tabs.includes(current) ? current : (tabs[0] ?? current);
}

/** The fields whose errors the tabs show under them. */
const INLINE = new Set([
  "name",
  "public_name",
  "tags",
  "host",
  "mode",
  "country",
  "channel_mbps",
  "api_allow",
  "own_ports",
  "front_page",
  "ipv6_host",
  "egress_ip_version",
  "domain",
  "group",
  "billing.provider",
  "billing.pay_date",
  "billing.remind_days",
  "billing.traffic_limit",
  "billing.reset_day",
  "billing.traffic_alert",
]);

/** The errors no field shows (a switch's, a field the form does not have): the banner over the tabs says them, so none is lost. */
export function looseErrors(errors: Record<string, string>): string[] {
  return Object.entries(errors).flatMap(([k, v]) => (INLINE.has(k) || k.startsWith(CUSTOM_FIELDS) ? [] : [v]));
}

/** The errors under a prefix, by the rest of their key: custom_fields.ram is ram. */
export function errorsUnder(errors: Record<string, string>, prefix: string): Record<string, string> {
  return Object.fromEntries(Object.entries(errors).flatMap(([k, v]) => (k.startsWith(prefix) ? [[k.slice(prefix.length), v]] : [])));
}

/** The errors without the fields named and those under them: billing drops billing.pay_date too. */
export function withoutErrors(errors: Record<string, string>, fields: readonly string[]): Record<string, string> {
  return Object.fromEntries(Object.entries(errors).filter(([k]) => !fields.some((f) => k === f || k.startsWith(`${f}.`))));
}

/** What Save sends: the node's PATCH, and the PUT of its balance when that changed. */
export type NodeSave = { body: Patch; balance?: Balance };

/** The form's values once they passed its checks. */
type Checked = { tags: string[]; channel?: number; allow: string[]; ports: number[]; billing: Schemas["NodeBilling"]; balance?: Balance };

/** The words of a list field: "53, 853" and "53 853" are two. */
const words = (s: string) => s.split(/[\s,;]+/).filter(Boolean);

/** The channel to send: none while the field is empty and the fair share off, null when it is wrong. */
function channelOf(f: NodeForm): number | undefined | null {
  if (!f.channel.trim() && !f.fair_share) return undefined;
  const mbps = Number(f.channel);
  return Number.isInteger(mbps) && mbps >= 1 && mbps <= CHANNEL_MAX_MBPS ? mbps : null;
}

/** The server's open ports, or the error of the field. */
function ownPortsOf(s: string): number[] | string {
  const list = words(s);
  if (list.some((p) => !/^\d{1,5}$/.test(p) || Number(p) < 1 || Number(p) > PORT_MAX)) return t("nodes.ownPortsInvalid");
  if (list.length > MAX_OWN_PORTS) return t("nodes.ownPortsMany");
  return list.map(Number);
}

/** The balance to PUT when it changed; an error when the places are no whole number from 1. */
function balanceOf(start: Node, f: NodeForm): { balance?: Balance } | { error: string } {
  const group = f.group.trim();
  const capacity = group && f.capacity.trim() ? Number(f.capacity) : undefined;
  if (capacity !== undefined && (!Number.isInteger(capacity) || capacity < 1)) return { error: t("balance.capacityErr") };
  const changed = group !== start.balance_group || (capacity ?? null) !== (start.capacity ?? null);
  return changed ? { balance: { group, capacity } } : {};
}

/** Every check of the form at once, so each tab with a wrong field gets its mark. */
function check(start: Node, f: NodeForm): Checked | { errors: Record<string, string> } {
  const errors: Record<string, string> = {};
  const tags = parseTags(f.tags);
  if (tags.length > MAX_TAGS) errors.tags = t("tags.many", { n: MAX_TAGS });
  const channel = channelOf(f);
  if (channel === null) errors.channel_mbps = t("nodes.channelErr");
  // The addresses are checked by the panel; here only how many there are.
  const allow = words(f.api_allow);
  if (!start.local && allow.length > MAX_API_ALLOW) errors.api_allow = t("nodes.apiAllowMany");
  const ports = ownPortsOf(f.own_ports);
  if (typeof ports === "string") errors.own_ports = ports;
  if (nodeCountry(start).supported && !countryValid(f.country)) errors.country = t("nodes.edit.countryErr");
  const billing = billingBody(f.billing);
  if ("errors" in billing) Object.assign(errors, billing.errors);
  const balance = balanceOf(start, f);
  if ("error" in balance) errors.group = balance.error;
  if (channel === null || typeof ports === "string" || "errors" in billing || "error" in balance || Object.keys(errors).length > 0) return { errors };
  return { tags, channel, allow, ports, billing: billing.body, balance: balance.balance };
}

function patchOf(start: Node, f: NodeForm, c: Checked, customFields: Record<string, string> | undefined): Patch {
  const body: Patch = { public_name: f.public_name.trim(), enabled: f.enabled, mode: f.mode, in_auto: f.in_auto, fair_share: f.fair_share, tags: c.tags, own_ports: c.ports, sni_router: f.sni_router, sni_by_key: f.sni_by_key, billing: c.billing };
  if (customFields) body.custom_fields = customFields;
  if (f.mode === "auto" && f.create_defaults) body.create_defaults = true;
  // A node without a name of its own (the panel's, shown as "Own node") keeps none: an empty
  // field is no new name, and saving the rest must not fail on it.
  if (f.name.trim() || start.name) body.name = f.name.trim();
  if (c.channel !== undefined) body.channel_mbps = c.channel;
  // The panel's own node follows the panel's address, and the panel reaches it over its socket.
  if (!start.local) {
    body.host = f.host.trim();
    body.domain = f.domain.trim();
    body.http_redirect = f.http_redirect;
    body.api_lockdown = f.api_lockdown;
    body.api_allow = c.allow;
  }
  // Only a change: a page the form did not touch stays as the server has it, the admin's own
  // site too, even while the panel has none saved (the server refuses "custom" then).
  if (f.front_page !== start.front_page) body.front_page = f.front_page;
  // The IPv6 fields and the country go only to a server that has them, only when changed.
  return Object.assign(body, ipv6Patch(start, f));
}

/**
 * What Save sends for a form opened on start, or every error the form finds before it sends
 * anything (keyed as the API keys them). customFields: the own fields the admin changed (changedFields).
 */
export function nodeSave(start: Node, f: NodeForm, customFields: Record<string, string> | undefined): NodeSave | { errors: Record<string, string> } {
  const c = check(start, f);
  if ("errors" in c) return c;
  return c.balance ? { body: patchOf(start, f, c, customFields), balance: c.balance } : { body: patchOf(start, f, c, customFields) };
}

// The shared 443 (#352): where the node's SNI router hands each name, for the summary of the
// network tab.

/** A name the router gets that no protocol's route holds. */
export type SniName = { kind: "domain"; name: string } | { kind: "none" } | { kind: "other" };

/**
 * Where the router hands a connection: a REALITY protocol (it passes a stranger on to its site),
 * the protocol whose clients come through a CDN or a proxy, the node's front page, or nowhere.
 */
export type SniTarget = { kind: "reality"; inbound: Inbound; site: string } | { kind: "proxied"; inbound: Inbound } | { kind: "page"; page: Exclude<FrontPage, ""> } | { kind: "closed" };

/** A routed protocol now: its listener failed, another one asks for its name, no name leads to it, not checked yet, or fine. */
type SniStatus = "error" | "clash" | "nameless" | "unknown" | "ok";

export type SniRoute = { inbound: Inbound; names: string[]; status: SniStatus };
export type SniFallback = { names: SniName[]; to: SniTarget };
type SniPlan = { routes: SniRoute[]; fallback: SniFallback[] };

const isReality = (i: Inbound) => i.dest !== undefined || i.server_names !== undefined;
const hostName = (s: string) => s.trim().toLowerCase().replace(/\.$/, "");
const targetKey = (to: SniTarget) => (to.kind === "page" ? `page:${to.page}` : to.kind === "closed" ? to.kind : `${to.kind}:${to.inbound.id}`);

/** The names the router sends to a protocol: a REALITY one's server names, else the name its clients send (their own SNI, or the node's domain). */
function routeNames(i: Inbound, domain: string): string[] {
  if (isReality(i)) return i.server_names ?? [];
  const name = i.client.sni || domain;
  return name ? [name] : [];
}

/** fallback: the protocol takes the names nobody else holds, so it needs none of its own. */
function routeStatus(i: Inbound, names: string[], fallback: boolean): SniStatus {
  if (i.status === "error") return "error";
  if (i.sni_clash) return "clash";
  if (names.length === 0 && !fallback) return "nameless";
  return i.status === "unknown" ? "unknown" : "ok";
}

/** The rows of the names no route holds, those that go to one place in one row. */
function fallbackRows(domain: string, taken: Set<string>, other: SniTarget, nameless: SniTarget, stub: SniTarget | null): SniFallback[] {
  const rows: SniFallback[] = [];
  const add = (name: SniName, to: SniTarget) => {
    const row = rows.find((r) => targetKey(r.to) === targetKey(to));
    if (row) row.names.push(name);
    else rows.push({ names: [name], to });
  };
  if (domain && !taken.has(hostName(domain))) add({ kind: "domain", name: domain }, stub ?? other);
  add({ kind: "none" }, nameless);
  add({ kind: "other" }, other);
  return rows;
}

/**
 * The node's SNI router as the panel sets it up (nodesync.sniRouter): its enabled protocols
 * behind the shared 443 in the order of their ids, each by the names its clients send. Any other
 * name goes to the first protocol whose clients come through a CDN or a proxy, else to the first
 * REALITY one, else to the front page, else nowhere. With a front page the node's own domain
 * (unless a protocol holds it) and a request without a name get the page, the nameless ones
 * staying with the CDN's protocol when there is one.
 */
export function sniPlan(node: Pick<Node, "id" | "domain">, inbounds: readonly Inbound[], page: FrontPage): SniPlan {
  const routed = inbounds.filter((i) => i.node_id === node.id && i.enabled && i.sni443 && i.sni443_possible).sort((a, b) => a.id - b.id);
  const reality = routed.find(isReality);
  const proxied = routed.find((i) => !isReality(i) && i.client.server !== "");
  const stub: SniTarget | null = page ? { kind: "page", page } : null;
  const other: SniTarget = proxied ? { kind: "proxied", inbound: proxied } : reality ? { kind: "reality", inbound: reality, site: maskedAs({ dest: reality.dest }) } : (stub ?? { kind: "closed" });
  const fallbackId = other.kind === "proxied" || other.kind === "reality" ? other.inbound.id : null;
  const routes = routed.map((i) => {
    const names = routeNames(i, node.domain);
    return { inbound: i, names, status: routeStatus(i, names, i.id === fallbackId) };
  });
  const taken = new Set(routes.flatMap((r) => r.names.map(hostName)));
  return { routes, fallback: fallbackRows(node.domain, taken, other, stub && !proxied ? stub : other, stub) };
}
