import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ArrowDown, ArrowUp } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { api, ApiError, errorText, unwrap, type Tariff } from "../../../api/client";
import { qk, usePaymentSettings } from "../../../api/hooks";
import { SortableList } from "../../../components/sortable";
import { useToast } from "../../../components/toast";
import { Button, Pill } from "../../../components/ui";
import { t } from "../../../i18n";
import { focusMoved } from "../../../lib/reorder";
import { tariffSummary } from "./card-model";
import { moveId, orderChanged, orderIds, tariffOrder } from "./reorder";

// The ids of a row's buttons, for the focus after a move.
const upId = (id: number) => `tariff-up-${id}`;
const downId = (id: number) => `tariff-down-${id}`;

/**
 * The order of the tariffs, dragged into place or moved with the buttons: buyers see the
 * tariffs on sale in it, in the bot, the Mini App and on the website. The order is a draft
 * until it is saved.
 */
export function TariffOrderPanel({ tariffs, onDone }: { tariffs: Tariff[]; onDone: () => void }) {
  const selling = usePaymentSettings().data?.enabled === true;
  const box = useRef<HTMLElement>(null);
  // The button that opened the panel went with the cards: the focus goes to the list, at its
  // item that Tab stops at.
  useEffect(() => box.current?.querySelector<HTMLElement>(".sortable-item[tabindex='0']")?.focus(), []);
  const { setDraft, said, byId, ids, dirty, nameOf, save, move } = useTariffOrder(tariffs, onDone);

  return (
    <section ref={box} className="card glass">
      <p className="text-[13px] text-[var(--ink-600)]">{t("tariffs.orderHint")}</p>
      <SortableList values={ids} onReorder={setDraft} label={t("tariffs.orderList")} disabled={save.isPending} className="mt-4" nameOf={nameOf}>
        {(id, i) => {
          const tr = byId.get(id);
          return tr ? (
            <TariffOrderRow
              tr={tr}
              place={i + 1}
              summary={tariffSummary(tr)}
              onSale={selling && tr.on_sale}
              canUp={i > 0 && !save.isPending}
              canDown={i < ids.length - 1 && !save.isPending}
              onMove={(step) => move(i, step)}
            />
          ) : null;
        }}
      </SortableList>
      <p className="sr-only" role="status" aria-live="polite">
        {said}
      </p>
      <OrderActions
        dirty={dirty}
        saving={save.isPending}
        onCancel={() => {
          setDraft(null);
          onDone();
        }}
        onSave={() => save.mutate(ids)}
      />
    </section>
  );
}

/** The order being set: a draft over the order saved, a move with the buttons read out, and the save. */
function useTariffOrder(tariffs: Tariff[], onDone: () => void) {
  const qc = useQueryClient();
  const toast = useToast();
  // null: the order as the panel has it.
  const [draft, setDraft] = useState<number[] | null>(null);
  // A move with the buttons, read out (the list reads out its own moves with the keys).
  const [said, setSaid] = useState("");
  const byId = useMemo(() => new Map(tariffs.map((tr) => [tr.id, tr])), [tariffs]);
  const saved = useMemo(() => tariffOrder(tariffs), [tariffs]);
  // A tariff added meanwhile goes last; one archived meanwhile leaves the draft.
  const ids = orderIds(draft, saved);
  const nameOf = (id: number) => byId.get(id)?.name ?? String(id);
  const save = useMutation({
    mutationFn: (list: number[]) => unwrap(api.PUT("/api/v1/tariffs/order", { body: { ids: list } })),
    // The cards come back in the order just saved: the list is read again before the panel goes
    // (the save stays pending meanwhile), not after it in the old order.
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: qk.tariffs });
      toast.ok(t("reorder.saved"));
      setDraft(null);
      onDone();
    },
    onError: (e) => {
      // The tariffs changed meanwhile: the draft gives way to the list as it is now.
      if (e instanceof ApiError && e.codes["ids"] === "tariff_order_mismatch") setDraft(null);
      toast.error(errorText(e));
      void qc.invalidateQueries({ queryKey: qk.tariffs });
    },
  });
  const move = (i: number, step: -1 | 1) => {
    const id = ids[i]!;
    const next = moveId(ids, i, step);
    setDraft(next);
    setSaid(t("reorder.moved", { name: nameOf(id), n: next.indexOf(id) + 1, total: next.length }));
    focusMoved(step, upId(id), downId(id));
  };
  return { setDraft, said, byId, ids, dirty: orderChanged(ids, saved), nameOf, save, move };
}

/** The order's buttons, to drop it or to save it, and a word while it is not saved. */
function OrderActions({ dirty, saving, onCancel, onSave }: { dirty: boolean; saving: boolean; onCancel: () => void; onSave: () => void }) {
  return (
    <div className="mt-4 flex flex-wrap items-center justify-end gap-2">
      {dirty ? (
        <span className="text-xs text-[var(--ink-500)]" role="status">
          {t("reorder.unsaved")}
        </span>
      ) : null}
      <Button variant="ghost" disabled={saving} onClick={onCancel}>
        {t("common.cancel")}
      </Button>
      <Button variant="primary" loading={saving} disabled={!dirty} onClick={onSave}>
        {t("reorder.save")}
      </Button>
    </div>
  );
}

/** One tariff of the order: its place, its name and limits, a place up or down. */
function TariffOrderRow({ tr, place, summary, onSale, canUp, canDown, onMove }: {
  tr: Tariff;
  place: number;
  summary: string;
  onSale: boolean;
  canUp: boolean;
  canDown: boolean;
  onMove: (step: -1 | 1) => void;
}) {
  return (
    <div className="flex min-w-0 items-center gap-3">
      <span className="num w-6 shrink-0 text-center text-xs text-[var(--ink-500)]" aria-hidden>
        {place}
      </span>
      <div className="min-w-0 flex-1">
        <div className="flex min-w-0 items-center gap-2">
          <p className="min-w-0 truncate text-[14px] font-medium text-[var(--ink-900)]">{tr.name}</p>
          {onSale ? <Pill tone="ok">{t("tariffs.onSale")}</Pill> : null}
        </div>
        <p className="truncate text-xs text-[var(--ink-500)]">{summary}</p>
      </div>
      {/* The buttons move the row a place; a drag starts at the handle only, not here. */}
      <div className="flex shrink-0 gap-1">
        <button type="button" id={upId(tr.id)} className="icon-btn" disabled={!canUp} onClick={() => onMove(-1)} aria-label={t("tariffs.moveUp", { name: tr.name })}>
          <ArrowUp size={16} aria-hidden />
        </button>
        <button type="button" id={downId(tr.id)} className="icon-btn" disabled={!canDown} onClick={() => onMove(1)} aria-label={t("tariffs.moveDown", { name: tr.name })}>
          <ArrowDown size={16} aria-hidden />
        </button>
      </div>
    </div>
  );
}
