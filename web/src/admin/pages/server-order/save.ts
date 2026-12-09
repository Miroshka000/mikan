// The save of «Порядок в подписке»: the sections' order, then the servers' with their sections,
// each sent only when it moved (savePlan).
import { useMutation, useQueryClient, type QueryClient, type UseMutationOptions } from "@tanstack/react-query";
import { api, ApiError, errorText, unwrap, type Schemas } from "../../../api/client";
import { qk, sectionActions } from "../../../api/hooks";
import { useToast } from "../../../components/toast";
import { t } from "../../../i18n";
import { staleOrder, type OrderSave } from "./model";

/** What a save sends the two orders with, and what follows it. */
export type OrderSaveDone = {
  /** PUT /api/v1/sections/order. */
  orderSections: (ids: number[]) => Promise<unknown>;
  /** PUT /api/v1/inbounds/order. */
  orderServers: (body: Schemas["OrderServersInputBody"]) => Promise<unknown>;
  onSaved: () => void;
  /** The panel refused an order made on lists that changed meanwhile (staleOrder). */
  onStale: () => void;
};

/**
 * The order's save. The sections' order goes first: refused (a section came or went meanwhile),
 * the servers stay as they were. Done: onSaved; refused as made on lists that changed meanwhile:
 * onStale, and the lists are read again.
 */
export function orderSaveOptions(
  qc: QueryClient,
  toast: { ok: (text: string) => void; error: (text: string) => void },
  { orderSections, orderServers, onSaved, onStale }: OrderSaveDone,
): UseMutationOptions<void, Error, OrderSave> {
  return {
    mutationFn: async ({ sections, servers }) => {
      if (sections) await orderSections(sections);
      if (servers) await orderServers(servers);
    },
    onSuccess: () => {
      toast.ok(t("serverOrder.saved"));
      onSaved();
    },
    onError: (e) => {
      // Servers or sections came or went while the admin was ordering: the lists are read again.
      if (e instanceof ApiError && staleOrder(e.codes)) {
        onStale();
        toast.error(t("serverOrder.stale"));
        return;
      }
      toast.error(errorText(e));
    },
    // The nodes follow their first servers: their list moves too. A server put in another
    // section moves its address's section_id, which the protocols' address lists show. The
    // sections are read again after a refusal too: one deleted elsewhere would keep its heading
    // and have every save refused.
    onSettled: (_data, _error, plan) => {
      void qc.invalidateQueries({ queryKey: qk.sections });
      void qc.invalidateQueries({ queryKey: plan.servers?.section_ids ? qk.inbounds : qk.serverOrder });
      void qc.invalidateQueries({ queryKey: qk.nodes });
    },
  };
}

/** The order's save as the window makes it (orderSaveOptions). */
export function useOrderSave({ onSaved, onStale }: Pick<OrderSaveDone, "onSaved" | "onStale">) {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation(
    orderSaveOptions(qc, toast, {
      orderSections: sectionActions.order,
      orderServers: (body) => unwrap(api.PUT("/api/v1/inbounds/order", { body })),
      onSaved,
      onStale,
    }),
  );
}
