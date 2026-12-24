// The window of consent of an addon of v3: exactly what the panel says of a version, the admin's
// choices, which only narrow it, and his approval, which installs it, updates it or rolls it back.
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from "react";
import type { Schemas } from "../../api/client";
import { consentQuery, useApproveAddon, useBotHolder, type ConsentTarget } from "../../api/hooks";
import { useSupportMode } from "../../api/support";
import { Drawer, DrawerFooter } from "../../components/overlay";
import { Refusals } from "../../components/refusals";
import { useToast } from "../../components/toast";
import { Button, ErrorState, Field, Skeleton } from "../../components/ui";
import { t } from "../../i18n";
import { useDebounced } from "../../lib/debounce";
import { same } from "../../lib/draft";
import { dateTime } from "../../lib/format";
import { useRecordDrawer } from "../../lib/opening";
import { ReauthFields } from "../reauth-fields";
import { BuildFacts, Changes, Contributions, ImageOrigin, Outside, Pairs, Suspension, Unfilled } from "./addon-consent-facts";
import {
  answersFor,
  approvalOf,
  consentRefusalOf,
  errorPaths,
  isAnswered,
  looseChoices,
  NO_ANSWERS,
  NO_CHOICES,
  readChoices,
  STOPPED,
  type Answers,
  type ConsentDraft,
  type ConsentRefusal,
  type ConsentWindow,
} from "./addon-consent-model";
import { DangerPill, ScopeList, type Choosing } from "./addon-consent-scopes";
import { holderLabel } from "./addon-holder-model";
import { approvedText } from "./addon-install-model";
import { PreviousChoice, PreviousFacts } from "./addon-previous";
import { ShieldBanner, Tick } from "./market-parts";

type Installed = Schemas["AddonInstallView"];

/**
 * The window of `target`, shut while it is null. Each opening starts anew, the password included. The
 * page keeps the target it gives: another object is another opening. A version signed by another key of
 * the publisher does not update the installation it was asked for: at the admin's word it is asked for
 * as a new one, whose window offers him the data of that installation (spec §2.6).
 */
export function AddonConsentDrawer({ target, onClose, onApproved }: { target: ConsentTarget | null; onClose: () => void; onApproved?: (view: Installed) => void }) {
  const drawer = useRecordDrawer(target);
  const [anew, setAnew] = useState<ConsentTarget>();
  const { record } = drawer;
  if (!record) return null;
  const isAnew = anew === record;
  return (
    <ConsentDrawer
      key={`${drawer.key}${isAnew ? " anew" : ""}`}
      target={isAnew ? { ...record, iid: undefined } : record}
      open={drawer.open}
      onClose={onClose}
      onClosed={drawer.onClosed}
      onApproved={onApproved}
      onAnew={() => setAnew(record)}
    />
  );
}

type ConsentDrawerProps = { target: ConsentTarget; open: boolean; onClose: () => void; onClosed: () => void; onApproved?: (view: Installed) => void; onAnew: () => void };

