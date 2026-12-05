// «Выход и каскад» of a node without its screen: the way out its protocols share, the check
// of an exit node, when the relay is worth showing open, and the relay form's draft against
// what the node holds, down to the body of PATCH /nodes/{id}/cascade.
import type { Schemas } from "../../api/client";
import { destIsIP } from "../../lib/format";
import { inboundRoute, routeFields, sameRoute, type ExitRoute } from "./inbound/exit-state";
import { cascadeIPPatch, type CascadeIPVersion } from "./nodes/ipv6-fields";

type Cascade = Schemas["CascadeView"];
type Relay = NonNullable<Cascade["relay"]>;
type CascadePatch = Schemas["CascadePatchInputBody"];

/** The way out every protocol takes; null when they leave differently or there are none. */
export function sharedRoute(inbounds: readonly Pick<Schemas["InboundView"], "outbound" | "exit_node_id">[]): ExitRoute | null {
  const [first, ...rest] = inbounds;
  if (!first) return null;
  const route = inboundRoute(first);
  return rest.every((i) => sameRoute(route, inboundRoute(i))) ? route : null;
}

/** The exit node a route leaves through, as this node checked it; none for WARP or a direct way. */
export function exitOf(c: Cascade | undefined, route: ExitRoute): Cascade["exits"][number] | undefined {
  return route.outbound === "node" ? c?.exits.find((e) => e.node_id === route.exit_node_id) : undefined;
}

/** Where the relay sends other nodes' traffic; a node without a relay sends it out directly. */
export const relayRoute = (relay: Relay | undefined): ExitRoute => ({ outbound: relay?.outbound ?? "direct", exit_node_id: relay?.exit_node_id });

/** The relay is in use: other nodes leave through it, or it sends their traffic on past this server. */
export const relayActive = (relay: Relay | undefined): boolean => !!relay && (relay.sources.length > 0 || relay.outbound !== "direct");

/** The relay form as its inputs hold it. */
export type RelayDraft = { route: ExitRoute; auto: boolean; dest: string; sni: string; autoPort: boolean; port: string };

export function relayDraftOf(relay: Relay | undefined): RelayDraft {
  return {
    route: relayRoute(relay),
    auto: relay?.auto_sni ?? true,
    dest: relay?.dest ?? "",
    sni: relay?.server_name ?? "",
    autoPort: relay?.auto_port ?? true,
    port: relay?.port ?? "",
  };
}

/** The site goes with the route only when it changed: back to the panel's, or the admin's own. */
function targetChanged(relay: Relay | undefined, d: RelayDraft): boolean {
  if (!relay) return false;
  if (d.auto !== relay.auto_sni) return true;
  return !d.auto && (d.dest.trim() !== relay.dest || (destIsIP(d.dest) && d.sni.trim() !== relay.server_name));
}

function portChanged(relay: Relay | undefined, d: RelayDraft): boolean {
  return !!relay && (d.autoPort !== relay.auto_port || (!d.autoPort && d.port.trim() !== relay.port));
}

/** What the relay form would save, and what keeps it from being saved yet. */
export type RelayPatch = { body: CascadePatch; changed: boolean; siteMissing: boolean; portMissing: boolean; exitMissing: boolean };

export function relayPatch(relay: Relay | undefined, d: RelayDraft): RelayPatch {
  const ip = destIsIP(d.dest);
  const target = targetChanged(relay, d);
  const port = portChanged(relay, d);
  const site = d.auto ? { auto_sni: true } : { auto_sni: false, dest: d.dest.trim(), ...(ip ? { server_name: d.sni.trim() } : {}) };
  const own = d.autoPort ? { auto_port: true } : { auto_port: false, port: d.port.trim() };
  return {
    // The route goes every time: the body asks for it.
    body: { ...routeFields(d.route), ...(target ? site : {}), ...(port ? own : {}) },
    changed: !sameRoute(d.route, relayRoute(relay)) || target || port,
    siteMissing: !!relay && !d.auto && (!d.dest.trim() || (ip && !d.sni.trim())),
    portMissing: !!relay && !d.autoPort && !d.port.trim(),
    exitMissing: d.route.outbound === "node" && !d.route.exit_node_id,
  };
}

/**
 * PATCH /nodes/{id}/cascade for the IP version of the node's links: the relay's route as it is
 * (the body needs one) with the version; null when the version does not change or the server
 * does not know it.
 */
export function ipVersionBody(c: Cascade, v: CascadeIPVersion): CascadePatch | null {
  const patch = cascadeIPPatch(c, v);
  // The typed body does not know the version yet (ipv6-fields): it is merged in as it is.
  return Object.keys(patch).length ? Object.assign<CascadePatch, Record<string, string>>(routeFields(relayRoute(c.relay)), patch) : null;
}
