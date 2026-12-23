import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { DEFAULT_DISPLAY_PREFS, getDisplayPrefs, normalizeDisplayPrefs, reloadDisplayPrefsForTest, resetDisplayPrefs, setDisplayPrefs } from "./display-prefs";
import { fromInputDateTime, inputDateTime } from "./format";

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

  it("converts datetime-local values using the selected timezone", () => {
    setDisplayPrefs({ timeZone: "Europe/Moscow" }); // UTC+3
    expect(inputDateTime("2026-12-31T12:30:00.000Z")).toBe("2026-12-31T15:30");
    expect(fromInputDateTime("2026-12-31T15:30")).toBe("2026-12-31T12:30:00.000Z");

    setDisplayPrefs({ timeZone: "America/New_York" }); // EST (UTC-5) in winter, EDT (UTC-4) in summer
    expect(inputDateTime("2026-07-15T16:00:00.000Z")).toBe("2026-07-15T12:00");
    expect(fromInputDateTime("2026-07-15T12:00")).toBe("2026-07-15T16:00:00.000Z");
    expect(fromInputDateTime("2026-01-15T12:00")).toBe("2026-01-15T17:00:00.000Z");
  });
});
