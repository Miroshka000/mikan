// A node's card on the Servers page: its state, address, load and certificate in a few lines,
// its protocols (the page puts them in), and what can be done with it.
import * as Menu from "@radix-ui/react-dropdown-menu";
import clsx from "clsx";
import { Activity, ArrowUpCircle, ChevronRight, Cloud, Copy, Gauge, KeyRound, LoaderCircle, MoreHorizontal, Pencil, Radar, Stethoscope, Trash2, UsersRound, Waypoints } from "lucide-react";
import type { CSSProperties, ReactNode } from "react";
import { useLocalNode, useNodes } from "../../../api/hooks";
import { TagChips } from "../../../components/tags";
import { Bar, Button, Pill } from "../../../components/ui";
import { t } from "../../../i18n";
import { useCopy } from "../../../lib/copy";
import { bytes, num } from "../../../lib/format";
import { ADD_LOCAL_NODE_COMMAND, idleOwn } from "../../../lib/local-node";
import { nodeLabel } from "../../../lib/node-label";
import { HelloLine, NodeProblem, SkewLine } from "../node-check";
import type { Node } from "../nodes";
import { BillingRows } from "./billing";
import { nodeCertSummary } from "./cert-summary";
import type { NodeTab } from "./drawers";
import { nodeIPv6 } from "./ipv6-fields";
import { NodeStatus } from "./status";

/** What a server before 0.5.0.2 runs once by hand: from then on the panel updates it. */
const OLD_NODE_COMMAND = "mikan update";

/** The panel can update this node itself and it is behind. */
export const updatable = (n: Node) => !n.local && n.behind && n.can_update;

export const updating = (n: Node) => n.update?.state === "running";

/** What the card opens for its node: a drawer (the settings on a tab, the exit drawer on a protocol) or a question. */
export type NodeAction =
  | { kind: "edit"; tab?: NodeTab }
  | { kind: "cascade"; focus?: number }
  | { kind: "warp" | "speed" | "traffic" | "clients" | "reports" | "check" | "rekey" | "remove" };

export function NodeCard({
  n,
  idx,
  selected,
  onToggle,
  updating: asking,
  busy,
  onUpdate,
  onOpen,
  children,
}: {
  n: Node;
  /** Its place on the page, for the cards' staggered entrance. */
  idx: number;
  selected?: boolean;
  onToggle?: () => void;
  /** The request for this node is on its way to the panel. */
  updating: boolean;
  /** Some node's request is: no second one now. */
  busy: boolean;
  onUpdate: () => void;
  onOpen: (a: NodeAction) => void;
  /** The node's protocols. */
  children?: ReactNode;
}) {
  const edit = () => onOpen({ kind: "edit" });
  return (
    <section className={clsx("card glass reveal flex min-w-0 flex-col", selected && "ring-2 ring-[var(--mikan-400)]")} style={{ "--i": idx } as CSSProperties}>
      <NodeHead n={n} selected={selected} onToggle={onToggle} />
      <IdleOwnNode n={n} />
      {n.status === "error" && n.enabled ? <NodeProblem n={n} onCheck={() => onOpen({ kind: "check" })} actions={{ rekey: () => onOpen({ kind: "rekey" }), update: updatable(n) ? onUpdate : undefined, edit }} /> : null}
      {n.status === "ok" ? <SkewLine n={n} /> : null}
      <HelloLine n={n} actions={{ edit }} />
      <NodeStats n={n} onCert={() => onOpen({ kind: "edit", tab: "cert" })} />
      <NodeUpdate n={n} />
      {children}
      <div className="mt-3 flex flex-wrap items-center gap-2 border-t border-[var(--hairline)] pt-3">
        {updatable(n) ? (
          <Button size="sm" variant="primary" loading={asking || updating(n)} disabled={busy || updating(n)} onClick={onUpdate}>
            <ArrowUpCircle size={16} aria-hidden /> {updating(n) ? t("nodes.updatingShort") : t("nodes.update")}
          </Button>
        ) : null}
        <Button size="sm" onClick={edit}>
          <Pencil size={16} aria-hidden /> {t("nodes.configure")}
        </Button>
        <Button size="sm" onClick={() => onOpen({ kind: "traffic" })}>
          <Activity size={16} aria-hidden /> {t("nodeTraffic.button")}
        </Button>
        <NodeMenu n={n} onOpen={onOpen} />
      </div>
    </section>
  );
}

