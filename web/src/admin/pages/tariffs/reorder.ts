// The order of the tariffs as the order panel keeps it: a draft of ids over the list the panel has.
import { sameOrder } from "../server-order/model";
import { moved } from "../settings/sub-page/reorder";

/** The tariffs' ids in the order buyers see them: by sort, then by id. The input is not changed. */
export function tariffOrder(tariffs: readonly { id: number; sort: number }[]): number[] {
  return [...tariffs].sort((a, b) => a.sort - b.sort || a.id - b.id).map((tr) => tr.id);
}

/** What can be saved now: the draft's ids still in current, in the draft's order, then the ids of current the draft lacks, in current's order; null → a copy of current. No repeats. */
export function orderIds(draft: readonly number[] | null, current: readonly number[]): number[] {
  const have = new Set(current);
  // A Set keeps an id where it came first: the draft's place, or current's for one the draft lacks.
  return [...new Set([...(draft ?? []).filter((id) => have.has(id)), ...current])];
}

/** ids with the one at index i moved by step (-1 up, +1 down); past either end, an unchanged copy. The input is not changed. */
export function moveId(ids: readonly number[], i: number, step: -1 | 1): number[] {
  const to = i + step;
  if (i < 0 || i >= ids.length || to < 0 || to >= ids.length) return [...ids];
  return moved(ids, i, step);
}

/** The order differs from the saved one: another length or any place. */
export function orderChanged(ids: readonly number[], saved: readonly number[]): boolean {
  return !sameOrder(ids, saved);
}

/** An order to keep as a draft over the saved one: none when it is the saved order itself. */
export function draftOrder(next: number[], saved: readonly number[]): number[] | null {
  return sameOrder(next, saved) ? null : next;
}
