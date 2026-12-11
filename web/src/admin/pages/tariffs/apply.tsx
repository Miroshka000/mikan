// "Apply to the subscriptions given out": a tariff changed after it was given out brings its
// subscriptions up to it in the parts the admin ticks.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, errorText, unwrap, type Tariff } from "../../../api/client";
import { qk } from "../../../api/hooks";
import { Confirm } from "../../../components/overlay";
import { useToast } from "../../../components/toast";
import { t } from "../../../i18n";

/** The parts of a tariff "apply to the subscriptions given out" can bring its users up to. */
const APPLY_PARTS = ["traffic", "devices", "speed", "groups"] as const;

type ApplyPart = (typeof APPLY_PARTS)[number];

const APPLY_DEFAULTS: Record<ApplyPart, boolean> = { traffic: false, devices: false, speed: false, groups: true };

/** The question of which parts a tariff applies to its subscriptions: ask(tr) opens it, `dialog` goes once into the page. */
export function useApplyTariff() {
  const qc = useQueryClient();
  const toast = useToast();
  const [applying, setApplying] = useState<Tariff | null>(null);
  // The parts start as the defaults for every tariff: what was ticked for one is not applied
  // to the next by surprise.
  const [parts, setParts] = useState<Record<ApplyPart, boolean>>(APPLY_DEFAULTS);
  const ask = (tr: Tariff) => {
    setParts(APPLY_DEFAULTS);
    setApplying(tr);
  };
  // A tariff changed after it was given out reaches its subscriptions in the parts chosen.
  const apply = useMutation({
    mutationFn: (id: number) => unwrap(api.POST("/api/v1/tariffs/{id}/apply", { params: { path: { id } }, body: parts })),
    onSuccess: (r) => {
      void qc.invalidateQueries({ queryKey: qk.users });
      toast.ok(t("tariffs.apply.done", { n: r.applied }));
      setApplying(null);
    },
    onError: (e) => toast.error(errorText(e)),
  });
  const dialog = (
    <Confirm
      open={!!applying}
      onOpenChange={(v) => !v && setApplying(null)}
      title={t("tariffs.apply.title", { name: applying?.name ?? "" })}
      text={applying ? t("tariffs.apply.text", { n: applying.subscribers }) : ""}
      confirm={t("tariffs.apply.confirm")}
      confirmDisabled={!APPLY_PARTS.some((p) => parts[p])}
      loading={apply.isPending}
      onConfirm={() => applying && apply.mutate(applying.id)}
    >
      <fieldset className="mt-4 flex flex-col gap-1" aria-label={t("tariffs.apply.label")}>
        {APPLY_PARTS.map((p) => (
          <label key={p} className="flex items-center gap-2 py-1.5 text-[13px]">
            <input type="checkbox" className="check" checked={parts[p]} onChange={(e) => setParts({ ...parts, [p]: e.target.checked })} />
            {t(`tariffs.apply.${p}`)}
          </label>
        ))}
      </fieldset>
    </Confirm>
  );
  return { ask, dialog };
}
