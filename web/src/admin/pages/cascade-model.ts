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

/**
 * The node's routing rules take other nodes' traffic before the route does. A node without a
 * relay shows them on: the relay a save makes takes them unless a loop or too long a chain
 * comes of them.
 */
const relayRules = (relay: Relay | undefined): boolean => relay?.rules ?? true;

/** The relay form as its inputs hold it. */
export type RelayDraft = { route: ExitRoute; rules: boolean; auto: boolean; dest: string; sni: string; autoPort: boolean; port: string };

export function relayDraftOf(relay: Relay | undefined): RelayDraft {
  return {
    route: relayRoute(relay),
    rules: relayRules(relay),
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
  const rules = d.rules !== relayRules(relay);
  const target = targetChanged(relay, d);
  const port = portChanged(relay, d);
  const site = d.auto ? { auto_sni: true } : { auto_sni: false, dest: d.dest.trim(), ...(ip ? { server_name: d.sni.trim() } : {}) };
  const own = d.autoPort ? { auto_port: true } : { auto_port: false, port: d.port.trim() };
  return {
    // The route goes every time: the body asks for it. The rules go only when switched: the
    // relay a save makes takes them as the panel judges, off where a loop or too long a chain
    // would come of them.
    body: { ...routeFields(d.route), ...(rules ? { rules: d.rules } : {}), ...(target ? site : {}), ...(port ? own : {}) },
    changed: !sameRoute(d.route, relayRoute(relay)) || rules || target || port,
    siteMissing: !!relay && !d.auto && (!d.dest.trim() || (ip && !d.sni.trim())),
    portMissing: !!relay && !d.autoPort && !d.port.trim(),
    exitMissing: d.route.outbound === "node" && !d.route.exit_node_id,
  };
}

/** PATCH /nodes/{id}/cascade that gives every link of the node version v; null when none changes. */
export function ipVersionBody(c: Cascade, v: CascadeIPVersion): CascadePatch | null {
  const patch = cascadeIPPatch(c, v);
  return patch.exits ? patch : null;
}