/** The name, where clients connect, what kind of node, its labels; its mode and whether it answers. */
function NodeHead({ n, selected, onToggle }: { n: Node; selected?: boolean; onToggle?: () => void }) {
  return (
    <div className="flex items-start justify-between gap-3">
      <div className="flex min-w-0 items-start gap-2.5">
        {onToggle ? (
          <input
            type="checkbox"
            className="check mt-1 shrink-0"
            checked={!!selected}
            onChange={onToggle}
            aria-label={t("nodes.select", { name: nodeLabel(n) })}
          />
        ) : null}
        <div className="min-w-0">
        <h2 className="font-display truncate text-lg font-medium tracking-tight">{nodeLabel(n)}</h2>
        <div className="mt-1 flex flex-wrap items-center gap-2 text-xs text-[var(--ink-500)]">
          <span className="mono min-w-0 break-all">{n.host || "—"}</span>
          <span aria-hidden>·</span>
          <span>{n.local ? t("nodes.kindLocal") : t("nodes.kindRemote")}</span>
          {nodeIPv6(n).ok ? (
            <span className="tag" title={t("servers.card.ipv6")}>
              IPv6
            </span>
          ) : null}
          <TagChips tags={n.tags} />
        </div>
        </div>
      </div>
      <div className="flex shrink-0 items-center gap-2">
        <Pill tone="off">{t(`nodes.mode.${n.mode}`)}</Pill>
        <NodeStatus n={n} />
      </div>
    </div>
  );
}

/** The node's figures two to a row, then the certificate and the billing a line each. */
function NodeStats({ n, onCert }: { n: Node; onCert: () => void }) {
  const ok = n.status === "ok";
  const mem = n.mem_total ? (n.mem_used / n.mem_total) * 100 : 0;
  return (
    <dl className="mt-3 grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)] gap-x-4 gap-y-2 text-[13px] [&>div]:min-w-0">
      <Stat label={t("nodes.conns")}>
        <dd className="num">{ok ? num(n.conns) : "—"}</dd>
        {ok ? <CascadeConnsLine cascade={n.cascade} /> : null}
      </Stat>
      <Stat label={t("nodes.traffic24h")}>
        <dd className="num">{bytes(n.traffic_24h)}</dd>
        {n.cascade_24h > 0 ? <dd className="num text-xs text-[var(--ink-500)]">{t("nodes.cascade24h", { bytes: bytes(n.cascade_24h) })}</dd> : null}
      </Stat>
      <Stat label={t("nodes.cpu")}>
        <dd>{ok ? <Meter pct={n.cpu_percent} label={t("nodes.cpu")} /> : "—"}</dd>
        {/* The bar is the whole server (on the panel's own one, the panel and its database too). */}
        {ok && n.proc_cpu_percent !== undefined ? <dd className="num text-xs text-[var(--ink-500)]">{t("nodes.cpuNode", { pct: n.proc_cpu_percent < 1 ? "<1" : Math.round(n.proc_cpu_percent) })}</dd> : null}
      </Stat>
      <Stat label={t("nodes.memory")}>
        <dd>{ok && n.mem_total ? <Meter pct={mem} label={t("nodes.memory")} title={`${bytes(n.mem_used)} / ${bytes(n.mem_total)}`} /> : "—"}</dd>
      </Stat>
      {n.version ? (
        <Stat label={t("nodes.version")}>
          <dd className="flex flex-wrap items-center gap-2">
            <span className="num">{n.version}</span>
            {n.behind ? <Pill tone="warn">{t("nodes.behind")}</Pill> : null}
          </dd>
        </Stat>
      ) : null}
      {!n.local ? (
        <Stat label={t("nodes.api")}>
          <dd className="mono truncate" title={n.address}>
            {n.address}
          </dd>
        </Stat>
      ) : null}
      <CertRow n={n} onOpen={onCert} />
      <BillingRows n={n} />
    </dl>
  );
}

