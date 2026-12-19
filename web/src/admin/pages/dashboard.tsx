import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Plus, ShieldCheck, SlidersHorizontal } from "lucide-react";
import { useEffect, useMemo, useState } from "react";
import { api, errorText, unwrap, type Inbound, type NodeMode, type Overview, type Schemas, type User } from "../../api/client";
import { onePeriod, qk, useInbounds, useLocalNode, useNode, useNodes, useNodeShares, useOverview, userActions, useServerTraffic, useSettings, useUserMutation, useUsers } from "../../api/hooks";
import { useSupportMode } from "../../api/support";
import { buckets, TrafficChart, type Range } from "../../components/chart";
import { QueryBoundary, StaleNotice } from "../../components/query";
import { SwitchRow } from "../../components/switch";
import { useToast } from "../../components/toast";
import { Avatar, Bar, Button, EmptyState, ErrorState, PageHeader, Pill, Segmented, Skeleton, StatePill } from "../../components/ui";
import { getLocale, t } from "../../i18n";
import { useDisplayPrefs } from "../../lib/display-prefs";
import { bits, bytes, dateShort, expiryText, formatClock, formatToday, maskedAs, num } from "../../lib/format";
import { nodeLabel } from "../../lib/node-label";
import { nodesHealth, ownNode, runningNodes } from "../../lib/local-node";
import { CardHead } from "../../components/layout";
import { DashboardCustomizeDrawer } from "./dashboard-customize";
import { isDefaultLayout, useDashboardLayout, type DashboardCardId } from "./dashboard-layout";
import { memPercent, serverSub } from "./dashboard-model";
import { NodeTrafficDrawer } from "./node-traffic";
import { NodeStatus } from "./nodes/status";

function useClockNow(showClock: boolean): Date {
  const [now, setNow] = useState(() => new Date());
  useEffect(() => {
    const id = window.setInterval(() => setNow(new Date()), showClock ? 15_000 : 60_000);
    return () => window.clearInterval(id);
  }, [showClock]);
  return now;
}

export function Dashboard() {
  const status = useServerStatus();
  const prefs = useDisplayPrefs();
  const layout = useDashboardLayout();
  const [customizing, setCustomizing] = useState(false);
  const now = useClockNow(prefs.showClock);
  const today = formatToday(now);
  const clockPart = prefs.showClock ? ` · ${formatClock(now)}${prefs.timeZone ? ` (${prefs.timeZone})` : ""}` : "";
  const cards: Record<DashboardCardId, React.ReactNode> = {
    kpis: <Kpis />,
    traffic: <TrafficCard />,
    server: <ServerCard />,
    attention: <AttentionCard />,
    top: <TopCard />,
    node_traffic: <NodeTrafficCard />,
  };
  const visible = layout.order.filter((id) => !layout.hidden.includes(id));
  const useDefault = isDefaultLayout(layout);

  return (
    <>
      <PageHeader
        title={t("dashboard.title")}
        sub={`${today}${clockPart} · ${status}`}
        actions={
          <div className="flex items-center gap-2">
            <Button onClick={() => setCustomizing(true)} aria-label={t("dashboard.customize.open")}>
              <SlidersHorizontal size={18} aria-hidden />
              <span className="max-[760px]:hidden">{t("dashboard.customize.open")}</span>
            </Button>
            <Link to="/users" search={{ state: "all", q: "", create: true }} className="btn btn-primary">
              <Plus size={18} aria-hidden />
              <span className="max-[760px]:hidden">{t("dashboard.newUser")}</span>
            </Link>
          </div>
        }
      />
      <ModeWizardCard />
      {useDefault ? (
        <>
          <Kpis />
          {/* The chart and under it the subscriptions to attend to and the top users; the server
              card has the column beside them and is exactly as tall (its protocols scroll), and
              the two cards side by side share their height, so nothing leaves a hole. */}
          <div className="grid grid-cols-[minmax(0,1fr)] gap-4 xl:grid-cols-[minmax(0,1.75fr)_minmax(0,1fr)]">
            <div className="grid min-w-0 gap-4">
              <TrafficCard />
              <div className="grid grid-cols-[minmax(0,1fr)] gap-4 min-[1440px]:grid-cols-2">
                <AttentionCard />
                <TopCard />
              </div>
            </div>
            <ServerCard fillColumn />
          </div>
          <NodeTrafficCard />
        </>
      ) : visible.length === 0 ? (
        <section className="card glass">
          <EmptyState title={t("dashboard.customize.emptyTitle")} text={t("dashboard.customize.emptyText")}>
            <Button variant="primary" onClick={() => setCustomizing(true)}>
              <SlidersHorizontal size={18} aria-hidden /> {t("dashboard.customize.open")}
            </Button>
          </EmptyState>
        </section>
      ) : (
        <div className="grid grid-cols-[minmax(0,1fr)] gap-4">
          {visible.map((id) => (
            <div key={id} className="min-w-0">
              {cards[id]}
            </div>
          ))}
        </div>
      )}
      <DashboardCustomizeDrawer open={customizing} onOpenChange={setCustomizing} />
    </>
  );
}

