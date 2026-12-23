// «Серверы»: the nodes with their protocols, as a list of node cards, as the topology of where
// their traffic leaves, or as the server's routing (the rules that send it elsewhere). The page
// holds the drawers (a node's, a protocol's, the order of the subscription) and the protocols
// ticked across the nodes for the bulk exit.
import { useMutation, useQueryClient, type QueryClient, type UseQueryResult } from "@tanstack/react-query";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { ArrowUpCircle, ArrowUpDown, Layers, Pencil, Plus, TriangleAlert } from "lucide-react";
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState, type CSSProperties, type Dispatch, type SetStateAction } from "react";
import { api, ApiError, errorText, unwrap, type Inbound, type Schemas } from "../../api/client";
import { qk, useInbounds, useLocalNode, useNodes } from "../../api/hooks";
import { Confirm } from "../../components/overlay";
import { QueryBoundary, StaleNotice } from "../../components/query";
import { TagFilter } from "../../components/tags";
import { useToast } from "../../components/toast";
import { Button, EmptyState, PageHeader, Segmented, Skeleton } from "../../components/ui";
import { t } from "../../i18n";
import { ownNode } from "../../lib/local-node";
import { nodeLabel } from "../../lib/node-label";
import { NODES_VIEWS, type NodesView, type RoutingAddress } from "../search";
import { ExitBar } from "./inbound/exit-bar";
import { CascadeDrawer } from "./node-cascade";
import { NodeCheckDrawer, type FixActions } from "./node-check";
import { NodeClientsDrawer } from "./node-clients";
import { NodeReportsDrawer } from "./node-reports";
import { SpeedDrawer } from "./node-speed";
import { NodeTrafficDrawer } from "./node-traffic";
import { WarpDrawer } from "./node-warp";
import { BalanceGroups } from "./nodes-balance";
import { NodesBulkBar } from "./nodes/bulk-bar";
import { MAX_BULK_NODES, toggleNodeSelection } from "./nodes/bulk-model";
import { NodeCard, updatable, updating, type NodeAction } from "./nodes/card";
import { AddNodeDrawer, EditNodeDrawer, KeyDrawer, type Joined } from "./nodes/drawers";
import { NodeOrderPanel } from "./nodes/order-panel";
import { NodeProfilesDrawer } from "./nodes/profiles-drawer";
import { ProtocolDrawers, type ProtocolOpen } from "./nodes/protocol-drawers";
import { NodeProtocols, type ProtocolActions } from "./nodes/protocols";
import { activeTag, groupByNode, orderEntry, shownRows, tagView, toggled } from "./nodes/protocols-model";
import { ServerOrderDrawer } from "./server-order/order-drawer";

export type Node = Schemas["NodeInfo"];

/** A node's drawer or question open on the page: one at a time. */
type NodeOpen = NodeAction & { node: Node };

// The topology (@xyflow/react) and the routing are chunks of their own, fetched when the view is first opened.
const TopologyView = lazy(() => import("./topology"));
const RoutingView = lazy(() => import("./server-routing"));
/** The topology's canvas (topology.css .topo-canvas) plus about 120px of its card: the page does not jump when the code arrives. */
const TOPOLOGY_PENDING: CSSProperties = { height: "calc(clamp(480px, calc(100dvh - 320px), 960px) + 120px)", borderRadius: 20 };
/** The routing's geo bases and its first tab, about. */
const ROUTING_PENDING: CSSProperties = { height: 420, borderRadius: 20 };
const NONE: readonly Inbound[] = [];
/** The prefix of qk.cascade(id): all the cascades. */
const CASCADES = ["cascade"] as const;

/** A change that moves the nodes' list moves the protocols' too, and back. */
function refreshNodes(qc: QueryClient) {
  void qc.invalidateQueries({ queryKey: qk.nodes });
  void qc.invalidateQueries({ queryKey: qk.inbounds });
}

