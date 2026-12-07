import * as Menu from "@radix-ui/react-dropdown-menu";
import { useMutation } from "@tanstack/react-query";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { CalendarClock, CalendarPlus, Check, Eye, EyeOff, FolderCog, FolderInput, Plus, Power, RotateCcw, Search, SlidersHorizontal, Trash2, UsersRound, X } from "lucide-react";
import { useCallback, useEffect, useMemo, useState } from "react";
import { errorText, type Schemas, type User } from "../../api/client";
import { userActions, useFolders, useGroups, useOverview, useSettings, useTariffs, useUserMutation, useUsersPages } from "../../api/hooks";
import { Confirm } from "../../components/overlay";
import { FloatingBar } from "../../components/layout";
import { QueryBoundary } from "../../components/query";
import { useToast } from "../../components/toast";
import { Button, EmptyState, Field, PageHeader, StatePill } from "../../components/ui";
import { t } from "../../i18n";
import { bytes, dateShort, num } from "../../lib/format";
import { useDrawnRows } from "../../lib/drawn-rows";
import { useMediaQuery } from "../../lib/media";
import { useRecordDrawer } from "../../lib/opening";
import { pagedItems } from "../../lib/paging";
import { useUrlSearchText } from "../../lib/url-search";
import { USER_HIDDEN, USER_SOURCES, USER_STATES, type UsersSearch } from "../search";
import { LifecycleDrawer } from "./lifecycle";
import { CreateUserDrawer } from "./user-create/drawer";
import { UserDrawer } from "./user-drawer";
import { FolderMark, FolderMenuItems, FoldersDrawer, type Folder } from "./user-folders";
import { GroupsDrawer } from "./groups/drawer";
import { bulkFilter, filterKeyOf, useUsersSelection } from "./users/selection";
import { TableSkeleton, UserCards, UsersTable } from "./users/table";
import { GroupMenuItems } from "./groups/menu-items";
import type { Group } from "./groups/model";

/** A row of chips: one line to scroll sideways on a phone, wrapping on a wide screen. */
const CHIP_ROW = "-mx-3 flex items-center gap-2 overflow-x-auto px-3 pb-1 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden lg:mx-0 lg:flex-wrap lg:overflow-visible lg:px-0 lg:pb-0";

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

/** What an empty list says: the filter that emptied it, the most specific first. */
function emptyText(s: UsersSearch, total: number, hidden: number): { title: string; text: string } {
  if (s.q) return { title: t("users.notFoundTitle"), text: t("users.notFoundQuery", { q: s.q }) };
  if (s.hidden === "only") return { title: t("users.hiddenEmptyTitle"), text: t("users.hiddenEmptyText") };
  if (typeof s.folder === "number") return { title: t("users.folderEmptyTitle"), text: t("users.folderEmptyText") };
  if (s.folder === "none") return { title: t("users.noFolderEmptyTitle"), text: t("users.noFolderEmptyText") };
  if (typeof s.group === "number") return { title: t("users.groupEmptyTitle"), text: t("users.groupEmptyText") };
  if (s.group === "none") return { title: t("users.noGroupEmptyTitle"), text: t("users.noGroupEmptyText") };
  if (s.source) return { title: t("users.sourceEmptyTitle"), text: t("users.sourceEmptyText") };
  if (s.hidden === undefined && hidden === total) return { title: t("users.allHiddenTitle"), text: t("users.allHiddenText") };
  return { title: t("users.notFoundTitle"), text: t("users.notFoundGroup") };
}

