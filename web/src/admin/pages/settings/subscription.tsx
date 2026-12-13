import { useState, type FormEvent } from "react";
import type { Schemas } from "../../../api/client";
import { useInbounds, useLocalNode, useNodes, usePaymentSettings } from "../../../api/hooks";
import { CardHead, Disclosure, FormActions } from "../../../components/layout";
import { Button, Field, Pill } from "../../../components/ui";
import { Select } from "../../../components/select";
import { SwitchRow } from "../../../components/switch";
import { t } from "../../../i18n";
import { commit, useDraft } from "../../../lib/draft";
import { fieldErrors } from "../../../lib/fields";
import { FingerprintSelect } from "../../../components/fingerprint-select";
import { ReissueRules } from "./reissue-rules";
import { UnbindRulesEditor } from "./unbind-rules";
import { useSaveSettings, type SaveSettings } from "./shared";
import { shopLink, typedSubPort } from "./subscription-model";
import { TITLE_VARS, unknownVars } from "../../../lib/title-vars";
import { ownNode } from "../../../lib/local-node";

// Ports the installer opens in the firewall (443 and the HTTPS pool): a subscription
// port among them needs nothing else on the server. A panel installed alone has only its
// own port and 80 open: there they are the usual ports of HTTPS, opened by hand.
const OPEN_PORTS = [443, 2053, 2083, 2087, 2096, 8443] as const;

// Subscriptions on a port of their own: a usual HTTPS port looks like any site, and the
// admin panel's port stops showing in every link. Links on the old port keep working.
export function SubPortCard({ s }: { s: Schemas["SettingsView"] }) {
  const save = useSaveSettings();
  const inbounds = useInbounds();
  const nodes = useNodes();
  const payments = usePaymentSettings().data;
  const { draft: port, setDraft: setPort } = useDraft(s.sub_port ? String(s.sub_port) : "");
  const error = fieldErrors(save.error).sub_port;
  // A panel installed alone runs no node on its server: nothing of a node holds its ports.
  const localNode = useLocalNode();
  const own = ownNode(nodes.data, localNode)?.id;
  // Who holds a port over TCP on the panel's own server.
  const holder = (p: number) => (inbounds.data ?? []).find((i) => i.node_id === own && i.enabled && i.network === "tcp" && i.port === String(p))?.name;
  const { valid, next } = typedSubPort(port);
  const changed = next !== (s.sub_port ?? 0);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (valid) save.mutate({ sub_port: next });
  };
  return (
    <section className="card glass reveal" style={{ "--i": 1 } as React.CSSProperties}>
      <form onSubmit={submit} noValidate>
        <CardHead title={t("settings.subPort")} sub={t("settings.subPortSub")} aside={s.sub_port ? <Pill tone={s.sub_port_error ? "bad" : "ok"}>{s.sub_port_error ? t("settings.subPortDown") : t("settings.subPortOn", { port: s.sub_port })}</Pill> : null} />
        {s.sub_port_error ? (
          <div className="banner err mb-4" role="alert">
            {t("settings.subPortBusy", { port: s.sub_port, panel: s.panel_port })}
          </div>
        ) : null}
        {s.sub_base_url ? <SubLinks s={s} payments={payments} /> : null}
        <Field label={t("settings.subPortField")} htmlFor="s-sub-port" hint={t("settings.subPortHint", { panel: s.panel_port })} error={error ?? (valid ? undefined : t("settings.subPortInvalid"))}>
          <input
            id="s-sub-port"
            className="input mono max-w-[140px]"
            inputMode="numeric"
            value={port}
            onChange={(e) => setPort(e.target.value.replace(/[^0-9]/g, ""))}
            placeholder={String(s.panel_port)}
            aria-invalid={!!error || !valid}
          />
        </Field>
        <QuickPorts panelPort={s.panel_port} port={port} setPort={setPort} holder={holder} withNode={!!localNode} />
        <p className="text-xs text-[var(--ink-500)]">{t(localNode ? "settings.subPortNote" : "settings.subPortNoteAlone")}</p>
        <SubPortActions s={s} save={save} next={next} disabled={!changed || !valid} />
      </form>
    </section>
  );
}

