// The protocols' drawers of the servers page, one of each for all the node cards and the
// topology: a new protocol on a node, a protocol's settings, its copy, the question before
// removing it.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, errorText, unwrap, type Inbound, type Schemas } from "../../../api/client";
import { qk } from "../../../api/hooks";
import { Confirm } from "../../../components/overlay";
import { useToast } from "../../../components/toast";
import { t } from "../../../i18n";
import { AddDrawer } from "../inbound/add";
import { CopyDrawer } from "../inbound/copy";
import { EditDrawer } from "../inbound/edit";

type Node = Schemas["NodeInfo"];

/** The protocol drawer open on the page: one at a time. */
export type ProtocolOpen = { kind: "add"; node: Node } | { kind: "edit" | "copy" | "remove"; inbound: Inbound };

const NONE: readonly Inbound[] = [];

export function ProtocolDrawers({ open, onClose, byNode }: { open: ProtocolOpen | null; onClose: () => void; byNode: ReadonlyMap<number, readonly Inbound[]> }) {
  const qc = useQueryClient();
  const toast = useToast();
  const remove = useMutation({
    mutationFn: (id: number) => unwrap(api.DELETE("/api/v1/inbounds/{id}", { params: { path: { id } } })),
    onSuccess: () => {
      toast.ok(t("inbounds.deleted"));
      onClose();
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: qk.inbounds });
      void qc.invalidateQueries({ queryKey: qk.nodes });
    },
    onError: (e) => toast.error(errorText(e)),
  });
  const adding = open?.kind === "add" ? open.node : null;
  const of = (kind: "edit" | "copy" | "remove") => (open && open.kind === kind ? open.inbound : null);
  const removing = of("remove");
  return (
    <>
      {/* The node's protocols as they are now: the form picks a free port among them. */}
      <AddDrawer node={adding} existingInbounds={adding ? (byNode.get(adding.id) ?? NONE) : NONE} onClose={onClose} />
      <EditDrawer inbound={of("edit")} onClose={onClose} />
      <CopyDrawer inbound={of("copy")} onClose={onClose} />
      <Confirm
        open={!!removing}
        onOpenChange={(v) => !v && onClose()}
        title={t("inbounds.deleteTitle", { name: removing?.sub_name ?? "" })}
        text={t("inbounds.deleteText")}
        confirm={t("common.delete")}
        danger
        loading={remove.isPending}
        onConfirm={() => removing && remove.mutate(removing.id)}
      />
    </>
  );
}
