import type { Preset, ProtocolSchema, Schemas } from "../../../api/client";
import { useNodes } from "../../../api/hooks";
import { Drawer, DrawerFooter } from "../../../components/overlay";
import { Refusals } from "../../../components/refusals";
import { Button, Field, Pill, Segmented } from "../../../components/ui";
import { t } from "../../../i18n";
import { looseErrors } from "../../../lib/fields";
import { nodeLabel } from "../../../lib/node-label";
import { ExitPicker, ExitWarning, exitHint } from "../node-cascade-exit";
import { useWarp } from "../node-warp";
import { REALITY_SITE_KEYS, SHARED_PORT, addErrorPaths, onlyApps, routerPortNote, type AddKind } from "./add-model";
import { useAddEditor, type AddEditor } from "./add-state";
import type { ExitRoute } from "./exit-state";
import { SchemaForm } from "./schema-form";
import { Editor, LimitBadges, LimitNotes, ValidateResult, presetSummary, presetTitle, type useValidate } from "./shared";
import { RealitySite, Sni443Switch } from "./reality-site";

type Node = Schemas["NodeInfo"];

/** A new protocol on `node` (open while it is set). */
export function AddDrawer({ node, onClose }: { node: Node | null; onClose: () => void }) {
  const ed = useAddEditor(node, onClose);
  const { kind, nodeId, extra, setExtra, errors, create } = ed;
  return (
    <Drawer
      open={ed.open}
      onOpenChange={(v) => !v && onClose()}
      title={t("inbounds.newTitle")}
      meta={node ? t("inbounds.newOn", { name: nodeLabel(node) }) : kind === "custom" ? t("inbounds.customMeta") : t("inbounds.newMeta")}
      footer={
        <DrawerFooter form="add-inbound" onCancel={onClose} loading={create.isPending && create.variables?.plan.post.node_id === nodeId}>
          {t("common.add")}
        </DrawerFooter>
      }
    >
      <form id="add-inbound" onSubmit={ed.submit} className="pt-5" noValidate>
        <Refusals list={looseErrors(errors, addErrorPaths(ed.form))} />
        <ProtocolChoice ed={ed} />

        <ListenFields ed={ed} />
        <AddExit
          nodeId={nodeId}
          open={ed.open}
          route={extra.route}
          error={errors.exit_node_id}
          onChange={(route) => {
            setExtra.route(route);
            ed.clearErrors("exit_node_id");
          }}
        />

        <ProtocolSettings ed={ed} />
      </form>
    </Drawer>
  );
}

/** Where the protocol listens: its port, behind the node's shared 443 or not, and the REALITY site it masks as. */
function ListenFields({ ed }: { ed: AddEditor }) {
  const { kind, nodeId, nodeRouter, sni443, extra, setExtra, errors, setErrors } = ed;
  return (
    <>
      <PortField
        kind={kind}
        value={ed.port}
        onChange={(v) => {
          ed.setPort(v);
          ed.clearErrors("port");
        }}
        error={errors.port}
        sni443={!!sni443}
        router={nodeRouter}
        proto={ed.proto}
      />
      {ed.possible && sni443 !== undefined ? (
        <Sni443Switch className="mb-2" on={sni443} router={nodeRouter} setErrors={setErrors} onChange={setExtra.sni443} />
      ) : null}
      {ed.reality ? (
        <RealitySite
          id="in"
          nodeId={nodeId}
          dest={extra.dest}
          sni={extra.sni}
          errors={errors}
          setErrors={setErrors}
          onChange={(dest, sni) => {
            setExtra.dest(dest);
            setExtra.sni(sni);
          }}
        />
      ) : null}
    </>
  );
}

/** What is added: a preset, a protocol of the schemas with its name in subscriptions, or an own config. */
function ProtocolChoice({ ed }: { ed: AddEditor }) {
  const { kind, errors } = ed;
  return (
    <>
      <div className="mb-4">
        <Segmented<AddKind>
          block
          label={t("inbounds.addKindLabel")}
          value={kind}
          onChange={(v) => {
            ed.setPickedKind(v);
            ed.setErrors({});
          }}
          options={[
            { value: "preset", label: t("inbounds.addKindPreset") },
            { value: "schema", label: t("inbounds.addKindSchema") },
            { value: "custom", label: t("inbounds.addKindCustom") },
          ]}
        />
      </div>

      {kind === "preset" ? <PresetChoice presets={ed.presets} value={ed.preset} onChange={ed.setPreset} /> : null}
      {kind === "schema" ? (
        <SchemaChoice schemas={ed.schemas} value={ed.protoType} onChange={ed.selectProtoType} chosen={ed.chosenSchema} name={ed.displayName} onName={ed.setDisplayName} error={errors.display_name} />
      ) : null}
    </>
  );
}

/** The protocol's own settings under the form: a schema's fields, or the template of an own config and its check. */
function ProtocolSettings({ ed }: { ed: AddEditor }) {
  const { kind, chosenSchema, errors, validate, config } = ed;
  return (
    <>
      {kind === "schema" && chosenSchema ? (
        <div className="mt-2">
          <SchemaForm schema={chosenSchema} values={ed.schemaFields} onChange={ed.setEditedFields} errors={errors} omitKeys={ed.reality ? REALITY_SITE_KEYS : undefined} />
        </div>
      ) : null}

      {kind === "custom" ? (
        <CustomConfig value={config} onChange={ed.editConfig} error={errors.config} validate={validate} onValidate={() => validate.mutate({ config, node_id: ed.nodeId, port: ed.port.trim() || undefined })} />
      ) : null}
    </>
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
                <LimitBadges only={onlyApps(p)} shared={!!p.shared} nestedTLS={!!p.nested_tls} />
              </button>
            ))}
        </div>
      </Field>
      {chosen ? <LimitNotes only={onlyApps(chosen)} shared={!!chosen.shared} domainCert={!!chosen.domain_cert} nestedTLS={!!chosen.nested_tls} /> : null}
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
              <LimitBadges shared={!!s.shared} />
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
  proto: { default_port: string; network: string } | undefined;
};

/**
 * What the port field says: an own config's port, a protocol's default, the free port the panel
 * picks behind the shared 443 in place of none or 443, or, for a protocol of its own, the free
 * port it picks in place of the 443 the node's router holds and that 443 is the router's.
 */
function portHint({ kind, value, sni443, router, proto }: PortProps): string {
  if (kind === "custom") return t("inbounds.portHintCustom");
  const note = routerPortNote(proto, router, sni443, value);
  if (note === "taken") return t("errors.api.port_sni_router");
  if (note === "spare") return t("inbounds.innerPortAuto");
  const typed = value.trim() !== "" && value.trim() !== SHARED_PORT;
  if (!sni443 || (typed && !router)) return t("inbounds.portHint", { port: proto?.default_port ?? "—", network: proto?.network ?? "" });
  return typed ? t("inbounds.portSharedHint") : t("inbounds.innerPortAuto");
}

function PortField(props: PortProps) {
  const { value, onChange, error, sni443, router, proto } = props;
  // Left empty, the panel picks a free port: behind the shared 443, or in place of the 443 the router holds.
  const picked = sni443 || routerPortNote(proto, router, sni443, "") === "spare";
  return (
    <Field label={sni443 && router ? t("inbounds.portInner") : t("inbounds.portLabel")} htmlFor="in-port" hint={portHint(props)} error={error}>
      <input
        id="in-port"
        className="input max-w-[200px]"
        inputMode="numeric"
        placeholder={picked ? undefined : proto?.default_port}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        aria-invalid={!!error}
      />
    </Field>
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
