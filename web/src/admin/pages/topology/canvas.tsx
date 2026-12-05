// The canvas of the topology on @xyflow/react: the cards where the admin or the auto layout put
// them, a link per route of the draft, a new link drawn from a protocol's (or a transit's)
// point to another card, and the keys: Tab through the cards and links, Enter picks, Delete
// sends a picked link straight out, in the draft only.
import {
  Background,
  BackgroundVariant,
  Controls,
  MiniMap,
  NodeChangeset,
  ReactFlow,
  useNodesInitialized,
  useReactFlow,
  type AriaLabelConfig,
  type Connection,
  type EdgeChangeset,
  type OnConnectStartParams,
  type ReactFlowProps,
  type SelectionChange,
} from "@xyflow/react";
import { useReducedMotion } from "motion/react";
import { useCallback, useEffect, useMemo, useRef, useState, type Dispatch, type RefObject, type SetStateAction } from "react";
import { t, tMaybe, useLocale } from "../../../i18n";
import { useMediaQuery } from "../../../lib/media";
import { ConnectingContext, type Connecting } from "./connecting";
import { edgeTypes } from "./edge";
import { autoLayout, connectIssue, GRID, routeTo, savedLinks, serverHeight, type Draft, type ExitKind, type Graph, type Link, type Route, type SourceKey, type XY } from "./model";
import { nodeTypes } from "./nodes";
import type { Placed } from "./positions";
import { cardsOf, linksOf, type Card, type LinkEdge, type TopoNode, type Verdicts } from "./view";

/** What the canvas has picked: a link (by its source) or a card. */
export type Selection = { kind: "source"; key: SourceKey } | { kind: "node"; id: string } | null;

const SNAP: [number, number] = [GRID, GRID];
/** Delete, and the key that deletes backwards on a Mac keyboard. */
const DELETE_KEYS = ["Delete", "Backspace"];
/** In xyflow 13 a bare number of padding is pixels (it was a share of the view before). */
const FIT = { padding: 32, maxZoom: 1 };
const MIN_ZOOM = 0.2;
const MAX_ZOOM = 1.6;
/** The mini map from a tablet's width up: on a phone it would cover the cards. */
const WIDE = "(min-width: 640px)";
const ORIGIN: XY = { x: 0, y: 0 };

type LayoutInput = { servers: { id: number; height: number }[]; links: Link[]; exits: { kind: ExitKind; server: number }[] };

/** The auto layout, laid out anew only when the shape changes: a poll of the same servers moves nothing. */
function useAutoLayout(graph: Graph, cards: readonly Card[]): ReadonlyMap<string, XY> {
  const input: LayoutInput = {
    servers: graph.servers.map((n) => ({ id: n.id, height: serverHeight((graph.of.get(n.id) ?? []).filter((s) => s.inbound).length) })),
    links: savedLinks(graph),
    exits: cards.flatMap((c) => (c.kind === "server" ? [] : [{ kind: c.kind, server: c.server.id }])),
  };
  const key = JSON.stringify(input);
  return useMemo(() => {
    const i = JSON.parse(key) as LayoutInput;
    return autoLayout(i.servers, i.links, i.exits);
  }, [key]);
}

function toNode(c: Card, position: XY): TopoNode {
  const base = { id: c.id, position, deletable: false, ariaLabel: c.aria };
  return c.kind === "server"
    ? { ...base, type: "server", data: { card: c }, domAttributes: { "aria-roledescription": t("topology.server.role") } }
    : { ...base, type: "exit", data: { card: c }, domAttributes: { "aria-roledescription": t("topology.exit.role") } };
}

/**
 * The canvas's nodes, held in state so a drag or a measure changes only its own node. They
 * follow the cards while rendering (React's way to derive state from props): a card stands
 * where the admin put it, else where the auto layout of the moment says (so a card the draft
 * adds never lands on another), keeps its measured size, and stays under the pointer while it
 * is dragged.
 */
