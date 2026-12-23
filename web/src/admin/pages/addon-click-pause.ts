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

/** Pauses the clicks on the panel when the frame this component shows goes, in the same paint. */
export function useClickPause() {
  const router = useRouter();
  useLayoutEffect(
    () => () => {
      const panel = document.getElementById("root");
      if (panel) pauseClicks(panel, router);
    },
    [router],
  );
}

let timer: ReturnType<typeof setTimeout> | undefined;
let unwatch: (() => void) | undefined;
/** What had the focus: an inert panel loses it, and an admin who left by the keyboard needs it back. */
let focused: Element | null = null;

/**
 * Takes no clicks on the panel for CLICK_MS, counted anew from each call and from each screen that
 * comes up meanwhile. While a screen is only loading the panel is free again, and pauses as it comes.
 */
export function pauseClicks(panel: HTMLElement, screens: Screens) {
  if (!panel.inert) focused = document.activeElement;
  panel.inert = true;
  unwatch ??= screens.subscribe("onRendered", () => pauseClicks(panel, screens));
  clearTimeout(timer);
  timer = setTimeout(() => {
    panel.inert = false;
    if (document.activeElement === document.body && focused instanceof HTMLElement && focused.isConnected) focused.focus({ preventScroll: true });
    if (screens.state.status === "pending") return;
    unwatch?.();
    unwatch = undefined;
  }, CLICK_MS);
}
