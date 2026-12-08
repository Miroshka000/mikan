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
import { inboundFormOf, inboundPatch, partsOf, rawFormatsOf, structuredChanges, type EditTab, type InboundExtras } from "./edit-model";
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
 * The editor's state, none while the drawer is shut: the form and the parts beside it (partsOf),
 * the refusals by field and the tab they are on, and the check of the template; all started anew
 * whenever the drawer opens on a protocol.
 */
function useEditorState(inbound: Inbound | null) {
  const validate = useValidate();
  const { reset: resetValidate } = validate;
  const [tab, setTab] = useState<EditTab>("main");
  const [form, set, replace] = useFields(() => inboundFormOf(null));
  const [parts, setParts, replaceParts] = useFields(() => partsOf(null));
  const [errors, setErrors] = useState<Record<string, string>>({});
  useEffect(() => {
    if (!inbound) return;
    setTab("main");
    replace(inboundFormOf(inbound));
    replaceParts(partsOf(inbound));
    setErrors({});
    resetValidate();
  }, [inbound, replace, replaceParts, resetValidate]);
  const clearError = (key: string) => setErrors(({ [key]: _, ...rest }) => rest);
  return { validate, tab, setTab, form, set, parts, setParts, errors, setErrors, clearError };
}

type EditorState = ReturnType<typeof useEditorState>;

/**
 * What the editor sends: the PATCH of what changed (inboundPatch) with the protocol's schema,
 * and its save, which closes only the drawer it was made in; the template typed over against
 * the structured parts.
 */
function useEditorSubmit(inbound: Inbound | null, s: EditorState, onClose: () => void) {
  const toast = useToast();
  const schemas = useInboundSchema();
  const opening = useOpening(inbound);
  const save = useSaveInbound(opening, onClose, (e) => {
    s.validate.reset();
    if (!onFormError(e, toast, (fields) => s.setErrors(formErrors(fields)))) return;
    const fields = fieldErrors(e);
    s.setTab(fields.config ? "config" : fields.xhttp ? "xhttp" : "main");
  });
  const schema = schemas.data?.find((x) => x.type === inbound?.type);
  const extras: InboundExtras = { schema, ...s.parts };
  const configChanged = !!inbound && s.form.config !== inbound.config;
  const changes = inbound ? structuredChanges(inbound, extras) : null;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!inbound) return;
    const plan = inboundPatch(inbound, s.form, extras);
    // The errors' tab comes up: Save on another tab would do nothing visible.
    if ("errors" in plan) {
      s.setErrors(plan.errors);
      s.setTab(plan.tab);
    } else if (Object.keys(plan.body).length === 0) onClose();
    else save.mutate({ inbound, body: plan.body, at: opening.current });
  };
  return {
    schema,
    extras,
    save,
    configChanged,
    /** The template typed over on the config tab, and a structured part changed too: one of them has to go. */
    templateConflict: configChanged && !!changes && (changes.schemaChanged || changes.formatsChanged),
    submit,
  };
}

/**
 * The editor of protocol inbound, none while the drawer is shut: its state (useEditorState), the
 * PATCH of what changed and its save (useEditorSubmit), and the template's edits against the
 * structured parts.
 */
export function useInboundEditor(inbound: Inbound | null, onClose: () => void) {
  const state = useEditorState(inbound);
  const sending = useEditorSubmit(inbound, state, onClose);
  const { set, setParts, parts, clearError, validate } = state;
  const editConfig = (v: string) => {
    set.config(v);
    clearError("config");
    validate.reset();
  };
  // The template as typed wins over the structured parts: they go back to how they started.
  const resetStructuredEdits = () => {
    setParts.schemaFields(parts.initialSchemaFields);
    setParts.formats(rawFormatsOf(inbound));
    clearError("config");
  };
  return { ...state, ...sending, editConfig, resetStructuredEdits };
}

export type InboundEditor = ReturnType<typeof useInboundEditor>;
