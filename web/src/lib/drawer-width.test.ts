import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { clampWidth, DRAWER_WIDE, keepWidth, keyWidth, readWidth, widest } from "./drawer-width";

describe("a wide drawer dragged wider", () => {
  it("stays between its own width and the window less its margins", () => {
    expect(clampWidth(300, 1440)).toBe(DRAWER_WIDE);
    expect(clampWidth(800.4, 1440)).toBe(800);
    expect(clampWidth(5000, 1440)).toBe(1408);
    // A window narrower than the drawer: the drawer's own width, the CSS fits it to the window.
    expect(widest(400)).toBe(DRAWER_WIDE);
    expect(clampWidth(900, 400)).toBe(DRAWER_WIDE);
  });

  it("moves by the keys of a splitter on its left edge", () => {
    expect(keyWidth("ArrowLeft", 600, 1440)).toBe(640);
    expect(keyWidth("ArrowRight", 600, 1440)).toBe(DRAWER_WIDE);
    expect(keyWidth("ArrowLeft", 1400, 1440)).toBe(1408);
    expect(keyWidth("Home", 900, 1440)).toBe(DRAWER_WIDE);
    expect(keyWidth("End", 600, 1440)).toBe(1408);
    expect(keyWidth("Enter", 600, 1440)).toBeNull();
  });
});

describe("the width kept in this browser", () => {
  beforeEach(() => {
    const entries = new Map<string, string>();
    vi.stubGlobal("localStorage", {
      getItem: (key: string) => entries.get(key) ?? null,
      setItem: (key: string, value: string) => entries.set(key, value),
      removeItem: (key: string) => entries.delete(key),
    });
  });
  afterEach(() => vi.unstubAllGlobals());

  it("is the drawer's own, by its name, until the admin leaves another", () => {
    expect(readWidth("user")).toBeNull();
    keepWidth("user", 820.6);
    expect(readWidth("user")).toBe(821);
    expect(readWidth("node")).toBeNull();
    keepWidth("user", DRAWER_WIDE);
    expect(readWidth("user")).toBeNull();
  });

  it("ignores what is not a width", () => {
    localStorage.setItem("mikan.drawer.user", "wide");
    expect(readWidth("user")).toBeNull();
    localStorage.setItem("mikan.drawer.user", "100");
    expect(readWidth("user")).toBeNull();
  });

  it("does without storage", () => {
    vi.stubGlobal("localStorage", {
      getItem: () => {
        throw new Error("denied");
      },
      setItem: () => {
        throw new Error("denied");
      },
      removeItem: () => {
        throw new Error("denied");
      },
    });
    expect(readWidth("user")).toBeNull();
    expect(() => keepWidth("user", 900)).not.toThrow();
  });
});
