// The settings of an addon of protocol v3 as its admin fills them in: the form its manifest
// describes, a save the panel and then the addon look at, and the button «Check».
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { ApiError, errorText, knownCodeText, type Schemas } from "../../api/client";
import { meQuery, qk, useAddonSettings, useCheckAddon, useSaveAddonSettings } from "../../api/hooks";
import { useSupportMode } from "../../api/support";
import { Card, FormActions } from "../../components/layout";
import { Drawer, DrawerFooter } from "../../components/overlay";
import { QueryBoundary } from "../../components/query";
import { Refusals } from "../../components/refusals";
import { useToast } from "../../components/toast";
import { Button, Field, Pill, Skeleton } from "../../components/ui";
import { t } from "../../i18n";
import { same } from "../../lib/draft";
import { ago } from "../../lib/format";
import { SecretsFields } from "./addon-secrets-v3";
import { declaredSecrets, secretsToSend, withSecret, type EnteredSecrets } from "./addon-secrets-v3-model";
import { SettingsFields } from "./addon-settings-v3-fields";
import {
  draftOfSettings,
  errorsAfter,
  fieldOf,
  fieldsOf,
  formOf,
  hostUse,
  looseOf,
  pathOf,
  problemText,
  readForm,
  refusalOf,
  secretPath,
  titleOf,
  withDraft,
  type AddonSettings,
  type Draft,
  type DraftFields,
  type FormErrors,
  type Refusal,
  type SettingFields,
  type WaitingHost,
  type Way,
} from "./addon-settings-v3-model";

const NO_FIELDS: SettingFields = {};

export function AddonSettingsCard({ iid }: { iid: string }) {
  const settings = useAddonSettings(iid);
  const nothing = settings.error instanceof ApiError && settings.error.detail === "addon_no_settings";
  return (
    <Card title={t("addonSettings.title")}>
      {nothing ? (
        <p className="muted">{t("errors.api.addon_no_settings")}</p>
      ) : (
        <QueryBoundary query={settings} pending={<Skeleton style={{ height: 160 }} />}>
          {(view) => <SettingsForm key={iid} iid={iid} view={view} />}
        </QueryBoundary>
      )}
    </Card>
  );
}

function SettingsForm({ iid, view }: { iid: string; view: AddonSettings }) {
  const id = useId();
  const readOnly = useSupportMode() !== undefined;
  const form = useSettingsForm(iid, view);
  const { of, draft, errors, saving } = form;
  const secrets = Object.keys(view.secrets);
  const hasFields = fieldsOf(of).length > 0 || secrets.length > 0;
  const box = useFocusOnWrong(form.refusedTimes);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    form.submit();
  };
  const part = { id, errors, disabled: readOnly || saving };
  return (
    <>
      <SavedState iid={iid} view={view} dirty={form.dirty} readOnly={readOnly} />
      {form.changed ? (
        <div className="banner warn mb-4" role="alert">
          <span className="min-w-0 flex-1">{t("addonSettings.changed")}</span>
          <Button size="sm" onClick={form.loadAnew}>
            {t("addonSettings.loadAnew")}
          </Button>
        </div>
      ) : null}
      <form ref={box} onSubmit={submit} noValidate>
        <Refusals list={looseOf(of, secrets, draft, errors)} />
        <SettingsFields form={{ ...part, change: form.change }} of={of} draft={draft} />
        <SecretsFields form={{ ...part, view, entered: form.entered, change: form.changeSecret }} />
        {hasFields ? null : <p className="muted">{t("addonSettings.noFields")}</p>}
        {form.refused ? (
          <div className="banner warn mb-4" role="alert">
            <span className="min-w-0 flex-1">{t("addonSettings.refused")}</span>
            <Button size="sm" loading={saving} onClick={form.force}>
              {t("addonSettings.force")}
            </Button>
          </div>
        ) : null}
        {readOnly ? <p className="muted">{t("addonSettings.readOnly")}</p> : null}
        {hasFields && !readOnly ? <FormActions dirty={form.dirty} saving={saving} disabled={form.changed} onReset={form.loadAnew} /> : null}
      </form>
      <HostApproval form={form} view={view} />
    </>
  );
}

