import { describe, expect, it } from "vitest";
import { DASHBOARD_CARDS, DEFAULT_DASHBOARD_LAYOUT, isDefaultLayout, normalizeDashboardLayout } from "./dashboard-layout";

describe("dashboard layout", () => {
  it("normalizes duplicates, unknown ids, and missing cards", () => {
    expect(normalizeDashboardLayout({ order: ["top", "unknown", "top", "kpis"], hidden: ["server", "server", "bad"] })).toEqual({
      order: ["top", "kpis", "traffic", "server", "attention", "node_traffic"],
      hidden: ["server"],
    });
  });

  it("recognizes the default layout", () => {
    expect(isDefaultLayout(DEFAULT_DASHBOARD_LAYOUT)).toBe(true);
    expect(isDefaultLayout({ order: [...DASHBOARD_CARDS], hidden: ["top"] })).toBe(false);
    expect(isDefaultLayout({ order: ["traffic", "kpis", "server", "attention", "top", "node_traffic"], hidden: [] })).toBe(false);
  });
});