function useCardNodes(cards: readonly Card[], graph: Graph, placed: Placed, epoch: number) {
  const auto = useAutoLayout(graph, cards);
  const place = (id: string) => placed[id] ?? auto.get(id) ?? ORIGIN;
  const [nodes, setNodes] = useState<TopoNode[]>(() => cards.map((c) => toNode(c, place(c.id))));
  const [from, setFrom] = useState({ cards, epoch });
  if (from.cards !== cards || from.epoch !== epoch) {
    setFrom({ cards, epoch });
    setNodes((prev) => {
      const old = new Map(prev.map((n) => [n.id, n]));
      return cards.map((c) => {
        const was = old.get(c.id);
        if (!was) return toNode(c, place(c.id));
        return { ...toNode(c, was.dragging ? was.position : place(c.id)), measured: was.measured, dragging: was.dragging };
      });
    });
  }
  return [nodes, setNodes, auto] as const;
}

const picked = (s: Selection) => (s?.kind === "node" ? s.id : s?.key);

/** The selection after the canvas picked or let go of something: the last one picked, or none when the picked one was let go. */
function afterPicks(cur: Selection, picks: readonly SelectionChange[], as: (id: string) => Selection): Selection {
  const on = picks.findLast((c) => c.selected);
  if (on) return as(on.id);
  return picks.some((c) => c.id === picked(cur)) ? null : cur;
}

const withSelected = <T extends { selected?: boolean }>(x: T, on: boolean): T => (!!x.selected === on ? x : { ...x, selected: on });

/**
 * Drawing a link: where it may end, the cards lit while it is drawn, and the route it gives
 * the draft; the new link is picked, so the inspector shows what the server will say to it.
 */
function useLinkDrawing({ graph, draft, onRoute, setSelection }: CanvasProps, cards: readonly Card[]) {
  const [connecting, setConnecting] = useState<Connecting>(null);
  const routeFor = useCallback(
    (handle: string | null | undefined, target: string) => {
      const s = handle ? graph.source.get(handle as SourceKey) : undefined;
      const r = s ? routeTo(target, s.node) : null;
      return s && r && !connectIssue(graph, draft, s, r) ? { key: s.key, route: r } : null;
    },
    [graph, draft],
  );
  const link = useCallback(
    (handle: string | null | undefined, target: string) => {
      const ok = routeFor(handle, target);
      if (!ok) return;
      onRoute(ok.key, ok.route);
      setSelection({ kind: "source", key: ok.key });
    },
    [routeFor, onRoute, setSelection],
  );
  const onConnectStart = useCallback(
    (_: MouseEvent | TouchEvent, p: OnConnectStartParams) => {
      const key = p.handleType === "source" ? p.handleId : null;
      setConnecting(key ? { key: key as SourceKey, valid: new Set(cards.filter((c) => routeFor(key, c.id)).map((c) => c.id)) } : null);
    },
    [cards, routeFor],
  );
  return {
    connecting,
    isValidConnection: useCallback((c: Connection | LinkEdge) => !!routeFor(c.sourceHandle, c.target), [routeFor]),
    onConnect: useCallback((c: Connection) => link(c.sourceHandle, c.target), [link]),
    onReconnect: useCallback((old: LinkEdge, c: Connection) => link(old.sourceHandle, c.target), [link]),
    onConnectStart,
    onConnectEnd: useCallback(() => setConnecting(null), []),
  };
}

/** xyflow's own words for its parts and keys, in the page's language. */
function ariaConfig(): Partial<AriaLabelConfig> {
  return {
    "node.a11yDescription.default": t("topology.a11y.node"),
    "node.a11yDescription.keyboardDisabled": t("topology.a11y.node"),
    "node.a11yDescription.ariaLiveMessage": ({ direction, x, y }) => t("topology.a11y.moved", { direction: tMaybe(`topology.a11y.dir.${direction}`) ?? direction, x, y }),
    "edge.a11yDescription.default": t("topology.a11y.edge"),
    "controls.ariaLabel": t("topology.a11y.controls"),
    "controls.zoomIn.ariaLabel": t("topology.a11y.zoomIn"),
    "controls.zoomOut.ariaLabel": t("topology.a11y.zoomOut"),
    "controls.fitView.ariaLabel": t("topology.a11y.fitView"),
    "minimap.ariaLabel": t("topology.a11y.minimap"),
  };
}

