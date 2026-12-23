import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { CLICK_MS, pauseClicks, type Screens } from "./addon-click-pause";

class Element_ {
  inert = false;
  isConnected = true;
  focus = vi.fn();
}
const body = new Element_();

/** The panel's root and its router, as a pause sees them. */
function panel() {
  const root = new Element_();
  const heard = new Set<() => void>();
  const state: Screens["state"] = { status: "idle" };
  const screens: Screens = { state, subscribe: (_, fn) => (heard.add(fn), () => void heard.delete(fn)) };
  return { root, heard, state, leave: () => pauseClicks(root as unknown as HTMLElement, screens), comes: () => ((state.status = "idle"), heard.forEach((fn) => fn())) };
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("HTMLElement", Element_);
  vi.stubGlobal("document", { body, activeElement: body });
});
afterEach(() => {
  vi.runAllTimers();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("the pause of clicks once the frame of an addon has gone", () => {
  it("lasts its whole time from the last leave: an earlier one does not cut it short", () => {
    const { root, leave } = panel();
    leave();
    vi.advanceTimersByTime(CLICK_MS - 20);
    leave();
    vi.advanceTimersByTime(CLICK_MS - 1);
    expect(root.inert).toBe(true);
    vi.advanceTimersByTime(1);
    expect(root.inert).toBe(false);
  });

  it("is counted from the screen that comes up during it", () => {
    const { root, leave, comes } = panel();
    leave();
    vi.advanceTimersByTime(CLICK_MS - 20);
    comes();
    vi.advanceTimersByTime(CLICK_MS - 1);
    expect(root.inert).toBe(true);
  });

  it("comes again with a screen that took longer to load, and leaves the panel free until then", () => {
    const { root, state, heard, leave, comes } = panel();
    state.status = "pending";
    leave();
    vi.advanceTimersByTime(3 * CLICK_MS);
    expect(root.inert).toBe(false);
    comes();
    expect(root.inert).toBe(true);
    vi.advanceTimersByTime(CLICK_MS);
    expect(root.inert).toBe(false);
    expect(heard.size, "screens the admin opens later pause nothing").toBe(0);
  });

  it("gives the focus back to what had it, unless that has gone or the focus is elsewhere by now", () => {
    const { leave } = panel();
    const after = (had: Element_, now: Element_) => {
      vi.stubGlobal("document", { body, activeElement: had });
      leave();
      vi.stubGlobal("document", { body, activeElement: now });
      vi.advanceTimersByTime(CLICK_MS);
      return had.focus.mock.calls.length;
    };
    const gone = new Element_();
    gone.isConnected = false;
    expect([after(new Element_(), body), after(gone, body), after(new Element_(), new Element_())]).toEqual([1, 0, 0]);
  });
});
