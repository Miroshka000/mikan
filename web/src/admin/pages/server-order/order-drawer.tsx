import { Layers } from "lucide-react";
import { useMemo, useState } from "react";
import { errorText } from "../../../api/client";
import { qk, sectionActions, useInbounds, useNodes, useSections, useServerOrder } from "../../../api/hooks";
import { Confirm, Drawer, useConfirmAction } from "../../../components/overlay";
import { Button, EmptyState, ErrorState, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import { draftOf, layoutOf, reconcile, rowsOf, sameOrder, savePlan, type OrderKey, type Section } from "./model";
import { OrderList } from "./order-list";
import { useOrderSave } from "./save";
import { SectionDialog } from "./section-dialog";

const NO_SECTIONS: Section[] = [];

/**
 * «Порядок в подписке»: every server the subscriptions give, each address of each protocol
 * across the nodes, in one list the admin drags into order, under the headings of the sections
 * of servers (#347), the ones in none first. The order, the servers' sections and the sections'
 * order are a draft until it is saved; a node then goes where its first server does. A section
 * is made, changed and deleted at once.
 */
export function ServerOrderDrawer({ open, onClose }: { open: boolean; onClose: () => void }) {
  const order = useServerOrder(open);
  const sections = useSections(open);
  const inbounds = useInbounds();
  const nodes = useNodes();
  // null: the order as the panel has it.
  const [draft, setDraft] = useState<OrderKey[] | null>(null);
  const [leaving, setLeaving] = useState(false);
  // The section dialog: a new section, or the one given; it stays given while the dialog closes.
  const [dialog, setDialog] = useState<{ open: boolean; section?: Section }>({ open: false });
  const rows = useMemo(() => rowsOf(order.data ?? [], inbounds.data ?? [], nodes.data ?? []), [order.data, inbounds.data, nodes.data]);
  const sectionList = sections.data ?? NO_SECTIONS;
  const saved = useMemo(() => layoutOf(order.data ?? [], sectionList), [order.data, sectionList]);
  // A server gone meanwhile leaves the draft, a section deleted lets its servers go to none; a
  // server added shows once the draft is saved or dropped.
  const layout = useMemo(() => (draft ? reconcile(draft, rows, sectionList) : saved), [draft, rows, sectionList, saved]);
  const dirty = draft !== null && !sameOrder(layout, saved);
  const close = () => {
    setDraft(null);
    setLeaving(false);
    onClose();
  };
  const save = useOrderSave({ onSaved: close, onStale: () => setDraft(null) });
  const removing = useConfirmAction({
    mutationFn: (s: Section) => sectionActions.remove(s.id),
    // Its servers go back to none: the servers' order and the addresses' sections move too.
    invalidate: [qk.sections, qk.inbounds],
    okText: (s) => t("serverOrder.sections.deleted", { name: s.name }),
    title: (s) => t("serverOrder.sections.deleteTitle", { name: s.name }),
    text: () => t("serverOrder.sections.deleteText"),
    confirm: t("common.delete"),
    danger: true,
  });
  const nodeCount = new Set((order.data ?? []).map((i) => i.node_id)).size;
  const loaded = order.data !== undefined && sections.data !== undefined;
  // Something to order: servers to move, or a server and sections to put it in.
  const orderable = loaded && (order.data.length > 1 || (order.data.length > 0 && sectionList.length > 0));

  return (
    <>
      <Drawer
        open={open}
        onOpenChange={(v) => {
          if (v) return;
          if (dirty && !save.isPending) setLeaving(true);
          else if (!save.isPending) close();
        }}
        title={t("serverOrder.title")}
        meta={order.data && order.data.length > 0 ? t("serverOrder.meta", { n: order.data.length, nodes: nodeCount }) : undefined}
        wide
        layoutScroll
        footer={
          orderable ? (
            <>
              {dirty ? (
                <span className="mr-auto self-center text-xs text-[var(--ink-500)]" role="status">
                  {t("reorder.unsaved")}
                </span>
              ) : null}
              <Button variant="ghost" disabled={save.isPending} onClick={() => (dirty ? setLeaving(true) : close())}>
                {t("common.cancel")}
              </Button>
              <Button variant="primary" loading={save.isPending} disabled={!dirty} onClick={() => save.mutate(savePlan(layout, saved))}>
                {t("reorder.save")}
              </Button>
            </>
          ) : undefined
        }
      >
        <p className="muted mt-2 text-[13px]">{t("serverOrder.lead")}</p>
        {!loaded ? (
          order.isError || sections.isError ? (
            <ErrorState
              text={errorText(order.error ?? sections.error)}
              onRetry={() => {
                if (order.isError) void order.refetch();
                if (sections.isError) void sections.refetch();
              }}
            />
          ) : (
            <div className="mt-4 flex flex-col gap-2" aria-busy>
              {[0, 1, 2, 3, 4].map((i) => (
                <Skeleton key={i} style={{ height: 56, borderRadius: 16 }} />
              ))}
            </div>
          )
        ) : order.data.length === 0 ? (
          <EmptyState title={t("serverOrder.emptyTitle")} text={t("serverOrder.emptyText")} icon={Layers} />
        ) : (
          <OrderList
            layout={layout}
            rows={rows}
            sections={sectionList}
            nodeOrder={(nodes.data ?? []).map((n) => n.id)}
            cascades={(inbounds.data ?? []).some((i) => i.exit_node_id)}
            disabled={save.isPending}
            onChange={(next) => setDraft(draftOf(next, saved))}
            onAddSection={() => setDialog({ open: true })}
            onEditSection={(section) => setDialog({ open: true, section })}
            onDeleteSection={removing.ask}
          />
        )}
      </Drawer>
      <Confirm
        open={leaving}
        onOpenChange={setLeaving}
        title={t("reorder.discardTitle")}
        text={t("reorder.discardText")}
        confirm={t("reorder.discard")}
        danger
        onConfirm={close}
      />
      <SectionDialog open={dialog.open} section={dialog.section} onOpenChange={(v) => setDialog((d) => ({ ...d, open: v }))} />
      {removing.dialog}
    </>
  );
}
