import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { CLICK_MS, pauseClicks, pauseOnReturn, type Screens } from "./addon-click-pause";

class Element_ {
  inert = false;
  isConnected = true;
  focus = vi.fn();
}
let body = new Element_();
/** What the window hears before anything on the page, by the event. */
let caught = new Map<string, (e: { stopImmediatePropagation?: () => void; persisted?: boolean }) => void>();
/** The dialogs open in the panel, in the order they are drawn. */
let dialogs: Element_[] = [];
const page = (activeElement: Element_) => vi.stubGlobal("document", { body, activeElement, querySelectorAll: () => dialogs });

/** The panel's router, as a pause sees it. */
function panel() {
  const heard = new Set<() => void>();
  const state: Screens["state"] = { status: "idle" };
  const screens: Screens = { state, subscribe: (_, fn) => (heard.add(fn), () => void heard.delete(fn)) };
  return { heard, state, screens, leave: () => pauseClicks(screens), comes: () => ((state.status = "idle"), heard.forEach((fn) => fn())) };
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("HTMLElement", Element_);
  body = new Element_();
  dialogs = [];
  page(body);
  caught = new Map();
  vi.stubGlobal("window", {
    addEventListener: (event: string, heard: () => void, capture = event === "pageshow") => void (capture && caught.set(event, heard)),
    removeEventListener: (event: string) => void caught.delete(event),
  });
});
afterEach(() => {
  vi.runAllTimers();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("the pause of clicks once the frame of an addon has gone", () => {
  it("lasts its whole time from the last leave: an earlier one does not cut it short", () => {
    const { leave } = panel();
    leave();
    vi.advanceTimersByTime(CLICK_MS - 20);
    leave();
    vi.advanceTimersByTime(CLICK_MS - 1);
    expect(body.inert).toBe(true);
    vi.advanceTimersByTime(1);
    expect(body.inert).toBe(false);
  });

  it("keeps the presses and the keys from the listeners of the whole document, which inert does not", () => {
    panel().leave();
    const stopImmediatePropagation = vi.fn();
    for (const event of ["pointerdown", "mousedown", "click", "keydown"]) caught.get(event)?.({ stopImmediatePropagation });
    expect(stopImmediatePropagation).toHaveBeenCalledTimes(4);
    vi.advanceTimersByTime(CLICK_MS);
    expect(caught.size).toBe(0);
  });

  it.each([
    ["back_forward", true],
    ["navigate", false],
    ["reload", false],
  ])("a panel loaded by %s: paused %s", (type, paused) => {
    vi.stubGlobal("performance", { getEntriesByType: () => [{ type }] });
    pauseOnReturn(panel().screens);
    expect(body.inert).toBe(paused);
  });

  it("comes with a panel the browser has kept as it was left", () => {
    vi.stubGlobal("performance", { getEntriesByType: () => [{ type: "navigate" }] });
    pauseOnReturn(panel().screens);
    caught.get("pageshow")?.({ persisted: false });
    expect(body.inert).toBe(false);
    caught.get("pageshow")?.({ persisted: true });
    expect(body.inert).toBe(true);
  });

  it("is counted from the screen that comes up during it", () => {
    const { leave, comes } = panel();
    leave();
    vi.advanceTimersByTime(CLICK_MS - 20);
    comes();
    vi.advanceTimersByTime(CLICK_MS - 1);
    expect(body.inert).toBe(true);
  });

  it("comes again with a screen that took longer to load, and leaves the panel free until then", () => {
    const { state, heard, leave, comes } = panel();
    state.status = "pending";
    leave();
    vi.advanceTimersByTime(3 * CLICK_MS);
    expect(body.inert).toBe(false);
    comes();
    expect(body.inert).toBe(true);
    vi.advanceTimersByTime(CLICK_MS);
    expect(body.inert).toBe(false);
    expect(heard.size, "screens the admin opens later pause nothing").toBe(0);
  });

  it("gives the focus back to what had it, unless that has gone or the focus is elsewhere by now", () => {
    const { leave } = panel();
    const after = (had: Element_, now: Element_) => {
      page(had);
      leave();
      page(now);
      vi.advanceTimersByTime(CLICK_MS);
      return had.focus.mock.calls.length;
    };
    const gone = new Element_();
    gone.isConnected = false;
    expect([after(new Element_(), body), after(gone, body), after(new Element_(), new Element_())]).toEqual([1, 0, 0]);
  });

  it("covers what is drawn beside #root, and gives the focus to the dialog that lies on top", () => {
    const { leave } = panel();
    const [behind, drawer, question] = [new Element_(), new Element_(), new Element_()];
    page(behind);
    leave();
    expect(body.inert, "a drawer is a child of the body").toBe(true);
    dialogs = [drawer, question];
    page(body);
    vi.advanceTimersByTime(CLICK_MS);
    expect([behind, drawer, question].map((e) => e.focus.mock.calls.length)).toEqual([0, 0, 1]);
  });
});
