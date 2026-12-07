// The question before an action on one item (a delete, an archive, a revoke), apart from its
// dialog: what the action's mutation does once the panel answers. useConfirmAction (overlay.tsx)
// puts it behind its dialog.
import type { QueryClient, QueryKey, UseMutationOptions } from "@tanstack/react-query";
import { errorText } from "../api/client";

/** What the action does and what follows it. */
export type ConfirmDone<T, R> = {
  mutationFn: (item: T) => Promise<R>;
  /** The lists the action changes: read again once the panel answered, a refusal too. */
  invalidate?: readonly QueryKey[];
  /** What is said once it is done; none: the list that changes says it. */
  okText?: (item: T) => string;
  /** What else follows once it is done, with the panel's answer: the cache set, a secret shown. */
  onDone?: (item: T, answer: R) => void;
};

/**
 * The action's mutation. Done, it says so and shuts the question it answered, not one asked
 * since (setAsked takes an updater of the item asked about); refused, it says why and the
 * question stays for another try or Cancel. The lists it changes are read again either way: a
 * refusal may be of a row deleted elsewhere (404), or an answer lost on its way back of an
 * action the panel did.
 */
export function confirmActionOptions<T, R>(
  qc: QueryClient,
  toast: { ok: (text: string) => void; error: (text: string) => void },
  setAsked: (update: (asked: T | null) => T | null) => void,
  { mutationFn, invalidate = [], okText, onDone }: ConfirmDone<T, R>,
): UseMutationOptions<R, Error, T> {
  return {
    mutationFn,
    onSuccess: (answer, done) => {
      onDone?.(done, answer);
      if (okText) toast.ok(okText(done));
      setAsked((asked) => (asked === done ? null : asked));
    },
    onError: (e) => toast.error(errorText(e)),
    onSettled: () => {
      for (const key of invalidate) void qc.invalidateQueries({ queryKey: key });
    },
  };
}
