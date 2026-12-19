// The users page's filters: the chips of the states, the menu of the other filters (folders,
// groups, sources, the hidden) and the filters of the menu that are on.
import * as Menu from "@radix-ui/react-dropdown-menu";
import { ArrowDown, ArrowUp, ArrowUpDown, Check, SlidersHorizontal, X } from "lucide-react";
import type { Schemas } from "../../../api/client";
import { t } from "../../../i18n";
import { num } from "../../../lib/format";
import { USER_HIDDEN, USER_ORDERS, USER_SORTS, USER_SOURCES, USER_STATES, type UserOrder, type UserSort, type UsersSearch } from "../../search";
import type { Group } from "../groups/model";
import { FolderMark, type Folder } from "../user-folders";
import { countIn, currentSort, ID_FILTER_TEXTS, idChoiceOf, idFilterLabel, idFilterOf, menuFiltersOn, menuSections, setSortPatch, type IdFilterKind, type MenuSection } from "./model";
import type { RowLookups } from "./table";

/** A row of chips: one line to scroll sideways on a phone, wrapping on a wide screen. */
const CHIP_ROW = "-mx-3 flex items-center gap-2 overflow-x-auto px-3 pb-1 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden lg:mx-0 lg:flex-wrap lg:overflow-visible lg:px-0 lg:pb-0";

/** A change of the filter in the URL. */
type SetFilter = (patch: Partial<UsersSearch>) => void;

/** One choice of the filters menu: a tick when chosen, how many users it holds. */
function FilterItem({ value, label, count, mark }: { value: string; label: string; count?: number; mark?: React.ReactNode }) {
  return (
    <Menu.RadioItem value={value} className="menu-item">
      <span className="grid w-4 shrink-0 place-items-center">
        <Menu.ItemIndicator>
          <Check size={16} aria-hidden />
        </Menu.ItemIndicator>
      </span>
      {mark}
      <span className="min-w-0 flex-1 truncate">{label}</span>
      {count !== undefined ? <span className="num text-xs text-[var(--ink-500)]">{num(count)}</span> : null}
    </Menu.RadioItem>
  );
}

/** A filter from the menu that is on, with the cross that takes it off. */
function ActiveFilter({ label, onClear }: { label: string; onClear: () => void }) {
  return (
    <span className="chip h-8 shrink-0 gap-1 pr-1 text-[var(--ink-900)]">
      <span className="max-w-[240px] truncate">{label}</span>
      <button type="button" className="icon-btn h-6 w-6" aria-label={t("users.clearFilter", { name: label })} onClick={onClear}>
        <X size={16} aria-hidden />
      </button>
    </span>
  );
}

/** The chips of the states, each with how many of the filter's users are in it. */
export function StateChips({ state, counts, setFilter }: { state: UsersSearch["state"]; counts?: Schemas["UserCounts"]; setFilter: SetFilter }) {
  return (
    <div className={CHIP_ROW} role="group" aria-label={t("users.filter")}>
      {USER_STATES.map((f) => (
        <button key={f} type="button" className="chip shrink-0" aria-pressed={state === f} onClick={() => setFilter({ state: f })}>
          {t(`users.filters.${f}`)}
          {counts ? <span className="chip-count num">{num(counts[f])}</span> : null}
        </button>
      ))}
    </div>
  );
}

