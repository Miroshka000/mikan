// A protocol's settings without their screen: the form of an inbound as its inputs hold it, and
// the PATCH it makes of what changed. Pure, so the tests run in node.
import type { ClientFormats, Inbound, ProtocolSchema, Schemas } from "../../../api/client";
import { MAX_TAGS, parseTags } from "../../../components/tags";
import { t } from "../../../i18n";
import { validFingerprint } from "../../../lib/fingerprints";
import { destIsIP } from "../../../lib/format";
import { typedPort } from "../../../lib/validate";
import { cdnClient, cdnFormOf, type CdnForm } from "./cdn";
import { fieldsEqual, normalizeFieldsForPatch, normalizeFieldsForSubmit, schemaErrorPaths, type FieldValues } from "./schema-model";
import { listenAt, loopback, type ListenAt } from "./shared";
import { XHTTP_DEFAULT, type XHTTP } from "./xhttp";

type PatchBody = Schemas["PatchInboundInputBody"];

/** The inbound form's fields as its inputs hold them. */
export type InboundForm = {
  port: string;
  dest: string;
  sni: string; // the site name clients send when dest is an IP
  fp: string; // the inbound's own fingerprint, "" for the settings' one
  obfs: string; // Hysteria2: salamander or gecko
  xhttp: XHTTP; // the masking tab, XHTTP only
  outbound: Inbound["outbound"];
  exitNode: number;
  poolId: number;
  inAuto: boolean; // in the subscriptions' automatic choice
  name: string;
  config: string;
  autoPort: boolean;
  autoSni: boolean;
  listenMode: ListenAt;
  listenIP: string; // the address of its own for "custom"
  clientServer: string; // what clients get: "" = as now
  clientPort: string;
  clientSni: string;
  cdn: CdnForm | null;
  sni443: boolean;
  tags: string; // the labels, split by commas
};

/** The form of inbound i; with none, an empty one. The one place that maps an inbound to the form. */
export function inboundFormOf(i: Inbound | null): InboundForm {
  return {
    port: i?.port ?? "",
    ...wireFormOf(i),
    ...routeFormOf(i),
    name: i?.display_name ?? "",
    config: i?.config ?? "",
    autoPort: i?.auto_port ?? true,
    autoSni: i?.auto_sni ?? true,
    ...clientFormOf(i),
    sni443: i?.sni443 ?? false,
    tags: i?.tags.join(", ") ?? "",
  };
}

/** The REALITY site of inbound i and what clients greet the node with: the fingerprint, the obfuscation, the XHTTP tuning. */
function wireFormOf(i: Inbound | null): Pick<InboundForm, "dest" | "sni" | "fp" | "obfs" | "xhttp"> {
  return {
    dest: i?.dest ?? "",
    sni: i?.server_names?.[0] ?? "",
    fp: i?.fingerprint ?? "",
    obfs: i?.obfs ?? "",
    xhttp: { ...XHTTP_DEFAULT, ...i?.xhttp },
  };
}

/** Where the traffic of inbound i goes out, the group of servers it is in and whether the automatic choice takes it. */
function routeFormOf(i: Inbound | null): Pick<InboundForm, "outbound" | "exitNode" | "poolId" | "inAuto"> {
  return {
    outbound: i?.outbound ?? "direct",
    exitNode: i?.exit_node_id ?? 0,
    poolId: i?.pool_id ?? 0,
    inAuto: i?.in_auto ?? true,
  };
}

/** The listen address of inbound i and where its clients connect: the address, port and name they get, or the CDN in front of the node. */
function clientFormOf(i: Inbound | null): Pick<InboundForm, "listenMode" | "listenIP" | "clientServer" | "clientPort" | "clientSni" | "cdn"> {
  return {
    listenMode: i ? listenAt(i.listen) : "all",
    listenIP: i && listenAt(i.listen) === "custom" ? i.listen : "",
    clientServer: i?.client.server ?? "",
    clientPort: i?.client.port ? String(i.client.port) : "",
    clientSni: i?.client.sni ?? "",
    cdn: i ? cdnFormOf(i) : null,
  };
}

/** The expert's client formats as their fields hold them: JSON of three cores and a link's template. */
export type RawFormats = { clash: string; singbox: string; xray: string; uri: string };

/** The client formats of inbound i as their fields start. */
export function rawFormatsOf(i: Inbound | null): RawFormats {
  const f = i?.client_formats;
  return {
    clash: f?.clash ? JSON.stringify(f.clash, null, 2) : "",
    singbox: f?.singbox ? JSON.stringify(f.singbox, null, 2) : "",
    xray: f?.xray ? JSON.stringify(f.xray, null, 2) : "",
    uri: f?.uri ?? "",
  };
}

