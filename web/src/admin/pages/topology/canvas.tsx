// The canvas of the topology on @xyflow/react: the cards where the admin or the auto layout put
// them, a link per route of the draft and per rule of the server's routing, a new link drawn
// from a protocol's, a transit's or a rule's point to another card, and the keys: Tab through
// the cards and links, Enter picks, Delete sends a picked route straight out, in the draft only.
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
import { same } from "../../../lib/draft";
import { useMediaQuery } from "../../../lib/media";
import type { Target } from "../server-routing/model";
import type { Names } from "../server-routing/text";
import { ConnectingContext, type Connecting } from "./connecting";
import { edgeTypes } from "./edge";
import { autoLayout, connectIssue, EXIT_HEIGHT, GRID, routeTo, savedLinks, serverHeight, serverNodeId, type Draft, type ExitKind, type Graph, type Link, type Route, type SourceKey, type TransitRules, type XY } from "./model";
import { nodeTypes } from "./nodes";
import type { Placed } from "./positions";
import { groupNodeId, memberGroupOf, ruleIssue, ruleKey, ruleOf, routingLayout, spotHeight, targetAt, type Layer, type RoutingSpot, type RuleDraft } from "./routing";
import { routingCardsOf, routingLinksOf, type RouteEdge, type RoutingCard, type RoutingFlowNode, type RuleVerdicts } from "./routing-view";
import { cardsOf, linksOf, type Card, type LinkEdge, type TopoNode, type Verdicts } from "./view";

/** What the canvas has picked: a route's link (by its source), a rule's link, or a card. */
export type Selection = { kind: "source"; key: SourceKey } | { kind: "rule"; id: number } | { kind: "node"; id: string } | null;

type AnyCard = Card | RoutingCard;
type CanvasNode = TopoNode | RoutingFlowNode;
type CanvasEdge = LinkEdge | RouteEdge;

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

type LayoutInput = { servers: { id: number; height: number }[]; links: Link[]; exits: { kind: ExitKind; server: number }[]; routing: RoutingSpot[] };

const routingSpot = (c: RoutingCard): RoutingSpot => ({ id: c.id, kind: c.kind, height: spotHeight(c.kind, c.kind === "profile" ? c.lines.length : 0) });

/** The servers' auto layout, and the routing's band under it. */
function layoutOf(i: LayoutInput): Map<string, XY> {
  const at = autoLayout(i.servers, i.links, i.exits);
  const heights = new Map(i.servers.map((s) => [serverNodeId(s.id), s.height]));
  for (const [id, p] of routingLayout(i.routing, at, (id) => heights.get(id) ?? EXIT_HEIGHT)) at.set(id, p);
  return at;
}

const isRoutingCard = (c: AnyCard): c is RoutingCard => c.kind === "profile" || c.kind === "group" || c.kind === "ext" || c.kind === "way";

/** The auto layout, laid out anew only when the shape changes: a poll of the same servers moves nothing. */
function useAutoLayout(graph: Graph, cards: readonly AnyCard[]): ReadonlyMap<string, XY> {
  const input: LayoutInput = {
    servers: graph.servers.map((n) => ({ id: n.id, height: serverHeight((graph.of.get(n.id) ?? []).filter((s) => s.inbound).length) })),
    links: savedLinks(graph),
    exits: cards.flatMap((c) => (c.kind === "internet" || c.kind === "warp" ? [{ kind: c.kind, server: c.server.id }] : [])),
    routing: cards.filter(isRoutingCard).map(routingSpot),
  };
  const key = JSON.stringify(input);
  return useMemo(() => layoutOf(JSON.parse(key) as LayoutInput), [key]);
}

/** What a card is, for a screen reader, by its type on the canvas. */
const ROLES: Record<NonNullable<CanvasNode["type"]>, () => string> = {
  server: () => t("topology.server.role"),
  exit: () => t("topology.exit.role"),
  profile: () => t("topology.routing.profileRole"),
  group: () => t("topology.routing.groupRole"),
  ext: () => t("topology.routing.extRole"),
  way: () => t("topology.routing.wayRole"),
};

function toNode(c: AnyCard, position: XY): CanvasNode {
  const type = c.kind === "internet" || c.kind === "warp" ? "exit" : c.kind;
  // The card's type and its data go together: the union cannot tell it from the pair.
  return { id: c.id, position, deletable: false, ariaLabel: c.aria, type, data: { card: c }, domAttributes: { "aria-roledescription": ROLES[type]() } } as CanvasNode;
}

/**
 * The canvas's nodes, held in state so a drag or a measure changes only its own node. They
 * follow the cards while rendering (React's way to derive state from props): a card stands
 * where the admin put it, else where the auto layout of the moment says (so a card the draft
 * adds never lands on another), keeps its measured size, and stays under the pointer while it
 * is dragged.
 */