/** One figure: what it is above, its value and notes below. */
function Stat({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div>
      <dt className="text-xs text-[var(--ink-500)]">{label}</dt>
      {children}
    </div>
  );
}

/** A bar with its percent beside it. */
function Meter({ pct, label, title }: { pct: number; label: string; title?: string }) {
  return (
    <div className="flex items-center gap-2" title={title}>
      <Bar pct={pct} className="flex-1" label={label} />
      <span className="num w-10 text-right">{Math.round(pct)}%</span>
    </div>
  );
}

/** The other nodes' cascades through this one, open now: their sum, and by whom in the hint.
 * The source counts these users and their traffic; here they are the node's load. */
function CascadeConnsLine({ cascade }: { cascade: Node["cascade"] }) {
  const nodes = useNodes();
  const sum = cascade.reduce((a, c) => a + c.conns, 0);
  if (sum === 0) return null;
  const from = cascade
    .map((c) => {
      const src = nodes.data?.find((x) => x.id === c.node_id);
      return `${src ? nodeLabel(src) : `#${c.node_id}`}: ${num(c.conns)}`;
    })
    .join(", ");
  return (
    <dd className="num text-xs text-[var(--ink-500)]" title={t("nodes.cascadeFrom", { from })}>
      {t("nodes.cascadeConns", { n: num(sum) })}
      <span className="sr-only">. {t("nodes.cascadeFrom", { from })}</span>
    </dd>
  );
}

/**
 * The certificate of the node's protocols on TLS in a line: its own, the public one the panel
 * got for it, the panel's, or a pinned self-signed one. Getting it and its troubles are on the
 * Certificate tab of the node's settings, which the line opens.
 */
function CertRow({ n, onOpen }: { n: Node; onOpen: () => void }) {
  const summary = nodeCertSummary(n);
  if (!summary) return null;
  return (
    <div className="col-span-2">
      <dt className="text-xs text-[var(--ink-500)]">{t("nodes.cert")}</dt>
      <dd className="flex min-w-0 flex-wrap items-center gap-x-2">
        <button type="button" className={clsx("row-link inline-flex min-w-0 items-center gap-1 text-left", summary.error && "text-[var(--berry-600)]")} onClick={onOpen} aria-label={t("servers.card.cert", { cert: summary.text })}>
          <span className="truncate">{summary.text}</span>
          <ChevronRight size={16} aria-hidden className="shrink-0" />
        </button>
        <CertProgress n={n} />
      </dd>
    </div>
  );
}

/** How getting the public certificate goes, in a few words. */
function CertProgress({ n }: { n: Node }) {
  const tls = n.tls;
  const order = tls?.acme;
  if (order?.ordering) {
    return (
      <span className="inline-flex items-center gap-1 text-xs text-[var(--ink-500)]" role="status">
        <LoaderCircle size={12} className="spin" aria-hidden /> {t("certs.nodeOrdering")}
      </span>
    );
  }
  if (order?.error) return <span className="text-xs text-[var(--honey-600)]">{t("servers.card.certFailed")}</span>;
  if (tls?.kind === "acme" && tls.pinned) return <span className="text-xs text-[var(--ink-500)]">{t("certs.applying")}</span>;
  return null;
}

/**
 * How the node's update goes, or why it did not: the updater on its server says. A node too
 * old to be updated from the panel gets the one command to run on its server instead.
 */
function NodeUpdate({ n }: { n: Node }) {
  const copyText = useCopy();
  const u = n.update;
  if (n.local || !n.behind) return null;
  if (u?.state === "running") {
    return (
      <p className="mt-3 text-[13px] text-[var(--ink-500)]" role="status">
        {t("nodes.updating", { v: u.version })}
      </p>
    );
  }
  if (u?.state === "failed") {
    return (
      <p className="mt-3 text-[13px] text-[var(--berry-600)]" role="alert">
        {t("nodes.updateFailed", { v: u.version, from: u.from || n.version || "", e: (u.error ?? "").split("\n")[0] ?? "" })}
      </p>
    );
  }
  if (n.can_update || n.status !== "ok") return null;
  return (
    <div className="mt-3">
      <p className="mb-2 text-[13px] text-[var(--ink-500)]">{t("nodes.oldNode")}</p>
      <div className="link-field">
        <span className="mono break-all text-xs">{OLD_NODE_COMMAND}</span>
        <button type="button" className="icon-btn" onClick={() => void copyText(OLD_NODE_COMMAND, t("nodes.commandCopied"))} aria-label={t("nodes.copyCommand")}>
          <Copy size={18} />
        </button>
      </div>
    </div>
  );
}

