// A new protocol without its screen: one POST carries all of it, the REALITY site with the name
// for one given by IP, the shared 443 and the way out.
import type { Inbound, Preset, ProtocolSchema, Schemas } from "../../../api/client";
import { t } from "../../../i18n";
import { destIsIP } from "../../../lib/format";
import { routeFields, type ExitRoute } from "./exit-state";
import { normalizeFieldsForSubmit, type FieldValues } from "./schema-model";

type CreateBody = Schemas["CreateInboundInputBody"];

export type AddKind = "preset" | "schema" | "custom";

/**
 * Where an inner listener behind the node's shared 443 goes: the ports the panel places things
 * on itself (domain.PortPool), in its order. Not 443: the router holds it, and a listener on
 * 127.0.0.1:443 next to it fails with "address already in use".
 */
export const INNER_PORTS = [2053, 2083, 2087, 2096, 2443, 3443, 4443, 5443, 6443, 7443, 8443, 9443, 10443, 11443, 12443] as const;

/** The port of the node's SNI router: clients of the protocols behind it dial this one. */
export const SHARED_PORT = "443";

const MAX_PORT = 65535;

type Span = { lo: number; hi: number };

/** The ports a port field holds: a port ("443"), a range ("20000-20100") or a list of them ("443, 8443"); anything else holds none. */
export function portSpans(spec: string): Span[] {
  const out: Span[] = [];
  for (const part of spec.split(/[\s,]+/)) {
    const m = /^(\d{1,5})(?:-(\d{1,5}))?$/.exec(part);
    if (!m) continue;
    const lo = Number(m[1]);
    const hi = m[2] === undefined ? lo : Number(m[2]);
    if (lo >= 1 && lo <= hi && hi <= MAX_PORT) out.push({ lo, hi });
  }
  return out;
}

/** The port of a node's API in its address ("host:port", "[v6]:port"); none for the panel's own node, which has no address. */
export function apiPort(address: string): number | undefined {
  // An IPv6 address carries a port only in brackets: the last group of a bare one is no port.
  const m = /^(?:\[[^\]]+\]|[^:[\]]+):(\d{1,5})$/.exec(address);
  return m ? Number(m[1]) : undefined;
}

/**
 * Ports of the node's server besides its protocols' that an inner listener keeps off: those the
 * admin opened for clients, the node's API, and on the panel's own node the panel's port and the
 * subscriptions' own one (0: none, they go through the panel's).
 */
export function nodeTakenPorts(n: Pick<Schemas["NodeInfo"], "own_ports" | "address" | "local">, panel?: Pick<Schemas["SettingsView"], "panel_port" | "sub_port">): number[] {
  const api = apiPort(n.address);
  const own = n.local && panel ? [panel.panel_port, panel.sub_port].filter((p) => p > 0) : [];
  return [...n.own_ports, ...(api === undefined ? [] : [api]), ...own];
}

/**
 * The first inner port no protocol of the node holds, over either network (a port of a UDP
 * range counts too: the cheap side to err on), and not in `taken` (nodeTakenPorts); none when
 * every one is.
 */
export function freeInnerPort(existing: readonly Pick<Inbound, "port">[], taken: readonly number[]): number | undefined {
  const spans = existing.flatMap((i) => portSpans(i.port));
  return INNER_PORTS.find((p) => !taken.includes(p) && !spans.some((s) => s.lo <= p && p <= s.hi));
}

const SECURED = new Set(["vless", "trojan"]);
const ROUTABLE = new Set([...SECURED, "anytls"]);

/**
 * The node's SNI router can take the protocol (proto.CanSNI443): a preset as the server says
 * of it; a schema type when it is VLESS, Trojan or AnyTLS over TCP, which run on REALITY or
 * the node's TLS, as the router needs.
 */
export const sni443Possible = (p: Pick<Preset, "sni443_possible"> | Pick<ProtocolSchema, "type" | "network">): boolean =>
  "sni443_possible" in p ? p.sni443_possible : ROUTABLE.has(p.type) && p.network === "tcp";

/** Behind the shared 443 or not: the admin's pick, else on wherever the node's router is. */
export const sni443On = (possible: boolean, nodeRouter: boolean, picked: boolean | null): boolean => possible && (picked ?? nodeRouter);

/**
 * What the port field of a protocol on a port of its own over TCP says on a node whose SNI router
 * holds 443 (domain.NodePorts): "spare" with no port typed where the protocol's default is 443,
 * as the panel takes the first free spare port instead; "taken" with 443 typed, which the panel
 * refuses. null anywhere else.
 */
