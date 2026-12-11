// The «Топология» view once its data is here: the canvas, the inspector of what it picked and
// the bar of the draft. It holds the draft (only what differs from the saved routes and from
// the rules' saved ways out), checks it as it changes and applies it in an order the server
// takes.
import { useBlocker } from "@tanstack/react-router";
import { ReactFlowProvider } from "@xyflow/react";
import { TriangleAlert } from "lucide-react";
import { useCallback, useEffect, useMemo, useState, type Dispatch, type SetStateAction } from "react";
import { errorText, type Inbound, type Schemas } from "../../../api/client";
import { Confirm } from "../../../components/overlay";
import { useToast } from "../../../components/toast";
import { Button } from "../../../components/ui";
import { t } from "../../../i18n";
import { nodeLabel } from "../../../lib/node-label";
import { exitProblem } from "../inbound/exit-state";
import type { CascadeIPVersion } from "../nodes/ipv6-fields";
import type { Target } from "../server-routing/model";
import type { Names } from "../server-routing/text";
import { forget, NO_OUTCOME, useApplyDraft, type Applied, type Outcome } from "./apply";
import { Canvas, type Selection } from "./canvas";
import { useCascades, useRoutingLayer, useWarps, type RoutingRead } from "./data";
import type { TopologyViewProps } from "./index";
import { Inspector } from "./inspector";
import { buildGraph, draftSize, EMPTY_DRAFT, ipKey, judge, prune, serverNodeId, warpServers, withIPVersion, withoutApplied, withRoute, type Change, type Draft, type Graph, type Route, type SourceKey, type TransitRules, type XY } from "./model";
import type { InspectorCtx } from "./parts";
import { livePlaced, loadPlaced, savePlaced, type Placed } from "./positions";
import { judgeRules, layerShown, NO_RULES, pruneRules, ruleChanges, ruleKey, transitEdges, withoutAppliedRules, withRuleTarget, type Layer, type RuleDraft } from "./routing";
import type { RuleVerdicts } from "./routing-view";
import { DraftBar } from "./savebar";
import { Legend, Toolbar } from "./toolbar";

type Node = Schemas["NodeInfo"];

const NO_VERDICTS: RuleVerdicts = new Map();
/** Until the routing is read, no relay's rules lead anywhere. */
const NO_TRANSIT: TransitRules = new Map();

/**
 * Where the admin put the cards, kept in the browser; a reset puts every card back to the auto
 * layout. The place of a card whose node, profile, group or proxy was deleted is not kept.
 */
function usePlaced(nodes: readonly Node[], layer: Layer | null) {
  const [stored, setPlaced] = useState<Placed>(loadPlaced);
  const placed = useMemo(() => livePlaced(stored, nodes, layer), [stored, nodes, layer]);
  const [epoch, setEpoch] = useState(0);
  useEffect(() => savePlaced(placed), [placed]);
  const onPlace = useCallback((id: string, at: XY) => setPlaced((p) => ({ ...p, [id]: at })), []);
  const reset = useCallback(() => {
    setPlaced({});
    setEpoch((e) => e + 1);
  }, []);
  return { placed, epoch, onPlace, reset };
}

/** The rules' part of the draft over the routing: until the routing is read it stays as it is. */
function useRuleDraft(layer: Layer | null) {
  const [raw, setRaw] = useState<RuleDraft>(NO_RULES);
  const rules = useMemo(() => (layer ? pruneRules(raw, layer) : raw), [raw, layer]);
  const setTarget = useCallback(
    (id: number, to: Target) => {
      const at = layer?.rule.get(id);
      if (layer && at) setRaw((d) => withRuleTarget(pruneRules(d, layer), at.rule, to));
    },
    [layer],
  );
  return { rules, setRaw, setTarget };
}

