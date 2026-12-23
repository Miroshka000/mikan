// Lists that come a page at a time ("show more"): by an offset, or by a cursor of the last row.

/** The offset of a list's next page, or none once every row is loaded. */
export const nextOffset = <P extends { total: number; items: unknown[] }>(last: P, pages: P[]) => {
  const n = pages.reduce((sum, p) => sum + p.items.length, 0);
  return n < last.total ? n : undefined;
};

/** The offset of the page after one asked at `offset`, or none once the list ends with it (or it came empty). */
export const offsetAfter = (offset: number, page: { total: number; items: unknown[] }) => {
  const next = offset + page.items.length;
  return page.items.length > 0 && next < page.total ? next : undefined;
};

/** The rows of the pages loaded so far, each once: an offset moves when rows come meanwhile. */
export function pagedItems<T extends { id: number }>(pages: { items: T[] }[]): T[] {
  return [...new Map(pages.flatMap((p) => p.items).map((x) => [x.id, x])).values()];
}

/** Whether nothing is missing between the newest page and one loaded before it, both the latest first. */
export function meets(newest: { items: { id: number }[] }, before: { items: { id: number }[] }): boolean {
  const last = newest.items.at(-1);
  const first = before.items[0];
  return !last || !first || last.id <= first.id;
}
