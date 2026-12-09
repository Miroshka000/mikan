// What the canvas has picked, in full: a protocol's or a transit's way out (inspector-route),
// a server with its protocols and the ways to its drawers, a server's internet or WARP with
// what leaves there, a rule or a card of the server's routing (inspector-routing). Nothing
// picked: how to pick.
import clsx from "clsx";
import { Network, Pencil, Plus, ShieldCheck, Waypoints } from "lucide-react";
import { useEffect, useId, useRef, useState } from "react";
import type { Schemas } from "../../../api/client";
import { Button, Pill } from "../../../components/ui";
import { t } from "../../../i18n";
import { bytes, num } from "../../../lib/format";
import { nodeLabel } from "../../../lib/node-label";
import { exitLabel } from "../inbound/exit-text";
import { NodeStatus } from "../nodes/status";
import { nodeCertSummary } from "../nodes/cert-summary";
import { nodeIPv6 } from "../nodes/ipv6-fields";
import type { Selection } from "./canvas";
import { SourcePanel } from "./inspector-route";
import { RulePanel, RoutingPanel, RulesTo } from "./inspector-routing";
import { drawn, exitNodeId, parseNodeId, routeOf, targetOf, type ExitKind, type Source } from "./model";
import { Fact, NoteIcon, PanelHead, type InspectorCtx } from "./parts";
import { hasCard, parseRoutingId } from "./routing";
import { noteOf, probeOf, TONE_COLOR, toneOf } from "./view";

type Node = Schemas["NodeInfo"];
type Warp = Schemas["WarpView"];

/** A source as a button that picks its link on the canvas: name → way out, its state as a dot and in words. */
function SourcePick({ s, ctx }: { s: Source; ctx: InspectorCtx }) {
  const r = routeOf(ctx.draft, s);
  const v = ctx.verdicts.get(s.key);
  const changed = ctx.draft.routes.has(s.key);
  const note = noteOf(ctx.graph, ctx.draft, s, v);
  return (
    <button type="button" className="topo-pick" onClick={() => ctx.select({ kind: "source", key: s.key })}>
      <span className="topo-pick-dot" style={{ background: TONE_COLOR[toneOf(changed, v, r, changed ? undefined : probeOf(ctx.graph, s, r))] }} aria-hidden />
      <span className="min-w-0 flex-1 truncate">
        {s.inbound ? s.inbound.name : t("topology.server.relay")} → {exitLabel(r, ctx.graph.servers)}
      </span>
      <NoteIcon text={note.text} bad={note.bad} />
    </button>
  );
}

