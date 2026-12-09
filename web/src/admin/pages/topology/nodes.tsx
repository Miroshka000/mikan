// The cards of the canvas: a server with its protocols and its transit, each with the point a
// link starts from, and the compact internet and WARP a server's traffic leaves by; the
// routing's cards come from routing-nodes.tsx. Every state is said in words or an icon as well
// as in colour.
import type { NodeProps, NodeTypes } from "@xyflow/react";
import clsx from "clsx";
import { Cloud, Globe, TriangleAlert } from "lucide-react";
import { t } from "../../../i18n";
import { bytes, num } from "../../../lib/format";
import { NodeStatus } from "../nodes/status";
import { useDropState } from "./connecting";
import { InHandle, OutHandle, useHandlesFollow } from "./handles";
import { NoteIcon } from "./parts";
import { routingNodeTypes } from "./routing-nodes";
import type { ExitFlowNode, Line, ServerCard, ServerFlowNode } from "./view";

function ProtocolRow({ line }: { line: Line }) {
  return (
    <li className={clsx("topo-row", line.changed && "is-changed")}>
      <span className="topo-row-name" title={line.name}>
        {line.name}
      </span>
      {line.on ? <span className="topo-row-port mono">:{line.port}</span> : <span className="topo-row-off">{t("inbounds.off")}</span>}
      <span className="topo-row-exit" title={line.exit}>
        → {line.exit}
      </span>
      <NoteIcon text={line.note} bad={line.bad} />
      <OutHandle id={line.key} tone={line.tone} />
    </li>
  );
}

/** Where the traffic other nodes pass through this one goes on to: a row of its own. */
function RelayRow({ line }: { line: Line | null }) {
  const idle = !!line && !line.on;
  return (
    <div className={clsx("topo-row topo-relay", line?.changed && "is-changed", idle && "is-idle")} title={idle ? t("topology.server.relayIdle") : undefined}>
      <span className="topo-row-name">{t("topology.server.relay")}</span>
      <span className="topo-row-exit">{line ? `→ ${line.exit}` : t("topology.server.relayUnknown")}</span>
      {idle ? <span className="sr-only">{t("topology.server.relayIdle")}</span> : null}
      {line ? <NoteIcon text={line.note} bad={line.bad} /> : null}
      {line ? <OutHandle id={line.key} tone={line.tone} /> : null}
    </div>
  );
}

function ServerHead({ card }: { card: ServerCard }) {
  const n = card.node;
  return (
    <div className="topo-head">
      <div className="flex min-w-0 items-center justify-between gap-2">
        <span className="topo-name" title={card.label}>
          {card.label}
        </span>
        <NodeStatus n={n} />
      </div>
      <div className="topo-meta">
        {n.sni_router ? <span className="topo-chip">443 SNI</span> : null}
        {card.ipv6 ? <span className="topo-chip">IPv6</span> : null}
        <span className="num">{t("topology.server.stats", { traffic: bytes(n.traffic_24h), conns: num(n.conns) })}</span>
      </div>
    </div>
  );
}

function ServerNode({ id, data: { card }, selected }: NodeProps<ServerFlowNode>) {
  const drop = useDropState(id);
  // The transit's point comes with the node's cascade, read after the card is drawn.
  useHandlesFollow(id, [...card.lines.map((l) => l.key), card.relay?.key ?? ""].join(" "));
  const port = card.relayPort ? t("topology.server.port", { port: card.relayPort }) : undefined;
  return (
    <div className={clsx("topo-card topo-server", selected && "is-selected", !card.node.enabled && "is-off")} data-drop={drop}>
      <InHandle title={port} />
      {card.relayPort ? (
        <span className="topo-port mono" title={port}>
          :{card.relayPort}
        </span>
      ) : null}
      <ServerHead card={card} />
      {card.lines.length ? (
        <ul className="topo-rows">
          {card.lines.map((l) => (
            <ProtocolRow key={l.key} line={l} />
          ))}
        </ul>
      ) : (
        <p className="topo-empty">{t("topology.server.none")}</p>
      )}
      <RelayRow line={card.relay} />
    </div>
  );
}

function ExitNode({ id, data: { card }, selected }: NodeProps<ExitFlowNode>) {
  const drop = useDropState(id);
  const Icon = card.kind === "warp" ? Cloud : Globe;
  return (
    <div className={clsx("topo-card topo-exit", selected && "is-selected")} data-kind={card.kind} data-drop={drop}>
      <InHandle />
      <Icon size={18} className="topo-exit-icon" aria-hidden />
      <div className="min-w-0">
        <div className="topo-exit-name">
          {card.kind === "warp" ? "WARP" : t("topology.exit.internet")}
          {card.badge ? <span className="topo-chip">{card.badge}</span> : null}
        </div>
        <div className="topo-exit-of" title={card.label}>
          {card.label}
        </div>
        {card.note ? (
          <div className="topo-exit-note">
            <TriangleAlert size={12} aria-hidden /> {card.note}
          </div>
        ) : null}
      </div>
    </div>
  );
}

// At module level: the canvas needs the same object on every render.
export const nodeTypes = { server: ServerNode, exit: ExitNode, ...routingNodeTypes } satisfies NodeTypes;
