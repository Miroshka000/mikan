import { describe, expect, it } from "vitest";
import type { AddonBrief, AddonMigration } from "../../../api/hooks";
import { t } from "../../../i18n";
import { decisionOf, foundKeys, isShown, isTicked, openBecause, otherFound, troubleOf, versionsOf, warningText, type Moved } from "./addons-moved-model";

type Found = AddonMigration["found"][number];
type Key = NonNullable<Found["key"]>;

const keyOf = (key: Partial<Key> = {}): Key => ({ name: "Site", prefix: "mk_abcd", scope: "full", live: true, decision: "pending", ...key });
const foundOf = (id: number, rest: Partial<Found> = {}): Found => ({ id, iid: "shop", source: "kv", kind: "api_key", count: 1, found_at: "2027-01-01T00:00:00Z", key: keyOf(), ...rest });
const summaryOf = (rest: Partial<AddonMigration> = {}): AddonMigration => ({ state: "done", dismissed: false, addons: [], found: [], webhooks: [], old_backups: false, hidden: [], ...rest });

describe("the keys found", () => {
  it.each<[string, Partial<Found>, boolean]>([
    ["a full one in the data of an addon", {}, true],
    ["a full one in the settings of an adapter", { source: "settings" }, true],
    ["one that only reads", { key: keyOf({ scope: "read" }) }, false],
    ["one known by its address", { source: "address", iid: undefined, key: keyOf({ decision: undefined }) }, false],
    ["one that is gone", { key: keyOf({ live: false }) }, false],
    ["one that is kept", { key: keyOf({ decision: "kept" }) }, false],
  ])("are ticked beforehand or not: %s", (_, found, ticked) => {
    expect(foundKeys([foundOf(1, found)]).map((k) => isTicked(k, {}))).toEqual([ticked]);
  });

  it("are one wherever they lay, and are decided on together", () => {
    const keys = foundKeys([foundOf(1), foundOf(2, { iid: "helper" }), foundOf(3, { source: "address", iid: undefined, key: keyOf({ decision: undefined }) }), foundOf(4, { key: keyOf({ prefix: "mk_other", scope: "read" }) })]);
    expect(keys.map((k) => [k.ids, k.state])).toEqual([
      [[1, 2, 3], "pending"],
      [[4], "pending"],
    ]);
    expect(decisionOf(keys, {})).toEqual({ revoke: [1, 2, 3], keep: [4] });
    expect(decisionOf(keys, { 1: false, 4: true })).toEqual({ revoke: [4], keep: [1, 2, 3] });
  });

  it("that are gone and have no name are not taken for one", () => {
    const gone = keyOf({ name: "", prefix: "", scope: "", live: false, decision: "revoked" });
    expect(foundKeys([foundOf(1, { key: gone }), foundOf(2, { key: gone })]).map((k) => k.state)).toEqual(["revoked", "revoked"]);
  });
});

describe("the summary", () => {
  it.each<[string, Partial<AddonMigration>, ReturnType<typeof openBecause>]>([
    ["nothing is left to decide", { found: [foundOf(1, { key: keyOf({ decision: "kept" }) })] }, undefined],
    ["a key waits", { found: [foundOf(1)] }, "keys"],
    ["the key that waited is gone", { found: [foundOf(1, { key: keyOf({ live: false }) })] }, undefined],
    ["a key by its address needs no decision", { found: [foundOf(1, { source: "address", key: keyOf({ decision: undefined }) })] }, undefined],
    ["the addons still go over", { state: "running" }, "moving"],
  ])("closes or not where %s", (_, m, why) => {
    expect(openBecause(summaryOf(m))).toBe(why);
  });

  it("is not shown where nothing had to go over, nor once it is closed", () => {
    expect([isShown(undefined), isShown(summaryOf({ state: "none" })), isShown(summaryOf({ dismissed: true })), isShown(summaryOf())]).toEqual([false, false, false, true]);
  });

  it("tells the other credentials by what they are, each addon once", () => {
    const token = { kind: "bot_token", key: undefined };
    expect(otherFound([foundOf(1), foundOf(2, token), foundOf(3, token), foundOf(4, { ...token, iid: "helper" })])).toEqual([{ kind: "bot_token", iids: ["shop", "helper"] }]);
  });

  it("tells of an addon that went over and does not work", () => {
    const moved = (outcome: Moved["outcome"]): Moved => ({ iid: "yookassa", outcome, protocol: 1, orphan: false, warnings: [] });
    const installs = (rest: Pick<AddonBrief, "state"> & Partial<AddonBrief>) => [{ iid: "yookassa", degraded: [], ...rest }];
    const failed = installs({ state: "stopped", state_reason: "start_failed" });
    expect(troubleOf(moved("moved"), failed)).toEqual({ state: t("addonInstall.state.stopped"), why: t("addonInstall.reason.start_failed") });
    expect(troubleOf(moved("replaced"), installs({ state: "crashloop" }))?.state).toBe(t("addonInstall.state.crashloop"));
    expect([troubleOf(moved("moved"), installs({ state: "running" })), troubleOf(moved("moved"), installs({ state: "stopped", state_reason: "admin" }))]).toEqual([undefined, undefined]);
    expect([troubleOf(moved("stopped"), failed), troubleOf(moved("moved"), undefined)]).toEqual([undefined, undefined]);
  });

  it("names what did not go over, and why", () => {
    expect(warningText({ code: "setting_not_moved", field: "shop_id" })).toBe(t("addonsMoved.warnings.setting_not_moved", { field: "shop_id" }));
    expect(warningText({ code: "secret_not_moved", field: "token", reason: "credential" })).toContain(t("addonsMoved.warningReason.credential"));
    expect(versionsOf({ iid: "shop", outcome: "stopped", protocol: 2, orphan: false, warnings: [], from_version: "1.0.7" })).toBe("1.0.7");
  });
});
