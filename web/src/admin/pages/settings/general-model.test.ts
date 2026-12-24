import { afterEach, describe, expect, it, vi } from "vitest";
import type { Schemas } from "../../../api/client";
import { t } from "../../../i18n";
import { lastRunText, lastRunWarning, releasePill, updateWait } from "./general-model";

type UpdatesView = Schemas["UpdatesView"];
type HostStatus = Schemas["HostStatus"];

/** A view of a panel on 0.5.2 that has checked and runs the latest release, with `edit` made. */
const view = (edit: Partial<UpdatesView> = {}): UpdatesView => ({
  auto: false,
  available: false,
  channel: "stable",
  checked_at: 1_765_000_000,
  current: "0.5.2",
  donate: "",
  error: "",
  goals: [],
  latest: "0.5.2",
  newest: "",
  nodes_follow: false,
  notes: {},
  published: "",
  requested_at: 0,
  show_goals: false,
  unreachable: false,
  ...edit,
});

/** The host updater's run that put 0.5.2 in place of 0.5.1, with `edit` made. */
const host = (edit: Partial<HostStatus> = {}): HostStatus => ({ at: "2026-12-11T10:00:00Z", error: "", from: "0.5.1", state: "ok", version: "0.5.2", ...edit });

describe("the pill beside the running release", () => {
  it("names the release out, whatever else the view says", () => {
    expect(releasePill(view({ available: true, latest: "0.5.3", unreachable: true, newest: "0.6.0", error: "no_release" }))).toEqual({ tone: "warn", text: t("settings.updatesOut", { v: "0.5.3" }) });
  });

  it("names the newest release when it cannot be reached from here", () => {
    expect(releasePill(view({ unreachable: true, newest: "0.6.0" }))).toEqual({ tone: "warn", text: t("settings.updatesOut", { v: "0.6.0" }) });
  });

  it("says the panel runs the latest release while there is one, an unreachable one without its name aside", () => {
    expect(releasePill(view())).toEqual({ tone: "ok", text: t("settings.updatesLatest") });
    expect(releasePill(view({ unreachable: true, newest: "" }))).toEqual({ tone: "ok", text: t("settings.updatesLatest") });
    expect(releasePill(view({ newest: "0.6.0" }))).toEqual({ tone: "ok", text: t("settings.updatesLatest") });
  });

  it("keeps the latest release it knows when a later check fails", () => {
    expect(releasePill(view({ error: "timeout" }))).toEqual({ tone: "ok", text: t("settings.updatesLatest") });
  });

  it("says there is no release yet, checked or not", () => {
    expect(releasePill(view({ latest: "", error: "no_release" }))).toEqual({ tone: "off", text: t("settings.updatesNoRelease") });
    expect(releasePill(view({ latest: "", error: "no_release", checked_at: 0 }))).toEqual({ tone: "off", text: t("settings.updatesNoRelease") });
  });

  it("tells a failed check from no check at all", () => {
    expect(releasePill(view({ latest: "", error: "timeout" }))).toEqual({ tone: "off", text: t("settings.updatesUnknown") });
    expect(releasePill(view({ latest: "" }))).toEqual({ tone: "off", text: t("settings.updatesUnknown") });
    expect(releasePill(view({ latest: "", checked_at: 0 }))).toEqual({ tone: "off", text: t("settings.updatesNever") });
    expect(releasePill(view({ latest: "", error: "timeout", checked_at: 0 }))).toEqual({ tone: "off", text: t("settings.updatesNever") });
  });
});

describe("the wait for an update", () => {
  const asked = 1_765_000_000;
  const at = (seconds: number) => (asked + seconds) * 1000;

  afterEach(() => {
    vi.useRealTimers();
  });

  it("does not wait without a request or a run", () => {
    expect(updateWait(view(), at(600))).toEqual({ waiting: false, stale: false });
    expect(updateWait(view({ host: host() }), at(600))).toEqual({ waiting: false, stale: false });
    expect(updateWait(view({ host: host({ state: "failed" }) }), at(600))).toEqual({ waiting: false, stale: false });
  });

  it("waits for a request the host has not taken, for two minutes before it calls it stale", () => {
    expect(updateWait(view({ requested_at: asked }), at(0))).toEqual({ waiting: true, stale: false });
    expect(updateWait(view({ requested_at: asked }), at(120))).toEqual({ waiting: true, stale: false });
    expect(updateWait(view({ requested_at: asked }), at(120.5))).toEqual({ waiting: true, stale: true });
    expect(updateWait(view({ requested_at: asked, host: host({ state: "failed" }) }), at(121))).toEqual({ waiting: true, stale: true });
  });

  it("waits while the host runs the update, however long ago it was asked", () => {
    expect(updateWait(view({ host: host({ state: "running" }) }), at(600))).toEqual({ waiting: true, stale: false });
    expect(updateWait(view({ requested_at: asked, host: host({ state: "running" }) }), at(600))).toEqual({ waiting: true, stale: false });
  });

  it("reads the time on the server's clock when it is given none", () => {
    vi.useFakeTimers();
    vi.setSystemTime(at(121));
    expect(updateWait(view({ requested_at: asked }))).toEqual({ waiting: true, stale: true });
    vi.setSystemTime(at(60));
    expect(updateWait(view({ requested_at: asked }))).toEqual({ waiting: true, stale: false });
  });
});

describe("the host updater's last run in words", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it("names the release it could not put, the one that runs and the first line of why", () => {
    expect(lastRunText(host({ state: "failed", version: "0.5.3", error: "no space left\nat /var/lib" }), "0.5.4")).toBe(
      t("settings.updatesLastFailed", { v: "0.5.3", from: "0.5.1", e: "no space left" }),
    );
  });

  it("names the latest release for a failed run that does not say which, and an empty reason as empty", () => {
    expect(lastRunText(host({ state: "failed", version: "", error: "" }), "0.5.4")).toBe(t("settings.updatesLastFailed", { v: "0.5.4", from: "0.5.1", e: "" }));
  });

  it("names the release it put and when, the run's own version even when empty", () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-12-11T10:05:00Z"));
    expect(lastRunText(host(), "0.5.4")).toBe(t("settings.updatesLastOk", { v: "0.5.2", from: "0.5.1", ago: t("time.minAgo", { n: 5 }) }));
    expect(lastRunText(host({ version: "" }), "0.5.4")).toBe(t("settings.updatesLastOk", { v: "", from: "0.5.1", ago: t("time.minAgo", { n: 5 }) }));
    expect(lastRunText(host({ state: "running" }), "0.5.4")).toBe(t("settings.updatesLastOk", { v: "0.5.2", from: "0.5.1", ago: t("time.minAgo", { n: 5 }) }));
  });

  it("tells the warnings of a run that went through, and those alone", () => {
    expect(lastRunWarning(host({ error: "crm: no handshake\n" }))).toBe(t("settings.updatesLastWarning", { e: "crm: no handshake" }));
    expect(lastRunWarning(host())).toBe("");
    expect(lastRunWarning(host({ error: " \n" }))).toBe("");
    expect(lastRunWarning(host({ state: "failed", error: "no space left" }))).toBe("");
    expect(lastRunWarning(host({ state: "running", error: "of before" }))).toBe("");
  });

  it("says no time for a run without one", () => {
    expect(lastRunText(host({ at: "" }), "0.5.4")).toBe(t("settings.updatesLastOk", { v: "0.5.2", from: "0.5.1", ago: "" }));
  });
});
