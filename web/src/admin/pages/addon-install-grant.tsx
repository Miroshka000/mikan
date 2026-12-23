// What an installed addon of v3 may do, and the drawer that changes it by the controls of the window of
// consent. The texts are the panel's; why the addon needs a permission is its author's.
import { Link } from "@tanstack/react-router";
import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { apiCodeText } from "../../api/client";
import { useEditAddonGrant, useTariffs, type AddonInstall } from "../../api/hooks";
import { Card } from "../../components/layout";
import { Drawer, DrawerFooter } from "../../components/overlay";
import { Refusals } from "../../components/refusals";
import { useToast } from "../../components/toast";
import { Button, Skeleton } from "../../components/ui";
import { t } from "../../i18n";
import { dateTime } from "../../lib/format";
import { localized } from "../../lib/localized";
import { useRecordDrawer } from "../../lib/opening";
import { NO_REAUTH, ReauthFields } from "../reauth-fields";
import { ContactsField } from "./addon-consent";
import { NO_CHOICES } from "./addon-consent-model";
import { DangerPill, ScopeList } from "./addon-consent-scopes";
import { editRefusalOf, narrowOnly, offerOf, readEdit, type EditRefusal, type GrantScope, type GrantView } from "./addon-install-model";
import { ShieldBanner } from "./market-parts";

export function RightsCard({ view, name, readOnly }: { view: AddonInstall; name: string; readOnly: boolean }) {
  const [asked, setAsked] = useState<true | null>(null);
  const drawer = useRecordDrawer(asked);
  const { grant } = view;
  if (!grant) {
    return (
      <Card title={t("addonInstall.rights.title")}>
        <p className="muted">{t("addonInstall.rights.none")}</p>
      </Card>
    );
  }
  return (
    <>
      <Card
        title={t("addonInstall.rights.title")}
        sub={t("addonInstall.rights.sub", { when: dateTime(grant.approved_at), version: grant.version })}
        aside={
          <div className="flex flex-wrap items-center gap-2">
            <DangerPill danger={grant.danger} />
            {readOnly || grant.scopes.length === 0 ? null : (
              <Button size="sm" onClick={() => setAsked(true)}>
                {t("addonInstall.rights.edit")}
              </Button>
            )}
          </div>
        }
      >
        <GrantBody grant={grant} />
      </Card>
      {drawer.record ? <GrantDrawer key={drawer.key} view={view} grant={grant} name={name} open={drawer.open} onClose={() => setAsked(null)} onClosed={drawer.onClosed} /> : null}
    </>
  );
}

function GrantBody({ grant }: { grant: GrantView }) {
  const given = grant.scopes.filter((s) => s.given);
  const others = grant.scopes.filter((s) => !s.given);
  return (
    <div className="flex flex-col gap-4 text-[13px]">
      {grant.state === "suspended" ? <ShieldBanner>{t("addonInstall.rights.suspended")}</ShieldBanner> : null}
      {grant.refused ? <ShieldBanner tone="err">{t("addonInstall.rights.refused", { why: apiCodeText(grant.refused) })}</ShieldBanner> : null}
      {grant.dev_until ? <ShieldBanner tone="err">{t("addonInstall.rights.devUntil", { until: dateTime(grant.dev_until) })}</ShieldBanner> : null}
      {given.length > 0 ? <Scopes title={t("addonInstall.rights.given")} scopes={given} /> : <p className="muted">{t("addonInstall.rights.none")}</p>}
      {others.length > 0 ? <Scopes title={t("addonInstall.rights.notGiven")} scopes={others} /> : null}
      {grant.contacts.window_days > 0 ? <p>{t("addonInstall.rights.contacts", { n: grant.contacts.window_days })}</p> : null}
      <Codes title={t("addonInstall.rights.events")} codes={grant.events} />
      {(["phase", "unsupported"] as const).map((reason) => (
        <Codes
          key={reason}
          title={`${t("addonInstall.rights.inactive")}: ${t(`addonInstall.rights.inactiveReason.${reason}`)}`}
          codes={grant.inactive.filter((w) => w.reason === reason).map((w) => w.scope ?? w.point ?? "")}
        />
      ))}
    </div>
  );
}

function Codes({ title, codes }: { title: string; codes: readonly string[] }) {
  if (codes.length === 0) return null;
  return (
    <div>
      <h3 className="mb-1 font-semibold">{title}</h3>
      <p className="mono text-xs break-words text-[var(--ink-500)]">{codes.join(", ")}</p>
    </div>
  );
}

function Scopes({ title, scopes }: { title: string; scopes: readonly GrantScope[] }) {
  return (
    <section>
      <h3 className="mb-2 font-semibold">{title}</h3>
      <ul className="flex flex-col gap-3">
        {scopes.map((s) => (
          <ScopeRow key={s.scope} s={s} />
        ))}
      </ul>
    </section>
  );
}

function ScopeRow({ s }: { s: GrantScope }) {
  const text = localized(s.text, "");
  const why = localized(s.why, "");
  return (
    <li className="panel-soft p-4">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-semibold">{localized(s.title, s.scope)}</span>
        {s.danger ? <DangerPill danger={s.danger} /> : null}
        <span className="mono text-xs text-[var(--ink-500)]">{s.scope}</span>
        <span className="ml-auto text-xs text-[var(--ink-500)]">{t(s.optional ? "addonInstall.rights.optional" : "addonInstall.rights.required")}</span>
      </div>
      {text ? <p className="mt-2 break-words">{text}</p> : null}
      {why ? (
        <p className="mt-1 text-xs break-words text-[var(--ink-500)]">
          {t("addonConsent.why")} <bdi>{why}</bdi>
        </p>
      ) : null}
      {!s.given && s.refused ? (
        <p className="mt-2 text-xs text-[var(--honey-600)]">
          {apiCodeText(s.refused)}{" "}
          {s.refused === "dev_mode_off" ? (
            <Link to="/settings" search={{ tab: "security" }} hash="addon-dev-mode" className="link-btn">
              {t("addonConsent.openDevMode")}
            </Link>
          ) : null}
        </p>
      ) : null}
    </li>
  );
}

