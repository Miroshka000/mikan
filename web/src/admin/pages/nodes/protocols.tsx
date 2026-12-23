// A node's protocols in its card on the servers page: a dense row each with where its traffic
// leaves, its switch and its actions; a long list folds. The page owns the drawers and the
// ticks, so the bulk exit (ExitBar) takes protocols of several nodes at once.
import * as Menu from "@radix-ui/react-dropdown-menu";
import { useMutation, useQueryClient, type QueryClient } from "@tanstack/react-query";
import clsx from "clsx";
import { ArrowRight, Copy, MoreHorizontal, Pencil, Plus, Trash2, TriangleAlert } from "lucide-react";
import { useId, useMemo, useState } from "react";
import { api, errorText, unwrap, type Inbound, type Schemas } from "../../../api/client";
import { qk, useLocalNode } from "../../../api/hooks";
import { Switch } from "../../../components/switch";
import { useToast } from "../../../components/toast";
import { Button, Pill, Skeleton } from "../../../components/ui";
import { t, tMaybe } from "../../../i18n";
import { fingerprintLabel, isOutdatedFingerprint } from "../../../lib/fingerprints";
import { maskedAs, num } from "../../../lib/format";
import { idleOwn, runningNodes } from "../../../lib/local-node";
import { nodeLabel } from "../../../lib/node-label";
import { exitChangeNodes, exitProblem, exitTone, inboundRoute, type ExitProblem } from "../inbound/exit-state";
import { exitLabel, exitProblemText } from "../inbound/exit-text";
import { hostPort } from "../inbound/shared";
import { refreshExits } from "../node-cascade-exit";
import { useWarp } from "../node-warp";
import { ProtocolNotes } from "./protocol-info";
import { foldRows, needsLook } from "./protocols-model";

type Node = Schemas["NodeInfo"];

/** What the page does for a protocol: its drawers, the question before removing it, the node's exit drawer on it. */
export type ProtocolActions = {
  add: (node: Node) => void;
  edit: (i: Inbound) => void;
  copy: (i: Inbound) => void;
  remove: (i: Inbound) => void;
  exit: (node: Node, i: Inbound) => void;
};

/** Rows of the skeleton while the protocols load. */
const PENDING_ROWS = 2;
/** The app families the panel tells apart (InboundView.apps): a protocol fewer of them get says which. SMProxy is named there only where "other" is not, so it never fills the count. */
const APP_KINDS = 5;

/** Where a protocol's traffic leaves, by how much it asks for a look. */
const EXIT_TONES = {
  quiet: "text-[var(--ink-500)]",
  plain: "bg-[var(--ink-50)] text-[var(--ink-700)]",
  warn: "bg-[var(--honey-50)] text-[var(--honey-600)]",
  bad: "bg-[var(--berry-50)] text-[var(--berry-600)]",
} as const;

export function NodeProtocols({
  node,
  nodes,
  rows,
  total,
  tag,
  failed,
  selected,
  onPick,
  actions,
}: {
  node: Node;
  /** Every node: where the protocols leave to. */
  nodes: readonly Node[];
  /** The node's protocols the filter shows; undefined until the list loads. */
  rows: readonly Inbound[] | undefined;
  /** How many protocols the node has, the filter aside. */
  total: number;
  /** The tag the page filters by, "" for none. */
  tag: string;
  /** The list did not load: the page says why and offers to retry. */
  failed: boolean;
  selected: ReadonlySet<number>;
  onPick: (id: number) => void;
  actions: ProtocolActions;
}) {
  const headingId = useId();
  // The own node a panel installed alone does not run takes nothing new: the card says why (IdleOwnNode).
  const idle = idleOwn(node, useLocalNode());
  return (
    <div className="mt-4 border-t border-[var(--hairline)] pt-3">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <h3 id={headingId} className="text-[13px] font-semibold text-[var(--ink-700)]">
          {t("nodes.protocols")}
        </h3>
        <span className="num text-xs text-[var(--ink-500)]">{node.status === "ok" ? t("nodes.listeners", { ok: node.listeners_ok, total: node.listeners }) : num(node.inbounds)}</span>
        {rows && rows.length > 0 && !idle ? <CreateButtons node={node} onAdd={() => actions.add(node)} className="ml-auto" /> : null}
      </div>
      {tag && rows && rows.length < total ? <p className="text-xs text-[var(--ink-500)]">{t("servers.protocols.byTag", { tag, n: rows.length, total })}</p> : null}
      {rows === undefined ? (
        failed ? (
          <p className="mt-1 text-xs text-[var(--ink-500)]">{t("common.loadFailed")}</p>
        ) : (
          <PendingRows />
        )
      ) : rows.length === 0 ? (
        idle ? null : <NoProtocols node={node} only={nodes.length === 1} onAdd={() => actions.add(node)} />
      ) : idle ? (
        <IdleProtocolList node={node} nodes={nodes} rows={rows} labelledBy={headingId} actions={actions} />
      ) : (
        <ProtocolList node={node} nodes={nodes} rows={rows} labelledBy={headingId} selected={selected} onPick={onPick} actions={actions} />
      )}
    </div>
  );
}

