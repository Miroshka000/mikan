import { useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { Plus, Trash2 } from "lucide-react";
import { useState, type Dispatch, type KeyboardEvent, type SetStateAction } from "react";
import { api, errorText, unwrap, type Inbound, type Schemas } from "../../../api/client";
import { qk } from "../../../api/hooks";
import { FingerprintSelect } from "../../../components/fingerprint-select";
import { Confirm } from "../../../components/overlay";
import { Refusals } from "../../../components/refusals";
import { Select } from "../../../components/select";
import { SwitchRow } from "../../../components/switch";
import { useToast } from "../../../components/toast";
import { Button, Field } from "../../../components/ui";
import { t } from "../../../i18n";
import { fingerprintLabel } from "../../../lib/fingerprints";
import { formErrors, looseErrors, onFormError } from "../../../lib/fields";
import { TITLE_VARS, unknownVars } from "../../../lib/title-vars";
import { typedPort } from "../../../lib/validate";
import { hostGroupsBody, HostGroupsField, type HostGroups } from "./host-groups";
import { HostSectionField, sectionGone, unpicked } from "./host-section";

type Host = Schemas["HostView"];

/**
 * A host's own fields as its inputs hold them: those no template holds, the default host's too.
 * section is the section the admin picked here; none picked, the field shows the host's as the
 * list has it and the save leaves it alone, so a change made in «Порядок в подписке» since the
 * form opened stays.
 */
type OwnForm = HostGroups & {
  name: string;
  addresses: string;
  snis: string;
  alpn: string[];
  ipVersion: string;
  mux: boolean;
  muxProtocol: string;
  muxPadding: boolean;
  cdn: boolean;
  fragment: string;
  states: string[];
  trial: string;
  section?: number;
};

/** A host as its inputs hold it; id 0 is one not saved yet. */
type HostForm = OwnForm & { id: number; address: string; port: string; sni: string; host: string; fingerprint: string };

const formOf = (h: Host): HostForm => ({
  id: h.id,
  address: h.address,
  port: h.port ? String(h.port) : "",
  sni: h.sni,
  host: h.host,
  fingerprint: h.fingerprint,
  name: h.name,
  addresses: h.addresses.join("\n"),
  snis: h.snis.join("\n"),
  alpn: h.alpn,
  ipVersion: h.ip_version,
  mux: h.mux.enabled,
  muxProtocol: h.mux.protocol,
  muxPadding: h.mux.padding,
  cdn: h.cdn,
  fragment: h.fragment,
  states: h.states,
  trial: h.trial,
  groupMode: h.group_mode,
  groups: h.groups,
});
const emptyForm: HostForm = {
  id: 0,
  address: "",
  port: "",
  sni: "",
  host: "",
  fingerprint: "",
  name: "",
  addresses: "",
  snis: "",
  alpn: [],
  ipVersion: "",
  mux: false,
  muxProtocol: "",
  muxPadding: false,
  cdn: false,
  fragment: "",
  states: [],
  trial: "",
  groupMode: "",
  groups: [],
};

const IP_VERSIONS = ["ipv4", "ipv6", "ipv4-prefer", "ipv6-prefer"] as const;
const MUX_PROTOCOLS = ["smux", "yamux", "h2mux"];
/** How clients split the TLS ClientHello: into records at once, or each record in a TCP packet of its own. */
const FRAGMENTS = ["record", "tcp", "off"] as const;
/** The states of the subscriptions a host may be shown to; an expiring one is active. */
const HOST_STATES = ["active", "limited", "expired", "disabled"] as const;
const HOST_TRIALS = ["only", "never"] as const;

type OwnFieldsCan = { sni: boolean; alpn: boolean; alpnValues: string[]; mux: boolean; cdn: boolean; fragment: boolean };

/** Which own fields the inbound's protocol can use; the panel refuses the others with a reason. */
function ownFieldsOf(inbound: Inbound): OwnFieldsCan {
  return {
    sni: inbound.client_sni,
    // TLS on the node's certificate, or QUIC: a REALITY client speaks the target site's TLS.
    alpn: inbound.host_alpn.length > 0,
    // The panel's word: over QUIC the listener's own ALPN, over TCP h2 and HTTP/1.1.
    alpnValues: inbound.host_alpn,
    // sing-mux on VLESS, Trojan and Shadowsocks; XHTTP multiplexes its own requests.
    mux: ["vless", "trojan", "shadowsocks"].includes(inbound.type) && !inbound.xhttp,
    cdn: inbound.cdn_possible,
    // The panel's word: TLS on the node's certificate; REALITY's hello carries another site's name.
    fragment: inbound.host_fragment,
  };
}

/** The keys of the refusals the own fields show under them; mux covers its protocol too. */
function ownErrorPaths(can: OwnFieldsCan): string[] {
  const optional = [can.sni && "snis", can.alpn && "alpn", can.mux && "mux", can.cdn && "cdn", can.fragment && "fragment"].filter((p): p is string => !!p);
  return ["name", "addresses", "ip_version", "states", "trial", "group_mode", "groups", "section_id", ...optional];
}

/** The inputs Enter sends a form from: the ones typed in, not a box or a button. */
const NOT_TYPED = new Set(["checkbox", "radio", "button", "submit", "reset", "file", "range", "color"]);

/**
 * Enter in a field of a host's row saves the row. The rows sit inside the protocol's form, which
 * Enter would send instead: the protocol saved or closed, and a new row's draft lost.
 */
function saveOnEnter(save: () => void) {
  return (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key !== "Enter" || e.nativeEvent.isComposing) return;
    if (!(e.target instanceof HTMLInputElement) || NOT_TYPED.has(e.target.type)) return;
    e.preventDefault();
    save();
  };
}

