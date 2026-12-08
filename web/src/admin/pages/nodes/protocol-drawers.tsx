// The protocols' drawers of the servers page, one of each for all the node cards and the
// topology: a new protocol on a node, a protocol's settings, its copy, the question before
// removing it.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, errorText, unwrap, type Inbound, type Schemas } from "../../../api/client";
import { Confirm } from "../../../components/overlay";
import { useToast } from "../../../components/toast";
import { t } from "../../../i18n";
import { useOpening } from "../../../lib/opening";
import { AddDrawer } from "../inbound/add";
import { CopyDrawer } from "../inbound/copy";
import { EditDrawer } from "../inbound/edit";
import { refreshAfterProtocol } from "./protocols";

type Node = Schemas["NodeInfo"];

/** The protocol drawer open on the page: one at a time. */
export type ProtocolOpen = { kind: "add"; node: Node } | { kind: "edit" | "copy" | "remove"; inbound: Inbound };

export function ProtocolDrawers({ open, onClose }: { open: ProtocolOpen | null; onClose: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const adding = open?.kind === "add" ? open.node : null;
  const of = (kind: "edit" | "copy" | "remove") => (open && open.kind === kind ? open.inbound : null);
  const removing = of("remove");
  // A slow delete closes its own question only, not a drawer opened since.
  const opening = useOpening(removing);
  const remove = useMutation({
    mutationFn: ({ inbound }: { inbound: Inbound; at: number }) => unwrap(api.DELETE("/api/v1/inbounds/{id}", { params: { path: { id: inbound.id } } })),
    onSuccess: (_, { at }) => {
      toast.ok(t("inbounds.deleted"));
      if (at === opening.current) onClose();
    },
    onSettled: (_, __, { inbound }) => refreshAfterProtocol(qc, inbound),
    onError: (e) => toast.error(errorText(e)),
  });
  return (
    <>
      <AddDrawer node={adding} onClose={onClose} />
      <EditDrawer inbound={of("edit")} onClose={onClose} />
      <CopyDrawer inbound={of("copy")} onClose={onClose} />
      <Confirm
        open={!!removing}
        onOpenChange={(v) => !v && onClose()}
        title={t("inbounds.deleteTitle", { name: removing?.sub_name ?? "" })}
        text={t("inbounds.deleteText")}
        confirm={t("common.delete")}
        danger
        loading={remove.isPending && remove.variables?.inbound.id === removing?.id}
        onConfirm={() => removing && remove.mutate({ inbound: removing, at: opening.current })}
      />
    </>
  );
}