/** The header's word on the servers: the panel's own node, or on a panel installed alone how its nodes answer. */
function useServerStatus(): string {
  const localNode = useLocalNode();
  const node = useNode(localNode);
  const nodes = useNodes();
  if (localNode) return node.data ? (node.data.ok ? t("dashboard.statusOk") : t("dashboard.statusDown")) : t("dashboard.statusChecking");
  if (!nodes.data) return t("dashboard.statusChecking");
  const { total, down } = nodesHealth(nodes.data, false);
  if (total === 0) return t("dashboard.statusNoNodes");
  return down > 0 ? t("dashboard.statusNodesDown", { down, total }) : t("dashboard.statusOk");
}

const WIZARD_MODES: readonly NodeMode[] = ["auto", "manual", "expert"];

/** First-login prompt on fresh installs to pick Auto / Manual / Expert mode without touching the CLI. */
function ModeWizardCard() {
  const operator = useSupportMode();
  const settings = useSettings();
  const nodes = useNodes();
  const qc = useQueryClient();
  const toast = useToast();
  const [picked, setPicked] = useState<NodeMode | null>(null);
  const [createDefaults, setCreateDefaults] = useState(true);
  const [clearDefaults, setClearDefaults] = useState(false);

  const localNode = ownNode(nodes.data, useLocalNode());
  const s = settings.data;

  const dismiss = useMutation({
    mutationFn: () => unwrap(api.PATCH("/api/v1/settings", { body: { node_mode_wizard_done: true } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: qk.settings });
    },
    onError: (e) => toast.error(errorText(e)),
  });

  const apply = useMutation({
    // The own node first: the wizard counts as done only once its mode is there, so a node
    // that refused it leaves the wizard to try again.
    mutationFn: async (mode: NodeMode) => {
      if (localNode) {
        const wantCreate = mode === "auto" && createDefaults && (localNode.missing_defaults?.length ?? 0) > 0;
        const wantClear = mode !== "auto" && clearDefaults;
        if (localNode.mode !== mode || wantCreate || wantClear) {
          await unwrap(
            api.PATCH("/api/v1/nodes/{id}", {
              params: { path: { id: localNode.id } },
              body: {
                mode,
                ...(wantCreate ? { create_defaults: true } : {}),
                ...(wantClear ? { clear_defaults: true } : {}),
              },
            }),
          );
        }
      }
      await unwrap(api.PATCH("/api/v1/settings", { body: { default_node_mode: mode, node_mode_wizard_done: true } }));
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: qk.settings });
      void qc.invalidateQueries({ queryKey: qk.nodes });
      void qc.invalidateQueries({ queryKey: qk.inbounds });
      void qc.invalidateQueries({ queryKey: qk.overview });
      toast.ok(t("dashboard.modeWizard.saved"));
    },
    onError: (e) => toast.error(errorText(e)),
  });

  if (operator || !s || s.node_mode_wizard_done) return null;

  const mode: NodeMode = picked ?? localNode?.mode ?? s.default_node_mode ?? "auto";
  const missingDefaults = localNode?.missing_defaults?.length ?? 0;

  return (
    <section className="card glass reveal mb-6" style={{ "--i": 0 } as React.CSSProperties}>
      <CardHead title={t("dashboard.modeWizard.title")} sub={t("dashboard.modeWizard.sub")} />
      <div className="grid gap-2 sm:grid-cols-3" role="radiogroup" aria-label={t("dashboard.modeWizard.title")}>
        {WIZARD_MODES.map((m) => (
          <button key={m} type="button" role="radio" aria-checked={mode === m} className="opt" disabled={apply.isPending || dismiss.isPending} onClick={() => setPicked(m)}>
            <span className="font-semibold">{t(`nodes.mode.${m}`)}</span>
            <span className="mt-1 block text-xs text-[var(--ink-500)]">{t(`nodes.modeHint.${m}`)}</span>
          </button>
        ))}
      </div>
      {localNode && mode === "auto" && missingDefaults > 0 ? (
        <div className="mt-4">
          <SwitchRow
            label={t("nodes.createDefaults")}
            sub={t("nodes.createDefaultsHint", { count: missingDefaults })}
            checked={createDefaults}
            disabled={apply.isPending}
            onChange={setCreateDefaults}
          />
        </div>
      ) : null}
      {localNode && mode !== "auto" && localNode.mode === "auto" ? (
        <div className="mt-4">
          <SwitchRow
            label={t("dashboard.modeWizard.clearDefaults")}
            sub={t("dashboard.modeWizard.clearDefaultsHint")}
            checked={clearDefaults}
            disabled={apply.isPending}
            onChange={setClearDefaults}
          />
        </div>
      ) : null}
      <div className="mt-4 flex flex-wrap items-center justify-end gap-2">
        <Button size="sm" disabled={apply.isPending} loading={dismiss.isPending} onClick={() => dismiss.mutate()}>
          {t("dashboard.modeWizard.skip")}
        </Button>
        {/* Without the nodes read the own node's mode would not change: Apply waits for them. */}
        <Button size="sm" variant="primary" disabled={dismiss.isPending || !nodes.isSuccess} loading={apply.isPending} onClick={() => apply.mutate(mode)}>
          {t("dashboard.modeWizard.apply")}
        </Button>
      </div>
    </section>
  );
}

