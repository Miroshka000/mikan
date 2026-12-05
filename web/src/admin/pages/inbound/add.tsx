import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useState, type FormEvent } from "react";
import { api, errorText, unwrap, type Inbound, type Preset, type ProtocolSchema, type Schemas } from "../../../api/client";
import { useInboundSchema, useNodes, usePresets, useSettings } from "../../../api/hooks";
import { Drawer, DrawerFooter } from "../../../components/overlay";
import { SwitchRow } from "../../../components/switch";
import { useToast } from "../../../components/toast";
import { Button, Field, Pill, Segmented } from "../../../components/ui";
import { t } from "../../../i18n";
import { useFields } from "../../../lib/draft";
import { fieldErrors, onFormError } from "../../../lib/fields";
import { destIsIP } from "../../../lib/format";
import { nodeLabel } from "../../../lib/node-label";
import { ExitPicker, ExitWarning, exitHint, refreshExits } from "../node-cascade-exit";
import { useWarp } from "../node-warp";
import {
  REALITY_SITE_KEYS,
  SHARED_PORT,
  addPlan,
  followUp,
  freeInnerPort,
  nodeTakenPorts,
  presetReality,
  rollBack,
  schemaReality,
  sni443On,
  sni443Possible,
  type AddKind,
  type AddPlan,
  type Rollback,
} from "./add-model";
import { exitChangeNodes, type ExitRoute } from "./exit-state";
import { SchemaForm } from "./schema-form";
import { defaultFieldsForSchema, type FieldValues } from "./schema-model";
import { Editor, LimitBadges, LimitNotes, ValidateResult, preloadEditor, presetSummary, presetTitle, useValidate } from "./shared";
import { TargetPicker } from "./target";

type Node = Schemas["NodeInfo"];

/** How an add ended: the protocol as the server keeps it, or taken back after the PATCH that follows the POST failed. */
type AddResult = { kind: "added"; inbound: Inbound } | { kind: "rolledBack"; created: Inbound; reason: unknown; rollback: Rollback };

// TODO(M1): заменить POST+PATCH на один POST после мержа WF-1
/** The POST, and the PATCH of what it cannot carry; a failed PATCH takes the new protocol back. */
async function addInbound(plan: AddPlan, nodeRouter: boolean): Promise<AddResult> {
  const created = await unwrap(api.POST("/api/v1/inbounds", { body: plan.post }));
  const body = followUp(plan.wish, created, nodeRouter);
  if (!body) return { kind: "added", inbound: created };
  const path = { params: { path: { id: created.id } } };
  try {
    return { kind: "added", inbound: await unwrap(api.PATCH("/api/v1/inbounds/{id}", { ...path, body })) };
  } catch (reason) {
    const rollback = await rollBack(
      () => unwrap(api.DELETE("/api/v1/inbounds/{id}", path)),
      () => unwrap(api.PATCH("/api/v1/inbounds/{id}", { ...path, body: { enabled: false } })),
    );
    return { kind: "rolledBack", created, reason, rollback };
  }
}

/** The form's fields past the protocol itself: the shared 443 (null: as the node suggests), the REALITY site and the way out. */
const extrasOf = () => ({ sni443: null as boolean | null, dest: "", sni: "", route: { outbound: "direct" } as ExitRoute });

/** A protocol an add left on, said until the next try: what happened, and why it could not be undone. */
type Stuck = { text: string; detail: string };

/** What the add shows in its form: the server's refusals under the fields, the port it tried, a protocol it left on. */
type AddFormSink = { setErrors: (errors: Record<string, string>) => void; setPort: (port: string) => void; setStuck: (stuck: Stuck) => void; resetValidate: () => void };

/**
 * The add, and what each end of it does: the drawer closes on a protocol added; on one taken
 * back it stays as it was, with the refusal under its fields, to fix and try again.
 */
function useAdd(nodeRouter: boolean, onClose: () => void, form: AddFormSink) {
  const qc = useQueryClient();
  const toast = useToast();
  const added = (inbound: Inbound, plan: AddPlan) => {
    void refreshExits(qc, exitChangeNodes([{ node_id: inbound.node_id, after: plan.wish.route }]));
    const vars = { name: inbound.sub_name, port: inbound.port };
    toast.ok(inbound.sni443 && nodeRouter ? t("inbounds.addedShared", vars) : t("inbounds.addedOn", vars));
    onClose();
  };
  const rolledBack = ({ created, reason, rollback }: Extract<AddResult, { kind: "rolledBack" }>) => {
    void refreshExits(qc, [created.node_id]);
    form.setErrors(fieldErrors(reason));
    const text = t(`inbounds.addRollback.${rollback.kind}`, { name: created.sub_name, reason: errorText(reason) });
    if (rollback.kind === "open") form.setStuck({ text, detail: errorText(rollback.error) });
    toast.error(text);
  };
  return useMutation({
    mutationFn: (plan: AddPlan) => addInbound(plan, nodeRouter),
    onSuccess: (r, plan) => (r.kind === "added" ? added(r.inbound, plan) : rolledBack(r)),
    onError: (e, plan) => {
      form.resetValidate();
      // The spare port the panel picked was refused: shown in the field, for the admin to change.
      if (plan.inner !== undefined && fieldErrors(e).port) form.setPort(String(plan.inner));
      onFormError(e, toast, form.setErrors);
    },
  });
}

