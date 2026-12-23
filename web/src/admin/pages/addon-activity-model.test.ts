import { describe, expect, it } from "vitest";
import { ApiError } from "../../api/client";
import { t } from "../../i18n";
import { daysOf, failureText, hostsInOrder, hostText, isIdle, limitAsksPassword, limitRefusalOf, messageText, operationText, readLimit, readTitle, type EgressLimit } from "./addon-activity-model";

/** An hour of the reader's own clock, as the panel sends it. */
const at = (day: number, hour: number) => new Date(2026, 11, day, hour).toISOString();
const hour = (day: number, h: number, more: Partial<Parameters<typeof daysOf>[0][number]> = {}) => ({ hour: at(day, h), objects: 0, refused: 0, messages: 0, bytes: 0, ...more });
const host = (name: string, more: Partial<Parameters<typeof hostsInOrder>[0][number]> = {}) => ({ host: name, port: 443, conns: 0, failed: 0, failures: [], up: 0, down: 0, with_secret: 0, ...more });

describe("the days", () => {
  it("are none of a period with nothing in it", () => {
    expect(daysOf([])).toEqual([]);
    expect(daysOf([hour(20, 3)])).toEqual([]);
  });

  it("are the hours of the reader's clock put together, the latest first", () => {
    const days = daysOf([hour(20, 0, { objects: 5, bytes: 10 }), hour(20, 23, { objects: 2, refused: 1 }), hour(21, 0, { messages: 4 })]);
    expect(days).toEqual([
      { date: "2026-12-21", at: at(21, 0), objects: 0, refused: 0, messages: 4, bytes: 0 },
      { date: "2026-12-20", at: at(20, 23), objects: 7, refused: 1, messages: 0, bytes: 10 },
    ]);
  });
});

it("an addon did nothing only when no card has anything of it", () => {
  const nothing = { hours: [hour(20, 3)], changes: { items: [], next: 0 }, reads: [], refusals: [], messages: [], hosts: [] };
  expect(isIdle(nothing)).toBe(true);
  for (const something of [
    { hours: [hour(20, 3, { bytes: 1 })] },
    { changes: { items: [{ id: 1, at: at(20, 3), admin_id: null, action: "user.extend", target_type: "user", target_id: "1", ip: "", details: null }], next: 0 } },
    { reads: [{ scope: "users:read", calls: 1, objects: 1 }] },
    { refusals: [{ code: "scope_denied", operation: "list-nodes", calls: 1 }] },
    { messages: [{ kind: "edited", n: 1 }] },
    { hosts: [host("evil.dev", { failed: 900 })] },
  ]) {
    expect(isIdle({ ...nothing, ...something })).toBe(false);
  }
});

describe("the hosts", () => {
  it("go by traffic, then by refusals, then by name", () => {
    const hosts = [host("b.dev"), host("evil.dev", { failed: 9 }), host("small.dev", { up: 1 }), host("a.dev"), host("api.dev", { up: 5, down: 50 })];
    expect(hostsInOrder(hosts).map((h) => h.host)).toEqual(["api.dev", "small.dev", "evil.dev", "a.dev", "b.dev"]);
  });

  it("are named with a port of their own", () => {
    expect([hostText({ host: "api.dev", port: 443 }), hostText({ host: "api.dev", port: 8443 }), hostText({ host: "*.dev", port: 0 })]).toEqual(["api.dev", "api.dev:8443", "*.dev"]);
    expect(hostText({ host: "other", port: 0 })).toBe(t("addonActivity.hosts.other"));
  });
});

it("what is no permission and no one operation has words of its own", () => {
  expect([readTitle("payment.provider"), operationText("other")]).toEqual([t("addonActivity.people.payments"), t("addonActivity.refusals.other")]);
  expect(operationText("list-nodes")).toBe("list-nodes");
});

it("a code of a later panel stands as it is", () => {
  expect(readTitle("moon:read")).toBe("moon:read");
  expect([failureText("quantum"), messageText("pinned")]).toEqual(["quantum", "pinned"]);
  expect(messageText("refused:403")).toBe(t("addonActivity.messages.refused", { code: "403" }));
});

describe("the limit", () => {
  const limit = (more: Partial<EgressLimit> = {}): EgressLimit => ({ mib_per_day: 256, tier_mib_per_day: 256, used_bytes: 0, requires_reauth: true, ...more });

  it("is a whole number up to the tier's", () => {
    expect([readLimit("0", limit()), readLimit(" 256 ", limit())]).toEqual([{ mib: 0 }, { mib: 256 }]);
    for (const text of ["", "257", "-1", "1.5", "1e2"]) expect(readLimit(text, limit())).toHaveProperty("error");
  });

  it("asks the password for more than was left of critical permissions", () => {
    const left = limit({ mib_per_day: 10, lowered_to: 10 });
    expect([limitAsksPassword(left, 11), limitAsksPassword(left, null)]).toEqual([true, true]);
    expect([limitAsksPassword(left, 10), limitAsksPassword(limit(), 5), limitAsksPassword({ ...left, requires_reauth: false }, null)]).toEqual([false, false, false]);
  });

  it("tells a refusal at its field", () => {
    const refused = new ApiError(422, { detail: "validation", errors: [{ location: "body.mib_per_day", message: "egress_above_tier", value: 256 }] });
    expect(limitRefusalOf(refused).limit).toContain("256");
    expect(limitRefusalOf(new ApiError(409, { detail: "permissions_changed" })).loose).toBe(t("addonActivity.limit.changed"));
  });
});
