import { useMutation, useQueryClient } from "@tanstack/react-query";
import clsx from "clsx";
import { ChevronDown, RefreshCw } from "lucide-react";
import { useId, useLayoutEffect, useRef, useState, type FormEvent } from "react";
import { api, errorText, unwrap, type NodeMode, type Schemas } from "../../../api/client";
import { qk, useLocalNode, useNodes, useUpdates } from "../../../api/hooks";
import { Confirm } from "../../../components/overlay";
import { Refusals } from "../../../components/refusals";
import { QueryBoundary, StaleNotice } from "../../../components/query";
import { useToast } from "../../../components/toast";
import { CardHead, Disclosure, FormActions } from "../../../components/layout";
import { Button, Field, Pill, Skeleton } from "../../../components/ui";
import { SwitchRow } from "../../../components/switch";
import { getLocale, LOCALES, t } from "../../../i18n";
import { commit, useDraft } from "../../../lib/draft";
import { fieldErrors, looseErrors } from "../../../lib/fields";
import { inlineMarkdown } from "../../../lib/inline-md";
import { ago, utcHourLabel } from "../../../lib/format";
import { ownNode } from "../../../lib/local-node";
import { useSaveSettings } from "./shared";
import { certRefusal } from "./cert-refusal";
import { CertRefusalNote, FormerDomains } from "./former-domains";
import { Select } from "../../../components/select";
import { lastRunText, lastRunWarning, releasePill, updateWait } from "./general-model";

const serviceForm = (s: Schemas["SettingsView"]) => ({ brand: s.brand, public_host: s.public_host, domain: s.domain, support_url: s.support_url, quiet_hour_utc: s.quiet_hour_utc });

/** The fields the service's card shows its refusals under: another name of the panel's that does not lead to a new address (the subscriptions' or the addons' domain) is said over the card. */
const SERVICE_FIELDS = ["brand", "public_host", "domain", "support_url", "quiet_hour_utc"] as const;

/** The panel's own look at its server's address: a move it made by itself, or one it is about to make. */
function AddressCheck({ c }: { c: Schemas["AddressStatus"] | undefined }) {
  if (!c) return null;
  if (c.moved_at && c.moved_from) {
    return <p className="mb-3 text-xs text-[var(--ink-500)]">{t("settings.addressMoved", { from: c.moved_from, ago: ago(c.moved_at) })}</p>;
  }
  if (!c.reaches && !c.unchecked && c.found) {
    return <p className="banner warn mb-3 text-xs">{t("settings.addressFound", { found: c.found })}</p>;
  }
  return null;
}

