// The server's routing: the external proxies, the groups of ways out, the profiles of rules and
// the geo bases.
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap, type Schemas } from "../client";
import { qk, type GeoKind } from "./keys";

/** The external proxies of the server's routing, their secrets never. */
export function useRoutingOutbounds() {
  return useQuery({ queryKey: qk.routingOutbounds, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/routing/outbounds", { signal })) });
}

/** The groups of ways out a node's core picks from. */
export function useRoutingGroups() {
  return useQuery({ queryKey: qk.routingGroups, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/routing/groups", { signal })) });
}

/** The profiles of rules, each with its rules in order and the nodes it is assigned to. */
export function useRoutingProfiles() {
  return useQuery({ queryKey: qk.routingProfiles, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/routing/profiles", { signal })) });
}

/** A node's profiles in order and how the node applied them, followed as the nodes' list is. */
export function useNodeRouting(id: number) {
  return useQuery({
    queryKey: qk.nodeRouting(id),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/nodes/{id}/routing", { params: { path: { id } }, signal })),
    refetchInterval: 30_000,
  });
}

/** The geo bases the panel holds; followed closely while they download. */
export function useRoutingGeo() {
  return useQuery({
    queryKey: qk.routingGeo,
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/routing/geo", { signal })),
    refetchInterval: (q) => (q.state.data?.refreshing ? 3_000 : false),
  });
}

/** The categories (geosite) or codes (geoip) of a loaded base, for a rule's form. */
export function useRoutingGeoNames(kind: GeoKind, enabled: boolean) {
  return useQuery({
    queryKey: qk.routingGeoNames(kind),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/routing/geo/names", { params: { query: { kind } }, signal })),
    enabled,
    staleTime: 300_000,
  });
}

/** A change of the routing: every part of it is read again after it. */
export function useRoutingMutation<TArgs, TResult>(fn: (args: TArgs) => Promise<TResult>) {
  const qc = useQueryClient();
  return useMutation({ mutationFn: fn, onSettled: () => void qc.invalidateQueries({ queryKey: qk.routing }) });
}

type ProfileRule = { profile: number; rule: number };

export const routingActions = {
  createOutbound: (body: Schemas["EgressOutboundInput"]) => unwrap(api.POST("/api/v1/routing/outbounds", { body })),
  updateOutbound: ({ id, body }: { id: number; body: Schemas["EgressOutboundInput"] }) => unwrap(api.PATCH("/api/v1/routing/outbounds/{id}", { params: { path: { id } }, body })),
  removeOutbound: (id: number) => unwrap(api.DELETE("/api/v1/routing/outbounds/{id}", { params: { path: { id } } })),
  createGroup: (body: Schemas["EgressGroupInput"]) => unwrap(api.POST("/api/v1/routing/groups", { body })),
  updateGroup: ({ id, body }: { id: number; body: Schemas["EgressGroupInput"] }) => unwrap(api.PATCH("/api/v1/routing/groups/{id}", { params: { path: { id } }, body })),
  removeGroup: (id: number) => unwrap(api.DELETE("/api/v1/routing/groups/{id}", { params: { path: { id } } })),
  createProfile: (body: Schemas["RoutingProfileInput"]) => unwrap(api.POST("/api/v1/routing/profiles", { body })),
  updateProfile: ({ id, body }: { id: number; body: Schemas["RoutingProfileInput"] }) => unwrap(api.PATCH("/api/v1/routing/profiles/{id}", { params: { path: { id } }, body })),
  removeProfile: (id: number) => unwrap(api.DELETE("/api/v1/routing/profiles/{id}", { params: { path: { id } } })),
  createRule: ({ profile, body }: { profile: number; body: Schemas["RoutingRuleInput"] }) => unwrap(api.POST("/api/v1/routing/profiles/{id}/rules", { params: { path: { id: profile } }, body })),
  updateRule: ({ profile, rule, body, signal }: ProfileRule & { body: Schemas["RoutingRuleInput"]; signal?: AbortSignal }) =>
    unwrap(api.PATCH("/api/v1/routing/profiles/{id}/rules/{rule_id}", { params: { path: { id: profile, rule_id: rule } }, body, signal })),
  removeRule: ({ profile, rule }: ProfileRule) => unwrap(api.DELETE("/api/v1/routing/profiles/{id}/rules/{rule_id}", { params: { path: { id: profile, rule_id: rule } } })),
  orderRules: ({ profile, ids }: { profile: number; ids: number[] }) => unwrap(api.PUT("/api/v1/routing/profiles/{id}/rules/order", { params: { path: { id: profile } }, body: { ids } })),
  setNodeProfiles: ({ node, profiles }: { node: number; profiles: Schemas["NodeProfile"][] }) => unwrap(api.PUT("/api/v1/nodes/{id}/routing", { params: { path: { id: node } }, body: { profiles } })),
  probe: ({ node, target }: { node: number; target: string }) => unwrap(api.POST("/api/v1/nodes/{id}/routing/probe", { params: { path: { id: node } }, body: { target } })),
  test: ({ node, body }: { node: number; body: Schemas["RouteTestInput"] }) => unwrap(api.POST("/api/v1/nodes/{id}/routing/test", { params: { path: { id: node } }, body })),
  configureGeo: (body: Schemas["GeoConfig"]) => unwrap(api.PATCH("/api/v1/routing/geo", { body })),
  refreshGeo: (kinds?: GeoKind[]) => unwrap(api.POST("/api/v1/routing/geo/refresh", { body: { kinds } })),
};