export function routerPortNote(
  proto: { default_port: string; network: string } | undefined,
  nodeRouter: boolean,
  sni443: boolean,
  typed: string,
): "spare" | "taken" | null {
  if (!nodeRouter || sni443 || proto?.network !== "tcp") return null;
  const port = typed.trim();
  if (port === "") return proto.default_port === SHARED_PORT ? "spare" : null;
  const shared = Number(SHARED_PORT);
  return portSpans(port).some((s) => s.lo <= shared && shared <= s.hi) ? "taken" : null;
}

/** A preset with a REALITY site to pick (presets.NewConfig): VLESS and Trojan on no certificate of the node's. */
export const presetReality = (p: Pick<Preset, "type" | "domain_cert">): boolean => SECURED.has(p.type) && !p.domain_cert;

/** A schema form on REALITY: VLESS or Trojan with that security, which WebSocket cannot carry. */
export const schemaReality = (type: string, f: FieldValues): boolean => SECURED.has(type) && (f.security ?? "reality") === "reality" && f.transport !== "ws";

/** The schema's own fields of the REALITY site: the form's site field takes their place, as in the protocol's form. */
export const REALITY_SITE_KEYS: ReadonlySet<string> = new Set(["reality-config.dest", "reality-config.server-names"]);

/** The port of the POST: as typed, or behind the shared 443 a free inner one in place of none or 443. */
export type PortPick = { port?: string; inner?: number } | { missing: true };

export function postPort(typed: string, sni443: boolean, free: number | undefined): PortPick {
  const port = typed.trim();
  if (!sni443 || (port !== "" && port !== SHARED_PORT)) return { port: port || undefined };
  return free === undefined ? { missing: true } : { port: String(free), inner: free };
}

/** The REALITY site of the POST: its address, and for one given by IP the name clients send. */
export function realitySite(dest: string, sni: string): Pick<CreateBody, "dest" | "server_name"> {
  const d = dest.trim();
  if (!d) return {};
  return destIsIP(d) ? { dest: d, server_name: sni.trim() } : { dest: d };
}

/** The add form as its inputs hold it. */
export type AddForm = {
  kind: AddKind;
  preset: string;
  /** The chosen schema; none until the schemas load. */
  schema?: ProtocolSchema;
  fields: FieldValues;
  config: string;
  displayName: string;
  port: string;
  /** The form shows the REALITY site: dest, and the name for an IP in it. */
  reality: boolean;
  dest: string;
  sni: string;
  /** Behind the shared 443; undefined where the form does not decide it (an own config says it itself). */
  sni443?: boolean;
  route: ExitRoute;
};

/** The POST, the way out it asks for, and the inner port the panel picked for it. */
export type AddPlan = { post: CreateBody; route: ExitRoute; inner?: number };

function formErrors(f: AddForm, pick: PortPick): Record<string, string> {
  const out: Record<string, string> = {};
  if ("missing" in pick) out.port = t("inbounds.innerPortNone");
  else if (f.kind === "custom" && !pick.port) out.port = t("inbounds.portRequired");
  if (f.route.outbound === "node" && !f.route.exit_node_id) out.exit_node_id = t("inbounds.exitPick");
  if (f.reality && destIsIP(f.dest) && !f.sni.trim()) out.server_name = t("inbounds.sniRequired");
  return out;
}

function postBody(f: AddForm, nodeId: number, port: string | undefined): CreateBody | null {
  const route = routeFields(f.route);
  // An own config says itself whether it goes behind the router and where its site is.
  if (f.kind === "custom") return { preset: "custom", node_id: nodeId, port, config: f.config, ...route };
  const site = f.reality ? realitySite(f.dest, f.sni) : {};
  const common = { node_id: nodeId, port, display_name: f.displayName.trim() || undefined, sni443: f.sni443, ...site, ...route };
  if (f.kind === "preset") return { preset: f.preset as CreateBody["preset"], ...common };
  // Until the schemas load there is no form to send: never a preset in its place.
  if (!f.schema) return null;
  const fields = normalizeFieldsForSubmit(f.schema, f.fields, f.reality ? REALITY_SITE_KEYS : undefined);
  return { type: f.schema.type as CreateBody["type"], fields, ...common };
}

/** The POST that adds the form's protocol to node `nodeId`, the form's errors, or null while there is nothing to send. */
export function addPlan(f: AddForm, nodeId: number, free: number | undefined): AddPlan | { errors: Record<string, string> } | null {
  const pick = postPort(f.port, !!f.sni443, free);
  const errors = formErrors(f, pick);
  if (Object.keys(errors).length || "missing" in pick) return { errors };
  const post = postBody(f, nodeId, pick.port);
  return post && { post, route: f.route, inner: pick.inner };
}
