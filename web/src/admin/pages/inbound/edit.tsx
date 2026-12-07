import { RotateCcw } from "lucide-react";
import { useEffect } from "react";
import { type Inbound } from "../../../api/client";
import { looseErrors } from "../../../lib/fields";
import { useNodes, usePools, usePresets, useSettings } from "../../../api/hooks";
import { Disclosure } from "../../../components/layout";
import { Drawer, DrawerFooter } from "../../../components/overlay";
import { Refusals } from "../../../components/refusals";
import { Button, Field, Segmented } from "../../../components/ui";
import { XhttpTuning } from "./xhttp";
import { SchemaForm } from "./schema-form";
import { SwitchRow } from "../../../components/switch";
import { t } from "../../../i18n";
import { FingerprintSelect } from "../../../components/fingerprint-select";
import { fingerprintLabel } from "../../../lib/fingerprints";
import { hopPorts, MAX_HOP_PORTS } from "../../../lib/hop";
import { ExitPicker, ExitWarning, exitHint } from "../node-cascade-exit";
import { useWarp } from "../node-warp";
import { Editor, ValidateResult, hostPort, preloadEditor } from "./shared";
import { RealitySite, Sni443Switch } from "./reality-site";
import { CdnSettings } from "./cdn";
import { editErrorPaths, listenOf, omittedSchemaKeys } from "./edit-model";
import { useInboundEditor } from "./edit-state";
import { HostsSettings } from "./hosts";
import { Select } from "../../../components/select";