/** What the service is called, where it lives and where its people ask for help: the first things to fill in. */
export function ServiceCard({ s }: { s: Schemas["SettingsView"] }) {
  const save = useSaveSettings();
  // Saving another card replaces `s`: what is typed here stays.
  const { draft: form, setDraft: setForm, dirty, reset } = useDraft(serviceForm(s));
  const refusal = certRefusal(save.error, ["domain", "public_host"]);
  const errors = fieldErrors(save.error);
  if (refusal) delete errors[refusal.field];
  const address = form.domain.trim().toLowerCase() !== s.domain.toLowerCase() || form.public_host.trim() !== s.public_host;
  const domainMoves = !!s.domain && form.domain.trim().toLowerCase() !== s.domain.toLowerCase();
  const send = (force: boolean) =>
    // The server trims what it keeps: the draft takes it back, or the card stayed unsaved.
    save.mutate(
      { brand: form.brand, public_host: form.public_host, domain: form.domain, support_url: form.support_url, quiet_hour_utc: form.quiet_hour_utc, ...(force ? { force_domain: true } : {}) },
      { onSuccess: (v) => setForm(commit(serviceForm(v), form)) },
    );
  const submit = (e: FormEvent) => {
    e.preventDefault();
    send(false);
  };
  const set = (k: "brand" | "public_host" | "domain" | "support_url") => (e: React.ChangeEvent<HTMLInputElement>) => setForm((f) => ({ ...f, [k]: e.target.value }));
  return (
    <section className="card glass reveal">
      <form onSubmit={submit} noValidate>
        <CardHead title={t("settings.service")} sub={t("settings.serviceSub")} />
        <Refusals list={looseErrors(errors, SERVICE_FIELDS)} />
        <Field label={t("settings.brand")} htmlFor="s-brand" hint={t("settings.brandHint")} error={errors.brand}>
          <input id="s-brand" className="input" value={form.brand} onChange={set("brand")} maxLength={40} aria-invalid={!!errors.brand} />
        </Field>
        <div className="grid gap-x-3 sm:grid-cols-2">
          <Field label={t("settings.host")} htmlFor="s-host" hint={t("settings.hostHint")} error={errors.public_host}>
            <input id="s-host" className="input mono" value={form.public_host} onChange={set("public_host")} aria-invalid={!!errors.public_host} />
          </Field>
          <Field label={t("settings.domain")} htmlFor="s-domain" hint={t("settings.domainHint")} error={errors.domain}>
            <input id="s-domain" className="input mono" value={form.domain} onChange={set("domain")} placeholder="vpn.example.com" aria-invalid={!!errors.domain} />
          </Field>
        </div>
        <AddressCheck c={s.address_check} />
        {domainMoves ? <p className="banner info mb-3 text-xs">{t("settings.domainChangeNote", { domain: s.domain })}</p> : null}
        {save.isPending && address ? (
          <p className="mb-3 text-xs text-[var(--ink-500)]" role="status">
            {t("settings.certPending")}
          </p>
        ) : null}
        {refusal ? (
          <CertRefusalNote
            r={refusal}
            retrying={save.isPending && !save.variables?.force_domain}
            forcing={save.isPending && !!save.variables?.force_domain}
            onRetry={() => send(false)}
            onForce={() => send(true)}
          />
        ) : null}
        <Field label={t("settings.support")} htmlFor="s-support" hint={t("settings.supportHint")} error={errors.support_url}>
          <input id="s-support" className="input" value={form.support_url} onChange={set("support_url")} placeholder="https://t.me/your_support" aria-invalid={!!errors.support_url} />
        </Field>
        <Disclosure title={t("common.advanced")} open={!!errors.quiet_hour_utc}>
          <Field label={t("settings.quietHour")} htmlFor="s-quiet" hint={t("settings.quietHourHint")} error={errors.quiet_hour_utc}>
            <Select id="s-quiet" className="input max-w-[240px]" value={form.quiet_hour_utc} onChange={(e) => setForm((f) => ({ ...f, quiet_hour_utc: Number(e.target.value) }))}>
              {Array.from({ length: 24 }, (_, h) => (
                <option key={h} value={h}>
                  {utcHourLabel(h)}
                </option>
              ))}
            </Select>
          </Field>
        </Disclosure>
        <FormActions dirty={dirty} saving={save.isPending} onReset={reset} />
      </form>
      <FormerDomains list={s.former_domains} />
    </section>
  );
}

/** What visitors get until they pick a language; the header's switch is this browser's own. */
export function LanguageCard({ s }: { s: Schemas["SettingsView"] }) {
  const save = useSaveSettings();
  const options = [
    { id: "auto", label: t("settings.langAuto") },
    ...LOCALES.map((l) => ({ id: l.id, label: l.label, lang: l.id })),
  ] as const;
  const current = (save.isPending && save.variables.default_lang) || s.default_lang;
  return (
    <section className="card glass reveal" style={{ "--i": 2 } as React.CSSProperties}>
      <CardHead title={t("settings.lang")} sub={t("settings.langSub")} />
      <div className="grid gap-2 sm:grid-cols-3" role="radiogroup" aria-label={t("settings.lang")} aria-busy={save.isPending}>
        {options.map((o) => (
          <button
            key={o.id}
            type="button"
            role="radio"
            aria-checked={current === o.id}
            className="opt"
            lang={"lang" in o ? o.lang : undefined}
            disabled={save.isPending}
            onClick={() => o.id !== s.default_lang && save.mutate({ default_lang: o.id })}
          >
            <span className="font-semibold">{o.label}</span>
          </button>
        ))}
      </div>
      <p className="mt-3 text-xs text-[var(--ink-500)]">{t("settings.langNote")}</p>
    </section>
  );
}

