// What came of the update of the addons to v3 (spec §16.8), under the card of the updates: which went over,
// which stopped or failed, what is left for the admin to decide on, and the button that closes it.
import { Link } from "@tanstack/react-router";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { api, codeText, unwrap } from "../../../api/client";
import { qk, useAddonInstalls, useAddonMigration, useAddonsV3, useDecideFoundKeys, useDismissAddonMigration, type AddonBrief, type AddonMigration } from "../../../api/hooks";
import { useSupportMode } from "../../../api/support";
import { CardHead } from "../../../components/layout";
import { Confirm, useConfirmAction } from "../../../components/overlay";
import { useToast } from "../../../components/toast";
import { Button, Pill } from "../../../components/ui";
import { t } from "../../../i18n";
import { dateTime } from "../../../lib/format";
import { localized } from "../../../lib/localized";
import { RetryMove } from "../addon-stopped";
import { decisionOf, foundKeys, inGroup, isShown, isTicked, isUndecided, kindText, nameOf, openBecause, otherFound, tickId, troubleOf, versionsOf, warningText, type FoundKey, type Moved, type Ticks } from "./addons-moved-model";

type NameOf = (iid: string) => string;

const CARD_ID = "addons-moved";

/** Nothing where no addon had to go over, and once the admin has closed it. */
export function AddonsMovedCard() {
  const m = useAddonMigration().data;
  return isShown(m) ? <MovedCard m={m} /> : null;
}

function MovedCard({ m }: { m: AddonMigration }) {
  const installs = useAddonInstalls(useAddonsV3()).data;
  const readOnly = useSupportMode() !== undefined;
  const card = useRef<HTMLElement>(null);
  // The card appears once it is read, after the router has scrolled to where a link leads.
  useEffect(() => {
    if (window.location.hash === `#${CARD_ID}`) card.current?.scrollIntoView();
  }, []);
  const name: NameOf = (iid) => nameOf(iid, installs);
  return (
    <section ref={card} id={CARD_ID} className="card glass reveal scroll-mt-24">
      <CardHead title={t("addonsMoved.title")} sub={releasesText(m)} />
      <div className="flex flex-col gap-5 text-[13px]">
        <Progress m={m} />
        <Addons m={m} installs={installs} name={name} readOnly={readOnly} />
        <Leftovers list={inGroup(m.addons, "leftover")} readOnly={readOnly} />
        <Webhooks m={m} name={name} />
        <Keys m={m} name={name} />
        <OtherCredentials m={m} name={name} />
        {m.old_backups ? <Part title={t("addonsMoved.backups")}>{t("addonsMoved.backupsText")}</Part> : null}
        {m.hidden.length > 0 ? <p className="muted">{t("addonsMoved.hidden", { what: m.hidden.map((part) => t(`addonsMoved.hiddenPart.${part}`)).join(", ") })}</p> : null}
        {readOnly ? null : <Dismiss m={m} />}
      </div>
    </section>
  );
}

function releasesText({ from_release: from, release, finished_at: at }: AddonMigration): string {
  return [[from, release].filter(Boolean).join(" → "), at ? dateTime(at) : ""].filter(Boolean).join(" · ");
}

function Part({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section>
      <h3 className="mb-2 font-semibold">{title}</h3>
      {children}
    </section>
  );
}

function Progress({ m }: { m: AddonMigration }) {
  if (m.state === "done" || m.state === "none") return null;
  return (
    <div className="banner warn items-start" role="status">
      <div className="min-w-0">
        <p>{t(`addonsMoved.state.${m.state}`)}</p>
        {m.code ? <p className="mt-1">{localized(m.text, m.code)}</p> : null}
      </div>
    </div>
  );
}

const GROUPS = ["failed", "pending", "moved", "stopped", "removed"] as const;

function Addons({ m, installs, name, readOnly }: { m: AddonMigration; installs: AddonBrief[] | undefined; name: NameOf; readOnly: boolean }) {
  return GROUPS.map((group) => {
    const list = inGroup(m.addons, group);
    if (list.length === 0) return null;
    return (
      <Part key={group} title={t(`addonsMoved.group.${group}`)}>
        {group === "stopped" ? <p className="mb-2 text-[var(--ink-500)]">{t("addonsMoved.stoppedText")}</p> : null}
        <ul className="row-list">
          {list.map((a) => (
            <MovedRow key={a.iid} a={a} trouble={troubleOf(a, installs)} name={name(a.iid)} readOnly={readOnly} />
          ))}
        </ul>
      </Part>
    );
  });
}

/** The outcomes that leave no installation to open: those not over yet, and those the admin has removed. */
const WITHOUT_CARD: readonly Moved["outcome"][] = ["pending", "leftover", "removed"];

