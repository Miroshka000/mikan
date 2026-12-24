// The addresses an API key is taken from: the field of a new key and the drawer that changes them.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";
import { api, errorText, unwrap, type Schemas } from "../../api/client";
import { qk } from "../../api/hooks";
import { Drawer, DrawerFooter } from "../../components/overlay";
import { useToast } from "../../components/toast";
import { Field } from "../../components/ui";
import { t } from "../../i18n";
import { fieldErrors } from "../../lib/fields";
import { NO_REAUTH, ReauthFields } from "../reauth-fields";

type APIKey = Schemas["APIKeyView"];

/** The networks of the field as the API takes them: "203.0.113.5, 198.51.100.0/24" is two. */
export const networksOf = (text: string): string[] => text.split(/[\s,;]+/).filter(Boolean);

/** Addresses and networks in one line; the panel checks them. */
export function NetworksField({ id, value, error, onChange }: { id: string; value: string; error?: string; onChange: (text: string) => void }) {
  return (
    <Field label={t("apiPage.networks")} htmlFor={id} hint={t("apiPage.networksHint")} error={error}>
      <input id={id} className="input mono" value={value} onChange={(e) => onChange(e.target.value)} placeholder="203.0.113.5, 198.51.100.0/24" autoComplete="off" spellCheck={false} aria-invalid={!!error} />
    </Field>
  );
}

/** The addresses of a key made earlier: mounted anew at each opening (useRecordDrawer), so the password goes with it. */
export function KeyNetworksDrawer({ apiKey, open, onClose, onClosed }: { apiKey: APIKey; open: boolean; onClose: () => void; onClosed: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [networks, setNetworks] = useState(apiKey.allowed_cidrs.join(", "));
  const [reauth, setReauth] = useState(NO_REAUTH);
  const save = useMutation({
    mutationFn: () =>
      unwrap(
        api.PATCH("/api/v1/api-keys/{id}", {
          params: { path: { id: apiKey.id } },
          body: { allowed_cidrs: networksOf(networks), password: reauth.password, totp: reauth.totp || undefined },
        }),
      ),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: qk.apiKeys });
      toast.ok(t("apiPage.networksSaved"));
    },
  });
  const errors = fieldErrors(save.error);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    save.mutate(undefined, { onSuccess: onClose });
  };
  return (
    <Drawer
      open={open}
      onOpenChange={(v) => !v && onClose()}
      onClosed={onClosed}
      title={t("apiPage.networksTitle", { name: apiKey.name })}
      footer={
        <DrawerFooter form="key-networks" onCancel={onClose} loading={save.isPending} disabled={!reauth.password}>
          {t("common.save")}
        </DrawerFooter>
      }
    >
      <form id="key-networks" onSubmit={submit} className="pt-5" noValidate>
        {save.error && !Object.keys(errors).length ? <div className="banner err mb-4" role="alert">{errorText(save.error)}</div> : null}
        <NetworksField id="kn-networks" value={networks} error={errors.allowed_cidrs} onChange={setNetworks} />
        {/* What the panel saw, not what the admin believes: behind a NAT or a proxy they differ. */}
        {apiKey.last_ip ? <p className="mb-4 text-xs text-[var(--ink-500)]">{t("apiPage.networksLast", { ip: apiKey.last_ip })}</p> : null}
        <ReauthFields id="kn" reauth={reauth} errors={errors} disabled={save.isPending} set={setReauth} />
      </form>
    </Drawer>
  );
}
