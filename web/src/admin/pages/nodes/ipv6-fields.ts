// A node's IPv6, its country and the IP version of its cascade links, as the API gives them.
// The cascade keeps a version per link (CascadeExit.transport_ip_version); the screens set one
// for all of a node's links to the next nodes, and say when they differ.
import type { Schemas } from "../../../api/client";

type Node = Schemas["NodeInfo"];
type Cascade = Schemas["CascadeView"];
type NodePatch = Schemas["PatchNodeInputBody"];
type CascadePatch = Schemas["CascadePatchInputBody"];

/** How the node's own traffic leaves to the internet: both families, one, or one first. */
export const EGRESS_IP_VERSIONS = ["dual", "ipv4", "ipv4-prefer", "ipv6", "ipv6-prefer"] as const satisfies readonly NonNullable<NodePatch["egress_ip_version"]>[];
export type EgressIPVersion = (typeof EGRESS_IP_VERSIONS)[number];

/** How a node reaches the next one of a cascade. */
export type CascadeIPVersion = Schemas["CascadeExit"]["transport_ip_version"];
export const CASCADE_IP_VERSIONS = ["auto", "ipv4", "ipv6", "ipv4-prefer", "ipv6-prefer"] as const satisfies readonly CascadeIPVersion[];

export type NodeIPv6 = {
  /** The node reaches the internet over IPv6. */
  ok: boolean;
  /** The IPv6 address the node found on itself, if any. */
  detected: string;
  /** The IPv6 address or name the admin gave the node. */
  host: string;
  egress: EgressIPVersion;
};

export function nodeIPv6(n: Node): NodeIPv6 {
  // "" is both families, as the system's routes have it.
  return { ok: n.ipv6_ok, detected: n.ipv6_detected, host: n.ipv6_host, egress: n.egress_ip_version || "dual" };
}

/** The node form's part for these fields. */
export type IPv6Form = { ipv6_host: string; egress_ip_version: EgressIPVersion; country: string };

export function ipv6Form(n: Node): IPv6Form {
  return { ipv6_host: n.ipv6_host, egress_ip_version: nodeIPv6(n).egress, country: n.country };
}

/** A country as it is saved: two letters, upper case, or empty. */
export const countryCode = (s: string) => s.trim().toUpperCase();
export const countryValid = (s: string) => countryCode(s) === "" || /^[A-Z]{2}$/.test(countryCode(s));

/** The part of PATCH /nodes/{id} for these fields: only what changed. */
export function ipv6Patch(n: Node, f: IPv6Form): Pick<NodePatch, "ipv6_host" | "egress_ip_version" | "country"> {
  const out: Pick<NodePatch, "ipv6_host" | "egress_ip_version" | "country"> = {};
  const v6 = nodeIPv6(n);
  if (f.ipv6_host.trim() !== v6.host) out.ipv6_host = f.ipv6_host.trim();
  if (f.egress_ip_version !== v6.egress) out.egress_ip_version = f.egress_ip_version;
  if (countryCode(f.country) !== n.country) out.country = countryCode(f.country);
  return out;
}

/**
 * The IP version of the node's links to the next nodes: supported when it has any, the one of
 * its first link, and mixed when its links do not share one.
 */
export function cascadeIPVersion(c: Cascade | undefined): { supported: boolean; value: CascadeIPVersion; mixed: boolean } {
  const links = c?.exits ?? [];
  const value = links[0]?.transport_ip_version ?? "auto";
  return { supported: links.length > 0, value, mixed: links.some((e) => e.transport_ip_version !== value) };
}

/** The part of PATCH /nodes/{id}/cascade that gives every link of the node version v: only the links that change. */
export function cascadeIPPatch(c: Cascade | undefined, v: CascadeIPVersion): Pick<CascadePatch, "exits"> {
  const exits = (c?.exits ?? []).filter((e) => e.transport_ip_version !== v).map((e) => ({ node_id: e.node_id, transport_ip_version: v }));
  return exits.length ? { exits } : {};
}

/** The family a link is pinned to or prefers, for a badge: nothing when it is automatic. */
export function ipVersionBadge(v: CascadeIPVersion | EgressIPVersion): "v4" | "v6" | "" {
  if (v === "ipv4" || v === "ipv4-prefer") return "v4";
  if (v === "ipv6" || v === "ipv6-prefer") return "v6";
  return "";
}