/** The ports of OPEN_PORTS, a tap each; one the panel or a protocol of its own node holds cannot be picked. */
function QuickPorts({ panelPort, port, setPort, holder, withNode }: { panelPort: number; port: string; setPort: (port: string) => void; holder: (p: number) => string | undefined; withNode: boolean }) {
  return (
    <div className="mb-4 flex flex-wrap gap-2" role="group" aria-label={t(withNode ? "settings.subPortQuick" : "settings.subPortQuickAlone")}>
      {OPEN_PORTS.map((p) => {
        const who = p === panelPort ? t("settings.subPortPanel") : holder(p);
        return (
          <button
            key={p}
            type="button"
            className="chip"
            aria-pressed={port === String(p)}
            disabled={!!who}
            title={p === panelPort ? t("errors.api.sub_port_panel") : who ? t("settings.subPortHeld", { name: who }) : undefined}
            onClick={() => setPort(String(p))}
          >
            <span className="mono">{p}</span>
            {who ? <span className="text-[var(--ink-400)]"> · {who}</span> : null}
          </button>
        );
      })}
    </div>
  );
}

/** Where the links lead now, their secret path hidden, and the shop at the same address. */
function SubLinks({ s, payments }: { s: Schemas["SettingsView"]; payments: ReturnType<typeof usePaymentSettings>["data"] }) {
  const shopURL = shopLink(payments, s.sub_base_url);
  return (
    <div className="panel-soft mb-4 p-3">
      <div className="text-xs text-[var(--ink-500)]">{t("settings.subPortLinks")}</div>
      <div className="mono truncate text-[13px]">{s.sub_base_url.replace(/[^/]+\/$/, "…")}</div>
      {shopURL ? <a href={shopURL} className="mt-2 inline-block text-sm underline" target="_blank" rel="noopener noreferrer">{t("settings.webShop")}</a> : null}
    </div>
  );
}

/** The save of the port typed, and the way back to the panel's port for the links. */
function SubPortActions({ s, save, next, disabled }: { s: Schemas["SettingsView"]; save: SaveSettings; next: number; disabled: boolean }) {
  return (
    <FormActions saving={save.isPending && save.variables?.sub_port === next} disabled={disabled}>
      {s.sub_port ? (
        <Button variant="ghost" loading={save.isPending && save.variables?.sub_port === 0} onClick={() => save.mutate({ sub_port: 0 })}>
          {t("settings.subPortOff", { port: s.panel_port })}
        </Button>
      ) : null}
    </FormActions>
  );
}

// A card's form as the settings hold it. A save puts the draft back to what the server
// keeps (the text trimmed): else the typed spaces would leave the card unsaved after it.
const profileForm = (s: Schemas["SettingsView"]) => ({ sub_group_main: s.sub_group_main, sub_group_auto: s.sub_group_auto, client_fingerprint: s.client_fingerprint });
const appsForm = (s: Schemas["SettingsView"]) => ({ sub_title: s.sub_title, sub_announce: s.sub_announce, sub_announce_url: s.sub_announce_url, brand_accent: s.brand_accent, brand_logo_url: s.brand_logo_url });

