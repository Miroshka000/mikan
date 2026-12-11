import { useState, type FormEvent } from "react";
import { api, unwrap, type Schemas } from "../../../api/client";
import { certLine, CertPill, CertStatusBlock } from "../../../components/acme";
import { CardHead, FormActions } from "../../../components/layout";
import { Button, Field, Pill } from "../../../components/ui";
import { SwitchRow } from "../../../components/switch";
import { t } from "../../../i18n";
import { useDraft } from "../../../lib/draft";
import { fieldErrors } from "../../../lib/fields";
import { certRefusal, type CertRefusal } from "./cert-refusal";
import { CertRefusalNote } from "./former-domains";
import { useSaveSettings, type SaveSettings } from "./shared";
import { SubInstall } from "./sub-install";

type Settings = Schemas["SettingsView"];

// A domain of its own for subscription links: the panel's address stays out of every link
// and the links survive a move of the panel. Requests to it reach the subscriptions alone.
export function SubDomainCard({ s }: { s: Settings }) {
  const save = useSaveSettings();
  const { draft, setDraft } = useDraft(s.sub_domain);
  const { draft: external, setDraft: setExternal } = useDraft(s.sub_external);
  const [installing, setInstalling] = useState(false);
  const refusal = certRefusal(save.error, ["sub_domain"]);
  const error = refusal ? undefined : fieldErrors(save.error).sub_domain;
  const next = draft.trim().toLowerCase();
  const changed = next !== s.sub_domain || external !== s.sub_external;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (changed) save.mutate({ sub_domain: next, sub_external: external });
  };
  return (
    <section className="card glass reveal" style={{ "--i": 1 } as React.CSSProperties}>
      <form onSubmit={submit} noValidate>
        <CardHead title={t("settings.subDomain.title")} sub={t("settings.subDomain.sub")} aside={s.sub_domain ? <Pill tone="ok">{s.sub_domain}</Pill> : null} />
        <DomainField s={s} value={draft} onChange={setDraft} error={error} />
        <SwitchRow label={t("settings.subDomain.external")} sub={t("settings.subDomain.externalHint")} checked={external} onChange={setExternal} />
        <p className="text-xs text-[var(--ink-500)]">{t("settings.subDomain.note")}</p>
        <div className="mt-3">
          <Button variant="ghost" type="button" size="sm" onClick={() => setInstalling(true)}>
            {t("settings.subInstall.title")}
          </Button>
        </div>
        {refusal && changed ? <SubDomainRefusal r={refusal} save={save} next={next} external={external} /> : null}
        <SubDomainActions s={s} save={save} next={next} disabled={!changed} />
      </form>
      {installing ? <SubInstall s={s} initialDomain={next} close={() => setInstalling(false)} onInstalled={(domain) => {
        setDraft(domain);
        setExternal(true);
        setInstalling(false);
      }} /> : null}
      {s.sub_domain && !s.sub_external && s.sub_certificate ? <SubCertificate s={s} c={s.sub_certificate} /> : null}
    </section>
  );
}

/** The subscription domain as typed; the hint names the panel's own address the links have without it. */
function DomainField({ s, value, onChange, error }: { s: Settings; value: string; onChange: (domain: string) => void; error?: string }) {
  return (
    <Field
      label={t("settings.subDomain.field")}
      htmlFor="s-sub-domain"
      hint={t("settings.subDomain.hint", { domain: s.domain || s.public_host || "—" })}
      error={error}
    >
      <input
        id="s-sub-domain"
        className="input mono max-w-[360px]"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder="sub.example.com"
        aria-invalid={!!error}
        spellCheck={false}
        autoComplete="off"
      />
    </Field>
  );
}

/** The new domain's certificate is not there yet: try again, or save the domain without one. */
function SubDomainRefusal({ r, save, next, external }: { r: CertRefusal; save: SaveSettings; next: string; external: boolean }) {
  return (
    <div className="mt-3">
      <CertRefusalNote
        r={r}
        retrying={save.isPending && !save.variables?.force_domain}
        forcing={save.isPending && !!save.variables?.force_domain}
        onRetry={() => save.mutate({ sub_domain: next, sub_external: external })}
        onForce={() => save.mutate({ sub_domain: next, sub_external: external, force_domain: true })}
      />
    </div>
  );
}

/** The save of the domain typed, and the way back to links on the panel's own address. */
function SubDomainActions({ s, save, next, disabled }: { s: Settings; save: SaveSettings; next: string; disabled: boolean }) {
  return (
    <FormActions saving={save.isPending && save.variables?.sub_domain === next} disabled={disabled}>
      {s.sub_domain ? (
        <Button variant="ghost" loading={save.isPending && save.variables?.sub_domain === ""} onClick={() => save.mutate({ sub_domain: "", sub_external: false })}>
          {t("settings.subDomain.off")}
        </Button>
      ) : null}
    </FormActions>
  );
}

/** The subscription domain's own certificate: how it is, get it now, one of your own. */
function SubCertificate({ s, c }: { s: Settings; c: Schemas["Status"] }) {
  return (
    <div className="mt-5 border-t border-[var(--line)] pt-4">
      <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
        <h3 className="text-[13px] font-semibold">{t("settings.subDomain.cert")}</h3>
        <CertPill c={c} pending={t("settings.subDomain.certPending")} />
      </div>
      <p className="mb-3 text-xs text-[var(--ink-600)]">{certLine(c, t("settings.subDomain.certNone"))}</p>
      <CertStatusBlock
        c={c}
        field="sub_certificate"
        renew={() => unwrap(api.POST("/api/v1/settings/sub-certificate/renew"))}
        save={(cert, key) => unwrap(api.PUT("/api/v1/settings/sub-certificate", { body: { cert, key } }))}
        clear={() => unwrap(api.DELETE("/api/v1/settings/sub-certificate"))}
        drawer={{
          title: t("settings.subDomain.drawerTitle"),
          meta: s.sub_domain,
          lead: t("settings.subDomain.drawerLead", { domain: s.sub_domain }),
          clearLabel: t("cert.panelClear"),
          clearText: t("settings.subDomain.clearText"),
        }}
      />
    </div>
  );
}