/**
 * The protocols of an own node a panel installed alone does not run, to read: no switch, no
 * settings and no exit, as nothing runs them (the panel refuses what it would send the node).
 * A copy may go to a node that runs, and a protocol may go.
 */
function IdleProtocolList({ node, nodes, rows, labelledBy, actions }: { node: Node; nodes: readonly Node[]; rows: readonly Inbound[]; labelledBy: string; actions: ProtocolActions }) {
  // The panel runs no own node here: the nodes that run are the remote ones.
  const copy = runningNodes(nodes, false).some((n) => n.enabled);
  return (
    <ul className="row-list" aria-labelledby={labelledBy}>
      {rows.map((i) => {
        const meta = metaLine(i, node);
        return (
          <li key={i.id} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 px-2 py-2">
            <div className="min-w-0">
              <p className="truncate text-[13px] font-medium text-[var(--ink-500)]">{i.sub_name}</p>
              <p className="truncate text-xs text-[var(--ink-500)]" title={meta}>
                {meta}
              </p>
            </div>
            <RowMenu i={i} actions={actions} edit={false} copy={copy} />
          </li>
        );
      })}
    </ul>
  );
}

function PendingRows() {
  return (
    <div className="mt-2 flex flex-col gap-2">
      {Array.from({ length: PENDING_ROWS }, (_, i) => (
        <Skeleton key={i} style={{ height: 40, borderRadius: 12 }} />
      ))}
    </div>
  );
}

/** The rows, folded when there are many; WARP is asked of the node only when a protocol leaves through it. */
function ProtocolList({
  node,
  nodes,
  rows,
  labelledBy,
  selected,
  onPick,
  actions,
}: {
  node: Node;
  nodes: readonly Node[];
  rows: readonly Inbound[];
  /** The id of the block's heading: the list's name. */
  labelledBy: string;
  selected: ReadonlySet<number>;
  onPick: (id: number) => void;
  actions: ProtocolActions;
}) {
  const listId = useId();
  const warp = useWarp(node.id, rows.some((i) => i.outbound === "warp"));
  const problems = useMemo(() => new Map(rows.map((i) => [i.id, exitProblem(inboundRoute(i), nodes, warp.data)])), [rows, nodes, warp.data]);
  const [expanded, setExpanded] = useState(false);
  // A protocol in trouble or ticked stays in sight in a folded list.
  const fold = foldRows(rows, expanded, (i) => selected.has(i.id) || needsLook(i, !!problems.get(i.id)));
  const toggle = useEnabledSwitch();
  const pinned = !!node.tls?.pinned && rows.some((i) => i.enabled && i.node_cert);
  return (
    <>
      <ul id={listId} className="row-list @container" aria-labelledby={labelledBy}>
        {fold.shown.map((i) => (
          <ProtocolRow key={i.id} i={i} node={node} nodes={nodes} problem={problems.get(i.id) ?? null} picked={selected.has(i.id)} onPick={onPick} busy={toggle.isPending} onSwitch={(enabled) => toggle.mutate({ inbound: i, enabled })} actions={actions} />
        ))}
      </ul>
      {fold.hidden > 0 ? (
        <button type="button" className="link-btn mt-1 text-xs" aria-expanded={expanded} aria-controls={listId} onClick={() => setExpanded((v) => !v)}>
          {expanded ? t("servers.protocols.showLess") : t("servers.protocols.showAll", { n: rows.length })}
        </button>
      ) : null}
      {pinned ? <p className="mt-2 text-xs text-[var(--ink-500)]">{t("certs.pinnedNoteNode")}</p> : null}
    </>
  );
}

/**
 * What a protocol that goes or stops moves: the nodes and the protocols, and when it left through
 * another node, the cascades of both ends (the exit node's relay sources count the enabled ones).
 * Resolves once the protocols are back: a mutation that returns it from onSettled stays pending
 * until then, so its switch does not show the old state in between.
 */
export function refreshAfterProtocol(qc: QueryClient, i: Inbound): Promise<void> {
  if (i.outbound === "node") return refreshExits(qc, exitChangeNodes([{ node_id: i.node_id, before: inboundRoute(i), after: { outbound: "direct" } }]));
  void qc.invalidateQueries({ queryKey: qk.nodes });
  return qc.invalidateQueries({ queryKey: qk.inbounds });
}

