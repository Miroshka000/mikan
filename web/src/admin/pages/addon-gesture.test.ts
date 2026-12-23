import { describe, expect, it } from "vitest";
import { ACTIVATION_MS, watchGestures } from "./addon-gesture";

/** The panel's window with a clock and the browser's word of a click lately made. */
function panel() {
  const window = new EventTarget();
  const browser: { lately: boolean | undefined; at: number } = { lately: false, at: 1_000 };
  const gestures = watchGestures(window, () => browser.lately, () => browser.at);
  return { window, browser, gestures };
}

describe("whose the last click was", () => {
  it("is nobody's while the browser knows of none", () => {
    const { browser, gestures } = panel();
    expect(gestures.now()).toBe("none");
    browser.at += 10 * ACTIVATION_MS;
    expect(gestures.now()).toBe("none");
  });

  it("is not sure at first: the page was opened by a click in the panel", () => {
    const { browser, gestures } = panel();
    browser.lately = true;
    expect(gestures.now()).toBe("unsure");
    browser.at += ACTIVATION_MS;
    expect(gestures.now()).toBe("unsure");
    browser.at += 1;
    expect(gestures.now()).toBe("frame");
  });

  it("is not sure after any press in the panel, whatever takes the event there", () => {
    const { window, browser, gestures } = panel();
    window.addEventListener("pointerdown", (e) => e.stopImmediatePropagation());
    browser.lately = true;
    for (const press of ["pointerdown", "pointerup", "mousedown", "touchend", "keydown"]) {
      browser.at += 2 * ACTIVATION_MS;
      expect(gestures.now(), press).toBe("frame");
      window.dispatchEvent(new Event(press));
      expect(gestures.now(), press).toBe("unsure");
    }
  });

  it("is never sure in a browser that says nothing of clicks", () => {
    const { browser, gestures } = panel();
    browser.lately = undefined;
    browser.at += 10 * ACTIVATION_MS;
    expect(gestures.now()).toBe("unsure");
  });

  it("is no longer watched once the page is gone", () => {
    const { window, browser, gestures } = panel();
    gestures.stop();
    browser.lately = true;
    browser.at += 2 * ACTIVATION_MS;
    window.dispatchEvent(new Event("keydown"));
    expect(gestures.now()).toBe("frame");
  });
});
