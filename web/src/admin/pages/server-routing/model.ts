// The server's routing as data: the forms of a rule, a group of ways out and an external proxy
// and the API's bodies they make, a rule's conditions in short, the targets and the members of
// a group as the selects keep them, and the order of a node's profiles. Pure, so the tests run
// in node: names and words come from the caller.
import type { Schemas } from "../../../api/client";

export type Outbound = Schemas["EgressOutbound"];
export type OutboundInput = Schemas["EgressOutboundInput"];
export type ExtType = Outbound["type"];
export type ExtSettings = Schemas["ExtSettings"];
export type Group = Schemas["EgressGroup"];
export type GroupInput = Schemas["EgressGroupInput"];
export type Strategy = Group["strategy"];
export type Balance = Group["lb_strategy"];
export type Profile = Schemas["RoutingProfile"];
export type Rule = Schemas["RoutingRule"];
export type RuleInput = Schemas["RoutingRuleInput"];
export type RuleMatch = Schemas["RuleMatch"];
export type TargetKind = Rule["target_kind"];
/** A profile a node runs, at its place in the node's list. */
export type Assigned = Schemas["NodeProfile"];

/** The entries of all of a rule's lists together (domain.MaxRuleEntries). */
export const MAX_RULE_ENTRIES = 1000;
/** The profiles a node runs at most (domain.MaxNodeProfiles). */
export const MAX_NODE_PROFILES = 16;
/** The members of a group at most (domain.MaxGroupMembers). */
export const MAX_GROUP_MEMBERS = 32;
/** The characters of a name at most: a profile's, a rule's, a group's, a proxy's (domain.MaxRoutingName). */
const MAX_NAME = 64;

// ---------- lists typed one entry a line ----------

/**
 * A list typed one entry a line. Commas, semicolons and spaces split too: no entry of a rule
 * holds one, and a list pasted in a row comes apart the same way. The repeated and the empty
 * are left out; the panel puts each entry in its canonical form.
 */
export function parseEntries(text: string): string[] {
  return [...new Set(text.split(/[\s,;]+/).filter(Boolean))];
}

const entriesText = (list: readonly string[] | undefined): string => (list ?? []).join("\n");

/** A list for a body: only with entries, as the API reads a missing list as none. */
const some = <T>(list: readonly T[]): T[] | undefined => (list.length ? [...list] : undefined);

/** A whole number of a field: undefined when it is empty (the API's default), null when it is no number in [min, max]. */
export function numberField(s: string, min: number, max: number): number | undefined | null {
  const v = s.trim();
  if (!v) return undefined;
  if (!/^\d{1,9}$/.test(v)) return null;
  const n = Number(v);
  return n >= min && n <= max ? n : null;
}

/**
 * The protocols a rule names that are gone (deleted since it was saved): the panel refuses a rule
 * that names one, so the form shows them to take out. None while the protocols load.
 */
export function goneInbounds(ids: readonly number[], inbounds: readonly { id: number }[] | undefined): number[] {
  if (!inbounds) return [];
  const present = new Set(inbounds.map((i) => i.id));
  return ids.filter((id) => !present.has(id));
}

// ---------- targets and members ----------

/** Where a rule sends traffic: a way out of the node itself, or a node, a proxy or a group by id. */
export type Target = { kind: TargetKind; id?: number };

export const takesId = (k: TargetKind): boolean => k === "node" || k === "ext" || k === "group";

/** A target as a select keeps it: "direct", "warp", "reject", or "node:<id>", "ext:<id>", "group:<id>". */
export const targetValue = (t: Target): string => (takesId(t.kind) ? `${t.kind}:${t.id ?? 0}` : t.kind);

export function parseTarget(v: string): Target | null {
  if (v === "direct" || v === "warp" || v === "reject") return { kind: v };
  const m = /^(node|ext|group):([1-9]\d{0,15})$/.exec(v);
  return m ? { kind: m[1] as TargetKind, id: Number(m[2]) } : null;
}

export const ruleTarget = (r: Pick<Rule, "target_kind" | "target_id">): Target => (takesId(r.target_kind) ? { kind: r.target_kind, id: r.target_id } : { kind: r.target_kind });

export const sameTarget = (a: Target, b: Target): boolean => a.kind === b.kind && (!takesId(a.kind) || a.id === b.id);