export function NodesPage() {
  const nodes = useNodes();
  const inbounds = useInbounds();
  const [open, setOpen] = useState<NodeOpen | null>(null);
  const [protocol, setProtocol] = useState<ProtocolOpen | null>(null);
  const address = useNodesAddress(nodes.data, setOpen);
  const update = useNodeUpdate(nodes.data);
  const [adding, setAdding] = useState(false);
  const [profilesOpen, setProfilesOpen] = useState(false);
  // «Порядок в подписке»: every server, across the nodes.
  const [serversOpen, setServersOpen] = useState(false);
  // The order of the nodes shows only while the admin orders them: most of the time it is noise.
  const [ordering, setOrdering] = useState(false);
  const list = useListState(nodes.data, inbounds.data, ordering);
  const order = ordering ? null : orderEntry(nodes.data?.length ?? 0, inbounds.data?.length ?? 0);
  const protocolActions = useMemo<ProtocolActions>(
    () => ({
      add: (node) => setProtocol({ kind: "add", node }),
      edit: (inbound) => setProtocol({ kind: "edit", inbound }),
      copy: (inbound) => setProtocol({ kind: "copy", inbound }),
      remove: (inbound) => setProtocol({ kind: "remove", inbound }),
      exit: (node, inbound) => setOpen({ kind: "cascade", node, focus: inbound.id }),
    }),
    [],
  );
  // The ticks belong to the list on screen: another view or the nodes' order takes them away.
  const startOrder = () => {
    list.clear();
    list.clearNodes();
    if (order === "nodes") setOrdering(true);
    else setServersOpen(true);
  };
  const switchView = (v: NodesView) => {
    list.clear();
    list.clearNodes();
    address.setView(v);
  };
  const topology = address.view === "topology" && !ordering;
  const routing = address.view === "routing" && !ordering;
  // Once opened the topology stays mounted, hidden: its unapplied draft lives in its state and
  // switching to the list or to the order must not throw it away.
  const [topologyOpened, setTopologyOpened] = useState(false);
  if (topology && !topologyOpened) setTopologyOpened(true);
  const showBars = !(topology || routing || ordering);
  return (
    <>
      <PageHeader
        title={t("nav.nodes")}
        sub={t("nodes.subtitle")}
        actions={<PageActions view={address.view} onView={switchView} locked={ordering} order={order} onOrder={startOrder} update={update} onProfiles={() => setProfilesOpen(true)} onAdd={() => setAdding(true)} />}
      />
      {topologyOpened ? (
        <div hidden={!topology}>
          <Suspense fallback={<Skeleton style={TOPOLOGY_PENDING} />}>
            <TopologyView
              onEditNode={(node, tab) => setOpen({ kind: "edit", node, tab })}
              onCascade={(node, focus) => setOpen({ kind: "cascade", node, focus })}
              onEditInbound={protocolActions.edit}
              onAddInbound={protocolActions.add}
              onAddNode={() => setAdding(true)}
              onRouting={address.toRouting}
            />
          </Suspense>
        </div>
      ) : null}
      {routing ? (
        <Suspense fallback={<Skeleton style={ROUTING_PENDING} />}>
          <RoutingView address={address.routing} go={address.toRouting} />
        </Suspense>
      ) : null}
      {topology || routing ? null : (
        <ServerList
          nodes={nodes}
          inbounds={inbounds}
          list={list}
          ordering={ordering}
          onOrdered={() => setOrdering(false)}
          onServers={() => setServersOpen(true)}
          onAdd={() => setAdding(true)}
          update={update}
          onOpen={setOpen}
          actions={protocolActions}
        />
      )}
      <NodeDrawers open={open} setOpen={setOpen} nodes={nodes.data} address={address} adding={adding} setAdding={setAdding} update={update} />
      <ProtocolDrawers open={protocol} onClose={() => setProtocol(null)} />
      <ServerOrderDrawer open={serversOpen} onClose={() => setServersOpen(false)} />
      <NodeProfilesDrawer open={profilesOpen} onClose={() => setProfilesOpen(false)} />
      <ExitBar chosen={showBars ? list.chosen : []} nodes={nodes.data ?? []} clear={list.clear} />
      <NodesBulkBar
        chosen={showBars ? list.chosenNodes : []}
        allCount={list.shown.nodes.length}
        onSelectAll={list.selectAllNodes}
        clear={list.clearNodes}
        clearIds={list.clearNodeIds}
      />
    </>
  );
}

