// What the mikan apps report of one node's protocols (#304): for each, how often it worked
// and how often it did not, how the checks failed, and by network: the operator and the
// region the app names, never an address. Below, the node's automatic changes, each with
// why the detector made it. The apps report on their own; the panel only sums.
import { Link } from "@tanstack/react-router";
import { Radar } from "lucide-react";
import { Fragment, useId, useState } from "react";
import type { Schemas } from "../../api/client";
import { useNodeAutoEvents, useNodeReports } from "../../api/hooks";
import { Drawer } from "../../components/overlay";
import { QueryBoundary } from "../../components/query";
import { Button, EmptyState, Pill, Segmented, Skeleton } from "../../components/ui";
import { t } from "../../i18n";
import { compareNetworks, failureItems, operatorParts, whyLines } from "../../lib/device-reports";
import { ago, dateTime, num } from "../../lib/format";
import { countryName } from "./node-check";

type Range = "1h" | "24h" | "7d";
type InboundReports = Schemas["InboundReports"];
type NetworkReports = Schemas["NetworkReports"];
type AutoEvent = Schemas["NodeAutoEvent"];

/** The networks a protocol shows before the admin asks for all of them. */
const NETWORKS_SHOWN = 8;

export function NodeReportsDrawer({ node, onClose }: { node: { id: number; name: string } | null; onClose: () => void }) {
  return (
    <Drawer open={!!node} onOpenChange={(v) => !v && onClose()} title={t("nodeReports.title")} meta={node?.name} wide>
      {/* A new node starts on the default period. */}
      {node ? <ReportsBody key={node.id} id={node.id} /> : null}
    </Drawer>
  );
}

function ReportsBody({ id }: { id: number }) {
  const [range, setRange] = useState<Range>("24h");
  const reports = useNodeReports(id, range);
  // Another period keeps the last one's list until it loads: shown faded, not as this period's.
  const stale = reports.isPlaceholderData;
  return (
    <div className="pt-5">
      <div className="flex justify-end">
        <Segmented
          label={t("dashboard.period")}
          value={range}
          onChange={setRange}
          options={[
            { value: "1h", label: t("nodeReports.range1h") },
            { value: "24h", label: t("dashboard.range24h") },
            { value: "7d", label: t("dashboard.range7d") },
          ]}
        />
      </div>
      {reports.data && !reports.data.on ? (
        <div className="banner warn mt-4 flex-wrap" role="status">
          <span className="min-w-[min(100%,240px)] flex-1">{t("nodeReports.off")}</span>
          <Link to="/settings" search={{ tab: "system" }} className="btn btn-glass btn-sm">
            {t("nodeReports.offLink")}
          </Link>
        </div>
      ) : null}
      <div className="mt-4" aria-busy={reports.isFetching}>
        <QueryBoundary
          query={reports}
          pending={
            <div className="flex flex-col gap-3" role="status" aria-busy aria-label={t("common.loading")}>
              {[0, 1].map((i) => (
                <Skeleton key={i} style={{ height: 160, borderRadius: 16 }} />
              ))}
            </div>
          }
        >
          {(data) =>
            data.inbounds.length === 0 ? (
              <EmptyState icon={Radar} title={t("nodeReports.emptyTitle")} text={t("nodeReports.emptyText")} />
            ) : (
              <>
                <ul className={stale ? "flex flex-col gap-3 opacity-60 transition-opacity" : "flex flex-col gap-3 transition-opacity"} aria-label={t("nodeReports.title")}>
                  {data.inbounds.map((x) => (
                    <InboundCard key={x.id} x={x} />
                  ))}
                </ul>
                <p className="mt-3 text-xs text-[var(--ink-500)]">{t("nodeReports.blockedHint")}</p>
              </>
            )
          }
        </QueryBoundary>
      </div>
      <p className="mt-2 text-xs text-[var(--ink-500)]">{t("nodeReports.note")}</p>
      <AutoChanges id={id} />
    </div>
  );
}