const ROUTE_KINDS = { NODE: "node", EXT: "ext", GRP: "group" } as const;

/** A way out as a node's config names it (DIRECT, WARP, REJECT, NODE-<id>, EXT-<id>, GRP-<id>); null for anything else. */
export function routeTarget(name: string): Target | null {
  if (name === "DIRECT" || name === "WARP" || name === "REJECT") return { kind: name === "DIRECT" ? "direct" : name === "WARP" ? "warp" : "reject" };
  const m = /^(NODE|EXT|GRP)-([1-9]\d{0,15})$/.exec(name);
  return m ? { kind: ROUTE_KINDS[m[1] as keyof typeof ROUTE_KINDS], id: Number(m[2]) } : null;
}

/** A target as a rule's body carries it: the id only for a node, a proxy or a group. */
export const targetFields = (t: Target): Pick<RuleInput, "target_kind" | "target_id"> => (takesId(t.kind) ? { target_kind: t.kind, target_id: t.id } : { target_kind: t.kind });

/** A member of a group: a node, an external proxy, the node's WARP or straight out. */
export type Member = { kind: "node" | "ext"; id: number } | { kind: "warp" | "direct" };

/** A member as the API writes it ("node:<id>", "ext:<id>", "warp", "direct"); null for anything else. */
export function parseMember(m: string): Member | null {
  if (m === "warp" || m === "direct") return { kind: m };
  const x = /^(node|ext):([1-9]\d{0,15})$/.exec(m);
  return x ? { kind: x[1] as "node" | "ext", id: Number(x[2]) } : null;
}

export const memberValue = (m: Member): string => (m.kind === "node" || m.kind === "ext" ? `${m.kind}:${m.id}` : m.kind);

// ---------- a rule's form and body ----------

export type Network = "" | "tcp" | "udp";

/** A rule as its form holds it: the lists of names, networks and ports as typed, the rest picked. */
export type RuleForm = {
  name: string;
  note: string;
  enabled: boolean;
  domains: string;
  suffixes: string;
  keywords: string;
  cidrs: string;
  ports: string;
  geosites: string[];
  geoips: string[];
  network: Network;
  inbounds: number[];
  users: number[];
  groups: number[];
  tariffs: number[];
  invert: boolean;
  /** targetValue; "" until one is chosen. */
  target: string;
};

export function ruleForm(r?: Rule): RuleForm {
  const m = r?.match ?? {};
  return {
    name: r?.name ?? "",
    note: r?.note ?? "",
    enabled: r?.enabled ?? true,
    domains: entriesText(m.domains),
    suffixes: entriesText(m.domain_suffixes),
    keywords: entriesText(m.domain_keywords),
    cidrs: entriesText(m.ip_cidrs),
    ports: entriesText(m.dst_ports),
    geosites: m.geosites ?? [],
    geoips: m.geoips ?? [],
    network: m.network ?? "",
    inbounds: m.inbound_ids ?? [],
    users: m.user_ids ?? [],
    groups: m.group_ids ?? [],
    tariffs: m.tariff_ids ?? [],
    invert: m.invert ?? false,
    target: r ? targetValue(ruleTarget(r)) : "",
  };
}

export function ruleMatch(f: RuleForm): RuleMatch {
  return {
    domains: some(parseEntries(f.domains)),
    domain_suffixes: some(parseEntries(f.suffixes)),
    domain_keywords: some(parseEntries(f.keywords)),
    geosites: some(f.geosites),
    ip_cidrs: some(parseEntries(f.cidrs)),
    geoips: some(f.geoips),
    dst_ports: some(parseEntries(f.ports)),
    network: f.network || undefined,
    inbound_ids: some(f.inbounds),
    user_ids: some(f.users),
    group_ids: some(f.groups),
    tariff_ids: some(f.tariffs),
    invert: f.invert || undefined,
  };
}

/** The rule's body; null while no target is chosen. Empty texts are not sent. */
export function ruleBody(f: RuleForm): RuleInput | null {
  const target = parseTarget(f.target);
  if (!target) return null;
  return { enabled: f.enabled, name: f.name.trim() || undefined, note: f.note.trim() || undefined, match: ruleMatch(f), ...targetFields(target) };
}

