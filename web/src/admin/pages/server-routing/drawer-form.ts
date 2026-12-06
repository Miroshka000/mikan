// The form of a drawer of the routing: its fields and the server's refusals by field, started
// over each time the drawer opens on something (a new one, or a saved one by its id). A save
// that refreshes the record meanwhile leaves the fields as typed.
import { useState } from "react";

/** What a drawer is open for: null while it is closed, "new", or a saved record's id. */
export type Opened = string | null;

/** What an editing state of «nothing», «a new one» or a saved record is open for. */
export const openedOf = (editing: { id: number } | "new" | null): Opened => (editing === null ? null : editing === "new" ? "new" : String(editing.id));

/** The form starts over from init when the drawer opens (state adjusted while rendering, React's way to derive it from props). */
export function useDrawerForm<T>(opened: Opened, init: () => T) {
  const [form, setForm] = useState(init);
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [was, setWas] = useState(opened);
  if (opened !== was) {
    setWas(opened);
    if (opened !== null) {
      setForm(init());
      setErrors({});
    }
  }
  return { form, setForm, errors, setErrors };
}