function Kpi({ i, label, value, foot }: { i: number; label: string; value: React.ReactNode; foot: React.ReactNode }) {
  return (
    <section className="card glass kpi reveal" style={{ "--i": i } as React.CSSProperties}>
      <div className="kpi-label">{label}</div>
      <div className="kpi-value num">{value}</div>
      <div className="kpi-foot">{foot}</div>
    </section>
  );
}

/** A card that has nothing to show because its data did not load: a way to try again, never an empty "all good". */
function CardError({ error, onRetry }: { error: unknown; onRetry: () => void }) {
  return <ErrorState text={errorText(error)} onRetry={onRetry} />;
}

function Kpis() {
  const o = useOverview();
  const d = o.data;
  if (!d) {
    if (o.isError) {
      return (
        <section className="card glass">
          <CardError error={o.error} onRetry={() => void o.refetch()} />
        </section>
      );
    }
    return (
      <div className="grid grid-cols-2 gap-4 xl:grid-cols-4" role="status" aria-busy aria-label={t("common.loading")}>
        {[0, 1, 2, 3].map((i) => (
          <section key={i} className="card glass kpi">
            <Skeleton style={{ width: "50%" }} />
            <Skeleton style={{ width: "40%", height: 28, marginTop: 8 }} />
          </section>
        ))}
      </div>
    );
  }
  const delta = d.traffic_yesterday > 0 ? Math.round(((d.traffic_today - d.traffic_yesterday) / d.traffic_yesterday) * 100) : null;
  const [value, unit] = bytes(d.traffic_today).split(" ");
  return (
    <>
      {o.isError ? <StaleNotice onRetry={() => void o.refetch()} retrying={o.isFetching} /> : null}
      <KpiGrid d={d} delta={delta} value={value} unit={unit} />
    </>
  );
}