/** What the PATCH reads beside the form's fields: the protocol's schema and the parts the form keeps beside its fields (EditorParts). */
export type InboundExtras = {
  /** The protocol's schema; none for a type without one or before the schemas load. */
  schema?: ProtocolSchema;
  schemaFields: FieldValues;
  initialSchemaFields: FieldValues;
  certPem: string;
  keyPem: string;
  clearCert: boolean;
  formats: RawFormats;
};

/** The parts beside the form's fields as the form keeps them: the schema's form, the protocol's own certificate and the client formats; the schema itself is the schemas' list's. */
export type EditorParts = Omit<InboundExtras, "schema">;

/**
 * The parts beside the fields as inbound i starts them; with none, empty ones. The schema's
 * fields are kept twice: as edited, and as they started, for the PATCH of what changed.
 */
export function partsOf(i: Inbound | null): EditorParts {
  const fields = (i?.fields ?? {}) as FieldValues;
  return { schemaFields: fields, initialSchemaFields: fields, certPem: i?.cert_pem ?? "", keyPem: "", clearCert: false, formats: rawFormatsOf(i) };
}

/** The schema's keys the form's own fields stand for: the REALITY site, the obfuscation, the XHTTP mode and path. */
export function omittedSchemaKeys(i: Inbound | null): Set<string> {
  const keys = new Set<string>();
  if (i?.dest !== undefined) {
    keys.add("reality-config.dest");
    keys.add("reality-config.server-names");
  }
  if (i?.obfs !== undefined) keys.add("obfs");
  if (i?.xhttp) {
    keys.add("xhttp-config.mode");
    keys.add("xhttp-config.path");
  }
  return keys;
}

/** What the structured parts of the form change against inbound i: the schema's fields (and their PATCH) and the client formats. */
export function structuredChanges(i: Inbound, x: InboundExtras): { schemaChanged: boolean; patchSchema: FieldValues; formatsChanged: boolean } {
  const omit = omittedSchemaKeys(i);
  const schemaChanged = !!x.schema && !fieldsEqual(normalizeFieldsForSubmit(x.schema, x.schemaFields, omit), normalizeFieldsForSubmit(x.schema, x.initialSchemaFields, omit));
  const patchSchema = x.schema ? normalizeFieldsForPatch(x.schema, x.schemaFields, x.initialSchemaFields, omit) : {};
  const was = rawFormatsOf(i);
  const formatsChanged = (Object.keys(was) as (keyof RawFormats)[]).some((k) => x.formats[k].trim() !== was[k].trim());
  return { schemaChanged, patchSchema, formatsChanged };
}

/** The listen address the form asks for: Localhost keeps a loopback address it has (::1), else takes 127.0.0.1. */
export function listenOf(f: Pick<InboundForm, "listenMode" | "listenIP">, i: Inbound | null): string {
  if (f.listenMode === "all") return "";
  if (f.listenMode === "local") return i && loopback(i.listen) ? i.listen : "127.0.0.1";
  return f.listenIP.trim();
}

/**
 * Where clients connect, as the form draws it: the proxy block's own fields, or, with the CDN on,
 * the CDN block's, which takes their place and shows only for a protocol that can stand behind
 * one. The fields are named one by one: a refusal of the whole CDN section (client.cdn: the
 * protocol's type or transport cannot have one) is under none of them and goes over the form.
 */
function clientErrorPaths(i: Inbound, f: InboundForm): string[] {
  if (!f.cdn?.on) return ["client.server", "client.port", ...(i.client_sni ? ["client.sni"] : [])];
  if (!i.cdn_possible) return [];
  return ["client.server", "client.port", ...(i.client_host ? ["client.host"] : []), ...(f.cdn.realIP ? ["client.cdn.header", "client.cdn.trusted"] : [])];
}

/** The form shows the expert's section (the protocol's own certificate, the client formats): on a node in the expert mode, or for a protocol that has either. */
export function expertShown(i: Inbound, nodeIsExpert: boolean): boolean {
  return nodeIsExpert || !!i.has_custom_cert || !!i.client_formats;
}

/**
 * The keys of the refusals the protocol's form shows under its fields, on any of its tabs; the
 * others (the shared 443, the group of servers, a switch) go over the form. expert: the form
 * shows the expert's section (the protocol's own certificate, the client formats).
 */
