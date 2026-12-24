// Display preferences stored per browser: timezone, clock (24h/12h), date format, and
// whether the Dashboard header shows a live clock. Kept free of admin-only i18n keys because
// lib/format.ts (used by the subscription page too) reads from here.
import { createStorageStore } from "./storage-store";

export type ClockFormat = "24h" | "12h";
export type DateFormat = "locale" | "dmy" | "ymd" | "mdy";

export const CLOCK_FORMATS: readonly ClockFormat[] = ["24h", "12h"];
export const DATE_FORMATS: readonly DateFormat[] = ["locale", "dmy", "ymd", "mdy"];

export type DisplayPrefs = {
  /** IANA timezone name (e.g. "Europe/Moscow", "UTC"), or "" for the browser's own zone. */
  timeZone: string;
  clockFormat: ClockFormat;
  dateFormat: DateFormat;
  showClock: boolean;
};

export const DEFAULT_DISPLAY_PREFS: DisplayPrefs = {
  timeZone: "",
  clockFormat: "24h",
  dateFormat: "locale",
  showClock: true,
};

const FALLBACK_TIMEZONES = [
  "UTC",
  "Europe/Moscow",
  "Europe/Kaliningrad",
  "Europe/Samara",
  "Asia/Yekaterinburg",
  "Asia/Novosibirsk",
  "Asia/Vladivostok",
  "Europe/Kyiv",
  "Europe/Minsk",
  "Asia/Almaty",
  "Asia/Tashkent",
  "Asia/Tbilisi",
  "Asia/Yerevan",
  "Europe/Berlin",
  "Europe/Amsterdam",
  "Europe/Helsinki",
  "Europe/London",
  "America/New_York",
  "America/Los_Angeles",
  "Asia/Tokyo",
];

function validTimeZone(tz: unknown): string {
  if (typeof tz !== "string" || !tz.trim()) return "";
  try {
    new Intl.DateTimeFormat("en-US", { timeZone: tz });
    return tz;
  } catch {
    return "";
  }
}

export function normalizeDisplayPrefs(raw: unknown): DisplayPrefs {
  if (!raw || typeof raw !== "object") return { ...DEFAULT_DISPLAY_PREFS };
  const r = raw as Partial<Record<keyof DisplayPrefs, unknown>>;
  return {
    timeZone: validTimeZone(r.timeZone),
    clockFormat: CLOCK_FORMATS.includes(r.clockFormat as ClockFormat) ? (r.clockFormat as ClockFormat) : "24h",
    dateFormat: DATE_FORMATS.includes(r.dateFormat as DateFormat) ? (r.dateFormat as DateFormat) : "locale",
    showClock: typeof r.showClock === "boolean" ? r.showClock : true,
  };
}

const store = createStorageStore("mikan.display.v1", DEFAULT_DISPLAY_PREFS, normalizeDisplayPrefs);

export const getDisplayPrefs = store.get;
export const setDisplayPrefs = (patch: Partial<DisplayPrefs>) => store.set({ ...store.get(), ...patch });
export const resetDisplayPrefs = store.reset;
export const useDisplayPrefs = store.use;
export const reloadDisplayPrefsForTest = store.reloadForTest;

/** Browser-supported IANA time zones (with a compact fallback for older engines). */
export function availableTimeZones(): string[] {
  try {
    const intl = Intl as typeof Intl & { supportedValuesOf?: (key: string) => string[] };
    const zones = intl.supportedValuesOf?.("timeZone");
    if (zones?.length) return zones.includes("UTC") ? zones : ["UTC", ...zones];
  } catch {
    // fall through to curated list
  }
  return FALLBACK_TIMEZONES;
}