/** Items on a line, "a · b · c", that wrap between the items and never inside one. */
function Dotted({ items }: { items: string[] }) {
  return items.map((s, i) => (
    <Fragment key={s}>
      {i > 0 ? " · " : null}
      <span className="whitespace-nowrap">{s}</span>
    </Fragment>
  ));
}

/** One protocol of the node: its totals, how it failed, and by network. */
function InboundCard({ x }: { x: InboundReports }) {
  const c = x.counts;
  const failed = failureItems(c);
  return (
    <li className="panel-soft p-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h3 className="truncate text-[14px] font-semibold text-[var(--ink-900)]">{x.sub_name}</h3>
          <div className="mono truncate text-xs text-[var(--ink-500)]">{x.name}</div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Pill tone={c.ok > 0 ? "ok" : "off"}>{t("nodeReports.okN", { n: num(c.ok) })}</Pill>
          {c.failed > 0 ? <Pill tone="bad">{t("nodeReports.failedN", { n: num(c.failed) })}</Pill> : null}
          {c.blocked > 0 ? <Pill tone="warn">{t("nodeReports.blockedN", { n: num(c.blocked) })}</Pill> : null}
        </div>
      </div>
      <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-xs text-[var(--ink-500)]">
        {failed.length > 0 ? <span>{t("nodeReports.failures", { list: failed.join(" · ") })}</span> : null}
        {c.avg_ms ? <span className="num">{t("nodeReports.avgMs", { ms: num(c.avg_ms) })}</span> : null}
        {c.last_at ? (
          <span>
            <time dateTime={c.last_at} title={dateTime(c.last_at)}>
              {t("nodeReports.lastReport", { ago: ago(c.last_at) })}
            </time>
          </span>
        ) : null}
      </div>
      <NetworksTable name={x.sub_name} networks={x.networks} more={x.more ?? 0} />
    </li>
  );
}

/**
 * A protocol's reports by network, the most cut off first; a long list shows its first ones until asked.
 * more are the networks the panel counted and did not list, those of the fewest reports.
 */
function NetworksTable({ name, networks: list, more }: { name: string; networks: NetworkReports[]; more: number }) {
  const [all, setAll] = useState(false);
  const networks = [...list].sort(compareNetworks);
  const shown = all ? networks : networks.slice(0, NETWORKS_SHOWN);
  return (
    <>
      <div className="mt-3 overflow-x-auto">
        {/* Fixed columns: the protocols' tables line up one under another. A phone scrolls the table sideways. */}
        <table className="w-full min-w-[28rem] table-fixed text-left text-[13px]">
          <caption className="sr-only">{t("nodeReports.networks", { name })}</caption>
          <colgroup>
            <col className="w-[25%]" />
            <col className="w-[17%]" />
            <col className="w-[13%]" />
            <col className="w-[13%]" />
            <col className="w-[13%]" />
            <col className="w-[19%]" />
          </colgroup>
          <thead>
            <tr className="text-xs text-[var(--ink-500)]">
              <th scope="col" className="py-1.5 pr-3 font-medium">
                {t("nodeReports.operator")}
              </th>
              <th scope="col" className="py-1.5 pr-3 font-medium">
                {t("nodeReports.place")}
              </th>
              <th scope="col" className="py-1.5 pr-3 text-right font-medium">
                {t("nodeReports.ok")}
              </th>
              <th scope="col" className="py-1.5 pr-3 text-right font-medium">
                {t("nodeReports.failed")}
              </th>
              <th scope="col" className="py-1.5 pr-3 text-right font-medium">
                {t("nodeReports.blocked")}
              </th>
              <th scope="col" className="py-1.5 font-medium">
                {t("nodeReports.last")}
              </th>
            </tr>
          </thead>
          <tbody>
            {shown.map((n) => (
              <NetworkRow key={`${n.operator}|${n.country ?? ""}|${n.region ?? ""}`} n={n} />
            ))}
          </tbody>
        </table>
      </div>
      {networks.length > shown.length ? (
        <Button className="mt-2" size="sm" variant="ghost" onClick={() => setAll(true)}>
          {t("nodeReports.showAll", { n: networks.length })}
        </Button>
      ) : more > 0 ? (
        <p className="mt-2 text-xs text-[var(--ink-500)]">{t("nodeReports.moreNetworks", { n: more })}</p>
      ) : null}
    </>
  );
}