function ConsentDrawer({ target, open, onClose, onClosed, onApproved, onAnew }: ConsentDrawerProps) {
  const id = useId();
  const readOnly = useSupportMode() !== undefined;
  const consent = useConsent(target);
  const approval = useApproval(target, consent, (view) => {
    onApproved?.(view);
    onClose();
  });
  const { w } = consent;
  const isOtherKey = !!target.iid && OTHER_KEY.includes(consent.failed?.code ?? "");
  // An approval on its way is not taken back by shutting the window: its answer has to be seen.
  const close = () => {
    if (!approval.sending) onClose();
  };
  const submit = (e: FormEvent) => {
    e.preventDefault();
    approval.send();
  };
  return (
    <Drawer
      wide
      open={open}
      onOpenChange={(v) => !v && close()}
      onClosed={onClosed}
      title={w?.name || w?.ref || t("addonConsent.title")}
      meta={w ? `${w.ref} · v${w.version}` : undefined}
      footer={
        w && !readOnly ? (
          <DrawerFooter form={id} onCancel={close} loading={approval.sending} disabled={!approval.ready}>
            {t(w.installed_version ? "addonConsent.approve" : "addonConsent.install")}
          </DrawerFooter>
        ) : undefined
      }
    >
      {w ? (
        <form id={id} onSubmit={submit} noValidate className="flex flex-col gap-5 pt-1 text-[13px]" aria-busy={!consent.current}>
          <WindowBody id={id} w={w} consent={consent} approval={approval} target={target} readOnly={readOnly} />
        </form>
      ) : consent.failed ? (
        <>
          <ErrorState text={consent.failed.text ?? t("errors.server")} onRetry={isOtherKey ? undefined : consent.retry} />
          <div className="text-center">
            <RefusalHelp refusal={consent.failed} target={target} />
            {isOtherKey && !readOnly ? <Button onClick={onAnew}>{t("addonConsent.anew")}</Button> : null}
          </div>
        </>
      ) : (
        <div aria-busy aria-label={t("common.loading")} className="flex flex-col gap-4">
          <Skeleton style={{ height: 120, borderRadius: 16 }} />
          <Skeleton style={{ height: 200, borderRadius: 16 }} />
        </div>
      )}
    </Drawer>
  );
}

/** The refusals of a version whose key does not follow the one of the installation. */
const OTHER_KEY = ["publisher_mismatch", "publisher_revoked"];

type Consent = ReturnType<typeof useConsent>;

/**
 * The window with the admin's choices. A draft that stands still is asked of the panel, unless
 * something in it is wrong; the last window stays in sight meanwhile. `current`: it is the window of
 * the draft as it stands, which alone may be approved.
 */
function useConsent(target: ConsentTarget) {
  const [draft, setDraft] = useState<ConsentDraft>(NO_CHOICES);
  const [asked, setAsked] = useState<Schemas["ConsentChoices"]>({});
  const [w, setWindow] = useState<ConsentWindow>();
  /** Counts the times the choices were dropped: the controls start anew. */
  const [resets, setResets] = useState(0);
  const query = useQuery(consentQuery(target, asked));
  const settled = useDebounced(draft);
  const live = w && readChoices(w, draft);
  if (query.data && query.data !== w) setWindow(query.data); // while rendering, as useDraft does
  if (w && settled === draft && live && Object.keys(live.errors).length === 0 && !same(live.choices, asked)) setAsked(live.choices);
  const failed = query.isError ? consentRefusalOf(query.error) : undefined;
  return {
    w,
    asked,
    draft,
    setDraft,
    resets,
    reset: () => {
      setDraft(NO_CHOICES);
      setResets((n) => n + 1);
    },
    errors: { ...failed?.choices, ...live?.errors },
    failed,
    current: !!live && Object.keys(live.errors).length === 0 && settled === draft && same(live.choices, asked) && query.data === w && !query.isFetching && !query.isError,
    retry: () => void query.refetch(),
  };
}

/** The admin's answers to what the panel asks besides the choices, and the approval itself. */
function useApproval(target: ConsentTarget, consent: Consent, done: (view: Installed) => void) {
  const toast = useToast();
  const approve = useApproveAddon(target);
  const [said, setAnswers] = useState<Answers>(NO_ANSWERS);
  const [refusal, setRefusal] = useState<ConsentRefusal>();
  const { w } = consent;
  const answers = w ? answersFor(w, consent.draft, said) : said;
  const withPassword = !!w?.requires_reauth || !!refusal?.reauth.password || !!refusal?.reauth.totp;
  const ready = !!w && consent.current && isAnswered(w, answers, withPassword);
  const refused = (e: unknown) => {
    const why = consentRefusalOf(e);
    setRefusal(why);
    if (why.holder) setAnswers((a) => ({ ...a, holder: why.holder, takeHolder: false }));
    if (why.changed) {
      // What he agreed to is no longer what is asked.
      setAnswers((a) => ({ ...a, ack: false, data: undefined, takeHolder: false, password: "", totp: "" }));
      consent.retry();
    }
  };
  const send = () => {
    if (!ready || approve.isPending) return;
    setRefusal(undefined);
    approve.mutate(approvalOf(w, consent.asked, answers), {
      onSuccess: (view) => {
        toast.ok(approvedText(view, w.name || w.ref, w.version));
        done(view);
      },
      onError: refused,
      onSettled: approve.reset, // forgets the body it sent, the password in it
    });
  };
  return { answers, setAnswers, refusal, setRefusal, withPassword, ready, send, sending: approve.isPending };
}