function useCardNodes(cards: readonly AnyCard[], graph: Graph, placed: Placed, epoch: number) {
  const auto = useAutoLayout(graph, cards);
  const place = (id: string) => placed[id] ?? auto.get(id) ?? ORIGIN;
  const [nodes, setNodes] = useState<CanvasNode[]>(() => cards.map((c) => toNode(c, place(c.id))));
  const [from, setFrom] = useState({ cards, epoch });
  if (from.cards !== cards || from.epoch !== epoch) {
    setFrom({ cards, epoch });
    setNodes((prev) => {
      const old = new Map(prev.map((n) => [n.id, n]));
      return cards.map((c) => {
        const was = old.get(c.id);
        if (!was) return toNode(c, place(c.id));
        const position = was.dragging ? was.position : place(c.id);
        // A card a refetch left as it was keeps its node: the canvas draws again only the cards that changed.
        if (was.position.x === position.x && was.position.y === position.y && same((was.data as { card: AnyCard }).card, c)) return was;
        return { ...toNode(c, position), measured: was.measured, dragging: was.dragging } as CanvasNode;
      });
    });
  }
  return [nodes, setNodes, auto] as const;
}

const picked = (s: Selection) => (s?.kind === "node" ? s.id : s?.kind === "rule" ? ruleKey(s.id) : s?.key);

/** What a picked link selects: a rule, a route, or (a group's link to a member) the group's card. */
function linkSelection(id: string): Selection {
  const rule = ruleOf(id);
  if (rule !== null) return { kind: "rule", id: rule };
  const group = memberGroupOf(id);
  return group !== null ? { kind: "node", id: groupNodeId(group) } : { kind: "source", key: id as SourceKey };
}

/** The selection after the canvas picked or let go of something: the last one picked, or none when the picked one was let go. */
function afterPicks(cur: Selection, picks: readonly SelectionChange[], as: (id: string) => Selection): Selection {
  const on = picks.findLast((c) => c.selected);
  if (on) return as(on.id);
  return picks.some((c) => c.id === picked(cur)) ? null : cur;
}

const withSelected = <T extends { selected?: boolean }>(x: T, on: boolean): T => (!!x.selected === on ? x : { ...x, selected: on });

/** Where a link drawn from a row may end: a route of the cascade or a rule's new way out, each as the server takes it. */
function useLinkTargets({ graph, draft, transit, layer, rules, onRoute, onRuleTarget }: CanvasProps) {
  const routeFor = useCallback(
    (handle: string | null | undefined, target: string): { key: SourceKey; route: Route } | null => {
      const s = handle ? graph.source.get(handle as SourceKey) : undefined;
      const r = s ? routeTo(target, s.node) : null;
      return s && r && !connectIssue(graph, draft, transit, s, r) ? { key: s.key, route: r } : null;
    },
    [graph, draft, transit],
  );
  const ruleFor = useCallback(
    (handle: string | null | undefined, target: string): { id: number; target: Target } | null => {
      const id = ruleOf(handle);
      const at = id === null ? undefined : layer?.rule.get(id);
      const to = targetAt(target);
      return layer && at && to && !ruleIssue(graph, draft, layer, rules, at, to) ? { id: at.rule.id, target: to } : null;
    },
    [graph, draft, layer, rules],
  );
  const valid = useCallback((handle: string | null | undefined, target: string) => !!(routeFor(handle, target) ?? ruleFor(handle, target)), [routeFor, ruleFor]);
  /** Puts the link into the draft; the selection it leaves, or null when it may not go there. */
  const apply = useCallback(
    (handle: string | null | undefined, target: string): Selection => {
      const route = routeFor(handle, target);
      if (route) {
        onRoute(route.key, route.route);
        return { kind: "source", key: route.key };
      }
      const rule = ruleFor(handle, target);
      if (!rule) return null;
      onRuleTarget(rule.id, rule.target);
      return { kind: "rule", id: rule.id };
    },
    [routeFor, ruleFor, onRoute, onRuleTarget],
  );
  return useMemo(() => ({ valid, apply }), [valid, apply]);
}

/**
 * Drawing a link: where it may end, the cards lit while it is drawn, and what it gives the
 * draft; the new link is picked, so the inspector shows what the server will say to it.
 */
