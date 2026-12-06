// The routes of a node's SNI router (#352): which name goes to which protocol behind the shared
// 443 and how that protocol is now, so its camouflage is seen in the panel and not in the logs.
import { useId, type ReactNode } from "react";
import type { Schemas } from "../../../api/client";
import { useInbounds } from "../../../api/hooks";
import { Button, Pill, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import { hostPort, listenerError } from "../inbound/shared";
import { sniPlan, type FrontPage, type SniFallback, type SniName, type SniRoute, type SniTarget } from "./edit-model";

type Node = Schemas["NodeInfo"];
type Inbound = Schemas["InboundView"];

/** Where the routed protocols listen: on the node's loopback, behind the router. */
const LOOPBACK = "127.0.0.1";
const SKELETON_ROWS = 2;

/** The table's columns by their names, which a stacked row on a phone shows beside each cell. */
type Columns = { name: string; protocol: string; target: string; status: string };

const columnsOf = (): Columns => ({
  name: t("nodes.edit.sni.colName"),
  protocol: t("nodes.edit.sni.colProtocol"),
  target: t("nodes.edit.sni.colTarget"),
  status: t("nodes.edit.sni.colStatus"),
});

/** page: the front page the form has now. The summary shows while the form's router is on, saved or not. */
export function SniSummary({ node, page }: { node: Node; page: FrontPage }) {
  const inbounds = useInbounds();
  const titleId = useId();
  return (
    <section className="mt-2" aria-labelledby={titleId}>
      <h4 id={titleId} className="switch-row-title">
        {t("nodes.edit.sni.title")}
      </h4>
      <p className="switch-row-sub mb-3">{t("nodes.edit.sni.lead")}</p>
      {node.sni_router ? null : (
        <p className="mb-3 text-xs text-[var(--honey-600)]" role="status">
          {t("nodes.edit.sni.unsaved")}
        </p>
      )}
      {inbounds.data ? (
        <Routes node={node} page={page} inbounds={inbounds.data} />
      ) : inbounds.isError ? (
        <div className="flex flex-wrap items-center gap-3 text-[13px] text-[var(--berry-600)]" role="alert">
          <span>{t("common.loadFailed")}</span>
          <Button size="sm" variant="ghost" loading={inbounds.isFetching} onClick={() => void inbounds.refetch()}>
            {t("common.retry")}
          </Button>
        </div>
      ) : (
        <div className="flex flex-col gap-2" role="status" aria-busy="true" aria-label={t("common.loading")}>
          {Array.from({ length: SKELETON_ROWS }, (_, i) => (
            <Skeleton key={i} style={{ height: 40 }} />
          ))}
        </div>
      )}
    </section>
  );
}

/** No protocol behind the shared 443 yet: how one gets there. */
function NoRoutes() {
  return (
    <div className="panel-soft p-4">
      <p className="text-[13px] font-medium text-[var(--ink-900)]">{t("nodes.edit.sni.emptyTitle")}</p>
      <p className="mt-1 text-xs text-[var(--ink-500)]">{t("nodes.edit.sni.emptyText", { switch: t("inbounds.sni443.title") })}</p>
    </div>
  );
}

function Routes({ node, page, inbounds }: { node: Node; page: FrontPage; inbounds: Inbound[] }) {
  const plan = sniPlan(node, inbounds, page);
  if (plan.routes.length === 0) return <NoRoutes />;
  const cols = columnsOf();
  const span = Object.keys(cols).length;
  // A table while the drawer is wide enough; on a phone each row stacks, its cells named by the
  // column. The roles keep it a table for a screen reader once its display is no table's.
  return (
    <div className="@container">
      <table role="table" className="w-full text-left text-[13px] @max-sm:block">
        <caption className="sr-only">{t("nodes.edit.sni.title")}</caption>
        <thead role="rowgroup" className="@max-sm:sr-only">
          <tr role="row" className="text-xs text-[var(--ink-500)]">
            {Object.values(cols).map((c) => (
              <th key={c} role="columnheader" scope="col" className="py-2 pr-3 font-medium last:pr-0">
                {c}
              </th>
            ))}
          </tr>
        </thead>
        <tbody role="rowgroup" className="@max-sm:block">
          {plan.routes.map((r) => (
            <RouteRows key={r.inbound.id} route={r} cols={cols} span={span} />
          ))}
        </tbody>
        <tbody role="rowgroup" className="@max-sm:block">
          <tr role="row" className="border-t border-[var(--hairline)] @max-sm:block">
            <th role="rowheader" scope="rowgroup" colSpan={span} className="pt-4 pb-2 text-xs font-medium text-[var(--ink-500)] @max-sm:block">
              {t("nodes.edit.sni.defaults")}
            </th>
          </tr>
          {plan.fallback.map((f) => (
            <FallbackRow key={f.names.map(nameKey).join("|")} row={f} cols={cols} />
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** A cell; on a phone it carries its column's name, which a screen reader takes from the header instead. */
function Cell({ label, children }: { label: string; children: ReactNode }) {
  return (
    <td role="cell" className="py-2 pr-3 align-top last:pr-0 @max-sm:flex @max-sm:gap-3 @max-sm:py-1 @max-sm:pr-0">
      <span aria-hidden className="hidden w-24 shrink-0 text-xs text-[var(--ink-500)] @max-sm:block">
        {label}
      </span>
      <div className="min-w-0">{children}</div>
    </td>
  );
}

/** A protocol's route, and under it why it does not work when it does not. */
function RouteRows({ route, cols, span }: { route: SniRoute; cols: Columns; span: number }) {
  const { inbound: i, names } = route;
  const detail = statusDetail(route);
  return (
    <>
      <tr role="row" className="border-t border-[var(--hairline)] @max-sm:block @max-sm:py-2">
        <Cell label={cols.name}>
          <span className="mono break-all">{names.length > 0 ? names.join(", ") : "—"}</span>
        </Cell>
        <Cell label={cols.protocol}>{i.sub_name}</Cell>
        <Cell label={cols.target}>
          <span className="mono whitespace-nowrap">{hostPort(LOOPBACK, i.port)}</span>
        </Cell>
        <Cell label={cols.status}>
          <StatusPill status={route.status} />
        </Cell>
      </tr>
      {detail ? (
        <tr role="row" className="@max-sm:block">
          <td role="cell" colSpan={span} className={`pb-2 text-xs @max-sm:block ${route.status === "nameless" ? "text-[var(--honey-600)]" : "text-[var(--berry-600)]"}`}>
            {detail}
          </td>
        </tr>
      ) : null}
    </>
  );
}

function StatusPill({ status }: { status: SniRoute["status"] }) {
  switch (status) {
    case "error":
      return <Pill tone="bad">{t("inbounds.error")}</Pill>;
    case "clash":
      return <Pill tone="bad">{t("nodes.edit.sni.clash")}</Pill>;
    case "nameless":
      return <Pill tone="warn">{t("nodes.edit.sni.nameless")}</Pill>;
    case "unknown":
      return <Pill tone="off">{t("inbounds.checking")}</Pill>;
    case "ok":
      return <Pill tone="ok">{t("inbounds.working")}</Pill>;
  }
}

/** Why a route does not work; nothing when it does. */
function statusDetail({ inbound: i, status }: SniRoute): string {
  if (status === "error") return listenerError(i.error ?? "");
  if (status === "clash" && i.sni_clash) return t(`inbounds.sniClash.${i.sni_clash.fix}`, { with: i.sni_clash.with.join(", ") });
  if (status === "nameless") return t("nodes.edit.sni.namelessHint");
  return "";
}

const nameKey = (n: SniName) => (n.kind === "domain" ? `domain:${n.name}` : n.kind);

function nameLabel(n: SniName): ReactNode {
  if (n.kind === "domain") return <span className="mono break-all">{n.name}</span>;
  return n.kind === "none" ? t("nodes.edit.sni.none") : t("nodes.edit.sni.other");
}

/** The names no protocol's route holds, and where they go. */
function FallbackRow({ row, cols }: { row: SniFallback; cols: Columns }) {
  const to = row.to;
  return (
    <tr role="row" className="border-t border-[var(--hairline)] @max-sm:block @max-sm:py-2">
      <Cell label={cols.name}>
        {row.names.map((n, idx) => (
          <span key={nameKey(n)}>
            {idx > 0 ? ", " : null}
            {nameLabel(n)}
          </span>
        ))}
      </Cell>
      <Cell label={cols.protocol}>{to.kind === "page" ? t("nodes.edit.sni.page") : to.kind === "closed" ? "—" : to.inbound.sub_name}</Cell>
      <Cell label={cols.target}>
        <TargetText to={to} />
      </Cell>
      <Cell label={cols.status}>—</Cell>
    </tr>
  );
}

function TargetText({ to }: { to: SniTarget }) {
  switch (to.kind) {
    case "page":
      return <>{t(`settings.site.option.${to.page}`)}</>;
    case "closed":
      return <span className="text-[var(--ink-500)]">{t("nodes.edit.sni.closed")}</span>;
    case "reality":
    case "proxied":
      return (
        <>
          <span className="mono whitespace-nowrap">{hostPort(LOOPBACK, to.inbound.port)}</span>
          <span className="block text-xs text-[var(--ink-500)]">{to.kind === "reality" ? t("nodes.edit.sni.then", { site: to.site || "—" }) : t("nodes.edit.sni.proxied")}</span>
        </>
      );
  }
}