type NodesAddress = ReturnType<typeof useNodesAddress>;

/**
 * What the address asks of the page: the view (with the routing's tab, profile and rule), a
 * node's card (the palette's link) or a new node's form. Closing what it opened keeps the view
 * the admin is on; another view leaves the routing's places behind.
 */
function useNodesAddress(list: Node[] | undefined, setOpen: Dispatch<SetStateAction<NodeOpen | null>>) {
  const search = useSearch({ from: "/_app/nodes" });
  const navigate = useNavigate({ from: "/nodes" });
  const clear = useCallback(() => void navigate({ search: (s) => ({ view: s.view, rtab: s.rtab, profile: s.profile, rule: s.rule }), replace: true }), [navigate]);
  const setView = (v: NodesView) => void navigate({ search: (s) => ({ node: s.node, add: s.add, view: v === "list" ? undefined : v }), replace: true });
  const toRouting = useCallback((to: RoutingAddress) => void navigate({ search: (s) => ({ node: s.node, add: s.add, view: "routing" as const, ...to }), replace: true }), [navigate]);
  const routing: RoutingAddress = useMemo(() => ({ rtab: search.rtab, profile: search.profile, rule: search.rule }), [search.rtab, search.profile, search.rule]);
  // A node named in the address opens once its list is here, as it was then: the card's form
  // is not filled again by every refresh of the list. The address losing it (Back) closes the card.
  const [linked, setLinked] = useState<number | undefined>();
  if (search.node !== linked && (!search.node || list)) {
    setLinked(search.node);
    const n = search.node ? list?.find((x) => x.id === search.node) : undefined;
    if (n) setOpen({ kind: "edit", node: n });
    else if (!search.node) setOpen((o) => (o?.kind === "edit" ? null : o));
  }
  // A node that is not there (removed, or a hand-made link) leaves the address.
  const missing = !!search.node && !!list && !list.some((x) => x.id === search.node);
  useEffect(() => {
    if (missing) clear();
  }, [missing, clear]);
  return { view: search.view ?? "list", setView, clear, add: !!search.add, node: search.node, routing, toRouting };
}

type NodeUpdate = ReturnType<typeof useNodeUpdate>;

/**
 * Updating a node, or every one that is behind, after a question. The node's server does the
 * update (a backup, the signed release, a restart): this only asks.
 */
function useNodeUpdate(list: Node[] | undefined) {
  const qc = useQueryClient();
  const toast = useToast();
  const [asking, ask] = useState<Node | "all" | null>(null);
  const mutation = useMutation({
    mutationFn: async (id: number | "all") => {
      if (id === "all") await unwrap(api.POST("/api/v1/nodes/update-all"));
      else await unwrap(api.POST("/api/v1/nodes/{id}/update", { params: { path: { id } } }));
    },
    onSuccess: () => {
      toast.ok(t("nodes.updateAsked"));
      ask(null);
    },
    onSettled: () => refreshNodes(qc),
    onError: (e) => {
      toast.error(errorText(e));
      ask(null);
    },
  });
  return { asking, ask, mutation, behind: (list ?? []).filter(updatable) };
}

type ListState = ReturnType<typeof useListState>;