function MovedRow({ a, trouble, name, readOnly }: { a: Moved; trouble: ReturnType<typeof troubleOf>; name: string; readOnly: boolean }) {
  const versions = versionsOf(a);
  return (
    <li className="py-2">
      <div className="flex flex-wrap items-center gap-2">
        {WITHOUT_CARD.includes(a.outcome) ? (
          <bdi className="font-medium break-words">{name}</bdi>
        ) : (
          <Link to="/addons/installed/$iid" params={{ iid: a.iid }} className="link-btn break-words">
            <bdi>{name}</bdi>
          </Link>
        )}
        {versions ? <span className="num text-[var(--ink-500)]">{versions}</span> : null}
        {a.outcome === "pending_consent" ? <Pill tone="warn">{t("addonInstall.state.pending_consent")}</Pill> : null}
        {a.outcome === "replaced" ? <Pill tone="ok">{t("addonsMoved.replaced")}</Pill> : null}
        {trouble ? <Pill tone="bad">{trouble.state}</Pill> : null}
        {a.orphan ? <Pill tone="off">{t("addonsMoved.orphan")}</Pill> : null}
        {a.outcome === "failed" && !readOnly ? (
          <span className="ml-auto">
            <RetryMove iid={a.iid} name={name} />
          </span>
        ) : null}
      </div>
      {a.code ? <p className="mt-1 text-[var(--berry-600)]">{localized(a.text, a.code)}</p> : null}
      {trouble?.why ? <p className="mt-1 text-[var(--berry-600)]">{trouble.why}</p> : null}
      {a.warnings.map((w, i) => (
        <p key={i} className="mt-1 break-words text-[var(--honey-600)]">
          {warningText(w)}
        </p>
      ))}
    </li>
  );
}

/** The settings of adapters the server has not had for long: with them the provider's keys lie in the panel. */
function Leftovers({ list, readOnly }: { list: Moved[]; readOnly: boolean }) {
  const dropping = useConfirmAction<Moved>({
    mutationFn: (a) => unwrap(api.DELETE("/api/v1/addon-migration/leftovers/{iid}", { params: { path: { iid: a.iid } } })),
    invalidate: [qk.addonMigration],
    title: (a) => t("addonsMoved.leftover.ask", { iid: a.iid }),
    text: () => t("addonsMoved.leftover.askText"),
    confirm: t("common.delete"),
    danger: true,
  });
  return (
    <>
      {list.length > 0 ? (
        <Part title={t("addonsMoved.leftover.title")}>
          <p className="mb-2 text-[var(--ink-500)]">{t("addonsMoved.leftover.text")}</p>
          <ul className="row-list">
            {list.map((a) => (
              <li key={a.iid} className="flex flex-wrap items-center gap-3 py-2">
                <bdi className="min-w-0 flex-1 font-medium break-words">{a.iid}</bdi>
                {readOnly ? null : (
                  <Button size="sm" variant="danger" aria-label={`${t("common.delete")}: ${a.iid}`} onClick={() => dropping.ask(a)}>
                    {t("common.delete")}
                  </Button>
                )}
              </li>
            ))}
          </ul>
        </Part>
      ) : null}
      {dropping.dialog}
    </>
  );
}

function Webhooks({ m, name }: { m: AddonMigration; name: NameOf }) {
  if (m.webhooks.length === 0) return null;
  return (
    <Part title={t("addonsMoved.webhooks.title")}>
      <p className="mb-2 text-[var(--ink-500)]">{t("addonsMoved.webhooks.text")}</p>
      <ul className="row-list">
        {m.webhooks.map((w) => (
          <li key={w.id} className="py-2 break-words">
            {w.name ? <span className="font-medium">{w.name} </span> : null}
            <span className="mono text-xs">{w.host}</span>
            {w.iid ? <span className="text-[var(--ink-500)]"> · {name(w.iid)}</span> : null}
            {w.unresolved ? <p className="mt-1 text-[var(--honey-600)]">{t("addonsMoved.webhooks.unresolved")}</p> : null}
          </li>
        ))}
      </ul>
      <Link to="/settings/webhooks" className="link-btn">
        {t("addonsMoved.webhooks.open")}
      </Link>
    </Part>
  );
}

const KEY_TONE = { pending: "warn", open: "off", revoked: "ok", kept: "off", gone: "off" } as const;