function KpiGrid({ d, delta, value, unit }: { d: Overview; delta: number | null; value?: string; unit?: string }) {
  return (
    <div className="grid grid-cols-2 gap-4 xl:grid-cols-4">
      <Kpi i={0} label={t("dashboard.online")} value={num(d.online)} foot={<span>{t("dashboard.onlineFoot")}</span>} />
      <Kpi i={1} label={t("dashboard.active")} value={num(d.users_active)} foot={<span>{t("dashboard.activeFoot", { total: num(d.users_total) })}</span>} />
      <Kpi
        i={2}
        label={t("dashboard.trafficToday")}
        value={
          <>
            {value}
            <small>{unit}</small>
          </>
        }
        foot={
          delta === null ? (
            <span>{t("dashboard.noTrafficYesterday")}</span>
          ) : (
            <span className={delta >= 0 ? "text-[var(--leaf-700)]" : ""}>{delta >= 0 ? t("dashboard.moreThanYesterday", { pct: delta }) : t("dashboard.lessThanYesterday", { pct: -delta })}</span>
          )
        }
      />
      <Kpi
        i={3}
        label={t("dashboard.expiring7d")}
        value={num(d.expiring_7d)}
        foot={
          d.expiring_7d > 0 ? (
            // The count is of all users, hidden ones too: the list it opens shows them as well.
            <Link to="/users" search={{ state: "expiring", q: "", hidden: "show" }} className="link-btn">
              {t("dashboard.showList")}
            </Link>
          ) : (
            <span>{t("dashboard.noneExpiring")}</span>
          )
        }
      />
    </div>
  );
}

function TrafficCard() {
  const [range, setRange] = useState<Range>("24h");
  const traffic = useServerTraffic(range);
  // While another period loads the query keeps the previous one's points; cut into this period's
  // steps they add up to nothing true, so the chart is dimmed and the totals wait for the real ones.
  const stale = traffic.isPlaceholderData;
  const points = useMemo(() => buckets(traffic.data?.points ?? [], range), [traffic.data, range]);
  const totalDown = points.reduce((a, p) => a + p.down, 0);
  const totalUp = points.reduce((a, p) => a + p.up, 0);
  return (
    <section className="card glass reveal" style={{ "--i": 4 } as React.CSSProperties} aria-labelledby="traffic-title">
      <div className="card-head">
        <div>
          <h2 className="card-title" id="traffic-title">
            {t("dashboard.traffic")}
          </h2>
          <div className="mt-1.5 flex gap-4 text-[13px] text-[var(--ink-600)]">
            <span className="inline-flex items-center gap-2">
              <i className="h-2 w-2 rounded-full bg-[var(--mikan-500)]" /> {t("chart.down")}
            </span>
            <span className="inline-flex items-center gap-2">
              <i className="h-2 w-2 rounded-full bg-[var(--lagoon-500)]" /> {t("chart.up")}
            </span>
          </div>
        </div>
        <Segmented
          label={t("dashboard.period")}
          value={range}
          onChange={setRange}
          options={[
            { value: "24h", label: t("dashboard.range24h") },
            { value: "7d", label: t("dashboard.range7d") },
            { value: "30d", label: t("dashboard.range30d") },
          ]}
        />
      </div>
      <QueryBoundary query={traffic} pending={<Skeleton style={{ height: 220, borderRadius: 16 }} />}>
        {() => (
          <>
            <TrafficChart points={points} range={range} stale={stale} />
            <div className="mt-3 flex min-h-5 flex-wrap items-center gap-x-6 gap-y-2 text-[13px] text-[var(--ink-500)]" aria-busy={stale}>
              {stale ? (
                <>
                  <Skeleton style={{ width: 112, height: 14 }} />
                  <Skeleton style={{ width: 112, height: 14 }} />
                </>
              ) : (
                <>
                  <span>
                    {t("chart.down")} <b className="num font-semibold text-[var(--ink-900)]">{bytes(totalDown)}</b>
                  </span>
                  <span>
                    {t("chart.up")} <b className="num font-semibold text-[var(--ink-900)]">{bytes(totalUp)}</b>
                  </span>
                </>
              )}
            </div>
          </>
        )}
      </QueryBoundary>
    </section>
  );
}

/** How many protocols the server card lists before "N more". */
const INBOUNDS_SHOWN = 5;

function ServerCard({ fillColumn }: { fillColumn?: boolean }) {
  const localNode = useLocalNode();
  if (!localNode) return <NodesCard fillColumn={fillColumn} />;
  return <OwnServerCard fillColumn={fillColumn} />;
}