/** A protocol on or off: the whole list of the node waits for the answer, as one switch at a time. */
function useEnabledSwitch() {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: ({ inbound, enabled }: { inbound: Inbound; enabled: boolean }) => unwrap(api.PATCH("/api/v1/inbounds/{id}", { params: { path: { id: inbound.id } }, body: { enabled } })),
    onSuccess: (_, v) => toast.ok(v.enabled ? t("inbounds.enabled") : t("inbounds.disabled")),
    // The node's count of working listeners moves with it.
    onSettled: (_, __, v) => refreshAfterProtocol(qc, v.inbound),
    onError: (e) => toast.error(errorText(e)),
  });
}

function ProtocolRow({
  i,
  node,
  nodes,
  problem,
  picked,
  onPick,
  busy,
  onSwitch,
  actions,
}: {
  i: Inbound;
  node: Node;
  nodes: readonly Node[];
  problem: ExitProblem | null;
  picked: boolean;
  onPick: (id: number) => void;
  busy: boolean;
  onSwitch: (enabled: boolean) => void;
  actions: ProtocolActions;
}) {
  const meta = metaLine(i, node);
  return (
    <li className={clsx("grid grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-3 px-2 py-2 transition-colors", picked && "bg-[var(--mikan-50)]")}>
      <label className="grid size-6 cursor-pointer place-items-center">
        <input type="checkbox" className="check" checked={picked} onChange={() => onPick(i.id)} aria-label={t("inbounds.exitBulk.pick", { name: i.sub_name })} />
      </label>
      {/* Two lines in a narrow card; one on a wide one. */}
      <div className="min-w-0 @xl:flex @xl:items-center @xl:gap-3">
        {/* The state goes under the name when both do not fit: the name is what the row is found by. */}
        <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 @xl:max-w-[45%] @xl:shrink-0">
          <button type="button" className={clsx("row-link min-w-0 truncate text-left text-[13px] font-medium", !i.enabled && "text-[var(--ink-500)]")} onClick={() => actions.edit(i)} aria-label={t("servers.protocols.edit", { name: i.sub_name })}>
            {i.sub_name}
          </button>
          <ListenerState i={i} />
          <OutdatedFingerprintPill i={i} />
        </div>
        <div className="mt-1 flex min-w-0 flex-wrap items-center gap-2 @xl:mt-0 @xl:flex-1">
          <ExitBadge i={i} nodes={nodes} problem={problem} onOpen={() => actions.exit(node, i)} />
          <span className="min-w-0 text-xs text-[var(--ink-500)] @sm:truncate" title={meta}>
            {meta}
          </span>
        </div>
      </div>
      <div className="flex items-center gap-1">
        <Switch checked={i.enabled} label={t("inbounds.toggle", { name: i.sub_name })} disabled={busy} onChange={onSwitch} />
        <RowMenu i={i} actions={actions} />
      </div>
      <ProtocolNotes i={i} className="col-span-2 col-start-2 min-w-0" />
    </li>
  );
}

/** What it is, where clients connect, what it looks like from outside, who gets it. */
function metaLine(i: Inbound, node: Node): string {
  const parts = [
    i.preset === "custom" ? t("inbounds.customOf", { type: i.type }) : i.title,
    // Behind the node's shared 443 clients connect to 443; the inbound's own port is an inner one.
    i.sni443 && node.sni_router ? t("inbounds.portShared", { port: i.port }) : t("inbounds.port", { port: i.listen ? hostPort(i.listen, i.port) : i.port, network: i.network }),
  ];
  if (i.dest) parts.push(t("inbounds.maskedAs", { dest: maskedAs(i) }));
  if (i.apps.length > 0 && i.apps.length < APP_KINDS) parts.push(t("inbounds.appsLine", { list: i.apps.map((a) => tMaybe(`inbounds.apps.${a}`) ?? a).join(", ") }));
  return parts.join(" · ");
}

/** A listener that failed or is not checked yet; a working one says nothing. */
function ListenerState({ i }: { i: Inbound }) {
  if (!i.enabled || i.status === "ok") return null;
  return i.status === "error" ? <Pill tone="bad">{t("inbounds.error")}</Pill> : <Pill tone="off">{t("inbounds.checking")}</Pill>;
}

/** A fingerprint of the protocol's own that no browser of today sends: Settings → Subscription lists it with the rest and replaces them. */
function OutdatedFingerprintPill({ i }: { i: Inbound }) {
  if (!i.fingerprint || !isOutdatedFingerprint(i.fingerprint)) return null;
  return (
    <Pill tone="warn" title={t("fingerprints.badgeTitle", { fp: fingerprintLabel(i.fingerprint) })}>
      {t("fingerprints.badge")}
    </Pill>
  );
}

/**
 * Where the protocol's traffic leaves, always in sight: straight out is quiet, WARP or another
 * node a badge, in the warning's tone when that way is broken. It opens the node's exit drawer on it.
 */