const NODE_MODES: readonly NodeMode[] = ["auto", "manual", "expert"];

/**
 * Default mode for new nodes plus switching the local node between Auto, Manual and Expert;
 * a panel installed alone has the default mode alone.
 */
export function NodeModeCard({ s }: { s: Schemas["SettingsView"] }) {
  const save = useSaveSettings();
  const nodes = useNodes();
  const qc = useQueryClient();
  const toast = useToast();
  const localNode = ownNode(nodes.data, useLocalNode());

  const switchLocal = useMutation({
    mutationFn: (mode: NodeMode) =>
      unwrap(api.PATCH("/api/v1/nodes/{id}", { params: { path: { id: localNode!.id } }, body: { mode } })),
    onSuccess: (_data, mode) => {
      void qc.invalidateQueries({ queryKey: qk.nodes });
      void qc.invalidateQueries({ queryKey: qk.inbounds });
      toast.ok(t("settings.nodeMode.localSaved", { mode: t(`nodes.mode.${mode}`) }));
    },
    onError: (e) => toast.error(errorText(e)),
  });

  const seedDefaults = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/nodes/{id}/defaults", { params: { path: { id: localNode!.id } } })),
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: qk.nodes });
      void qc.invalidateQueries({ queryKey: qk.inbounds });
      toast.ok(t("nodes.defaultsAdded", { count: res.created.length }));
    },
    onError: (e) => toast.error(errorText(e)),
  });

  const currentDefault = (save.isPending && save.variables.default_node_mode) || s.default_node_mode;
  const currentLocal = localNode ? ((switchLocal.isPending && switchLocal.variables) || localNode.mode) : undefined;
  const missingCount = localNode?.missing_defaults?.length ?? 0;

  return (
    <section className="card glass reveal" style={{ "--i": 2 } as React.CSSProperties}>
      <CardHead title={t("settings.nodeMode.title")} sub={t("settings.nodeMode.sub")} />
      <div className="mb-2 text-xs font-semibold text-[var(--ink-500)]">{t("settings.nodeMode.defaultLabel")}</div>
      <div className="grid gap-2 sm:grid-cols-3" role="radiogroup" aria-label={t("settings.nodeMode.defaultLabel")} aria-busy={save.isPending}>
        {NODE_MODES.map((m) => (
          <button
            key={m}
            type="button"
            role="radio"
            aria-checked={currentDefault === m}
            className="opt"
            disabled={save.isPending}
            onClick={() => m !== s.default_node_mode && save.mutate({ default_node_mode: m })}
          >
            <span className="font-semibold">{t(`nodes.mode.${m}`)}</span>
            <span className="mt-1 block text-xs text-[var(--ink-500)]">{t(`nodes.modeHint.${m}`)}</span>
          </button>
        ))}
      </div>
      {localNode ? (
        <div className="mt-5 border-t border-[var(--hairline)] pt-4">
          <div className="mb-2 text-xs font-semibold text-[var(--ink-500)]">{t("settings.nodeMode.localLabel")}</div>
          <div className="grid gap-2 sm:grid-cols-3" role="radiogroup" aria-label={t("settings.nodeMode.localLabel")} aria-busy={switchLocal.isPending}>
            {NODE_MODES.map((m) => (
              <button
                key={m}
                type="button"
                role="radio"
                aria-checked={currentLocal === m}
                className="opt"
                disabled={switchLocal.isPending}
                onClick={() => m !== localNode.mode && switchLocal.mutate(m)}
              >
                <span className="font-semibold">{t(`nodes.mode.${m}`)}</span>
              </button>
            ))}
          </div>
          {currentLocal === "auto" && missingCount > 0 ? (
            <div className="panel-soft mt-3 flex flex-wrap items-center justify-between gap-3 p-3">
              <span className="text-xs text-[var(--ink-700)]">{t("settings.nodeMode.missingDefaults", { count: missingCount })}</span>
              <Button size="sm" variant="primary" loading={seedDefaults.isPending} onClick={() => seedDefaults.mutate()}>
                {t("nodes.seedDefaults")}
              </Button>
            </div>
          ) : null}
        </div>
      ) : null}
    </section>
  );
}

