// The «Топология» view once its data is here: the canvas, the inspector of what it picked and
// the bar of the draft. It holds the draft (only what differs from the saved routes), checks it
// as it changes and applies it in an order the server takes.
import { ReactFlowProvider } from "@xyflow/react";
import { TriangleAlert } from "lucide-react";
import { useCallback, useEffect, useMemo, useState } from "react";
import { errorText, type Inbound, type Schemas } from "../../../api/client";
import { useToast } from "../../../components/toast";
import { Button } from "../../../components/ui";
import { t } from "../../../i18n";
import { nodeLabel } from "../../../lib/node-label";
import { exitProblem } from "../inbound/exit-state";
import type { CascadeIPVersion } from "../nodes/ipv6-fields";
import { forget, NO_OUTCOME, useApplyDraft, type Applied, type Outcome } from "./apply";
import { Canvas, type Selection } from "./canvas";
import { useCascades, useWarps } from "./data";
import type { TopologyViewProps } from "./index";
import { Inspector } from "./inspector";
import { buildGraph, draftSize, EMPTY_DRAFT, ipKey, judge, prune, serverNodeId, warpServers, withIPVersion, withoutApplied, withRoute, type Change, type Draft, type Graph, type Route, type SourceKey, type XY } from "./model";
import type { InspectorCtx } from "./parts";
import { loadPlaced, savePlaced, type Placed } from "./positions";
import { DraftBar } from "./savebar";
import { Legend, Toolbar } from "./toolbar";

type Node = Schemas["NodeInfo"];

/** Where the admin put the cards, kept in the browser; a reset puts every card back to the auto layout. */
function usePlaced() {
  const [placed, setPlaced] = useState<Placed>(loadPlaced);
  const [epoch, setEpoch] = useState(0);
  useEffect(() => savePlaced(placed), [placed]);
  const onPlace = useCallback((id: string, at: XY) => setPlaced((p) => ({ ...p, [id]: at })), []);
  const reset = useCallback(() => {
    setPlaced({});
    setEpoch((e) => e + 1);
  }, []);
  return { placed, epoch, onPlace, reset };
}

/** The draft and the last apply's outcome, edited only through the model's rules. */
function useDraftState(graph: Graph) {
  const [raw, setRaw] = useState<Draft>(EMPTY_DRAFT);
  const draft = useMemo(() => prune(raw, graph), [raw, graph]);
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
  const discard = useCallback(() => {
    setRaw(EMPTY_DRAFT);
    setOutcome(NO_OUTCOME);
  }, []);
  const settle = useCallback((r: Applied) => {
    setRaw((d) => withoutApplied(d, r.applied));
    setOutcome({ failures: r.failures, waiting: r.waiting });
  }, []);
  return { draft, outcome, onRoute, onIPVersion, discard, settle };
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

/** The model of the moment: the servers with their cascades, the draft over them, and what the server would say to it. */
function useTopologyModel(nodes: readonly Node[], inbounds: readonly Inbound[]) {
  const ids = useMemo(() => nodes.map((n) => n.id), [nodes]);
  const cascades = useCascades(ids);
  const graph = useMemo(() => buildGraph(nodes, inbounds, cascades.byNode), [nodes, inbounds, cascades.byNode]);
  const drafting = useDraftState(graph);
  const warpIds = useMemo(() => warpServers(graph, drafting.draft), [graph, drafting.draft]);
  const warps = useWarps(warpIds);
  const verdicts = useMemo(() => judge(graph, drafting.draft, (r, node) => exitProblem(r, nodes, warps.get(node))), [graph, drafting.draft, nodes, warps]);
  return { cascades, graph, warps, verdicts, ...drafting };
}

/** The apply of the draft, its end said in a toast. */
function useApplyToast(settle: (r: Applied) => void) {
  const toast = useToast();
  return useApplyDraft(
    (r) => {
      settle(r);
      const ok = draftSize(r.applied);
      if (ok === r.total) toast.ok(t("topology.draft.applied", { n: ok }));
      else toast.error(t("topology.draft.partial", { ok, n: r.total }));
    },
    (e) => toast.error(t("topology.draft.failed", { error: errorText(e) })),
  );
}

export function Studio({ nodes, inbounds, actions }: { nodes: readonly Node[]; inbounds: readonly Inbound[]; actions: TopologyViewProps }) {
  const { cascades, graph, warps, verdicts, draft, outcome, onRoute, onIPVersion, discard, settle } = useTopologyModel(nodes, inbounds);
  const [selection, setSelection] = useState<Selection>(null);
  const layout = usePlaced();
  const apply = useApplyToast(settle);
  const busy = apply.isPending;
  const pick = (c: Change) => setSelection(c.kind === "route" ? { kind: "source", key: c.key } : { kind: "node", id: serverNodeId(c.node) });
  const ctx: InspectorCtx = { graph, draft, verdicts, warps, outcome, busy, failedCascades: cascades.failed, select: setSelection, onRoute, onIPVersion, onRetry: cascades.refetch, actions };

  return (
    <ReactFlowProvider>
      <div className="topo">
        <div className="topo-grid">
          <section className="card glass topo-main">
            <Toolbar probing={cascades.fetching} onProbe={cascades.refetch} onReset={layout.reset} />
            <CascadeFailures graph={graph} failed={cascades.failed} onRetry={cascades.refetch} />
            <Canvas
              graph={graph}
              draft={draft}
              verdicts={verdicts}
              selection={selection}
              setSelection={setSelection}
              onRoute={onRoute}
              busy={busy}
              placed={layout.placed}
              onPlace={layout.onPlace}
              epoch={layout.epoch}
            />
            <Legend />
          </section>
          <Inspector selection={selection} ctx={ctx} />
        </div>
        <DraftBar graph={graph} draft={draft} verdicts={verdicts} outcome={outcome} applying={busy} onApply={() => apply.mutate({ graph, draft })} onDiscard={discard} onPick={pick} />
      </div>
    </ReactFlowProvider>
  );
}
