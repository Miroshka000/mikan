import { useNavigate, useSearch, type UseNavigateResult } from "@tanstack/react-router";
import { CalendarClock, FolderCog, Plus, Search, UsersRound } from "lucide-react";
import { useCallback, useEffect, useMemo, useState } from "react";
import type { Tariff } from "../../api/client";
import { useFolders, useGroups, useOverview, useSettings, useTariffs, useUsersPages } from "../../api/hooks";
import { QueryBoundary } from "../../components/query";
import { Button, PageHeader } from "../../components/ui";
import { t } from "../../i18n";
import { useMediaQuery } from "../../lib/media";
import { useRecordDrawer } from "../../lib/opening";
import { pagedItems } from "../../lib/paging";
import { useUrlSearchText } from "../../lib/url-search";
import type { UsersSearch } from "../search";
import { LifecycleDrawer } from "./lifecycle";
import { CreateUserDrawer } from "./user-create/drawer";
import { UserDrawer } from "./user-drawer";
import { FoldersDrawer, type Folder } from "./user-folders";
import { GroupsDrawer } from "./groups/drawer";
import { BulkBar } from "./users/bulk";
import { ActiveFilters, FiltersMenu, SortMenu, StateChips } from "./users/filters";
import { EmptyList, ListFooter, MatchingNote } from "./users/list";
import { currentSort, nextSortPatch, usersSubtitle } from "./users/model";
import { bulkFilter, filterKeyOf, useUsersSelection } from "./users/selection";
import { TableSkeleton, UserCards, UsersTable } from "./users/table";
import type { Group } from "./groups/model";

export function UsersPage() {
  const page = useUsersPage();
  const { search, navigate, first, selection, setManaging, setGrouping, setRules, creator } = page;
  return (
    <>
      <PageHeader
        title={t("nav.users")}
        sub={usersSubtitle(page.overview.data, first?.hidden_total ?? 0)}
        actions={<UsersActions onRules={() => setRules(true)} onFolders={() => setManaging(true)} onGroups={() => setGrouping(true)} onCreate={() => void navigate({ search: (s) => ({ ...s, create: true, user: undefined }) })} />}
      />
      <UsersFilterBar page={page} />
      <UsersList page={page} />

      <BulkBar chosen={selection.chosen} matching={selection.matching && first ? { filter: bulkFilter(search), total: first.total } : undefined} clear={selection.clear} folders={page.folderList} groups={page.groupList} />
      <FoldersDrawer open={page.managing} onOpenChange={setManaging} />
      <GroupsDrawer open={page.grouping} onOpenChange={setGrouping} />
      <LifecycleDrawer open={page.rules} onOpenChange={setRules} />
      {creator.record ? (
        <CreateUserDrawer
          key={creator.key}
          open={creator.open}
          onClose={() => void navigate({ search: (s) => ({ ...s, create: undefined }) })}
          onClosed={creator.onClosed}
          onCreated={(id) => void navigate({ search: (s) => ({ ...s, create: undefined, user: id }) })}
        />
      ) : null}
      <UserDrawer id={search.user} onClose={() => page.openUser(undefined)} />
    </>
  );
}

/** The page's state: its address and the list it asks for, the names the rows are shown with, what is chosen, and which drawers are open. */
function useUsersPage() {
  const search = useSearch({ from: "/_app/users" });
  const navigate = useNavigate({ from: "/users" });
  const creator = useRecordDrawer(search.create || null);
  // What is typed reaches the URL after a pause; another search in the URL (Back, a link)
  // replaces it.
  const { text: q, setText: setQ, clear: clearQ } = useUrlSearchText(search.q, (next) => void navigate({ search: (s) => ({ ...s, q: next }), replace: true }));
  // The list hides the hidden unless asked: the API's own default shows everyone.
  const users = useUsersPages({ state: search.state, q: search.q, folder: search.folder, group: search.group, source: search.source, hidden: search.hidden ?? "hide", sort: search.sort, order: search.order });
  // The counts of the whole filter come with the first page.
  const first = users.head.data;
  const tariffs = useTariffs();
  const folders = useFolders();
  const groups = useGroups();
  const overview = useOverview({ poll: false });
  const [managing, setManaging] = useState(false);
  const [grouping, setGrouping] = useState(false);
  const [rules, setRules] = useState(false);
  const narrow = useMediaQuery("(max-width: 767px)");
  // With binding a place is a bound device, else an address online (see the drawer). Read
  // once here: a row of its own would be one more subscriber to the settings per user.
  const binding = !!useSettings().data?.device_binding;

  useDropGoneFilters(search, folders.data, groups.data, navigate);

  const { folderList, groupList, lookups } = useLookups(tariffs.data, folders.data, groups.data);
  const items = useMemo(() => pagedItems(users.pages ?? []), [users.pages]);
  const selection = useUsersSelection(filterKeyOf(search), items);
  const openUser = useCallback((id?: number) => void navigate({ search: (s) => ({ ...s, user: id, create: undefined }) }), [navigate]);
  return { search, navigate, creator, q, users, first, overview, managing, setManaging, grouping, setGrouping, rules, setRules, narrow, binding, folderList, groupList, lookups, items, selection, openUser, ...filterActions(selection, navigate, setQ, clearQ) };
}

type UsersPageState = ReturnType<typeof useUsersPage>;

/** The tariffs, folders and groups by id, for the rows and the filters to name them, and the folders and groups as lists. */
function useLookups(tariffs: Tariff[] | undefined, folders: Folder[] | undefined, groups: Group[] | undefined) {
  const tariffById = useMemo(() => new Map((tariffs ?? []).map((tr) => [tr.id, tr])), [tariffs]);
  const folderList = useMemo(() => folders ?? [], [folders]);
  const folderById = useMemo(() => new Map(folderList.map((f) => [f.id, f])), [folderList]);
  const groupList = useMemo(() => groups ?? [], [groups]);
  const groupById = useMemo(() => new Map(groupList.map((g) => [g.id, g])), [groupList]);
  return { folderList, groupList, lookups: { tariffById, folderById, groupById } };
}

