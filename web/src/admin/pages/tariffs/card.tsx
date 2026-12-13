// A tariff's card on the Tariffs page: its name and sale, what it gives and includes, and what
// can be done with it.
import { Archive, Pencil, RefreshCcw } from "lucide-react";
import type { ReactNode } from "react";
import type { Tariff } from "../../../api/client";
import { Pill, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import { bytes, rubles } from "../../../lib/format";
import { modeOf } from "../user/device-mode";
import { giftNames, groupsText, resetLabel, serversText, tariffTerm, type TariffNames } from "./card-model";

/** What a card's buttons do with its tariff: open its form, ask which parts to apply, ask before archiving it. */
type CardActions = { edit: (tr: Tariff) => void; apply: (tr: Tariff) => void; archive: (tr: Tariff) => void };

export function TariffCard({
  tr,
  idx,
  selling,
  names,
  actions,
}: {
  tr: Tariff;
  /** Its place on the page, for the cards' staggered entrance. */
  idx: number;
  selling: boolean;
  names: TariffNames;
  actions: CardActions;
}) {
  return (
    <section className="card glass reveal flex flex-col" style={{ "--i": idx } as React.CSSProperties}>
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <h2 className="font-display text-xl font-medium tracking-tight">{tr.name}</h2>
          {tr.price_label ? <div className="mt-1 text-[13px] font-medium text-[var(--mikan-700)]">{tr.price_label}</div> : null}
          {tr.description ? <p className="mt-2 whitespace-pre-line text-[13px] text-[var(--ink-700)]">{tr.description}</p> : null}
          {selling && tr.on_sale ? (
            <div className="mt-2 flex flex-wrap items-center gap-2 text-xs text-[var(--ink-600)]">
              <Pill tone="ok">{t("tariffs.onSale")}</Pill>
              {tr.price_stars != null ? <span className="num">⭐ {tr.price_stars}</span> : null}
              {tr.price_rub != null ? <span className="num">{rubles(tr.price_rub)}</span> : null}
              {tr.terms.length > 1 ? <span>{t("tariffs.termsCount", { n: tr.terms.length })}</span> : null}
            </div>
          ) : null}
        </div>
        <CardButtons tr={tr} actions={actions} />
      </div>
      <TariffFacts tr={tr} names={names} />
    </section>
  );
}

/** The card's buttons: the tariff's form, which parts of it to apply to its subscriptions, and its archiving. */
function CardButtons({ tr, actions }: { tr: Tariff; actions: CardActions }) {
  return (
    <div className="flex gap-1">
      <button type="button" className="icon-btn" aria-label={t("tariffs.editLabel", { name: tr.name })} onClick={() => actions.edit(tr)}>
        <Pencil size={16} />
      </button>
      <button
        type="button"
        className="icon-btn"
        aria-label={t("tariffs.apply.labelOf", { name: tr.name })}
        title={tr.subscribers ? t("tariffs.apply.label") : t("tariffs.apply.none")}
        disabled={!tr.subscribers}
        onClick={() => actions.apply(tr)}
      >
        <RefreshCcw size={16} aria-hidden />
      </button>
      <button type="button" className="icon-btn" aria-label={t("tariffs.archiveLabel", { name: tr.name })} onClick={() => actions.archive(tr)}>
        <Archive size={16} />
      </button>
    </div>
  );
}

/** What the tariff gives, how many have it, and what it includes by name: the servers chosen, the groups' limits, the gifts. */
function TariffFacts({ tr, names }: { tr: Tariff; names: TariffNames }) {
  return (
    <dl className="mt-5 grid grid-cols-2 gap-3 text-xs text-[var(--ink-500)]">
      <Item label={t("users.colTraffic")} value={tr.traffic_limit != null ? bytes(tr.traffic_limit) : t("users.unlimited")} />
      <Item label={t("users.colExpiry")} value={tr.starts_on_connect && tr.duration_days ? t("tariffs.termFromConnect", { term: tariffTerm(tr) }) : tariffTerm(tr)} />
      <Item label={t("users.colDevices")} value={tr.device_limit != null ? (modeOf(tr) === "online" ? t("deviceMode.shortOnline", { n: tr.device_limit }) : String(tr.device_limit)) : t("users.unlimited")} />
      <Item label={t("tariffs.speed")} value={tr.speed_limit != null ? t("tariffs.speedShort", { n: tr.speed_limit }) : t("users.unlimited")} />
      {modeOf(tr) === "bound" && tr.ip_limit != null ? <Item label={t("tariffs.ipLimit")} value={t("tariffs.ipLimitShort", { n: tr.ip_limit })} /> : null}
      {tr.fup ? <Item label={t("tariffs.fup.title")} value={t("tariffs.fup.summary", { min: tr.fup.window_minutes ?? 60, n: tr.fup.tiers.length })} /> : null}
      {tr.boost ? <Item label={t("tariffs.boost.title")} value={tr.boost.unlimited ? t("tariffs.boost.summaryUnlimited") : t("tariffs.boost.summarySpeed", { n: tr.boost.speed_mbps ?? 0 })} /> : null}
      <Item label={t("tariffs.reset")} value={resetLabel(tr)} />
      <Item label={t("nav.users")} value={t("tariffs.subscribers", { n: tr.subscribers })} />
      {tr.traffic_limit != null && tr.carry_over !== "inherit" ? <Item label={t("tariffs.carry")} value={t(`tariffs.carryShort.${tr.carry_over}`)} /> : null}
      {tr.servers.all ? null : (
        <div className="col-span-2">
          <Item label={t("servers.label")} value={serversText(tr, names.nodes, names.inbounds) ?? <Skeleton style={{ width: 120, height: 14 }} />} />
        </div>
      )}
      {groupsText(tr, names.pools) ? (
        <div className="col-span-2">
          <Item label={t("pools.tariffLimits")} value={groupsText(tr, names.pools)} />
        </div>
      ) : null}
      {giftNames(tr, names.packages) ? (
        <div className="col-span-2">
          <Item label={t("tariffs.gifts")} value={giftNames(tr, names.packages)} />
        </div>
      ) : null}
    </dl>
  );
}

function Item({ label, value }: { label: string; value: ReactNode }) {
  return (
    <div>
      <dt>{label}</dt>
      <dd className="mt-0.5 text-sm font-medium text-[var(--ink-900)]">{value}</dd>
    </div>
  );
}