/** One network of a protocol: the operator with its code and how it failed, the place, the counts and the last report. */
function NetworkRow({ n }: { n: NetworkReports }) {
  const op = operatorParts(n);
  const more = [op.code, ...failureItems(n.counts)].filter(Boolean);
  const country = n.country || n.region?.slice(0, 2);
  return (
    <tr className="border-t border-[var(--hairline)] align-top">
      <td className="py-2 pr-3 break-words">
        <div className="text-[var(--ink-900)]">{op.name || t("nodeReports.unknownOperator")}</div>
        {more.length > 0 ? (
          <div className="text-xs text-[var(--ink-500)]">
            <Dotted items={more} />
          </div>
        ) : null}
      </td>
      <td className="py-2 pr-3 break-words">
        {country ? countryName(country) : t("nodeReports.unknownPlace")}
        {n.region ? <div className="text-xs whitespace-nowrap text-[var(--ink-500)]">{n.region}</div> : null}
      </td>
      <td className="num py-2 pr-3 text-right">{num(n.counts.ok)}</td>
      <td className={n.counts.failed > 0 ? "num py-2 pr-3 text-right text-[var(--berry-600)]" : "num py-2 pr-3 text-right"}>{num(n.counts.failed)}</td>
      <td className={n.counts.blocked > 0 ? "num py-2 pr-3 text-right text-[var(--honey-600)]" : "num py-2 pr-3 text-right"}>{num(n.counts.blocked)}</td>
      <td className="py-2 text-[var(--ink-500)]">
        {n.counts.last_at ? (
          <time dateTime={n.counts.last_at} title={dateTime(n.counts.last_at)}>
            {ago(n.counts.last_at)}
          </time>
        ) : null}
      </td>
    </tr>
  );
}

/** The node's latest automatic changes, newest first, with what the detector saw. */
function AutoChanges({ id }: { id: number }) {
  const events = useNodeAutoEvents(id);
  const heading = useId();
  return (
    <section className="mt-6 border-t border-[var(--hairline)] pt-5" aria-labelledby={heading}>
      <h3 id={heading} className="text-[15px] font-semibold text-[var(--ink-900)]">
        {t("nodeReports.changes")}
      </h3>
      <div className="mt-3" aria-busy={events.isFetching}>
        <QueryBoundary
          query={events}
          pending={
            <div className="flex flex-col gap-2" role="status" aria-busy aria-label={t("common.loading")}>
              {[0, 1, 2].map((i) => (
                <Skeleton key={i} style={{ height: 64, borderRadius: 16 }} />
              ))}
            </div>
          }
        >
          {(data) =>
            data.items.length === 0 ? (
              <p className="text-[13px] text-[var(--ink-500)]">{t("nodeReports.changesEmpty")}</p>
            ) : (
              <ul className="flex flex-col gap-2" aria-labelledby={heading}>
                {data.items.map((e) => (
                  <ChangeItem key={e.id} e={e} />
                ))}
              </ul>
            )
          }
        </QueryBoundary>
      </div>
    </section>
  );
}

/** One automatic change: when, which protocol, what it became and why. */
function ChangeItem({ e }: { e: AutoEvent }) {
  return (
    <li className="panel-soft p-3">
      <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
        <span className="min-w-0 truncate text-[13px] font-medium text-[var(--ink-900)]">{e.inbound || `#${e.inbound_id}`}</span>
        <time dateTime={e.at} title={dateTime(e.at)} className="shrink-0 text-xs text-[var(--ink-500)]">
          {ago(e.at)}
        </time>
      </div>
      <p className="mt-1 text-[13px] break-words">
        {t(e.kind === "port" ? "nodeReports.changePort" : "nodeReports.changeSni", { old: e.old, new: e.new })} · {t(`inbounds.reason.${e.reason}`)}
      </p>
      {whyLines(e.why).map((line) => (
        <p key={line} className="mt-1 text-xs text-[var(--ink-500)]">
          {line}
        </p>
      ))}
    </li>
  );
}
