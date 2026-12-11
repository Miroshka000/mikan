import { Link } from "@tanstack/react-router";
import { useState } from "react";
import type { Schemas } from "../../../api/client";
import { Drawer } from "../../../components/overlay";
import { Button, Field } from "../../../components/ui";
import { t } from "../../../i18n";
import { useCopy } from "../../../lib/copy";
import { fieldErrors } from "../../../lib/fields";
import { useSaveSettings } from "./shared";
import { installCheck } from "./sub-install-model";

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
  const { domain, validDomain, path, command, test } = installCheck(s, domainDraft, sample);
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
      <InstallSteps alreadyEnabled={alreadyEnabled} />
      {command ? (
        <InstallCommand command={command} onCopy={() => void copy(command, t("nodes.commandCopied"))} />
      ) : !s.sub_install_command || !path ? (
        <p className="mb-4 text-sm" role="status">{t("settings.subInstall.unavailable")}</p>
      ) : null}
      {command ? (
        <SampleCheck test={test} sample={sample} setSample={setSample} verified={verified} setVerified={setVerified} alreadyEnabled={alreadyEnabled} />
      ) : null}
    </Drawer>
  );
}

/** What the install takes: the server's requirements, an API key unless the domain is on already, and the command run. */
function InstallSteps({ alreadyEnabled }: { alreadyEnabled: boolean }) {
  return (
    <ol className="mb-4 list-decimal space-y-2 pl-5 text-sm text-[var(--ink-600)]">
      <li>{t("settings.subInstall.requirements")}</li>
      {!alreadyEnabled ? <li><Link to="/settings/api" target="_blank" rel="noopener noreferrer" className="underline">{t("settings.subInstall.key")}</Link></li> : null}
      <li>{t("settings.subInstall.run")}</li>
    </ol>
  );
}

/** The install command for the domain, to copy. */
function InstallCommand({ command, onCopy }: { command: string; onCopy: () => void }) {
  return (
    <div className="panel-soft mb-4 p-3">
      <pre className="mb-3 whitespace-pre-wrap break-all text-xs"><code>{command}</code></pre>
      <Button size="sm" variant="ghost" onClick={onCopy}>
        {t("nodes.copyCommand")}
      </Button>
    </div>
  );
}

/** A subscription link pasted to try the domain with, and the admin's word that it opened there. */
function SampleCheck({ test, sample, setSample, verified, setVerified, alreadyEnabled }: {
  test: string;
  sample: string;
  setSample: (sample: string) => void;
  verified: string;
  setVerified: (verified: string) => void;
  alreadyEnabled: boolean;
}) {
  return (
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
  );
}
