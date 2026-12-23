import type { UseQueryResult } from "@tanstack/react-query";
import { Download, ExternalLink, Search, Star, Store, Wallet } from "lucide-react";
import { errorText } from "../../api/client";
import type { useAddons } from "../../api/hooks";
import { Button, EmptyState, ErrorState, Pill, Skeleton } from "../../components/ui";
import { t } from "../../i18n";
import { num } from "../../lib/format";
import { safeHref } from "../../lib/url";
import { useUrlSearchText } from "../../lib/url-search";
import { ADDON_KINDS, type AddonKind } from "../search";
import { actionLabel, catalogItems, catalogLoad, kindLabel, searchItems, type Item } from "./addons-catalog-model";
import { AddonsV3Section } from "./addons-catalog-v3";
import type { AddonActions } from "./addons-installed";
import { useInstallMarket, useInstallPayment, permLabel } from "./market-dialogs";
import { KIND_ICONS, actsAsAdmin, marketReady, queuedIds, sortPermissions, unofficial, type Market } from "./market-common";
import { KindChips, OriginMark } from "./market-parts";

/**
 * Both catalogs in one grid, the payment methods and the addons of protocol 2: searched and
 * filtered by kind (both kept in the URL), each card with what installing it means.
 */
export function CatalogTab({ market, pay, act, q, kind, onSearch }: CatalogTabProps) {
  const m = market.data;
  const p = pay.data;
  const { text, setText, clear } = useUrlSearchText(q, (next) => onSearch({ q: next.trim() ? next : undefined }));

  const { payFailed, marketFailed, loading } = catalogLoad(market, pay);
  const retry = () => {
    void pay.refetch();
    void market.refetch();
  };
  const queued = queuedIds(m, p);
  const items = catalogItems(m, p);
  const found = searchItems(items, q);
  const shown = kind ? found.filter((i) => i.kind === kind) : found;
  const counts = (k?: AddonKind) => (k ? found.filter((i) => i.kind === k).length : found.length);

  return (
    <>
      <CatalogSearch kind={kind} count={counts} loading={loading} onKind={(k) => onSearch({ kind: k })} text={text} setText={setText} />
      <AddonsV3Section tab="catalog" q={q} kind={kind} />
      {payFailed !== marketFailed && !loading ? <PartialBanner market={market} pay={pay} payFailed={payFailed} onRetry={retry} /> : null}
      {loading ? (
        <CatalogSkeleton />
      ) : payFailed && marketFailed ? (
        <section className="card glass">
          <ErrorState text={t("errors.api.catalog_unavailable")} onRetry={pay.isFetching || market.isFetching ? undefined : retry} />
        </section>
      ) : items.length === 0 ? (
        <section className="card glass">
          <EmptyState icon={Store} title={t("addons.catalogEmpty")} text={t("market.catalogEmptyText")} />
        </section>
      ) : shown.length === 0 ? (
        <NothingFound
          onReset={() => {
            clear();
            onSearch({ q: undefined, kind: undefined });
          }}
        />
      ) : (
        <ul className="addon-catalog" aria-label={t("addons.tabs.catalog")}>
          {shown.map((i, n) => (
            <CatalogCard key={`${i.kind === "payment" ? "p" : "m"}-${i.id}`} item={i} index={n} m={m} p={p} queued={queued.has(i.id)} act={act} />
          ))}
        </ul>
      )}
    </>
  );
}

type CatalogTabProps = {
  market: UseQueryResult<Market>;
  pay: ReturnType<typeof useAddons>;
  act: AddonActions;
  q: string;
  kind: AddonKind | undefined;
  onSearch: (next: { q?: string; kind?: AddonKind }) => void;
};

