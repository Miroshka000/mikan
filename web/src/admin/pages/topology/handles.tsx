// The points links start and end at, which every card of the canvas shares, and the canvas told
// where a card's points are once they change.
import { Handle, Position, useUpdateNodeInternals } from "@xyflow/react";
import { useEffect } from "react";
import { IN_HANDLE, type Tone } from "./view";

/** Links end here: a card takes them, it never starts one. */
export function InHandle({ title }: { title?: string }) {
  return <Handle type="target" position={Position.Left} id={IN_HANDLE} isConnectableStart={false} className="topo-handle topo-in" title={title} />;
}

/** Links start here: the way out of a row (a protocol, a transit, a rule), dragged to another card. */
export function OutHandle({ id, tone }: { id: string; tone: Tone }) {
  return <Handle type="source" position={Position.Right} id={id} isConnectableEnd={false} className="topo-handle topo-out" data-tone={tone} />;
}

/**
 * Tells the canvas where a card's points are once they change: a row comes or goes with data
 * read after the card is drawn, and a card that keeps its size is not measured again by itself.
 * `points` are the rows' ids in a string.
 */
export function useHandlesFollow(id: string, points: string) {
  const update = useUpdateNodeInternals();
  useEffect(() => update(id), [id, points, update]);
}