export function SubscriptionCard({ s }: { s: Schemas["SettingsView"] }) {
  const save = useSaveSettings();
  const inbounds = useInbounds();
  const { draft: form, setDraft: setForm, dirty, reset } = useDraft(profileForm(s));
  const [fpOk, setFpOk] = useState(true);
  const errors = fieldErrors(save.error);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    save.mutate({ sub_group_main: form.sub_group_main.trim(), sub_group_auto: form.sub_group_auto.trim(), client_fingerprint: form.client_fingerprint }, { onSuccess: (v) => setForm(commit(profileForm(v), form)) });
  };
  const set = (k: keyof typeof form) => (e: React.ChangeEvent<HTMLInputElement>) => setForm((f) => ({ ...f, [k]: e.target.value }));
  const proxies = (inbounds.data ?? []).filter((i) => i.enabled).map((i) => i.sub_name);
  return (
    <section className="card glass reveal" style={{ "--i": 1 } as React.CSSProperties}>
      <form onSubmit={submit} noValidate>
        <CardHead title={t("settings.profile")} sub={t("settings.subscriptionSub")} />
        <div className="grid gap-x-3 sm:grid-cols-2">
          <Field label={t("settings.groupMain")} htmlFor="s-gmain" hint={t("settings.groupMainHint")} error={errors.sub_group_main}>
            <input id="s-gmain" className="input" value={form.sub_group_main} onChange={set("sub_group_main")} maxLength={48} aria-invalid={!!errors.sub_group_main} autoComplete="off" />
          </Field>
          <Field label={t("settings.groupAuto")} htmlFor="s-gauto" hint={t("settings.groupAutoHint")} error={errors.sub_group_auto}>
            <input id="s-gauto" className="input" value={form.sub_group_auto} onChange={set("sub_group_auto")} maxLength={48} aria-invalid={!!errors.sub_group_auto} autoComplete="off" />
          </Field>
        </div>
        <div className="panel-soft mb-4 p-3" aria-label={t("settings.preview")}>
          <div className="mb-2 text-xs text-[var(--ink-500)]">{t("settings.previewHint")}</div>
          <b className="block truncate text-[13px]">{form.sub_group_main || "—"}</b>
          <div className="mt-2 flex flex-wrap gap-2">
            <span className="tag">{form.sub_group_auto || "—"}</span>
            {proxies.map((p) => (
              <span key={p} className="tag">
                {p}
              </span>
            ))}
          </div>
        </div>
        <Disclosure title={t("common.advanced")} open={!!errors.client_fingerprint || !fpOk}>
          <Field label={t("settings.fingerprint")} htmlFor="s-fp" hint={t("settings.fingerprintHint")} error={errors.client_fingerprint}>
            <FingerprintSelect key={s.client_fingerprint} id="s-fp" value={form.client_fingerprint} onChange={(v) => setForm((f) => ({ ...f, client_fingerprint: v }))} invalid={!!errors.client_fingerprint} onValid={setFpOk} />
          </Field>
        </Disclosure>
        <FormActions dirty={dirty} saving={save.isPending} onReset={reset} disabled={!dirty || !fpOk || !form.client_fingerprint} />
      </form>
    </section>
  );
}

// A subscription that cannot connect (its term or traffic over, turned off) gets a notice in
// place of its servers: the built-in words by what happened, or the admin's own, an entry of
// the app's list a line (serve.StubLines).
export function InactiveCard({ s }: { s: Schemas["SettingsView"] }) {
  const save = useSaveSettings();
  const { draft: text, setDraft: setText, dirty, reset } = useDraft(s.sub_inactive_text);
  const errors = fieldErrors(save.error);
  const unknown = unknownVars(text);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    save.mutate({ sub_inactive_text: text.trim() }, { onSuccess: (v) => setText(commit(v.sub_inactive_text, text)) });
  };
  return (
    <section className="card glass reveal" style={{ "--i": 2 } as React.CSSProperties}>
      <form onSubmit={submit} noValidate>
        <CardHead title={t("settings.inactive.title")} sub={t("settings.inactive.sub")} />
        <SwitchRow
          label={t("settings.inactive.on")}
          sub={s.sub_inactive_server ? t("settings.inactive.onSub") : t("settings.inactive.offSub")}
          checked={s.sub_inactive_server}
          disabled={save.isPending}
          onChange={(v) => save.mutate({ sub_inactive_server: v })}
        />
        {s.sub_inactive_server ? (
          <>
            <Field
              label={t("settings.inactive.text")}
              htmlFor="s-inactive-text"
              hint={unknown.length ? `${t("settings.inactive.textHint")} ${t("settings.unknownVars", { vars: unknown.join(" ") })}` : t("settings.inactive.textHint")}
              error={errors.sub_inactive_text}
            >
              <textarea id="s-inactive-text" className="input min-h-[72px]" rows={3} value={text} onChange={(e) => setText(e.target.value)} maxLength={400} placeholder={t("settings.inactive.placeholder")} aria-invalid={!!errors.sub_inactive_text} />
            </Field>
            <div className="-mt-1 mb-3 flex flex-wrap items-center gap-2" role="group" aria-label={t("settings.titleVars")}>
              <span className="text-xs text-[var(--ink-500)]">{t("settings.titleVars")}</span>
              {TITLE_VARS.map((v) => (
                <button key={v} type="button" className="chip-btn" title={t(`settings.titleVar.${v}`)} onClick={() => setText((x) => (x ? x.replace(/\s*$/, " ") : "") + `{${v}}`)}>
                  <span className="mono">{`{${v}}`}</span>
                </button>
              ))}
            </div>
            <FormActions dirty={dirty} saving={save.isPending && save.variables?.sub_inactive_text !== undefined} onReset={reset} />
          </>
        ) : null}
      </form>
    </section>
  );
}

