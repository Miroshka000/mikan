// The state of a new protocol's form: the admin's picks over what the node and the schemas
// suggest, the fields and the refusals; and the add, which closes only the drawer it was made in.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useState, type FormEvent } from "react";
import { api, errorText, unwrap, type Inbound, type Schemas } from "../../../api/client";
import { useInboundSchema, usePresets } from "../../../api/hooks";
import { useToast } from "../../../components/toast";
import { t } from "../../../i18n";
import { useFields } from "../../../lib/draft";
import { formErrors, onFormError, withoutErrors } from "../../../lib/fields";
import { useOpening } from "../../../lib/opening";
import { refreshExits } from "../node-cascade-exit";
import { addChoice, addPlan, addTraits, type AddForm, type AddKind, type AddPlan } from "./add-model";
import { exitChangeNodes, type ExitRoute } from "./exit-state";
import { defaultFieldsForSchema, type FieldValues } from "./schema-model";
import { preloadEditor, useValidate } from "./shared";

type Node = Schemas["NodeInfo"];

/** The form's fields past the protocol itself: the shared 443 (null: as the node suggests), the REALITY site and the way out. */
const extrasOf = () => ({ sni443: null as boolean | null, dest: "", sni: "", route: { outbound: "direct" } as ExitRoute });

/** What the add shows in its form: the server's refusals under the fields. */
type AddFormSink = { setErrors: (errors: Record<string, string>) => void; resetValidate: () => void };

/** An add: the POST, whether the node's SNI router is on, and the opening of the drawer it was made in. */
type AddVars = { plan: AddPlan; router: boolean; at: number };

/**
 * The add, and what each end of it does: the drawer closes on a protocol added; on a refusal
 * it stays as it was, with the refusal under its fields, to fix and try again. Only while the
 * opening it was made in lasts (useOpening): a slow add leaves alone a drawer opened since.
 */
function useAdd(opening: { readonly current: number }, onClose: () => void, form: AddFormSink) {
  const qc = useQueryClient();
  const toast = useToast();
  const added = (inbound: Inbound, { plan, router, at }: AddVars) => {
    void refreshExits(qc, exitChangeNodes([{ node_id: inbound.node_id, after: plan.route }]));
    const vars = { name: inbound.sub_name, port: inbound.port };
    toast.ok(inbound.sni443 && router ? t("inbounds.addedShared", vars) : t("inbounds.addedOn", vars));
    if (at === opening.current) onClose();
  };
  return useMutation({
    mutationFn: ({ plan }: AddVars) => unwrap(api.POST("/api/v1/inbounds", { body: plan.post })),
    onSuccess: added,
    onError: (e, { at }) => {
      if (at !== opening.current) {
        toast.error(errorText(e));
        return;
      }
      form.resetValidate();
      onFormError(e, toast, (fields) => form.setErrors(formErrors(fields)));
    },
  });
}

/** The form's state and the check of its template, started anew at each opening of the drawer but for the preset picked. */
function useAddState(open: boolean) {
  const validate = useValidate();
  const { reset: resetValidate } = validate;
  // The admin's picks; null takes what the node's mode and the schemas suggest, so data that
  // arrives after the drawer opened fills the defaults without wiping a draft.
  const [pickedKind, setPickedKind] = useState<AddKind | null>(null);
  const [preset, setPreset] = useState<string>("vless_reality_xhttp");
  const [pickedType, setPickedType] = useState<string | null>(null);
  const [editedFields, setEditedFields] = useState<FieldValues | null>(null);
  const [displayName, setDisplayName] = useState("");
  const [port, setPort] = useState("");
  const [config, setConfig] = useState("");
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [extra, setExtra, replaceExtra] = useFields(extrasOf);

  useEffect(() => {
    if (!open) return;
    setPickedKind(null);
    setPickedType(null);
    setEditedFields(null);
    setPort("");
    setDisplayName("");
    setErrors({});
    setConfig(t("inbounds.customSkeleton"));
    replaceExtra(extrasOf());
    resetValidate();
  }, [open, resetValidate, replaceExtra]);

  return { validate, resetValidate, pickedKind, setPickedKind, preset, setPreset, pickedType, setPickedType, editedFields, setEditedFields, displayName, setDisplayName, port, setPort, config, setConfig, errors, setErrors, extra, setExtra };
}

/**
 * The form of a new protocol on node (open while it is set): its state (useAddState), what the
 * picks choose and make of the form (addChoice, addTraits), the edits that drop the refusals
 * they answer, and the submit of the add.
 */
export function useAddEditor(node: Node | null, onClose: () => void) {
  const presets = usePresets();
  const schemas = useInboundSchema();
  const open = !!node;
  const nodeId = node?.id ?? 0;
  const nodeRouter = !!node?.sni_router;
  const s = useAddState(open);
  const { editedFields, setErrors } = s;
  const choice = addChoice({ kind: s.pickedKind, preset: s.preset, type: s.pickedType }, node?.mode ?? "auto", presets.data, schemas.data);
  const { kind, schema: chosenSchema } = choice;
  const schemaFields = useMemo(() => editedFields ?? (chosenSchema ? defaultFieldsForSchema(chosenSchema) : {}), [editedFields, chosenSchema]);
  const { proto, possible, sni443, reality } = addTraits(choice, schemaFields, nodeRouter, s.extra.sni443);

  useEffect(() => {
    if (kind === "custom" && open) preloadEditor();
  }, [kind, open]);

  const opening = useOpening(node);
  const create = useAdd(opening, onClose, { setErrors, resetValidate: s.resetValidate });

  const form: AddForm = { kind, preset: s.preset, schema: chosenSchema, fields: schemaFields, config: s.config, displayName: s.displayName, port: s.port, reality, dest: s.extra.dest, sni: s.extra.sni, sni443, route: s.extra.route };
  const submit = (e: FormEvent) => {
    e.preventDefault();
    const plan = addPlan(form, nodeId);
    if (!plan) return;
    if ("errors" in plan) {
      setErrors(plan.errors);
      return;
    }
    create.mutate({ plan, router: nodeRouter, at: opening.current });
  };

  return {
    ...s, presets: presets.data, schemas: schemas.data, open, nodeId, nodeRouter,
    kind, protoType: choice.type, chosenSchema, schemaFields, proto, possible, sni443, reality,
    ...addEdits(s), create, form, submit,
  };
}

/** The edits that drop the refusals they answer: of the fields named, of the type of a schema picked, of the own config. */
function addEdits(s: ReturnType<typeof useAddState>) {
  const { setErrors } = s;
  const clearErrors = (...keys: string[]) => setErrors(withoutErrors(...keys));

  const selectProtoType = (typ: string) => {
    s.setPickedType(typ);
    s.setEditedFields(null);
    setErrors({});
  };

  const editConfig = (v: string) => {
    s.setConfig(v);
    clearErrors("config");
    s.validate.reset();
  };
  return { clearErrors, selectProtoType, editConfig };
}

export type AddEditor = ReturnType<typeof useAddEditor>;
