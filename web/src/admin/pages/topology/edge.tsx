// A link of the canvas: a curve in the colour of its state, dashed while it is only drafted,
// moving while its probe gets out (unless motion is reduced), with a badge of what is known
// of it: the IP version, the port it reaches, the address sites see or why it fails.
import { BaseEdge, EdgeLabelRenderer, getBezierPath, type EdgeProps, type EdgeTypes } from "@xyflow/react";
import clsx from "clsx";
import { TONE_COLOR, type LinkEdge } from "./view";

/** How far from the line a pointer still takes it, px: a thin line is hard to hit, a finger more so. */
const HIT_WIDTH = 24;

function Link({ sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, data, markerEnd, selected }: EdgeProps<LinkEdge>) {
  const [path, x, y] = getBezierPath({ sourceX, sourceY, sourcePosition, targetX, targetY, targetPosition });
  const tone = data?.tone ?? "unknown";
  const drafted = tone === "draft" || tone === "invalid";
  return (
    <>
      <BaseEdge path={path} markerEnd={markerEnd} interactionWidth={HIT_WIDTH} className={clsx("topo-link", drafted && "is-draft", selected && "is-selected")} style={{ stroke: TONE_COLOR[tone] }} />
      {/* The dots that run along a link that gets out; topology.css shows them while xyflow marks it animated. */}
      {tone === "ok" ? <path d={path} className="topo-link-flow" style={{ stroke: TONE_COLOR[tone] }} /> : null}
      {data?.badge ? (
        <EdgeLabelRenderer>
          {/* The link's own label says all of this to a screen reader. */}
          <div className={clsx("topo-badge", selected && "is-selected")} data-tone={tone} style={{ transform: `translate(-50%, -50%) translate(${x}px, ${y}px)` }} aria-hidden>
            {data.badge}
          </div>
        </EdgeLabelRenderer>
      ) : null}
    </>
  );
}

// At module level: the canvas needs the same object on every render.
export const edgeTypes = { link: Link } satisfies EdgeTypes;