/** A saved rule as its body, with another way out when given: what a switch or a new target sends, the rest as it is. */
export const ruleInput = (r: Rule, target: Target = ruleTarget(r)): RuleInput => ({ enabled: r.enabled, name: r.name || undefined, note: r.note || undefined, match: r.match, ...targetFields(target) });

const LISTS = ["domains", "domain_suffixes", "domain_keywords", "geosites", "ip_cidrs", "geoips", "dst_ports", "inbound_ids", "user_ids", "group_ids", "tariff_ids"] as const;

/** The entries of all the rule's lists, as the API counts them against MAX_RULE_ENTRIES. */
export const entryCount = (m: RuleMatch): number => LISTS.reduce((n, k) => n + (m[k]?.length ?? 0), 0);

const TRAFFIC = ["domains", "domain_suffixes", "domain_keywords", "geosites", "ip_cidrs", "geoips", "dst_ports"] as const;

/**
 * The rule sets something of the connection itself (where to, the port, the network): what
 * «all but this» turns around. Inbounds and clients narrow a rule either way, so a rule with
 * none of these cannot be inverted.
 */
export const hasTraffic = (m: RuleMatch): boolean => !!m.network || TRAFFIC.some((k) => (m[k]?.length ?? 0) > 0);

/** The rule matches by the names of sites: a node whose exit DNS does not sniff them sniffs for such rules alone. */
export const hasDomains = (m: RuleMatch): boolean => [m.domains, m.domain_suffixes, m.domain_keywords, m.geosites].some((l) => (l?.length ?? 0) > 0);

// ---------- a rule's conditions in short ----------

export type ChipKind = "domain" | "suffix" | "keyword" | "geosite" | "cidr" | "geoip" | "port" | "network" | "inbound" | "user" | "group" | "tariff";

/** One condition of a rule: the first entries of its list and how many more there are. */
export type Chip = { kind: ChipKind; shown: (string | number)[]; more: number };

/** The conditions in the order the chips show them: where to, the port and the network, then whose. */
const CHIP_ORDER: [ChipKind, keyof RuleMatch][] = [
  ["domain", "domains"],
  ["suffix", "domain_suffixes"],
  ["keyword", "domain_keywords"],
  ["geosite", "geosites"],
  ["cidr", "ip_cidrs"],
  ["geoip", "geoips"],
  ["port", "dst_ports"],
  ["network", "network"],
  ["inbound", "inbound_ids"],
  ["user", "user_ids"],
  ["group", "group_ids"],
  ["tariff", "tariff_ids"],
];

/** A rule's conditions as chips, `shown` entries of each list; none: the rule takes every connection. */
export function ruleChips(m: RuleMatch, shown = 2): Chip[] {
  const out: Chip[] = [];
  for (const [kind, key] of CHIP_ORDER) {
    const v = m[key];
    const list: (string | number)[] = Array.isArray(v) ? v : typeof v === "string" && v ? [v] : [];
    if (list.length) out.push({ kind, shown: list.slice(0, shown), more: Math.max(0, list.length - shown) });
  }
  return out;
}

/** A rule's first condition and how many entries the others add, for a line of the topology; null: every connection. */
export function firstCondition(m: RuleMatch): { kind: ChipKind; value: string | number; rest: number } | null {
  const chips = ruleChips(m, 1);
  const first = chips[0];
  if (!first) return null;
  const all = chips.reduce((n, c) => n + c.shown.length + c.more, 0);
  return { kind: first.kind, value: first.shown[0]!, rest: all - 1 };
}

// ---------- the rules of a profile ----------

/** Every rule of the profiles with its profile and its place in it, from 1. */
export type RulePlace = { rule: Rule; profile: Profile; place: number };

export function ruleIndex(profiles: readonly Profile[]): Map<number, RulePlace> {
  const out = new Map<number, RulePlace>();
  for (const p of profiles) p.rules.forEach((rule, i) => out.set(rule.id, { rule, profile: p, place: i + 1 }));
  return out;
}

/** The profile with its rules in the order of ids, a rule the ids lack last: the page's guess while the server takes the order. */
export function withRuleOrder(p: Profile, ids: readonly number[]): Profile {
  const at = new Map(ids.map((id, i) => [id, i]));
  const place = (r: Rule) => at.get(r.id) ?? ids.length;
  const rules = [...p.rules].sort((a, b) => place(a) - place(b)).map((r, i) => ({ ...r, sort: i + 1 }));
  return { ...p, rules };
}

