// A bot of the admin's own code: a form that writes its manifest, the window of consent, and the command
// that gives the bot's process its credentials.
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { Bot, Copy, ExternalLink } from "lucide-react";
import { useId, useState, type FormEvent, type ReactNode } from "react";
import { useAddonInstall, useAddonsV3, useTelegram, type ConsentTarget } from "../../api/hooks";
import { useSupportMode } from "../../api/support";
import { Card } from "../../components/layout";
import { QueryBoundary } from "../../components/query";
import { SwitchRow } from "../../components/switch";
import { Button, EmptyState, Field, PageHeader, Pill, Segmented, Skeleton } from "../../components/ui";
import { t } from "../../i18n";
import { useCopy } from "../../lib/copy";
import { localized } from "../../lib/localized";
import type { OwnBotSearch } from "../search";
import { ClosedForSupport } from "../support-closed";
import { AddonConsentDrawer } from "./addon-consent";
import { reasonsOf, stateOf } from "./addon-install-model";
import { BOT_SCOPES, credentialsCommand, HANDSHAKE_COMMAND, LINKS_MAX, MESSAGES_MAX, NEW_BOT, ownBotManifest, TRANSFERS_MAX, waitsHandshake, type OwnBotForm } from "./addon-own-bot-model";
import { BackToAddons } from "./addon-row";
import { ownBotV3Docs } from "./market-common";
import { ShieldBanner } from "./market-parts";

export function OwnBotPage() {
  const isHere = useAddonsV3();
  const isOperator = useSupportMode() !== undefined;
  const { iid } = useSearch({ strict: false }) as OwnBotSearch;
  return (
    <>
      <PageHeader title={t("ownBot.title")} sub={t("ownBot.sub")} actions={<BackToAddons />} />
      {isOperator ? (
        <ClosedForSupport />
      ) : !isHere ? (
        <section className="card glass">
          <EmptyState icon={Bot} title={t("ownBot.notHere")} text={t("ownBot.notHereText")} />
        </section>
      ) : iid ? (
        <Installed key={iid} iid={iid} />
      ) : (
        <NewBot />
      )}
    </>
  );
}

function NewBot() {
  const id = useId();
  const navigate = useNavigate();
  const telegram = useTelegram().data;
  const [form, setForm] = useState(NEW_BOT);
  const [target, setTarget] = useState<ConsentTarget | null>(null);
  const made = ownBotManifest(form);
  const manifest = "manifest" in made ? made.manifest : undefined;
  // A container gets its credentials of the panel: nothing is left to do but watch it on its card.
  const approved = ({ iid }: { iid: string }) =>
    void navigate(form.runtime === "external" ? { to: "/addons/own-bot", search: { iid } } : { to: "/addons/installed/$iid", params: { iid } });
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (manifest) setTarget({ kind: "local", manifest });
  };
  return (
    <>
      {telegram && !telegram.token_set ? (
        <div className="banner warn flex-wrap" role="status">
          <span className="min-w-[min(100%,240px)] flex-1">{t("ownBot.noToken")}</span>
          <Link to="/addons/telegram" search={{ tab: "connect" }} className="btn btn-glass btn-sm">
            {t("ownBot.connect")}
          </Link>
        </div>
      ) : null}
      <Card title={t("ownBot.formTitle")} sub={<DocsLink />}>
        <form id={id} onSubmit={submit} noValidate>
          <ShieldBanner className="mb-4">{t("ownBot.warn")}</ShieldBanner>
          <BotFields id={id} form={form} change={(edit) => setForm((f) => ({ ...f, ...edit }))} problems={"problems" in made ? made.problems : {}} />
          <div className="form-actions">
            <Button variant="primary" type="submit" disabled={!manifest}>
              {t("addonLocal.next")}
            </Button>
          </div>
        </form>
      </Card>
      <Card title={t("ownBot.manifest")} sub={t("ownBot.manifestSub")} i={1}>
        {manifest ? <Manifest text={manifest} /> : <p className="muted text-[13px]">{t("ownBot.manifestWrong")}</p>}
      </Card>
      <AddonConsentDrawer target={target} onClose={() => setTarget(null)} onApproved={approved} />
    </>
  );
}

function DocsLink() {
  return (
    <a className="link-btn inline-flex items-center gap-1" href={ownBotV3Docs()} target="_blank" rel="noopener noreferrer">
      {t("telegram.ownBotDocs")} <ExternalLink size={12} aria-hidden />
    </a>
  );
}

type Problems = Extract<ReturnType<typeof ownBotManifest>, { problems: unknown }>["problems"];
type FieldsProps = { id: string; form: OwnBotForm; change: (edit: Partial<OwnBotForm>) => void; problems: Problems };

