// The settings of an addon of protocol v3: its form with what is saved, a save, and the addon's own check.
import { mutationOptions, useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { api, unwrap, type Schemas } from "../client";
import { withSavedSecrets } from "./addon-secrets-v3";
import { qk } from "./keys";

export function useAddonSettings(iid: string) {
  return useQuery({
    queryKey: qk.addonSettings(iid),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/addon-installs/{iid}/settings", { params: { path: { iid } }, signal })),
  });
}

/**
 * A save of the whole form, with the secrets entered in it. The addon looks at the values first, for up
 * to half a minute. The cache of mutations holds what each was called with, here secrets and a password:
 * with no time to keep it, the caller's reset() once the save is settled drops them.
 */
export function savingAddonSettings(qc: QueryClient, iid: string) {
  return mutationOptions({
    gcTime: 0,
    mutationFn: (body: Schemas["AddonSettingsSaveInputBody"]) => unwrap(api.PUT("/api/v1/addon-installs/{iid}/settings", { params: { path: { iid } }, body })),
    onSuccess: (saved, { values, secrets }) => {
      qc.setQueryData<Schemas["AddonSettingsView"]>(qk.addonSettings(iid), (view) => view && { ...view, ...saved, values, secrets: withSavedSecrets(view.secrets, secrets, saved.saved_at) });
      // A new host raises the grant: what else is read of the installation is old.
      void qc.invalidateQueries({ queryKey: qk.addonInstall(iid) });
    },
    // A payment method may be complete now, or its provider has just refused the keys.
    onSettled: () => void qc.invalidateQueries({ queryKey: qk.paymentMethods }),
  });
}

export const useSaveAddonSettings = (iid: string) => useMutation(savingAddonSettings(useQueryClient(), iid));

/** Asks the addon how it does with what is saved, for up to half a minute; the card of the addon shows the answer too. */
export function useCheckAddon(iid: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/addon-installs/{iid}/check", { params: { path: { iid } } })),
    onSettled: () => {
      for (const queryKey of [qk.addonInstall(iid), qk.paymentMethods]) void qc.invalidateQueries({ queryKey });
    },
  });
}