/** The menu for choosing how the users list is sorted (works on desktop and phone cards). */
export function SortMenu({ search, setFilter }: { search: UsersSearch; setFilter: SetFilter }) {
  const { sort, order } = currentSort(search);
  const custom = !(sort === "created" && order === "desc");
  const Icon = order === "asc" ? ArrowUp : order === "desc" && custom ? ArrowDown : ArrowUpDown;
  return (
    <Menu.Root>
      <Menu.Trigger asChild>
        <button type="button" className="chip h-10 shrink-0" aria-pressed={custom} aria-label={t("users.sortMenu")}>
          <Icon size={16} aria-hidden />
          <span className="max-[480px]:sr-only">{custom ? t(`users.sorts.${sort}`) : t("users.sortLabel")}</span>
        </button>
      </Menu.Trigger>
      <Menu.Portal>
        <Menu.Content className="menu glass-strong w-[240px]" align="end" sideOffset={8}>
          <Menu.Label className="menu-label">{t("users.sortLabel")}</Menu.Label>
          <Menu.RadioGroup value={sort} onValueChange={(v) => setFilter(setSortPatch(v as UserSort, order))} aria-label={t("users.sortBy")}>
            {USER_SORTS.map((s) => (
              <FilterItem key={s} value={s} label={t(`users.sorts.${s}`)} />
            ))}
          </Menu.RadioGroup>
          <Menu.Separator className="menu-sep" />
          <Menu.Label className="menu-label">{t("users.sortOrderLabel")}</Menu.Label>
          <Menu.RadioGroup value={order} onValueChange={(v) => setFilter(setSortPatch(sort, v as UserOrder))} aria-label={t("users.sortOrderLabel")}>
            {USER_ORDERS.map((o) => (
              <FilterItem key={o} value={o} label={t(`users.orders.${o}`)} />
            ))}
          </Menu.RadioGroup>
        </Menu.Content>
      </Menu.Portal>
    </Menu.Root>
  );
}

/** The menu of the filters beside the states, with how many of them are on; none while it would offer nothing. */
export function FiltersMenu({ search, first, folders, groups, setFilter }: { search: UsersSearch; first?: Schemas["ListUsersOutputBody"]; folders: Folder[]; groups: Group[]; setFilter: SetFilter }) {
  const sections = menuSections(search, first, folders.length, groups.length);
  if (sections.length === 0) return null;
  const extra = menuFiltersOn(search);
  // A line parts a section from the ones shown above it.
  const separated = (section: MenuSection) => sections.indexOf(section) > 0;
  return (
    <Menu.Root>
      <Menu.Trigger asChild>
        <button type="button" className="chip h-10 shrink-0" aria-pressed={extra > 0}>
          <SlidersHorizontal size={16} aria-hidden />
          <span className="max-[480px]:sr-only">{t("users.moreFilters")}</span>
          {extra ? <span className="chip-count num">{extra}</span> : null}
        </button>
      </Menu.Trigger>
      <Menu.Portal>
        <Menu.Content className="menu glass-strong max-h-[min(480px,70vh)] w-[280px] overflow-y-auto" align="end" sideOffset={8}>
          {sections.includes("folders") ? <IdFilters kind="folder" value={search.folder} items={folders} counts={first?.folder_counts} separated={separated("folders")} onChange={(folder) => setFilter({ folder })} /> : null}
          {sections.includes("groups") ? <IdFilters kind="group" value={search.group} items={groups} counts={first?.group_counts} separated={separated("groups")} onChange={(group) => setFilter({ group })} /> : null}
          {sections.includes("sources") ? <SourceFilters value={search.source} counts={first?.source_counts} separated={separated("sources")} onChange={(source) => setFilter({ source })} /> : null}
          {sections.includes("hidden") ? <HiddenFilters value={search.hidden} total={first?.hidden_total ?? 0} separated={separated("hidden")} onChange={(hidden) => setFilter({ hidden })} /> : null}
        </Menu.Content>
      </Menu.Portal>
    </Menu.Root>
  );
}