/** What changes the filter: a filter set, a search typed, all of them reset. */
function filterActions(selection: ReturnType<typeof useUsersSelection>, navigate: UseNavigateResult<"/users">, setQ: (text: string) => void, clearQ: () => void) {
  // A filter changes what the list holds: what was ticked may be gone from it.
  const setFilter = (patch: Partial<UsersSearch>) => {
    selection.clear();
    void navigate({ search: (s) => ({ ...s, ...patch }) });
  };
  // Another search is another set of users: the choice of everyone matching ends with it.
  const typeQ = (text: string) => {
    selection.endMatching();
    setQ(text);
  };
  const resetFilters = () => {
    clearQ();
    selection.clear();
    void navigate({ search: { state: "all", q: "" } });
  };
  return { setFilter, typeQ, resetFilters };
}

/** The bar over the list: the states with their counts, the search, the menu of the other filters and the filters in use. */
function UsersFilterBar({ page }: { page: UsersPageState }) {
  const { search, first, setFilter } = page;
  return (
    <div className="reveal flex flex-col gap-3">
      <div className="flex flex-col items-stretch justify-between gap-3 lg:flex-row lg:items-center">
        <StateChips state={search.state} counts={first?.counts} setFilter={setFilter} />
        <div className="flex items-center gap-2">
          <label className="search-field">
            <Search size={16} aria-hidden />
            <input type="search" placeholder={t("users.searchPlaceholder")} value={page.q} onChange={(e) => page.typeQ(e.target.value)} aria-label={t("users.searchLabel")} />
          </label>
          <SortMenu search={search} setFilter={setFilter} />
          <FiltersMenu search={search} first={first} folders={page.folderList} groups={page.groupList} setFilter={setFilter} />
        </div>
      </div>
      <ActiveFilters search={search} lookups={page.lookups} setFilter={setFilter} reset={page.resetFilters} />
    </div>
  );
}

/** The users the filter finds: a table, or cards on a narrow screen, with the footer that loads more; or why there are none. */
function UsersList({ page }: { page: UsersPageState }) {
  const { users, items, lookups, selection, openUser, navigate } = page;
  return (
    <section className="card glass reveal overflow-hidden !p-2 md:!pb-0" style={{ "--i": 1 } as React.CSSProperties} aria-label={t("users.listLabel")} aria-busy={users.head.isPlaceholderData}>
      <QueryBoundary query={users.head} pending={<TableSkeleton />} title={t("users.loadFailed")}>
        {(data) =>
          data.users_total === 0 || items.length === 0 ? (
            <EmptyList search={page.search} page={data} onCreate={() => void navigate({ search: (s) => ({ ...s, create: true }) })} setFilter={page.setFilter} reset={page.resetFilters} />
          ) : (
            <>
              {page.narrow ? (
                <UserCards rows={items} lookups={lookups} onOpen={openUser} />
              ) : (
                <>
                  <MatchingNote selection={selection} shown={items.length} total={data.total} />
                  <UsersTable
                    rows={items}
                    lookups={lookups}
                    choice={selection}
                    binding={page.binding}
                    {...currentSort(page.search)}
                    onSort={(col) => page.setFilter(nextSortPatch(page.search, col))}
                    onOpen={openUser}
                  />
                </>
              )}
              <ListFooter users={users} shown={items.length} total={data.total} />
            </>
          )
        }
      </QueryBoundary>
    </section>
  );
}

function useDropGoneFilters(search: UsersSearch, folders: Folder[] | undefined, groups: Group[] | undefined, navigate: UseNavigateResult<"/users">) {
  // A folder that is gone (deleted here, or elsewhere) is no filter any more: a link to it
  // would show an empty list that nothing explains.
  useEffect(() => {
    if (typeof search.folder === "number" && folders && !folders.some((f) => f.id === search.folder)) {
      void navigate({ search: (s) => ({ ...s, folder: undefined }), replace: true });
    }
  }, [folders, search.folder, navigate]);
  // A group that is gone is no filter either.
  useEffect(() => {
    if (typeof search.group === "number" && groups && !groups.some((g) => g.id === search.group)) {
      void navigate({ search: (s) => ({ ...s, group: undefined }), replace: true });
    }
  }, [groups, search.group, navigate]);
}

/** The header's buttons: the rules of the subscriptions' lifecycle, the folders, the groups and a new user. */
function UsersActions({ onRules, onFolders, onGroups, onCreate }: { onRules: () => void; onFolders: () => void; onGroups: () => void; onCreate: () => void }) {
  return (
    <>
      <Button onClick={onRules} aria-label={t("lifecycle.open")}>
        <CalendarClock size={18} aria-hidden />
        <span className="max-[760px]:hidden">{t("lifecycle.open")}</span>
      </Button>
      <Button onClick={onFolders} aria-label={t("users.manageFolders")}>
        <FolderCog size={18} aria-hidden />
        <span className="max-[760px]:hidden">{t("users.manageFolders")}</span>
      </Button>
      <Button onClick={onGroups} aria-label={t("users.manageGroups")}>
        <UsersRound size={18} aria-hidden />
        <span className="max-[760px]:hidden">{t("users.manageGroups")}</span>
      </Button>
      <Button variant="primary" onClick={onCreate}>
        <Plus size={18} aria-hidden />
        <span className="max-[760px]:hidden">{t("dashboard.newUser")}</span>
      </Button>
    </>
  );
}