// Explicit local-only encryption of the SMProxy import button; ordinary links stay default.
export function SMProxyCard({ s }: { s: Schemas["SettingsView"] }) {
  const save = useSaveSettings();
  return (
    <section className="card glass reveal">
      <CardHead title="SMProxy" sub={t("settings.smproxyCryptHint")} />
      <Field label={t("settings.smproxyCrypt")} error={fieldErrors(save.error).smproxy_crypt}>
        <Select aria-label={t("settings.smproxyCrypt")} value={s.smproxy_crypt} disabled={save.isPending} onChange={(e) => save.mutate({ smproxy_crypt: e.target.value as "off" | "crypt2" })}><option value="off">{t("settings.smproxyPlain")}</option><option value="crypt2">crypt2</option></Select>
      </Field>
    </section>
  );
}

// App announcements and operator branding, independent of encrypted import links.
export function AppsCard({ s }: { s: Schemas["SettingsView"] }) {
  const save = useSaveSettings();
  const { draft: form, setDraft: setForm, dirty, reset } = useDraft(appsForm(s));
  const errors = fieldErrors(save.error);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    save.mutate(
      { sub_title: form.sub_title.trim(), sub_announce: form.sub_announce.trim(), sub_announce_url: form.sub_announce_url.trim(), brand_accent: form.brand_accent.trim(), brand_logo_url: form.brand_logo_url.trim() },
      { onSuccess: (v) => setForm(commit(appsForm(v), form)) },
    );
  };
  const set = (k: keyof typeof form) => (e: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) => setForm((f) => ({ ...f, [k]: e.target.value }));
  // A variable chip goes into the field last typed in: the title until the announcement is.
  const [target, setTarget] = useState<"sub_title" | "sub_announce">("sub_title");
  const insert = (v: string) => setForm((f) => ({ ...f, [target]: (f[target] ? f[target].replace(/\s*$/, " ") : "") + `{${v}}` }));
  const unknownTitle = unknownVars(form.sub_title);
  const unknownAnnounce = unknownVars(form.sub_announce);
  const withUnknown = (hint: string, unknown: string[]) =>
    unknown.length === 0 ? (
      hint
    ) : (
      <>
        {hint} <span className="font-medium">{t("settings.unknownVars", { vars: unknown.join(" ") })}</span>
      </>
    );
  const accent = /^#[0-9A-Fa-f]{6}$/.test(form.brand_accent.trim()) ? form.brand_accent.trim() : "";
  return (
    <section className="card glass reveal" style={{ "--i": 2 } as React.CSSProperties}>
      <form onSubmit={submit} noValidate>
        <CardHead title={t("settings.apps")} sub={t("settings.appsSub")} />
        <Field label={t("settings.subTitle")} htmlFor="s-sub-title" hint={withUnknown(t("settings.subTitleHint"), unknownTitle)} error={errors.sub_title}>
          <input
            id="s-sub-title"
            className="input"
            value={form.sub_title}
            onChange={set("sub_title")}
            onFocus={() => setTarget("sub_title")}
            maxLength={200}
            placeholder={s.brand || "{brand}"}
            aria-invalid={!!errors.sub_title}
          />
        </Field>
        <Field label={t("settings.announce")} htmlFor="s-announce" hint={withUnknown(t("settings.announceHint"), unknownAnnounce)} error={errors.sub_announce}>
          <textarea
            id="s-announce"
            className="input py-2"
            rows={3}
            value={form.sub_announce}
            onChange={set("sub_announce")}
            onFocus={() => setTarget("sub_announce")}
            maxLength={1000}
            aria-invalid={!!errors.sub_announce}
          />
        </Field>
        <div className="-mt-1 mb-3 flex flex-wrap items-center gap-2" role="group" aria-label={t("settings.titleVars")}>
          <span className="text-xs text-[var(--ink-500)]">{t("settings.titleVars")}</span>
          {TITLE_VARS.map((v) => (
            <button key={v} type="button" className="chip-btn" title={t(`settings.titleVar.${v}`)} onClick={() => insert(v)}>
              <span className="mono">{`{${v}}`}</span>
            </button>
          ))}
        </div>
        <Field label={t("settings.announceUrl")} htmlFor="s-announce-url" hint={t("settings.announceUrlHint")} error={errors.sub_announce_url}>
          <input id="s-announce-url" className="input" value={form.sub_announce_url} onChange={set("sub_announce_url")} placeholder="https://t.me/your_channel" aria-invalid={!!errors.sub_announce_url} />
        </Field>
        <SwitchRow className="border-t border-[var(--hairline)]" label={t("settings.appBranding")} sub={t("settings.appBrandingSub")} checked={s.app_branding} disabled={save.isPending} onChange={(v) => save.mutate({ app_branding: v })} />
        {s.app_branding ? (
          <div className="grid gap-x-3 sm:grid-cols-[160px_1fr]">
            <Field label={t("settings.brandAccent")} htmlFor="s-accent" hint={t("settings.brandAccentHint")} error={errors.brand_accent}>
              <div className="flex items-center gap-2">
                <span className="h-9 w-9 shrink-0 rounded-lg border border-[var(--hairline)]" style={{ background: accent || "transparent" }} aria-hidden />
                <input id="s-accent" className="input mono" value={form.brand_accent} onChange={set("brand_accent")} maxLength={7} placeholder="#F07A2E" autoComplete="off" aria-invalid={!!errors.brand_accent} />
              </div>
            </Field>
            <Field label={t("settings.brandLogo")} htmlFor="s-logo" hint={t("settings.brandLogoHint")} error={errors.brand_logo_url}>
              <input id="s-logo" className="input" value={form.brand_logo_url} onChange={set("brand_logo_url")} placeholder="https://example.com/logo-256.png" aria-invalid={!!errors.brand_logo_url} />
            </Field>
          </div>
        ) : null}
        <FormActions dirty={dirty} saving={save.isPending && save.variables?.app_branding === undefined} onReset={reset} />
      </form>
    </section>
  );
}