export function UsersPage() {
  const search = useSearch({ from: "/_app/users" });
  const navigate = useNavigate({ from: "/users" });
  const creator = useRecordDrawer(search.create || null);
  // What is typed reaches the URL after a pause; another search in the URL (Back, a link)
  // replaces it.
  const { text: q, setText: setQ, clear: clearQ } = useUrlSearchText(search.q, (next) => void navigate({ search: (s) => ({ ...s, q: next }), replace: true }));
  // The list hides the hidden unless asked: the API's own default shows everyone.
  const users = useUsersPages({ state: search.state, q: search.q, folder: search.folder, group: search.group, source: search.source, hidden: search.hidden ?? "hide" });
  // The counts of the whole filter come with the first page.
  const first = users.head.data;
  const tariffs = useTariffs();
  const folders = useFolders();
  const groups = useGroups();
  const overview = useOverview({ poll: false });
  const [managing, setManaging] = useState(false);
  const [grouping, setGrouping] = useState(false);
  const [rules, setRules] = useState(false);
  const filterKey = filterKeyOf(search);
  const narrow = useMediaQuery("(max-width: 767px)");
  // With binding a place is a bound device, else an address online (see the drawer). Read
  // once here: a row of its own would be one more subscriber to the settings per user.
  const binding = !!useSettings().data?.device_binding;

  // A folder that is gone (deleted here, or elsewhere) is no filter any more: a link to it
  // would show an empty list that nothing explains.
  useEffect(() => {
    const list = folders.data;
    if (typeof search.folder === "number" && list && !list.some((f) => f.id === search.folder)) {
      void navigate({ search: (s) => ({ ...s, folder: undefined }), replace: true });
    }
  }, [folders.data, search.folder, navigate]);
  // A group that is gone is no filter either.
  useEffect(() => {
    const list = groups.data;
    if (typeof search.group === "number" && list && !list.some((g) => g.id === search.group)) {
      void navigate({ search: (s) => ({ ...s, group: undefined }), replace: true });
    }
  }, [groups.data, search.group, navigate]);

  const tariffById = useMemo(() => new Map((tariffs.data ?? []).map((tr) => [tr.id, tr])), [tariffs.data]);
  const folderList = useMemo(() => folders.data ?? [], [folders.data]);
  const folderById = useMemo(() => new Map(folderList.map((f) => [f.id, f])), [folderList]);
  const groupList = useMemo(() => groups.data ?? [], [groups.data]);
  const groupById = useMemo(() => new Map(groupList.map((g) => [g.id, g])), [groupList]);
  const counts = first?.counts;
  const items = useMemo(() => pagedItems(users.pages ?? []), [users.pages]);
  const drawn = useDrawnRows(items.length, filterKey);
  const rows = items.slice(0, drawn.shown);
  const selection = useUsersSelection(filterKey, items);
  const { clear } = selection;
  const openUser = useCallback((id?: number) => void navigate({ search: (s) => ({ ...s, user: id, create: undefined }) }), [navigate]);
  // A filter changes what the list holds: what was ticked may be gone from it.
  const setFilter = (patch: Partial<UsersSearch>) => {
    clear();
    void navigate({ search: (s) => ({ ...s, ...patch }) });
  };
  // Another search is another set of users: the choice of everyone matching ends with it.
  const typeQ = (text: string) => {
    selection.endMatching();
    setQ(text);
  };
  const resetFilters = () => {
    clearQ();
    clear();
    void navigate({ search: { state: "all", q: "" } });
  };
  const hiddenTotal = first?.hidden_total ?? 0;
  const sourceCounts = first?.source_counts;
  const folderCounts = first?.folder_counts;
  const groupCounts = first?.group_counts;
  const sum = (m?: Record<string, number>) => Object.values(m ?? {}).reduce((a, b) => a + b, 0);
  // Folders, groups and sources are rows of their own only once there is something to tell
  // apart: a panel that never made a folder or took a user from elsewhere sees neither.
  const showFolders = folderList.length > 0 || search.folder !== undefined;
  const showGroups = groupList.length > 0 || search.group !== undefined;
  const showSources = (sourceCounts && sum(sourceCounts) - sourceCounts.admin! > 0) || search.source !== undefined;
  const showHidden = hiddenTotal > 0 || search.hidden !== undefined;
  // The filters of the menu that are on, beside the state chips and the search.
  const extra = (search.folder !== undefined ? 1 : 0) + (search.group !== undefined ? 1 : 0) + (search.source ? 1 : 0) + (search.hidden ? 1 : 0);

  return (
    <>
      <PageHeader
        title={t("nav.users")}
        sub={overview.data ? `${t("users.subtitle", { n: overview.data.users_total, active: num(overview.data.users_active) })}${hiddenTotal > 0 ? ` · ${t("users.hiddenCount", { n: hiddenTotal })}` : ""}` : "…"}
        actions={
          <>
            <Button onClick={() => setRules(true)} aria-label={t("lifecycle.open")}>
              <CalendarClock size={18} aria-hidden />
              <span className="max-[760px]:hidden">{t("lifecycle.open")}</span>
            </Button>
            <Button onClick={() => setManaging(true)} aria-label={t("users.manageFolders")}>
              <FolderCog size={18} aria-hidden />
              <span className="max-[760px]:hidden">{t("users.manageFolders")}</span>
            </Button>
            <Button onClick={() => setGrouping(true)} aria-label={t("users.manageGroups")}>
              <UsersRound size={18} aria-hidden />
              <span className="max-[760px]:hidden">{t("users.manageGroups")}</span>
            </Button>
            <Button variant="primary" onClick={() => void navigate({ search: (s) => ({ ...s, create: true, user: undefined }) })}>
              <Plus size={18} aria-hidden />
              <span className="max-[760px]:hidden">{t("dashboard.newUser")}</span>
            </Button>
          </>
        }
      />
      <div className="reveal flex flex-col gap-3">
        <div className="flex flex-col items-stretch justify-between gap-3 lg:flex-row lg:items-center">
          <div className={CHIP_ROW} role="group" aria-label={t("users.filter")}>
            {USER_STATES.map((f) => (
              <button key={f} type="button" className="chip shrink-0" aria-pressed={search.state === f} onClick={() => setFilter({ state: f })}>
                {t(`users.filters.${f}`)}
                {counts ? <span className="chip-count num">{num(counts[f])}</span> : null}
              </button>
            ))}
          </div>
          <div className="flex items-center gap-2">
            <label className="search-field">
              <Search size={16} aria-hidden />
              <input type="search" placeholder={t("users.searchPlaceholder")} value={q} onChange={(e) => typeQ(e.target.value)} aria-label={t("users.searchLabel")} />
            </label>
            {showFolders || showGroups || showSources || showHidden ? (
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
                    {showFolders ? (
                      <>
                        <Menu.Label className="menu-label">{t("users.foldersLabel")}</Menu.Label>
                        <Menu.RadioGroup value={search.folder === undefined ? "all" : String(search.folder)} onValueChange={(v) => setFilter({ folder: v === "all" ? undefined : v === "none" ? "none" : Number(v) })} aria-label={t("users.folderFilter")}>
                          <FilterItem value="all" label={t("users.foldersAll")} count={folderCounts ? sum(folderCounts) : undefined} />
                          <FilterItem value="none" label={t("users.foldersNone")} count={folderCounts ? (folderCounts.none ?? 0) : undefined} />
                          {folderList.map((f) => (
                            <FilterItem key={f.id} value={String(f.id)} label={f.name} mark={<FolderMark folder={f} />} count={folderCounts ? (folderCounts[f.id] ?? 0) : undefined} />
                          ))}
                        </Menu.RadioGroup>
                      </>
                    ) : null}
                    {showGroups ? (
                      <>
                        {showFolders ? <Menu.Separator className="menu-sep" /> : null}
                        <Menu.Label className="menu-label">{t("users.groupsLabel")}</Menu.Label>
                        <Menu.RadioGroup value={search.group === undefined ? "all" : String(search.group)} onValueChange={(v) => setFilter({ group: v === "all" ? undefined : v === "none" ? "none" : Number(v) })} aria-label={t("users.groupFilter")}>
                          <FilterItem value="all" label={t("users.groupsAll")} count={groupCounts ? sum(groupCounts) : undefined} />
                          <FilterItem value="none" label={t("users.groupsNone")} count={groupCounts ? (groupCounts.none ?? 0) : undefined} />
                          {groupList.map((g) => (
                            <FilterItem key={g.id} value={String(g.id)} label={g.name} mark={<FolderMark folder={g} />} count={groupCounts ? (groupCounts[g.id] ?? 0) : undefined} />
                          ))}
                        </Menu.RadioGroup>
                      </>
                    ) : null}
                    {showSources ? (
                      <>
                        {showFolders || showGroups ? <Menu.Separator className="menu-sep" /> : null}
                        <Menu.Label className="menu-label">{t("users.sourceLabel")}</Menu.Label>
                        <Menu.RadioGroup value={search.source ?? "all"} onValueChange={(v) => setFilter({ source: v === "all" ? undefined : (v as UsersSearch["source"]) })} aria-label={t("users.sourceFilter")}>
                          {USER_SOURCES.map((s) => (
                            <FilterItem key={s} value={s} label={t(`users.sources.${s}`)} count={sourceCounts ? (s === "all" ? sum(sourceCounts) : (sourceCounts[s] ?? 0)) : undefined} />
                          ))}
                        </Menu.RadioGroup>
                      </>
                    ) : null}
                    {showHidden ? (
                      <>
                        {showFolders || showGroups || showSources ? <Menu.Separator className="menu-sep" /> : null}
                        <Menu.Label className="menu-label">{t("users.hiddenChip", { n: hiddenTotal })}</Menu.Label>
                        <Menu.RadioGroup value={search.hidden ?? "hide"} onValueChange={(v) => setFilter({ hidden: v === "hide" ? undefined : (v as UsersSearch["hidden"]) })} aria-label={t("users.hiddenMenu")}>
                          {USER_HIDDEN.map((m) => (
                            <FilterItem key={m} value={m} label={t(`users.hiddenModes.${m}`)} />
                          ))}
                        </Menu.RadioGroup>
                      </>
                    ) : null}
                  </Menu.Content>
                </Menu.Portal>
              </Menu.Root>
            ) : null}
          </div>
        </div>
        {extra ? (
          <div className="flex flex-wrap items-center gap-2" role="group" aria-label={t("users.activeFilters")}>
            {search.folder !== undefined ? (
              <ActiveFilter
                label={`${t("users.foldersLabel")}: ${search.folder === "none" ? t("users.foldersNone") : (folderById.get(search.folder)?.name ?? "")}`}
                onClear={() => setFilter({ folder: undefined })}
              />
            ) : null}
            {search.group !== undefined ? (
              <ActiveFilter
                label={`${t("users.groupsLabel")}: ${search.group === "none" ? t("users.groupsNone") : (groupById.get(search.group)?.name ?? "")}`}
                onClear={() => setFilter({ group: undefined })}
              />
            ) : null}
            {search.source ? <ActiveFilter label={`${t("users.sourceLabel")}: ${t(`users.sources.${search.source}`)}`} onClear={() => setFilter({ source: undefined })} /> : null}
            {search.hidden ? <ActiveFilter label={t(`users.hiddenModes.${search.hidden}`)} onClear={() => setFilter({ hidden: undefined })} /> : null}
            <button type="button" className="link-btn px-2 text-[13px]" onClick={resetFilters}>
              {t("users.resetFilter")}
            </button>
          </div>
        ) : null}
      </div>
      <section className="card glass reveal overflow-hidden !p-2 md:!pb-0" style={{ "--i": 1 } as React.CSSProperties} aria-label={t("users.listLabel")} aria-busy={users.head.isPlaceholderData}>
        <QueryBoundary query={users.head} pending={<TableSkeleton />} title={t("users.loadFailed")}>
          {(data) => {
            return data.users_total === 0 ? (
              <EmptyState title={t("users.emptyTitle")} text={t("users.emptyText")}>
                <Button variant="primary" onClick={() => void navigate({ search: (s) => ({ ...s, create: true }) })}>
                  <Plus size={18} aria-hidden /> {t("dashboard.newUser")}
                </Button>
              </EmptyState>
            ) : items.length === 0 ? (
              <EmptyState search title={emptyText(search, data.users_total, data.hidden_total).title} text={emptyText(search, data.users_total, data.hidden_total).text}>
                {search.hidden === undefined && data.hidden_total > 0 ? <Button onClick={() => setFilter({ hidden: "show" })}>{t("users.showHidden", { n: data.hidden_total })}</Button> : null}
                <Button onClick={resetFilters}>{t("users.resetFilter")}</Button>
              </EmptyState>
            ) : (
              <>
                {narrow ? (
                  <UserCards rows={rows} lookups={{ tariffById, folderById, groupById }} onOpen={openUser} />
                ) : (
                  <>
                    {/* Everyone on the page ticked, and the filter holds more: the way to all of them. */}
                    {selection.matching || (selection.allSelected && data.total > items.length) ? (
                      <p className="flex flex-wrap items-center gap-x-2 gap-y-1 border-b border-[var(--hairline)] px-3 py-2 text-[13px]" role="status">
                        {selection.matching ? (
                          <>
                            <span>{t("users.allMatchingChosen", { n: data.total })}</span>
                            <button type="button" className="link-btn" onClick={clear}>
                              {t("users.clearSelection")}
                            </button>
                          </>
                        ) : (
                          <>
                            <span>{t("users.pageChosen", { n: items.length })}</span>
                            <button type="button" className="link-btn" onClick={selection.chooseMatching}>
                              {t("users.chooseAllMatching", { n: data.total })}
                            </button>
                          </>
                        )}
                      </p>
                    ) : null}
                    <UsersTable rows={rows} lookups={{ tariffById, folderById, groupById }} choice={selection} binding={binding} onOpen={openUser} />
                  </>
                )}
                {/* The rows loaded and not drawn yet come as this gets near the screen. */}
                {rows.length < items.length ? <div ref={drawn.endRef} aria-hidden /> : null}
                <div className="flex flex-wrap items-center justify-between gap-3 border-t border-[var(--hairline)] p-3 text-[13px] text-[var(--ink-500)]">
                  <span className="inline-flex flex-wrap items-center gap-3">
                    {t("users.shown", { n: num(items.length), total: num(data.total) })}
                    {users.hasNextPage ? (
                      <Button size="sm" loading={users.isFetchingNextPage} onClick={users.fetchNextPage}>
                        {t("payments.more")}
                      </Button>
                    ) : null}
                    {users.nextPageError ? (
                      <span className="text-[var(--berry-600)]" role="alert">
                        {errorText(users.nextPageError)}
                      </span>
                    ) : null}
                  </span>
                  <span className="max-md:hidden">{t("users.keyboardHint")}</span>
                </div>
              </>
            );
          }}
        </QueryBoundary>
      </section>

      <BulkBar chosen={selection.chosen} matching={selection.matching && first ? { filter: bulkFilter(search), total: first.total } : undefined} clear={clear} folders={folderList} groups={groupList} />
      <FoldersDrawer open={managing} onOpenChange={setManaging} />
      <GroupsDrawer open={grouping} onOpenChange={setGrouping} />
      <LifecycleDrawer open={rules} onOpenChange={setRules} />
      {creator.record ? (
        <CreateUserDrawer
          key={creator.key}
          open={creator.open}
          onClose={() => void navigate({ search: (s) => ({ ...s, create: undefined }) })}
          onClosed={creator.onClosed}
          onCreated={(id) => void navigate({ search: (s) => ({ ...s, create: undefined, user: id }) })}
        />
      ) : null}
      <UserDrawer id={search.user} onClose={() => openUser(undefined)} />
    </>
  );
}

