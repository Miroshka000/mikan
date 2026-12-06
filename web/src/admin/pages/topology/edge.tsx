// The links of the canvas: a curve in the colour of its state, dashed while it is only drafted,
// with a badge of what is known of it. A route's link moves while its probe gets out (unless
// motion is reduced), its badge the IP version, the port it reaches, the address sites see or
// why it fails; a rule's link carries its conditions in short, a group's link to a member the
// member's place or the group's strategy, drawn thin and dotted.
import { BaseEdge, EdgeLabelRenderer, getBezierPath, type EdgeProps, type EdgeTypes } from "@xyflow/react";
import clsx from "clsx";
import type { RouteEdge } from "./routing-view";
import { TONE_COLOR, type LinkEdge, type Tone } from "./view";

/** How far from the line a pointer still takes it, px: a thin line is hard to hit, a finger more so. */
const HIT_WIDTH = 24;

type Drawn = { path: string; x: number; y: number; tone: Tone; badge: string; selected?: boolean };

/** The badge at the middle of a link: the link's own label says all of it to a screen reader. */
function Badge({ x, y, tone, badge, selected }: Omit<Drawn, "path">) {
  if (!badge) return null;
  return (
    <EdgeLabelRenderer>
      <div className={clsx("topo-badge", selected && "is-selected")} data-tone={tone} style={{ transform: `translate(-50%, -50%) translate(${x}px, ${y}px)` }} aria-hidden>
        {badge}
      </div>
    </EdgeLabelRenderer>
  );
}

const drafted = (tone: Tone) => tone === "draft" || tone === "invalid";

function Link({ sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, data, markerEnd, selected }: EdgeProps<LinkEdge>) {
  const [path, x, y] = getBezierPath({ sourceX, sourceY, sourcePosition, targetX, targetY, targetPosition });
  const tone = data?.tone ?? "unknown";
  return (
    <>
      <BaseEdge path={path} markerEnd={markerEnd} interactionWidth={HIT_WIDTH} className={clsx("topo-link", drafted(tone) && "is-draft", selected && "is-selected")} style={{ stroke: TONE_COLOR[tone] }} />
      {/* The dots that run along a link that gets out; topology.css shows them while xyflow marks it animated. */}
      {tone === "ok" ? <path d={path} className="topo-link-flow" style={{ stroke: TONE_COLOR[tone] }} /> : null}
      <Badge x={x} y={y} tone={tone} badge={data?.badge ?? ""} selected={selected} />
    </>
  );
}

function Route({ sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, data, markerEnd, selected }: EdgeProps<RouteEdge>) {
  const [path, x, y] = getBezierPath({ sourceX, sourceY, sourcePosition, targetX, targetY, targetPosition });
  const tone = data?.tone ?? "route";
  return (
    <>
      <BaseEdge path={path} markerEnd={markerEnd} interactionWidth={HIT_WIDTH} className={clsx("topo-link", drafted(tone) && "is-draft", data?.member && "is-member", selected && "is-selected")} style={{ stroke: TONE_COLOR[tone] }} />
      <Badge x={x} y={y} tone={tone} badge={data?.badge ?? ""} selected={selected} />
    </>
  );
}

// At module level: the canvas needs the same object on every render.
export const edgeTypes = { link: Link, route: Route } satisfies EdgeTypes;