/** The values of a list, one per line (or comma), as the API takes them. */
const lines = (s: string) => s.split(/[\s,]+/).filter(Boolean);

/** The own fields of a form as the API takes them. */
function ownBody(f: OwnForm, can: OwnFieldsCan): Pick<Schemas["HostInput"], "name" | "addresses" | "snis" | "alpn" | "ip_version" | "mux" | "cdn" | "fragment" | "states" | "trial" | "group_mode" | "groups" | "section_id"> {
  return {
    ...hostGroupsBody(f),
    ...(f.section === undefined ? {} : { section_id: f.section }),
    name: f.name.trim(),
    addresses: lines(f.addresses),
    snis: can.sni ? lines(f.snis) : [],
    // In the order the admin ticked them: the first is what clients prefer.
    alpn: can.alpn ? f.alpn.filter((a) => can.alpnValues.includes(a)) : [],
    ip_version: f.ipVersion,
    mux: can.mux && f.mux ? { enabled: true, protocol: f.muxProtocol, padding: f.muxPadding } : { enabled: false, protocol: "", padding: false },
    cdn: can.cdn && f.cdn,
    fragment: can.fragment ? f.fragment : "",
    states: HOST_STATES.filter((st) => f.states.includes(st)),
    trial: f.trial,
  };
}

const hostsKey = (id: number) => [...qk.inbounds, id, "hosts"] as const;

/** A saved address in its protocol's list at once, as the panel answered: the fields that read the list show it. */
function showSaved(qc: QueryClient, inbound: number, saved: Host) {
  qc.setQueryData<Host[]>(hostsKey(inbound), (list) => list?.map((h) => (h.id === saved.id ? saved : h)));
}

/** How a form of an address saves it (send), and what its row does once saved. */
type OwnSave<T extends OwnForm> = {
  send: (body: Schemas["HostInput"]) => Promise<Host>;
  setF: Dispatch<SetStateAction<T>>;
  setErrors: (errors: Record<string, string>) => void;
  saved: () => void;
};

/**
 * The save of a form of an address of inbound. Saved, the list shows the panel's answer at once
 * and the section picked goes (unpicked); refused, the refusal is said under the fields, and one
 * over a section deleted elsewhere lets the pick go too (sectionGone).
 */
function useOwnSave<T extends OwnForm>(inbound: number, { send, setF, setErrors, saved }: OwnSave<T>) {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: send,
    onSuccess: (host, body) => {
      toast.ok(t("inbounds.hosts.saved"));
      showSaved(qc, inbound, host);
      setF(unpicked(body.section_id));
      saved();
    },
    onError: (e, body) => {
      onFormError(e, toast, (fields) => setErrors(formErrors(fields)));
      if (sectionGone(qc, e)) setF(unpicked(body.section_id));
    },
  });
}

/**
 * The hosts of an inbound: the places its clients reach it at. The default one is the
 * inbound's own address for clients (the proxy block above), shown here and changed there;
 * each other one is one more server in the subscriptions, in their order.
 */