function SourceList({ title, sources, ctx, empty }: { title: string; sources: readonly Source[]; ctx: InspectorCtx; empty: string }) {
  return (
    <div>
      <h3 className="topo-list-title">{title}</h3>
      {sources.length === 0 ? (
        <p className="topo-hint">{empty}</p>
      ) : (
        <ul className="topo-list">
          {sources.map((s) => (
            <li key={s.key}>
              <SourcePick s={s} ctx={ctx} />
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

function ServerActions({ n, ctx }: { n: Node; ctx: InspectorCtx }) {
  const { onEditNode, onCascade, onAddInbound } = ctx.actions;
  return (
    <div className="topo-actions">
      <Button size="sm" onClick={() => onEditNode(n)}>
        <Pencil size={16} aria-hidden /> {t("nodes.configure")}
      </Button>
      <Button size="sm" onClick={() => onEditNode(n, "network")}>
        <Network size={16} aria-hidden /> {t("topology.inspector.network")}
      </Button>
      <Button size="sm" onClick={() => onEditNode(n, "cert")}>
        <ShieldCheck size={16} aria-hidden /> {t("nodes.cert")}
      </Button>
      <Button size="sm" onClick={() => onCascade(n)}>
        <Waypoints size={16} aria-hidden /> {t("cascade.title")}
      </Button>
      <Button size="sm" onClick={() => onAddInbound(n)}>
        <Plus size={16} aria-hidden /> {t("inbounds.add")}
      </Button>
    </div>
  );
}

function ServerPanel({ n, ctx, headingId }: { n: Node; ctx: InspectorCtx; headingId: string }) {
  const cert = nodeCertSummary(n);
  return (
    <>
      <PanelHead id={headingId} title={nodeLabel(n)} sub={n.host || undefined} aside={<NodeStatus n={n} />} />
      <div className="flex flex-wrap gap-2">
        <Pill tone="off">{t(`nodes.mode.${n.mode}`)}</Pill>
        {n.sni_router ? <span className="topo-chip">443 SNI</span> : null}
        {nodeIPv6(n).ok ? <span className="topo-chip">IPv6</span> : null}
      </div>
      <dl className="topo-facts">
        <Fact term={t("nodes.traffic24h")}>{bytes(n.traffic_24h)}</Fact>
        <Fact term={t("nodes.conns")}>{num(n.conns)}</Fact>
        {cert ? (
          <Fact term={t("nodes.cert")}>
            <span className={clsx(cert.error && "text-[var(--berry-600)]")}>{cert.text}</span>
          </Fact>
        ) : null}
      </dl>
      {ctx.failedCascades.includes(n.id) ? (
        <div className="banner warn" role="status">
          <span className="min-w-0 flex-1">{t("topology.inspector.cascadeFailed")}</span>
          <Button size="sm" variant="ghost" onClick={ctx.onRetry}>
            {t("common.retry")}
          </Button>
        </div>
      ) : null}
      <SourceList title={t("nodes.protocols")} sources={ctx.graph.of.get(n.id) ?? []} ctx={ctx} empty={t("topology.server.none")} />
      <RulesTo target={{ kind: "node", id: n.id }} ctx={ctx} />
      <ServerActions n={n} ctx={ctx} />
    </>
  );
}

/** WARP of a node in a few words: whether it is set up and on, and what its last check saw. */
function warpText(w: Warp | undefined): string {
  if (!w) return t("cascade.unknown");
  if (!w.configured) return t("topology.exit.warpUnset");
  if (!w.enabled) return t("topology.exit.warpOff");
  if (!w.status) return t("cascade.unknown");
  return w.status.ok ? t("cascade.exitIP", { ip: w.status.ip ?? "" }) : t("cascade.down");
}

function ExitPanel({ kind, n, ctx, headingId }: { kind: ExitKind; n: Node; ctx: InspectorCtx; headingId: string }) {
  const here = exitNodeId(kind, n.id);
  const goes = (ctx.graph.of.get(n.id) ?? []).filter((s) => drawn(ctx.draft, s) && targetOf(routeOf(ctx.draft, s), s.node) === here);
  const v6 = nodeIPv6(n);
  return (
    <>
      <PanelHead id={headingId} title={t(kind === "warp" ? "topology.exit.warpAria" : "topology.exit.internetAria", { name: nodeLabel(n) })} />
      <dl className="topo-facts">
        {kind === "warp" ? <Fact term="WARP">{warpText(ctx.warps.get(n.id))}</Fact> : null}
        {kind === "internet" ? (
          <Fact term={t("topology.inspector.egress")}>
            {t(`topology.egress.${v6.egress}`)}
            {v6.ok ? ` · ${t("topology.inspector.ipv6")}` : ""}
          </Fact>
        ) : null}
      </dl>
      <SourceList title={t("topology.inspector.goes")} sources={goes} ctx={ctx} empty={t("topology.inspector.nothing")} />
      <div className="topo-actions">
        <Button size="sm" onClick={() => ctx.actions.onCascade(n)}>
          <Waypoints size={16} aria-hidden /> {t("cascade.title")}
        </Button>
      </div>
    </>
  );
}

function InspectorBody({ selection, ctx, headingId }: { selection: Selection; ctx: InspectorCtx; headingId: string }) {
  if (selection?.kind === "source") {
    const s = ctx.graph.source.get(selection.key);
    if (s) return <SourcePanel s={s} ctx={ctx} headingId={headingId} />;
  }
  if (selection?.kind === "rule" && ctx.layer?.rule.has(selection.id)) return <RulePanel id={selection.id} ctx={ctx} headingId={headingId} />;
  const routing = selection?.kind === "node" ? parseRoutingId(selection.id) : null;
  if (routing && ctx.layer && hasCard(ctx.layer, routing)) return <RoutingPanel at={routing} ctx={ctx} headingId={headingId} />;
  if (selection?.kind === "node") {
    const at = parseNodeId(selection.id);
    const n = at ? ctx.graph.server.get(at.server) : undefined;
    if (at && n) return at.kind === "server" ? <ServerPanel n={n} ctx={ctx} headingId={headingId} /> : <ExitPanel kind={at.kind} n={n} ctx={ctx} headingId={headingId} />;
  }
  return (
    <>
      <PanelHead id={headingId} title={t("topology.inspector.label")} />
      <p className="topo-hint">{t("topology.inspector.empty")}</p>
    </>
  );
}

export function Inspector({ selection, ctx }: { selection: Selection; ctx: InspectorCtx }) {
  const headingId = useId();
  // A pick made in here replaces the panel the focus was in: the focus goes on to the new
  // panel's title, not back to the start of the page.
  const refocus = useRef(false);
  // A pick made on the canvas keeps the focus there: say what the panel now shows instead.
  const [opened, setOpened] = useState("");
  useEffect(() => {
    const heading = document.getElementById(headingId);
    if (refocus.current) {
      refocus.current = false;
      heading?.focus();
      return;
    }
    setOpened(selection && heading?.textContent ? t("topology.inspector.opened", { title: heading.textContent }) : "");
  }, [selection, headingId]);
  const inner: InspectorCtx = {
    ...ctx,
    select: (s) => {
      refocus.current = true;
      ctx.select(s);
    },
  };
  return (
    <aside className="card glass topo-inspector" aria-labelledby={headingId}>
      <InspectorBody selection={selection} ctx={inner} headingId={headingId} />
      <p className="sr-only" role="status">
        {opened}
      </p>
    </aside>
  );
}