/** Once a save is refused for some of the fields, the first of them takes the focus. */
function useFocusOnWrong(refusedTimes: number) {
  const box = useRef<HTMLFormElement>(null);
  useEffect(() => {
    if (refusedTimes > 0) box.current?.querySelector<HTMLElement>("[aria-invalid=true]")?.focus();
  }, [refusedTimes]);
  return box;
}

/** What a save goes with besides the values: the hosts the admin approves and his word over the addon's problems. */
type Attempt = { hosts: WaitingHost[]; force: boolean };
type Reauth = { password: string; totp: string };

const NO_REAUTH: Reauth = { password: "", totp: "" };

type SettingsFormState = ReturnType<typeof useSettingsForm>;

/**
 * Why the last save was refused. The panel refuses in turn for the values, for new hosts and for the
 * password; the last to refuse is the addon.
 */
function useRefusal(iid: string, setErrors: (errors: FormErrors) => void) {
  const toast = useToast();
  const qc = useQueryClient();
  /** The attempt the admin is asked to approve the hosts of. */
  const [asked, setAsked] = useState<Attempt | null>(null);
  /** The attempt the addon refused. */
  const [refused, setRefused] = useState<Attempt | null>(null);
  const [reauthErrors, setReauthErrors] = useState<Refusal["reauth"]>({});
  const [refusedTimes, setRefusedTimes] = useState(0);
  const clear = () => {
    setAsked(null);
    setRefused(null);
    setReauthErrors({});
  };
  const wrong = (errors: FormErrors) => {
    setAsked(null);
    setErrors(errors);
    setRefusedTimes((n) => n + 1);
  };
  const note = (e: unknown, attempt: Attempt) => {
    const refusal = refusalOf(e);
    setReauthErrors(refusal.reauth);
    if (refusal.reauth.password || refusal.reauth.totp) return;
    if (refusal.changed) {
      clear();
      void qc.invalidateQueries({ queryKey: qk.addonSettings(iid) });
    }
    if (Object.keys(refusal.errors).length === 0) {
      toast.error(textOf(e)); // the question about the hosts stays for another try
      return;
    }
    wrong(refusal.errors);
    setRefused(refusal.byAddon ? attempt : null);
    if (refusal.hosts.length > 0) setAsked({ ...attempt, hosts: [...attempt.hosts, ...refusal.hosts] });
  };
  return { asked, setAsked, refused, setRefused, reauthErrors, refusedTimes, clear, wrong, note };
}

/** The code's own words first: errorText takes any 503 for a node that is down. */
const textOf = (e: unknown): string => (e instanceof ApiError ? knownCodeText(e.detail) : undefined) ?? errorText(e);

/** The form with its save. */
function useSettingsForm(iid: string, view: AddonSettings) {
  const toast = useToast();
  const save = useSaveAddonSettings(iid);
  const filled = useFilledForm(view);
  const refusal = useRefusal(iid, filled.setErrors);
  const { refused } = refusal;

  const send = ({ hosts, force }: Attempt, reauth?: Reauth) => {
    const { values, errors } = readForm(filled.of, filled.draft);
    if (Object.keys(errors).length > 0) return refusal.wrong(errors);
    filled.setErrors({});
    const body = { values, rev: filled.base.rev, secrets: secretsToSend(filled.entered), approve_hosts: [...new Set(hosts.map((h) => h.host))], force, password: reauth?.password || undefined, totp: reauth?.totp || undefined };
    save.mutate(body, {
      onSuccess: (saved) => {
        refusal.clear();
        filled.load({ ...view, ...saved, values });
        toast.ok(t(`addonSettings.saved.${saved.verified}`));
      },
      onError: (e) => refusal.note(e, { hosts, force }),
      onSettled: save.reset, // forgets the body it sent, the secrets and the password in it
    });
  };
  /** Saves over the addon's problems. The password that approved new hosts on the way is not kept: they are asked about again. */
  const force = () => {
    if (!refused) return;
    const attempt = { ...refused, force: true };
    if (attempt.hosts.length > 0 && view.host_approval?.requires_reauth) refusal.setAsked(attempt);
    else send(attempt);
  };

  return {
    ...filled,
    ...refusal,
    saving: save.isPending,
    force,
    approve: send,
    submit: () => {
      refusal.clear();
      send({ hosts: [], force: false });
    },
    change: (way: Way, value: Draft) => {
      refusal.setRefused(null);
      filled.change(way, value);
    },
    changeSecret: (name: string, value: string | null) => {
      refusal.setRefused(null);
      filled.changeSecret(name, value);
    },
    loadAnew: () => {
      refusal.clear();
      filled.load(view);
    },
  };
}

