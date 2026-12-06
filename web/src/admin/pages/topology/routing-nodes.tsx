// The routing's cards on the canvas: a profile with a row per rule, each with the point its
// link starts from; a group of ways out, which takes rules' links and sends its own to its
// members; an external proxy; the ways out of a rule's own node. Every state is said in words
// or an icon as well as in colour.
import { Handle, Position, type NodeProps } from "@xyflow/react";
import clsx from "clsx";
import { ArrowUpRight, Ban, Cloud, Globe2, Layers, ListOrdered, type LucideIcon } from "lucide-react";
import type { ReactNode } from "react";
import { t } from "../../../i18n";
import { useDropState } from "./connecting";
import { InHandle, OutHandle, useHandlesFollow } from "./handles";
import { NoteIcon } from "./parts";
import { MEMBERS_HANDLE, type Way } from "./routing";
import type { ExtFlowNode, GroupFlowNode, ProfileFlowNode, RuleLine, WayFlowNode } from "./routing-view";

function RuleRow({ line }: { line: RuleLine }) {
  return (
    <li className={clsx("topo-row", line.changed && "is-changed", !line.on && "is-idle")} title={`${line.name}: ${line.summary}`}>
      <span className="topo-row-name">{line.label}</span>
      {line.on ? null : <span className="topo-row-off">{t("topology.routing.offShort")}</span>}
      <span className="topo-row-exit" title={line.exit}>
        → {line.exit}
      </span>
      <NoteIcon text={line.note} bad={line.bad} />
      <OutHandle id={line.key} tone={line.tone} />
    </li>
  );
}

function RoutingProfileNode({ id, data: { card }, selected }: NodeProps<ProfileFlowNode>) {
  // A rule added or removed elsewhere moves the points of the rows below it.
  useHandlesFollow(id, card.lines.map((l) => l.key).join(" "));
  return (
    <div className={clsx("topo-card topo-profile", selected && "is-selected")}>
      <div className="topo-head">
        <div className="flex min-w-0 items-center gap-2">
          <ListOrdered size={16} className="shrink-0 text-[var(--lagoon-600)]" aria-hidden />
          <span className="topo-name" title={card.label}>
            {card.label}
          </span>
        </div>
        <div className="topo-meta" title={card.nodes}>
          <span className="truncate">{card.nodes}</span>
        </div>
      </div>
      {card.lines.length ? (
        <ul className="topo-rows">
          {card.lines.map((l) => (
            <RuleRow key={l.key} line={l} />
          ))}
        </ul>
      ) : (
        <p className="topo-empty">{t("topology.routing.noRules")}</p>
      )}
    </div>
  );
}

/** A compact card that takes links: an icon, a name with its chip, a line under it. */
function SmallCard({ id, kind, icon: Icon, name, chip, sub, off, selected, children }: { id: string; kind: string; icon: LucideIcon; name: string; chip?: string; sub: string; off?: boolean; selected: boolean; children?: ReactNode }) {
  const drop = useDropState(id);
  return (
    <div className={clsx("topo-card topo-exit", selected && "is-selected", off && "is-off")} data-kind={kind} data-drop={drop}>
      <InHandle />
      <Icon size={18} className="topo-exit-icon" aria-hidden />
      <div className="min-w-0">
        <div className="topo-exit-name">
          <span className="min-w-0 truncate" title={name}>
            {name}
          </span>
          {chip ? <span className="topo-chip">{chip}</span> : null}
        </div>
        <div className="topo-exit-of" title={sub}>
          {off ? `${sub} · ${t("topology.routing.offShort")}` : sub}
        </div>
      </div>
      {children}
    </div>
  );
}

function GroupNode({ id, data: { card }, selected }: NodeProps<GroupFlowNode>) {
  return (
    <SmallCard id={id} kind="group" icon={Layers} name={card.label} chip={card.strategy} sub={card.members} off={!card.group.enabled} selected={!!selected}>
      {/* The members' links start here; the admin sets the members in the group's form. */}
      <Handle type="source" position={Position.Right} id={MEMBERS_HANDLE} isConnectable={false} className="topo-handle topo-out" />
    </SmallCard>
  );
}

function ExtOutboundNode({ id, data: { card }, selected }: NodeProps<ExtFlowNode>) {
  return <SmallCard id={id} kind="ext" icon={Globe2} name={card.label} chip={card.type} sub={card.address} off={!card.outbound.enabled} selected={!!selected} />;
}

const WAY_ICONS: Record<Way, LucideIcon> = { direct: ArrowUpRight, warp: Cloud, reject: Ban };

function WayNode({ id, data: { card }, selected }: NodeProps<WayFlowNode>) {
  return <SmallCard id={id} kind={`way-${card.way}`} icon={WAY_ICONS[card.way]} name={card.label} sub={t("topology.routing.waySub")} selected={!!selected} />;
}

// At module level: the canvas needs the same object on every render.
export const routingNodeTypes = { profile: RoutingProfileNode, group: GroupNode, ext: ExtOutboundNode, way: WayNode };