export function HostsSettings({ inbound, defaultFingerprint }: { inbound: Inbound; defaultFingerprint: string }) {
  const hosts = useQuery({
    queryKey: hostsKey(inbound.id),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/inbounds/{id}/hosts", { params: { path: { id: inbound.id } }, signal })),
  });
  const [adding, setAdding] = useState(false);
  const list = hosts.data ?? [];
  const def = list.find((h) => h.default);
  return (
    <div className="space-y-4">
      <p className="text-xs text-[var(--ink-500)]" role="note">
        {t("inbounds.hosts.note")}
      </p>
      {def ? <DefaultHostRow key={def.id} inbound={inbound} host={def} /> : null}
      {list
        .filter((h) => !h.default)
        .map((h) => (
          <HostRow key={h.id} inbound={inbound} initial={formOf(h)} section={h.section_id} defaultFingerprint={defaultFingerprint} />
        ))}
      {adding ? <HostRow inbound={inbound} initial={emptyForm} section={0} defaultFingerprint={defaultFingerprint} onDone={() => setAdding(false)} /> : null}
      {!adding ? (
        <Button type="button" size="sm" onClick={() => setAdding(true)} disabled={!hosts.data}>
          <Plus size={14} aria-hidden /> {t("inbounds.hosts.add")}
        </Button>
      ) : null}
    </div>
  );
}

/** A host in one line: its address and port, or what clients get without them. */
function describe(h: Host, inbound: Inbound): string {
  const parts = [`${h.address || t("inbounds.hosts.nodeAddress")}:${h.port || inbound.port}`];
  if (h.sni) parts.push(`SNI ${h.sni}`);
  if (h.host) parts.push(`Host ${h.host}`);
  if (h.fingerprint) parts.push(fingerprintLabel(h.fingerprint));
  return parts.join(" · ");
}

/**
 * The default host: its address and the rest are the inbound's own for clients, changed in
 * the proxy block above; its own fields are changed here. A save sends the five others as
 * the list has them now, so that a change made above in the meantime stays.
 */
function DefaultHostRow({ inbound, host }: { inbound: Inbound; host: Host }) {
  const qc = useQueryClient();
  const [f, setF] = useState<OwnForm>(() => formOf(host));
  const [errors, setErrors] = useState<Record<string, string>>({});
  const can = ownFieldsOf(inbound);
  const save = useOwnSave(inbound.id, {
    send: (body) => unwrap(api.PUT("/api/v1/inbounds/{id}/hosts/{host_id}", { params: { path: { id: inbound.id, host_id: host.id } }, body })),
    setF,
    setErrors,
    saved: () => void qc.invalidateQueries({ queryKey: qk.inbounds }),
  });
  const submit = () => save.mutate({ address: host.address, port: host.port, sni: host.sni, host: host.host, fingerprint: host.fingerprint, ...ownBody(f, can) });
  return (
    <div className="space-y-3 rounded-lg border border-[var(--hairline)] p-3" onKeyDown={saveOnEnter(() => !save.isPending && submit())}>
      <div className="text-sm">
        <span className="font-semibold">{t("inbounds.hosts.default")}</span> <span className="mono text-[var(--ink-500)]">{describe(host, inbound)}</span>
        <p className="text-xs text-[var(--ink-500)]">{t("inbounds.hosts.defaultHint")}</p>
      </div>
      <Refusals list={looseErrors(errors, ownErrorPaths(can))} className="" />
      <OwnFields
        uid={`host-${inbound.id}-default`}
        f={f}
        set={(patch) => {
          setF((v) => ({ ...v, ...patch }));
          setErrors({});
        }}
        can={can}
        errors={errors}
        inbound={inbound}
        section={host.section_id}
      />
      <Button type="button" size="sm" variant="primary" loading={save.isPending} onClick={submit}>
        {t("common.save")}
      </Button>
    </div>
  );
}

/** A list of more values of a host, one per line. */
function ChoicesField({ uid, label, hint, value, onChange, error }: { uid: string; label: string; hint: string; value: string; onChange: (v: string) => void; error?: string }) {
  return (
    <Field label={label} htmlFor={uid} hint={hint} error={error}>
      <textarea id={uid} className="input mono" rows={2} value={value} onChange={(e) => onChange(e.target.value)} aria-invalid={!!error} spellCheck={false} autoComplete="off" />
    </Field>
  );
}

