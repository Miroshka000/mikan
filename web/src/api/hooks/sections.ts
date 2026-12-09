// The sections of servers (#347): headings the clients see the subscriptions' servers under, in
// an order of their own. A server is put in one with the servers' order or with its address.
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap, type Schemas } from "../client";
import { qk } from "./keys";

/** The sections of servers in their order. enabled false: nothing is asked (a window shut). */
export function useSections(enabled = true) {
  return useQuery({ queryKey: qk.sections, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/sections", { signal })), enabled });
}

export const sectionActions = {
  create: (body: Schemas["CreateSectionInputBody"]) => unwrap(api.POST("/api/v1/sections", { body })),
  update: ({ id, body }: { id: number; body: Schemas["PatchSectionInputBody"] }) => unwrap(api.PATCH("/api/v1/sections/{id}", { params: { path: { id } }, body })),
  /** Its servers go back to none. */
  remove: (id: number) => unwrap(api.DELETE("/api/v1/sections/{id}", { params: { path: { id } } })),
  order: (ids: number[]) => unwrap(api.PUT("/api/v1/sections/order", { body: { ids } })),
};

/** A section made or changed: the sections are read again (a refused change too: it may be of one deleted elsewhere). */
export function useSectionMutation<TArgs, TResult>(fn: (args: TArgs) => Promise<TResult>) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSettled: () => void qc.invalidateQueries({ queryKey: qk.sections }),
  });
}
