// The payment adapters of protocol v3 as payment methods: how each does, and the switch that offers it
// to the buyers. Their keys are the settings of the installation (addon-settings.ts).
import { mutationOptions, useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { api, unwrap, type Schemas } from "../client";
import { qk } from "./keys";

export type PaymentMethod = Schemas["PaymentMethodView"];

/** How often the methods are asked about again: while one that is on does not answer, and otherwise. */
const SILENT_MS = 5_000;
const WATCHED_MS = 30_000;

/** The payment methods of protocol v3, none on a panel without its addons. */
export function usePaymentMethods(enabled = true) {
  return useQuery({
    queryKey: qk.paymentMethods,
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/payment-methods", { signal })),
    enabled,
    select: (r) => r.items,
    refetchInterval: (q) => (q.state.data?.items.some((m) => m.reason === "not_polling") ? SILENT_MS : WATCHED_MS),
  });
}

/**
 * Switches a method on or off. Before it is on, the panel asks the provider about the saved keys, for up
 * to 40 seconds; the cache changes only with the answer. `rev` is that of the settings the admin saw.
 */
export function switchingPaymentMethod(qc: QueryClient, iid: string) {
  return mutationOptions({
    mutationFn: ({ enabled }: { enabled: boolean; rev: number | undefined }) => unwrap(api.PATCH("/api/v1/payment-methods/{iid}", { params: { path: { iid } }, body: { enabled } })),
    onSuccess: (now) => qc.setQueryData<Schemas["PaymentMethodsOutputBody"]>(qk.paymentMethods, (all) => all && { ...all, items: all.items.map((m) => (m.iid === iid ? now : m)) }),
    // A refusal is read again too: it is the last failure, or somebody saved the settings meanwhile.
    onSettled: () => {
      for (const queryKey of [qk.paymentMethods, qk.paymentSettings, qk.addonInstall(iid)]) void qc.invalidateQueries({ queryKey });
    },
  });
}

export const useSwitchPaymentMethod = (iid: string) => useMutation(switchingPaymentMethod(useQueryClient(), iid));
