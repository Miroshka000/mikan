// The groups of clients: what their clients see (tariffs, servers, addresses, an own page).
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap, type Schemas } from "../client";
import { qk } from "./keys";

/**
 * The groups of clients: each with its clients, tariffs, servers and the addresses shown by it.
 * enabled false: nothing is asked (a picker that does not offer groups).
 */
export function useGroups(enabled = true) {
  return useQuery({ queryKey: qk.groups, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/groups", { signal })), enabled });
}

/**
 * A group decides what its clients see: the users, the tariffs (their groups) and the
 * addresses' audiences are read again with the groups. `users` false: a change that moves no
 * client's view (a new group, its place, its own page): the users are not asked again.
 */
export function useGroupMutation<TArgs, TResult>(fn: (args: TArgs) => Promise<TResult>, opts: { users?: boolean } = {}) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: qk.groups });
      if (opts.users !== false) void qc.invalidateQueries({ queryKey: qk.users });
      void qc.invalidateQueries({ queryKey: qk.tariffs });
      void qc.invalidateQueries({ queryKey: qk.inbounds });
    },
  });
}

export const groupActions = {
  create: (body: Schemas["CreateGroupInputBody"]) => unwrap(api.POST("/api/v1/groups", { body })),
  update: ({ id, body }: { id: number; body: Schemas["PatchGroupInputBody"] }) => unwrap(api.PATCH("/api/v1/groups/{id}", { params: { path: { id } }, body })),
  remove: (id: number) => unwrap(api.DELETE("/api/v1/groups/{id}", { params: { path: { id } } })),
  order: (ids: number[]) => unwrap(api.PUT("/api/v1/groups/order", { body: { ids } })),
  /** The group's own subscription page: config saved as its own. */
  // A brand left out stays the group's as it is.
  putPage: ({ id, ...body }: { id: number; config: Schemas["Page"]; brand?: string; brand_accent?: string }) => unwrap(api.PUT("/api/v1/groups/{id}/page", { params: { path: { id } }, body })),
  /** The panel's page for the group again. */
  removePage: (id: number) => unwrap(api.DELETE("/api/v1/groups/{id}/page", { params: { path: { id } } })),
};

/** The subscription page a group's clients see: its own, or the panel's (own false). */
export function useGroupPage(id: number | undefined) {
  return useQuery({
    queryKey: qk.groupPage(id ?? 0),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/groups/{id}/page", { params: { path: { id: id! } }, signal })),
    enabled: !!id,
  });
}