/** A new protocol on `node` (open while it is set); `existingInbounds` are the node's own. */
export function AddDrawer({ node, existingInbounds, onClose }: { node: Node | null; existingInbounds: readonly Inbound[]; onClose: () => void }) {
  const presets = usePresets();
  const schemas = useInboundSchema();
  // The panel's own ports, which a spare inner port on the panel's node must not take.
  const settings = useSettings();
  const validate = useValidate();
  const { reset: resetValidate } = validate;
  const open = !!node;
  const nodeId = node?.id ?? 0;
  const nodeRouter = !!node?.sni_router;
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
  const [extra, setExtra, replaceExtra] = useFields(extrasOf);
  const [stuck, setStuck] = useState<Stuck | null>(null);
  const kind = pickedKind ?? (nodeMode === "auto" ? "preset" : "schema");
  const protoType = pickedType ?? schemas.data?.[0]?.type ?? "vless";
  const chosenSchema = schemas.data?.find((s) => s.type === protoType);
  const chosenPreset = presets.data?.find((p) => p.id === preset);
  const schemaFields = useMemo(() => editedFields ?? (chosenSchema ? defaultFieldsForSchema(chosenSchema) : {}), [editedFields, chosenSchema]);
  const proto = kind === "preset" ? chosenPreset : kind === "schema" ? chosenSchema : undefined;
  const possible = !!proto && sni443Possible(proto);
  // An own config says itself whether it goes behind the router: the form leaves it be.
  const sni443 = kind === "custom" ? undefined : sni443On(possible, nodeRouter, extra.sni443);
  const reality = kind === "preset" ? !!chosenPreset && presetReality(chosenPreset) : kind === "schema" && !!chosenSchema && schemaReality(chosenSchema.type, schemaFields);
  const free = useMemo(() => freeInnerPort(existingInbounds, node ? nodeTakenPorts(node, settings.data) : []), [existingInbounds, node, settings.data]);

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
    setStuck(null);
    resetValidate();
  }, [open, resetValidate, replaceExtra]);

  useEffect(() => {
    if (kind === "custom" && open) preloadEditor();
  }, [kind, open]);

  const clearErrors = (...keys: string[]) => setErrors((all) => Object.fromEntries(Object.entries(all).filter(([k]) => !keys.includes(k))));

  const selectProtoType = (typ: string) => {
    setPickedType(typ);
    setEditedFields(null);
    setErrors({});
  };

  const editConfig = (v: string) => {
    setConfig(v);
    clearErrors("config");
    validate.reset();
  };

  const create = useAdd(nodeRouter, onClose, { setErrors, setPort, setStuck, resetValidate });

  const submit = (e: FormEvent) => {
    e.preventDefault();
    const form = { kind, preset, schema: chosenSchema, fields: schemaFields, config, displayName, port, reality, dest: extra.dest, sni: extra.sni, sni443, route: extra.route };
    const plan = addPlan(form, nodeId, free);
    if (!plan) return;
    if ("errors" in plan) {
      setErrors(plan.errors);
      return;
    }
    setStuck(null);
    create.mutate(plan);
  };

  return (
    <Drawer
      open={open}
      onOpenChange={(v) => !v && onClose()}
      title={t("inbounds.newTitle")}
      meta={node ? t("inbounds.newOn", { name: nodeLabel(node) }) : kind === "custom" ? t("inbounds.customMeta") : t("inbounds.newMeta")}
      footer={
        <DrawerFooter form="add-inbound" onCancel={onClose} loading={create.isPending}>
          {t("common.add")}
        </DrawerFooter>
      }
    >
      <form id="add-inbound" onSubmit={submit} className="pt-5" noValidate>
        {stuck ? <StuckAlert stuck={stuck} /> : null}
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

        {kind === "preset" ? <PresetChoice presets={presets.data} value={preset} onChange={setPreset} /> : null}
        {kind === "schema" ? (
          <SchemaChoice schemas={schemas.data} value={protoType} onChange={selectProtoType} chosen={chosenSchema} name={displayName} onName={setDisplayName} error={errors.display_name} />
        ) : null}

        <PortField
          kind={kind}
          value={port}
          onChange={(v) => {
            setPort(v);
            clearErrors("port");
          }}
          error={errors.port}
          sni443={!!sni443}
          router={nodeRouter}
          free={free}
          proto={proto}
        />
        {possible && sni443 !== undefined ? (
          <SwitchRow
            className="mb-2"
            label={t("inbounds.sni443.title")}
            sub={sni443 && !nodeRouter ? t("inbounds.sni443.routerOff") : t("inbounds.sni443.sub")}
            warn={sni443 && !nodeRouter}
            checked={sni443}
            onChange={(v) => {
              setExtra.sni443(v);
              clearErrors("port");
            }}
          />
        ) : null}
        {reality ? (
          <RealitySite
            nodeId={nodeId}
            dest={extra.dest}
            sni={extra.sni}
            errors={errors}
            onChange={(dest, sni) => {
              setExtra.dest(dest);
              setExtra.sni(sni);
              clearErrors("dest", "server_name");
            }}
          />
        ) : null}
        <AddExit
          nodeId={nodeId}
          open={open}
          route={extra.route}
          error={errors.exit_node_id}
          onChange={(route) => {
            setExtra.route(route);
            clearErrors("exit_node_id");
          }}
        />

        {kind === "schema" && chosenSchema ? (
          <div className="mt-2">
            <SchemaForm schema={chosenSchema} values={schemaFields} onChange={setEditedFields} errors={errors} omitKeys={reality ? REALITY_SITE_KEYS : undefined} />
          </div>
        ) : null}

        {kind === "custom" ? (
          <CustomConfig value={config} onChange={editConfig} error={errors.config} validate={validate} onValidate={() => validate.mutate({ config, node_id: nodeId, port: port.trim() || undefined })} />
        ) : null}
      </form>
    </Drawer>
  );
}

