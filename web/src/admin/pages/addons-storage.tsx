import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Database } from "lucide-react";
import { useId, useState, type FormEvent } from "react";
import { api, errorText, unwrap, type Schemas } from "../../api/client";
import { qk } from "../../api/hooks";
import { Drawer, DrawerFooter } from "../../components/overlay";
import { SwitchRow } from "../../components/switch";
import { useToast } from "../../components/toast";
import { Button, Field } from "../../components/ui";
import { t } from "../../i18n";
import { useRecordDrawer } from "../../lib/opening";
import { Row } from "./addon-row";

type Storage = Schemas["AddonStorageView"];

function useAddonStorage() {
  return useQuery({ queryKey: qk.addonStorage, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/addon-storage", { signal })) });
}

/**
 * How much each addon may keep in its own store: 256 MiB unless the admin sets another bound,
 * or none at all past a warning about the disk and the backups.
 */
export function StorageRow() {
  const q = useAddonStorage();
  // The bound as it was when the drawer opened: a read of it meanwhile leaves the form as typed.
  const [editing, setEditing] = useState<Storage | null>(null);
  const editor = useRecordDrawer(editing);
  const v = q.data;
  const state = !v
    ? q.isError
      ? { tone: "bad" as const, text: t("common.loadFailed") }
      : undefined
    : v.unlimited
      ? { tone: "warn" as const, text: t("addons.storage.unlimitedShort") }
      : { tone: "ok" as const, text: t("addons.storage.limitShort", { mib: v.limit_mib }) };
  return (
    <>
      <Row
        icon={Database}
        name={t("addons.storage.title")}
        sub={t("addons.storage.sub")}
        state={state}
        actions={
          <Button size="sm" variant="glass" onClick={() => setEditing(v ?? null)} disabled={!v}>
            {t("addons.configure")}
          </Button>
        }
      />
      {editor.record ? <StorageDrawer key={editor.key} storage={editor.record} open={editor.open} onClose={() => setEditing(null)} onClosed={editor.onClosed} /> : null}
    </>
  );
}

/** The bound of the addons' stores: mounted anew at each opening (useRecordDrawer), its form starts from storage. */
function StorageDrawer({ storage, open, onClose, onClosed }: { storage: Storage; open: boolean; onClose: () => void; onClosed: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const form = useId();
  const [free, setFree] = useState(storage.unlimited);
  const [mib, setMib] = useState(String(storage.limit_mib));
  const [error, setError] = useState("");
  const fallback = storage.default_mib;
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/api/v1/addon-storage", { body: free ? { unlimited: true } : { limit_mib: Number(mib) } })),
    onSuccess: (v) => {
      qc.setQueryData(qk.addonStorage, v);
      toast.ok(t("addons.storage.saved"));
    },
    onError: (e) => setError(errorText(e)),
  });
  const submit = (e: FormEvent) => {
    e.preventDefault();
    const n = Number(mib);
    if (!free && (!Number.isInteger(n) || n < 1 || n > 1048576)) {
      setError(t("addons.storage.badLimit"));
      return;
    }
    setError("");
    // The drawer shuts by the mutate's own callback: a late answer of an opening gone shuts nothing.
    save.mutate(undefined, { onSuccess: onClose });
  };
  return (
    <Drawer
      open={open}
      onOpenChange={(v) => !v && onClose()}
      onClosed={onClosed}
      title={t("addons.storage.title")}
      meta={t("addons.storage.lead", { mib: fallback })}
      footer={
        <DrawerFooter form={form} onCancel={onClose} loading={save.isPending}>
          {t("common.save")}
        </DrawerFooter>
      }
    >
      <form id={form} onSubmit={submit} className="flex flex-col gap-4" noValidate>
        <Field label={t("addons.storage.limit")} htmlFor={`${form}-mib`} hint={t("addons.storage.limitHint", { mib: fallback })} error={free ? undefined : error || undefined}>
          <input
            id={`${form}-mib`}
            className="input"
            type="number"
            inputMode="numeric"
            min={1}
            max={1048576}
            step={1}
            value={mib}
            disabled={free}
            onChange={(e) => {
              setMib(e.target.value);
              setError("");
            }}
          />
        </Field>
        <SwitchRow label={t("addons.storage.unlimited")} sub={t("addons.storage.unlimitedSub")} warn checked={free} onChange={setFree} />
        {free ? (
          <div className="banner warn" role="alert">
            {t("addons.storage.unlimitedWarning")}
          </div>
        ) : null}
        {free && error ? (
          <div className="banner err" role="alert">
            {error}
          </div>
        ) : null}
      </form>
    </Drawer>
  );
}
