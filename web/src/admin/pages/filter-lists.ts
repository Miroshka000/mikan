// The ingress lists of the filters page: lists of scanners' networks the panel downloads and
// the nodes refuse with the ingress filter's deny list. The keys of their queries and the
// requests; how a list fares is filter-list-status.ts.
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, errorText, unwrap } from "../../api/client";
import { useToast } from "../../components/toast";
import { t } from "../../i18n";
import { failureText, listStatus, type IngressList, type IngressLists } from "./filter-list-status";

export const listKeys = { all: ["filters", "lists"] as const };

/** The lists; polled while one waits for its first download, which the panel makes within seconds. */
export function useIngressLists() {
  return useQuery({
    queryKey: listKeys.all,
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/filters/lists", { signal })),
    refetchInterval: (q) => (q.state.data?.items.some((l) => listStatus(l) === "waiting") ? 5_000 : false),
  });
}

/** Adding a list or changing one: the form shows what the API refused under its fields. */
export function useSaveList(target: IngressList | "new") {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: { name: string; url: string }) =>
      target === "new"
        ? unwrap(api.POST("/api/v1/filters/lists", { body }))
        : unwrap(api.PATCH("/api/v1/filters/lists/{id}", { params: { path: { id: target.id } }, body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: listKeys.all }),
  });
}

/** What a list's row does: its switch, a download now, removing it. */
export function useListActions(v: Pick<IngressLists, "max_networks" | "max_total">) {
  const qc = useQueryClient();
  const toast = useToast();
  const refetch = () => qc.invalidateQueries({ queryKey: listKeys.all });
  const onError = (e: unknown) => toast.error(errorText(e));
  const toggle = useMutation({
    mutationFn: ({ id, enabled }: { id: number; enabled: boolean }) => unwrap(api.PATCH("/api/v1/filters/lists/{id}", { params: { path: { id } }, body: { enabled } })),
    onSuccess: refetch,
    onError,
  });
  const refresh = useMutation({
    mutationFn: (id: number) => unwrap(api.POST("/api/v1/filters/lists/{id}/refresh", { params: { path: { id } } })),
    onSuccess: (l) => {
      if (l.error) toast.error(t("filters.lists.refreshFailed", { reason: failureText(l, v) }));
      else toast.ok(t("filters.lists.refreshed", { n: l.count }));
      return refetch();
    },
    onError,
  });
  const remove = useMutation({
    mutationFn: (id: number) => unwrap(api.DELETE("/api/v1/filters/lists/{id}", { params: { path: { id } } })),
    onSuccess: refetch,
    onError,
  });
  return { toggle, refresh, remove };
}
