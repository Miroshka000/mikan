// Whose click a page of an addon acts on. A click in a frame counts for the window around it too,
// and there the browser says only that one was lately (navigator.userActivation), not where. What the
// panel sees itself are the presses in its own window: a frame's never reach it. So a click is the
// frame's once the panel's last one is too old to be meant.
import type { Gesture } from "./addon-bridge-model";

/** The longest a browser takes a click for lately made: 5 seconds in Chromium and in Firefox, less in WebKit. */
export const ACTIVATION_MS = 5000;

/** The events a browser counts as the user's (HTML, activation triggering input events). */
const PRESSES = ["pointerdown", "pointerup", "mousedown", "touchend", "keydown"] as const;

/**
 * Watches the presses in the panel's window from now on; the one that opened the page was in it
 * too. lately is the browser's word, undefined from one that gives none: then nobody can be sure.
 */
export function watchGestures(panel: EventTarget, lately: () => boolean | undefined, now: () => number): { now: () => Gesture; stop: () => void } {
  let own = now();
  const note = () => void (own = now());
  // On the way down, before anything on the page may stop the event.
  for (const press of PRESSES) panel.addEventListener(press, note, { capture: true, passive: true });
  const last = (): Gesture => {
    const clicked = lately();
    if (clicked === undefined) return "unsure";
    if (!clicked) return "none";
    return now() - own > ACTIVATION_MS ? "frame" : "unsure";
  };
  return {
    now: last,
    stop: () => PRESSES.forEach((press) => panel.removeEventListener(press, note, { capture: true })),
  };
}
