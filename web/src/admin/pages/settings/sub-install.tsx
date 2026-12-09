import { Link } from "@tanstack/react-router";
import { useState } from "react";
import type { Schemas } from "../../../api/client";
import { Drawer } from "../../../components/overlay";
import { Button, Field } from "../../../components/ui";
import { t } from "../../../i18n";
import { useCopy } from "../../../lib/copy";
import { fieldErrors } from "../../../lib/fields";
import { useSaveSettings } from "./shared";

const label = "[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?";
const dnsName = new RegExp(`^(?:${label}\\.)+(?=[a-z0-9-]*[a-z])${label}$`);

function httpsURL(value: string): URL | undefined {
  try {
    const url = new URL(value);
    if (url.protocol === "https:" && !url.username && !url.password) return url;
  } catch {
    // A draft may be incomplete while it is being typed.
  }
}

export function SubInstall({ s, initialDomain, close, onInstalled }: {
  s: Schemas["SettingsView"];
  initialDomain: string;
  close: () => void;
  onInstalled: (domain: string) => void;
}) {
  const save = useSaveSettings();
  const copy = useCopy();
  const [domainDraft, setDomain] = useState(initialDomain);
  const [sample, setSample] = useState("");
  const [verified, setVerified] = useState("");
  const domain = domainDraft.trim().toLowerCase();
  const validDomain = domain.length <= 253 && dnsName.test(domain);
  const path = httpsURL(s.sub_base_url)?.pathname.match(/^\/([a-zA-Z\d_-]{8,64})\/$/)?.[1];
  const command = validDomain && path && s.sub_install_command ? `${s.sub_install_command} --domain ${domain}` : "";

  const sampleURL = httpsURL(sample.trim());
  const parts = sampleURL?.pathname.split("/");
  // A name dnsName passes comes out of encodeURIComponent as it went in. CodeQL does not follow
  // that check and reads the typed domain in the link as markup (js/xss-through-dom).
  const test = command && sampleURL && parts?.length === 3 && parts[1] === path && /^[a-zA-Z\d]{24}$/.test(parts[2] ?? "")
    ? `https://${encodeURIComponent(domain)}${sampleURL.pathname}`
    : "";
  const alreadyEnabled = s.sub_external && s.sub_domain === domain;
  const domainError = save.variables?.sub_domain === domain ? fieldErrors(save.error).sub_domain : undefined;
  const enable = () => save.mutate({ sub_domain: domain, sub_external: true }, {
    onSuccess: () => onInstalled(domain),
  });

  return (
    <Drawer
      open
      onOpenChange={(open) => { if (!open && !save.isPending) close(); }}
      title={t("settings.subInstall.title")}
      footer={<>
        <Button variant="ghost" disabled={save.isPending} onClick={close}>{t("common.close")}</Button>
        {!alreadyEnabled ? <Button variant="primary" loading={save.isPending} disabled={!test || verified !== test} onClick={enable}>
          {t("settings.subInstall.enable")}
        </Button> : null}
      </>}
    >
      <Field label={t("settings.subDomain.field")} htmlFor="sub-install-domain" hint={t("settings.subInstall.dns")} error={domainError}>
        <input id="sub-install-domain" className="input mono" value={domainDraft} onChange={(e) => setDomain(e.target.value)}
          placeholder="sub.example.com" autoComplete="off" spellCheck={false} aria-invalid={!!domainError || (!!domain && !validDomain)} />
      </Field>
      <ol className="mb-4 list-decimal space-y-2 pl-5 text-sm text-[var(--ink-600)]">
        <li>{t("settings.subInstall.requirements")}</li>
        {!alreadyEnabled ? <li><Link to="/settings/api" target="_blank" rel="noopener noreferrer" className="underline">{t("settings.subInstall.key")}</Link></li> : null}
        <li>{t("settings.subInstall.run")}</li>
      </ol>
      {command ? (
        <div className="panel-soft mb-4 p-3">
          <pre className="mb-3 whitespace-pre-wrap break-all text-xs"><code>{command}</code></pre>
          <Button size="sm" variant="ghost" onClick={() => void copy(command, t("nodes.commandCopied"))}>
            {t("nodes.copyCommand")}
          </Button>
        </div>
      ) : !s.sub_install_command || !path ? (
        <p className="mb-4 text-sm" role="status">{t("settings.subInstall.unavailable")}</p>
      ) : null}
      {command ? (
        <>
          <Field label={t("settings.subInstall.sample")} htmlFor="sub-install-test" hint={t("settings.subInstall.sampleHint")}
            error={sample && !test ? t("settings.subInstall.sampleInvalid") : undefined}>
            <input id="sub-install-test" type="password" className="input mono" value={sample} onChange={(e) => setSample(e.target.value)}
              autoComplete="off" spellCheck={false} />
          </Field>
          {test ? <div className="space-y-3 text-sm">
            <a href={test} target="_blank" rel="noopener noreferrer" className="underline">{t("settings.subInstall.openSample")}</a>
            {!alreadyEnabled ? <label className="flex items-start gap-2">
              <input type="checkbox" checked={verified === test} onChange={(e) => setVerified(e.target.checked ? test : "")} />
              {t("settings.subInstall.verified")}
            </label> : null}
          </div> : null}
        </>
      ) : null}
    </Drawer>
  );
}
