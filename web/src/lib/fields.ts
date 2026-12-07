import { ApiError, errorText } from "../api/client";

/**
 * The API's field errors of a failed mutation (`{ public_host: "…" }`), empty when it did
 * not fail or failed for a reason that is not about a field (a network error, a 500).
 * Replaces `save.error instanceof ApiError ? save.error.fields : {}` at every form.
 */
export function fieldErrors(error: unknown): Record<string, string> {
  return error instanceof ApiError ? error.fields : {};
}

/**
 * The onError of a form's mutation. A refusal that names fields is shown under them: `show`
 * takes them when the form keeps them in state (a form that reads them off the mutation with
 * fieldErrors passes none); anything else is a toast. Tells whether the error named fields.
 * A field the form has no place for is said by looseErrors over the form.
 */
export function onFormError(e: unknown, toast: { error: (text: string) => void }, show?: (fields: Record<string, string>) => void): boolean {
  const fields = fieldErrors(e);
  if (Object.keys(fields).length === 0) {
    toast.error(errorText(e));
    return false;
  }
  show?.(fields);
  return true;
}

/**
 * The API's field errors keyed as a form keys its fields: an entry's index dropped ("tags[2]" is
 * tags, "own_ports[1]" own_ports), the first error of a field kept. A form that shows errors[key]
 * under its fields takes them so: an entry's refusal shows under its list.
 */
export function formErrors(fields: Record<string, string>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(fields)) out[k.replace(/\[\d+\]/g, "")] ??= v;
  return out;
}

/** A refusal's field is the path or one of its entries: "match.domains[2]" is under "match.domains", "billing.pay_date" under "billing". */
export const under = (key: string, path: string): boolean => key === path || key.startsWith(`${path}[`) || key.startsWith(`${path}.`);

/** The API's word on a field of the body (ApiError.fields), its own or one of its entries'. */
export function errorAt(errors: Readonly<Record<string, string>>, path: string): string | undefined {
  const key = Object.keys(errors).find((k) => under(k, path));
  return key === undefined ? undefined : errors[key];
}

/**
 * The refusals no field of a form shows, given the paths its fields show (and the entries under
 * them): the form says them over its fields (components/refusals), so none is lost.
 */
export function looseErrors(errors: Readonly<Record<string, string>>, paths: readonly string[]): string[] {
  return Object.entries(errors).flatMap(([k, v]) => (paths.some((p) => under(k, p)) ? [] : [v]));
}

/** The errors without those of keys, for a setter: a refusal of a field goes once the field changes. */
export const withoutErrors =
  (...keys: string[]) =>
  (errors: Readonly<Record<string, string>>): Record<string, string> =>
    Object.fromEntries(Object.entries(errors).filter(([k]) => !keys.includes(k)));
