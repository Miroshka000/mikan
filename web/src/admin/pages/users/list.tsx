// What the users page's list shows besides its rows: why it is empty, the choice of everyone the
// filter matches, and how many rows are shown with the button for more.
import { Plus } from "lucide-react";
import { errorText, type Schemas } from "../../../api/client";
import type { UsersPages } from "../../../api/hooks";
import { Button, EmptyState } from "../../../components/ui";
import { t } from "../../../i18n";
import { num } from "../../../lib/format";
import type { UsersSearch } from "../../search";
import { emptyText } from "./model";

/**
 * An empty list: a panel without users yet, with the way to the first one, or nobody the filter
 * matches, with what emptied the list, the hidden to show when they are left out, and the reset.
 */
export function EmptyList({
  search,
  page,
  onCreate,
  setFilter,
  reset,
}: {
  search: UsersSearch;
  page: Pick<Schemas["ListUsersOutputBody"], "users_total" | "hidden_total">;
  onCreate: () => void;
  setFilter: (patch: Partial<UsersSearch>) => void;
  reset: () => void;
}) {
  if (page.users_total === 0) {
    return (
      <EmptyState title={t("users.emptyTitle")} text={t("users.emptyText")}>
        <Button variant="primary" onClick={onCreate}>
          <Plus size={18} aria-hidden /> {t("dashboard.newUser")}
        </Button>
      </EmptyState>
    );
  }
  const empty = emptyText(search, page.users_total, page.hidden_total);
  return (
    <EmptyState search title={empty.title} text={empty.text}>
      {search.hidden === undefined && page.hidden_total > 0 ? <Button onClick={() => setFilter({ hidden: "show" })}>{t("users.showHidden", { n: page.hidden_total })}</Button> : null}
      <Button onClick={reset}>{t("users.resetFilter")}</Button>
    </EmptyState>
  );
}

/** The choice of everyone the filter matches, `total` of them, over the `shown` rows: the way to it, and back. */
export function MatchingNote({ selection, shown, total }: { selection: { matching: boolean; allSelected: boolean; clear: () => void; chooseMatching: () => void }; shown: number; total: number }) {
  // Everyone on the page ticked, and the filter holds more: the way to all of them.
  if (!(selection.matching || (selection.allSelected && total > shown))) return null;
  return (
    <p className="flex flex-wrap items-center gap-x-2 gap-y-1 border-b border-[var(--hairline)] px-3 py-2 text-[13px]" role="status">
      {selection.matching ? (
        <>
          <span>{t("users.allMatchingChosen", { n: total })}</span>
          <button type="button" className="link-btn" onClick={selection.clear}>
            {t("users.clearSelection")}
          </button>
        </>
      ) : (
        <>
          <span>{t("users.pageChosen", { n: shown })}</span>
          <button type="button" className="link-btn" onClick={selection.chooseMatching}>
            {t("users.chooseAllMatching", { n: total })}
          </button>
        </>
      )}
    </p>
  );
}

/** Under the rows: how many of the `total` are `shown`, the button for more, why it failed, and the keys. */
export function ListFooter({ users, shown, total }: { users: Pick<UsersPages, "hasNextPage" | "isFetchingNextPage" | "fetchNextPage" | "nextPageError">; shown: number; total: number }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-3 border-t border-[var(--hairline)] p-3 text-[13px] text-[var(--ink-500)]">
      <span className="inline-flex flex-wrap items-center gap-3">
        {t("users.shown", { n: num(shown), total: num(total) })}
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
  );
}