/** The template of an own config, checked on the server on request. */
function CustomConfig({ value, onChange, error, validate, onValidate }: { value: string; onChange: (v: string) => void; error?: string; validate: ReturnType<typeof useValidate>; onValidate: () => void }) {
  return (
    <Field label={t("inbounds.configLabel")} hint={t("inbounds.configHint")} error={error}>
      <Editor value={value} onChange={onChange} invalid={!!error} />
      <div className="mt-2 flex flex-wrap items-center gap-3">
        <Button size="sm" loading={validate.isPending} onClick={onValidate}>
          {t("inbounds.validate")}
        </Button>
        <ValidateResult v={validate} />
      </div>
    </Field>
  );
}

function StuckAlert({ stuck }: { stuck: Stuck }) {
  return (
    <div className="banner err mb-4" role="alert">
      <div>
        {stuck.text}
        <div className="mt-1 break-words text-xs opacity-80">{stuck.detail}</div>
      </div>
    </div>
  );
}

function PresetChoice({ presets, value, onChange }: { presets: readonly Preset[] | undefined; value: string; onChange: (id: string) => void }) {
  const chosen = presets?.find((p) => p.id === value);
  return (
    <>
      <Field label={t("inbounds.protocol")}>
        <div className="grid gap-2" role="radiogroup" aria-label={t("inbounds.protocol")}>
          {(presets ?? [])
            .filter((p) => p.id !== "custom")
            .map((p) => (
              <button key={p.id} type="button" role="radio" aria-checked={value === p.id} className="opt" onClick={() => onChange(p.id)}>
                <span className="font-semibold">{presetTitle(p)}</span>
                <span className="text-xs text-[var(--ink-500)]">{presetSummary(p)}</span>
                <LimitBadges clashOnly={p.apps === "mihomo"} shared={!!p.shared} nestedTLS={!!p.nested_tls} />
              </button>
            ))}
        </div>
      </Field>
      {chosen ? <LimitNotes clashOnly={chosen.apps === "mihomo"} shared={!!chosen.shared} domainCert={!!chosen.domain_cert} nestedTLS={!!chosen.nested_tls} /> : null}
    </>
  );
}