function useLinkDrawing(props: CanvasProps, cards: readonly AnyCard[]) {
  const { setSelection } = props;
  const targets = useLinkTargets(props);
  const [connecting, setConnecting] = useState<Connecting>(null);
  const link = useCallback(
    (handle: string | null | undefined, target: string) => {
      const next = targets.apply(handle, target);
      if (next) setSelection(next);
    },
    [targets, setSelection],
  );
  const onConnectStart = useCallback(
    (_: MouseEvent | TouchEvent, p: OnConnectStartParams) => {
      const key = p.handleType === "source" ? p.handleId : null;
      setConnecting(key ? { key, valid: new Set(cards.filter((c) => targets.valid(key, c.id)).map((c) => c.id)) } : null);
    },
    [cards, targets],
  );
  return {
    connecting,
    isValidConnection: useCallback((c: Connection | CanvasEdge) => targets.valid(c.sourceHandle, c.target), [targets]),
    onConnect: useCallback((c: Connection) => link(c.sourceHandle, c.target), [link]),
    onReconnect: useCallback((old: CanvasEdge, c: Connection) => link(old.sourceHandle, c.target), [link]),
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

const miniClass = (n: CanvasNode) => (n.type === "server" || n.type === "profile" ? "topo-mini-server" : "topo-mini-exit");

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
} satisfies ReactFlowProps<CanvasNode, CanvasEdge>;

export type CanvasProps = {
  graph: Graph;
  draft: Draft;
  /** Where the relays that take their node's rules send traffic on by them, under the rules' draft. */
  transit: TransitRules;
  verdicts: Verdicts;
  /** The server's routing; null while it is not read. */
  layer: Layer | null;
  rules: RuleDraft;
  ruleVerdicts: RuleVerdicts;
  /** The names of nodes, groups, proxies and protocols, for the routing's words. */
  names: Names;
  selection: Selection;
  setSelection: Dispatch<SetStateAction<Selection>>;
  onRoute: (key: SourceKey, r: Route) => void;
  onRuleTarget: (rule: number, t: Target) => void;
  /** An apply is running: nothing changes the draft meanwhile. */
  busy: boolean;
  placed: Placed;
  onPlace: (id: string, at: XY) => void;
  /** Grows with «Сбросить раскладку»: every card goes back to the auto layout. */
  epoch: number;
};

/** The cards and links of the moment, with what is picked marked, in the page's language. */
function useFlowView({ graph, draft, verdicts, layer, rules, ruleVerdicts, names, selection, busy, placed, epoch }: CanvasProps) {
  const locale = useLocale();
  const motion = !useReducedMotion();
  // The cards' and links' words, and xyflow's, are in the page's language: they follow it.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const cards = useMemo<AnyCard[]>(() => [...cardsOf(graph, draft, verdicts), ...routingCardsOf(layer, rules, ruleVerdicts, names)], [graph, draft, verdicts, layer, rules, ruleVerdicts, names, locale]);
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const routes = useMemo(() => linksOf(graph, draft, verdicts, { motion, busy }), [graph, draft, verdicts, motion, busy, locale]);
  const links = useMemo<CanvasEdge[]>(() => [...routes, ...routingLinksOf(graph, layer, cards.filter(isRoutingCard), { busy }, rules, names)], [routes, graph, layer, cards, busy, rules, names]);
  const aria = useMemo(ariaConfig, [locale]);
  const [nodes, setNodes, layout] = useCardNodes(cards, graph, placed, epoch);
  const shown = useMemo(() => nodes.map((n) => withSelected(n, selection?.kind === "node" && selection.id === n.id)), [nodes, selection]);
  const edges = useMemo(() => links.map((e) => withSelected(e, selection?.kind !== "node" && picked(selection) === e.id)), [links, selection]);
  return { cards, aria, shown, edges, setNodes, layout };
}

/** What the canvas hears: picks become the selection, moves become places, Delete sends a route's link straight out. */
function useFlowEvents({ setSelection, onPlace, onRoute, busy }: CanvasProps, setNodes: Dispatch<SetStateAction<CanvasNode[]>>, wrap: RefObject<HTMLDivElement | null>) {
  const onNodesChange = useCallback(
    (changes: NodeChangeset<CanvasNode>) => {
      const picks = changes.getByType("select");
      if (picks.length) setSelection((cur) => afterPicks(cur, picks, (id) => ({ kind: "node", id })));
      const rest = changes.toArray().filter((c) => c.type !== "select");
      if (rest.length) setNodes((ns) => new NodeChangeset<CanvasNode>(rest).applyTo(ns));
      // The end of a drag, or a move by the arrow keys: the admin placed the card.
      for (const c of changes.getByType("position")) if (!c.dragging && c.position) onPlace(c.id, c.position);
    },
    [setNodes, setSelection, onPlace],
  );
  const onEdgesChange = useCallback(
    (changes: EdgeChangeset<CanvasEdge>) => {
      const picks = changes.getByType("select");
      if (picks.length) setSelection((cur) => afterPicks(cur, picks, linkSelection));
    },
    [setSelection],
  );
  const onBeforeDelete = useCallback(
    async ({ edges: gone }: { nodes: CanvasNode[]; edges: CanvasEdge[] }) => {
      // The canvas's key only: Delete pressed in the inspector or elsewhere on the page leaves
      // the draft alone. Nothing is deleted either way: the link's source goes straight out.
      // xyflow hears the key on the whole document, and the page keeps this view mounted but
      // hidden while the list is shown: a canvas that is not on screen hears nothing. The
      // routing's links are not deletable: a rule's way out changes by a drag or in the inspector.
      const canvas = wrap.current;
      const shown = !!canvas && canvas.getClientRects().length > 0;
      const focus = document.activeElement;
      const here = shown && (!focus || focus === document.body || canvas.contains(focus));
      if (here && !busy) for (const e of gone) if (e.type === "link") onRoute(e.id as SourceKey, { outbound: "direct" });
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
        <ReactFlow<CanvasNode, CanvasEdge>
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
          {wide ? <MiniMap<CanvasNode> pannable zoomable nodeClassName={miniClass} /> : null}
        </ReactFlow>
      </ConnectingContext.Provider>
    </div>
  );
}