/** The draft and the last apply's outcome, edited only through the model's rules. */
function useDraftState(graph: Graph, layer: Layer | null) {
  const [raw, setRaw] = useState<Draft>(EMPTY_DRAFT);
  const draft = useMemo(() => prune(raw, graph), [raw, graph]);
  const ruling = useRuleDraft(layer);
  const [outcome, setOutcome] = useState<Outcome>(NO_OUTCOME);
  const onRoute = useCallback(
    (key: SourceKey, r: Route) => {
      const s = graph.source.get(key);
      if (!s) return;
      setRaw((d) => withRoute(prune(d, graph), s, r));
      setOutcome((o) => forget(o, key));
    },
    [graph],
  );
  const onIPVersion = useCallback(
    (node: number, v: CascadeIPVersion) => {
      setRaw((d) => withIPVersion(prune(d, graph), graph, node, v));
      setOutcome((o) => forget(o, ipKey(node)));
    },
    [graph],
  );
  const { setTarget, setRaw: setRawRules } = ruling;
  const onRuleTarget = useCallback(
    (id: number, to: Target) => {
      setTarget(id, to);
      setOutcome((o) => forget(o, ruleKey(id)));
    },
    [setTarget],
  );
  const discard = useCallback(() => {
    setRaw(EMPTY_DRAFT);
    setRawRules(NO_RULES);
    setOutcome(NO_OUTCOME);
  }, [setRawRules]);
  const settle = useCallback(
    (r: Applied) => {
      setRaw((d) => withoutApplied(d, r.applied));
      setRawRules((d) => withoutAppliedRules(d, r.rules));
      setOutcome({ failures: r.failures, waiting: r.waiting });
    },
    [setRawRules],
  );
  return { draft, rules: ruling.rules, outcome, onRoute, onIPVersion, onRuleTarget, discard, settle };
}

function CascadeFailures({ graph, failed, onRetry }: { graph: Graph; failed: readonly number[]; onRetry: () => void }) {
  if (!failed.length) return null;
  const list = failed.map((id) => {
    const n = graph.server.get(id);
    return n ? nodeLabel(n) : `#${id}`;
  });
  return (
    <div className="banner warn" role="status">
      <TriangleAlert size={16} className="shrink-0" aria-hidden />
      <span className="min-w-0 flex-1">{t("topology.cascadeFailed", { list: list.join(", ") })}</span>
      <Button size="sm" variant="ghost" onClick={onRetry}>
        {t("common.retry")}
      </Button>
    </div>
  );
}

/** The routing could not be read: the cascade is drawn without it. */
function RoutingFailure({ routing }: { routing: RoutingRead }) {
  if (!routing.error) return null;
  return (
    <div className="banner warn" role="status">
      <TriangleAlert size={16} className="shrink-0" aria-hidden />
      <span className="min-w-0 flex-1">{t("topology.routing.loadFailed", { error: errorText(routing.error) })}</span>
      <Button size="sm" variant="ghost" loading={routing.fetching} onClick={routing.refetch}>
        {t("common.retry")}
      </Button>
    </div>
  );
}

/** The model of the moment: the servers with their cascades and the routing, the draft over them, and what the server would say to it. */
function useTopologyModel(nodes: readonly Node[], inbounds: readonly Inbound[]) {
  const ids = useMemo(() => nodes.map((n) => n.id), [nodes]);
  const cascades = useCascades(ids);
  const routing = useRoutingLayer();
  const layer = routing.layer;
  const graph = useMemo(() => buildGraph(nodes, inbounds, cascades.byNode), [nodes, inbounds, cascades.byNode]);
  const drafting = useDraftState(graph, layer);
  const warpIds = useMemo(() => warpServers(graph, drafting.draft), [graph, drafting.draft]);
  const warps = useWarps(warpIds);
  const transit = useMemo(() => (layer ? transitEdges(graph, layer, drafting.rules) : NO_TRANSIT), [graph, layer, drafting.rules]);
  const verdicts = useMemo(() => judge(graph, drafting.draft, transit, (r, node) => exitProblem(r, nodes, warps.get(node))), [graph, drafting.draft, transit, nodes, warps]);
  const ruleVerdicts = useMemo(() => (layer ? judgeRules(graph, drafting.draft, layer, drafting.rules) : NO_VERDICTS), [graph, drafting.draft, layer, drafting.rules]);
  const names = useMemo<Names>(() => ({ nodes, groups: layer?.groups ?? [], outbounds: layer?.outbounds ?? [], inbounds }), [nodes, layer, inbounds]);
  return { cascades, routing, graph, warps, transit, verdicts, ruleVerdicts, names, ...drafting };
}

/** The apply of the draft, its end said in a toast. */
function useApplyToast(settle: (r: Applied) => void) {
  const toast = useToast();
  return useApplyDraft(
    (r) => {
      settle(r);
      const ok = draftSize(r.applied) + r.rules.size;
      if (ok === r.total) toast.ok(t("topology.draft.applied", { n: ok }));
      else toast.error(t("topology.draft.partial", { ok, n: r.total }));
    },
    (e) => toast.error(t("topology.draft.failed", { error: errorText(e) })),
  );
}