/** The list's tag filter and the protocols ticked in it. Ordering needs every node, so it filters nothing. */
function useListState(nodeList: Node[] | undefined, inboundList: Inbound[] | undefined, ordering: boolean) {
  const [tag, setTag] = useState("");
  const [selected, setSelected] = useState<ReadonlySet<number>>(() => new Set());
  const [selectedNodes, setSelectedNodes] = useState<ReadonlySet<number>>(() => new Set());
  const byNode = useMemo(() => groupByNode(inboundList ?? NONE), [inboundList]);
  // The tags of the nodes and of the protocols: either shows the node.
  const items = useMemo(() => [...(nodeList ?? []), ...(inboundList ?? [])], [nodeList, inboundList]);
  const filter = ordering ? "" : activeTag(tag, items);
  const shown = useMemo(() => tagView(nodeList ?? [], byNode, filter), [nodeList, byNode, filter]);
  // Only what is on screen counts: a protocol gone from the list or from the filter leaves the bulk exit.
  const chosen = useMemo(() => shownRows(shown).filter((i) => selected.has(i.id)), [shown, selected]);
  const chosenNodes = useMemo(() => shown.nodes.filter((n) => selectedNodes.has(n.id)), [shown.nodes, selectedNodes]);
  const clear = useCallback(() => setSelected(new Set()), []);
  const clearNodes = useCallback(() => setSelectedNodes(new Set()), []);
  const clearNodeIds = useCallback((ids: readonly number[]) => {
    setSelectedNodes((s) => {
      const next = new Set(s);
      for (const id of ids) next.delete(id);
      return next;
    });
  }, []);
  const pick = useCallback((id: number) => {
    setSelectedNodes(new Set());
    setSelected((s) => toggled(s, id));
  }, []);
  const pickNode = useCallback((id: number) => {
    setSelected(new Set());
    setSelectedNodes((s) => toggleNodeSelection(s, id));
  }, []);
  const selectAllNodes = useCallback(() => {
    setSelected(new Set());
    setSelectedNodes(new Set(shown.nodes.slice(0, MAX_BULK_NODES).map((n) => n.id)));
  }, [shown.nodes]);
  const filterBy = (v: string) => {
    setTag(v);
    clear();
    clearNodes();
  };
  return { byNode, items, filter, shown, chosen, chosenNodes, selected, selectedNodes, pick, pickNode, selectAllNodes, clear, clearNodes, clearNodeIds, filterBy };
}

function PageActions({
  view,
  onView,
  locked,
  order,
  onOrder,
  update,
  onProfiles,
  onAdd,
}: {
  view: NodesView;
  onView: (v: NodesView) => void;
  /** The nodes are being ordered: the view waits until that is saved or dropped. */
  locked: boolean;
  order: "nodes" | "servers" | null;
  onOrder: () => void;
  update: NodeUpdate;
  onProfiles: () => void;
  onAdd: () => void;
}) {
  const behind = update.behind;
  return (
    <div className="flex flex-wrap items-center justify-end gap-2">
      <Segmented value={view} label={t("servers.view.label")} options={NODES_VIEWS.map((v) => ({ value: v, label: t(`servers.view.${v}`) }))} onChange={onView} disabled={locked} />
      {/* One way into the order of the subscription: the nodes' order with several, the servers' with one. */}
      {order ? (
        <Button onClick={onOrder} aria-label={t("serverOrder.title")}>
          <ArrowUpDown size={18} aria-hidden />
          <span className="max-[760px]:hidden">{t("serverOrder.title")}</span>
        </Button>
      ) : null}
      {behind.length > 1 ? (
        <Button loading={update.mutation.isPending && update.mutation.variables === "all"} disabled={update.mutation.isPending || behind.some(updating)} onClick={() => update.ask("all")} aria-label={t("nodes.updateAll", { n: behind.length })}>
          <ArrowUpCircle size={18} aria-hidden />
          <span className="max-[760px]:hidden">{t("nodes.updateAll", { n: behind.length })}</span>
        </Button>
      ) : null}
      <Button onClick={onProfiles} aria-label={t("nodes.profiles.title")}>
        <Layers size={18} aria-hidden />
        <span className="max-[760px]:hidden">{t("nodes.profiles.title")}</span>
      </Button>
      <Button variant="primary" onClick={onAdd} aria-label={t("nodes.add")}>
        <Plus size={18} aria-hidden />
        <span className="max-[760px]:hidden">{t("nodes.add")}</span>
      </Button>
    </div>
  );
}

