// An external proxy's form: its type's fields alone, the secret (a password or a UUID) typed
// and never shown back. A saved secret stays when the field is left empty; the type changed
// asks for a new one. The server checks the address is a public one and the values fit the
// type; its refusals stand under the fields they name.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useId, type FormEvent } from "react";
import { qk, routingActions, useSettings } from "../../../api/hooks";
import { FingerprintSelect } from "../../../components/fingerprint-select";
import { Drawer, DrawerFooter } from "../../../components/overlay";
import { Refusals } from "../../../components/refusals";
import { Select } from "../../../components/select";
import { SwitchRow } from "../../../components/switch";
import { useToast } from "../../../components/toast";
import { Field, Segmented } from "../../../components/ui";
import { t } from "../../../i18n";
import { errorAt, looseErrors, onFormError } from "../../../lib/fields";
import { openedOf, useDrawerForm } from "./drawer-form";
import {
  EXT_TYPES,
  IP_VERSIONS,
  outboundBody,
  outboundForm,
  outboundReady,
  secretNeed,
  SS_CIPHERS,
  takesLogin,
  takesUDP,
  TRANSPORTS,
  VLESS_FLOW,
  XHTTP_MODES,
  type ExtType,
  type IPVersion,
  type Outbound,
  type OutboundForm,
  type Security,
  type Transport,
  type XHTTPMode,
} from "./model";

type Errors = Record<string, string>;
type Patch = (p: Partial<OutboundForm>) => void;
type Props = { id: string; form: OutboundForm; set: Patch; errors: Errors };

/** The fields of the body the form shows the refusals of. */
const FIELDS = ["name", "type", "server", "port", "ip_version", "secret", "note", "config"];

function TextField({ id, label, hint, value, onChange, error, placeholder, mono = true, max = 253 }: { id: string; label: string; hint?: string; value: string; onChange: (v: string) => void; error?: string; placeholder?: string; mono?: boolean; max?: number }) {
  return (
    <Field label={label} htmlFor={id} hint={hint} error={error}>
      <input id={id} className={mono ? "input mono" : "input"} value={value} placeholder={placeholder} maxLength={max} spellCheck={false} autoCapitalize="off" autoComplete="off" onChange={(e) => onChange(e.target.value)} aria-invalid={!!error} />
    </Field>
  );
}

function AddressFields({ id, form, set, errors }: Props) {
  return (
    <>
      <div className="grid grid-cols-[minmax(0,1fr)_120px] gap-3">
        <TextField id={`${id}-server`} label={t("serverRouting.outbounds.server")} hint={t("serverRouting.outbounds.serverHint")} value={form.server} onChange={(v) => set({ server: v })} error={errors.server} placeholder="proxy.example.com" />
        <TextField id={`${id}-port`} label={t("serverRouting.outbounds.port")} value={form.port} onChange={(v) => set({ port: v })} error={errors.port} placeholder="1080" max={5} />
      </div>
      <Field label={t("serverRouting.outbounds.ipVersion")} htmlFor={`${id}-ipv`} hint={t("serverRouting.outbounds.ipVersionHint")} error={errors.ip_version}>
        <Select id={`${id}-ipv`} className="input" value={form.ipVersion} onChange={(e) => set({ ipVersion: e.target.value as IPVersion })}>
          {IP_VERSIONS.map((v) => (
            <option key={v} value={v}>
              {v ? t(`topology.egress.${v}`) : t("serverRouting.outbounds.ipAuto")}
            </option>
          ))}
        </Select>
      </Field>
    </>
  );
}

/** The password or the UUID: typed only, a saved one said so; for socks5 and http a box drops it. */
function SecretField({ id, form, set, errors, saved }: Props & { saved?: Outbound }) {
  const need = secretNeed(form, saved);
  const uuid = form.type === "vless";
  const hint = need === "kept" ? t("serverRouting.outbounds.secretKept") : need === "optional" ? t("serverRouting.outbounds.secretOptional") : uuid ? t("serverRouting.outbounds.uuidHint") : undefined;
  return (
    <>
      <Field label={uuid ? "UUID" : t("serverRouting.outbounds.password")} htmlFor={`${id}-secret`} hint={hint} error={errors.secret}>
        <input
          id={`${id}-secret`}
          className="input mono"
          type={uuid ? "text" : "password"}
          value={form.secret}
          maxLength={256}
          placeholder={need === "kept" ? t("serverRouting.outbounds.savedPlaceholder") : uuid ? "xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx" : undefined}
          autoComplete="new-password"
          spellCheck={false}
          onChange={(e) => set({ secret: e.target.value })}
          aria-invalid={!!errors.secret}
        />
      </Field>
      {need === "kept" && takesLogin(form.type) ? (
        <label className="mb-4 flex items-center gap-2 text-[13px] text-[var(--ink-700)]">
          <input type="checkbox" className="check" checked={form.clearSecret} disabled={form.secret !== ""} onChange={(e) => set({ clearSecret: e.target.checked })} />
          {t("serverRouting.outbounds.clearSecret")}
        </label>
      ) : null}
    </>
  );
}