/** The panel's own server: its node's load and its protocols. */
function OwnServerCard({ fillColumn }: { fillColumn?: boolean }) {
  const node = useNode();
  const inbounds = useInbounds();
  return (
    <section className={fillColumn ? "card glass reveal xl:flex xl:h-0 xl:min-h-full xl:flex-col" : "card glass reveal flex flex-col"} style={{ "--i": 5 } as React.CSSProperties} aria-labelledby="srv-title">
      <ServerHead node={node} />
      <ServerMetrics n={node.data} />
      <InboundList inbounds={inbounds} />
      <div className="panel-soft mt-3 flex shrink-0 items-start gap-2 p-3 text-xs leading-4 text-[var(--ink-600)]">
        <ShieldCheck size={16} className="shrink-0 text-[var(--leaf-500)]" aria-hidden />
        <span>{t("dashboard.safetyNote")}</span>
      </div>
    </section>
  );
}

/** The server card's title, whether its node runs, and a word when the node does not answer or its state could not be read. */
function ServerHead({ node }: { node: ReturnType<typeof useNode> }) {
  const n = node.data;
  return (
    <>
      <CardHead title={t("shell.server")} sub={serverSub(n)} aside={n ? n.ok ? <Pill tone="ok">{t("shell.running")}</Pill> : <Pill tone="bad">{t("shell.offline")}</Pill> : null} id="srv-title" />
      {n && !n.ok ? (
        <div className="banner err mb-4" role="alert">
          <span>
            {t("dashboard.nodeUnreachable")} <span className="mono whitespace-nowrap">mikan logs node</span>
          </span>
        </div>
      ) : null}
      {node.isError ? (
        n ? (
          <StaleNotice onRetry={() => void node.refetch()} retrying={node.isFetching} />
        ) : (
          <CardError error={node.error} onRetry={() => void node.refetch()} />
        )
      ) : null}
    </>
  );
}

/** The server's load: its processor, its memory and what comes in from the network. */
function ServerMetrics({ n }: { n: Schemas["NodeView"] | undefined }) {
  const memPct = memPercent(n);
  return (
    <div className="mb-4 grid grid-cols-3 gap-2">
      <div className="metric">
        <div className="metric-label">CPU</div>
        <div className="metric-value num">
          {n ? Math.round(n.system.cpu_percent) : "—"}
          <small>%</small>
        </div>
        <Bar pct={n?.system.cpu_percent ?? 0} className="mt-2" label="CPU" />
      </div>
      <div className="metric">
        <div className="metric-label">{t("dashboard.memory")}</div>
        <div className="metric-value num">
          {n ? Math.round(memPct) : "—"}
          <small>%</small>
        </div>
        <Bar pct={memPct} className="mt-2" label={t("dashboard.memory")} />
      </div>
      <div className="metric">
        <div className="metric-label">{t("dashboard.netDown")}</div>
        <div className="metric-value num text-[15px]">{n ? bits(n.system.net_rx_bps) : "—"}</div>
      </div>
    </div>
  );
}

/** The server's protocols, each with whether it works. */
function InboundList({ inbounds }: { inbounds: ReturnType<typeof useInbounds> }) {
  const [allInbounds, setAllInbounds] = useState(false);
  const list = inbounds.data ?? [];
  return (
    <>
      {inbounds.isError && !inbounds.data ? <CardError error={inbounds.error} onRetry={() => void inbounds.refetch()} /> : null}
      {/* Beside the chart (xl) the card is as tall as its row and the protocols scroll in it;
          stacked, the first few are shown and the rest open on request. */}
      <div className="row-list border-t border-[var(--hairline)] [scrollbar-width:thin] xl:min-h-0 xl:flex-1 xl:overflow-y-auto" aria-busy={inbounds.isPending}>
        {inbounds.isPending
          ? [0, 1, 2].map((i) => (
              <div key={i} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-3 py-3" aria-hidden>
                <div className="min-w-0">
                  <Skeleton style={{ width: 120 }} />
                  <Skeleton className="mt-1.5" style={{ width: 180 }} />
                </div>
                <Skeleton style={{ width: 48, height: 20, borderRadius: 999 }} />
              </div>
            ))
          : null}
        {inbounds.data && list.length === 0 ? <p className="py-3 text-[13px] text-[var(--ink-500)]">{t("inbounds.emptyTitle")}</p> : null}
        {list.map((l, i) => (
          <InboundRow key={l.id} l={l} folded={i >= INBOUNDS_SHOWN && !allInbounds} />
        ))}
      </div>
      {list.length > INBOUNDS_SHOWN ? (
        <button type="button" className="link-btn mt-1 text-[13px] xl:hidden" aria-expanded={allInbounds} onClick={() => setAllInbounds((v) => !v)}>
          {allInbounds ? t("dashboard.lessInbounds") : t("dashboard.moreInbounds", { n: list.length - INBOUNDS_SHOWN })}
        </button>
      ) : null}
    </>
  );
}

