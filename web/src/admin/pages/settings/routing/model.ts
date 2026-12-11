import type { ApiError, Schemas } from "../../../../api/client";
import { tidyServers } from "./balance";

/** The routing of the built-in profile, the settings' or a simple template's: what the parts edit. */
export type Routes = Schemas["Routes"];
export type DNS = NonNullable<Routes["dns"]>;
export type List = NonNullable<Routes["lists"]>[number];
export type Mode = Schemas["SettingsView"]["sub_routing"];
export type SetRoutes = (f: (r: Routes) => Routes) => void;

/** The parts of the routing, each in the section's menu. The own profiles are the subscription templates. */
export const ROUTING_PARTS = ["mode", "lists", "rules", "dns", "advanced"] as const;
export type RoutingPart = (typeof ROUTING_PARTS)[number];

// As many own lists as the server takes (routing.MaxLists).
export const MAX_LISTS = 30;

/** The name of a list added: the first "list-N" no list has (the panel refuses a name twice, routes_list_name). */
export function freeListName(lists: readonly List[]): string {
  const taken = new Set(lists.map((l) => l.name));
  let n = 1;
  while (taken.has(`list-${n}`)) n++;
  return `list-${n}`;
}

/** A list with patch: one of rules of any kind (classical) leaves MRS, which holds only domains or addresses (routes_list_format). */
export function withListPatch(l: List, patch: Partial<List>): List {
  const next = { ...l, ...patch };
  return next.behavior === "classical" && next.format === "mrs" ? { ...next, format: "yaml" } : next;
}

export const MODES = [
  { id: "ru_direct", title: "settings.routingRuDirect", sub: "settings.routingRuDirectSub" },
  { id: "all", title: "settings.routingAll", sub: "settings.routingAllSub" },
  { id: "blocked", title: "settings.routingBlocked", sub: "settings.routingBlockedSub" },
] as const;

// Where a service or a list can go; the targets of servers (node:, inbound:, proto:) follow from
// the panel's nodes and connections (useServerTargets).
export const TARGETS = [
  { id: "", label: "settings.routesFollow" },
  { id: "vpn", label: "settings.routesVpn" },
  { id: "direct", label: "settings.routesDirect" },
  { id: "block", label: "settings.routesBlock" },
] as const;

// Ready DNS sets for the device (GitHub issue #70): the panel's own is the empty one.
export const DNS_PRESETS: { id: string; dns: DNS }[] = [
  { id: "panel", dns: {} },
  { id: "tunnel", dns: { nameserver: ["https://1.1.1.1/dns-query#PROXY", "https://8.8.8.8/dns-query#PROXY"], proxy_server_nameserver: ["1.1.1.1", "8.8.8.8"] } },
  {
    id: "ruYandex",
    dns: {
      nameserver: ["https://1.1.1.1/dns-query#PROXY", "https://8.8.8.8/dns-query#PROXY"],
      proxy_server_nameserver: ["77.88.8.8", "1.1.1.1"],
      policy: [
        { match: "+.ru", servers: ["https://77.88.8.8/dns-query"] },
        { match: "+.su", servers: ["https://77.88.8.8/dns-query"] },
        { match: "+.xn--p1ai", servers: ["https://77.88.8.8/dns-query"] },
      ],
    },
  },
];

/** Whether the code of a refusal of the routes is the server groups' (the common ones' or a
 * core's, routes_servers_xray): every other one is the lists'. */
export const serversRefused = (code: string | undefined) => (code ?? "").startsWith("routes_servers");

/** What partErrors reads of an ApiError: the texts, the codes and the values of its fields. */
type Refusal = Pick<ApiError, "fields" | "codes" | "values">;

/** A refusal of the save as the parts show it: the routes' text goes to the lists or to the server groups. */
type PartErrors = { lists?: string; rules?: string; badLine: number; servers?: { text: string; ofCore: boolean } };

/** The part a refusal of the server names, so a save from another part shows where it went wrong. */
export function partOf(e: Pick<ApiError, "fields" | "codes">): RoutingPart | null {
  if (e.fields.sub_rules) return "rules";
  if (serversRefused(e.codes.sub_routes)) return "advanced";
  if (e.fields.sub_routes) return "lists";
  return null;
}

/** Where each part shows a refusal of the routing's save; sentRules are the rules the save sent, rules the draft's. */
export function partErrors(e: Refusal | null, sentRules: string | undefined, rules: string): PartErrors {
  const errors = e?.fields ?? {};
  const routesCode = e?.codes.sub_routes;
  return {
    lists: serversRefused(routesCode) ? undefined : errors.sub_routes,
    rules: errors.sub_rules,
    // The line a refusal names is of the rules as they were sent: once they change, another rule may be on it.
    badLine: errors.sub_rules && typeof e?.values.sub_rules === "number" && sentRules === rules ? e.values.sub_rules : 0,
    servers: errors.sub_routes && serversRefused(routesCode) ? { text: errors.sub_routes, ofCore: routesCode !== "routes_servers" } : undefined,
  };
}

const serversEmpty = (servers: Routes["servers"]) => !servers?.auto && !servers?.interval && !servers?.no_countries && !servers?.mihomo && !servers?.singbox && !servers?.xray;
const tuneEmpty = (tune: Routes["tune"]) => !tune?.block_quic && !tune?.sniffer && !tune?.real_ip;
// Empty as the server's DNS.Empty() sees it: the default nameserver counts, though no field here shows it.
const dnsEmpty = (dns: Routes["dns"]) => !dns?.nameserver?.length && !dns?.proxy_server_nameserver?.length && !dns?.default_nameserver?.length && !dns?.policy?.length;

// What is empty is left out, as the server leaves it: a draft that was emptied again is not a change.
export function tidy(r: Routes): Routes {
  const out = { ...r };
  if (!Object.keys(out.services ?? {}).length) delete out.services;
  if (!out.direct?.length) delete out.direct;
  if (!out.lists?.length) delete out.lists;
  if (out.servers) out.servers = tidyServers(out.servers);
  if (serversEmpty(out.servers)) delete out.servers;
  if (tuneEmpty(out.tune)) delete out.tune;
  if (dnsEmpty(out.dns)) delete out.dns;
  return out;
}

const lines = (s: string) =>
  s
    .split("\n")
    .map((x) => x.trim())
    .filter(Boolean);

// "+.cn: https://dns.alidns.com/dns-query, 223.5.5.5" per line.
function parsePolicy(text: string): NonNullable<DNS["policy"]> {
  return lines(text).map((l) => {
    const [match = "", rest = ""] = l.split(/:\s+/, 2);
    return { match: match.trim(), servers: rest.split(",").map((x) => x.trim()).filter(Boolean) };
  });
}
const policyText = (p: DNS["policy"]) => (p ?? []).map((x) => `${x.match}: ${x.servers.join(", ")}`).join("\n");

/** The DNS of the device as the fields show it: a server a line, a policy a line. */
export type DnsText = { nameserver: string; proxy: string; policy: string };
export const dnsTextOf = (dns: DNS | undefined): DnsText => ({ nameserver: (dns?.nameserver ?? []).join("\n"), proxy: (dns?.proxy_server_nameserver ?? []).join("\n"), policy: policyText(dns?.policy) });
/** The DNS the fields' text stands for, over kept: what no field shows (the default nameserver, set over the API) stays. */
export const dnsOfText = (text: DnsText, kept?: DNS): DNS => ({ ...kept, nameserver: lines(text.nameserver), proxy_server_nameserver: lines(text.proxy), policy: parsePolicy(text.policy) });