const SECURITIES: Record<"http" | "vless", Security[]> = { http: ["none", "tls"], vless: ["none", "tls", "reality"] };

/** TLS to the proxy, and for vless REALITY with its key and short id. */
function TLSFields({ id, form, set, errors }: Props) {
  const kind = form.type === "vless" ? "vless" : "http";
  const shared = useSettings().data?.client_fingerprint;
  const err = (k: string) => errorAt(errors, `config.${k}`);
  return (
    <>
      <Field label={t("serverRouting.outbounds.security")} error={err("tls")}>
        <Segmented<Security> label={t("serverRouting.outbounds.security")} value={form.security} onChange={(v) => set({ security: v })} options={SECURITIES[kind].map((s) => ({ value: s, label: t(`serverRouting.outbounds.securityOf.${s}`) }))} />
      </Field>
      {form.security === "none" ? null : <TextField id={`${id}-sni`} label="SNI" hint={t("serverRouting.outbounds.sniHint")} value={form.sni} onChange={(v) => set({ sni: v })} error={err("sni")} placeholder="www.example.com" />}
      {kind === "vless" && form.security !== "none" ? (
        <>
          <Field label={t("serverRouting.outbounds.fingerprint")} htmlFor={`${id}-fp`} error={err("fingerprint")}>
            {/* The list only: the node's core takes no own value. An outdated pick goes back to the panel's shared one when it is recommended, else to Chrome. */}
            <FingerprintSelect
              id={`${id}-fp`}
              className="input"
              value={form.fingerprint}
              onChange={(fingerprint) => set({ fingerprint })}
              defaultLabel={t("serverRouting.outbounds.fingerprintNone")}
              shared={shared}
              own={false}
              invalid={!!err("fingerprint")}
            />
          </Field>
          <TextField id={`${id}-alpn`} label="ALPN" hint={t(form.transport === "xhttp" ? "serverRouting.outbounds.alpnHintXHTTP" : "serverRouting.outbounds.alpnHint")} value={form.alpn} onChange={(v) => set({ alpn: v })} error={err("alpn")} placeholder="h2, http/1.1" max={80} />
        </>
      ) : null}
      {form.security === "reality" ? (
        <div className="grid grid-cols-[minmax(0,1fr)_160px] gap-3">
          <TextField id={`${id}-pbk`} label={t("serverRouting.outbounds.publicKey")} value={form.publicKey} onChange={(v) => set({ publicKey: v })} error={err("reality_public_key")} max={64} />
          <TextField id={`${id}-sid`} label="Short ID" value={form.shortID} onChange={(v) => set({ shortID: v })} error={err("reality_short_id")} max={16} />
        </div>
      ) : null}
    </>
  );
}

/** vless: the flow, and the transport with what it takes (the path and Host of ws and XHTTP, the mode of XHTTP, the service of gRPC). */
function VLESSFields({ id, form, set, errors }: Props) {
  const err = (k: string) => errorAt(errors, `config.${k}`);
  const xhttp = form.transport === "xhttp";
  return (
    <>
      <Field label={t("serverRouting.outbounds.transport")} hint={xhttp ? t("serverRouting.outbounds.xhttpHint") : undefined} error={err("network")}>
        <Segmented<Transport> label={t("serverRouting.outbounds.transport")} value={form.transport} onChange={(v) => set({ transport: v })} options={TRANSPORTS.map((v) => ({ value: v, label: v ? v.toUpperCase() : "TCP" }))} />
      </Field>
      {form.transport === "ws" || xhttp ? (
        <div className="grid grid-cols-2 gap-3">
          <TextField id={`${id}-path`} label={t("serverRouting.outbounds.path")} value={form.path} onChange={(v) => set({ path: v })} error={err("path")} placeholder={xhttp ? "/xhttp" : "/ws"} max={256} />
          <TextField id={`${id}-host`} label="Host" value={form.host} onChange={(v) => set({ host: v })} error={err("host")} placeholder="cdn.example.com" />
        </div>
      ) : null}
      {xhttp ? (
        <Field label={t("serverRouting.outbounds.mode")} htmlFor={`${id}-mode`} hint={t("serverRouting.outbounds.modeHint")} error={err("mode")}>
          <Select id={`${id}-mode`} className="input" value={form.mode} onChange={(e) => set({ mode: e.target.value as XHTTPMode })}>
            <option value="">{t("serverRouting.outbounds.modeAuto")}</option>
            {XHTTP_MODES.map((m) => (
              <option key={m} value={m}>
                {m}
              </option>
            ))}
          </Select>
        </Field>
      ) : null}
      {form.transport === "grpc" ? <TextField id={`${id}-svc`} label={t("serverRouting.outbounds.serviceName")} value={form.serviceName} onChange={(v) => set({ serviceName: v })} error={err("service_name")} max={128} /> : null}
      <Field label="Flow" htmlFor={`${id}-flow`} hint={t("serverRouting.outbounds.flowHint")} error={err("flow")}>
        <Select id={`${id}-flow`} className="input" value={form.flow} onChange={(e) => set({ flow: e.target.value })}>
          <option value="">{t("serverRouting.outbounds.flowNone")}</option>
          <option value={VLESS_FLOW}>{VLESS_FLOW}</option>
        </Select>
      </Field>
    </>
  );
}