/** A protocol of the server: its name, its port and network, and its state; a folded one is hidden while the cards are stacked. */
function InboundRow({ l, folded }: { l: Inbound; folded: boolean }) {
  return (
    <div className={`grid grid-cols-[minmax(0,1fr)_auto] items-center gap-3 py-3${folded ? " max-xl:hidden" : ""}`}>
      <div className="min-w-0">
        <div className="text-[13px] font-medium">{l.sub_name}</div>
        <div className="truncate text-xs text-[var(--ink-500)]">
          {l.port}/{l.network}
          {l.dest ? ` · ${t("inbounds.maskedAs", { dest: maskedAs(l) })}` : ""}
        </div>
      </div>
      {!l.enabled ? (
        <Pill tone="off">{t("inbounds.off")}</Pill>
      ) : l.status === "error" ? (
        <Pill tone="bad">{t("inbounds.error")}</Pill>
      ) : l.status === "ok" ? (
        <Pill tone="ok">{t("inbounds.ok")}</Pill>
      ) : (
        <Pill tone="off">…</Pill>
      )}
    </div>
  );
}

/** A panel installed alone runs no VPN on its server: its nodes in place of it, each with whether it answers. */
function NodesCard({ fillColumn }: { fillColumn?: boolean }) {
  const nodes = useNodes();
  const list = runningNodes(nodes.data ?? [], false);
  const { total, down } = nodesHealth(list, false);
  return (
    <section className={fillColumn ? "card glass reveal xl:flex xl:h-0 xl:min-h-full xl:flex-col" : "card glass reveal flex flex-col"} style={{ "--i": 5 } as React.CSSProperties} aria-labelledby="srv-title">
      <CardHead
        title={t("nav.nodes")}
        sub={t("dashboard.panelOnly")}
        aside={total === 0 ? null : down > 0 ? <Pill tone="bad">{t("dashboard.statusNodesDown", { down, total })}</Pill> : <Pill tone="ok">{t("shell.running")}</Pill>}
        id="srv-title"
      />
      {nodes.isError && !nodes.data ? <CardError error={nodes.error} onRetry={() => void nodes.refetch()} /> : null}
      {nodes.isPending ? (
        <div className="space-y-3" role="status" aria-busy aria-label={t("common.loading")}>
          <Skeleton style={{ height: 36 }} />
          <Skeleton style={{ height: 36 }} />
        </div>
      ) : null}
      {nodes.data && list.length === 0 ? (
        <div className="flex flex-1 flex-col items-center justify-center gap-3 py-6 text-center">
          <p className="text-[13px] text-[var(--ink-500)]">{t("dashboard.panelOnlyEmpty")}</p>
          <Link to="/nodes" search={{ add: true }} className="btn btn-primary btn-sm">
            <Plus size={16} aria-hidden /> {t("nodes.add")}
          </Link>
        </div>
      ) : null}
      {list.length > 0 ? (
        <ul className="row-list border-t border-[var(--hairline)] [scrollbar-width:thin] xl:min-h-0 xl:flex-1 xl:overflow-y-auto">
          {list.map((n) => (
            <li key={n.id} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-3 py-3">
              <div className="min-w-0">
                <Link to="/nodes" search={{ node: n.id }} className="row-link block max-w-full truncate text-[13px] font-medium">
                  {nodeLabel(n)}
                </Link>
                <div className="mono truncate text-xs text-[var(--ink-500)]">{n.host || "—"}</div>
              </div>
              <NodeStatus n={n} />
            </li>
          ))}
        </ul>
      ) : null}
    </section>
  );
}

/**
 * What each node carried and its share of the whole. With one node there is nothing to
 * compare, and the card is not there. A node opens its own chart, the one the Servers page shows.
 */