export function DevicesCard({ s }: { s: Schemas["SettingsView"] }) {
  const save = useSaveSettings();
  return (
    <section className="card glass reveal" style={{ "--i": 4 } as React.CSSProperties}>
      <CardHead title={t("settings.devices")} sub={t("settings.devicesSub")} />
      <ul className="row-list">
        <li>
          <SwitchRow label={t("settings.binding")} sub={t("settings.bindingSub")} checked={s.device_binding} disabled={save.isPending} onChange={(v) => save.mutate({ device_binding: v })} />
        </li>
        <li>
          <SwitchRow label={t("settings.requireHwid")} sub={t("settings.requireHwidSub")} checked={s.device_require_hwid} disabled={save.isPending || !s.device_binding} onChange={(v) => save.mutate({ device_require_hwid: v })} />
        </li>
      </ul>
      {s.device_binding ? <UnbindRules s={s} /> : null}
      <ReissueRules s={s} />
      <p className="mt-3 text-xs text-[var(--ink-500)]">{t("settings.devicesNote")}</p>
    </section>
  );
}

/** How subscribers unbind devices themselves, for every subscription without a group's own rules. */
function UnbindRules({ s }: { s: Schemas["SettingsView"] }) {
  const save = useSaveSettings();
  const r = s.device_unbind;
  return (
    <div className="mt-4 border-t border-[var(--line)] pt-4">
      <h3 className="text-[14px] font-medium">{t("settings.unbindTitle")}</h3>
      <p className="mt-1 mb-3 text-xs text-[var(--ink-500)]">{t("settings.unbindSub")}</p>
      <UnbindRulesEditor value={r} busy={save.isPending} onChange={(patch, done) => save.mutate({ device_unbind: { ...r, ...patch } }, { onSuccess: done })} />
    </div>
  );
}