/** Global switches of the automatic fixes; each connection can opt out in its settings. */
export function AutoCard({ s }: { s: Schemas["SettingsView"] }) {
  const save = useSaveSettings();
  const rows = [
    { key: "auto_port", title: t("settings.autoPort"), sub: t("settings.autoPortSub"), on: s.auto_port },
    { key: "auto_sni", title: t("settings.autoSni"), sub: t("settings.autoSniSub"), on: s.auto_sni },
    { key: "device_reports", title: t("settings.deviceReports"), sub: t("settings.deviceReportsSub"), on: s.device_reports },
    { key: "auto_public_host", title: t("settings.autoAddress"), sub: t("settings.autoAddressSub"), on: s.auto_public_host },
    { key: "auto_node_address", title: t("settings.autoNodeAddress"), sub: t("settings.autoNodeAddressSub"), on: s.auto_node_address },
  ] as const;
  // Switches with a cost the admin takes on: said before they go on, and kept in view while on.
  const risky = [
    { key: "any_port", on: s.any_port, text: "anyPort" },
    { key: "wide_sni_scan", on: s.wide_sni_scan, text: "wideScan" },
  ] as const;
  const [warn, setWarn] = useState<(typeof risky)[number] | null>(null);
  return (
    <section className="card glass reveal" style={{ "--i": 3 } as React.CSSProperties}>
      <CardHead title={t("settings.auto")} sub={t("settings.autoSub")} />
      <ul className="row-list">
        {rows.map((r) => (
          <li key={r.key}>
            <SwitchRow label={r.title} sub={r.sub} checked={r.on} disabled={save.isPending} onChange={(v) => save.mutate({ [r.key]: v })} />
          </li>
        ))}
        {risky.map((r) => (
          <li key={r.key}>
            <SwitchRow
              label={t(`settings.${r.text}`)}
              sub={t(`settings.${r.text}Sub`)}
              checked={r.on}
              disabled={save.isPending}
              onChange={(v) => (v ? setWarn(r) : save.mutate({ [r.key]: false }))}
            />
            {r.on ? <p className="banner warn mb-3 text-xs">{t(`settings.${r.text}On`)}</p> : null}
          </li>
        ))}
      </ul>
      <p className="mt-3 text-xs text-[var(--ink-500)]">{t("settings.autoNote")}</p>
      <Confirm
        open={!!warn}
        onOpenChange={(v) => !v && setWarn(null)}
        title={warn ? t(`settings.${warn.text}ConfirmTitle`) : ""}
        text={warn ? t(`settings.${warn.text}ConfirmText`) : ""}
        confirm={warn ? t(`settings.${warn.text}Confirm`) : ""}
        loading={save.isPending}
        onConfirm={() => warn && save.mutate({ [warn.key]: true }, { onSuccess: () => setWarn(null) })}
      />
    </section>
  );
}

/**
 * A release's notes, folded to a few lines that fade out, with a button to unfold them: a
 * long list no longer pushes the update button and the switches off the screen.
 */
function NotesList({ lines }: { lines: string[] }) {
  const [open, setOpen] = useState(false);
  const [long, setLong] = useState(false);
  const ref = useRef<HTMLUListElement>(null);
  const id = useId();
  // Folded only when it is taller than the fold: a short list shows as it is. Measured
  // folded, never open (an open list fits itself), and again once it folds back; keyed by
  // the text, as the polled card hands in a new array on every render.
  const text = lines.join("\n");
  useLayoutEffect(() => {
    const el = ref.current;
    if (el && !open) setLong(el.scrollHeight > el.clientHeight + 4);
  }, [text, open]);
  return (
    <>
      <ul ref={ref} id={id} className={clsx("notes", !open && "notes-folded", !open && long && "notes-fade")}>
        {lines.map((l, i) => (
          <li key={i}>{inlineMarkdown(l.replace(/^[-*]\s*/, ""))}</li>
        ))}
      </ul>
      {long || open ? (
        <button type="button" className="notes-toggle" aria-expanded={open} aria-controls={id} onClick={() => setOpen((o) => !o)}>
          {open ? t("settings.notesLess") : t("settings.notesMore", { n: lines.length })}
          <ChevronDown size={16} aria-hidden className={clsx("transition-transform", open && "rotate-180")} />
        </button>
      ) : null}
    </>
  );
}

