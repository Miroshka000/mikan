// How a list of the panel moves a row a place up or down with its arrow buttons: the new order,
// and the focus that follows the row.

/** list with the item at i moved by step. */
export function moved<T>(list: readonly T[], i: number, step: -1 | 1): T[] {
  const next = [...list];
  const [item] = next.splice(i, 1);
  next.splice(i + step, 0, item!);
  return next;
}

/**
 * list with the items ids names put in that order, in the places these items hold in it; the
 * others stay where they are (the custom fields keep the users' and the nodes' in one list and
 * order one kind at a time). An id of no item and a repeated one are left out. The input is not
 * changed.
 */
export function withOrder<T extends { id: number }>(list: readonly T[], ids: readonly number[]): T[] {
  const byId = new Map(list.map((x) => [x.id, x]));
  const order = [...new Set(ids)].filter((id) => byId.has(id));
  const moving = new Set(order);
  let next = 0;
  return list.map((x) => (moving.has(x.id) ? byId.get(order[next++]!)! : x));
}

/**
 * The focus after a row moved by step: the button pressed may be gone at the list's end, so the
 * other one of the pair, up and down by their ids, takes it.
 */
export function focusMoved(step: -1 | 1, up: string, down: string) {
  const [pressed, other] = step < 0 ? [up, down] : [down, up];
  const focus = () => {
    const want = document.getElementById(pressed) as HTMLButtonElement | null;
    const target = want && !want.disabled ? want : document.getElementById(other);
    if (target && document.activeElement !== target) target.focus();
  };
  // A list drawn from the query cache moves its rows after react-query's notice (a timeout), which
  // may come after the first frame and take the focus with the row it moves: the next frame puts
  // it back.
  window.requestAnimationFrame(() => {
    focus();
    window.requestAnimationFrame(focus);
  });
}
