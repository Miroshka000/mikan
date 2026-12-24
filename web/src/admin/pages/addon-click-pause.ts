// The panel takes no clicks for a moment once the frame of an addon's page has gone. A page may ask
// for a double click and leave at the first one: the second would land on the screen that came in its
// place, at a spot of the page's choice. The panel's own navigate is not the only way out: in Firefox
// and WebKit a frame's history.back() takes the whole tab back, and to the panel that is the browser's
// own button. So what counts is that the frame is gone, not who took it down.
import { useRouter } from "@tanstack/react-router";
import { useLayoutEffect } from "react";

/** What comes up under the pointer takes no click for so long. */
export const CLICK_MS = 500;

/** What a pause needs of the router: word of a screen that has come up, and whether one is still to come. */
export type Screens = { subscribe: (event: "onRendered", heard: () => void) => () => void; state: { status: "pending" | "idle" } };

/** Pauses the panel when the frame this component shows goes, in the same paint. */
export function useClickPause() {
  const router = useRouter();
  useLayoutEffect(() => () => pauseClicks(router), [router]);
}

/**
 * What begins a click or a key. inert keeps them from the elements, but the document still hears
 * them, and there an open drawer listens: it takes a press on the inert panel for one beside it, and closes.
 */
const PRESSES = ["pointerdown", "mousedown", "touchstart", "click", "keydown"] as const;
const swallow = (press: Event) => press.stopImmediatePropagation();

/**
 * Pauses the panel as the browser's way back brings it up anew or as it was left: a page of an addon
 * that was loaded by itself, by a reload or a bookmark, has the panel of before behind it, and a
 * frame that goes back there leaves nobody who has seen it go. Called once, before the first screen.
 */
export function pauseOnReturn(screens: Screens) {
  const [load] = performance.getEntriesByType("navigation");
  if (load && (load as PerformanceNavigationTiming).type === "back_forward") pauseClicks(screens);
  window.addEventListener("pageshow", (e) => {
    if (e.persisted) pauseClicks(screens);
  });
}

let timer: ReturnType<typeof setTimeout> | undefined;
let unwatch: (() => void) | undefined;
/** What had the focus: an inert panel loses it, and an admin who left by the keyboard needs it back. */
let focused: Element | null = null;

/**
 * Takes no clicks and no typing on the panel for CLICK_MS, counted anew from each call and from each
 * screen that comes up meanwhile. While a screen is only loading the panel is free again, and pauses
 * as it comes. The whole body pauses, not #root alone: drawers and dialogs are drawn beside it, and
 * the address the frame went back to may open one.
 */
export function pauseClicks(screens: Screens) {
  const panel = document.body;
  if (!panel.inert) focused = document.activeElement;
  panel.inert = true;
  for (const press of PRESSES) window.addEventListener(press, swallow, true);
  unwatch ??= screens.subscribe("onRendered", () => pauseClicks(screens));
  clearTimeout(timer);
  timer = setTimeout(() => {
    panel.inert = false;
    for (const press of PRESSES) window.removeEventListener(press, swallow, true);
    if (document.activeElement === panel) giveFocusBack();
    if (screens.state.status === "pending") return;
    unwatch?.();
    unwatch = undefined;
  }, CLICK_MS);
}

/**
 * A dialog that is open by now takes the focus itself, not its first field: what is still being
 * typed for the page that has gone must not land in a form of the panel.
 */
function giveFocusBack() {
  const dialog = [...document.querySelectorAll<HTMLElement>('[role="dialog"][data-state="open"]')].at(-1);
  if (dialog) dialog.focus({ preventScroll: true });
  else if (focused instanceof HTMLElement && focused.isConnected) focused.focus({ preventScroll: true });
}