/** The release the panel runs beside the newest one, when that was checked, and why the newest is not known or not reached at once. */
function ReleaseStatus({ v }: { v: Schemas["UpdatesView"] }) {
  const pill = releasePill(v);
  return (
    <>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <span className="font-semibold">mikan {v.current}</span>
        <Pill tone={pill.tone}>{pill.text}</Pill>
        {v.checked_at > 0 ? <span className="text-xs text-[var(--ink-500)]">{t("settings.updatesChecked", { ago: ago(new Date(v.checked_at * 1000).toISOString()) })}</span> : null}
      </div>
      {v.error && v.error !== "no_release" ? <p className="mt-2 text-xs text-[var(--berry-600)]">{t("settings.updatesError", { e: v.error })}</p> : null}
      {v.unreachable && v.newest ? <p className="mt-2 text-xs text-[var(--honey-600)]">{t("settings.updatesUnreachable", { v: v.newest })}</p> : null}
      {v.available && v.newest && !v.unreachable ? (
        <p className="mt-2 text-xs text-[var(--ink-500)]">{t("settings.updatesHop", { v: v.latest, newest: v.newest })}</p>
      ) : null}
    </>
  );
}

/** What changed in the release the panel can update to: in the page's language, else in English. */
function ReleaseNotes({ v }: { v: Schemas["UpdatesView"] }) {
  const notes = v.notes[getLocale()] || v.notes.en || "";
  return v.available && notes ? (
    <div className="panel-soft mt-4 p-3">
      <div className="mb-2 text-xs font-semibold text-[var(--ink-500)]">{t("settings.updatesChanges", { v: v.latest })}</div>
      <NotesList key={v.latest} lines={notes.split("\n").filter((l) => l.trim())} />
    </div>
  ) : null;
}

/** The button that asks the host to update, and while it waits, what the server does or that it has not taken the request. */
function UpdateRequest({ v, waiting, stale, requesting, onRequest }: { v: Schemas["UpdatesView"]; waiting: boolean; stale: boolean; requesting: boolean; onRequest: () => void }) {
  return (
    <>
      {v.available || waiting ? (
        <div className="mt-4 flex flex-wrap items-center gap-3">
          <Button variant="primary" loading={requesting || (waiting && !stale)} disabled={waiting} onClick={onRequest}>
            {waiting ? t("settings.updatesWaiting") : t("settings.updatesNow", { v: v.latest })}
          </Button>
        </div>
      ) : null}
      {waiting && !stale ? <p className="mt-2 text-xs text-[var(--ink-500)]">{t("settings.updatesWaitingText")}</p> : null}
      {stale ? <p className="mt-2 text-xs text-[var(--honey-600)]">{t("settings.updatesStale")}</p> : null}
    </>
  );
}