/** The choices of the filter by folder or by group: any, none, or one of them, each with how many users it holds. */
function IdFilters({
  kind,
  value,
  items,
  counts,
  separated,
  onChange,
}: {
  kind: IdFilterKind;
  value: number | "none" | undefined;
  items: readonly Pick<Folder, "id" | "name" | "color" | "emoji">[];
  counts?: Record<string, number>;
  separated: boolean;
  onChange: (v: number | "none" | undefined) => void;
}) {
  const texts = ID_FILTER_TEXTS[kind];
  return (
    <>
      {separated ? <Menu.Separator className="menu-sep" /> : null}
      <Menu.Label className="menu-label">{t(texts.label)}</Menu.Label>
      <Menu.RadioGroup value={idChoiceOf(value)} onValueChange={(v) => onChange(idFilterOf(v))} aria-label={t(texts.menu)}>
        <FilterItem value="all" label={t(texts.all)} count={countIn(counts, "all")} />
        <FilterItem value="none" label={t(texts.none)} count={countIn(counts, "none")} />
        {items.map((x) => (
          <FilterItem key={x.id} value={String(x.id)} label={x.name} mark={<FolderMark folder={x} />} count={countIn(counts, String(x.id))} />
        ))}
      </Menu.RadioGroup>
    </>
  );
}

/** The choices of the filter by where the users came from, each with how many came so. */
function SourceFilters({ value, counts, separated, onChange }: { value: UsersSearch["source"]; counts?: Record<string, number>; separated: boolean; onChange: (v: UsersSearch["source"]) => void }) {
  return (
    <>
      {separated ? <Menu.Separator className="menu-sep" /> : null}
      <Menu.Label className="menu-label">{t("users.sourceLabel")}</Menu.Label>
      <Menu.RadioGroup value={value ?? "all"} onValueChange={(v) => onChange(v === "all" ? undefined : (v as UsersSearch["source"]))} aria-label={t("users.sourceFilter")}>
        {USER_SOURCES.map((s) => (
          <FilterItem key={s} value={s} label={t(`users.sources.${s}`)} count={countIn(counts, s)} />
        ))}
      </Menu.RadioGroup>
    </>
  );
}

/** The choices of how the list shows the hidden: `total` of them. */
function HiddenFilters({ value, total, separated, onChange }: { value: UsersSearch["hidden"]; total: number; separated: boolean; onChange: (v: UsersSearch["hidden"]) => void }) {
  return (
    <>
      {separated ? <Menu.Separator className="menu-sep" /> : null}
      <Menu.Label className="menu-label">{t("users.hiddenChip", { n: total })}</Menu.Label>
      <Menu.RadioGroup value={value ?? "hide"} onValueChange={(v) => onChange(v === "hide" ? undefined : (v as UsersSearch["hidden"]))} aria-label={t("users.hiddenMenu")}>
        {USER_HIDDEN.map((m) => (
          <FilterItem key={m} value={m} label={t(`users.hiddenModes.${m}`)} />
        ))}
      </Menu.RadioGroup>
    </>
  );
}

/** The filters of the menu that are on, each with the cross that takes it off, and the reset of the whole filter. */
export function ActiveFilters({ search, lookups, setFilter, reset }: { search: UsersSearch; lookups: Pick<RowLookups, "folderById" | "groupById">; setFilter: SetFilter; reset: () => void }) {
  if (!menuFiltersOn(search)) return null;
  return (
    <div className="flex flex-wrap items-center gap-2" role="group" aria-label={t("users.activeFilters")}>
      {search.folder !== undefined ? <ActiveFilter label={idFilterLabel("folder", search.folder, lookups.folderById)} onClear={() => setFilter({ folder: undefined })} /> : null}
      {search.group !== undefined ? <ActiveFilter label={idFilterLabel("group", search.group, lookups.groupById)} onClear={() => setFilter({ group: undefined })} /> : null}
      {search.source ? <ActiveFilter label={`${t("users.sourceLabel")}: ${t(`users.sources.${search.source}`)}`} onClear={() => setFilter({ source: undefined })} /> : null}
      {search.hidden ? <ActiveFilter label={t(`users.hiddenModes.${search.hidden}`)} onClear={() => setFilter({ hidden: undefined })} /> : null}
      <button type="button" className="link-btn px-2 text-[13px]" onClick={reset}>
        {t("users.resetFilter")}
      </button>
    </div>
  );
}
