// The state of a tariff's form: its fields and the refusals under them, the lists they are
// checked against, what the form gives now, and the save.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";
import { api, unwrap, type Schemas, type Tariff } from "../../../api/client";
import { qk, useGroups, useInbounds, usePackages, usePaymentSettings, usePools } from "../../../api/hooks";
import { useToast } from "../../../components/toast";
import { t } from "../../../i18n";
import { useFields } from "../../../lib/draft";
import { onFormError } from "../../../lib/fields";
import { canBuy, fitsTariff } from "../sale-rules";
import { formOf, formQuotas, tariffBody, type Errors } from "./model";

/** The save of the form: a PUT of the tariff there is, a POST of a new one; a refusal of a field shows under it. */
function useSaveTariff(saved: Tariff | null, setErrors: (errors: Errors) => void) {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: (body: Schemas["TariffBody"]) =>
      saved ? unwrap(api.PUT("/api/v1/tariffs/{id}", { params: { path: { id: saved.id } }, body })) : unwrap(api.POST("/api/v1/tariffs", { body })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: qk.tariffs });
      void qc.invalidateQueries({ queryKey: qk.paymentSettings });
      toast.ok(saved ? t("tariffs.saved") : t("tariffs.created"));
    },
    onError: (e) => {
      onFormError(e, toast, setErrors);
    },
  });
}

/**
 * The form of tariff saved (null: a new one) with what it is checked against: the server groups,
 * the packages, the protocols and the clients' groups; the refusals by field, the packages that
 * fit what the form gives now, and the submit, which shuts the drawer once the tariff is saved.
 */
export function useTariffEditor(saved: Tariff | null, onClose: () => void) {
  const [form, set] = useFields(() => formOf(saved));
  const allPools = usePools();
  // With selling off the sale block is hidden; its values stay as they were.
  const selling = usePaymentSettings().data?.enabled === true;
  const allPackages = usePackages();
  const inbounds = useInbounds();
  const clientGroups = useGroups();
  const [errors, setErrors] = useState<Errors>({});
  const save = useSaveTariff(saved, setErrors);
  // What the form gives now: the packages that add to it can be gifts and be bought.
  const draft = formQuotas(form, clientGroups.data, inbounds.data);
  const tariffId = saved?.id ?? 0;
  const giftable = (allPackages.data ?? []).filter((p) => fitsTariff(p, draft));
  const buyable = (allPackages.data ?? []).filter((p) => canBuy(p, fitsTariff(p, draft), tariffId));

  const submit = (e: FormEvent) => {
    e.preventDefault();
    const made = tariffBody(form, {
      pools: allPools.isSuccess ? allPools.data : undefined,
      packages: allPackages.isSuccess ? allPackages.data : undefined,
      draft,
      savedGroup: saved?.group_id ?? 0,
    });
    if ("errors" in made) {
      setErrors(made.errors);
      return;
    }
    setErrors({});
    // The drawer shuts by the mutate's own callback: a late answer of an opening gone shuts nothing.
    save.mutate(made.body, { onSuccess: onClose });
  };

  return { form, set, errors, selling, allPools, allPackages, inbounds, draft, giftable, buyable, save, submit };
}

/** The tariff's form and what its sections read beside it. */
export type TariffEditor = ReturnType<typeof useTariffEditor>;