const miniClass = (n: TopoNode) => (n.type === "server" ? "topo-mini-server" : "topo-mini-exit");

/** What does not change from one render to the next: the grid, the zoom, the keys. */
const FLOW_OPTIONS = {
  nodeTypes,
  edgeTypes,
  deleteKeyCode: DELETE_KEYS,
  // One thing picked at a time: the inspector shows one.
  selectionKeyCode: null,
  multiSelectionKeyCode: null,
  snapToGrid: true,
  snapGrid: SNAP,
  fitView: true,
  fitViewOptions: FIT,
  minZoom: MIN_ZOOM,
  maxZoom: MAX_ZOOM,
  // The top corner: the controls and the mini map hold the bottom ones.
  attributionPosition: "top-right",
} satisfies ReactFlowProps<TopoNode, LinkEdge>;

export type CanvasProps = {
  graph: Graph;
  draft: Draft;
  verdicts: Verdicts;
  selection: Selection;
  setSelection: Dispatch<SetStateAction<Selection>>;
  onRoute: (key: SourceKey, r: Route) => void;
  /** An apply is running: nothing changes the draft meanwhile. */
  busy: boolean;
  placed: Placed;
  onPlace: (id: string, at: XY) => void;
  /** Grows with «Сбросить раскладку»: every card goes back to the auto layout. */
  epoch: number;
};

/** The cards and links of the moment, with what is picked marked, in the page's language. */
function useFlowView({ graph, draft, verdicts, selection, busy, placed, epoch }: CanvasProps) {
  const locale = useLocale();
  const motion = !useReducedMotion();
  // The cards' and links' words, and xyflow's, are in the page's language: they follow it.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const cards = useMemo(() => cardsOf(graph, draft, verdicts), [graph, draft, verdicts, locale]);
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const links = useMemo(() => linksOf(graph, draft, verdicts, { motion, busy }), [graph, draft, verdicts, motion, busy, locale]);
  const aria = useMemo(ariaConfig, [locale]);
  const [nodes, setNodes, layout] = useCardNodes(cards, graph, placed, epoch);
  const shown = useMemo(() => nodes.map((n) => withSelected(n, selection?.kind === "node" && selection.id === n.id)), [nodes, selection]);
  const edges = useMemo(() => links.map((e) => withSelected(e, selection?.kind === "source" && selection.key === e.id)), [links, selection]);
  return { cards, aria, shown, edges, setNodes, layout };
}

