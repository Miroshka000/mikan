// «Выход и каскад» of a node: where the clients of its protocols leave to the internet (from
// this server, through its WARP or through another node: a cascade, client → this node →
// another node → internet), and, when the node is a link in the middle of a chain, where the
// traffic other nodes relay through it goes next.
import { useQuery } from "@tanstack/react-query";
import { api, unwrap } from "../../api/client";
import { qk } from "../../api/hooks";
import { Drawer } from "../../components/overlay";
import { t } from "../../i18n";
import { ProtocolExits } from "./node-cascade-protocols";
import { RelayBlock } from "./node-cascade-relay";

/** `focusInbound`: the protocol the drawer is opened for, brought into view and marked. */
export function CascadeDrawer({ node, onClose, focusInbound }: { node: { id: number; name: string } | null; onClose: () => void; focusInbound?: number }) {
  return (
    <Drawer open={!!node} onOpenChange={(v) => !v && onClose()} title={t("cascade.title")} meta={node?.name}>
      {node ? <Body key={node.id} nodeId={node.id} focusInbound={focusInbound} /> : null}
    </Drawer>
  );
}

function Body({ nodeId, focusInbound }: { nodeId: number; focusInbound?: number }) {
  // A fetch runs the node's checks of its exits: «Проверить» refetches it, nothing polls it,
  // and a return to the tab does not either.
  const cascade = useQuery({
    queryKey: qk.cascade(nodeId),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/nodes/{id}/cascade", { params: { path: { id: nodeId } }, signal })),
    refetchOnWindowFocus: false,
  });
  return (
    <div className="pt-5">
      <p className="mb-4 text-[13px] text-[var(--ink-600)]">{t("cascade.intro")}</p>
      <ProtocolExits nodeId={nodeId} cascade={cascade} focusInbound={focusInbound} />
      <RelayBlock nodeId={nodeId} cascade={cascade} />
    </div>
  );
}