/**
 * What the admin typed over what is saved. An untouched form follows the server; a changed one stays
 * with the save it was opened with, so that it does not write over another made since: `changed` says
 * there is one.
 */
function useFilledForm(view: AddonSettings) {
  const [base, setBase] = useState(view);
  const [draft, setDraft] = useState<DraftFields>(() => draftOfSettings(view));
  /** Only until they are saved: a load drops them. */
  const [entered, setEntered] = useState<EnteredSecrets>({});
  const [errors, setErrors] = useState<FormErrors>({});
  const load = (next: AddonSettings) => {
    setBase(next);
    setDraft(draftOfSettings(next));
    setEntered({});
    setErrors({});
  };
  const dirty = !same(draft, draftOfSettings(base)) || Object.keys(entered).length > 0;
  const isOther = view.rev !== base.rev || !same(view.form, base.form) || !same(declaredSecrets(view), declaredSecrets(base));
  if (isOther && !dirty) load(view); // while rendering, as useDraft does
  return {
    base,
    of: formOf(base) ?? NO_FIELDS,
    draft,
    entered,
    errors,
    setErrors,
    dirty,
    changed: isOther && dirty,
    load,
    change: (way: Way, value: Draft) => {
      setDraft((cur) => withDraft(cur, way, value) as DraftFields);
      setErrors((cur) => errorsAfter(cur, pathOf(way)));
    },
    changeSecret: (name: string, value: string | null) => {
      setEntered((cur) => withSecret(cur, name, value));
      setErrors((cur) => errorsAfter(cur, secretPath(name)));
    },
  };
}

const VERIFIED_TONE = { ok: "ok", unchecked: "off", forced: "warn" } as const;
const CHECKED_BANNER = { ok: "info", warn: "warn", fail: "err" } as const;

/** When the settings were saved, what the addon made of them, and its check of itself now. */
function SavedState({ iid, view, dirty, readOnly }: { iid: string; view: AddonSettings; dirty: boolean; readOnly: boolean }) {
  const toast = useToast();
  const check = useCheckAddon(iid);
  const isSaved = view.rev > 0;
  const run = () => check.mutate(undefined, { onError: (e) => toast.error(textOf(e)) });
  return (
    <div className="mb-4 space-y-3">
      <div className="flex flex-wrap items-center gap-2 text-[13px]">
        <span>{isSaved && view.saved_at ? t("addonSettings.savedAt", { when: ago(view.saved_at) }) : t("addonSettings.none")}</span>
        {isSaved ? <Pill tone={VERIFIED_TONE[view.verified]}>{t(`addonSettings.verified.${view.verified}`)}</Pill> : null}
        {readOnly ? null : (
          <Button size="sm" className="ml-auto" loading={check.isPending} title={dirty ? t("addonSettings.checkSaved") : undefined} onClick={run}>
            {t("addonSettings.check")}
          </Button>
        )}
      </div>
      {isSaved && view.verified === "unchecked" ? <p className="muted">{t("addonSettings.uncheckedHint")}</p> : null}
      {isSaved && view.verified === "forced" ? <ProblemsBanner tone="warn" text={t("addonSettings.forcedHint")} problems={view.problems} view={view} /> : null}
      {check.data ? <ProblemsBanner tone={CHECKED_BANNER[check.data.status]} text={t(`addonSettings.checked.${check.data.status}`)} problems={check.data.problems} view={view} /> : null}
    </div>
  );
}

/** What the addon says of its settings, each problem by the title of its field. */
function ProblemsBanner({ tone, text, problems, view }: { tone: "info" | "warn" | "err"; text: string; problems: Schemas["AddonProblemView"][]; view: AddonSettings }) {
  const of = formOf(view);
  return (
    <div className={`banner ${tone} items-start`} role="status">
      <div className="min-w-0">
        <p>{text}</p>
        {problems.length > 0 ? (
          <ul className="mt-1 list-disc pl-4">
            {problems.map((p, i) => (
              <li key={i} className="break-words">
                <bdi>{p.field ? titleOf(fieldOf(of, p.field), p.field) : t("addonSettings.wholeForm")}</bdi>: <bdi>{problemText(p)}</bdi>
              </li>
            ))}
          </ul>
        ) : null}
      </div>
    </div>
  );
}