type Approval = ReturnType<typeof useApproval>;

function WindowBody({ id, w, consent, approval, target, readOnly }: { id: string; w: ConsentWindow; consent: Consent; approval: Approval; target: ConsentTarget; readOnly: boolean }) {
  const { refusal } = approval;
  const errors = { ...refusal?.choices, ...consent.errors };
  const disabled = readOnly || approval.sending;
  const choosing: Choosing = {
    id,
    w,
    draft: consent.draft,
    errors,
    disabled,
    change: (draft) => {
      approval.setRefusal(undefined);
      consent.setDraft(draft);
    },
  };
  const loose = [...looseChoices(errors, w), consent.failed?.text, refusal?.text].filter((text): text is string => !!text);
  return (
    <>
      {refusal?.changed ? <ChangedNote /> : null}
      <Suspension suspended={w.suspended} />
      <BuildFacts w={w} />
      <ImageOrigin build={w.build} />
      <Changes w={w} />
      <Unfilled unfilled={w.unfilled} />
      <PreviousFacts w={w} />
      <section key={consent.resets}>
        <div className="mb-3 flex flex-wrap items-center gap-2">
          <h3 className="font-semibold">{t("addonConsent.scopes")}</h3>
          {w.scopes.length > 0 ? <DangerPill danger={w.danger} /> : null}
          {consent.draft === NO_CHOICES || disabled ? null : (
            <Button size="sm" className="ml-auto" onClick={consent.reset}>
              {t("addonConsent.reset")}
            </Button>
          )}
        </div>
        {w.scopes.length > 0 ? <ScopeList choosing={choosing} /> : <p className="text-[var(--ink-500)]">{t("addonConsent.noScopes")}</p>}
        <ContactsField choosing={choosing} />
      </section>
      {w.dev_until ? <ShieldBanner tone="err">{t("addonConsent.devUntil", { until: dateTime(w.dev_until) })}</ShieldBanner> : null}
      <Pairs pairs={w.pairs} />
      <Outside w={w} />
      <Contributions w={w} />
      {loose.length > 0 ? (
        <div>
          <Refusals list={loose} className="mb-2" />
          <RefusalHelp refusal={refusal ?? consent.failed} target={target} />
          {consent.failed ? (
            <Button size="sm" onClick={consent.retry}>
              {t("common.retry")}
            </Button>
          ) : null}
        </div>
      ) : null}
      {readOnly ? <p className="muted">{t("addonConsent.readOnly")}</p> : <AnswerFields id={id} w={w} approval={approval} />}
    </>
  );
}

/** The approval was refused at the foot of the window; what has changed is read again from its top. */
function ChangedNote() {
  const note = useRef<HTMLDivElement>(null);
  useEffect(() => {
    note.current?.scrollIntoView({ block: "nearest" });
  }, []);
  return (
    <div ref={note} className="banner warn" role="alert">
      {t("addonConsent.changed")}
    </div>
  );
}

/** How long after they wrote to the bot people stay contacts of the addon. */
export function ContactsField({ choosing }: { choosing: Choosing }) {
  const { id, w, draft, errors, disabled, change } = choosing;
  const { contacts } = w;
  if (!contacts) return null;
  const error = errors[errorPaths.contacts];
  return (
    <div className="mt-4">
      <Field label={t("addonConsent.contacts")} htmlFor={`${id}-contacts`} hint={t("addonConsent.contactsHint", { max: contacts.max_days })} error={error}>
        <input id={`${id}-contacts`} className="input mono max-w-[120px]" inputMode="numeric" autoComplete="off" value={draft.contacts ?? String(contacts.window_days)} disabled={disabled} aria-invalid={!!error} onChange={(e) => change({ ...draft, contacts: e.target.value })} />
      </Field>
      {contacts.why ? (
        <p className="text-xs break-words text-[var(--ink-500)]">
          {t("addonConsent.why")} <bdi>{contacts.why}</bdi>
        </p>
      ) : null}
    </div>
  );
}

