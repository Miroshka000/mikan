// The order of a list saved at each move of its arrows.
import { useMutation, useQueryClient, type QueryClient, type QueryKey, type UseMutationOptions } from "@tanstack/react-query";
import { withOrder } from "../../lib/reorder";

/** A list's order saved at each move: keys, the lists that show it, the one moved first; ids, the order a save sends; onError, says why a save was refused. */
export type OrderSave<TArgs> = { keys: readonly [QueryKey, ...QueryKey[]]; save: (args: TArgs) => Promise<unknown>; ids: (args: TArgs) => readonly number[]; onError: (e: unknown) => void };

/**
 * The order of a list saved at each move of its arrows (PUT …/order): the cache shows a move at
 * once, so the arrows never wait and keep the focus; the saves go one after another in the order
 * they were made, and the lists are read again after the last one, a refused one too (the
 * panel's order is the one to show then).
 */
export function orderMutationOptions<TArgs>(qc: QueryClient, { keys, save, ids, onError }: OrderSave<TArgs>): UseMutationOptions<unknown, Error, TArgs> {
  const [list] = keys;
  const mutationKey = ["order", ...list];
  return {
    mutationKey,
    scope: { id: mutationKey.join("/") },
    mutationFn: save,
    onMutate: async (args) => {
      // A read under way would put the order before the move back over it.
      await qc.cancelQueries({ queryKey: list });
      qc.setQueryData<{ id: number }[]>(list, (cur) => cur && withOrder(cur, ids(args)));
    },
    onError,
    onSettled: () => {
      // The saves still to come carry the order shown: a read now would show one already left.
      if (qc.isMutating({ mutationKey }) > 1) return;
      for (const key of keys) void qc.invalidateQueries({ queryKey: key });
    },
  };
}

export function useOrderMutation<TArgs>(o: OrderSave<TArgs>) {
  return useMutation(orderMutationOptions(useQueryClient(), o));
}