function BotFields({ id, form, change, problems }: FieldsProps) {
  const errorOf = (field: keyof Problems): string | undefined => {
    const problem = problems[field];
    // An empty field is not wrong yet: the button waits for it.
    return problem && form[field].trim() !== "" ? t(problem.key, problem.vars) : undefined;
  };
  const text = (field: keyof Problems, label: string, hint: string, extra: { inputMode?: "numeric"; placeholder?: string; narrow?: boolean } = {}): ReactNode => (
    <Field label={label} htmlFor={`${id}-${field}`} hint={hint} error={errorOf(field)}>
      <input
        id={`${id}-${field}`}
        className={extra.narrow ? "input mono max-w-[160px]" : "input mono"}
        autoComplete="off"
        spellCheck={false}
        inputMode={extra.inputMode}
        placeholder={extra.placeholder}
        value={form[field]}
        onChange={(e) => change({ [field]: e.target.value })}
        aria-invalid={!!errorOf(field)}
      />
    </Field>
  );
  return (
    <>
      {text("name", t("ownBot.name"), t("ownBot.nameHint"))}
      <Field label={t("ownBot.runtime")} hint={t(`ownBot.runtimeHint.${form.runtime}`)}>
        <Segmented
          value={form.runtime}
          onChange={(runtime) => change({ runtime })}
          label={t("ownBot.runtime")}
          options={[
            { value: "external", label: t("ownBot.external") },
            { value: "container", label: t("ownBot.container") },
          ]}
        />
      </Field>
      {form.runtime === "container" ? text("image", t("ownBot.image"), t("ownBot.imageHint"), { placeholder: "ghcr.io/me/bot@sha256:…" }) : null}
      <ScopeSwitches form={form} change={change} />
      {form.scopes.includes("accounts:link") ? text("transfersPerDay", t("ownBot.transfers"), t("ownBot.upTo", { max: TRANSFERS_MAX }), { inputMode: "numeric", narrow: true }) : null}
      {text("messagesPerDay", t("ownBot.messages"), t("ownBot.messagesHint", { max: MESSAGES_MAX }), { inputMode: "numeric", narrow: true })}
      {text("links", t("ownBot.links"), t("ownBot.linksHint", { max: LINKS_MAX }), { placeholder: "shop.example, help.example" })}
    </>
  );
}

function ScopeSwitches({ form, change }: Pick<FieldsProps, "form" | "change">) {
  return (
    <Field label={t("ownBot.scopes")} hint={t("ownBot.scopesHint")}>
      <div>
        {BOT_SCOPES.map(({ scope, key }) => (
          <SwitchRow
            key={scope}
            label={t(`ownBot.scope.${key}`)}
            sub={t(`ownBot.scopeText.${key}`)}
            checked={form.scopes.includes(scope)}
            onChange={(on) => change({ scopes: on ? [...form.scopes, scope] : form.scopes.filter((s) => s !== scope) })}
          />
        ))}
      </div>
    </Field>
  );
}

function Manifest({ text }: { text: string }) {
  const copy = useCopy();
  return (
    <>
      <pre className="panel-soft mono max-h-[50vh] overflow-auto p-3 text-[12px] leading-[1.45]" dir="ltr" tabIndex={0} aria-label={t("ownBot.manifest")}>
        {text}
      </pre>
      <Button size="sm" className="mt-3" onClick={() => void copy(text, t("ownBot.copied"))}>
        <Copy size={16} aria-hidden /> {t("ownBot.copyManifest")}
      </Button>
    </>
  );
}

/** The bot is installed as a process of the admin's: how the server does with it, and what is left to do there. The address keeps the installation, so the command is found again. */
function Installed({ iid }: { iid: string }) {
  const install = useAddonInstall(iid, true);
  return (
    <QueryBoundary query={install} pending={<Skeleton style={{ height: 240, borderRadius: 16 }} />} wrap={(state) => <section className="card glass">{state}</section>}>
      {(view) => {
        const state = stateOf(view);
        return (
          <Card title={localized(view.name, view.ref)} sub={view.ref} aside={<Pill tone={state.tone}>{state.text}</Pill>}>
            <div className="flex flex-col gap-4 text-[13px]">
              {reasonsOf(view).map((why) => (
                <p key={why}>{why}</p>
              ))}
              <Credentials iid={iid} />
              {waitsHandshake(view) ? (
                <div>
                  <p className="mb-3">{t("ownBot.handshake")}</p>
                  <Command text={HANDSHAKE_COMMAND} />
                  <p className="muted mt-3">{t("ownBot.handshakeNext")}</p>
                </div>
              ) : null}
              <div className="flex flex-wrap items-center gap-3">
                <Link to="/addons/installed/$iid" params={{ iid }} className="btn btn-glass btn-sm">
                  {t("ownBot.openCard")}
                </Link>
                <DocsLink />
              </div>
            </div>
          </Card>
        );
      }}
    </QueryBoundary>
  );
}

function Credentials({ iid }: { iid: string }) {
  const id = useId();
  const [owner, setOwner] = useState("");
  const { command, isReady } = credentialsCommand(iid, owner.trim());
  return (
    <div>
      <p className="mb-3">{t("ownBot.credentials")}</p>
      <Field label={t("ownBot.owner")} htmlFor={id} hint={t("ownBot.ownerHint")} error={owner.trim() && !isReady ? t("ownBot.wrong.owner") : undefined}>
        <input id={id} className="input mono max-w-[320px]" autoComplete="off" spellCheck={false} value={owner} onChange={(e) => setOwner(e.target.value)} aria-invalid={!!owner.trim() && !isReady} />
      </Field>
      <Command text={command} disabled={!isReady} />
      <p className="muted mt-3">{t("ownBot.credentialsNext")}</p>
    </div>
  );
}

function Command({ text, disabled = false }: { text: string; disabled?: boolean }) {
  const copy = useCopy();
  return (
    <div className="panel-soft flex items-center gap-2 py-1 pr-1 pl-3">
      <code className="mono min-w-0 flex-1 text-xs break-words">{text}</code>
      <button type="button" className="icon-btn" disabled={disabled} onClick={() => void copy(text, t("ownBot.copied"))} aria-label={t("ownBot.copyCommand")}>
        <Copy size={18} aria-hidden />
      </button>
    </div>
  );
}
