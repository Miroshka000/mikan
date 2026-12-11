import { describe, expect, it } from "vitest";
import { t } from "../i18n";
import { dateShort, period, time } from "../lib/format";
import { deviceRules, devicesNote, pause, unbindAfterText, type DeviceRules } from "./devices-model";
import type { Device } from "./types";

const device = (id: number): Device => ({ id, name: "", os: "Android", os_version: "15", model: "Pixel 9", app: "happ", shared: false, created_at: "2026-12-01T10:00:00Z", last_seen: "2026-12-10T10:00:00Z" });
const now = Date.parse("2026-12-11T12:00:00Z");

describe("pause", () => {
  it("says whole days in days", () => {
    expect(pause(24)).toBe(t("sub.periodDays", { n: 1 }));
    expect(pause(72)).toBe(t("sub.periodDays", { n: 3 }));
    expect(pause(24)).not.toBe(t("sub.pauseHours", { n: 24 }));
  });

  it("says the rest in hours", () => {
    expect(pause(12)).toBe(t("sub.pauseHours", { n: 12 }));
    expect(pause(36)).toBe(t("sub.pauseHours", { n: 36 }));
  });
});

describe("unbindAfterText", () => {
  it("names the day and then the time of the moment", () => {
    const at = new Date(2026, 11, 21, 14, 5).toISOString();
    expect(unbindAfterText(at)).toBe(t("sub.unbindAfter", { date: dateShort(at), time: time(at) }));
    expect(unbindAfterText(at)).toMatch(/ 14:05$/);
  });
});

describe("deviceRules", () => {
  const two = { device_limit: 2, devices: [device(1), device(2)] };

  it("reads the rules the panel left out as none: no wait, no pause after an unbind, the subscriber unbinds", () => {
    expect(deviceRules(two, now)).toStrictEqual({ online: false, full: true, wait: "", returnHours: 0, off: false });
  });

  it("calls the places full once the bound devices reach the limit", () => {
    expect(deviceRules({ ...two, devices: [device(1), device(2), device(3)] }, now).full).toBe(true);
    expect(deviceRules({ ...two, device_mode: "bound" }, now).full).toBe(true);
    expect(deviceRules({ ...two, devices: [device(1)] }, now).full).toBe(false);
    expect(deviceRules({ device_limit: 1 }, now).full).toBe(false);
  });

  it("has no places to run out of without a limit or when the limit counts the devices online", () => {
    expect(deviceRules({ ...two, device_limit: 0 }, now)).toMatchObject({ online: false, full: false });
    expect(deviceRules({ ...two, device_mode: "online" }, now)).toMatchObject({ online: true, full: false });
  });

  it("waits for the next unbind only while its moment is ahead of now", () => {
    expect(deviceRules({ ...two, unbind_after: "2026-12-11T12:00:01Z" }, now).wait).toBe("2026-12-11T12:00:01Z");
    expect(deviceRules({ ...two, unbind_after: "2026-12-11T12:00:00Z" }, now).wait).toBe("");
    expect(deviceRules({ ...two, unbind_after: "2026-12-11T11:00:00Z" }, now).wait).toBe("");
  });

  it("does not wait for a moment that is empty or not a date", () => {
    expect(deviceRules({ ...two, unbind_after: "" }, now).wait).toBe("");
    expect(deviceRules({ ...two, unbind_after: "soon" }, now).wait).toBe("");
  });

  it("takes the pause of an unbound device and the admin's hold on unbinding as the panel sent them", () => {
    expect(deviceRules({ ...two, return_hours: 48, unbind_off: false }, now)).toMatchObject({ returnHours: 48, off: false });
    expect(deviceRules({ ...two, return_hours: -1, unbind_off: true }, now)).toMatchObject({ returnHours: -1, off: true });
  });
});

describe("devicesNote", () => {
  const rules: DeviceRules = { online: false, full: false, wait: "", returnHours: 0, off: false };
  const limit = { unbinds_left: 2, unbind_limit: 3, unbind_days: 7 };
  const base = t("sub.devicesNote");
  const leftOfLimit = t("sub.unbindLeft", { left: 2, limit: 3, period: period(7) });

  it("says only what a device takes when no rule limits it", () => {
    expect(devicesNote({}, rules)).toBe(base);
    expect(devicesNote({ unbinds_left: -1 }, rules)).toBe(base);
  });

  it("says that the limit counts the devices online", () => {
    expect(devicesNote({}, { ...rules, online: true })).toBe(`${base} ${t("sub.devicesNoteOnline")}`);
  });

  it("tells how many unbinds are left of the limit, none too, while the next one is not waited for", () => {
    expect(devicesNote(limit, rules)).toBe(`${base} ${leftOfLimit}`);
    expect(devicesNote({ ...limit, unbinds_left: 0 }, rules)).toBe(`${base} ${t("sub.unbindLeft", { left: 0, limit: 3, period: period(7) })}`);
    expect(devicesNote(limit, { ...rules, wait: "2026-12-12T10:00:00Z" })).toBe(base);
  });

  it("reads a limit and a period the panel left out as 0 and a day", () => {
    expect(devicesNote({ unbinds_left: 1 }, rules)).toBe(`${base} ${t("sub.unbindLeft", { left: 1, limit: 0, period: period(1) })}`);
  });

  it("keeps a period the panel sent as 0 days, not a day", () => {
    expect(devicesNote({ ...limit, unbind_days: 0 }, rules)).toBe(`${base} ${t("sub.unbindLeft", { left: 2, limit: 3, period: period(0) })}`);
  });

  it("says when an unbound device may connect again", () => {
    expect(devicesNote({}, { ...rules, returnHours: 48 })).toBe(`${base} ${t("sub.returnNote", { pause: pause(48) })}`);
    expect(devicesNote({}, { ...rules, returnHours: 5 })).toBe(`${base} ${t("sub.returnNote", { pause: pause(5) })}`);
    expect(devicesNote({}, { ...rules, returnHours: -1 })).toBe(`${base} ${t("sub.returnNever")}`);
  });

  it("says only whom to ask when the admin alone unbinds", () => {
    expect(devicesNote(limit, { ...rules, off: true, returnHours: 48 })).toBe(`${base} ${t("sub.unbindOff")}`);
    expect(devicesNote(limit, { ...rules, off: true, returnHours: -1, online: true })).toBe(`${base} ${t("sub.devicesNoteOnline")} ${t("sub.unbindOff")}`);
  });

  it("puts the online mode first, then the unbinds left, then the return", () => {
    expect(devicesNote(limit, { ...rules, online: true, returnHours: 5 })).toBe([base, t("sub.devicesNoteOnline"), leftOfLimit, t("sub.returnNote", { pause: pause(5) })].join(" "));
  });
});