/** The keys of the API the addons had, or that were used from this server: the admin revokes them or keeps them. */
function Keys({ m, name }: { m: AddonMigration; name: NameOf }) {
  const toast = useToast();
  const decide = useDecideFoundKeys();
  const [ticks, setTicks] = useState<Ticks>({});
  const [asked, setAsked] = useState(false);
  const keys = foundKeys(m.found);
  if (keys.length === 0) return null;
  const { revoke, keep } = decisionOf(keys, ticks);
  const send = (body: { revoke?: number[]; keep?: number[] }) =>
    decide.mutate(body, {
      onSuccess: () => {
        setAsked(false);
        toast.ok(t(body.revoke ? "addonsMoved.keys.revoked" : "addonsMoved.keys.keptAll"));
      },
      onError: (e) => toast.error(codeText(e)),
    });
  return (
    <Part title={t("addonsMoved.keys.title")}>
      <p className="mb-2 text-[var(--ink-500)]">{t("addonsMoved.keys.text")}</p>
      <ul className="row-list">
        {keys.map((k) => (
          <KeyRow key={tickId(k)} k={k} name={name} ticked={isTicked(k, ticks)} disabled={decide.isPending} onTick={(on) => setTicks((all) => ({ ...all, [tickId(k)]: on }))} />
        ))}
      </ul>
      {keys.some(isUndecided) ? (
        <div className="mt-3 flex flex-wrap gap-2">
          <Button size="sm" variant="danger" disabled={revoke.length === 0 || decide.isPending} onClick={() => setAsked(true)}>
            {t("addonsMoved.keys.revoke")}
          </Button>
          <Button size="sm" disabled={keep.length === 0 || decide.isPending} loading={decide.isPending && !asked} onClick={() => send({ keep })}>
            {t("addonsMoved.keys.keep")}
          </Button>
        </div>
      ) : null}
      <Confirm
        open={asked}
        onOpenChange={(open) => !decide.isPending && setAsked(open)}
        title={t("addonsMoved.keys.ask")}
        text={t("addonsMoved.keys.askText")}
        confirm={t("addonsMoved.keys.revoke")}
        danger
        loading={decide.isPending}
        onConfirm={() => send({ revoke })}
      />
    </Part>
  );
}

function KeyRow({ k, name, ticked, disabled, onTick }: { k: FoundKey; name: NameOf; ticked: boolean; disabled: boolean; onTick: (on: boolean) => void }) {
  const places = k.places.map(({ iid, source }) => t(`addonsMoved.found.${source}`, { name: iid ? name(iid) : "" }));
  return (
    <li className="py-2">
      <label className="flex items-start gap-3">
        {isUndecided(k) ? <input type="checkbox" className="check mt-0.5 shrink-0" checked={ticked} disabled={disabled} onChange={(e) => onTick(e.target.checked)} /> : null}
        <span className="min-w-0 flex-1 break-words">
          <span className="font-medium">{k.name || t("addonsMoved.keys.nameless")}</span> {k.prefix ? <span className="mono text-xs">{k.prefix}…</span> : null}{" "}
          {k.scope ? <span className="tag">{scopeText(k.scope)}</span> : null}
          <span className="block text-xs text-[var(--ink-500)]">{[...new Set(places)].join("; ")}</span>
        </span>
        <Pill tone={KEY_TONE[k.state]}>{t(`addonsMoved.keys.state.${k.state}`)}</Pill>
      </label>
    </li>
  );
}

const scopeText = (scope: string): string => t(scope === "full" ? "apiPage.scopeFull" : scope === "subscription" ? "apiPage.scopeSubscription" : "apiPage.scopeRead");

/** What else of the panel's the addons had: the panel revokes none of it, so it says where the admin does. */
function OtherCredentials({ m, name }: { m: AddonMigration; name: NameOf }) {
  const list = otherFound(m.found);
  if (list.length === 0) return null;
  return (
    <Part title={t("addonsMoved.others.title")}>
      <p className="mb-2 text-[var(--ink-500)]">{t("addonsMoved.others.text")}</p>
      <ul className="row-list">
        {list.map(({ kind, iids }) => (
          <li key={kind} className="py-2 break-words">
            <span className="font-medium">{kindText(kind)}</span>
            {iids.length > 0 ? <span className="text-[var(--ink-500)]"> · {iids.map(name).join(", ")}</span> : null}
            {kind === "bot_token" ? <p className="mt-1">{t("addonsMoved.others.botToken")}</p> : null}
            {kind === "webhook_secret" ? (
              <p className="mt-1">
                {t("addonsMoved.others.webhookSecret")}{" "}
                <Link to="/settings/webhooks" className="link-btn">
                  {t("addonsMoved.webhooks.open")}
                </Link>
              </p>
            ) : null}
          </li>
        ))}
      </ul>
    </Part>
  );
}

function Dismiss({ m }: { m: AddonMigration }) {
  const toast = useToast();
  const dismiss = useDismissAddonMigration();
  const why = openBecause(m);
  return (
    <div className="flex flex-wrap items-center gap-3">
      <Button size="sm" disabled={!!why} loading={dismiss.isPending} onClick={() => dismiss.mutate(undefined, { onError: (e) => toast.error(codeText(e)) })}>
        {t("addonsMoved.dismiss")}
      </Button>
      {why ? <span className="text-[var(--ink-500)]">{t(`addonsMoved.open.${why}`)}</span> : null}
    </div>
  );
}

/** Among the addons: that there is a summary to read, or that the move waits for the server. */
export function AddonsMovedNotice() {
  const m = useAddonMigration().data;
  if (!isShown(m)) return null;
  const isWaiting = m.state === "waiting_host";
  return (
    <div className={`banner ${isWaiting ? "warn" : "info"} flex-wrap`} role="status">
      <span className="min-w-[min(100%,240px)] flex-1">{t(m.state === "done" || m.state === "none" ? "addonsMoved.notice" : `addonsMoved.state.${m.state}`)}</span>
      <Link to="/settings" search={{ tab: "system" }} hash={CARD_ID} className="link-btn">
        {t("addonsMoved.noticeOpen")}
      </Link>
    </div>
  );
}