/** The profiles with one rule replaced by the server's answer. */
export const withRule = (list: readonly Profile[], r: Rule): Profile[] => list.map((p) => (p.id === r.profile_id ? { ...p, rules: p.rules.map((x) => (x.id === r.id ? r : x)) } : p));

// ---------- a group's form and body ----------

export type GroupForm = {
  name: string;
  strategy: Strategy;
  members: string[];
  testURL: string;
  interval: string;
  tolerance: string;
  /** "": the API's default (consistent-hashing). */
  balance: Balance | "";
  enabled: boolean;
};

/** How often a group checks its members, seconds, when set (0 or empty: 300). */
export const INTERVAL = { min: 30, max: 86_400 } as const;
/** How much quicker another member of a url-test group must be, ms (empty: 50). */
export const TOLERANCE = { min: 0, max: 10_000 } as const;

export function groupForm(g?: Group): GroupForm {
  return {
    name: g?.name ?? "",
    strategy: g?.strategy ?? "fallback",
    members: [...(g?.members ?? [])],
    testURL: g?.test_url ?? "",
    interval: g?.interval_sec ? String(g.interval_sec) : "",
    tolerance: g?.tolerance_ms ? String(g.tolerance_ms) : "",
    balance: g?.lb_strategy ?? "",
    enabled: g?.enabled ?? true,
  };
}

/**
 * A name no other one has, for a copy: the original's, else with -2, -3… after it, as the
 * panel names a protocol's copy. The name gives way to the number, so the whole stays within
 * MAX_NAME characters.
 */
export function freeName(name: string, taken: readonly string[]): string {
  const used = new Set(taken);
  const chars = [...name];
  let out = name;
  for (let n = 2; used.has(out); n++) {
    const tail = `-${n}`;
    out = chars.slice(0, MAX_NAME - tail.length).join("") + tail;
  }
  return out;
}

/** A new group's form as a copy of group g: all it has, under a name none of the groups has. */
export const groupCopy = (g: Group, groups: readonly Pick<Group, "name">[]): GroupForm => ({ ...groupForm(g), name: freeName(g.name, groups.map((x) => x.name)) });

/** Which numbers of a group's form are wrong: the interval (0 is the default, else 30 s to a day), the tolerance of url-test. */
export function groupNumbers(f: GroupForm): { interval: boolean; tolerance: boolean } {
  const interval = numberField(f.interval, 0, INTERVAL.max);
  return {
    interval: interval === null || (!!interval && interval < INTERVAL.min),
    tolerance: f.strategy === "url-test" && numberField(f.tolerance, TOLERANCE.min, TOLERANCE.max) === null,
  };
}

/** The group's body: what only one strategy takes goes with it alone; an empty field or a 0 (the default) not at all. */
export function groupBody(f: GroupForm): GroupInput {
  return {
    name: f.name.trim(),
    strategy: f.strategy,
    members: [...f.members],
    enabled: f.enabled,
    test_url: f.testURL.trim() || undefined,
    interval_sec: numberField(f.interval, 0, INTERVAL.max) || undefined,
    tolerance_ms: f.strategy === "url-test" ? numberField(f.tolerance, TOLERANCE.min, TOLERANCE.max) || undefined : undefined,
    lb_strategy: f.strategy === "load-balance" ? f.balance || undefined : undefined,
  };
}

// ---------- an external proxy's form and body ----------

/** How the node reaches the proxy: "" as the system decides (dual), or one IP version, or one first. */
export const IP_VERSIONS = ["", "ipv4", "ipv6", "ipv4-prefer", "ipv6-prefer"] as const;
export type IPVersion = (typeof IP_VERSIONS)[number];

export const EXT_TYPES = ["socks5", "http", "vless", "shadowsocks"] as const satisfies readonly ExtType[];
/** The Shadowsocks ciphers the nodes take (nodeapi.extCiphers). */
export const SS_CIPHERS = ["2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305", "aes-128-gcm", "aes-256-gcm", "chacha20-ietf-poly1305"] as const;
export const VLESS_FLOW = "xtls-rprx-vision";

