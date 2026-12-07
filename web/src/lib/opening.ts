import { useCallback, useEffect, useRef, useState } from "react";

// A slow save must not close, or fill with its refusal, a drawer the admin has opened since.
// Two ways, by how the drawer is mounted:
// - mounted anew at each opening (useRecordDrawer): the save shuts it from the mutate call's own
//   onSuccess, which is dropped with the component of that opening;
// - mounted once for the page, its form refilled when it opens on another record (the protocols'
//   drawers of nodes/protocol-drawers.tsx, shared by every node card and the topology, and the
//   node's settings): the save carries the opening's number (useOpening). Mounting those anew
//   at each opening would rework their forms and saves (add, copy, edit, delete of a protocol,
//   a node's save) for the guard they already have.

/**
 * Counts the openings of a drawer: each change of what it is open on (another record, or none
 * when it shuts) is a new one. A mutation carries the number it was made at, and its answer
 * closes or fills the drawer only while that opening lasts: a slow save never closes the drawer
 * the admin has opened since, nor puts its errors in that one's form.
 */
export function useOpening(on: unknown): { readonly current: number } {
  const count = useRef(0);
  useEffect(() => {
    count.current += 1;
  }, [on]);
  return count;
}

/** A drawer's opening: what the page asks it to be open on, the record it shows, its form's key. */
export type Opening<T> = { asked: T | null; record: T | null; key: number };

/**
 * The opening after the page asks for asked: another record (or the same one again after a shut)
 * is a new key; a shut keeps the record shown while the drawer slides away.
 */
export function openingAfter<T>(o: Opening<T>, asked: T | null): Opening<T> {
  if (asked === o.asked) return o;
  return { asked, record: asked ?? o.record, key: asked === null ? o.key : o.key + 1 };
}

/** The opening once the drawer is shut: the record goes, unless it was opened again meanwhile. */
export function openingShut<T>(o: Opening<T>): Opening<T> {
  return o.asked === null && o.record !== null ? { ...o, record: null } : o;
}

/**
 * A drawer opened on one record at a time: asked is what the page opens it on (a record of a
 * list, "new", true for a form of nothing), null when it shuts. The drawer's own component is
 * keyed by `key`, a new one at every opening, so its form starts from the record it is given:
 * useState's start, not an effect that copies the record in after a frame of the last one, and
 * a field added to the form cannot be left out of such a copy. While the drawer slides shut it
 * keeps `record`; `onClosed`, given to the Drawer, lets the record go once it is shut, and the
 * form's state with it (a typed password among it).
 */
export function useRecordDrawer<T>(asked: T | null) {
  const [state, setState] = useState<Opening<T>>({ asked, record: asked, key: 0 });
  const now = openingAfter(state, asked);
  // Adjusted while rendering, React's way to derive state from props: the render is done again
  // with it before anything is shown.
  if (now !== state) setState(now);
  const onClosed = useCallback(() => setState(openingShut), []);
  return { record: now.record, open: asked !== null, key: now.key, onClosed };
}
