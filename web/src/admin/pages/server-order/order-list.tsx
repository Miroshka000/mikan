import { Layers, Plus, Route } from "lucide-react";
import { useMemo, useState } from "react";
import { SortableList } from "../../../components/sortable";
import { Button } from "../../../components/ui";
import { t } from "../../../i18n";
import { focusMoved } from "../../../lib/reorder";
import {
  arrangeBlocks,
  byExit,
  byNodes,
  moveSection,
  readLayout,
  SECTIONS_MAX,
  sectionOfHeading,
  sectionSizes,
  serverPlaces,
  type OrderKey,
  type Section,
  type ServerPlace,
  type ServerRow,
} from "./model";
import { SectionHeading, sectionDownId, sectionUpId } from "./section-heading";
import { ServerRowView, whereOf } from "./server-row";

type Props = {
  layout: OrderKey[];
  rows: Map<number, ServerRow>;
  sections: Section[];
  nodeOrder: number[];
  /** Some protocol leaves through another node: the servers can be arranged by their exits. */
  cascades: boolean;
  /** The order is on its way to the panel: nothing moves meanwhile. */
  disabled: boolean;
  onChange: (next: OrderKey[]) => void;
  onAddSection: () => void;
  onEditSection: (s: Section) => void;
  onDeleteSection: (s: Section) => void;
};

/**
 * The servers in their order under the sections' headings, the ones in none first. A server is
 * dragged by its handle or moved with the keyboard: under a heading into its section, above the
 * first heading out of any. A section moves with the arrows of its heading, its servers with it.
 */
export function OrderList({ layout, rows, sections, nodeOrder, cascades, disabled, onChange, onAddSection, onEditSection, onDeleteSection }: Props) {
  const [said, setSaid] = useState("");
  const byId = useMemo(() => new Map(sections.map((s) => [s.id, s])), [sections]);
  const places = useMemo(() => serverPlaces(layout), [layout]);
  const sizes = useMemo(() => sectionSizes(layout), [layout]);
  const order = useMemo(() => readLayout(layout).sections, [layout]);
  const movable = places.size > 1 || (places.size > 0 && sections.length > 0);
  const arrange = (by: typeof byNodes) => onChange(arrangeBlocks(layout, (ids) => by(ids, rows, nodeOrder)));
  const move = (s: Section, step: -1 | 1) => {
    onChange(moveSection(layout, s.id, step));
    setSaid(t("serverOrder.sections.moved", { name: s.name, n: order.indexOf(s.id) + step + 1, total: order.length }));
    focusMoved(step, sectionUpId(s.id), sectionDownId(s.id));
  };
  // Where a server stands, read out after its name: in its section, when there are sections.
  const placeText = (p: ServerPlace | undefined) => {
    if (!p) return "";
    if (!p.section) return t("serverOrder.sections.placeNone", { n: p.n, total: p.total });
    return t("serverOrder.sections.placeIn", { name: byId.get(p.section)?.name ?? "", n: p.n, total: p.total });
  };
  const placeOf = (now: OrderKey[], key: OrderKey) => (typeof key === "number" ? placeText((now === layout ? places : serverPlaces(now)).get(key)) : "");
  const nameOf = (key: OrderKey) => {
    if (typeof key === "number") {
      const row = rows.get(key);
      return row ? `${row.item.name}, ${whereOf(row)}` : String(key);
    }
    const s = byId.get(sectionOfHeading(key));
    return s ? t("serverOrder.sections.label", { name: s.name, n: sizes.get(s.id) ?? 0 }) : key;
  };
  const heading = (s: Section) => {
    const i = order.indexOf(s.id);
    return (
      <SectionHeading
        section={s}
        size={sizes.get(s.id) ?? 0}
        first={i === 0}
        last={i === order.length - 1}
        disabled={disabled}
        onMove={(step) => move(s, step)}
        onEdit={() => onEditSection(s)}
        onDelete={() => onDeleteSection(s)}
      />
    );
  };
  return (
    <>
      {places.size > 1 ? (
        <div className="mt-4 flex flex-wrap items-center gap-2" role="group" aria-label={t("serverOrder.arrange")}>
          <span className="text-xs font-medium text-[var(--ink-600)]">{t("serverOrder.arrange")}</span>
          <Button size="sm" disabled={disabled} title={t("serverOrder.byNodesHint")} onClick={() => arrange(byNodes)}>
            <Layers size={16} aria-hidden /> {t("serverOrder.byNodes")}
          </Button>
          {cascades ? (
            <Button size="sm" disabled={disabled} title={t("serverOrder.byExitHint")} onClick={() => arrange(byExit)}>
              <Route size={16} aria-hidden /> {t("serverOrder.byExit")}
            </Button>
          ) : null}
        </div>
      ) : null}
      {movable ? (
        <div className="mt-2 flex flex-col gap-1 text-xs text-[var(--ink-500)]">
          <p>{t("serverOrder.howTo")}</p>
          {sections.length ? <p>{t("serverOrder.sections.howTo")}</p> : null}
        </div>
      ) : null}
      <SortableList
        values={layout}
        onReorder={onChange}
        label={t("serverOrder.title")}
        disabled={disabled}
        className="mt-3"
        fixed={(key) => typeof key === "string"}
        placeOf={sections.length ? placeOf : undefined}
        nameOf={nameOf}
      >
        {(key) => {
          if (typeof key !== "number") {
            const s = byId.get(sectionOfHeading(key));
            return s ? heading(s) : null;
          }
          const row = rows.get(key);
          return row ? <ServerRowView row={row} place={places.get(key)?.place ?? 0} /> : null;
        }}
      </SortableList>
      <div className="mt-4 flex flex-wrap items-center gap-x-3 gap-y-2">
        <Button size="sm" disabled={disabled || sections.length >= SECTIONS_MAX} onClick={onAddSection}>
          <Plus size={16} aria-hidden /> {t("serverOrder.sections.add")}
        </Button>
        {sections.length >= SECTIONS_MAX || sections.length === 0 ? (
          <span className="min-w-0 flex-1 basis-64 text-xs text-[var(--ink-500)]">{sections.length ? t("errors.api.section_limit") : t("serverOrder.sections.about")}</span>
        ) : null}
      </div>
      <p className="sr-only" aria-live="polite" aria-atomic="true">
        {said}
      </p>
    </>
  );
}
