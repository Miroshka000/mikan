import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { DEFAULT_DISPLAY_PREFS, getDisplayPrefs, normalizeDisplayPrefs, reloadDisplayPrefsForTest, resetDisplayPrefs, setDisplayPrefs } from "./display-prefs";

describe("display preferences", () => {
  beforeEach(() => {
    resetDisplayPrefs();
  });
  afterEach(() => {
    resetDisplayPrefs();
  });

  it("defaults to browser zone, 24h clock, locale date and visible clock", () => {
    expect(getDisplayPrefs()).toEqual(DEFAULT_DISPLAY_PREFS);
  });

  it("normalizes invalid values safely", () => {
    expect(normalizeDisplayPrefs(null)).toEqual(DEFAULT_DISPLAY_PREFS);
    expect(
      normalizeDisplayPrefs({
        timeZone: "Not/A_Zone",
        clockFormat: "99h",
        dateFormat: "bogus",
        showClock: "yes",
      }),
    ).toEqual(DEFAULT_DISPLAY_PREFS);
  });

  it("persists valid changes across cache reloads", () => {
    setDisplayPrefs({ timeZone: "UTC", clockFormat: "12h", dateFormat: "ymd", showClock: false });
    reloadDisplayPrefsForTest();
    expect(getDisplayPrefs()).toEqual({
      timeZone: "UTC",
      clockFormat: "12h",
      dateFormat: "ymd",
      showClock: false,
    });
  });
});
