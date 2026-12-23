import type { FormEvent } from "react";
import type { Schemas } from "../../../api/client";
import { AcmeAttempts, AcmeProblem, CertPill, certLine } from "../../../components/acme";
import { CardHead, FormActions } from "../../../components/layout";
import { Button, Field, Pill } from "../../../components/ui";
import { t } from "../../../i18n";
import { commit, useDraft } from "../../../lib/draft";
import { fieldErrors } from "../../../lib/fields";
import { addonsDomainOf, addonsDomainState, suggestedAddonsDomain } from "./addons-domain-model";
import { certRefusal } from "./cert-refusal";
import { CertRefusalNote } from "./former-domains";
import { useSaveSettings, type SaveSettings } from "./shared";

type Settings = Schemas["SettingsView"];

/** What a refusal of the addons' domain says: no link waits for it, the pages stay on the panel's address meanwhile. */
const REFUSAL_WORDS = { ordering: "settings.addonsDomain.certOrdering", notReady: "settings.addonsDomain.certNotReady", hint: "settings.addonsDomain.saveWithoutCertHint" } as const;

/**
 * The domain the addons' pages are served from: a name of its own, so an addon's code never
 * runs on the admin panel's address. One click takes addons.<the panel's domain>; until the
 * domain has a certificate browsers trust, the pages open on the panel's address.
 */
export function AddonsDomainCard({ s }: { s: Settings }) {
  const save = useSaveSettings();
  const { draft, setDraft } = useDraft(s.addons_domain);
  const next = addonsDomainOf(draft);
  const changed = next !== s.addons_domain;
  const suggested = suggestedAddonsDomain(s);
  const offering = !!suggested && save.isPending && save.variables?.addons_domain === suggested;
  // The server keeps the name as addonsDomainOf writes it: the draft takes it back, or the card stays unsaved.
  const send = (typed: string, force = false) =>
    save.mutate({ addons_domain: addonsDomainOf(typed), ...(force ? { force_domain: true } : {}) }, { onSuccess: (v) => setDraft(commit(v.addons_domain, typed)) });
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (changed) send(draft);
  };
  return (
    <section className="card glass reveal">
      <form onSubmit={submit} noValidate>
        <CardHead title={t("settings.addonsDomain.title")} sub={t("settings.addonsDomain.sub")} aside={<DomainPill s={s} />} />
        {suggested ? (
          <AddonsDomainOffer
            domain={suggested}
            saving={offering}
            disabled={save.isPending}
            onUse={() => {
              setDraft(suggested);
              send(suggested);
            }}
          />
        ) : null}
        <AddonsDomainField s={s} save={save} value={draft} placeholder={suggested} onChange={setDraft} />
        <p className="text-xs text-[var(--ink-500)]">{t("settings.addonsDomain.note")}</p>
        {changed ? <SaveState save={save} onRetry={() => send(draft)} onForce={() => send(draft, true)} /> : null}
        <AddonsDomainActions s={s} save={save} saving={save.isPending && save.variables?.addons_domain === next && !offering} disabled={!changed} />
      </form>
      {s.addons_domain ? <AddonsCertificate s={s} /> : null}
    </section>
  );
}

/** The saved domain beside the card's title: green once the pages can open from it. */
function DomainPill({ s }: { s: Settings }) {
  if (!s.addons_domain) return null;
  return <Pill tone={addonsDomainState(s) === "ready" ? "ok" : "warn"}>{s.addons_domain}</Pill>;
}

/** The domain as typed, with the refusal of its form or its DNS; a refusal for the certificate is SaveState's. */
function AddonsDomainField({ s, save, value, placeholder, onChange }: { s: Settings; save: SaveSettings; value: string; placeholder: string | null; onChange: (domain: string) => void }) {
  const error = certRefusal(save.error, ["addons_domain"]) ? undefined : fieldErrors(save.error).addons_domain;
  return (
    <Field label={t("settings.addonsDomain.field")} htmlFor="s-addons-domain" hint={s.domain ? t("settings.addonsDomain.hint") : t("settings.addonsDomain.hintNoDomain")} error={error}>
      <input
        id="s-addons-domain"
        className="input mono max-w-[360px]"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder={placeholder ?? "addons.example.com"}
        aria-invalid={!!error}
        spellCheck={false}
        autoComplete="off"
      />
    </Field>
  );
}