export function editErrorPaths(i: Inbound, f: InboundForm, x: Pick<InboundExtras, "schema" | "schemaFields">, expert: boolean): string[] {
  const site = i.dest !== undefined ? ["dest", ...(destIsIP(f.dest) ? ["server_name"] : [])] : [];
  const wire = [...(i.obfs !== undefined ? ["obfs"] : []), ...(i.fingerprint !== undefined ? ["fingerprint"] : []), ...(i.xhttp ? ["xhttp"] : [])];
  const schema = x.schema ? schemaErrorPaths(x.schema, x.schemaFields, omittedSchemaKeys(i)) : [];
  const own = expert ? ["cert_pem", "key_pem", "client_formats", "formats"] : [];
  return ["display_name", "tags", "port", "config", "exit_node_id", "listen", ...site, ...wire, ...clientErrorPaths(i, f), ...schema, ...own];
}

/** The form's tabs: the main fields, the XHTTP tuning, the template. */
export type EditTab = "main" | "xhttp" | "config";

/** The PATCH of what changed, or the errors that keep it from being sent and the tab they are on. */
export type InboundPatch = { body: PatchBody } | { errors: Record<string, string>; tab: EditTab };

/** A part of the PATCH, or the errors of its fields. */
type Part = PatchBody | { errors: Record<string, string> };

/** The context every part reads: the inbound, the form and whether the template is being rewritten. */
type Ctx = { i: Inbound; f: InboundForm; x: InboundExtras; configChanged: boolean; schemaChanged: boolean };

/** The port, the name in subscriptions and the labels. */
function basicsPart({ i, f }: Ctx): Part {
  const tagList = parseTags(f.tags);
  if (tagList.length > MAX_TAGS) return { errors: { tags: t("tags.many", { n: MAX_TAGS }) } };
  return {
    ...(f.port !== i.port ? { port: f.port.trim() } : {}),
    ...(f.name.trim() !== i.display_name ? { display_name: f.name.trim() } : {}),
    ...(JSON.stringify(tagList) !== JSON.stringify(i.tags) ? { tags: tagList } : {}),
  };
}

/** The REALITY site, a shortcut into the template: the config tab rewriting it, or a switch away from REALITY, leave it be. */
function realityPart({ i, f, x, configChanged, schemaChanged }: Ctx): Part {
  const switchingFromReality = schemaChanged && i.dest !== undefined && x.schemaFields.security === "tls";
  if (configChanged || switchingFromReality || i.dest === undefined) return {};
  const ip = destIsIP(f.dest);
  if (f.dest.trim() === i.dest && !(ip && f.sni.trim() !== (i.server_names?.[0] ?? ""))) return {};
  if (ip && !f.sni.trim()) return { errors: { server_name: t("inbounds.sniRequired") } };
  return { dest: f.dest.trim(), ...(ip ? { server_name: f.sni.trim() } : {}) };
}

/** What clients greet the node with: the fingerprint, the obfuscation, the XHTTP tuning, the shared 443. */
function wirePart({ i, f, configChanged }: Ctx): Part {
  if (f.fp !== "" && !validFingerprint(f.fp)) return { errors: { fingerprint: t("settings.fpOwnBad") } };
  if (configChanged) return {};
  return {
    ...(i.fingerprint !== undefined && f.fp !== i.fingerprint ? { fingerprint: f.fp } : {}),
    ...(i.obfs !== undefined && f.obfs !== i.obfs && (f.obfs === "salamander" || f.obfs === "gecko") ? { obfs: f.obfs } : {}),
    // The whole tuning goes: an emptied field is a value too (back to the default). Compared by
    // its keys: the panel sends them in the order of its own fields, not of XHTTP_DEFAULT's.
    ...(i.xhttp && !fieldsEqual({ ...XHTTP_DEFAULT, ...f.xhttp }, { ...XHTTP_DEFAULT, ...i.xhttp }) ? { xhttp: f.xhttp } : {}),
    ...(f.sni443 !== i.sni443 ? { sni443: f.sni443 } : {}),
  };
}

/** The listen address. */
function listenPart({ i, f }: Ctx): Part {
  const listen = listenOf(f, i);
  if (f.listenMode === "custom" && !listen) return { errors: { listen: t("inbounds.listenRequired") } };
  return listen !== i.listen ? { listen } : {};
}