/** The release the panel runs, the newest one and the host updater's last run. */
export function UpdatesCard() {
  const u = useUpdates();
  const { check, patch, request, confirm, setConfirm } = useUpdateActions();
  const v = u.data;
  // Without data yet: the skeleton, or the error with a retry in a card. (With data the card below
  // shows it, and a failed refresh adds the notice at its top.)
  if (!v) {
    return (
      <QueryBoundary query={u} pending={<Skeleton style={{ height: 180, borderRadius: 20 }} />} wrap={(state) => <section className="card glass">{state}</section>}>
        {() => null}
      </QueryBoundary>
    );
  }
  const { waiting, stale } = updateWait(v);
  const lastRunNote = v.host && !waiting ? lastRunWarning(v.host) : "";
  return (
    <section id="updates" className="card glass reveal">
      {u.isError ? <StaleNotice onRetry={() => void u.refetch()} retrying={u.isFetching} /> : null}
      <CardHead
        title={t("settings.updates")}
        sub={t("settings.updatesSub")}
        aside={<Button size="sm" loading={check.isPending} onClick={() => check.mutate()}>
          <RefreshCw size={16} aria-hidden /> {t("settings.updatesCheck")}
        </Button>}
      />
      <ReleaseStatus v={v} />
      <ReleaseNotes v={v} />
      <UpdateRequest v={v} waiting={waiting} stale={stale} requesting={request.isPending} onRequest={() => setConfirm(true)} />
      {v.host && !waiting ? (
        <p className={clsx("mt-3 text-xs", v.host.state === "failed" ? "text-[var(--berry-600)]" : "text-[var(--ink-500)]")}>{lastRunText(v.host, v.latest)}</p>
      ) : null}
      {lastRunNote ? <p className="mt-1 break-words text-xs text-[var(--honey-600)]">{lastRunNote}</p> : null}
      <UpdateSwitches v={v} patch={patch} />
      <Confirm
        open={confirm}
        onOpenChange={setConfirm}
        title={t("settings.updatesConfirmTitle", { v: v.latest })}
        text={t("settings.updatesConfirmText")}
        confirm={t("settings.updatesConfirm")}
        loading={request.isPending}
        onConfirm={() => request.mutate()}
      />
    </section>
  );
}

/** What the card asks of the server: a check for a new release, a change of its switches, and the update once confirmed. */
function useUpdateActions() {
  const qc = useQueryClient();
  const toast = useToast();
  const [confirm, setConfirm] = useState(false);
  const put = (d: Schemas["UpdatesView"]) => qc.setQueryData(qk.updates, d);
  const fail = (e: unknown) => toast.error(errorText(e));
  const check = useMutation({ mutationFn: () => unwrap(api.POST("/api/v1/updates/check")), onSuccess: put, onError: fail });
  // The card's switches save at once, each its own field of one PATCH. One at a time: each answer is
  // the whole view, so a late answer of the first switch would put the second back; a read of the
  // view under way is called off for the same reason.
  const patch = useMutation({
    mutationFn: (body: Schemas["PatchUpdatesInputBody"]) => unwrap(api.PATCH("/api/v1/updates", { body })),
    onMutate: () => qc.cancelQueries({ queryKey: qk.updates }),
    onSuccess: (d) => {
      put(d);
      toast.ok(t("settings.saved"));
    },
    onError: fail,
  });
  const request = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/updates/request")),
    onSuccess: (d) => {
      put(d);
      setConfirm(false);
    },
    onError: fail,
  });
  return { check, patch, request, confirm, setConfirm };
}

/** The card's switches: automatic updates, the nodes after the panel, the beta channel and the goals. */
function UpdateSwitches({ v, patch }: { v: Schemas["UpdatesView"]; patch: ReturnType<typeof useUpdateActions>["patch"] }) {
  return (
    <ul className="row-list mt-4 border-t border-[var(--hairline)]">
      <li>
        <SwitchRow label={t("settings.updatesAuto")} sub={t("settings.updatesAutoSub")} checked={v.auto} disabled={patch.isPending} onChange={(on) => patch.mutate({ auto: on })} />
      </li>
      <li>
        <SwitchRow label={t("settings.updatesNodes")} sub={t("settings.updatesNodesSub")} checked={v.nodes_follow} disabled={patch.isPending} onChange={(on) => patch.mutate({ nodes_follow: on })} />
      </li>
      <li>
        <SwitchRow label={t("settings.updatesBeta")} sub={t("settings.updatesBetaSub")} checked={v.channel === "beta"} disabled={patch.isPending} onChange={(on) => patch.mutate({ channel: on ? "beta" : "stable" })} />
      </li>
      <li>
        <SwitchRow label={t("settings.updatesGoals")} sub={t("settings.updatesGoalsSub")} checked={v.show_goals} disabled={patch.isPending} onChange={(on) => patch.mutate({ show_goals: on })} />
      </li>
    </ul>
  );
}