/** The node cards with their protocols, or the order of the nodes while the admin orders them. */
function ServerList({
  nodes,
  inbounds,
  list,
  ordering,
  onOrdered,
  onServers,
  onAdd,
  update,
  onOpen,
  actions,
}: {
  nodes: UseQueryResult<Node[]>;
  inbounds: UseQueryResult<Inbound[]>;
  list: ListState;
  ordering: boolean;
  onOrdered: () => void;
  onServers: () => void;
  /** Opens the form of a new node: the way on from the empty page of a panel installed alone. */
  onAdd: () => void;
  update: NodeUpdate;
  onOpen: (o: NodeOpen) => void;
  actions: ProtocolActions;
}) {
  const asked = update.mutation.isPending ? update.mutation.variables : undefined;
  const localNode = useLocalNode();
  return (
    <>
      {nodes.data ? <BalanceGroups nodes={nodes.data} /> : null}
      {nodes.data && !ordering ? <TagFilter items={list.items} value={list.filter} onChange={list.filterBy} /> : null}
      <QueryBoundary
        query={nodes}
        pending={
          <div className="grid grid-cols-[minmax(0,1fr)] gap-4 lg:grid-cols-2">
            {[0, 1].map((i) => (
              <Skeleton key={i} style={{ height: 220, borderRadius: 20 }} />
            ))}
          </div>
        }
        wrap={(state) => <section className="card glass">{state}</section>}
      >
        {(all) => {
          if (all.length === 0) {
            return (
              <section className="card glass">
                <EmptyState title={t("nodes.emptyTitle")} text={localNode ? t("nodes.emptyText") : t("nodes.emptyTextAlone")}>
                  {localNode ? null : (
                    <Button variant="primary" onClick={onAdd}>
                      <Plus size={18} aria-hidden /> {t("nodes.add")}
                    </Button>
                  )}
                </EmptyState>
              </section>
            );
          }
          if (ordering && all.length > 1) return <NodeOrderPanel nodes={all} onDone={onOrdered} onServers={onServers} />;
          return <NodeCards all={all} inbounds={inbounds} list={list} asked={asked} update={update} onOpen={onOpen} actions={actions} />;
        }}
      </QueryBoundary>
    </>
  );
}

/** The cards of the nodes the filter shows, each with its protocols. */
function NodeCards({
  all,
  inbounds,
  list,
  asked,
  update,
  onOpen,
  actions,
}: {
  all: Node[];
  inbounds: UseQueryResult<Inbound[]>;
  list: ListState;
  /** The node being updated now, or "all". */
  asked: number | "all" | undefined;
  update: NodeUpdate;
  onOpen: (o: NodeOpen) => void;
  actions: ProtocolActions;
}) {
  const own = ownNode(all, useLocalNode());
  return (
    <>
      <ProtocolsLoadState query={inbounds} />
      {/* Cards as tall as their own content: a short one does not stretch to its neighbour. */}
      <div className="grid grid-cols-[minmax(0,1fr)] items-start gap-4 lg:grid-cols-2">
        {all.length > 1 && own && !own.name ? (
          <div className="banner warn lg:col-span-2" role="status">
            <Pencil size={18} className="shrink-0" aria-hidden />
            <span>{t("nodes.nameLocalHint")}</span>
          </div>
        ) : null}
        {list.shown.nodes.map((n, idx) => (
          <NodeCard key={n.id} n={n} idx={idx} selected={list.selectedNodes.has(n.id)} onToggle={() => list.pickNode(n.id)} updating={asked === n.id} busy={update.mutation.isPending} onUpdate={() => update.ask(n)} onOpen={(a) => onOpen({ ...a, node: n })}>
            <NodeProtocols node={n} nodes={all} rows={inbounds.data ? (list.shown.rows.get(n.id) ?? NONE) : undefined} total={list.byNode.get(n.id)?.length ?? 0} tag={list.filter} failed={inbounds.isError} selected={list.selected} onPick={list.pick} actions={actions} />
          </NodeCard>
        ))}
      </div>
    </>
  );
}

