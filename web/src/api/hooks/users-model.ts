// The button for more of the users page's list as useUsersPages works it out: whether there are
// more rows to load, whether they are being read and why the last read of them failed.
import type { UseInfiniteQueryResult } from "@tanstack/react-query";
import { offsetAfter } from "../../lib/paging";
import type { MorePage, UsersPage } from "../user-cache";

/** The read of the pages after the first, as much of it as the button follows. */
type MoreRead = Pick<UseInfiniteQueryResult, "hasNextPage" | "isFetchingNextPage" | "isPending" | "isFetching" | "isError" | "error">;

/**
 * The button for more, from the read of the pages after the first and where they are: `wanted`
 * once asked for under this filter, `loaded` once they came, `first` the first page unless it is
 * the last filter's, `stale` where the first page ends now while they follow another end. A field
 * of `more` is read only where it decides: the query re-renders for the fields it saw read.
 */
export function nextPageOf(more: MoreRead, { wanted, loaded, first, stale }: { wanted: boolean; loaded: readonly MorePage[] | undefined; first: UsersPage | undefined; stale: string }) {
  return {
    // While the pages after the first follow another end, the last one read may end before the
    // list does now: the button stays, waits while they are read again, and reads them again
    // if that failed.
    hasNextPage: loaded ? more.hasNextPage || stale !== "" : !!first && offsetAfter(0, first) !== undefined,
    isFetchingNextPage: wanted && (more.isFetchingNextPage || (more.isPending && more.isFetching) || (stale !== "" && more.isFetching)),
    nextPageError: wanted && more.isError && !more.isFetching ? more.error : null,
  };
}
