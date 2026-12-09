import { ArrowDown, ArrowUp, Pencil, Trash2 } from "lucide-react";
import { t } from "../../../i18n";
import type { Section } from "./model";

/** The ids of a section's buttons that move it up and down: the focus follows the section they moved. */
export const sectionUpId = (id: number) => `section-up-${id}`;
export const sectionDownId = (id: number) => `section-down-${id}`;

/**
 * A section's heading in the order: its name, how many servers are under it and its prefix,
 * with the buttons that move it (its servers with it), change it and delete it.
 */
export function SectionHeading({
  section: s,
  size,
  first,
  last,
  disabled,
  onMove,
  onEdit,
  onDelete,
}: {
  section: Section;
  size: number;
  first: boolean;
  last: boolean;
  disabled: boolean;
  onMove: (step: -1 | 1) => void;
  onEdit: () => void;
  onDelete: () => void;
}) {
  const facts = [t("serverOrder.sections.count", { n: size }), s.prefix ? t("serverOrder.sections.prefixShown", { prefix: s.prefix }) : undefined];
  return (
    <div className="flex min-w-0 items-center gap-3">
      <div className="min-w-0 flex-1">
        <p className="truncate text-[14px] font-semibold text-[var(--ink-900)]" title={s.name}>
          {s.name}
        </p>
        <p className="truncate text-xs text-[var(--ink-500)]">{facts.filter(Boolean).join(" · ")}</p>
      </div>
      <div className="flex shrink-0 items-center gap-1">
        <button type="button" id={sectionUpId(s.id)} className="icon-btn" disabled={disabled || first} aria-label={t("serverOrder.sections.moveUp", { name: s.name })} title={t("serverOrder.sections.moveUp", { name: s.name })} onClick={() => onMove(-1)}>
          <ArrowUp size={16} aria-hidden />
        </button>
        <button type="button" id={sectionDownId(s.id)} className="icon-btn" disabled={disabled || last} aria-label={t("serverOrder.sections.moveDown", { name: s.name })} title={t("serverOrder.sections.moveDown", { name: s.name })} onClick={() => onMove(1)}>
          <ArrowDown size={16} aria-hidden />
        </button>
        <button type="button" className="icon-btn" disabled={disabled} aria-label={t("serverOrder.sections.edit", { name: s.name })} title={t("serverOrder.sections.edit", { name: s.name })} onClick={onEdit}>
          <Pencil size={16} aria-hidden />
        </button>
        <button type="button" className="icon-btn" disabled={disabled} aria-label={t("serverOrder.sections.delete", { name: s.name })} title={t("serverOrder.sections.delete", { name: s.name })} onClick={onDelete}>
          <Trash2 size={16} aria-hidden />
        </button>
      </div>
    </div>
  );
}