type BulkAction = "extend" | "reset" | "disable" | "enable" | "delete" | "hide" | "unhide" | "move" | "group";

/** Where move and group put the users: a folder, a group of their own; none takes them out. */
type MoveTo = { folder_id?: number; group_id?: number };

/** What the bulk preview found for an action the admin is asked to confirm, and the body the
 * confirmation sends: the ids or the filter previewed, by filter with the preview's digest as
 * expect, so the action reaches the very users counted or nobody. */
type Asked = { action: BulkAction; body: Schemas["BulkInputBody"]; byFilter: boolean; plan: Schemas["BulkPreviewOutputBody"] };

/** Everyone the list's filter matches, as the list counted them. */
type Matching = { filter: Schemas["BulkFilter"]; total: number };

function BulkBar({ chosen, matching, clear, folders, groups }: { chosen: User[]; matching?: Matching; clear: () => void; folders: Folder[]; groups: Group[] }) {
  const toast = useToast();
  const bulk = useUserMutation(userActions.bulk, "users");
  // What changes a subscription is shown before it is done: the server says how many it
  // changes and who the first of them are, and the admin confirms. Where a user is listed
  // (hide, move) changes nothing of the subscription and is undone with one click: at once,
  // for the rows ticked. By filter everything is counted and confirmed first: the admin sees
  // the number, not the users.
  const preview = useMutation({ mutationFn: userActions.bulkPreview });
  const [asked, setAsked] = useState<Asked | null>(null);
  const n = matching ? matching.total : chosen.length;
  const target = matching ? { filter: matching.filter } : { ids: chosen.map((u) => u.id) };
  const busy = bulk.isPending || preview.isPending;
  const running = (action: BulkAction) => (bulk.isPending && bulk.variables?.action === action) || (preview.isPending && preview.variables?.action === action);
  // Hiding is one button that does what the chosen need: bring them back when all of them
  // are hidden (by filter: the list shows only the hidden), hide them otherwise.
  const unhide = matching ? matching.filter.hidden === "only" : n > 0 && chosen.every((u) => u.hidden);
  const hideAction: Asked["action"] = unhide ? "unhide" : "hide";
  // Access is one button the same way: turn the chosen back on when all of them are off (by
  // filter: the list shows only the disabled), turn them off otherwise. Both are confirmed.
  const enable = matching ? matching.filter.state === "disabled" : n > 0 && chosen.every((u) => u.state === "disabled");
  const powerAction: Asked["action"] = enable ? "enable" : "disable";
  const run = (action: Asked["action"], body: Schemas["BulkInputBody"]) =>
    bulk.mutate(
      body,
      {
        onSuccess: (r) => {
          toast.ok(t(`users.bulkDone.${action}`, { n: r.affected }));
          clear();
          setAsked(null);
        },
        onError: (e) => {
          toast.error(errorText(e));
          // The users confirmed may be others by now (filter_changed): counted again on the next ask.
          if (body.filter) setAsked(null);
        },
      },
    );
  const ask = (action: Asked["action"], extra?: MoveTo) => {
    const body = { ...target, action, ...extra };
    preview.mutate(body, {
      onSuccess: (plan) => setAsked({ action, body: body.filter ? { ...body, expect: plan.digest } : body, byFilter: !!body.filter, plan }),
      onError: (e) => toast.error(errorText(e)),
    });
  };
  const now = (action: Asked["action"], extra?: MoveTo) => (matching ? ask(action, extra) : run(action, { ...target, action, ...extra }));
  // The confirmation has nothing to confirm once the selection is gone.
  useEffect(() => {
    if (n === 0) setAsked(null);
  }, [n]);
  return (
    <>
      <FloatingBar open={n > 0} className="bulk-bar" label={t("users.bulkLabel")}>
        <span className="num mr-2 font-semibold whitespace-nowrap">{matching ? t("users.allMatching", { n }) : t("users.selected", { n })}</span>
        <Button size="sm" loading={running("extend")} disabled={busy} onClick={() => ask("extend")} title={t("users.extendPeriodHint")}>
          <CalendarPlus size={16} aria-hidden />
          <span className="max-sm:hidden">{t("users.extendPeriod")}</span>
        </Button>
        <Button size="sm" loading={running("reset")} disabled={busy} onClick={() => ask("reset")} aria-label={t("users.resetTraffic")}>
          <RotateCcw size={16} aria-hidden />
          <span className="max-sm:hidden">{t("users.resetTraffic")}</span>
        </Button>
        {folders.length > 0 ? (
          <Menu.Root>
            <Menu.Trigger asChild>
              <Button size="sm" loading={running("move")} disabled={busy} aria-label={t("users.moveMenu")}>
                <FolderInput size={16} aria-hidden />
                <span className="max-sm:hidden">{t("users.toFolder")}</span>
              </Button>
            </Menu.Trigger>
            <Menu.Portal>
              <Menu.Content className="menu glass-strong" side="top" align="center" sideOffset={8}>
                <FolderMenuItems folders={folders} onPick={(id) => now("move", id === null ? undefined : { folder_id: id })} />
              </Menu.Content>
            </Menu.Portal>
          </Menu.Root>
        ) : null}
        {groups.length > 0 ? (
          // A group decides what its clients see: the change is counted and confirmed first.
          <Menu.Root>
            <Menu.Trigger asChild>
              <Button size="sm" loading={running("group")} disabled={busy} aria-label={t("users.groupMenu")}>
                <UsersRound size={16} aria-hidden />
                <span className="max-sm:hidden">{t("users.toGroup")}</span>
              </Button>
            </Menu.Trigger>
            <Menu.Portal>
              <Menu.Content className="menu glass-strong" side="top" align="center" sideOffset={8}>
                <GroupMenuItems groups={groups} onPick={(id) => ask("group", id === null ? undefined : { group_id: id })} />
              </Menu.Content>
            </Menu.Portal>
          </Menu.Root>
        ) : null}
        <Button size="sm" loading={running(hideAction)} disabled={busy} onClick={() => now(hideAction)} aria-label={unhide ? t("users.unhide") : t("users.hide")} title={unhide ? t("users.unhideHint") : t("users.hideHint")}>
          {unhide ? <Eye size={16} aria-hidden /> : <EyeOff size={16} aria-hidden />}
          <span className="max-sm:hidden">{unhide ? t("users.unhide") : t("users.hide")}</span>
        </Button>
        <Button size="sm" variant={enable ? "glass" : "danger"} loading={running(powerAction)} disabled={busy} onClick={() => ask(powerAction)} aria-label={enable ? t("users.enable") : t("users.disable")}>
          <Power size={16} aria-hidden />
          <span className="max-sm:hidden">{enable ? t("users.enable") : t("users.disable")}</span>
        </Button>
        <Button size="sm" variant="danger" loading={running("delete")} disabled={busy} onClick={() => ask("delete")} aria-label={t("users.deleteSelected")}>
          <Trash2 size={16} aria-hidden />
        </Button>
        <button type="button" className="icon-btn" aria-label={t("users.clearSelection")} disabled={busy} onClick={clear}>
          <X size={16} />
        </button>
      </FloatingBar>
      {asked ? <BulkConfirm asked={asked} loading={bulk.isPending} onClose={() => setAsked(null)} onConfirm={() => run(asked.action, asked.body)} /> : null}
    </>
  );
}

