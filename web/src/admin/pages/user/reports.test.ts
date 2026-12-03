import { describe, expect, it } from "vitest";
import { t } from "../../../i18n";
import { bytes } from "../../../lib/format";
import { REPORT_DAYS, reportApp, reportDayChoices, reportDevice, reportExcerpt, reportHidden, reportLogs } from "./reports-model";

describe("reportApp", () => {
  it("names mikan's own apps with their version", () => {
    expect(reportApp("mikan/1.5.0")).toBe("Mikan 1.5.0");
    expect(reportApp("kabosu/0.3.0-beta.1")).toBe("Kabosu 0.3.0-beta.1");
    expect(reportApp("mikan")).toBe("Mikan");
  });
  it("keeps any other app as the panel kept it", () => {
    expect(reportApp("clash/1.0")).toBe("clash/1.0");
    expect(reportApp("constructor/1")).toBe("constructor/1");
    expect(reportApp("")).toBe("");
  });
});

describe("reportDevice", () => {
  const told = { model: "Pixel 8", os: "Android", os_version: "15" };
  it("says the device's own name first", () => {
    expect(reportDevice({ ...told, device_name: "Work phone" })).toBe("Work phone");
  });
  it("says the model and the system with its version without one", () => {
    expect(reportDevice(told)).toBe("Pixel 8 · Android 15");
    expect(reportDevice({ ...told, device_name: "" })).toBe("Pixel 8 · Android 15");
    expect(reportDevice({ model: "", os: "Windows", os_version: "" })).toBe("Windows");
    expect(reportDevice({ model: "ThinkPad X1", os: "", os_version: "" })).toBe("ThinkPad X1");
  });
  it("is empty when the app told nothing", () => {
    expect(reportDevice({ model: "", os: "", os_version: "" })).toBe("");
  });
});

describe("reportLogs", () => {
  it("says the size of the logs", () => {
    expect(reportLogs(49_152, false)).toBe(t("userDrawer.reports.logs", { size: bytes(49_152) }));
    expect(reportLogs(49_152, false)).toContain(bytes(49_152));
  });
  it("says when only their end was kept", () => {
    expect(reportLogs(262_144, true)).toBe(t("userDrawer.reports.logsCut", { size: bytes(262_144) }));
    expect(reportLogs(262_144, true)).not.toBe(reportLogs(262_144, false));
  });
  it("says there are none", () => {
    expect(reportLogs(0, false)).toBe(t("userDrawer.reports.noLogs"));
  });
});

describe("reportExcerpt", () => {
  it("takes the first two lines that say something", () => {
    expect(reportExcerpt("No internet on LTE\n\n  since the update  \nWi-Fi works")).toBe("No internet on LTE\nsince the update");
    expect(reportExcerpt("one\r\ntwo\r\nthree")).toBe("one\ntwo");
  });
  it("leaves a short text whole and an empty one empty", () => {
    expect(reportExcerpt("It drops every hour")).toBe("It drops every hour");
    expect(reportExcerpt(" \n ")).toBe("");
  });
});

describe("reportHidden", () => {
  it("is a report with logs whose words and logs both came empty", () => {
    expect(reportHidden({ text: "", logs: "", logs_size: 1024 })).toBe(true);
  });
  it("is not a report that came whole, or one without logs", () => {
    expect(reportHidden({ text: "", logs: "line", logs_size: 4 })).toBe(false);
    expect(reportHidden({ text: "words", logs: "", logs_size: 0 })).toBe(false);
    expect(reportHidden({ text: "", logs: "", logs_size: 0 })).toBe(false);
  });
});

describe("reportDayChoices", () => {
  it("offers the presets when the saved value is one of them", () => {
    expect(reportDayChoices(30)).toEqual(REPORT_DAYS);
    expect(reportDayChoices(0)).toEqual(REPORT_DAYS);
  });
  it("puts a value the API set outside them in its place", () => {
    expect(reportDayChoices(45)).toEqual([0, 7, 14, 30, 45, 90]);
    expect(reportDayChoices(3)).toEqual([0, 3, 7, 14, 30, 90]);
    expect(REPORT_DAYS).toEqual([0, 7, 14, 30, 90]);
  });
});
