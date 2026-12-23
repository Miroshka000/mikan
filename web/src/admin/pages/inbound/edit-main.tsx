// The main tab of a protocol's drawer: what clients see of the protocol, how they greet the node,
// where its traffic goes out, and the sections folded below.
import type { Inbound, Schemas } from "../../../api/client";
import { FingerprintSelect } from "../../../components/fingerprint-select";
import { Disclosure } from "../../../components/layout";
import { Select } from "../../../components/select";
import { SwitchRow } from "../../../components/switch";
import { Field, Segmented } from "../../../components/ui";
import { t } from "../../../i18n";
import { DEFAULT_FINGERPRINT, fingerprintLabel, isKnownFingerprint } from "../../../lib/fingerprints";
import { hopPorts, MAX_HOP_PORTS } from "../../../lib/hop";
import { ExitPicker, ExitWarning, exitHint } from "../node-cascade-exit";
import { AutoSection } from "./auto-fixes";
import { CdnSettings } from "./cdn";
import { expertShown, omittedSchemaKeys } from "./edit-model";
import type { InboundEditor } from "./edit-state";
import type { WarpState } from "./exit-state";
import { ExpertSection } from "./expert";
import { HostsSettings } from "./hosts";
import { ProxySection } from "./proxy";
import { RealitySite, Sni443Switch } from "./reality-site";
import { SchemaForm } from "./schema-form";

/** What the main tab shows beside the protocol, read by the drawer once for all its tabs. */
export type MainReads = {
  nodes: Schemas["NodeInfo"][] | undefined;
  /** The protocol's node, and whether it is in the expert mode. */
  node: Schemas["NodeInfo"] | undefined;
  nodeIsExpert: boolean;
  pools: Schemas["PoolView"][] | undefined;
  /** The settings' fingerprint: a protocol without its own goes with it. */
  fingerprint: string;
  /** The panel's own switches of the automatic fixes are off. */
  autoOff: { port: boolean; sni: boolean };
  /** WARP on the protocol's node, asked only for a way out through it. */
  warp: WarpState | undefined;
  /** The name in subscriptions a protocol without its own shows: its preset's. */
  presetName: string;
};

type Props = { inbound: Inbound; ed: InboundEditor; reads: MainReads };

export function MainTab({ inbound, ed, reads }: Props) {
  const { form, set, errors, clearError, configChanged } = ed;
  const { node, nodeIsExpert } = reads;
  return (
    <>
      <p className="banner info mb-4" role="note">
        {t("inbounds.reconnectWarning")}
      </p>
      <NameFields inbound={inbound} ed={ed} reads={reads} sharedPort={form.sni443 && !!node?.sni_router} />
      {inbound.dest !== undefined ? (
        <RealitySite
          id="ed"
          nodeId={inbound.node_id}
          dest={form.dest}
          sni={form.sni}
          errors={errors}
          setErrors={ed.setErrors}
          locked={configChanged ? t("inbounds.destLocked") : undefined}
          onChange={(d, s) => {
            set.dest(d);
            set.sni(s);
          }}
        />
      ) : null}
      <WireFields inbound={inbound} ed={ed} reads={reads} />
      <RouteFields inbound={inbound} ed={ed} reads={reads} />
      {inbound.sni443_possible ? <Sni443Switch on={form.sni443} router={!!node?.sni_router} disabled={configChanged} setErrors={ed.setErrors} onChange={set.sni443} /> : null}
      {inbound.cdn_possible && form.cdn ? (
        <Disclosure title={t("inbounds.cdn.title")} sub={t("inbounds.cdn.sub")} open={form.cdn.on || Object.keys(errors).some((k) => k.startsWith("client.cdn"))}>
          <CdnSettings value={form.cdn} onChange={set.cdn} errors={errors} clearError={clearError} inbound={inbound} disabled={configChanged} />
        </Disclosure>
      ) : null}
      <ProxySection inbound={inbound} ed={ed} />
      <Disclosure title={t("inbounds.hosts.title")} sub={t("inbounds.hosts.sub")}>
        <HostsSettings inbound={inbound} />
      </Disclosure>
      {ed.schema ? (
        <Disclosure title={t("inbounds.schemaSection")} sub={t("inbounds.schemaSectionSub")} open={inbound.preset === "custom" || Object.keys(errors).some((k) => k.startsWith("fields."))}>
          <SchemaForm schema={ed.schema} values={ed.parts.schemaFields} onChange={ed.setParts.schemaFields} errors={errors} disabled={configChanged} omitKeys={omittedSchemaKeys(inbound)} />
        </Disclosure>
      ) : null}
      {expertShown(inbound, nodeIsExpert) ? <ExpertSection inbound={inbound} ed={ed} nodeIsExpert={nodeIsExpert} /> : null}
      <AutoSection inbound={inbound} ed={ed} globalOff={reads.autoOff} />
    </>
  );
}