/** A save of a new domain waits for its certificate: what it waits for, or why it was refused with a retry and a save without it. */
function SaveState({ save, onRetry, onForce }: { save: SaveSettings; onRetry: () => void; onForce: () => void }) {
  const refusal = certRefusal(save.error, ["addons_domain"]);
  if (save.isPending && !refusal) {
    return (
      <p className="mt-2 text-xs text-[var(--ink-500)]" role="status">
        {t("settings.addonsDomain.certWaiting")}
      </p>
    );
  }
  if (!refusal) return null;
  const forcing = save.isPending && !!save.variables?.force_domain;
  return (
    <div className="mt-3">
      <CertRefusalNote r={refusal} words={REFUSAL_WORDS} retrying={save.isPending && !forcing} forcing={forcing} onRetry={onRetry} onForce={onForce} />
    </div>
  );
}

/** The domain offered in one click, with what it needs first: an A record leading here. */
function AddonsDomainOffer({ domain, saving, disabled, onUse }: { domain: string; saving: boolean; disabled: boolean; onUse: () => void }) {
  return (
    <div className="mb-4 flex flex-wrap items-center gap-3">
      <Button size="sm" loading={saving} disabled={disabled} onClick={onUse}>
        {t("settings.addonsDomain.use", { domain })}
      </Button>
      <p className="text-xs text-[var(--ink-500)]">{t("settings.addonsDomain.useHint", { domain })}</p>
    </div>
  );
}

/** The save of the domain typed, and the way back to the pages on the panel's own address. */
function AddonsDomainActions({ s, save, saving, disabled }: { s: Settings; save: SaveSettings; saving: boolean; disabled: boolean }) {
  return (
    <FormActions saving={saving} disabled={disabled}>
      {s.addons_domain ? (
        <Button variant="ghost" loading={save.isPending && save.variables?.addons_domain === ""} onClick={() => save.mutate({ addons_domain: "" })}>
          {t("settings.addonsDomain.off")}
        </Button>
      ) : null}
    </FormActions>
  );
}

/** The addons' domain's certificate: how it is, how its order goes, and where the pages open while it has none. */
function AddonsCertificate({ s }: { s: Settings }) {
  const c = s.addons_certificate;
  const none = s.addons_domain_ready ? t("settings.addonsDomain.certPanels") : t("settings.addonsDomain.certNone");
  return (
    <div className="mt-4 border-t border-[var(--hairline)] pt-4">
      <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
        <h3 className="text-[13px] font-semibold">{t("settings.addonsDomain.cert")}</h3>
        {c ? <CertPill c={c} pending={t("settings.addonsDomain.certPending")} /> : null}
      </div>
      <p className="mb-3 text-xs text-[var(--ink-600)]">{c ? certLine(c, none) : none}</p>
      {c ? <CertOrder c={c} failed={addonsDomainState(s) === "failed"} /> : null}
    </div>
  );
}

/** How the certificate's order goes: under way, or why the CA refused it, with the attempts. */
function CertOrder({ c, failed }: { c: Schemas["Status"]; failed: boolean }) {
  return (
    <>
      {c.ordering ? (
        <p className="mb-3 text-[13px] text-[var(--ink-600)]" role="status">
          {t("certs.ordering")}
        </p>
      ) : null}
      {failed && c.error ? <AcmeProblem code={c.error} detail={c.error_detail} holder={c.holder} retryAt={c.retry_at} host={c.identifier} className="mb-3" /> : null}
      <AcmeAttempts attempts={c.attempts} />
    </>
  );
}