type Model = ReturnType<typeof useTopologyModel>;

/** All the inspector works with, of the model of the moment. */
const inspectorCtx = (m: Model, busy: boolean, select: (s: Selection) => void, actions: TopologyViewProps): InspectorCtx => ({
  graph: m.graph,
  draft: m.draft,
  transit: m.transit,
  verdicts: m.verdicts,
  layer: m.routing.layer,
  rules: m.rules,
  ruleVerdicts: m.ruleVerdicts,
  names: m.names,
  warps: m.warps,
  outcome: m.outcome,
  busy,
  failedCascades: m.cascades.failed,
  select,
  onRoute: m.onRoute,
  onRuleTarget: m.onRuleTarget,
  onIPVersion: m.onIPVersion,
  onRetry: m.cascades.refetch,
  actions,
});

/** The canvas's card: how to read and change it, what could not be read, the canvas and its legend. */
function CanvasCard({ m, selection, setSelection, busy }: { m: Model; selection: Selection; setSelection: Dispatch<SetStateAction<Selection>>; busy: boolean }) {
  const layout = usePlaced(m.graph.servers, m.routing.layer);
  const routing = layerShown(m.routing.layer);
  return (
    <section className="card glass topo-main">
      <Toolbar probing={m.cascades.fetching} routing={routing} onProbe={m.cascades.refetch} onReset={layout.reset} />
      <CascadeFailures graph={m.graph} failed={m.cascades.failed} onRetry={m.cascades.refetch} />
      <RoutingFailure routing={m.routing} />
      <Canvas
        graph={m.graph}
        draft={m.draft}
        transit={m.transit}
        verdicts={m.verdicts}
        layer={m.routing.layer}
        rules={m.rules}
        ruleVerdicts={m.ruleVerdicts}
        names={m.names}
        selection={selection}
        setSelection={setSelection}
        onRoute={m.onRoute}
        onRuleTarget={m.onRuleTarget}
        busy={busy}
        placed={layout.placed}
        onPlace={layout.onPlace}
        epoch={layout.epoch}
      />
      <Legend routing={routing} />
    </section>
  );
}

/**
 * The draft lives in the studio, which the page keeps while its view switches: leaving the
 * page (or the tab) drops it, so that asks first while there is something not applied.
 */
function LeaveGuard({ pending }: { pending: boolean }) {
  const leave = useBlocker({ shouldBlockFn: ({ current, next }) => pending && current.pathname !== next.pathname, enableBeforeUnload: () => pending, withResolver: true });
  return (
    <Confirm
      open={leave.status === "blocked"}
      onOpenChange={(open) => !open && leave.reset?.()}
      title={t("topology.draft.leaveTitle")}
      text={t("topology.draft.leaveText")}
      confirm={t("topology.draft.leaveConfirm")}
      danger
      onConfirm={() => leave.proceed?.()}
    />
  );
}

export function Studio({ nodes, inbounds, actions }: { nodes: readonly Node[]; inbounds: readonly Inbound[]; actions: TopologyViewProps }) {
  const m = useTopologyModel(nodes, inbounds);
  const layer = m.routing.layer;
  const [selection, setSelection] = useState<Selection>(null);
  const apply = useApplyToast(m.settle);
  const busy = apply.isPending;
  const pick = (c: Change) => setSelection(c.kind === "route" ? { kind: "source", key: c.key } : { kind: "node", id: serverNodeId(c.node) });
  const pending = draftSize(m.draft) + m.rules.size > 0;
  return (
    <ReactFlowProvider>
      <div className="topo">
        <div className="topo-grid">
          <CanvasCard m={m} selection={selection} setSelection={setSelection} busy={busy} />
          <Inspector selection={selection} ctx={inspectorCtx(m, busy, setSelection, actions)} />
        </div>
        <DraftBar
          graph={m.graph}
          draft={m.draft}
          verdicts={m.verdicts}
          ruleChanges={layer ? ruleChanges(layer, m.rules) : []}
          ruleVerdicts={m.ruleVerdicts}
          names={m.names}
          outcome={m.outcome}
          applying={busy}
          onApply={() => apply.mutate({ graph: m.graph, draft: m.draft, layer, rules: m.rules })}
          onDiscard={m.discard}
          onPick={pick}
          onPickRule={(id) => setSelection({ kind: "rule", id })}
        />
        <LeaveGuard pending={pending} />
      </div>
    </ReactFlowProvider>
  );
}