/** Where clients connect: the address, port and name they get, or the CDN in front of the node. */
function clientPart({ i, f, configChanged }: Ctx): Part {
  const cport = typedPort(f.clientPort, 0);
  if (cport === null) return { errors: { "client.port": t("errors.api.config_client_port") } };
  // Without a TLS name of its own to change (REALITY, no TLS) the SNI is not the form's.
  let client: Schemas["ClientEndpoint"] = { server: f.clientServer.trim(), port: cport, sni: i.client_sni ? f.clientSni.trim() : "", host: "" };
  if (f.cdn?.on) {
    const made = cdnClient(f.cdn, i);
    if ("errors" in made) return made;
    client = made.client;
  }
  const was = i.client;
  const clientChanged =
    client.server !== was.server ||
    client.port !== was.port ||
    (i.client_sni && client.sni !== was.sni) ||
    (client.host ?? "") !== (was.host ?? "") ||
    JSON.stringify(client.cdn ?? null) !== JSON.stringify(was.cdn ?? null);
  return !configChanged && clientChanged ? { client } : {};
}

/** The group of servers, the automatic choice, the automatic fixes and the way out. */
function routePart({ i, f }: Ctx): Part {
  // Behind a proxy the port and the name never move on their own.
  const behindProxy = f.listenMode !== "all";
  const autoPort = f.autoPort && !behindProxy;
  const autoSni = f.autoSni && !behindProxy;
  if (f.outbound === "node" && !f.exitNode) return { errors: { exit_node_id: t("inbounds.exitPick") } };
  const moved = f.outbound !== i.outbound || (f.outbound === "node" && f.exitNode !== i.exit_node_id);
  return {
    ...(f.poolId !== (i.pool_id ?? 0) ? { pool_id: f.poolId } : {}),
    ...(f.inAuto !== (i.in_auto ?? true) ? { in_auto: f.inAuto } : {}),
    ...(autoPort !== i.auto_port ? { auto_port: autoPort } : {}),
    ...(autoSni !== i.auto_sni ? { auto_sni: autoSni } : {}),
    ...(moved ? { outbound: f.outbound, ...(f.outbound === "node" ? { exit_node_id: f.exitNode } : {}) } : {}),
  };
}

/** The protocol's own certificate: dropped, or a new one (a key typed replaces the kept one). */
function certPart({ i, x }: Ctx): Part {
  if (x.clearCert && i.has_custom_cert) return { clear_cert: true };
  const cert = x.certPem.trim();
  const key = x.keyPem.trim();
  return { ...(cert !== (i.cert_pem ?? "") ? { cert_pem: cert } : {}), ...(key !== "" ? { key_pem: key } : {}) };
}

/** The expert's client formats: each JSON an object; none left clears them. */
function formatsPart({ x, configChanged }: Ctx, formatsChanged: boolean): Part {
  if (configChanged || !formatsChanged) return {};
  const next: ClientFormats = {};
  for (const k of ["clash", "singbox", "xray"] as const) {
    const raw = x.formats[k];
    if (!raw.trim()) continue;
    let parsed: unknown;
    try {
      parsed = JSON.parse(raw);
    } catch {
      return { errors: { [`formats.${k}`]: t("inbounds.expertFormatsJsonErr") } };
    }
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return { errors: { [`formats.${k}`]: t("inbounds.expertFormatsJsonErr") } };
    next[k] = parsed as Record<string, unknown>;
  }
  if (x.formats.uri.trim()) next.uri = x.formats.uri.trim();
  return Object.keys(next).length === 0 ? { clear_client_formats: true } : { client_formats: next };
}

/**
 * The PATCH of inbound i from the form: only what changed, so that a save of the name alone
 * does not touch the template. The config tab rewrites the whole template, and the structured
 * parts of the form may not change with it. The errors come of the first part that has them.
 */
export function inboundPatch(i: Inbound, f: InboundForm, x: InboundExtras): InboundPatch {
  const configChanged = f.config !== i.config;
  const { schemaChanged, patchSchema, formatsChanged } = structuredChanges(i, x);
  if (configChanged && (schemaChanged || formatsChanged)) return { errors: { config: t("inbounds.templateConflict") }, tab: "config" };
  const ctx: Ctx = { i, f, x, configChanged, schemaChanged };
  // The config tab rewrites the whole template; the dest field is a shortcut into it.
  const body: PatchBody = configChanged ? { config: f.config } : schemaChanged ? { fields: patchSchema } : {};
  const parts = [basicsPart, realityPart, wirePart, listenPart, clientPart, routePart, certPart, (c: Ctx) => formatsPart(c, formatsChanged)];
  for (const part of parts) {
    const made = part(ctx);
    if ("errors" in made) return { errors: made.errors, tab: "main" };
    Object.assign(body, made);
  }
  return { body };
}