/** The protocols' list did not load or did not refresh: the cards show the nodes all the same. */
function ProtocolsLoadState({ query }: { query: UseQueryResult<Inbound[]> }) {
  if (!query.isError) return null;
  if (query.data) return <StaleNotice onRetry={() => void query.refetch()} retrying={query.isFetching} />;
  return (
    <div className="banner err" role="alert">
      <TriangleAlert size={16} className="shrink-0" aria-hidden />
      <span className="min-w-0 flex-1">{t("servers.protocols.loadFailed", { error: errorText(query.error) })}</span>
      <Button size="sm" variant="ghost" loading={query.isFetching} onClick={() => void query.refetch()}>
        {t("common.retry")}
      </Button>
    </div>
  );
}

/** Every drawer and question of a node, and the new node's form with its key. */
function NodeDrawers({
  open,
  setOpen,
  nodes,
  address,
  adding,
  setAdding,
  update,
}: {
  open: NodeOpen | null;
  setOpen: Dispatch<SetStateAction<NodeOpen | null>>;
  nodes: Node[] | undefined;
  address: NodesAddress;
  adding: boolean;
  setAdding: (v: boolean) => void;
  update: NodeUpdate;
}) {
  const [joined, setJoined] = useState<Joined | null>(null);
  const close = () => setOpen(null);
  const of = (kind: NodeOpen["kind"]) => (open?.kind === kind ? open.node : null);
  const named = (n: Node | null) => (n ? { id: n.id, name: nodeLabel(n) } : null);
  const fixesFor = (n: Node | null | undefined, done: () => void) => fixActions(n, done, setOpen, update.ask);
  const check = of("check");
  return (
    <>
      <AddNodeDrawer
        open={adding || address.add}
        onOpenChange={(v) => {
          setAdding(v);
          if (!v && address.add) address.clear();
        }}
        onJoined={(j) => {
          setAdding(false);
          if (address.add) address.clear();
          setJoined(j);
        }}
      />
      <EditNodeDrawer
        node={of("edit")}
        tab={open?.kind === "edit" ? open.tab : undefined}
        onClose={() => {
          close();
          if (address.node) address.clear();
        }}
      />
      <KeyDrawer joined={joined} onClose={() => setJoined(null)} actions={fixesFor(joined ? nodes?.find((x) => x.id === joined.id) : undefined, () => setJoined(null))} />
      <NodeCheckDrawer node={check} onClose={close} actions={fixesFor(check, close)} />
      <WarpDrawer node={named(of("warp"))} onClose={close} />
      <SpeedDrawer node={named(of("speed"))} onClose={close} />
      <NodeTrafficDrawer node={named(of("traffic"))} onClose={close} />
      <NodeClientsDrawer node={named(of("clients"))} onClose={close} />
      <NodeReportsDrawer node={named(of("reports"))} onClose={close} />
      <CascadeDrawer node={named(of("cascade"))} focusInbound={open?.kind === "cascade" ? open.focus : undefined} onClose={close} />
      <NodeQuestions open={open} close={close} onRekeyed={setJoined} update={update} />
    </>
  );
}

/** The fixes the check and the joining steps offer as buttons: each closes the drawer it is in first. */
function fixActions(n: Node | null | undefined, done: () => void, setOpen: (o: NodeOpen) => void, askUpdate: (n: Node) => void): FixActions {
  if (!n) return {};
  const after = (next: () => void) => () => {
    done();
    next();
  };
  return {
    rekey: n.local ? undefined : after(() => setOpen({ kind: "rekey", node: n })),
    update: updatable(n) ? after(() => askUpdate(n)) : undefined,
    edit: after(() => setOpen({ kind: "edit", node: n })),
  };
}