/** The inputs of a host's own fields; those the protocol cannot use are not shown. section is the host's as the list has it. */
function OwnFields({
  uid,
  f,
  set,
  can,
  errors,
  inbound,
  section,
}: {
  uid: string;
  f: OwnForm;
  set: (patch: Partial<OwnForm>) => void;
  can: OwnFieldsCan;
  errors: Record<string, string>;
  inbound: Inbound;
  section: number;
}) {
  const unknown = unknownVars(f.name);
  return (
    <>
      <Field
        label={t("inbounds.hosts.name")}
        htmlFor={`${uid}-name`}
        hint={unknown.length ? `${t("inbounds.hosts.nameHint")} ${t("settings.unknownVars", { vars: unknown.join(" ") })}` : t("inbounds.hosts.nameHint")}
        error={errors.name}
      >
        <input
          id={`${uid}-name`}
          className="input"
          value={f.name}
          onChange={(e) => set({ name: e.target.value })}
          placeholder={inbound.sub_name}
          maxLength={48}
          aria-invalid={!!errors.name}
          autoComplete="off"
        />
      </Field>
      <ChoicesField uid={`${uid}-addresses`} label={t("inbounds.hosts.addresses")} hint={t("inbounds.hosts.addressesHint")} value={f.addresses} onChange={(addresses) => set({ addresses })} error={errors.addresses} />
      {can.sni ? <ChoicesField uid={`${uid}-snis`} label={t("inbounds.hosts.snis")} hint={t("inbounds.hosts.snisHint")} value={f.snis} onChange={(snis) => set({ snis })} error={errors.snis} /> : null}
      <div className="-mt-1 flex flex-wrap items-center gap-2" role="group" aria-label={t("settings.titleVars")}>
        <span className="text-xs text-[var(--ink-500)]">{t("settings.titleVars")}</span>
        {TITLE_VARS.map((v) => (
          <button key={v} type="button" className="chip-btn" title={t(`settings.titleVar.${v}`)} onClick={() => set({ name: (f.name ? f.name.replace(/\s*$/, " ") : "") + `{${v}}` })}>
            <span className="mono">{`{${v}}`}</span>
          </button>
        ))}
      </div>
      <HostSectionField uid={uid} value={f.section ?? section} onChange={(id) => set({ section: id })} error={errors.section_id} />
      {can.alpn ? (
        <Field label={t("inbounds.hosts.alpn")} hint={t("inbounds.hosts.alpnHint")} error={errors.alpn}>
          <div className="flex flex-wrap gap-4">
            {can.alpnValues.map((a) => (
              <label key={a} className="flex items-center gap-2 text-sm">
                <input
                  type="checkbox"
                  className="check shrink-0"
                  checked={f.alpn.includes(a)}
                  onChange={(e) => set({ alpn: e.target.checked ? [...f.alpn, a] : f.alpn.filter((x) => x !== a) })}
                />
                <span className="mono">{a}</span>
              </label>
            ))}
          </div>
        </Field>
      ) : null}
      <Field label={t("inbounds.hosts.ipVersion")} htmlFor={`${uid}-ipv`} error={errors.ip_version}>
        <Select id={`${uid}-ipv`} className="input max-w-[320px]" value={f.ipVersion} onChange={(e) => set({ ipVersion: e.target.value })}>
          <option value="">{t("inbounds.hosts.ipVersionDefault")}</option>
          {IP_VERSIONS.map((v) => (
            <option key={v} value={v}>
              {t(`inbounds.hosts.ipVersions.${v}`)}
            </option>
          ))}
        </Select>
      </Field>
      {can.mux ? (
        <div>
          <SwitchRow label={t("inbounds.hosts.mux")} sub={errors.mux ?? t("inbounds.hosts.muxSub")} warn={!!errors.mux} checked={f.mux} onChange={(mux) => set({ mux })} />
          {f.mux ? (
            <div className="mt-3 space-y-3">
              <Field label={t("inbounds.hosts.muxProtocol")} htmlFor={`${uid}-muxp`} error={errors["mux.protocol"]}>
                <Select id={`${uid}-muxp`} className="input max-w-[320px]" value={f.muxProtocol} onChange={(e) => set({ muxProtocol: e.target.value })}>
                  <option value="">{t("inbounds.hosts.muxProtocolDefault")}</option>
                  {MUX_PROTOCOLS.map((p) => (
                    <option key={p} value={p}>
                      {p}
                    </option>
                  ))}
                </Select>
              </Field>
              <SwitchRow label={t("inbounds.hosts.muxPadding")} sub={t("inbounds.hosts.muxPaddingSub")} checked={f.muxPadding} onChange={(muxPadding) => set({ muxPadding })} />
            </div>
          ) : null}
        </div>
      ) : null}
      {can.cdn ? (
        <SwitchRow label={t("inbounds.hosts.cdn")} sub={errors.cdn ?? t("inbounds.hosts.cdnSub")} warn={!!errors.cdn} checked={f.cdn} onChange={(cdn) => set({ cdn })} />
      ) : null}
      {can.fragment ? (
        <Field label={t("inbounds.hosts.fragment")} htmlFor={`${uid}-fragment`} hint={t("inbounds.hosts.fragmentHint")} error={errors.fragment}>
          <Select id={`${uid}-fragment`} className="input max-w-[320px]" value={f.fragment} onChange={(e) => set({ fragment: e.target.value })}>
            <option value="">{t("inbounds.hosts.fragmentDefault")}</option>
            {FRAGMENTS.map((v) => (
              <option key={v} value={v}>
                {t(`inbounds.hosts.fragments.${v}`)}
              </option>
            ))}
          </Select>
        </Field>
      ) : null}
      <Field label={t("inbounds.hosts.states")} hint={t("inbounds.hosts.statesHint")} error={errors.states}>
        <div className="flex flex-wrap gap-4">
          {HOST_STATES.map((st) => (
            <label key={st} className="flex items-center gap-2 text-sm">
              <input
                type="checkbox"
                className="check shrink-0"
                checked={f.states.includes(st)}
                onChange={(e) => set({ states: e.target.checked ? [...f.states, st] : f.states.filter((x) => x !== st) })}
              />
              <span>{t(`states.${st}`)}</span>
            </label>
          ))}
        </div>
      </Field>
      <Field label={t("inbounds.hosts.trial")} htmlFor={`${uid}-trial`} hint={t("inbounds.hosts.trialHint")} error={errors.trial}>
        <Select id={`${uid}-trial`} className="input max-w-[320px]" value={f.trial} onChange={(e) => set({ trial: e.target.value })}>
          <option value="">{t("inbounds.hosts.trials.all")}</option>
          {HOST_TRIALS.map((v) => (
            <option key={v} value={v}>
              {t(`inbounds.hosts.trials.${v}`)}
            </option>
          ))}
        </Select>
      </Field>
      <HostGroupsField uid={uid} value={f} onChange={({ groupMode, groups }) => set({ groupMode, groups })} errors={errors} />
    </>
  );
}