/** TLS to the proxy: none, TLS, or REALITY (vless alone). */
export type Security = "none" | "tls" | "reality";
/** vless: TCP (""), WebSocket, gRPC or XHTTP. */
export const TRANSPORTS = ["", "ws", "grpc", "xhttp"] as const;
export type Transport = (typeof TRANSPORTS)[number];
/** The modes of XHTTP; "" leaves the choice to the core: stream-one with REALITY, else packet-up. */
export const XHTTP_MODES = ["stream-one", "stream-up", "packet-up"] as const;
export type XHTTPMode = "" | (typeof XHTTP_MODES)[number];

export type OutboundForm = {
  name: string;
  type: ExtType;
  server: string;
  port: string;
  ipVersion: IPVersion;
  username: string;
  /** What is typed; empty keeps a saved one of the same type. */
  secret: string;
  clearSecret: boolean;
  cipher: string;
  security: Security;
  sni: string;
  alpn: string;
  fingerprint: string;
  publicKey: string;
  shortID: string;
  flow: string;
  transport: Transport;
  path: string;
  host: string;
  mode: XHTTPMode;
  serviceName: string;
  udp: boolean;
  enabled: boolean;
  note: string;
};

/** A saved IP version as the form keeps it: none (a new proxy), "dual" and anything unknown are the default, "". */
export const ipVersionOf = (v = ""): IPVersion => ((IP_VERSIONS as readonly string[]).includes(v) ? (v as IPVersion) : "");

/** A saved proxy's TLS and transport as the form keeps them, vlessConfig the other way round. */
function vlessForm(c: ExtSettings): Pick<OutboundForm, "security" | "sni" | "alpn" | "fingerprint" | "publicKey" | "shortID" | "flow" | "transport" | "path" | "host" | "mode" | "serviceName"> {
  return {
    security: c.reality_public_key ? "reality" : c.tls ? "tls" : "none",
    sni: c.sni ?? "",
    alpn: (c.alpn ?? []).join(", "),
    fingerprint: c.fingerprint ?? "",
    publicKey: c.reality_public_key ?? "",
    shortID: c.reality_short_id ?? "",
    flow: c.flow ?? "",
    transport: c.network && (TRANSPORTS as readonly string[]).includes(c.network) ? (c.network as Transport) : "",
    path: c.path ?? "",
    host: c.host ?? "",
    mode: c.mode && (XHTTP_MODES as readonly string[]).includes(c.mode) ? (c.mode as XHTTPMode) : "",
    serviceName: c.service_name ?? "",
  };
}

export function outboundForm(o?: Outbound): OutboundForm {
  const saved: Partial<Outbound> = o ?? {};
  const c: ExtSettings = saved.config ?? {};
  return {
    name: saved.name ?? "",
    type: saved.type ?? "socks5",
    server: saved.server ?? "",
    port: saved.port ? String(saved.port) : "",
    ipVersion: ipVersionOf(saved.ip_version),
    username: c.username ?? "",
    secret: "",
    clearSecret: false,
    cipher: c.cipher ?? SS_CIPHERS[0],
    ...vlessForm(c),
    udp: c.udp ?? false,
    enabled: saved.enabled ?? true,
    note: saved.note ?? "",
  };
}

/** socks5 and http may go without a login, and so without a password. */
export const takesLogin = (type: ExtType): boolean => type === "socks5" || type === "http";

/** The proxy's type carries UDP (http does not). */
export const takesUDP = (type: ExtType): boolean => type !== "http";

/**
 * What the secret field asks for: "kept", empty keeps the saved one (the same type);
 * "required", the type needs one and none is saved for it; "optional", a login type without
 * a name for the login.
 */
export function secretNeed(f: Pick<OutboundForm, "type" | "username">, saved?: Pick<Outbound, "type" | "has_secret">): "kept" | "required" | "optional" {
  if (saved?.has_secret && saved.type === f.type) return "kept";
  if (takesLogin(f.type) && !f.username.trim()) return "optional";
  return "required";
}

const text = (s: string): string | undefined => s.trim() || undefined;