/** The fields of the proxy's type, after its address. */
function TypeFields(p: Props & { saved?: Outbound }) {
  const { id, form, set, errors } = p;
  const err = (k: string) => errorAt(errors, `config.${k}`);
  return (
    <>
      {takesLogin(form.type) ? <TextField id={`${id}-user`} label={t("serverRouting.outbounds.username")} hint={t("serverRouting.outbounds.usernameHint")} value={form.username} onChange={(v) => set({ username: v })} error={err("username")} max={128} /> : null}
      {form.type === "shadowsocks" ? (
        <Field label={t("serverRouting.outbounds.cipher")} htmlFor={`${id}-cipher`} error={err("cipher")}>
          <Select id={`${id}-cipher`} className="input" value={form.cipher} onChange={(e) => set({ cipher: e.target.value })}>
            {SS_CIPHERS.map((c) => (
              <option key={c} value={c}>
                {c}
              </option>
            ))}
          </Select>
        </Field>
      ) : null}
      <SecretField {...p} />
      {form.type === "http" || form.type === "vless" ? <TLSFields {...p} /> : null}
      {form.type === "vless" ? <VLESSFields {...p} /> : null}
      {takesUDP(form.type) ? <SwitchRow label={t("serverRouting.outbounds.udp")} sub={t("serverRouting.outbounds.udpHint")} checked={form.udp} onChange={(v) => set({ udp: v })} /> : null}
    </>
  );
}

function useSaveOutbound(saved: Outbound | undefined, done: () => void, setErrors: (e: Errors) => void) {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: (form: OutboundForm) => (saved ? routingActions.updateOutbound({ id: saved.id, body: outboundBody(form) }) : routingActions.createOutbound(outboundBody(form))),
    onSuccess: (o) => {
      toast.ok(t("serverRouting.outbounds.saved", { name: o.name }));
      done();
    },
    onError: (e) => onFormError(e, toast, setErrors),
    onSettled: () => void qc.invalidateQueries({ queryKey: qk.routing }),
  });
}

export function OutboundDrawer({ editing, onClose }: { editing: Outbound | "new" | null; onClose: () => void }) {
  const id = useId();
  const saved = editing && editing !== "new" ? editing : undefined;
  const { form, setForm, errors, setErrors } = useDrawerForm(openedOf(editing), () => outboundForm(saved));
  const save = useSaveOutbound(saved, onClose, setErrors);
  const set: Patch = (p) => setForm((f) => ({ ...f, ...p }));
  const ready = outboundReady(form, saved);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (ready) save.mutate(form);
  };
  return (
    <Drawer
      open={editing !== null}
      onOpenChange={(v) => !v && onClose()}
      title={saved ? saved.name : t("serverRouting.outbounds.newTitle")}
      meta={saved ? `EXT-${saved.id}` : t("serverRouting.outbounds.newMeta")}
      footer={
        <DrawerFooter form={id} onCancel={onClose} loading={save.isPending} disabled={!ready}>
          {t("common.save")}
        </DrawerFooter>
      }
    >
      <form id={id} onSubmit={submit} className="pt-5" noValidate>
        <Refusals list={looseErrors(errors, FIELDS)} />
        <TextField id={`${id}-name`} label={t("serverRouting.outbounds.name")} value={form.name} onChange={(v) => set({ name: v })} error={errors.name} mono={false} max={64} />
        <Field label={t("serverRouting.outbounds.typeLabel")} error={errors.type}>
          <Segmented<ExtType> label={t("serverRouting.outbounds.typeLabel")} value={form.type} onChange={(v) => set({ type: v, security: v === "http" && form.security === "reality" ? "tls" : form.security })} options={EXT_TYPES.map((v) => ({ value: v, label: t(`serverRouting.outbounds.type.${v}`) }))} />
        </Field>
        <AddressFields id={id} form={form} set={set} errors={errors} />
        <TypeFields id={id} form={form} set={set} errors={errors} saved={saved} />
        <SwitchRow label={t("serverRouting.outbounds.on")} sub={t("serverRouting.outbounds.onHint")} checked={form.enabled} onChange={(v) => set({ enabled: v })} />
        <Field label={t("serverRouting.outbounds.note")} htmlFor={`${id}-note`} error={errors.note}>
          <textarea id={`${id}-note`} className="input min-h-[64px] py-2" value={form.note} maxLength={500} onChange={(e) => set({ note: e.target.value })} aria-invalid={!!errors.note} />
        </Field>
      </form>
    </Drawer>
  );
}
