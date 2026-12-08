// What a bulk action on the users page reaches: the rows ticked, or everyone the list's filter
// matches. Another filter is another set of users, so the choice ends with it.
import { useCallback, useMemo, useState } from "react";
import type { Schemas, User } from "../../../api/client";
import type { UsersSearch } from "../../search";

/** The list's filter in the URL as a bulk action by filter takes it: what the list asks for
 * (the page leaves the hidden out unless asked), the defaults written out. */
export function bulkFilter(s: UsersSearch): Schemas["BulkFilter"] {
  return {
    state: s.state,
    q: s.q || undefined,
    folder: s.folder === undefined ? "all" : String(s.folder),
    group: s.group === undefined ? "all" : String(s.group),
    source: s.source ?? "all",
    hidden: s.hidden ?? "hide",
  };
}

/** The filter a choice is made under, as one key: the choice ends when it changes. */
export const filterKeyOf = (s: UsersSearch) => JSON.stringify(bulkFilter(s));

/** The rows ticked and whether everyone the filter matches is chosen instead, under the filter `of`. */
export type Selection = { of: string; ids: ReadonlySet<number>; matching: boolean };

/** The choice under the filter `of`: the same while the filter is, nothing chosen once it changes. */
export function selectionFor(s: Selection, of: string): Selection {
  return s.of === of ? s : { of, ids: new Set(), matching: false };
}

/**
 * The choice of the users page under its filter `of` (filterKeyOf), however that changes (a
 * chip, the search, Back, a link). Everyone matching, rather than the rows ticked: the bulk
 * action sends the filter and the server takes its users by it, loaded here or not; once
 * chosen it stays until a row, the filter or the search changes, the list's refresh or another
 * page loaded leave it. `items` are the rows loaded: what is ticked counts only while it is
 * among them (a row that left the list drops out of the choice with it).
 */
export function useUsersSelection(of: string, items: readonly User[]) {
  const [state, setState] = useState<Selection>({ of, ids: new Set(), matching: false });
  const now = selectionFor(state, of);
  // Adjusted while rendering, React's way to derive state from props: no frame keeps the last
  // filter's choice.
  if (now !== state) setState(now);
  const chosen = useMemo(() => items.filter((u) => now.ids.has(u.id)), [items, now.ids]);
  const toggle = useCallback(
    (id: number) =>
      setState((s) => {
        const ids = new Set(s.ids);
        if (!ids.delete(id)) ids.add(id);
        return { ...s, ids, matching: false };
      }),
    [],
  );
  const clear = useCallback(() => setState((s) => ({ ...s, ids: new Set(), matching: false })), []);
  return {
    selected: now.ids,
    matching: now.matching,
    chosen,
    allSelected: items.length > 0 && chosen.length === items.length,
    toggle,
    clear,
    selectAll: () => setState((s) => ({ ...s, ids: new Set(items.map((u) => u.id)) })),
    chooseMatching: () => setState((s) => ({ ...s, matching: true })),
    /** Another search is another set of users: the choice of everyone matching ends as it is typed. */
    endMatching: () => setState((s) => ({ ...s, matching: false })),
  };
}