/**
 * An own node a panel that runs alone does not run (taken off its server, or brought along by
 * a backup): why its protocols are in no subscription, and the installer's command that runs
 * the node there again.
 */
function IdleOwnNode({ n }: { n: Node }) {
  const copyText = useCopy();
  const localNode = useLocalNode();
  if (!idleOwn(n, localNode)) return null;
  return (
    <div className="mt-3" role="status">
      <p className="mb-2 text-[13px] text-[var(--honey-600)]">{t("nodes.localIdle")}</p>
      <div className="link-field">
        <span className="mono break-all text-xs">{ADD_LOCAL_NODE_COMMAND}</span>
        <button type="button" className="icon-btn" onClick={() => void copyText(ADD_LOCAL_NODE_COMMAND, t("nodes.commandCopied"))} aria-label={t("nodes.copyCommand")}>
          <Copy size={18} />
        </button>
      </div>
    </div>
  );
}

/**
 * The node's other drawers; its key and its removal only for a node on a server of its own,
 * and what asks the node itself only of one that runs.
 */
function NodeMenu({ n, onOpen }: { n: Node; onOpen: (a: NodeAction) => void }) {
  const runs = !idleOwn(n, useLocalNode());
  return (
    <Menu.Root>
      <Menu.Trigger asChild>
        <button type="button" className="icon-btn ml-auto" aria-label={t("nodes.moreActions", { name: nodeLabel(n) })}>
          <MoreHorizontal size={18} aria-hidden />
        </button>
      </Menu.Trigger>
      <Menu.Portal>
        <Menu.Content className="menu glass-strong" align="end" sideOffset={4}>
          <Menu.Item className="menu-item" onSelect={() => onOpen({ kind: "clients" })}>
            <UsersRound size={16} aria-hidden /> {t("nodeClients.button")}
          </Menu.Item>
          <Menu.Item className="menu-item" onSelect={() => onOpen({ kind: "reports" })}>
            <Radar size={16} aria-hidden /> {t("nodeReports.button")}
          </Menu.Item>
          {runs ? (
            <>
              <Menu.Item className="menu-item" onSelect={() => onOpen({ kind: "check" })}>
                <Stethoscope size={16} aria-hidden /> {t("nodeCheck.button")}
              </Menu.Item>
              <Menu.Item className="menu-item" onSelect={() => onOpen({ kind: "warp" })}>
                <Cloud size={16} aria-hidden /> WARP
              </Menu.Item>
            </>
          ) : null}
          <Menu.Item className="menu-item" onSelect={() => onOpen({ kind: "cascade" })}>
            <Waypoints size={16} aria-hidden /> {t("cascade.title")}
          </Menu.Item>
          {runs ? (
            <Menu.Item className="menu-item" onSelect={() => onOpen({ kind: "speed" })}>
              <Gauge size={16} aria-hidden /> {t("speed.button")}
            </Menu.Item>
          ) : null}
          {!n.local ? (
            <>
              <Menu.Item className="menu-item" onSelect={() => onOpen({ kind: "rekey" })}>
                <KeyRound size={16} aria-hidden /> {t("nodes.rekey")}
              </Menu.Item>
              <Menu.Separator className="menu-sep" />
              <Menu.Item className="menu-item danger" onSelect={() => onOpen({ kind: "remove" })}>
                <Trash2 size={16} aria-hidden /> {t("common.delete")}
              </Menu.Item>
            </>
          ) : null}
        </Menu.Content>
      </Menu.Portal>
    </Menu.Root>
  );
}
