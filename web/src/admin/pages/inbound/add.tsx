import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useState, type FormEvent } from "react";
import { api, unwrap, type Inbound, type Schemas } from "../../../api/client";
import { onFormError } from "../../../lib/fields";
import { nodeLabel } from "../../../lib/node-label";
import { qk, useInboundSchema, usePresets } from "../../../api/hooks";
import { Drawer, DrawerFooter } from "../../../components/overlay";
import { useToast } from "../../../components/toast";
import { Button, Field, Pill, Segmented } from "../../../components/ui";
import { t } from "../../../i18n";
import { SchemaForm } from "./schema-form";
import { defaultFieldsForSchema, normalizeFieldsForSubmit, type FieldValues } from "./schema-model";
import { Editor, LimitBadges, LimitNotes, ValidateResult, preloadEditor, presetSummary, presetTitle, useValidate } from "./shared";

type AddKind = "preset" | "schema" | "custom";
type Node = Schemas["NodeInfo"];

/** A new protocol on `node` (open while it is set); `existingInbounds` are the node's own. */
export function AddDrawer({ node, onClose }: { node: Node | null; existingInbounds: readonly Inbound[]; onClose: () => void }) {
  const presets = usePresets();
  const schemas = useInboundSchema();
  const qc = useQueryClient();
  const toast = useToast();
  const validate = useValidate();
  const { reset: resetValidate } = validate;
  const open = !!node;
  const onOpenChange = (v: boolean) => !v && onClose();
  const nodeId = node?.id ?? 0;
  const nodeName = node ? nodeLabel(node) : undefined;

  const nodeMode = node?.mode ?? "auto";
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
  const kind = pickedKind ?? (nodeMode === "auto" ? "preset" : "schema");
  const protoType = pickedType ?? schemas.data?.[0]?.type ?? "vless";
  const chosenSchema = schemas.data?.find((s) => s.type === protoType);
  const schemaFields = useMemo(() => editedFields ?? (chosenSchema ? defaultFieldsForSchema(chosenSchema) : {}), [editedFields, chosenSchema]);

  useEffect(() => {
    if (!open) return;
    setPickedKind(null);
    setPickedType(null);
    setEditedFields(null);
    setPort("");
    setDisplayName("");
    setErrors({});
    setConfig(t("inbounds.customSkeleton"));
    resetValidate();
  }, [open, resetValidate]);

  const selectProtoType = (typ: string) => {
    setPickedType(typ);
    setEditedFields(null);
    setErrors({});
  };

  const editConfig = (v: string) => {
    setConfig(v);
    setErrors(({ config: _, ...rest }) => rest);
    validate.reset();
  };

  const create = useMutation({
    mutationFn: (body: Schemas["CreateInboundInputBody"]) => unwrap(api.POST("/api/v1/inbounds", { body })),
    onSuccess: (r) => {
      void qc.invalidateQueries({ queryKey: qk.inbounds });
      void qc.invalidateQueries({ queryKey: qk.nodes });
      toast.ok(t("inbounds.addedOn", { name: r.sub_name, port: r.port }));
      onOpenChange(false);
    },
    onError: (e) => {
      validate.reset();
      onFormError(e, toast, setErrors);
    },
  });

  useEffect(() => {
    if (kind === "custom" && open) preloadEditor();
  }, [kind, open]);

  const chosenPreset = presets.data?.find((p) => p.id === preset);

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (kind === "custom") {
      if (!port.trim()) {
        setErrors({ port: t("inbounds.portRequired") });
        return;
      }
      create.mutate({ preset: "custom", node_id: nodeId, port: port.trim(), config });
      return;
    }
    if (kind === "schema") {
      // Until the schemas load there is no form to send: never a preset in its place.
      if (!chosenSchema) return;
      create.mutate({
        type: chosenSchema.type as Schemas["CreateInboundInputBody"]["type"],
        fields: normalizeFieldsForSubmit(chosenSchema, schemaFields),
        display_name: displayName.trim() || undefined,
        node_id: nodeId,
        port: port.trim() || undefined,
      });
      return;
    }
    create.mutate({
      preset: preset as Schemas["CreateInboundInputBody"]["preset"],
      node_id: nodeId,
      port: port.trim() || undefined,
      display_name: displayName.trim() || undefined,
    });
  };

  const defaultPort = kind === "schema" ? chosenSchema?.default_port : chosenPreset?.default_port;
  const defaultNetwork = kind === "schema" ? chosenSchema?.network : chosenPreset?.network;

  return (
    <Drawer
      open={open}
      onOpenChange={onOpenChange}
      title={t("inbounds.newTitle")}
      meta={nodeName ? t("inbounds.newOn", { name: nodeName }) : kind === "custom" ? t("inbounds.customMeta") : t("inbounds.newMeta")}
      footer={
        <DrawerFooter form="add-inbound" onCancel={() => onOpenChange(false)} loading={create.isPending}>
          {t("common.add")}
        </DrawerFooter>
      }
    >
      <form id="add-inbound" onSubmit={submit} className="pt-5" noValidate>
        <div className="mb-4">
          <Segmented<AddKind>
            block
            label={t("inbounds.addKindLabel")}
            value={kind}
            onChange={(v) => {
              setPickedKind(v);
              setErrors({});
            }}
            options={[
              { value: "preset", label: t("inbounds.addKindPreset") },
              { value: "schema", label: t("inbounds.addKindSchema") },
              { value: "custom", label: t("inbounds.addKindCustom") },
            ]}
          />
        </div>

        {kind === "preset" ? (
          <>
            <Field label={t("inbounds.protocol")}>
              <div className="grid gap-2" role="radiogroup" aria-label={t("inbounds.protocol")}>
                {(presets.data ?? [])
                  .filter((p) => p.id !== "custom")
                  .map((p) => (
                    <button key={p.id} type="button" role="radio" aria-checked={preset === p.id} className="opt" onClick={() => setPreset(p.id)}>
                      <span className="font-semibold">{presetTitle(p)}</span>
                      <span className="text-xs text-[var(--ink-500)]">{presetSummary(p)}</span>
                      <LimitBadges clashOnly={p.apps === "mihomo"} shared={!!p.shared} nestedTLS={!!p.nested_tls} />
                    </button>
                  ))}
              </div>
            </Field>
            {chosenPreset ? (
              <LimitNotes
                clashOnly={chosenPreset.apps === "mihomo"}
                shared={!!chosenPreset.shared}
                domainCert={!!chosenPreset.domain_cert}
                nestedTLS={!!chosenPreset.nested_tls}
              />
            ) : null}
          </>
        ) : kind === "schema" ? (
          <>
            <Field label={t("inbounds.protocol")}>
              <div className="grid gap-2 sm:grid-cols-2" role="radiogroup" aria-label={t("inbounds.protocol")}>
                {(schemas.data ?? []).map((s) => (
                  <button key={s.type} type="button" role="radio" aria-checked={protoType === s.type} className="opt" onClick={() => selectProtoType(s.type)}>
                    <span className="flex items-center justify-between gap-2 font-semibold">
                      <span>{s.title}</span>
                      <Pill tone="off">{s.network.toUpperCase()}</Pill>
                    </span>
                    <LimitBadges clashOnly={false} shared={!!s.shared} nestedTLS={false} />
                  </button>
                ))}
              </div>
            </Field>
            <Field label={t("inbounds.subName")} htmlFor="in-subname" hint={t("inbounds.subNameHint")} error={errors.display_name}>
              <input
                id="in-subname"
                className="input"
                placeholder={chosenSchema?.title}
                value={displayName}
                maxLength={48}
                onChange={(e) => setDisplayName(e.target.value)}
                aria-invalid={!!errors.display_name}
              />
            </Field>
          </>
        ) : null}

        <Field
          label={t("inbounds.portLabel")}
          htmlFor="in-port"
          hint={kind === "custom" ? t("inbounds.portHintCustom") : t("inbounds.portHint", { port: defaultPort ?? "—", network: defaultNetwork ?? "" })}
          error={errors.port}
        >
          <input
            id="in-port"
            className="input max-w-[200px]"
            inputMode="numeric"
            placeholder={defaultPort}
            value={port}
            onChange={(e) => setPort(e.target.value)}
            aria-invalid={!!errors.port}
          />
        </Field>

        {kind === "schema" && chosenSchema ? (
          <div className="mt-2">
            <SchemaForm schema={chosenSchema} values={schemaFields} onChange={setEditedFields} errors={errors} />
          </div>
        ) : null}

        {kind === "custom" ? (
          <Field label={t("inbounds.configLabel")} hint={t("inbounds.configHint")} error={errors.config}>
            <Editor value={config} onChange={editConfig} invalid={!!errors.config} />
            <div className="mt-2 flex flex-wrap items-center gap-3">
              <Button size="sm" loading={validate.isPending} onClick={() => validate.mutate({ config, node_id: nodeId, port: port.trim() || undefined })}>
                {t("inbounds.validate")}
              </Button>
              <ValidateResult v={validate} />
            </div>
          </Field>
        ) : null}
      </form>
    </Drawer>
  );
}