/** The questions before a node's update, its new key and its removal. */
function NodeQuestions({ open, close, onRekeyed, update }: { open: NodeOpen | null; close: () => void; onRekeyed: (j: Joined) => void; update: NodeUpdate }) {
  const qc = useQueryClient();
  const toast = useToast();
  const rekey = useMutation({
    mutationFn: (id: number) => unwrap(api.POST("/api/v1/nodes/{id}/key", { params: { path: { id } } })),
    onSuccess: (r) => {
      close();
      onRekeyed({ id: r.node.id, name: nodeLabel(r.node), key: r.key, command: r.command });
    },
    onSettled: () => refreshNodes(qc),
    onError: (e) => toast.error(errorText(e)),
  });
  // What of the server's routing still names a node being removed, once the server said so,
  // with the node it was said of: the question for that node then offers to take it out of the
  // routing (#475). Each question has a turn, over once it is shut: an answer that comes after
  // that is the answer to no question on screen, and neither fills nor shuts the one there.
  const [inRouting, setInRouting] = useState<{ id: number; names: string[] } | null>(null);
  const turn = useRef(0);
  const closeRemove = () => {
    turn.current += 1;
    setInRouting(null);
    close();
  };
  const remove = useMutation({
    mutationFn: ({ id, detach }: { id: number; detach: boolean; turn: number }) =>
      unwrap(api.DELETE("/api/v1/nodes/{id}", { params: { path: { id }, query: detach ? { detach } : undefined } })),
    onSuccess: (_, asked) => {
      toast.ok(t("nodes.deleted"));
      if (asked.turn === turn.current) closeRemove();
    },
    onSettled: () => {
      refreshNodes(qc);
      // The server moved the routes through the removed node: every cached cascade may name it.
      void qc.invalidateQueries({ queryKey: CASCADES });
      // And it may have taken the node out of the routing's rules and groups.
      void qc.invalidateQueries({ queryKey: qk.routing });
    },
    onError: (e, asked) => {
      if (e instanceof ApiError && e.status === 409 && e.detail === "routing_in_use") {
        if (asked.turn === turn.current) setInRouting({ id: asked.id, names: e.messages });
        return;
      }
      // A node still in use names what goes through it: all of it, not just the first.
      toast.error(e instanceof ApiError && e.status === 409 && e.detail === "node_in_use" ? `${t("errors.api.node_in_use")} ${e.messages.join("; ")}` : errorText(e));
    },
  });
  const rekeying = open?.kind === "rekey" ? open.node : null;
  const removing = open?.kind === "remove" ? open.node : null;
  const routingNames = removing && inRouting?.id === removing.id ? inRouting.names : null;
  const asking = update.asking;
  return (
    <>
      <Confirm
        open={!!asking && !update.mutation.isPending}
        onOpenChange={(v) => !v && update.ask(null)}
        title={asking === "all" ? t("nodes.updateAllTitle", { n: update.behind.length }) : t("nodes.updateTitle", { name: asking ? nodeLabel(asking) : "" })}
        text={asking === "all" ? t("nodes.updateAllText") : t("nodes.updateText")}
        confirm={t("nodes.update")}
        loading={update.mutation.isPending}
        onConfirm={() => asking && update.mutation.mutate(asking === "all" ? "all" : asking.id)}
      />
      <Confirm
        open={!!rekeying}
        onOpenChange={(v) => !v && close()}
        title={t("nodes.rekeyTitle", { name: rekeying ? nodeLabel(rekeying) : "" })}
        text={t("nodes.rekeyText")}
        confirm={t("nodes.rekeyConfirm")}
        loading={rekey.isPending}
        onConfirm={() => rekeying && rekey.mutate(rekeying.id)}
      />
      <Confirm
        open={!!removing}
        onOpenChange={(v) => !v && closeRemove()}
        title={t("nodes.deleteTitle", { name: removing ? nodeLabel(removing) : "" })}
        text={t("nodes.deleteText")}
        confirm={routingNames ? t("nodes.detachConfirm") : t("common.delete")}
        danger
        loading={remove.isPending}
        onConfirm={() => removing && remove.mutate({ id: removing.id, detach: routingNames !== null, turn: turn.current })}
      >
        {routingNames ? (
          <div className="banner warn mt-4" role="alert">
            <TriangleAlert size={16} className="shrink-0" aria-hidden />
            <div className="min-w-0">
              <p>{t("nodes.detachNamed")}</p>
              <ul className="mt-1 list-disc pl-5">
                {routingNames.map((r) => (
                  <li key={r}>{r}</li>
                ))}
              </ul>
              <p className="mt-2">{t("nodes.detachText")}</p>
            </div>
          </div>
        ) : null}
      </Confirm>
    </>
  );
}