function vlessConfig(f: OutboundForm): ExtSettings {
  const tls = f.security !== "none";
  const reality = f.security === "reality";
  const http = f.transport === "ws" || f.transport === "xhttp";
  return {
    flow: f.flow || undefined,
    tls: tls || undefined,
    sni: tls ? text(f.sni) : undefined,
    alpn: tls ? some(parseEntries(f.alpn)) : undefined,
    fingerprint: tls ? f.fingerprint || undefined : undefined,
    reality_public_key: reality ? text(f.publicKey) : undefined,
    reality_short_id: reality ? text(f.shortID) : undefined,
    network: f.transport || undefined,
    path: http ? text(f.path) : undefined,
    host: http ? text(f.host) : undefined,
    mode: f.transport === "xhttp" ? f.mode || undefined : undefined,
    service_name: f.transport === "grpc" ? text(f.serviceName) : undefined,
    udp: f.udp || undefined,
  };
}

/** The settings the proxy's type takes; what another type takes is not sent. */
export function extConfig(f: OutboundForm): ExtSettings {
  switch (f.type) {
    case "socks5":
      return { username: text(f.username), udp: f.udp || undefined };
    case "http":
      return { username: text(f.username), tls: f.security !== "none" || undefined, sni: f.security !== "none" ? text(f.sni) : undefined };
    case "shadowsocks":
      return { cipher: f.cipher, udp: f.udp || undefined };
    case "vless":
      return vlessConfig(f);
  }
}

/** The proxy's body. The secret goes only when typed (empty keeps the saved one); a UUID without the spaces around it. */
export function outboundBody(f: OutboundForm): OutboundInput {
  const secret = f.type === "vless" ? f.secret.trim() : f.secret;
  return {
    name: f.name.trim(),
    type: f.type,
    server: f.server.trim(),
    port: Number(f.port),
    ip_version: f.ipVersion || undefined,
    config: extConfig(f),
    secret: secret || undefined,
    clear_secret: (!secret && f.clearSecret && takesLogin(f.type)) || undefined,
    enabled: f.enabled,
    note: text(f.note),
  };
}

/** What the form must have before it is sent: a name, a server, a port, and a secret where one is required. */
export function outboundReady(f: OutboundForm, saved?: Outbound): boolean {
  const port = numberField(f.port, 1, 65_535);
  const secret = secretNeed(f, saved) !== "required" || (f.type === "vless" ? f.secret.trim() : f.secret) !== "";
  return !!f.name.trim() && !!f.server.trim() && typeof port === "number" && secret;
}

// ---------- a node's profiles ----------

/** The node's list with the profile added last and on; a profile it has stays where it is. */
export const withAssigned = (list: readonly Assigned[], profile: number): Assigned[] => (list.some((x) => x.profile_id === profile) ? [...list] : [...list, { profile_id: profile, enabled: true }]);

export const switchedAssigned = (list: readonly Assigned[], profile: number, enabled: boolean): Assigned[] => list.map((x) => (x.profile_id === profile ? { ...x, enabled } : x));

export const withoutAssigned = (list: readonly Assigned[], profile: number): Assigned[] => list.filter((x) => x.profile_id !== profile);

// ---------- the route test ----------

type TestInput = Schemas["RouteTestInput"];

/** A test's form: a client's connection, or with transit one another node passes through the node. */
export type TestForm = { host: string; port: string; network: "tcp" | "udp"; inbound: number; user: number; transit: boolean };

/** The test's body; null while the host or the port is missing or wrong. */
export function testBody(f: TestForm): TestInput | null {
  const host = f.host.trim();
  const port = numberField(f.port, 1, 65_535);
  if (!host || typeof port !== "number") return null;
  const body = { host, port, network: f.network };
  return f.transit ? asTransit(body) : { ...body, inbound_id: f.inbound || undefined, user_id: f.user || undefined };
}

/** The same connection as transit: the relay carries no protocol of the node and no client. */
export const asTransit = ({ host, port, network }: TestInput): TestInput => ({ host, port, network, transit: true });

/**
 * The form at another node, with the changes given. A protocol is one node's own, so the choice
 * goes back to any: the panel refuses a test by a protocol the node has not got.
 */
export const atNode = (f: TestForm, changes: Partial<TestForm> = {}): TestForm => ({ ...f, ...changes, inbound: 0 });

/**
 * The node a tested connection leaves through, by a rule or the relay's route (NODE-<id>), for
 * a test of transit there; none for any other way out: the node's own way straight out, a group,
 * a node that is off (its rule fails closed).
 */
export function nextNode(r: Pick<Schemas["RouteTestResult"], "outbound">): number | undefined {
  const way = routeTarget(r.outbound);
  return way?.kind === "node" ? way.id : undefined;
}