/** What the panel asks of the admin before it takes his approval. */
function AnswerFields({ id, w, approval }: { id: string; w: ConsentWindow; approval: Approval }) {
  const { answers, setAnswers, refusal, withPassword, sending } = approval;
  const set = (change: Partial<Answers>) => setAnswers((a) => ({ ...a, ...change }));
  return (
    <div>
      {w.requires_ack ? (
        <>
          <ShieldBanner tone="err">{t(`addonConsent.unchecked.${w.tier === "local" ? "local" : "other"}`)}</ShieldBanner>
          <Tick checked={answers.ack} disabled={sending} onChange={(ack) => set({ ack })}>
            {t("addonConsent.ack")}
          </Tick>
          {refusal?.ack ? (
            <p role="alert" className="mt-1 text-xs text-[var(--berry-600)]">
              {refusal.ack}
            </p>
          ) : null}
        </>
      ) : null}
      <PreviousChoice id={id} w={w} said={answers.data} disabled={sending} onChange={(data) => set({ data })} />
      {answers.holder ? <HolderAnswer holder={answers.holder} taken={!!answers.takeHolder} disabled={sending} onChange={(takeHolder) => set({ takeHolder })} /> : null}
      {withPassword ? (
        <div className="mt-4">
          <p className="mb-3">{t("addonConsent.reauth")}</p>
          <ReauthFields id={id} reauth={answers} errors={refusal?.reauth ?? {}} disabled={sending} set={({ password, totp }) => set({ password, totp })} />
        </div>
      ) : null}
      {w.ready ? null : <p className="mt-4 text-[var(--honey-600)]">{t("addonConsent.notReady")}</p>}
    </div>
  );
}

/** The bot has another holder: whether this addon takes it from him. */
function HolderAnswer({ holder, taken, disabled, onChange }: { holder: string; taken: boolean; disabled: boolean; onChange: (taken: boolean) => void }) {
  const now = useBotHolder().data?.holder;
  return (
    <div className="mt-4">
      <p className="banner warn" role="alert">
        {t("addonConsent.takeHolder", { holder: now?.iid === holder ? holderLabel(now) : holder })}
      </p>
      <Tick checked={taken} disabled={disabled} onChange={onChange}>
        {t("addonConsent.takeHolderAck")}
      </Tick>
    </div>
  );
}

/** What of the manifest or the server a refusal is about, and the way to the developer mode where that is what it takes. */
function RefusalHelp({ refusal, target }: { refusal: ConsentRefusal | undefined; target: ConsentTarget }): ReactNode {
  if (!refusal) return null;
  const needsDevMode = refusal.code === "dev_mode_off" || (refusal.code === "tier_denied" && target.kind === "local");
  return (
    <>
      {refusal.about ? <p className="mono mb-2 text-xs break-all text-[var(--ink-500)]">{refusal.about}</p> : null}
      {needsDevMode ? (
        <Link to="/settings" search={{ tab: "security" }} hash="addon-dev-mode" className="link-btn text-[13px]">
          {t("addonConsent.openDevMode")}
        </Link>
      ) : null}
      {refusal.code === STOPPED ? <StoppedLink iid={target.iid} /> : null}
    </>
  );
}

/** The way to where the addon is started. The admin's own manifest may name no installation: it is among the installed ones then. */
function StoppedLink({ iid }: { iid: string | undefined }) {
  return iid ? (
    <Link to="/addons/installed/$iid" params={{ iid }} className="link-btn text-[13px]">
      {t("addonConsent.openStopped")}
    </Link>
  ) : (
    <Link to="/addons" className="link-btn text-[13px]">
      {t("addonConsent.openStopped")}
    </Link>
  );
}