/** The kinds to filter the catalogs by, each with how many it holds, and the search over them. */
function CatalogSearch({ kind, count, loading, onKind, text, setText }: { kind: AddonKind | undefined; count: (k?: AddonKind) => number; loading: boolean; onKind: (k?: AddonKind) => void; text: string; setText: (text: string) => void }) {
  return (
    <div className="flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between">
      <KindChips kinds={ADDON_KINDS} value={kind} count={count} loading={loading} onChange={onKind} />
      <label className="search-field lg:max-w-[360px]">
        <Search size={16} aria-hidden />
        <input type="search" placeholder={t("addons.searchPlaceholder")} value={text} onChange={(e) => setText(e.target.value)} aria-label={t("addons.searchLabel")} />
      </label>
    </div>
  );
}

/** Nothing of the catalogs matches the search or the kind: the way back to all of it. */
function NothingFound({ onReset }: { onReset: () => void }) {
  return (
    <section className="card glass">
      <EmptyState search title={t("addons.nothingFound")} text={t("addons.nothingFoundText")}>
        <Button onClick={onReset}>{t("addons.resetSearch")}</Button>
      </EmptyState>
    </section>
  );
}

/** One catalog failed and the other did not: which one is missing, the error of its read when that failed, and a retry of both. */
function PartialBanner({ market, pay, payFailed, onRetry }: { market: UseQueryResult<Market>; pay: ReturnType<typeof useAddons>; payFailed: boolean; onRetry: () => void }) {
  return (
    <div className="banner warn flex-wrap" role="status">
      <span className="min-w-[min(100%,240px)] flex-1">
        {payFailed ? t("addons.partialPayments") : t("addons.partialMarket")}
        {pay.isError && !pay.data ? ` ${errorText(pay.error)}` : market.isError && !market.data ? ` ${errorText(market.error)}` : ""}
      </span>
      <Button size="sm" loading={pay.isFetching || market.isFetching} onClick={onRetry}>
        {t("common.retry")}
      </Button>
    </div>
  );
}

export function CatalogSkeleton() {
  return (
    <ul className="addon-catalog" aria-busy aria-label={t("common.loading")}>
      {[0, 1, 2, 3, 4, 5].map((i) => (
        <li key={i} className="addon-card card glass">
          <div className="flex items-center gap-3">
            <Skeleton style={{ height: 40, width: 40, borderRadius: 12 }} />
            <span className="flex min-w-0 flex-1 flex-col gap-2">
              <Skeleton style={{ height: 16, width: "60%", borderRadius: 8 }} />
              <Skeleton style={{ height: 12, width: "40%", borderRadius: 8 }} />
            </span>
          </div>
          <Skeleton style={{ height: 32, borderRadius: 8 }} />
          <Skeleton style={{ height: 32, width: 120, borderRadius: 10, marginTop: "auto" }} />
        </li>
      ))}
    </ul>
  );
}

export function CatalogCard({ item: i, index, m, p, queued, act }: { item: Item; index: number; m: Market | undefined; p: ReturnType<typeof useAddons>["data"]; queued: boolean; act: AddonActions }) {
  const install = useInstallPayment();
  const update = useInstallMarket();
  const Icon = i.kind === "payment" ? Wallet : KIND_ICONS[i.kind];
  const e = i.market;
  // An addon mikan revoked installs no more, from the registry or from a source of its repository.
  const blocked = i.kind === "payment" ? !p?.supported : !marketReady(m) || !!e?.origin?.revoked;
  const busy = install.isPending || update.isPending;
  const act1 = () => {
    if (!e) install.mutate(i.id);
    // Code mikan has not looked at goes in only through the dialog that asks the admin to
    // take the risk, an update as much as an install.
    else if (!i.installed || e.wider || unofficial(e)) act.approve(e);
    else update.mutate({ entry: e });
  };
  return (
    <li className="addon-card card glass reveal" style={{ "--i": Math.min(index, 8) } as React.CSSProperties}>
      <div className="flex items-start gap-3">
        <span className="addon-row-icon" aria-hidden>
          <Icon size={20} />
        </span>
        <div className="min-w-0 flex-1">
          <h3 className="addon-card-title">{i.name}</h3>
          <div className="mt-0.5 text-xs text-[var(--ink-500)]">
            {kindLabel(i.kind)} · <span className="num">v{i.version}</span>
          </div>
        </div>
      </div>
      {i.text ? <p className="addon-card-text">{i.text}</p> : null}
      <CardFacts item={i} />
      <CardFoot item={i} busy={busy} queued={queued} blocked={blocked} onAction={act1} act={act} />
    </li>
  );
}

