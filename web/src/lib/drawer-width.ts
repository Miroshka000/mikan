/*
 * A wide drawer the admin drags wider by its left edge (the client's card, #374), kept in this
 * browser by the drawer's name: from its own width to the window less the drawer's margins. A
 * window made narrower since takes the width back; the drawer's own width is no width kept.
 */

/** The wide drawer's own width (styles/app.css: .drawer.wide). */
export const DRAWER_WIDE = 560;
/** The room the drawer leaves on both sides together. */
const MARGINS = 32;
/** What an arrow key on the edge moves it by. */
const STEP = 40;
const PREFIX = "mikan.drawer.";

/** The widest the drawer may be in a window this wide. */
export function widest(viewport: number): number {
  return Math.max(DRAWER_WIDE, Math.floor(viewport - MARGINS));
}

/** A width within the window, in whole pixels. */
export function clampWidth(w: number, viewport: number): number {
  return Math.round(Math.min(Math.max(w, DRAWER_WIDE), widest(viewport)));
}

/**
 * A key pressed on the edge, as on any splitter: the arrows move the edge a step (left widens,
 * the edge being on the drawer's left), Home and End to the narrowest and the widest; null for
 * any other key, which the edge leaves alone.
 */
export function keyWidth(key: string, w: number, viewport: number): number | null {
  switch (key) {
    case "ArrowLeft":
      return clampWidth(w + STEP, viewport);
    case "ArrowRight":
      return clampWidth(w - STEP, viewport);
    case "Home":
      return DRAWER_WIDE;
    case "End":
      return widest(viewport);
    default:
      return null;
  }
}

/** The width kept for this drawer; null: its own. */
export function readWidth(name: string): number | null {
  try {
    const w = Number(localStorage.getItem(PREFIX + name));
    return Number.isFinite(w) && w > DRAWER_WIDE ? Math.round(w) : null;
  } catch {
    return null;
  }
}

/** Keeps the width, or (null or the drawer's own) forgets it. */
export function keepWidth(name: string, w: number | null) {
  try {
    if (w === null || w <= DRAWER_WIDE) localStorage.removeItem(PREFIX + name);
    else localStorage.setItem(PREFIX + name, String(Math.round(w)));
  } catch {
    // private mode: this width for this visit only
  }
}
