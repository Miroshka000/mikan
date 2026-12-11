import { describe, expect, it } from "vitest";
import type { Schemas, User } from "../../../api/client";
import { t } from "../../../i18n";
import { bulkToggles, confirmNotes, confirmTexts, stakeWarnings, type BulkAction, type Matching } from "./bulk-model";

type Plan = Schemas["BulkPreviewOutputBody"];

/** A row ticked: what the buttons read of it. */
const row = (u: Partial<Pick<User, "hidden" | "state">> = {}): Pick<User, "hidden" | "state"> => ({ hidden: false, state: "active", ...u });
/** Everyone a filter matches: the list's defaults, with `f` changed. */
const matching = (f: Partial<Schemas["BulkFilter"]> = {}): Matching => ({ filter: { state: "all", folder: "all", group: "all", source: "all", hidden: "hide", ...f }, total: 40 });
/** A preview that changes three users of three. */
const plan = (p: Partial<Plan> = {}): Plan => ({ changed: 3, found: 3, missing: 0, requested: 3, sample: [], unchanged: 0, ...p });
const stake = (s: Partial<Schemas["BulkAtStake"]> = {}): Schemas["BulkAtStake"] => ({ active: 0, with_balance: 0, paying: 0, granted: 0, ...s });

describe("the buttons that turn with the users chosen", () => {
  it("hide the rows ticked unless every one of them is hidden", () => {
    expect(bulkToggles([row({ hidden: true }), row({ hidden: true })]).hide).toBe("unhide");
    expect(bulkToggles([row({ hidden: true }), row()]).hide).toBe("hide");
    expect(bulkToggles([]).hide).toBe("hide");
  });

  it("turn the rows ticked off unless every one of them is off", () => {
    expect(bulkToggles([row({ state: "disabled" }), row({ state: "disabled" })]).power).toBe("enable");
    expect(bulkToggles([row({ state: "disabled" }), row({ state: "expired" })]).power).toBe("disable");
    expect(bulkToggles([]).power).toBe("disable");
  });

  it("follow the filter when everyone it matches is chosen, whatever rows are ticked", () => {
    expect(bulkToggles([row()], matching({ hidden: "only" })).hide).toBe("unhide");
    expect(bulkToggles([row({ hidden: true })], matching({ hidden: "show" })).hide).toBe("hide");
    expect(bulkToggles([], matching({ state: "disabled" })).power).toBe("enable");
    expect(bulkToggles([row({ state: "disabled" })], matching()).power).toBe("disable");
  });
});

describe("the notes of a confirmation", () => {
  it("say how many the filter matches, by filter only", () => {
    expect(confirmNotes({ action: "extend", plan: plan({ found: 40 }), byFilter: true })).toEqual([t("users.bulkConfirm.matching", { n: 40 })]);
    expect(confirmNotes({ action: "extend", plan: plan({ found: 40 }), byFilter: false })).toEqual([]);
  });

  it("say how many are already as asked, in the words of the action", () => {
    expect(confirmNotes({ action: "disable", plan: plan({ unchanged: 2 }), byFilter: false })).toEqual(["Уже отключены: 2."]);
    expect(confirmNotes({ action: "enable", plan: plan({ unchanged: 2 }), byFilter: false })).toEqual(["Уже включены: 2."]);
    expect(confirmNotes({ action: "hide", plan: plan({ unchanged: 2 }), byFilter: false })).toEqual(["Уже такие: 2."]);
  });

  it("say how many are gone", () => {
    expect(confirmNotes({ action: "delete", plan: plan({ missing: 1 }), byFilter: false })).toEqual([t("users.bulkConfirm.missing", { n: 1 })]);
  });

  it("come in that order, without what is 0", () => {
    expect(confirmNotes({ action: "disable", plan: plan({ found: 40, unchanged: 1, missing: 2 }), byFilter: true })).toEqual([
      t("users.bulkConfirm.matching", { n: 40 }),
      t("users.bulkConfirm.alreadyOff", { n: 1 }),
      t("users.bulkConfirm.missing", { n: 2 }),
    ]);
    expect(confirmNotes({ action: "delete", plan: plan(), byFilter: false })).toEqual([]);
  });
});

describe("what goes with the users deleted", () => {
  it("is nothing without the server's count of it", () => {
    expect(stakeWarnings(undefined)).toEqual([]);
    expect(stakeWarnings(stake())).toEqual([]);
  });

  it("names what there is, in its order", () => {
    expect(stakeWarnings(stake({ active: 2, with_balance: 1, paying: 3, granted: 4 }))).toEqual([
      t("users.bulkConfirm.active", { n: 2 }),
      t("users.bulkConfirm.withBalance", { n: 1 }),
      t("users.bulkConfirm.paying", { n: 3 }),
      t("users.bulkConfirm.granted", { n: 4 }),
    ]);
    expect(stakeWarnings(stake({ paying: 1 }))).toEqual([t("users.bulkConfirm.paying", { n: 1 })]);
  });
});

describe("the words of a confirmation", () => {
  it("ask for a deletion in its own words", () => {
    expect(confirmTexts("delete", 3)).toEqual({ title: t("users.deleteTitle", { n: 3 }), text: t("users.deleteText"), confirm: t("common.delete") });
  });

  it("ask for any other action in the action's words", () => {
    const actions: Exclude<BulkAction, "delete">[] = ["extend", "reset", "disable", "enable", "hide", "unhide", "move", "group"];
    for (const action of actions) {
      expect(confirmTexts(action, 3)).toEqual({ title: t(`users.bulkConfirm.title.${action}`, { n: 3 }), text: t(`users.bulkConfirm.text.${action}`), confirm: t(`users.bulkConfirm.confirm.${action}`) });
    }
  });

  it("say there is nothing to change when the action changes nobody", () => {
    expect(confirmTexts("delete", 0)).toEqual({ title: t("users.deleteTitle", { n: 0 }), text: t("users.bulkConfirm.nothing"), confirm: t("common.delete") });
    expect(confirmTexts("extend", 0).text).toBe(t("users.bulkConfirm.nothing"));
  });
});