/** What a bulk action will do, as the server worked it out, for the admin to confirm: how
 * many it changes and how many it leaves as they are, the first of those it changes, and
 * before a deletion what goes with the users. */
function BulkConfirm({ asked, loading, onClose, onConfirm }: { asked: Asked; loading: boolean; onClose: () => void; onConfirm: () => void }) {
  const { action, plan, byFilter } = asked;
  const stake = plan.at_stake;
  // Deleting everyone a filter matches is confirmed by typing how many: a number read, not a
  // button pressed by habit.
  const [typed, setTyped] = useState("");
  const typeCount = byFilter && action === "delete";
  const notes = [
    byFilter ? t("users.bulkConfirm.matching", { n: plan.found }) : "",
    plan.unchanged > 0 ? t(action === "disable" ? "users.bulkConfirm.alreadyOff" : action === "enable" ? "users.bulkConfirm.alreadyOn" : "users.bulkConfirm.unchanged", { n: plan.unchanged }) : "",
    plan.missing > 0 ? t("users.bulkConfirm.missing", { n: plan.missing }) : "",
  ].filter(Boolean);
  const warnings = stake
    ? [
        stake.active > 0 ? t("users.bulkConfirm.active", { n: stake.active }) : "",
        stake.with_balance > 0 ? t("users.bulkConfirm.withBalance", { n: stake.with_balance }) : "",
        stake.paying > 0 ? t("users.bulkConfirm.paying", { n: stake.paying }) : "",
        stake.granted > 0 ? t("users.bulkConfirm.granted", { n: stake.granted }) : "",
      ].filter(Boolean)
    : [];
  return (
    <Confirm
      open
      onOpenChange={(v) => !v && onClose()}
      title={action === "delete" ? t("users.deleteTitle", { n: plan.changed }) : t(`users.bulkConfirm.title.${action}`, { n: plan.changed })}
      text={plan.changed === 0 ? t("users.bulkConfirm.nothing") : action === "delete" ? t("users.deleteText") : t(`users.bulkConfirm.text.${action}`)}
      confirm={action === "delete" ? t("common.delete") : t(`users.bulkConfirm.confirm.${action}`)}
      danger={action === "delete" || action === "disable"}
      loading={loading}
      confirmDisabled={plan.changed === 0 || (typeCount && typed.trim() !== String(plan.found))}
      onConfirm={onConfirm}
    >
      {notes.length ? <p className="mt-2 text-xs text-[var(--ink-600)]">{notes.join(" ")}</p> : null}
      {typeCount && plan.changed > 0 ? (
        <div className="mt-3">
          <Field label={t("users.bulkConfirm.typeCount", { n: plan.found })} htmlFor="bulk-type-count">
            <input id="bulk-type-count" className="input num" inputMode="numeric" autoComplete="off" value={typed} onChange={(e) => setTyped(e.target.value)} />
          </Field>
        </div>
      ) : null}
      {warnings.length ? (
        <ul className="banner warn mt-3 flex flex-col items-start gap-1 text-[13px]" role="alert">
          {warnings.map((w) => (
            <li key={w}>{w}</li>
          ))}
        </ul>
      ) : null}
      {plan.sample.length ? (
        <ul className="row-list mt-3 max-h-[240px] overflow-y-auto rounded-2xl border border-[var(--hairline)] px-3" aria-label={t("users.bulkConfirm.sample")}>
          {plan.sample.map((s) => (
            <li key={s.user_id} className="flex items-center justify-between gap-3 py-2 text-[13px]">
              <span className="min-w-0 truncate font-medium">{s.user_name}</span>
              <span className="shrink-0 text-xs text-[var(--ink-600)]">
                {action === "extend" && s.expires_after ? (
                  <span className="num">
                    {s.expires_at ? dateShort(s.expires_at) : t("time.forever")} → {dateShort(s.expires_after)}
                  </span>
                ) : action === "reset" ? (
                  <span className="num">{t("users.bulkConfirm.used", { used: bytes(s.used) })}</span>
                ) : (
                  <StatePill state={s.state} />
                )}
              </span>
            </li>
          ))}
        </ul>
      ) : null}
      {plan.changed > plan.sample.length ? <p className="mt-2 text-xs text-[var(--ink-500)]">{t("users.bulkConfirm.more", { n: plan.changed - plan.sample.length })}</p> : null}
    </Confirm>
  );
}
