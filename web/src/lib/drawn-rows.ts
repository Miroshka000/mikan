import { useEffect, useState } from "react";

/** The rows drawn at first, and added each time the end of those drawn comes near the screen. */
const BATCH = 100;
/** How near: the next batch is drawn before its place scrolls into sight. */
const AHEAD = "1200px 0px";

/**
 * How many rows of a long list are drawn. A list loaded page after page («Показать ещё»)
 * held thousands of rows, all of them drawn and laid out together (a table is one layout) at
 * every change of one of them; now the rows are drawn a batch at a time as the admin scrolls
 * down to them. Rows of a table cannot skip their rendering by content-visibility (it does
 * not apply to table rows), so they are not drawn until they are near. `list` names the list
 * (its filter): another one starts again from the first batch. `endRef` goes on an element
 * after the rows: near the screen, it draws the next batch.
 */
export function useDrawnRows(total: number, list: string) {
  const [drawn, setDrawn] = useState({ list, n: BATCH });
  if (drawn.list !== list) setDrawn({ list, n: BATCH });
  const n = drawn.list === list ? drawn.n : BATCH;
  const [end, endRef] = useState<HTMLElement | null>(null);
  useEffect(() => {
    if (!end || n >= total) return;
    const io = new IntersectionObserver((seen) => {
      if (seen.some((e) => e.isIntersecting)) setDrawn((d) => ({ ...d, n: d.n + BATCH }));
    }, { rootMargin: AHEAD });
    io.observe(end);
    return () => io.disconnect();
  }, [end, n, total]);
  return { shown: Math.min(n, total), endRef };
}
