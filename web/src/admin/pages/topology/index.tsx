// CONTRACT STUB (WF-2 coordinator): Opus 4 replaces the body; the props and the default
// export stay as they are, the servers page loads this module with React.lazy.
import type { Inbound, Schemas } from "../../../api/client";
import type { NodeTab } from "../nodes/drawers";

type Node = Schemas["NodeInfo"];

/** The topology fetches its own data (nodes, inbounds, cascades, WARP); the page opens its drawers. */
export type TopologyViewProps = {
  /** The node's settings, on a tab. */
  onEditNode: (node: Node, tab?: NodeTab) => void;
  /** «Выход и каскад» of the node; `focusInbound`: the protocol to show first. */
  onCascade: (node: Node, focusInbound?: number) => void;
  /** The protocol's settings. */
  onEditInbound: (inbound: Inbound) => void;
  /** A new protocol on the node. */
  onAddInbound: (node: Node) => void;
  /** A new node: the empty state's way out. */
  onAddNode: () => void;
};

export default function TopologyView(_props: TopologyViewProps) {
  return null;
}