/** What the canvas hears: picks become the selection, moves become places, Delete sends a link straight out. */
function useFlowEvents({ setSelection, onPlace, onRoute, busy }: CanvasProps, setNodes: Dispatch<SetStateAction<TopoNode[]>>, wrap: RefObject<HTMLDivElement | null>) {
  const onNodesChange = useCallback(
    (changes: NodeChangeset<TopoNode>) => {
      const picks = changes.getByType("select");
      if (picks.length) setSelection((cur) => afterPicks(cur, picks, (id) => ({ kind: "node", id })));
      const rest = changes.toArray().filter((c) => c.type !== "select");
      if (rest.length) setNodes((ns) => new NodeChangeset<TopoNode>(rest).applyTo(ns));
      // The end of a drag, or a move by the arrow keys: the admin placed the card.
      for (const c of changes.getByType("position")) if (!c.dragging && c.position) onPlace(c.id, c.position);
    },
    [setNodes, setSelection, onPlace],
  );
  const onEdgesChange = useCallback(
    (changes: EdgeChangeset<LinkEdge>) => {
      const picks = changes.getByType("select");
      if (picks.length) setSelection((cur) => afterPicks(cur, picks, (id) => ({ kind: "source", key: id as SourceKey })));
    },
    [setSelection],
  );
  const onBeforeDelete = useCallback(
    async ({ edges: gone }: { nodes: TopoNode[]; edges: LinkEdge[] }) => {
      // The canvas's key only: Delete pressed in the inspector or elsewhere on the page leaves
      // the draft alone. Nothing is deleted either way: the link's source goes straight out.
      // xyflow hears the key on the whole document, and the page keeps this view mounted but
      // hidden while the list is shown: a canvas that is not on screen hears nothing.
      const canvas = wrap.current;
      const shown = !!canvas && canvas.getClientRects().length > 0;
      const focus = document.activeElement;
      const here = shown && (!focus || focus === document.body || canvas.contains(focus));
      if (here && !busy) for (const e of gone) onRoute(e.id as SourceKey, { outbound: "direct" });
      return false;
    },
    [busy, onRoute, wrap],
  );
  return { onNodesChange, onEdgesChange, onBeforeDelete };
}

/**
 * The picture is fitted while its shape still settles: the cascades arrive after the nodes and
 * add cards and links, and xyflow's own fitView fits only the first ones. It waits for every
 * card's size (xyflow measures new cards after they render). Once the admin moved the view it
 * stays where they put it, until «Сбросить раскладку»; a hidden canvas (the list is shown) has
 * no size to fit. Returns the handler that tells the admin's moves from the fits.
 */
function useAutoFit(wrap: RefObject<HTMLDivElement | null>, layout: ReadonlyMap<string, XY>, epoch: number) {
  const { fitView } = useReactFlow();
  const measured = useNodesInitialized();
  const moved = useRef(false);
  useEffect(() => {
    const canvas = wrap.current;
    if (!measured || moved.current || !canvas || canvas.getClientRects().length === 0) return;
    void fitView(FIT);
  }, [wrap, measured, layout, fitView]);
  useEffect(() => {
    if (epoch === 0) return;
    moved.current = false;
    void fitView(FIT);
  }, [epoch, fitView]);
  return useCallback((e: MouseEvent | TouchEvent | null) => {
    if (e) moved.current = true;
  }, []);
}

export function Canvas(props: CanvasProps) {
  const { busy, epoch } = props;
  const wide = useMediaQuery(WIDE);
  const wrap = useRef<HTMLDivElement>(null);
  const view = useFlowView(props);
  const events = useFlowEvents(props, view.setNodes, wrap);
  const drawing = useLinkDrawing(props, view.cards);
  const onMoveStart = useAutoFit(wrap, view.layout, epoch);

  return (
    <div ref={wrap} className="topo-canvas" role="group" aria-label={t("topology.canvas")}>
      <ConnectingContext.Provider value={drawing.connecting}>
        <ReactFlow<TopoNode, LinkEdge>
          {...FLOW_OPTIONS}
          nodes={view.shown}
          edges={view.edges}
          {...events}
          onMoveStart={onMoveStart}
          isValidConnection={drawing.isValidConnection}
          onConnect={drawing.onConnect}
          onConnectStart={drawing.onConnectStart}
          onConnectEnd={drawing.onConnectEnd}
          onClickConnectStart={drawing.onConnectStart}
          onClickConnectEnd={drawing.onConnectEnd}
          onReconnect={drawing.onReconnect}
          nodesConnectable={!busy}
          edgesReconnectable={!busy}
          ariaLabelConfig={view.aria}
        >
          <Background variant={BackgroundVariant.Dots} gap={GRID} />
          <Controls showInteractive={false} />
          {wide ? <MiniMap<TopoNode> pannable zoomable nodeClassName={miniClass} /> : null}
        </ReactFlow>
      </ConnectingContext.Provider>
    </div>
  );
}
