// What the editor of a template of text starts with, and what it makes of its fields as they
// are typed: whether they hold a change and whether they can be saved.
import { coreName, firstOfCore, type Core, type Saved, type View } from "./model";
import type { TextStart } from "./text-editor";

/** The fields of a template of text: its text, its name and whether it is its core's default. */
export type TextFields = { body: string; name: string; def: boolean };

/**
 * The fields the editor starts with, and a reset goes back to: those of start, else of the
 * saved template; a new template is named after its core and is the default of a core that
 * has none.
 */
export function textStart(v: View, core: Core, saved?: Saved, start?: TextStart): TextFields {
  return {
    body: start?.text ?? saved?.body ?? "",
    name: start?.name ?? saved?.name ?? coreName(core),
    def: start?.def ?? (saved ? saved.default : firstOfCore(v, core)),
  };
}

/** Whether fields differ from first; asText is a change on its own, and the text of a hidden template is not compared. */
export function textChanged(fields: TextFields, first: TextFields, asText: boolean, hidden: boolean): boolean {
  return asText || fields.name !== first.name || fields.def !== first.def || (!hidden && fields.body !== first.body);
}

/** Whether the save is off: a saved template with nothing changed (dirty), no name, or no text where the text is shown. */
export function saveDisabled(fields: TextFields, saved: boolean, dirty: boolean, hidden: boolean): boolean {
  return (saved && !dirty) || !fields.name.trim() || (!hidden && !fields.body.trim());
}
