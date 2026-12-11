// What the subscription page shows besides the page's own blocks: the notice of a page that has
// no subscription to show, the outlines of one that loads, and in the Mini App the switch between
// the account's subscriptions.
import { Button, Skeleton } from "../components/ui";
import { t } from "../i18n";
import { subRoot, tgMode } from "./net";
import type { TgSub } from "./types";

/**
 * The card of a page that shows no subscription: why. With onRetry it is a failure, which the
 * screen reader reads at once (role alert), and a retry.
 */
export function Notice({ title, text, onRetry }: { title: string; text: string; onRetry?: () => void }) {
  return (
    <section className="glass sub-card p-6 text-center" role={onRetry ? "alert" : undefined}>
      <h1 className="font-display text-xl font-medium">{title}</h1>
      <p className="mt-2 text-[13px] text-[var(--ink-500)]">{text}</p>
      {onRetry ? (
        <Button variant="primary" className="mt-4" onClick={onRetry}>
          {t("common.retry")}
        </Button>
      ) : null}
    </section>
  );
}

/** The page while its subscription loads: the outlines of its cards, under a word that it opens in the Mini App. */
export function PageLoading() {
  return (
    <>
      {tgMode ? (
        <p className="px-1 text-[13px] text-[var(--ink-500)]" role="status">
          {t("sub.tgLoading")}
        </p>
      ) : null}
      <Skeleton className="sub-card" style={{ height: 96 }} />
      <Skeleton className="sub-card" style={{ height: 140 }} />
      <Skeleton className="sub-card" style={{ height: 220 }} />
    </>
  );
}

/** The switch between the account's subscriptions, while it has more than one; onSwitch gets the address of the one picked. */
export function SubSwitch({ subs, subURL, onSwitch }: { subs: TgSub[]; subURL: string; onSwitch: (url: string) => void }) {
  return subs.length > 1 ? (
    <div className="flex gap-1 overflow-x-auto rounded-[14px] bg-[var(--hover)] p-1" role="group" aria-label={t("sub.link")}>
      {subs.map((s) => (
        <button
          key={s.token}
          type="button"
          aria-pressed={subURL.endsWith("/" + s.token)}
          onClick={() => onSwitch(subRoot + "/" + s.token)}
          className="h-8 shrink-0 rounded-[10px] px-3 text-xs font-semibold text-[var(--ink-600)] aria-pressed:bg-[var(--surface-solid)] aria-pressed:text-[var(--ink-900)] aria-pressed:shadow-sm"
        >
          {s.name}
        </button>
      ))}
    </div>
  ) : null;
}