/** One host other than the default one, saved (initial.id) or new; onDone closes a new one. section is its section as the list has it. */
function HostRow({ inbound, initial, section, defaultFingerprint, onDone }: { inbound: Inbound; initial: HostForm; section: number; defaultFingerprint: string; onDone?: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [f, setF] = useState(initial);
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [fpOK, setFpOK] = useState(true);
  const [confirming, setConfirming] = useState(false);
  const set = (patch: Partial<HostForm>) => {
    setF((v) => ({ ...v, ...patch }));
    setErrors({});
  };
  const uid = `host-${inbound.id}-${initial.id || "new"}`;
  const done = () => {
    void qc.invalidateQueries({ queryKey: hostsKey(inbound.id) });
    // The order of the servers lists the address in its section, and the page editor's preview by it.
    void qc.invalidateQueries({ queryKey: qk.serverOrder });
    onDone?.();
  };
  const save = useOwnSave(inbound.id, {
    send: (body) =>
      f.id
        ? unwrap(api.PUT("/api/v1/inbounds/{id}/hosts/{host_id}", { params: { path: { id: inbound.id, host_id: f.id } }, body }))
        : unwrap(api.POST("/api/v1/inbounds/{id}/hosts", { params: { path: { id: inbound.id } }, body })),
    setF,
    setErrors,
    saved: done,
  });
  const remove = useMutation({
    mutationFn: () => unwrap(api.DELETE("/api/v1/inbounds/{id}/hosts/{host_id}", { params: { path: { id: inbound.id, host_id: f.id } } })),
    onSuccess: () => {
      setConfirming(false);
      toast.ok(t("inbounds.hosts.deleted"));
      done();
    },
    // A refusal of the delete is not of a field of the row: a toast says it.
    onError: (e) => toast.error(errorText(e)),
  });
  const can = ownFieldsOf(inbound);
  // The address fields of the row, and its own fields.
  const shown = ["address", "port", ...(inbound.client_sni ? ["sni"] : []), ...(inbound.client_host ? ["host"] : []), ...(inbound.fingerprint !== undefined ? ["fingerprint"] : []), ...ownErrorPaths(can)];
  const submit = () => {
    const port = typedPort(f.port, 0);
    if (port === null) {
      setErrors({ port: t("errors.api.config_client_port") });
      return;
    }
    save.mutate({
      address: f.address.trim(),
      port,
      sni: inbound.client_sni ? f.sni.trim() : "",
      host: inbound.client_host ? f.host.trim() : "",
      fingerprint: inbound.fingerprint !== undefined ? f.fingerprint.trim() : "",
      ...ownBody(f, can),
    });
  };
  return (
    <div className="space-y-3 rounded-lg border border-[var(--hairline)] p-3" onKeyDown={saveOnEnter(() => fpOK && !save.isPending && submit())}>
      <Refusals list={looseErrors(errors, shown)} className="" />
      <div className="grid gap-3 sm:grid-cols-[1fr_120px]">
        <Field label={t("inbounds.clientServer")} htmlFor={`${uid}-address`} error={errors.address}>
          <input
            id={`${uid}-address`}
            className="input mono"
            value={f.address}
            onChange={(e) => set({ address: e.target.value })}
            placeholder={t("inbounds.clientServerDefault")}
            aria-invalid={!!errors.address}
            spellCheck={false}
            autoComplete="off"
          />
        </Field>
        <Field label={t("inbounds.clientPort")} htmlFor={`${uid}-port`} error={errors.port}>
          <input
            id={`${uid}-port`}
            className="input mono"
            inputMode="numeric"
            value={f.port}
            onChange={(e) => set({ port: e.target.value })}
            placeholder={inbound.port}
            aria-invalid={!!errors.port}
            autoComplete="off"
          />
        </Field>
      </div>
      {inbound.client_sni ? (
        <Field label={t("inbounds.clientSni")} htmlFor={`${uid}-sni`} error={errors.sni}>
          <input
            id={`${uid}-sni`}
            className="input mono"
            value={f.sni}
            onChange={(e) => set({ sni: e.target.value })}
            placeholder={t("inbounds.clientSniDefault")}
            aria-invalid={!!errors.sni}
            spellCheck={false}
            autoComplete="off"
          />
        </Field>
      ) : null}
      {inbound.client_host ? (
        <Field label={t("inbounds.hosts.host")} htmlFor={`${uid}-host`} error={errors.host}>
          <input
            id={`${uid}-host`}
            className="input mono"
            value={f.host}
            onChange={(e) => set({ host: e.target.value })}
            placeholder={t("inbounds.hosts.hostDefault")}
            aria-invalid={!!errors.host}
            spellCheck={false}
            autoComplete="off"
          />
        </Field>
      ) : null}
      {inbound.fingerprint !== undefined ? (
        <Field label={t("inbounds.fingerprint")} htmlFor={`${uid}-fp`} error={errors.fingerprint}>
          <FingerprintSelect
            id={`${uid}-fp`}
            value={f.fingerprint}
            onChange={(fingerprint) => set({ fingerprint })}
            defaultLabel={t("inbounds.fingerprintDefault", { fp: fingerprintLabel(defaultFingerprint) })}
            invalid={!!errors.fingerprint}
            onValid={setFpOK}
          />
        </Field>
      ) : null}
      <OwnFields uid={uid} f={f} set={set} can={can} errors={errors} inbound={inbound} section={section} />
      <div className="flex flex-wrap gap-2">
        <Button type="button" size="sm" variant="primary" loading={save.isPending} disabled={!fpOK} onClick={submit}>
          {t("common.save")}
        </Button>
        {f.id ? (
          <Button type="button" size="sm" variant="danger" onClick={() => setConfirming(true)}>
            <Trash2 size={14} aria-hidden /> {t("common.delete")}
          </Button>
        ) : (
          <Button type="button" size="sm" variant="ghost" onClick={onDone}>
            {t("common.cancel")}
          </Button>
        )}
      </div>
      <Confirm
        open={confirming}
        onOpenChange={setConfirming}
        title={t("inbounds.hosts.deleteTitle", { address: f.address.trim() || t("inbounds.hosts.nodeAddress") })}
        text={t("inbounds.hosts.deleteText")}
        confirm={t("common.delete")}
        danger
        loading={remove.isPending}
        onConfirm={() => remove.mutate()}
      />
    </div>
  );
}