function SchemaChoice({
  schemas,
  value,
  onChange,
  chosen,
  name,
  onName,
  error,
}: {
  schemas: readonly ProtocolSchema[] | undefined;
  value: string;
  onChange: (type: string) => void;
  chosen: ProtocolSchema | undefined;
  name: string;
  onName: (v: string) => void;
  error?: string;
}) {
  return (
    <>
      <Field label={t("inbounds.protocol")}>
        <div className="grid gap-2 sm:grid-cols-2" role="radiogroup" aria-label={t("inbounds.protocol")}>
          {(schemas ?? []).map((s) => (
            <button key={s.type} type="button" role="radio" aria-checked={value === s.type} className="opt" onClick={() => onChange(s.type)}>
              <span className="flex items-center justify-between gap-2 font-semibold">
                <span>{s.title}</span>
                <Pill tone="off">{s.network.toUpperCase()}</Pill>
              </span>
              <LimitBadges clashOnly={false} shared={!!s.shared} nestedTLS={false} />
            </button>
          ))}
        </div>
      </Field>
      <Field label={t("inbounds.subName")} htmlFor="in-subname" hint={t("inbounds.subNameHint")} error={error}>
        <input id="in-subname" className="input" placeholder={chosen?.title} value={name} maxLength={48} onChange={(e) => onName(e.target.value)} aria-invalid={!!error} />
      </Field>
    </>
  );
}

type PortProps = {
  kind: AddKind;
  value: string;
  onChange: (v: string) => void;
  error?: string;
  /** The shared 443 is on; `router`: the node's SNI router too, so the port is an inner one now. */
  sni443: boolean;
  router: boolean;
  free: number | undefined;
  proto: { default_port: string; network: string } | undefined;
};

/** What the port field says: an own config's port, a protocol's default, or the spare port the shared 443 takes in place of none or 443. */
function portHint({ kind, value, sni443, router, free, proto }: PortProps): string {
  if (kind === "custom") return t("inbounds.portHintCustom");
  const typed = value.trim() !== "" && value.trim() !== SHARED_PORT;
  if (!sni443 || (typed && !router)) return t("inbounds.portHint", { port: proto?.default_port ?? "—", network: proto?.network ?? "" });
  if (typed) return t("inbounds.portSharedHint");
  return free === undefined ? t("inbounds.innerPortNone") : t("inbounds.innerPortAuto", { port: free });
}

function PortField(props: PortProps) {
  const { value, onChange, error, sni443, router, free, proto } = props;
  return (
    <Field label={sni443 && router ? t("inbounds.portInner") : t("inbounds.portLabel")} htmlFor="in-port" hint={portHint(props)} error={error}>
      <input
        id="in-port"
        className="input max-w-[200px]"
        inputMode="numeric"
        placeholder={sni443 && free !== undefined ? String(free) : proto?.default_port}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        aria-invalid={!!error}
      />
    </Field>
  );
}

/** The REALITY site of the new protocol: empty takes the server's default, an IP needs the name clients send. */
function RealitySite({ nodeId, dest, sni, errors, onChange }: { nodeId: number; dest: string; sni: string; errors: Record<string, string>; onChange: (dest: string, sni: string) => void }) {
  const ip = destIsIP(dest);
  return (
    <>
      <Field label={t("inbounds.dest")} htmlFor="in-dest" hint={ip ? t("inbounds.destHintIP") : t("inbounds.destHint")} error={errors.dest}>
        <input
          id="in-dest"
          className="input mono"
          value={dest}
          onChange={(e) => onChange(e.target.value, sni)}
          placeholder="www.microsoft.com:443"
          aria-invalid={!!errors.dest}
          spellCheck={false}
          autoComplete="off"
        />
      </Field>
      {ip ? (
        <Field label={t("inbounds.sniLabel")} htmlFor="in-sni" hint={t("inbounds.sniHint")} error={errors.server_name}>
          <input
            id="in-sni"
            className="input mono"
            value={sni}
            onChange={(e) => onChange(dest, e.target.value)}
            placeholder="example.com"
            aria-invalid={!!errors.server_name}
            spellCheck={false}
            autoComplete="off"
          />
        </Field>
      ) : null}
      <TargetPicker dest={dest} sni={sni} nodeId={nodeId} onPick={onChange} />
    </>
  );
}

/** «Выход в интернет» of the new protocol, other nodes only, with what keeps its traffic from getting out. */
function AddExit({ nodeId, open, route, error, onChange }: { nodeId: number; open: boolean; route: ExitRoute; error?: string; onChange: (route: ExitRoute) => void }) {
  const nodes = useNodes();
  // WARP is asked about only once it is picked: the warning is all it is for here.
  const warp = useWarp(nodeId, open && route.outbound === "warp");
  return (
    <>
      <Field label={t("inbounds.outbound")} hint={exitHint(route.outbound)} error={error}>
        <ExitPicker value={route} onChange={onChange} nodes={nodes.data} from={nodeId} label={t("inbounds.outbound")} invalid={!!error} />
      </Field>
      <ExitWarning route={route} nodes={nodes.data} warp={warp.data} />
    </>
  );
}