function NodeTrafficCard() {
  const nodes = useNodes();
  const [range, setRange] = useState<Range>("24h");
  const [chart, setChart] = useState<{ id: number; name: string } | null>(null);
  const several = (nodes.data?.length ?? 0) >= 2;
  const shares = useNodeShares(range, several);
  if (!several) return null;
  const total = shares.data?.total ?? 0;
  return (
    <section className="card glass reveal" style={{ "--i": 8 } as React.CSSProperties} aria-labelledby="node-traffic-title">
      <div className="card-head">
        <div>
          <h2 className="card-title" id="node-traffic-title">
            {t("dashboard.nodeTraffic")}
          </h2>
          <div className="card-sub">{shares.data ? t("dashboard.nodeTrafficSub", { total: bytes(total) }) : "…"}</div>
          {/* The per-node accounting is younger than the period: a shorter one shows the same. */}
          {shares.data?.since ? <div className="card-sub">{t("dashboard.nodeTrafficSince", { date: dateShort(shares.data.since) })}</div> : null}
        </div>
        <Segmented
          label={t("dashboard.period")}
          value={range}
          onChange={setRange}
          options={[
            { value: "24h", label: t("dashboard.range24h") },
            { value: "7d", label: t("dashboard.range7d") },
            { value: "30d", label: t("dashboard.range30d") },
          ]}
        />
      </div>
      <QueryBoundary
        query={shares}
        pending={
          <div className="space-y-3" role="status" aria-busy aria-label={t("common.loading")}>
            <Skeleton style={{ height: 36 }} />
            <Skeleton style={{ height: 36 }} />
          </div>
        }
      >
        {(data) =>
          total === 0 ? (
            <p className="py-6 text-center text-[13px] text-[var(--ink-500)]">{t("dashboard.nodeTrafficEmpty")}</p>
          ) : (
            <ul className="row-list" aria-busy={shares.isPlaceholderData}>
              {data.items.map((n) => {
                const pct = (n.bytes / total) * 100;
                // The row is clickable for the mouse; the keyboard and screen readers use the
                // button of its name, whose click comes up to the row.
                return (
                  <li
                    key={n.id}
                    className="grid cursor-pointer grid-cols-[minmax(0,1fr)_auto] items-center gap-x-4 gap-y-2 py-3 sm:grid-cols-[minmax(0,1fr)_minmax(0,2fr)_auto]"
                    onClick={() => setChart({ id: n.id, name: nodeLabel(n) })}
                  >
                    {/* What it carried for other nodes' cascades is its load, not its share: their source counts those users. */}
                    <span className="min-w-0">
                      <button type="button" className="row-link block max-w-full truncate text-left text-[13px] font-medium" aria-label={t("dashboard.nodeChart", { name: nodeLabel(n) })}>
                        {nodeLabel(n)}
                      </button>
                      {n.cascade > 0 ? <span className="num block text-xs text-[var(--ink-500)]">{t("dashboard.nodeCascade", { bytes: bytes(n.cascade) })}</span> : null}
                    </span>
                    <span className="num text-right text-[13px] sm:order-3 sm:min-w-[132px]">
                      <b className="font-semibold">{bytes(n.bytes)}</b> <span className="text-[var(--ink-500)]">{percent(pct)}</span>
                    </span>
                    <Bar pct={pct} label={nodeLabel(n)} className="col-span-2 sm:order-2 sm:col-span-1 [&>i]:!bg-[var(--mikan-400)]" />
                  </li>
                );
              })}
            </ul>
          )
        }
      </QueryBoundary>
      <NodeTrafficDrawer node={chart} onClose={() => setChart(null)} />
    </section>
  );
}

/** A share of the whole: tenths below 10 % (a node with 0.4 % is not "0 %"), whole numbers above. */
function percent(p: number): string {
  return `${p < 10 ? (Math.round(p * 10) / 10).toLocaleString(getLocale()) : Math.round(p)}%`;
}

const ATTENTION_ROWS = 5;