/** The name in subscriptions, the labels and the port; sharedPort: the node's 443 router takes the clients, the port is the inner one. */
function NameFields({ inbound, ed, reads, sharedPort }: Props & { sharedPort: boolean }) {
  const { form, set, errors } = ed;
  const { port } = form;
  return (
    <>
      <Field label={t("inbounds.subName")} htmlFor="ed-name" hint={t("inbounds.subNameHint")} error={errors.display_name}>
        <input id="ed-name" className="input" value={form.name} onChange={(e) => set.name(e.target.value)} placeholder={reads.presetName} maxLength={48} aria-invalid={!!errors.display_name} autoComplete="off" />
      </Field>
      <Field label={t("tags.label")} htmlFor="ed-tags" hint={t("tags.inboundHint")} error={errors.tags}>
        <input id="ed-tags" className="input" value={form.tags} onChange={(e) => set.tags(e.target.value)} placeholder={t("tags.placeholder")} aria-invalid={!!errors.tags} autoComplete="off" />
      </Field>
      <Field
        label={sharedPort ? t("inbounds.portInner") : t("inbounds.portLabel")}
        htmlFor="ed-port"
        error={errors.port}
        hint={sharedPort ? t("inbounds.portSharedHint") : inbound.type === "hysteria2" ? t("inbounds.portHopHint", { max: MAX_HOP_PORTS }) : undefined}
      >
        <input id="ed-port" className="input max-w-[200px]" inputMode="numeric" value={port} onChange={(e) => set.port(e.target.value)} aria-invalid={!!errors.port} />
      </Field>
      {hopPorts(port) > MAX_HOP_PORTS && !errors.port ? (
        <p className="banner warn -mt-2 mb-4 text-[13px]" role="note">
          {t("inbounds.wideRangeWarn", { n: hopPorts(port), max: MAX_HOP_PORTS })}
        </p>
      ) : null}
    </>
  );
}

/** How clients greet the node: Hysteria2's obfuscation and the TLS fingerprint, both part of the template. */
function WireFields({ inbound, ed, reads }: Props) {
  const { form, set, setParts, errors, clearError, configChanged } = ed;
  return (
    <>
      {inbound.obfs !== undefined ? (
        <Field label={t("inbounds.obfs")} error={errors.obfs} hint={configChanged ? t("inbounds.fingerprintLocked") : form.obfs === "gecko" ? t("inbounds.obfsGeckoHint") : t("inbounds.obfsHint")}>
          <Segmented
            value={form.obfs}
            label={t("inbounds.obfs")}
            onChange={(v) => {
              if (configChanged) return;
              set.obfs(v);
              setParts.schemaFields((sf) => ({ ...sf, obfs: v }));
              clearError("obfs");
            }}
            options={[
              { value: "salamander", label: "Salamander" },
              { value: "gecko", label: "Gecko" },
            ]}
          />
        </Field>
      ) : null}
      {inbound.fingerprint !== undefined ? (
        <Field label={t("inbounds.fingerprint")} htmlFor="ed-fp" error={errors.fingerprint} hint={configChanged ? t("inbounds.fingerprintLocked") : t("inbounds.fingerprintHint")}>
          <FingerprintSelect
            key={inbound.id}
            id="ed-fp"
            value={form.fp}
            onChange={(v) => {
              set.fp(v);
              clearError("fingerprint");
            }}
            defaultLabel={t("inbounds.fingerprintDefault", { fp: fingerprintLabel(reads.fingerprint) })}
            defaultFp={reads.fingerprint}
            shared={reads.fingerprint}
            invalid={!!errors.fingerprint}
            disabled={configChanged}
          />
        </Field>
      ) : null}
      {inbound.fingerprint !== undefined && mlkemSwap(inbound, form.fp || reads.fingerprint) ? (
        <p className="banner info -mt-2 mb-4 text-[13px]" role="note">
          {t("fingerprints.mlkem")}
        </p>
      ) : null}
    </>
  );
}

/**
 * A REALITY server that lets in only the clients with the post-quantum key share: the apps on
 * Xray and sing-box get chrome in place of another fingerprint of the list (proto.RealityFingerprint).
 */
function mlkemSwap(inbound: Inbound, fp: string): boolean {
  return !!inbound.fingerprint_mlkem && isKnownFingerprint(fp) && fp !== DEFAULT_FINGERPRINT;
}

/** Where the traffic goes out, the group of servers it is in and whether the automatic choice takes it. */
function RouteFields({ inbound, ed, reads }: Props) {
  const { form, set, errors, clearError } = ed;
  const route = { outbound: form.outbound, exit_node_id: form.exitNode };
  return (
    <>
      <Field label={t("inbounds.outbound")} error={errors.exit_node_id} hint={exitHint(form.outbound)}>
        <ExitPicker
          value={route}
          onChange={(r) => {
            set.outbound(r.outbound);
            // «Через ноду» again brings back the exit node picked before, not an empty choice.
            if (r.exit_node_id) set.exitNode(r.exit_node_id);
            clearError("exit_node_id");
          }}
          nodes={reads.nodes}
          from={inbound.node_id}
          label={t("inbounds.outbound")}
          invalid={!!errors.exit_node_id}
        />
      </Field>
      <ExitWarning route={route} nodes={reads.nodes} warp={reads.warp} />
      {reads.pools?.length ? (
        <Field label={t("pools.inbound")} htmlFor="ed-pool" hint={t("pools.inboundHint")}>
          <Select id="ed-pool" className="input max-w-[320px]" value={form.poolId} onChange={(e) => set.poolId(Number(e.target.value))}>
            <option value={0}>{t("pools.mainServers")}</option>
            {reads.pools.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name}
              </option>
            ))}
          </Select>
        </Field>
      ) : null}
      <SwitchRow label={t("inbounds.inAuto")} sub={t("inbounds.inAutoHint")} checked={form.inAuto} onChange={set.inAuto} />
    </>
  );
}
