import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Schemas } from "../../api/client";
import { t } from "../../i18n";
import { memPercent, serverSub } from "./dashboard-model";

// The fields the card reads; the rest of a node's view does not matter to it.
const node = (edit: Partial<Schemas["NodeView"]> = {}, system: Partial<Schemas["System"]> = {}) =>
  ({ ok: true, core: "Xray 26.3.27", system: { mem_used: 512, mem_total: 2048, ...system }, ...edit }) as Schemas["NodeView"];

describe("serverSub", () => {
  // How long the core runs is counted to now.
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-05-17T12:00:00Z"));
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("names the core and how long it runs while the node answers", () => {
    expect(serverSub(node({ started_at: "2026-05-15T09:30:00Z" }))).toBe(`Xray 26.3.27 · ${t("dashboard.uptime", { uptime: t("time.uptimeDays", { d: 2, h: 2 }) })}`);
  });
  it("names the core alone while its start is not known", () => {
    expect(serverSub(node())).toBe("Xray 26.3.27");
    expect(serverSub(node({ started_at: "" }))).toBe("Xray 26.3.27");
  });
  it("says what the card shows while the node does not answer or is not read yet", () => {
    expect(serverSub(node({ ok: false, started_at: "2026-05-15T09:30:00Z" }))).toBe(t("dashboard.nodeState"));
    expect(serverSub(undefined)).toBe(t("dashboard.nodeState"));
  });
});

describe("memPercent", () => {
  it("is the share of the memory in use", () => {
    expect(memPercent(node())).toBe(25);
    expect(memPercent(node({}, { mem_used: 1, mem_total: 3 }))).toBeCloseTo(100 / 3);
  });
  it("is 0 while the node or its memory is not known", () => {
    expect(memPercent(undefined)).toBe(0);
    expect(memPercent(node({}, { mem_used: 512, mem_total: 0 }))).toBe(0);
  });
  it("reads the memory whether or not the node answers", () => {
    expect(memPercent(node({ ok: false }))).toBe(25);
  });
});