function AttentionCard() {
  // Out of traffic, then expiring, then expired: one request, five rows, every half minute.
  const attention = useUsers({ state: "attention", q: "" }, { limit: ATTENTION_ROWS, refetchInterval: 30_000 });
  const toast = useToast();
  const extend = useUserMutation(userActions.extend);
  const list: User[] = attention.data?.items ?? [];
  // A list that did not load is not "all good": the users it would have shown are missing.
  const failed = attention.data === undefined && attention.isError ? attention : undefined;
  const loading = !failed && attention.data === undefined;
  const retry = () => void attention.refetch();
  return (
    <section className="card glass reveal flex flex-col" style={{ "--i": 6 } as React.CSSProperties} aria-labelledby="att-title">
      <CardHead title={t("dashboard.attention")} sub={loading || failed ? "…" : list.length ? t("dashboard.attentionSub") : t("dashboard.allGood")} id="att-title" />
      {failed ? (
        <CardError error={failed.error} onRetry={retry} />
      ) : loading ? (
        <div className="space-y-3" role="status" aria-busy aria-label={t("common.loading")}>
          <Skeleton style={{ height: 36 }} />
          <Skeleton style={{ height: 36 }} />
        </div>
      ) : list.length === 0 ? (
        <p className="flex flex-1 items-center justify-center py-6 text-center text-[13px] text-[var(--ink-500)]">{t("dashboard.attentionEmpty")}</p>
      ) : (
        <div className="row-list">
          {list.map((u) => {
            const exp = expiryText(u.expires_at);
            return (
              <div key={u.id} className="grid grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-3 py-3">
                <Avatar name={u.name} seed={u.id} />
                <div className="min-w-0">
                  <div className="flex items-center gap-2 text-[13px]">
                    <b className="truncate font-semibold">{u.name}</b>
                    <StatePill state={u.state} />
                  </div>
                  <div className="text-xs text-[var(--ink-500)]">
                    {u.state === "limited" ? t("dashboard.used", { bytes: bytes(u.used_up + u.used_down) }) : u.expires_at ? t("dashboard.until", { date: dateShort(u.expires_at), left: exp.text }) : ""}
                  </div>
                </div>
                {u.state === "limited" ? (
                  <Link to="/users" search={{ state: "all", q: "", user: u.id }} className="btn btn-glass btn-sm">
                    {t("common.open")}
                  </Link>
                ) : (
                  <Button
                    size="sm"
                    loading={extend.isPending && extend.variables?.id === u.id}
                    onClick={() =>
                      extend.mutate(
                        { id: u.id, ...onePeriod(u) },
                        { onSuccess: (r) => toast.ok(t("dashboard.extended", { name: u.name, date: dateShort(r.expires_at!) })), onError: () => toast.error(t("dashboard.extendFailed")) },
                      )
                    }
                  >
                    {u.billing_day != null ? t("dashboard.plusMonth") : t("dashboard.plus30")}
                  </Button>
                )}
              </div>
            );
          })}
        </div>
      )}
    </section>
  );
}

function TopCard() {
  const o = useOverview();
  const top = o.data?.top_month ?? [];
  const max = top[0]?.bytes ?? 1;
  return (
    <section className="card glass reveal flex flex-col" style={{ "--i": 7 } as React.CSSProperties} aria-labelledby="top-title">
      <CardHead title={t("dashboard.top")} sub={t("dashboard.topSub")} id="top-title" />
      {o.data === undefined && o.isError ? (
        <CardError error={o.error} onRetry={() => void o.refetch()} />
      ) : o.isPending ? (
        <Skeleton style={{ height: 120 }} />
      ) : top.length === 0 ? (
        <p className="flex flex-1 items-center justify-center py-6 text-center text-[13px] text-[var(--ink-500)]">{t("dashboard.topEmpty")}</p>
      ) : (
        top.map((u, i) => (
          <Link key={u.id} to="/users" search={{ state: "all", q: "", user: u.id }} className="grid grid-cols-[24px_minmax(0,1fr)_auto] items-center gap-3 rounded-xl py-2 hover:bg-[var(--hover)]">
            <span className="font-display text-xs text-[var(--ink-400)]">{i + 1}</span>
            <div className="min-w-0">
              <div className="mb-1.5 truncate text-[13px] font-medium">{u.name}</div>
              <Bar pct={(u.bytes / max) * 100} className="[&>i]:!bg-[var(--mikan-400)]" />
            </div>
            <span className="num min-w-[72px] text-right text-[13px] font-medium">{bytes(u.bytes)}</span>
          </Link>
        ))
      )}
    </section>
  );
}
