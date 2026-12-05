// A node's IPv6, its country and the IP version of its cascade links, as the panel's next API
// gives them. The generated types do not have these fields yet: they are read here from what
// the server sends, and sent back only to a server that has them, since the API refuses a
// field it does not know. Everything else reads them through this file.
// TODO(M1): once WF-1's schema is merged, read the typed fields of Schemas["NodeInfo"] and
// Schemas["CascadeView"] here and type the bodies.
import type { Schemas } from "../../../api/client";

type Node = Schemas["NodeInfo"];
type Cascade = Schemas["CascadeView"];

/** How the node's own traffic leaves to the internet: both families, one, or one first. */
export const EGRESS_IP_VERSIONS = ["dual", "ipv4", "ipv4-prefer", "ipv6", "ipv6-prefer"] as const;
export type EgressIPVersion = (typeof EGRESS_IP_VERSIONS)[number];

/** How a node reaches the next one of a cascade. */
export const CASCADE_IP_VERSIONS = ["auto", "ipv4", "ipv6", "ipv4-prefer", "ipv6-prefer"] as const;
export type CascadeIPVersion = (typeof CASCADE_IP_VERSIONS)[number];

/** The fields as the server may send them. */
type NodeWire = { ipv6_ok?: unknown; ipv6_detected?: unknown; ipv6_host?: unknown; egress_ip_version?: unknown; country?: unknown };
type CascadeWire = { ip_version?: unknown };

const text = (v: unknown) => (typeof v === "string" ? v : "");
const oneOf = <T extends string>(list: readonly T[], v: unknown): T | undefined => (list.some((x) => x === v) ? (v as T) : undefined);

export type NodeIPv6 = {
  /** The server reports IPv6 at all: its fields are shown and saved only then. */
  supported: boolean;
  /** The node reaches the internet over IPv6. */
  ok: boolean;
  /** The IPv6 address the node found on itself, if any. */
  detected: string;
  /** The IPv6 address or name the admin gave the node. */
  host: string;
  egress: EgressIPVersion;
};

export function nodeIPv6(n: Node): NodeIPv6 {
  const w = n as Node & NodeWire;
  return {
    supported: "ipv6_ok" in w || "ipv6_host" in w || "egress_ip_version" in w,
    ok: w.ipv6_ok === true,
    detected: text(w.ipv6_detected),
    host: text(w.ipv6_host),
    egress: oneOf(EGRESS_IP_VERSIONS, w.egress_ip_version) ?? "dual",
  };
}

/** The node's country (ISO 3166-1 alpha-2), for the filter of sites by their TLD. */
export function nodeCountry(n: Node): { supported: boolean; code: string } {
  const w = n as Node & NodeWire;
  return { supported: "country" in w, code: text(w.country) };
}

/** The node form's part for these fields. */
export type IPv6Form = { ipv6_host: string; egress_ip_version: EgressIPVersion; country: string };

export function ipv6Form(n: Node): IPv6Form {
  const v6 = nodeIPv6(n);
  return { ipv6_host: v6.host, egress_ip_version: v6.egress, country: nodeCountry(n).code };
}

/** A country as it is saved: two letters, upper case, or empty. */
export const countryCode = (s: string) => s.trim().toUpperCase();
export const countryValid = (s: string) => countryCode(s) === "" || /^[A-Z]{2}$/.test(countryCode(s));

/**
 * The part of PATCH /nodes/{id} for these fields: only those the server has, only what
 * changed. The typed body does not know them yet, so it is merged in as it is.
 */
export function ipv6Patch(n: Node, f: IPv6Form): Record<string, string> {
  const out: Record<string, string> = {};
  const v6 = nodeIPv6(n);
  if (v6.supported) {
    if (f.ipv6_host.trim() !== v6.host) out.ipv6_host = f.ipv6_host.trim();
    if (f.egress_ip_version !== v6.egress) out.egress_ip_version = f.egress_ip_version;
  }
  const country = nodeCountry(n);
  if (country.supported && countryCode(f.country) !== country.code) out.country = countryCode(f.country);
  return out;
}

/** The IP version of the node's cascade links, when GET /nodes/{id}/cascade reports it. */
export function cascadeIPVersion(c: Cascade | undefined): { supported: boolean; value: CascadeIPVersion } {
  const w = c as (Cascade & CascadeWire) | undefined;
  return { supported: !!w && "ip_version" in w, value: oneOf(CASCADE_IP_VERSIONS, w?.ip_version) ?? "auto" };
}

/** The part of PATCH /nodes/{id}/cascade for it: only to a server that has the field, only a change. */
export function cascadeIPPatch(c: Cascade | undefined, v: CascadeIPVersion): Record<string, string> {
  const now = cascadeIPVersion(c);
  return now.supported && v !== now.value ? { ip_version: v } : {};
}

/** The family a link is pinned to or prefers, for a badge: nothing when it is automatic. */
export function ipVersionBadge(v: CascadeIPVersion | EgressIPVersion): "v4" | "v6" | "" {
  if (v === "ipv4" || v === "ipv4-prefer") return "v4";
  if (v === "ipv6" || v === "ipv6-prefer") return "v6";
  return "";
}