/** The question about the hosts a save opens: which, to what, and the password where the addon's permissions take it. */
function HostApproval({ form, view }: { form: SettingsFormState; view: AddonSettings }) {
  const { asked } = form;
  const [reauth, setReauth] = useState(NO_REAUTH);
  // The drawer slides shut with what it showed. Another question, even before it has shut, starts without the password.
  const [shown, setShown] = useState(asked);
  if (asked && asked !== shown) {
    setShown(asked);
    setReauth(NO_REAUTH);
  }
  const id = useId();
  const approval = view.host_approval;
  const withPassword = !!approval?.requires_reauth || !!form.reauthErrors.password || !!form.reauthErrors.totp;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (asked) form.approve(asked, reauth);
  };
  return (
    <Drawer
      open={asked !== null}
      onOpenChange={(open) => !open && !form.saving && form.clear()}
      onClosed={() => setReauth(NO_REAUTH)}
      title={t("addonSettings.approveTitle")}
      footer={
        <DrawerFooter form={id} onCancel={form.clear} loading={form.saving} disabled={withPassword && !reauth.password}>
          {t("addonSettings.approve")}
        </DrawerFooter>
      }
    >
      <form id={id} onSubmit={submit} noValidate>
        <HostList hosts={shown?.hosts ?? []} of={form.of} />
        {approval ? <p className="mb-4 text-[13px]">{t(`addonSettings.danger.${approval.danger}`)}</p> : null}
        {withPassword ? <ReauthFields id={id} reauth={reauth} errors={form.reauthErrors} disabled={form.saving} set={setReauth} /> : null}
      </form>
    </Drawer>
  );
}

function HostList({ hosts, of }: { hosts: WaitingHost[]; of: SettingFields }) {
  const uses = hosts.map(({ field }) => hostUse(fieldOf(of, field)));
  const linksAlone = uses.length > 0 && uses.every((use) => use.links && use.ports.length === 0);
  return (
    <>
      <p className="mb-3 text-[13px]">{t(linksAlone ? "addonSettings.approveLinksText" : "addonSettings.approveText")}</p>
      <ul className="mb-4 space-y-3 text-[13px]">
        {hosts.map(({ field, host }, i) => {
          const { ports, links } = uses[i]!;
          const said = [ports.length > 0 ? t("addonSettings.useEgress", { ports: ports.join(", ") }) : "", links ? t("addonSettings.useLinks") : ""].filter(Boolean);
          return (
            <li key={`${field} ${host}`} className="break-words">
              <b className="mono">{host}</b>
              <div className="text-xs text-[var(--ink-500)]">
                <bdi>{titleOf(fieldOf(of, field), field)}</bdi>
                {said.length > 0 ? `: ${said.join("; ")}` : null}
              </div>
            </li>
          );
        })}
      </ul>
    </>
  );
}

function ReauthFields({ id, reauth, errors, disabled, set }: { id: string; reauth: Reauth; errors: Refusal["reauth"]; disabled: boolean; set: (next: Reauth) => void }) {
  const me = useQuery(meQuery);
  return (
    <>
      <Field label={t("login.password")} htmlFor={`${id}-password`} error={errors.password}>
        <input id={`${id}-password`} type="password" className="input" value={reauth.password} disabled={disabled} autoComplete="current-password" aria-invalid={!!errors.password} onChange={(e) => set({ ...reauth, password: e.target.value })} />
      </Field>
      {me.data?.admin.totp_enabled ? (
        <Field label={t("settings.totpCode")} htmlFor={`${id}-totp`} error={errors.totp}>
          <input id={`${id}-totp`} className="input mono max-w-[160px] tracking-[0.2em]" inputMode="numeric" maxLength={6} value={reauth.totp} disabled={disabled} autoComplete="one-time-code" aria-invalid={!!errors.totp} onChange={(e) => set({ ...reauth, totp: e.target.value.trim() })} />
        </Field>
      ) : null}
    </>
  );
}