/** Whose the addon is, how many permissions it asks for, its stars and downloads, and its links. */
function CardFacts({ item: i }: { item: Item }) {
  const e = i.market;
  const href = safeHref(i.homepage);
  const repo = safeHref(e?.origin?.repo);
  return (
    <div className="flex flex-wrap items-center gap-1">
      {e?.origin ? (
        <OriginMark origin={e.origin} />
      ) : (
        <span className="tag">{t("addons.official")}</span>
      )}
      {e ? <PermsPill perms={e.permissions} /> : null}
      {e?.stars ? (
        <span className="inline-flex items-center gap-1 text-xs text-[var(--ink-500)]" title={t("market.stars")}>
          <Star size={12} aria-hidden /> <span className="num">{num(e.stars)}</span>
        </span>
      ) : null}
      {e?.downloads ? (
        <span className="inline-flex items-center gap-1 text-xs text-[var(--ink-500)]" title={t("market.downloads")}>
          <Download size={12} aria-hidden /> <span className="num">{num(e.downloads)}</span>
        </span>
      ) : null}
      {repo ? (
        <a className="link-btn ml-1 inline-flex items-center gap-1 text-xs" href={repo} target="_blank" rel="noopener noreferrer">
          {t("market.repo")} <ExternalLink size={12} aria-hidden />
        </a>
      ) : null}
      {href && href !== repo ? (
        <a className="link-btn ml-1 inline-flex items-center gap-1 text-xs" href={href} target="_blank" rel="noopener noreferrer">
          {t("addons.homepage")} <ExternalLink size={12} aria-hidden />
        </a>
      ) : null}
    </div>
  );
}

/** How many permissions the addon asks for, a warning when they make it as good as an admin; their names in the hint. */
function PermsPill({ perms }: { perms: string[] }) {
  return (
    <span title={perms.length ? sortPermissions(perms).map(permLabel).join(", ") : undefined}>
      <Pill tone={actsAsAdmin(perms) ? "warn" : "off"}>{t("addons.permsBadge", { n: perms.length })}</Pill>
    </span>
  );
}

/** An installed addon's mark with a payment method's settings, or the button that installs the addon, updates it or shows what its new build asks for. */
function CardFoot({ item: i, busy, queued, blocked, onAction, act }: { item: Item; busy: boolean; queued: boolean; blocked: boolean; onAction: () => void; act: AddonActions }) {
  const wider = i.market?.wider;
  const action = actionLabel(i);
  return (
    <div className="addon-card-foot">
      {i.installed && !i.update ? (
        <>
          <Pill tone="ok">{t("addons.installed")}</Pill>
          {i.kind === "payment" ? (
            <Button size="sm" onClick={() => act.payment(i.id)}>
              {t("addons.configure")}
            </Button>
          ) : null}
        </>
      ) : (
        <>
          {i.installed ? <Pill tone={wider ? "warn" : "off"}>{wider ? t("market.widerReady") : t("market.updateReady")}</Pill> : <span />}
          <Button
            size="sm"
            variant={i.installed ? "glass" : "primary"}
            loading={busy || queued}
            disabled={blocked}
            onClick={onAction}
            aria-label={`${action}: ${i.name}`}
          >
            {queued ? t("addons.queued") : action}
          </Button>
        </>
      )}
    </div>
  );
}