function ExitBadge({ i, nodes, problem, onOpen }: { i: Inbound; nodes: readonly Node[]; problem: ExitProblem | null; onOpen: () => void }) {
  const route = inboundRoute(i);
  const exit = exitLabel(route, nodes);
  const warning = problem ? exitProblemText(problem, route, nodes) : "";
  const tone = exitTone(problem) ?? (route.outbound === "direct" ? "quiet" : "plain");
  const drawer = t("cascade.title");
  return (
    <button
      type="button"
      className={clsx("inline-flex h-6 max-w-40 min-w-0 items-center gap-1 rounded-full px-2 text-xs font-medium transition-shadow hover:shadow-[inset_0_0_0_1px_currentColor]", EXIT_TONES[tone])}
      title={warning || exit}
      aria-label={problem ? t("servers.exit.problem", { exit, problem: warning, drawer }) : t("servers.exit.button", { exit, drawer })}
      onClick={onOpen}
    >
      <ArrowRight size={12} aria-hidden className="shrink-0" />
      <span className="truncate">{exit}</span>
      {problem ? <TriangleAlert size={12} aria-hidden className="shrink-0" /> : null}
    </button>
  );
}

/** The row's actions: its settings (edit), a copy (copy), its removal. */
function RowMenu({ i, actions, edit = true, copy = true }: { i: Inbound; actions: ProtocolActions; edit?: boolean; copy?: boolean }) {
  return (
    <Menu.Root>
      <Menu.Trigger asChild>
        <button type="button" className="icon-btn size-8" aria-label={t("nodes.moreActions", { name: i.sub_name })}>
          <MoreHorizontal size={16} aria-hidden />
        </button>
      </Menu.Trigger>
      <Menu.Portal>
        <Menu.Content className="menu glass-strong" align="end" sideOffset={4}>
          {edit ? (
            <Menu.Item className="menu-item" onSelect={() => actions.edit(i)}>
              <Pencil size={16} aria-hidden /> {t("inbounds.configure")}
            </Menu.Item>
          ) : null}
          {copy ? (
            <Menu.Item className="menu-item" onSelect={() => actions.copy(i)}>
              <Copy size={16} aria-hidden /> {t("inbounds.copy.button")}
            </Menu.Item>
          ) : null}
          {edit || copy ? <Menu.Separator className="menu-sep" /> : null}
          <Menu.Item className="menu-item danger" onSelect={() => actions.remove(i)}>
            <Trash2 size={16} aria-hidden /> {t("common.delete")}
          </Menu.Item>
        </Menu.Content>
      </Menu.Portal>
    </Menu.Root>
  );
}

/**
 * A node without protocols: why it may have none, and the ways to add them. The only node of
 * the panel says that clients cannot connect at all, and which protocol to start with.
 */
function NoProtocols({ node, only, onAdd }: { node: Node; only: boolean; onAdd: () => void }) {
  const text = node.mode !== "auto" ? t("inbounds.manualEmptyText") : only ? t("inbounds.emptyText") : t("inbounds.nodeEmptyText");
  return (
    <div className="panel-soft mt-2 flex flex-wrap items-center justify-between gap-3 px-3 py-3">
      <div className="min-w-0">
        <p className="text-[13px] font-medium text-[var(--ink-900)]">{only ? t("inbounds.emptyTitle") : t("inbounds.nodeEmptyTitle")}</p>
        <p className="text-xs text-[var(--ink-500)]">{text}</p>
      </div>
      <CreateButtons node={node} onAdd={onAdd} primary />
    </div>
  );
}

/** «Добавить протокол», and on a node in the automatic mode that misses some of its standard ones, «Создать стандартные». */
function CreateButtons({ node, onAdd, primary, className }: { node: Node; onAdd: () => void; primary?: boolean; className?: string }) {
  const qc = useQueryClient();
  const toast = useToast();
  const seed = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/nodes/{id}/defaults", { params: { path: { id: node.id } } })),
    onSuccess: (r) => toast.ok(t("nodes.defaultsAdded", { count: r.created.length })),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: qk.nodes });
      void qc.invalidateQueries({ queryKey: qk.inbounds });
    },
    onError: (e) => toast.error(errorText(e)),
  });
  const missing = node.mode === "auto" && (node.missing_defaults?.length ?? 0) > 0;
  return (
    <div className={clsx("flex flex-wrap items-center gap-2", className)}>
      {missing ? (
        <Button size="sm" variant="ghost" loading={seed.isPending} onClick={() => seed.mutate()}>
          {t("nodes.seedDefaults")}
        </Button>
      ) : null}
      <Button size="sm" variant={primary ? "primary" : "ghost"} onClick={onAdd} aria-label={t("servers.protocols.add", { name: nodeLabel(node) })}>
        <Plus size={16} aria-hidden /> {t("inbounds.add")}
      </Button>
    </div>
  );
}