type DrawerProps = { view: AddonInstall; grant: GrantView; name: string; open: boolean; onClose: () => void; onClosed: () => void };

function GrantDrawer({ view, grant, name, open, onClose, onClosed }: DrawerProps) {
  const id = useId();
  const tariffs = useTariffs();
  const form = useGrantForm(view, grant, name, onClose);
  const { offer, narrow, sending } = form;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    form.send();
  };
  const close = () => {
    if (!sending) onClose();
  };
  const choosing = { id, w: offer, draft: form.draft, errors: form.errors, disabled: sending, change: form.change };
  return (
    <Drawer
      wide
      open={open}
      onOpenChange={(v) => !v && close()}
      onClosed={onClosed}
      title={t("addonInstall.edit.title")}
      meta={`${name} · ${t("addonInstall.edit.sub")}`}
      footer={
        <DrawerFooter form={id} onCancel={close} loading={sending} disabled={!form.ready}>
          {t("addonInstall.edit.save")}
        </DrawerFooter>
      }
    >
      <form id={id} onSubmit={submit} noValidate className="flex flex-col gap-4 pt-1 text-[13px]">
        {form.isStale && open ? (
          <div className="banner warn" role="alert">
            <span className="min-w-0 flex-1">{t("addonInstall.edit.changed")}</span>
            <Button size="sm" onClick={form.loadAnew}>
              {t("addonInstall.edit.loadAnew")}
            </Button>
          </div>
        ) : null}
        <Refusals list={form.loose} className="" />
        {narrow ? <ShieldBanner>{t(`addonInstall.edit.narrowOnly.${narrow}`)}</ShieldBanner> : null}
        {/* Without the names of the tariffs a list of them would look gone. */}
        {tariffs.isPending ? (
          <Skeleton style={{ height: 200, borderRadius: 16 }} />
        ) : (
          <div key={form.loads}>
            <ScopeList choosing={choosing} />
            <ContactsField choosing={choosing} />
          </div>
        )}
        {form.withPassword ? <PasswordQuestion id={id} form={form} /> : null}
      </form>
    </Drawer>
  );
}

/** The password for what the admin gives. It appears at the foot of the form, so it comes into view. */
function PasswordQuestion({ id, form }: { id: string; form: ReturnType<typeof useGrantForm> }) {
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    box.current?.scrollIntoView({ block: "nearest" });
  }, []);
  return (
    <div ref={box}>
      <p className="mb-3">{t("addonInstall.edit.reauth")}</p>
      <ReauthFields id={id} reauth={form.reauth} errors={form.refusal?.reauth ?? {}} disabled={form.sending} set={form.setReauth} />
    </div>
  );
}

/**
 * The admin's change of the grant he saw: it goes with that grant's rev, so one changed since is loaded
 * anew first. Whether what he gives takes his password only the panel knows, so it is asked for once the
 * panel refuses for it.
 */
function useGrantForm(view: AddonInstall, grant: GrantView, name: string, onClose: () => void) {
  const toast = useToast();
  const save = useEditAddonGrant(view.iid);
  const tariffs = useTariffs();
  const [base, setBase] = useState(grant);
  const [draft, setDraft] = useState(NO_CHOICES);
  /** Counts the loads of the grant: the controls start anew. */
  const [loads, setLoads] = useState(0);
  const [refusal, setRefusal] = useState<EditRefusal>();
  const [withPassword, setWithPassword] = useState(false);
  const [reauth, setReauth] = useState(NO_REAUTH);
  const narrow = narrowOnly(view);
  const offer = offerOf(base, !!narrow, tariffs.data ?? []);
  const { edit, errors } = readEdit(offer, draft);
  const isStale = grant.rev !== base.rev || !!refusal?.changed;
  const ready = !isStale && Object.keys(edit).length > 0 && Object.keys(errors).length === 0 && (!withPassword || reauth.password !== "");

  const refused = (e: unknown) => {
    const why = editRefusalOf(e, offer);
    if (why.reauth.password || why.reauth.totp) {
      // The first refusal is the question itself: nothing was entered yet to be wrong.
      if (!withPassword) why.reauth = {};
      setWithPassword(true);
    }
    setRefusal(why);
  };
  const send = () => {
    if (!ready || save.isPending) return;
    setRefusal(undefined);
    save.mutate(
      { ...edit, rev: base.rev, password: reauth.password || undefined, totp: reauth.totp || undefined },
      {
        onSuccess: () => {
          toast.ok(t("addonInstall.edit.saved", { name }));
          onClose();
        },
        onError: refused,
        onSettled: save.reset, // forgets the password it sent
      },
    );
  };
  return {
    offer,
    narrow,
    draft,
    change: (next: typeof draft) => {
      setRefusal(undefined);
      setDraft(next);
    },
    errors: { ...refusal?.choices, ...errors },
    loose: refusal?.loose ?? [],
    refusal,
    withPassword,
    reauth,
    setReauth,
    isStale,
    loads,
    loadAnew: () => {
      setBase(grant);
      setDraft(NO_CHOICES);
      setRefusal(undefined);
      setLoads((n) => n + 1);
    },
    ready,
    send,
    sending: save.isPending,
  };
}
