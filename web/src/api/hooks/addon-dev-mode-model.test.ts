import { describe, expect, it } from "vitest";
import { devModeUntil } from "./addon-dev-mode-model";

const NOW = Date.parse("2026-12-22T12:00:00Z");

describe("the developer mode's end", () => {
  it.each([
    { name: "a running mode", me: { addons_v3: true, addon_dev_mode_until: "2026-12-29T12:00:00Z" }, want: "2026-12-29T12:00:00Z" },
    { name: "its last second", me: { addons_v3: true, addon_dev_mode_until: "2026-12-22T12:00:01Z" }, want: "2026-12-22T12:00:01Z" },
    { name: "a term just over", me: { addons_v3: true, addon_dev_mode_until: "2026-12-22T12:00:00Z" }, want: null },
    { name: "a mode that is off", me: { addons_v3: true }, want: null },
    { name: "a panel without the addons v3", me: { addons_v3: false, addon_dev_mode_until: "2026-12-29T12:00:00Z" }, want: null },
    { name: "an admin not read yet", me: undefined, want: null },
  ])("of $name", ({ me, want }) => {
    expect(devModeUntil(me, NOW)).toBe(want);
  });
});
