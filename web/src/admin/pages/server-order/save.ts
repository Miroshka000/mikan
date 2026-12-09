// The save of «Порядок в подписке»: the sections' order, then the servers' with their sections,
// each sent only when it moved (savePlan).
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, ApiError, errorText, unwrap } from "../../../api/client";
import { qk, sectionActions } from "../../../api/hooks";
import { useToast } from "../../../components/toast";
import { t } from "../../../i18n";
import { staleOrder, type OrderSave } from "./model";

/**
 * The order's save. The sections' order goes first: refused (a section came or went meanwhile),
 * the servers stay as they were. Done: onSaved; refused as made on lists that changed meanwhile:
 * onStale, and the lists are read again.
 */
export function useOrderSave({ onSaved, onStale }: { onSaved: () => void; onStale: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: async ({ sections, servers }: OrderSave) => {
      if (sections) await sectionActions.order(sections);
      if (servers) await unwrap(api.PUT("/api/v1/inbounds/order", { body: servers }));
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
  });
}