// The apps that run whole xray configs (Happ, INCY) get the panel's routing, DNS and
// automatic choice as xray configs, one per automatic group and per server; off, they get
// links as the other xray apps do.
export function XrayJSONCard({ s }: { s: Schemas["SettingsView"] }) {
  const save = useSaveSettings();
  return (
    <section className="card glass reveal" style={{ "--i": 2 } as React.CSSProperties}>
      <CardHead title={t("settings.xrayJson.title")} sub={t("settings.xrayJson.sub")} />
      <SwitchRow
        label={t("settings.xrayJson.on")}
        sub={s.sub_xray_json ? t("settings.xrayJson.onSub") : t("settings.xrayJson.offSub")}
        checked={s.sub_xray_json}
        disabled={save.isPending}
        onChange={(v) => save.mutate({ sub_xray_json: v })}
      />
    </section>
  );
}

const paymentForm = (s: Schemas["SettingsView"]) => ({
  ...s.sub_payment_access,
  domains: s.sub_payment_access.domains.join("\n"),
});

export function PaymentAccessCard({ s }: { s: Schemas["SettingsView"] }) {
  const save = useSaveSettings();
  const nodes = useNodes();
  const inbounds = useInbounds();
  const { draft, setDraft, dirty, reset } = useDraft(paymentForm(s));
  const choices = (inbounds.data ?? []).filter((i) => i.enabled && i.type === "vless" && i.pool_id == null);
  const errors = fieldErrors(save.error);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    const submitted = draft;
    const value = submitted.inbound_id === 0
      ? { ...s.sub_payment_access, inbound_id: 0 }
      : { ...submitted, domains: submitted.domains.split("\n").map((host) => host.trim()).filter(Boolean) };
    save.mutate({ sub_payment_access: value }, {
      onSuccess: (v) => setDraft(commit(paymentForm(v), submitted)),
    });
  };
  const fields = [
    { key: "days", label: t("settings.paymentAccess.days"), max: 14 },
    { key: "traffic_mib", label: t("settings.paymentAccess.traffic"), max: 200 },
    { key: "speed_mbps", label: t("settings.paymentAccess.speed"), max: 5 },
  ] as const;
  return (
    <section className="card glass reveal">
      <form onSubmit={submit}>
        <CardHead title={t("settings.paymentAccess.title")} sub={t("settings.paymentAccess.sub")} />
        <Field label={t("settings.paymentAccess.inbound")} htmlFor="s-payment-inbound" error={errors.inbound_id ?? errors.sub_payment_access}>
          <Select id="s-payment-inbound" className="input" value={draft.inbound_id} onChange={(e) => setDraft({ ...draft, inbound_id: Number(e.target.value) })}>
            <option value={0}>{t("settings.paymentAccess.off")}</option>
            {draft.inbound_id > 0 && !choices.some((i) => i.id === draft.inbound_id) ? <option value={draft.inbound_id}>#{draft.inbound_id}</option> : null}
            {choices.map((i) => <option key={i.id} value={i.id}>{nodes.data?.find((n) => n.id === i.node_id)?.name ?? i.node_id} · {i.name}</option>)}
          </Select>
        </Field>
        {draft.inbound_id > 0 ? (
          <>
            <div className="grid gap-x-3 sm:grid-cols-3">
              {fields.map(({ key, label, max }) => (
                <Field key={key} label={label} htmlFor={`s-payment-${key}`}>
                  <input id={`s-payment-${key}`} className="input" type="number" min={1} max={max} required
                    value={draft[key] || ""} onChange={(e) => setDraft({ ...draft, [key]: Number(e.target.value) })} />
                </Field>
              ))}
            </div>
            <Field label={t("settings.paymentAccess.domains")} htmlFor="s-payment-domains" hint={t("settings.paymentAccess.domainsHint")}>
              <textarea id="s-payment-domains" className="input mono" rows={3} value={draft.domains} onChange={(e) => setDraft({ ...draft, domains: e.target.value })} />
            </Field>
          </>
        ) : null}
        <FormActions dirty={dirty} saving={save.isPending} onReset={reset} disabled={!dirty} />
      </form>
    </section>
  );
}
