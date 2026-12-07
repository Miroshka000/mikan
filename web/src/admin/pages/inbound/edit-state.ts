// The state of a protocol's editor: its form and the parts beside it, the refusals and the tab
// they are on, and the save, which closes only the drawer it was made in.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState, type FormEvent } from "react";
import { api, errorText, unwrap, type Inbound, type Schemas } from "../../../api/client";
import { qk, useInboundSchema } from "../../../api/hooks";
import { useToast } from "../../../components/toast";
import { t } from "../../../i18n";
import { useFields } from "../../../lib/draft";
import { fieldErrors, formErrors, onFormError } from "../../../lib/fields";
import { useOpening } from "../../../lib/opening";
import { refreshExits } from "../node-cascade-exit";
import { extrasOf, inboundFormOf, inboundPatch, rawFormatsOf, structuredChanges, type EditTab, type InboundExtras } from "./edit-model";
import { exitChangeNodes, inboundRoute } from "./exit-state";
import { useValidate } from "./shared";

type PatchBody = Schemas["PatchInboundInputBody"];
/** A save: the protocol, what changed and the opening of the drawer it was made in. */
type SaveVars = { inbound: Inbound; body: PatchBody; at: number };

/**
 * The PATCH of a protocol. Its answer closes the drawer, or gives the refusal to its form, only
 * while the opening it was made in lasts (useOpening): a slow save leaves alone the drawer the
 * admin has opened since, and refreshes the protocol it was made for.
 */
function useSaveInbound(opening: { readonly current: number }, onClose: () => void, onRefused: (e: unknown) => void) {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: ({ inbound, body }: SaveVars) => unwrap(api.PATCH("/api/v1/inbounds/{id}", { params: { path: { id: inbound.id } }, body })),
    onSuccess: (_, { inbound, body, at }) => {
      // A new way out moves the cascades of the node and of the exit nodes it leaves and takes.
      if (body.outbound) {
        const after = { outbound: body.outbound, exit_node_id: body.exit_node_id };
        void refreshExits(qc, exitChangeNodes([{ node_id: inbound.node_id, before: inboundRoute(inbound), after }]));
      } else void qc.invalidateQueries({ queryKey: qk.inbounds });
      // The automatic-fix switches and the listen address change nothing clients get.
      const autoOnly = Object.keys(body).every((k) => k === "auto_port" || k === "auto_sni" || k === "outbound" || k === "exit_node_id" || k === "pool_id" || k === "listen" || k === "tags");
      toast.ok(autoOnly ? t("inbounds.savedAuto") : t("inbounds.saved"));
      if (at === opening.current) onClose();
    },
    onError: (e, { at }) => {
      if (at === opening.current) onRefused(e);
      else toast.error(errorText(e));
    },
  });
}

/**
 * The editor of protocol inbound, none while the drawer is shut: the form and the parts beside
 * it (extrasOf), started anew whenever the drawer opens on a protocol; the refusals by field and
 * the tab they are on; the check of the template; and the save of what changed (inboundPatch).
 */
export function useInboundEditor(inbound: Inbound | null, onClose: () => void) {
  const toast = useToast();
  const schemas = useInboundSchema();
  const validate = useValidate();
  const { reset: resetValidate } = validate;
  const [tab, setTab] = useState<EditTab>("main");
  const [form, set, replace] = useFields(() => inboundFormOf(null));
  const [extra, setExtra, replaceExtra] = useFields(() => extrasOf(null));
  const [errors, setErrors] = useState<Record<string, string>>({});
  useEffect(() => {
    if (!inbound) return;
    setTab("main");
    replace(inboundFormOf(inbound));
    replaceExtra(extrasOf(inbound));
    setErrors({});
    resetValidate();
  }, [inbound, replace, replaceExtra, resetValidate]);
  const clearError = (key: string) => setErrors(({ [key]: _, ...rest }) => rest);
  const opening = useOpening(inbound);
  const save = useSaveInbound(opening, onClose, (e) => {
    validate.reset();
    if (onFormError(e, toast, (fields) => setErrors(formErrors(fields)))) {
      const fields = fieldErrors(e);
      setTab(fields.config ? "config" : fields.xhttp ? "xhttp" : "main");
    }
  });
  const schema = schemas.data?.find((s) => s.type === inbound?.type);
  const extras: InboundExtras = { schema, ...extra };
  const configChanged = !!inbound && form.config !== inbound.config;
  const changes = inbound ? structuredChanges(inbound, extras) : null;
  const editConfig = (v: string) => {
    set.config(v);
    clearError("config");
    validate.reset();
  };
  // The template as typed wins over the structured parts: they go back to how they started.
  const resetStructuredEdits = () => {
    setExtra.schemaFields(extra.initialSchemaFields);
    setExtra.formats(rawFormatsOf(inbound));
    clearError("config");
  };
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!inbound) return;
    const plan = inboundPatch(inbound, form, extras);
    // The errors' tab comes up: Save on another tab would do nothing visible.
    if ("errors" in plan) {
      setErrors(plan.errors);
      setTab(plan.tab);
      return;
    }
    if (Object.keys(plan.body).length === 0) {
      onClose();
      return;
    }
    save.mutate({ inbound, body: plan.body, at: opening.current });
  };
  return {
    form,
    set,
    extra,
    setExtra,
    extras,
    schema,
    errors,
    setErrors,
    clearError,
    tab,
    setTab,
    validate,
    save,
    configChanged,
    /** The template typed over on the config tab, and a structured part changed too: one of them has to go. */
    templateConflict: configChanged && !!changes && (changes.schemaChanged || changes.formatsChanged),
    editConfig,
    resetStructuredEdits,
    submit,
  };
}

export type InboundEditor = ReturnType<typeof useInboundEditor>;