export function EditDrawer({ inbound, onClose }: { inbound: Inbound | null; onClose: () => void }) {
  const presets = usePresets();
  const { form, set, extra, setExtra, extras, schema: inboundSchema, errors, setErrors, clearError, tab, setTab, validate, save, configChanged, templateConflict, editConfig, resetStructuredEdits, submit } = useInboundEditor(inbound, onClose);
  const { port, dest, sni, fp, obfs, xhttp, outbound, exitNode, poolId, inAuto, name, config, autoPort, autoSni, listenMode, listenIP, clientServer, clientPort, clientSni, cdn, sni443, tags } = form;
  const { schemaFields, certPem, keyPem, clearCert } = extra;
  const { clash: clashRaw, singbox: singboxRaw, xray: xrayRaw, uri: uriRaw } = extra.formats;
  const pools = usePools();
  const allNodes = useNodes();
  const settings = useSettings();
  // Asking for WARP asks the node: only for the warning of the way out through it.
  const warp = useWarp(inbound?.node_id ?? null, !!inbound && outbound === "warp");
  const currentNode = allNodes.data?.find((n) => n.id === inbound?.node_id);
  const nodeRouter = !!currentNode?.sni_router;
  const nodeIsExpert = currentNode?.mode === "expert";
  // The section of the protocol's own certificate and client formats.
  const expert = nodeIsExpert || !!inbound?.has_custom_cert || !!inbound?.client_formats;
  // The config tab is a click away: have its editor on the way once the drawer has settled.
  useEffect(() => {
    if (!inbound) return;
    const id = window.setTimeout(preloadEditor, 400);
    return () => window.clearTimeout(id);
  }, [inbound]);
  const defaultName = presets.data?.find((p) => p.id === inbound?.preset)?.sub_name ?? "";
  const omitSchemaKeys = omittedSchemaKeys(inbound);
  const listen = listenOf(form, inbound);
  // Behind a proxy the port is what the proxy forwards to: it never moves on its own.
  const behindProxy = listenMode !== "all";
  return (
    <Drawer
      open={!!inbound}
      onOpenChange={(v) => !v && onClose()}
      title={inbound?.sub_name ?? ""}
      meta={
        inbound ? (
          <span>
            {inbound.preset === "custom" ? t("inbounds.customOf", { type: inbound.type }) : inbound.title} · <span className="mono">{inbound.name}</span>
          </span>
        ) : undefined
      }
      footer={
        <DrawerFooter form="edit-inbound" onCancel={onClose} loading={save.isPending && save.variables?.inbound.id === inbound?.id}>
          {t("common.save")}
        </DrawerFooter>
      }
    >
      <form id="edit-inbound" onSubmit={submit} className="pt-5" noValidate>
        {inbound ? <Refusals list={looseErrors(errors, editErrorPaths(inbound, form, extras, expert))} /> : null}
        <Segmented
          block
          label={t("inbounds.tabs")}
          value={tab}
          onChange={setTab}
          options={[
            { value: "main", label: t("inbounds.tabMain") },
            ...(inbound?.xhttp ? [{ value: "xhttp" as const, label: t("inbounds.xhttp.tab") }] : []),
            { value: "config", label: t("inbounds.tabConfig") },
          ]}
        />
        <div className="mt-4">
          {templateConflict ? (
            <div className="banner warn mb-4 space-y-2" role="alert">
              <p className="text-[13px]">{t("inbounds.templateConflict")}</p>
              <div className="flex flex-wrap gap-2">
                <Button size="sm" onClick={resetStructuredEdits}>
                  {t("inbounds.conflictKeepYaml")}
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  onClick={() => {
                    if (inbound) editConfig(inbound.config);
                    setTab("main");
                  }}
                >
                  {t("inbounds.conflictKeepForm")}
                </Button>
              </div>
            </div>
          ) : null}
          {tab === "main" ? (
            <>
              <p className="banner info mb-4" role="note">
                {t("inbounds.reconnectWarning")}
              </p>
              <Field label={t("inbounds.subName")} htmlFor="ed-name" hint={t("inbounds.subNameHint")} error={errors.display_name}>
                <input id="ed-name" className="input" value={name} onChange={(e) => set.name(e.target.value)} placeholder={defaultName} maxLength={48} aria-invalid={!!errors.display_name} autoComplete="off" />
              </Field>
              <Field label={t("tags.label")} htmlFor="ed-tags" hint={t("tags.inboundHint")} error={errors.tags}>
                <input id="ed-tags" className="input" value={tags} onChange={(e) => set.tags(e.target.value)} placeholder={t("tags.placeholder")} aria-invalid={!!errors.tags} autoComplete="off" />
              </Field>
              <Field
                label={sni443 && nodeRouter ? t("inbounds.portInner") : t("inbounds.portLabel")}
                htmlFor="ed-port"
                error={errors.port}
                hint={sni443 && nodeRouter ? t("inbounds.portSharedHint") : inbound?.type === "hysteria2" ? t("inbounds.portHopHint", { max: MAX_HOP_PORTS }) : undefined}
              >
                <input id="ed-port" className="input max-w-[200px]" inputMode="numeric" value={port} onChange={(e) => set.port(e.target.value)} aria-invalid={!!errors.port} />
              </Field>
              {hopPorts(port) > MAX_HOP_PORTS && !errors.port ? (
                <p className="banner warn -mt-2 mb-4 text-[13px]" role="note">
                  {t("inbounds.wideRangeWarn", { n: hopPorts(port), max: MAX_HOP_PORTS })}
                </p>
              ) : null}
              {inbound?.dest !== undefined ? (
                <RealitySite
                  id="ed"
                  nodeId={inbound.node_id}
                  dest={dest}
                  sni={sni}
                  errors={errors}
                  setErrors={setErrors}
                  locked={configChanged ? t("inbounds.destLocked") : undefined}
                  onChange={(d, s) => {
                    set.dest(d);
                    set.sni(s);
                  }}
                />
              ) : null}
              {inbound?.obfs !== undefined ? (
                <Field label={t("inbounds.obfs")} error={errors.obfs} hint={configChanged ? t("inbounds.fingerprintLocked") : obfs === "gecko" ? t("inbounds.obfsGeckoHint") : t("inbounds.obfsHint")}>
                  <Segmented
                    value={obfs}
                    label={t("inbounds.obfs")}
                    onChange={(v) => {
                      if (configChanged) return;
                      set.obfs(v);
                      setExtra.schemaFields((sf) => ({ ...sf, obfs: v }));
                      setErrors(({ obfs: _, ...rest }) => rest);
                    }}
                    options={[
                      { value: "salamander", label: "Salamander" },
                      { value: "gecko", label: "Gecko" },
                    ]}
                  />
                </Field>
              ) : null}
              {inbound?.fingerprint !== undefined ? (
                <Field label={t("inbounds.fingerprint")} htmlFor="ed-fp" error={errors.fingerprint} hint={configChanged ? t("inbounds.fingerprintLocked") : t("inbounds.fingerprintHint")}>
                  <FingerprintSelect
                    key={inbound?.id}
                    id="ed-fp"
                    value={fp}
                    onChange={(v) => {
                      set.fp(v);
                      setErrors(({ fingerprint: _, ...rest }) => rest);
                    }}
                    defaultLabel={t("inbounds.fingerprintDefault", { fp: fingerprintLabel(settings.data?.client_fingerprint ?? "chrome") })}
                    invalid={!!errors.fingerprint}
                    disabled={configChanged}
                  />
                </Field>
              ) : null}
              <Field label={t("inbounds.outbound")} error={errors.exit_node_id} hint={exitHint(outbound)}>
                <ExitPicker
                  value={{ outbound, exit_node_id: exitNode }}
                  onChange={(r) => {
                    set.outbound(r.outbound);
                    // «Через ноду» again brings back the exit node picked before, not an empty choice.
                    if (r.exit_node_id) set.exitNode(r.exit_node_id);
                    clearError("exit_node_id");
                  }}
                  nodes={allNodes.data}
                  from={inbound?.node_id ?? 0}
                  label={t("inbounds.outbound")}
                  invalid={!!errors.exit_node_id}
                />
              </Field>
              <ExitWarning route={{ outbound, exit_node_id: exitNode }} nodes={allNodes.data} warp={warp.data} />
              {pools.data?.length ? (
                <Field label={t("pools.inbound")} htmlFor="ed-pool" hint={t("pools.inboundHint")}>
                  <Select id="ed-pool" className="input max-w-[320px]" value={poolId} onChange={(e) => set.poolId(Number(e.target.value))}>
                    <option value={0}>{t("pools.mainServers")}</option>
                    {pools.data.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.name}
                      </option>
                    ))}
                  </Select>
                </Field>
              ) : null}
              <SwitchRow label={t("inbounds.inAuto")} sub={t("inbounds.inAutoHint")} checked={inAuto} onChange={set.inAuto} />
              {inbound?.sni443_possible ? <Sni443Switch on={sni443} router={nodeRouter} disabled={configChanged} setErrors={setErrors} onChange={set.sni443} /> : null}
              {inbound?.cdn_possible && cdn ? (
                <Disclosure title={t("inbounds.cdn.title")} sub={t("inbounds.cdn.sub")} open={cdn.on || Object.keys(errors).some((k) => k.startsWith("client.cdn"))}>
                  <CdnSettings value={cdn} onChange={set.cdn} errors={errors} clearError={clearError} inbound={inbound} disabled={configChanged} />
                </Disclosure>
              ) : null}
              <Disclosure
                title={t("inbounds.proxy")}
                sub={t("inbounds.proxySub")}
                open={!!(errors.listen || (!cdn?.on && (errors["client.server"] || errors["client.port"] || errors["client.sni"]))) || behindProxy}
              >
                <Field
                  label={t("inbounds.listen")}
                  htmlFor={listenMode === "custom" ? "ed-listen" : undefined}
                  error={errors.listen}
                  hint={
                    listenMode === "all"
                      ? t("inbounds.listenAllHint")
                      : listenMode === "local"
                        ? t("inbounds.listenLocalHint", { addr: hostPort(listen, port.trim() || (inbound?.port ?? "")) })
                        : t("inbounds.listenCustomHint")
                  }
                >
                  <Segmented
                    label={t("inbounds.listen")}
                    value={listenMode}
                    onChange={(v) => {
                      set.listenMode(v);
                      clearError("listen");
                    }}
                    options={[
                      { value: "all", label: t("inbounds.listenAll") },
                      { value: "local", label: t("inbounds.listenLocal") },
                      { value: "custom", label: t("inbounds.listenCustom") },
                    ]}
                  />
                  {listenMode === "custom" ? (
                    <input
                      id="ed-listen"
                      className="input mono mt-2 max-w-[320px]"
                      value={listenIP}
                      onChange={(e) => {
                        set.listenIP(e.target.value);
                        clearError("listen");
                      }}
                      placeholder="10.0.0.5"
                      aria-invalid={!!errors.listen}
                      spellCheck={false}
                      autoComplete="off"
                    />
                  ) : null}
                </Field>
                {cdn?.on ? (
                  <p className="text-xs text-[var(--ink-500)]" role="note">
                    {t("inbounds.cdn.proxyNote")}
                  </p>
                ) : (
                <>
                <div className="grid gap-x-4 sm:grid-cols-[1fr_160px]">
                  <Field label={t("inbounds.clientServer")} htmlFor="ed-client-server" error={errors["client.server"]}>
                    <input
                      id="ed-client-server"
                      className="input mono"
                      value={clientServer}
                      onChange={(e) => {
                        set.clientServer(e.target.value);
                        clearError("client.server");
                      }}
                      placeholder={t("inbounds.clientServerDefault")}
                      aria-invalid={!!errors["client.server"]}
                      spellCheck={false}
                      autoComplete="off"
                      disabled={configChanged}
                    />
                  </Field>
                  <Field label={t("inbounds.clientPort")} htmlFor="ed-client-port" error={errors["client.port"]}>
                    <input
                      id="ed-client-port"
                      className="input"
                      inputMode="numeric"
                      value={clientPort}
                      onChange={(e) => {
                        set.clientPort(e.target.value);
                        clearError("client.port");
                      }}
                      placeholder={inbound?.port}
                      aria-invalid={!!errors["client.port"]}
                      disabled={configChanged}
                    />
                  </Field>
                </div>
                {inbound?.client_sni ? (
                  <Field label={t("inbounds.clientSni")} htmlFor="ed-client-sni" error={errors["client.sni"]}>
                    <input
                      id="ed-client-sni"
                      className="input mono"
                      value={clientSni}
                      onChange={(e) => {
                        set.clientSni(e.target.value);
                        clearError("client.sni");
                      }}
                      placeholder={t("inbounds.clientSniDefault")}
                      aria-invalid={!!errors["client.sni"]}
                      spellCheck={false}
                      autoComplete="off"
                      disabled={configChanged}
                    />
                  </Field>
                ) : null}
                <p className={behindProxy && !clientPort.trim() && !configChanged ? "text-xs text-[var(--honey-600)]" : "text-xs text-[var(--ink-500)]"} role="note">
                  {configChanged
                    ? t("inbounds.clientLocked")
                    : behindProxy && !clientPort.trim()
                      ? t("inbounds.clientPortWarn", { port: port.trim() || (inbound?.port ?? "") })
                      : inbound?.dest !== undefined
                        ? t("inbounds.clientHintReality")
                        : t("inbounds.clientHint")}
                </p>
                </>
                )}
              </Disclosure>
              {inbound ? (
                <Disclosure title={t("inbounds.hosts.title")} sub={t("inbounds.hosts.sub")}>
                  <HostsSettings inbound={inbound} defaultFingerprint={settings.data?.client_fingerprint ?? "chrome"} />
                </Disclosure>
              ) : null}
              {inboundSchema ? (
                <Disclosure title={t("inbounds.schemaSection")} sub={t("inbounds.schemaSectionSub")} open={inbound?.preset === "custom" || Object.keys(errors).some((k) => k.startsWith("fields."))}>
                  <SchemaForm
                    schema={inboundSchema}
                    values={schemaFields}
                    onChange={setExtra.schemaFields}
                    errors={errors}
                    disabled={configChanged}
                    omitKeys={omitSchemaKeys}
                  />
                </Disclosure>
              ) : null}
              {expert ? (
                <Disclosure
                  title={t("inbounds.expertSection")}
                  sub={t("inbounds.expertSectionSub")}
                  open={!!(errors.cert_pem || errors.key_pem || errors.client_formats || errors["formats.clash"] || errors["formats.singbox"] || errors["formats.xray"])}
                >
                  {inbound?.node_cert || inbound?.has_custom_cert || nodeIsExpert ? (
                    <div className="mb-4 space-y-2 border-b border-[var(--hairline)] pb-4">
                      <div className="text-[13px] font-semibold text-[var(--ink-700)]">{t("inbounds.expertCertTitle")}</div>
                      <p className="text-xs text-[var(--ink-500)]">{t("inbounds.expertCertHint")}</p>
                      {inbound?.has_custom_cert ? (
                        <SwitchRow label={t("inbounds.expertCertClear")} checked={clearCert} onChange={setExtra.clearCert} />
                      ) : null}
                      {!clearCert && (nodeIsExpert || inbound?.has_custom_cert) ? (
                        <>
                          <Field label={t("inbounds.expertCertPem")} htmlFor="ed-cert-pem" error={errors.cert_pem}>
                            <textarea
                              id="ed-cert-pem"
                              className="input mono min-h-[84px]"
                              value={certPem}
                              disabled={!nodeIsExpert}
                              onChange={(e) => {
                                setExtra.certPem(e.target.value);
                                clearError("cert_pem");
                              }}
                              placeholder="-----BEGIN CERTIFICATE-----"
                              spellCheck={false}
                            />
                          </Field>
                          <Field label={t("inbounds.expertKeyPem")} htmlFor="ed-key-pem" error={errors.key_pem} hint={inbound?.has_custom_cert ? t("inbounds.expertKeyKeepHint") : undefined}>
                            <textarea
                              id="ed-key-pem"
                              className="input mono min-h-[84px]"
                              value={keyPem}
                              disabled={!nodeIsExpert}
                              onChange={(e) => {
                                setExtra.keyPem(e.target.value);
                                clearError("key_pem");
                              }}
                              placeholder="-----BEGIN PRIVATE KEY-----"
                              spellCheck={false}
                            />
                          </Field>
                        </>
                      ) : null}
                    </div>
                  ) : null}
                  <div className="space-y-2">
                    <div className="text-[13px] font-semibold text-[var(--ink-700)]">{t("inbounds.expertFormatsTitle")}</div>
                    <p className="text-xs text-[var(--ink-500)]">{t("inbounds.expertFormatsHint")}</p>
                    <Field label="Clash / Mihomo (JSON)" htmlFor="ed-fmt-clash" error={errors["formats.clash"]}>
                      <textarea id="ed-fmt-clash" className="input mono min-h-[72px]" value={clashRaw} disabled={configChanged || !nodeIsExpert} onChange={(e) => { setExtra.formats((f) => ({ ...f, clash: e.target.value })); clearError("formats.clash"); }} placeholder='{"tfo": true}' spellCheck={false} />
                    </Field>
                    <Field label="sing-box (JSON)" htmlFor="ed-fmt-sb" error={errors["formats.singbox"]}>
                      <textarea id="ed-fmt-sb" className="input mono min-h-[72px]" value={singboxRaw} disabled={configChanged || !nodeIsExpert} onChange={(e) => { setExtra.formats((f) => ({ ...f, singbox: e.target.value })); clearError("formats.singbox"); }} placeholder='{"tcp_fast_open": true}' spellCheck={false} />
                    </Field>
                    <Field label="Xray (JSON)" htmlFor="ed-fmt-xray" error={errors["formats.xray"]}>
                      <textarea id="ed-fmt-xray" className="input mono min-h-[72px]" value={xrayRaw} disabled={configChanged || !nodeIsExpert} onChange={(e) => { setExtra.formats((f) => ({ ...f, xray: e.target.value })); clearError("formats.xray"); }} placeholder='{"mux": {"enabled": false}}' spellCheck={false} />
                    </Field>
                    <Field label={t("inbounds.expertFormatsUri")} htmlFor="ed-fmt-uri" hint={t("inbounds.expertFormatsUriHint")} error={errors.client_formats}>
                      <input id="ed-fmt-uri" className="input mono" value={uriRaw} disabled={configChanged || !nodeIsExpert} onChange={(e) => { setExtra.formats((f) => ({ ...f, uri: e.target.value })); clearError("client_formats"); }} placeholder="vless://{uuid}@{server}:{port}?security=tls#{name}" spellCheck={false} autoComplete="off" />
                    </Field>
                  </div>
                </Disclosure>
              ) : null}
              <Disclosure title={t("inbounds.auto")} sub={t("settings.autoSub")}>
                <AutoSwitch
                  title={t("inbounds.autoPort")}
                  sub={t("inbounds.autoPortSub")}
                  on={autoPort}
                  globalOff={settings.data?.auto_port === false}
                  locked={behindProxy ? t("inbounds.autoPortProxy") : undefined}
                  onChange={set.autoPort}
                />
                {inbound?.dest !== undefined ? (
                  <AutoSwitch
                    title={t("inbounds.autoSni")}
                    sub={t("inbounds.autoSniSub")}
                    on={autoSni}
                    globalOff={settings.data?.auto_sni === false}
                    locked={behindProxy ? t("inbounds.autoSniProxy") : undefined}
                    onChange={set.autoSni}
                  />
                ) : null}
              </Disclosure>
            </>
          ) : tab === "xhttp" ? (
            <XhttpTuning value={xhttp} onChange={(x) => {
              set.xhttp(x);
              clearError("xhttp");
            }} error={errors.xhttp} />
          ) : (
            <Field label={t("inbounds.configLabel")} hint={t("inbounds.configHint")} error={errors.config}>
              <Editor value={config} onChange={editConfig} invalid={!!errors.config} />
              <div className="mt-2 flex flex-wrap items-center gap-3">
                <Button size="sm" loading={validate.isPending} onClick={() => validate.mutate({ config, node_id: inbound?.node_id, inbound_id: inbound?.id, port: port.trim() || undefined })}>
                  {t("inbounds.validate")}
                </Button>
                <Button size="sm" variant="ghost" disabled={!configChanged} onClick={() => inbound && editConfig(inbound.config)}>
                  <RotateCcw size={14} aria-hidden /> {t("inbounds.revert")}
                </Button>
                <ValidateResult v={validate} />
              </div>
            </Field>
          )}
        </div>
      </form>
    </Drawer>
  );
}

/** One switch of the automatic fixes; says so when the global switch is off or why it is
 * locked (shown off). */
function AutoSwitch({
  title,
  sub,
  on,
  globalOff,
  locked,
  onChange,
}: {
  title: string;
  sub: string;
  on: boolean;
  globalOff: boolean;
  locked?: string;
  onChange: (v: boolean) => void;
}) {
  const note = locked ?? (globalOff ? t("inbounds.autoOffGlobal") : sub);
  return <SwitchRow label={title} sub={note} warn={!!locked || globalOff} checked={locked ? false : on} onChange={onChange} disabled={!!locked} />;
}
