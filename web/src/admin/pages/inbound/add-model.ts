// A new protocol without its screen: what the admin's picks in its form come to (the kind of
// the form and the protocol it adds, with what the node's mode and the schemas suggest where
// nothing is picked yet) and what that protocol makes of the form; one POST carries all of it,
// the REALITY site with the name for one given by IP, the shared 443 and the way out.
import type { Preset, ProtocolSchema, Schemas } from "../../../api/client";
import { t } from "../../../i18n";
import { destIsIP } from "../../../lib/format";
import { routeFields, type ExitRoute } from "./exit-state";
import { normalizeFieldsForSubmit, schemaErrorPaths, type FieldValues } from "./schema-model";

type CreateBody = Schemas["CreateInboundInputBody"];

export type AddKind = "preset" | "schema" | "custom";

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

/** The apps that alone get a preset's protocol, as the key of its badge (with "Note", of its note): the Clash apps, and SMProxy with them for Mieru. */
export type OnlyApps = "clashOnly" | "clashAndSMProxy";

/** The apps that alone get p's protocol; null where most apps get it. */
export const onlyApps = (p: Pick<Preset, "apps" | "smproxy">): OnlyApps | null => {
  if (p.apps !== "mihomo") return null;
  return p.smproxy ? "clashAndSMProxy" : "clashOnly";
};

/** A schema form on REALITY: VLESS or Trojan with that security, which WebSocket cannot carry. */
export const schemaReality = (type: string, f: FieldValues): boolean => SECURED.has(type) && (f.security ?? "reality") === "reality" && f.transport !== "ws";

/** The schema's own fields of the REALITY site: the form's site field takes their place, as in the protocol's form. */
export const REALITY_SITE_KEYS: ReadonlySet<string> = new Set(["reality-config.dest", "reality-config.server-names"]);

/**
 * The port of the POST: as typed, or none for the panel to pick a free one, which behind the
 * shared 443 takes the place of 443 too. The panel knows what listens on the node's server,
 * other programs included; the form does not.
 */
export function postPort(typed: string, sni443: boolean): string | undefined {
  const port = typed.trim();
  return port === "" || (sni443 && port === SHARED_PORT) ? undefined : port;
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

/** The POST and the way out it asks for. */
export type AddPlan = { post: CreateBody; route: ExitRoute };

function formErrors(f: AddForm, port: string | undefined): Record<string, string> {
  const out: Record<string, string> = {};
  if (f.kind === "custom" && !port) out.port = t("inbounds.portRequired");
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

/**
 * The keys of the refusals the add form shows under its fields. The others (the shared 443, the
 * node, a template the node's core refused when the form has no editor of it) go over the form.
 */
export function addErrorPaths(f: AddForm): string[] {
  const site = f.reality ? ["dest", ...(destIsIP(f.dest) ? ["server_name"] : [])] : [];
  const schema = f.kind === "schema" ? ["display_name", ...(f.schema ? schemaErrorPaths(f.schema, f.fields, f.reality ? REALITY_SITE_KEYS : undefined) : [])] : [];
  return ["port", "exit_node_id", ...site, ...schema, ...(f.kind === "custom" ? ["config"] : [])];
}

/** The POST that adds the form's protocol to node `nodeId`, the form's errors, or null while there is nothing to send. */
export function addPlan(f: AddForm, nodeId: number): AddPlan | { errors: Record<string, string> } | null {
  const port = postPort(f.port, !!f.sni443);
  const errors = formErrors(f, port);
  if (Object.keys(errors).length) return { errors };
  const post = postBody(f, nodeId, port);
  return post && { post, route: f.route };
}

/** The admin's picks (useAddState); null takes what the node's mode and the schemas suggest. */
type AddPicks = { kind: AddKind | null; preset: string; type: string | null };

/** The form's kind and the schema's type, and the preset and the schema they choose: none of a list not loaded yet, or of an id it lacks. */
type AddChoice = { kind: AddKind; type: string; preset: Preset | undefined; schema: ProtocolSchema | undefined };

/**
 * What the picks choose: the kind picked, else a preset on a node in the automatic mode and a
 * schema's form on any other; the schema's type picked, else the first of the schemas, VLESS
 * while they load.
 */
export function addChoice(picks: AddPicks, nodeMode: Schemas["NodeInfo"]["mode"], presets: readonly Preset[] | undefined, schemas: readonly ProtocolSchema[] | undefined): AddChoice {
  const type = picks.type ?? schemas?.[0]?.type ?? "vless";
  return {
    kind: picks.kind ?? (nodeMode === "auto" ? "preset" : "schema"),
    type,
    preset: presets?.find((p) => p.id === picks.preset),
    schema: schemas?.find((s) => s.type === type),
  };
}

/** What the chosen protocol makes of the form. */
type AddTraits = {
  /** The protocol added: the preset or the schema chosen; none for an own config, or of a list not loaded yet. */
  proto: Preset | ProtocolSchema | undefined;
  /** The node's SNI router can take it. */
  possible: boolean;
  /** Behind the shared 443; undefined for an own config. */
  sni443: boolean | undefined;
  /** The form shows the REALITY site. */
  reality: boolean;
};

/**
 * What the chosen protocol makes of the form: whether the node's SNI router can take it and
 * whether it goes behind it (pickedSni443, the admin's pick; null: where the router is on), and
 * whether the form shows the REALITY site, which for a schema's form follows its fields.
 */
export function addTraits(c: AddChoice, fields: FieldValues, nodeRouter: boolean, pickedSni443: boolean | null): AddTraits {
  const proto = c.kind === "preset" ? c.preset : c.kind === "schema" ? c.schema : undefined;
  const possible = !!proto && sni443Possible(proto);
  return {
    proto,
    possible,
    // An own config says itself whether it goes behind the router: the form leaves it be.
    sni443: c.kind === "custom" ? undefined : sni443On(possible, nodeRouter, pickedSni443),
    reality: c.kind === "preset" ? !!c.preset && presetReality(c.preset) : c.kind === "schema" && !!c.schema && schemaReality(c.schema.type, fields),
  };
}
