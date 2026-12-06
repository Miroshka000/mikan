// The «Топология» view of the servers page: the servers as a flow from the entry nodes to where
// traffic leaves, the server's routing under them, with a draft of new routes and rules' ways
// out checked here and applied in an order the server takes. It reads its own data; the page
// opens the drawers. The page loads this module lazily, so @xyflow/react and its styles ride a
// chunk of their own: import them only in this folder.
import "@xyflow/react/dist/style.css";
import "./topology.css";
import { Plus, Waypoints } from "lucide-react";
import { errorText, type Inbound, type Schemas } from "../../../api/client";
import { useInbounds, useNodes } from "../../../api/hooks";
import { StaleNotice } from "../../../components/query";
import { Button, EmptyState, ErrorState, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import type { RoutingAddress } from "../../search";
import type { NodeTab } from "../nodes/drawers";
import { useRoutingLayer } from "./data";
import { layerShown } from "./routing";
import { Studio } from "./studio";

type Node = Schemas["NodeInfo"];

/** The topology fetches its own data (nodes, inbounds, cascades, WARP, the routing); the page opens its drawers. */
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
  /** The routing view at a tab, a profile or a rule's form. */
  onRouting: (to: RoutingAddress) => void;
};

/** One node without the routing is no picture yet: what the view is for, and the way to a second node. */
function Empty({ onAddNode }: { onAddNode: () => void }) {
  return (
    <section className="card glass">
      <EmptyState icon={Waypoints} title={t("topology.empty.title")} text={t("topology.empty.text")}>
        <Button variant="primary" onClick={onAddNode}>
          <Plus size={18} aria-hidden /> {t("nodes.add")}
        </Button>
      </EmptyState>
    </section>
  );
}

export default function TopologyView(props: TopologyViewProps) {
  const nodes = useNodes();
  const inbounds = useInbounds();
  // One node still has a picture when the routing sends its traffic elsewhere (an external proxy, a group).
  const routing = useRoutingLayer();
  const retry = () => {
    void nodes.refetch();
    void inbounds.refetch();
  };
  if (nodes.data === undefined || inbounds.data === undefined) {
    const failed = nodes.isError ? nodes.error : inbounds.isError ? inbounds.error : null;
    if (!failed) return <Skeleton className="topo-skeleton" />;
    return (
      <section className="card glass">
        <ErrorState text={errorText(failed)} onRetry={retry} />
      </section>
    );
  }
  if (nodes.data.length < 2 && !layerShown(routing.layer)) return <Empty onAddNode={props.onAddNode} />;
  return (
    <>
      {nodes.isError || inbounds.isError ? <StaleNotice onRetry={retry} retrying={nodes.isFetching || inbounds.isFetching} /> : null}
      <Studio nodes={nodes.data} inbounds={inbounds.data} actions={props} />
    </>
  );
}
