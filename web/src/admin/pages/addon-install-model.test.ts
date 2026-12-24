import { describe, expect, it } from "vitest";
import { ApiError } from "../../api/client";
import type { AddonInstall } from "../../api/hooks/addons-v3";
import { ADDON_SCOPES, ADDON_SELECTORS, ADDON_SUSPEND_REASONS } from "../../gen/addons";
import { t } from "../../i18n";
import { NO_CHOICES, objectsChoice, withGiven, withScope } from "./addon-consent-model";
import { actionsOf, approvedText, asksPassword, budgetTitle, changeText, editRefusalOf, narrowOnly, objectsTitle, offeredFor, offerOf, readEdit, reasonsOf, sourceOf, stateOf, tabsOf, updatesTo, updateState, type GrantScope, type GrantView } from "./addon-install-model";
import type { CatalogV3 } from "./addons-catalog-v3-model";

const scope = (s: Partial<GrantScope> & { scope: string }): GrantScope => ({ title: { ru: s.scope, en: s.scope }, text: {}, why: {}, given: true, optional: true, danger: "sens", ...s });
const LIMIT = { name: "actions_per_day", unit: "actions", value: 10, max: 20 };
const READ = scope({ scope: "users:read", optional: false, objects: "all", selectors: ["contacts", "segment", "all"], fields: [{ class: "pii", given: false }] });
const MODERATE = scope({ scope: "users:moderate", limits: [LIMIT] });
const CREATE = scope({ scope: "users:create", given: false, lists: [{ name: "tariffs", chosen: [] }] });
const DEVICES = scope({ scope: "devices:read", given: false, objects: "segment", refused: "segment_required" });
const HOLDER = scope({ scope: "bot:holder", given: false, refused: "scope_exclusive" });

const grantOf = (g: Partial<GrantView> = {}): GrantView => ({
  version: "1.4.0",
  digest: "sha256:0",
  rev: 3,
  state: "active",
  approved_at: "2026-12-01T00:00:00Z",
  danger: "sens",
  requires_reauth: false,
  contacts: { window_days: 30, max_days: 60 },
  scopes: [READ, MODERATE, CREATE, DEVICES, HOLDER],
  events: [],
  inactive: [],
  ...g,
});
const suspended = (reason: GrantView["reason"], more: Partial<GrantView> = {}) => grantOf({ state: "suspended", reason, ...more });

describe("the actions", () => {
  it.each<[string, Omit<Parameters<typeof actionsOf>[0], "protocol"> & { protocol?: 2 }, string[]]>([
    ["one that runs", { state: "running", grant: grantOf() }, ["stop", "suspend", "emergency_stop", "remove"]],
    ["one the admin stopped", { state: "stopped", grant: grantOf() }, ["start", "suspend", "emergency_stop", "remove"]],
    ["one that crashes", { state: "crashloop", grant: grantOf() }, ["start", "stop", "suspend", "emergency_stop", "remove"]],
    ["one suspended by the emergency stop", { state: "suspended", grant: suspended("emergency_stop") }, ["resume", "emergency_stop", "remove"]],
    ["one stopped, then suspended", { state: "stopped", grant: suspended("admin") }, ["resume", "emergency_stop", "remove"]],
    ["one whose developer mode is over", { state: "suspended", grant: suspended("dev_mode") }, ["emergency_stop", "remove"]],
    ["a revoked one", { state: "revoked", grant: suspended("revoked") }, ["emergency_stop", "remove"]],
    ["one stopped with a revoked update, whose build in force starts", { state: "stopped", grant: grantOf(), next_grant: suspended("revoked") }, ["start", "suspend", "emergency_stop", "remove"]],
    ["one stopped whose approved update alone may run", { state: "stopped", grant: suspended("revoked"), next_grant: grantOf() }, ["start", "emergency_stop", "remove"]],
    ["one never approved", { state: "pending_consent" }, ["stop", "remove"]],
    ["an addon of v2 that did not go over", { protocol: 2, state: "degraded" }, ["remove"]],
  ])("of %s", (_, held, actions) => {
    expect(actionsOf({ protocol: 3, ...held })).toEqual(actions);
  });

  it("ask the password for critical permissions that come back, the update's too", () => {
    const crit = { requires_reauth: true };
    expect(asksPassword({ state: "suspended", grant: suspended("admin", crit) })).toBe(true);
    expect(asksPassword({ state: "suspended", grant: suspended("admin"), next_grant: suspended("admin", crit) })).toBe(true);
    expect(asksPassword({ state: "suspended", grant: suspended("admin"), next_grant: suspended("revoked", crit) })).toBe(false);
    expect(asksPassword({ state: "running", grant: grantOf(crit) })).toBe(false);
  });
});

describe("the sections of the card", () => {
  const asks = (...scopes: string[]) => ({ grant: grantOf({ scopes: scopes.map((s) => scope({ scope: s, given: false })) }) });
  const ALWAYS = ["overview", "rights", "activity", "settings"];

  it("have the chats and the alerts for an addon that asks for them, in its approved update too", () => {
    expect(tabsOf(asks("users:read"), false)).toEqual(ALWAYS);
    expect(tabsOf(asks("bot:chats"), false)).toEqual(["overview", "rights", "activity", "chats", "settings"]);
    expect(tabsOf({ next_grant: asks("alerts:send").grant }, false)).toContain("alerts");
  });

  it("keep the alerts there are to read once the addon no longer asks", () => {
    expect(tabsOf(asks(), true)).toEqual(["overview", "rights", "activity", "alerts", "settings"]);
  });
});

type Degraded = AddonInstall["degraded"][number];
/** Every reason of the API's; the type refuses the list once the panel has another. */
const DEGRADED = Object.keys({
  session_stale: 0,
  lane_silent: 0,
  migrate_failed: 0,
  reported: 0,
  check_failed: 0,
  restarts: 0,
  out_of_memory: 0,
  not_isolated: 0,
  adoption_failed: 0,
} satisfies Record<Degraded, 0>) as Degraded[];
/** A code of a later panel. */
const OF_TOMORROW = "of_tomorrow" as Degraded;

describe("the state", () => {
  it("does not call an addon running whose container the server has stopped", () => {
    expect(stateOf({ state: "degraded", degraded: ["restarts"] })).toEqual({ tone: "warn", text: t("addonInstall.state.degraded") });
    expect(stateOf({ state: "degraded", degraded: ["session_stale", "not_isolated"] })).toEqual({ tone: "bad", text: t("addonInstall.state.not_isolated") });
    expect(stateOf({ state: "degraded", degraded: ["adoption_failed"] })).toEqual({ tone: "bad", text: t("addonInstall.state.adoption_failed") });
  });
});

describe("the approved update", () => {
  it.each<[string, Parameters<typeof updatesTo>[0], string | undefined]>([
    ["one the server starts", { state: "running", update: { version: "1.5.0", state: "active" } }, "1.5.0"],
    ["one that brings a revoked addon back", { state: "revoked", update: { version: "1.5.0", state: "active" } }, "1.5.0"],
    ["a revoked one", { state: "running", update: { version: "1.5.0", state: "suspended", reason: "revoked" } }, undefined],
    ["one of a stopped addon", { state: "stopped", update: { version: "1.5.0", state: "active" } }, undefined],
    ["none", { state: "running" }, undefined],
  ])("is on its way: %s", (_, install, version) => {
    expect(updatesTo(install)).toBe(version);
  });

  it.each(["stopped", "crashloop"] as const)("does not run by itself in %s", (state) => {
    expect(approvedText({ state }, "Subs", "1.5.0")).toBe(t("addonConsent.approvedStands", { name: "Subs", version: "1.5.0" }));
    expect(approvedText({ state: "running" }, "Subs", "1.5.0")).toBe(t("addonConsent.approved", { name: "Subs", version: "1.5.0" }));
  });
});

describe("what the card says of an approved update", () => {
  const update = { version: "1.5.0", state: "active" as const };
  it.each([
    ["running", "waiting"],
    ["revoked", "starting"],
    ["suspended", "starting"],
    ["stopped", "stopped"],
  ] as const)("over a version that is %s: %s", (state, want) => {
    expect(updateState({ state, update })).toBe(want);
  });
});

it("a source is told as one, whatever title its file gives it", () => {
  expect(sourceOf({ source_kind: "catalog" })).toBe(t("addonInstall.from.catalog"));
  expect(sourceOf({ source_kind: "source", source: t("addonInstall.from.catalog") })).toBe(t("addonInstall.fromNamed", { title: t("addonInstall.from.catalog") }));
});

describe("the reasons", () => {
  it("are told by the state", () => {
    expect(reasonsOf({ state: "running", degraded: [] })).toEqual([]);
    expect(reasonsOf({ state: "degraded", degraded: ["restarts", OF_TOMORROW] })).toEqual([t("addonInstall.degraded.restarts"), OF_TOMORROW]);
    expect(reasonsOf({ state: "stopped", state_reason: "start_failed", degraded: [] })).toEqual([t("addonInstall.reason.start_failed")]);
    expect(reasonsOf({ state: "crashloop", degraded: [] })).toEqual([t("addonInstall.reason.crashloop")]);
  });
});

describe("the words of the contract", () => {
  it("are there for each reason of a state, selector and budget of a grant", () => {
    const budgets = Object.values(ADDON_SCOPES).flatMap((s) => Object.keys(s.limits));
    const wordless = [
      ...ADDON_SUSPEND_REASONS.filter((r) => reasonsOf({ state: "suspended", state_reason: r, degraded: [] })[0] === r),
      ...DEGRADED.filter((r) => reasonsOf({ state: "degraded", degraded: [r] })[0] === r),
      ...ADDON_SELECTORS.filter((s) => objectsTitle(s) === s),
      ...budgets.filter((name) => budgetTitle(name) === name),
    ];
    expect(wordless).toEqual([]);
  });
});

describe("a change of the permissions", () => {
  const TARIFFS = [{ id: 1, name: "Start" }, { id: 2, name: "Pro" }];
  const wide = offerOf(grantOf(), false, TARIFFS);

  it("offers what the admin may give, and with `narrow` only what is given", () => {
    expect(wide.scopes.map((s) => s.scope)).toEqual(["users:read", "users:moderate", "users:create", "devices:read"]);
    expect(wide.scopes[2]?.lists?.[0]?.options).toHaveLength(2);
    expect(wide.contacts?.max_days).toBe(60);
    const narrow = offerOf(grantOf(), true, TARIFFS);
    expect(narrow.scopes.map((s) => s.scope)).toEqual(["users:read", "users:moderate"]);
    expect(narrow.scopes[0]?.fields).toEqual([]);
    expect(narrow.scopes[1]?.limits?.[0]?.max).toBe(10);
    expect(narrow.contacts?.max_days).toBe(30);
  });

  it("is only to narrow while an update waits, the manifest is refused or the grant is suspended", () => {
    expect(narrowOnly({ state: "running", grant: grantOf() })).toBeUndefined();
    expect(narrowOnly({ state: "running", grant: grantOf(), next_grant: grantOf() })).toBe("update");
    expect(narrowOnly({ state: "suspended", grant: suspended("admin"), next_grant: suspended("admin") })).toBe("update");
    expect(narrowOnly({ state: "running", grant: grantOf(), next_grant: suspended("revoked") })).toBeUndefined();
    expect(narrowOnly({ state: "running", grant: grantOf({ refused: "manifest_invalid" }) })).toBe("refused");
    expect(narrowOnly({ state: "suspended", grant: suspended("admin") })).toBe("suspended");
  });

  it("is empty while nothing is touched, or is put back", () => {
    expect(readEdit(wide, NO_CHOICES)).toEqual({ edit: {}, errors: {} });
    expect(readEdit(wide, withGiven(wide, withGiven(wide, NO_CHOICES, "users:read", false), "users:read", true)).edit).toEqual({});
  });

  it("takes away a scope, a required one too, and gives another as the manifest asks it", () => {
    const draft = withGiven(wide, withGiven(wide, NO_CHOICES, "users:read", false), "users:create", true);
    expect(readEdit(wide, draft)).toEqual({ edit: { take: ["users:read"], scopes: { "users:create": {} } }, errors: {} });
  });

  it("changes a budget and the window of contacts", () => {
    const draft = { ...withScope(NO_CHOICES, "users:moderate", { limits: { actions_per_day: "5" } }), contacts: "7" };
    expect(readEdit(wide, draft).edit).toEqual({ scopes: { "users:moderate": { limits: { actions_per_day: 5 } } }, contacts_window_days: 7 });
  });

  it("gives no segment without conditions", () => {
    const given = withGiven(wide, NO_CHOICES, "devices:read", true);
    expect(Object.keys(readEdit(wide, given).errors)).toEqual(["scopes.devices:read.segment"]);
    expect(Object.keys(readEdit(wide, withScope(NO_CHOICES, "users:read", objectsChoice("segment"))).errors)).toEqual(["scopes.users:read.segment"]);
    expect(readEdit(wide, withScope(given, "devices:read", { segment: { tariffs: [1] } }))).toEqual({ edit: { scopes: { "devices:read": { segment: { tariffs: [1] } } } }, errors: {} });
  });

  it("has each refusal in its place", () => {
    const refused = (status: number, detail: string, ...errors: { location: string; message: string }[]) => editRefusalOf(new ApiError(status, { detail, errors }), wide);
    expect(refused(422, "", { location: "body.password", message: "wrong_password" }).reauth.password).toBe(t("errors.api.wrong_password"));
    expect(refused(422, "", { location: "body.scopes.users:read.segment", message: "segment_required" })).toMatchObject({ choices: { "scopes.users:read.segment": t("errors.api.segment_required") }, loose: [] });
    expect(refused(422, "", { location: "body.take", message: "choice_not_offered" }).loose).toEqual([t("errors.api.choice_not_offered")]);
    expect(refused(409, "permissions_changed")).toMatchObject({ changed: true, loose: [] });
    expect(refused(409, "update_waiting")).toMatchObject({ changed: false, loose: [t("errors.api.update_waiting")] });
  });
});

describe("what the catalog has for an installation", () => {
  const viewOf = (state: "fresh" | "stale", item: Partial<CatalogV3["addons"][number]> = {}): CatalogV3 => ({
    now: "2026-12-23T00:00:00Z",
    places: [{ kind: "catalog", state }],
    addons: [{ kind: "catalog", ref: "acme/subs", tier: "verified", name: {}, description: {}, version: "1.5.0", installed: [{ iid: "subs", version: "1.4.0" }], ...item }],
  });
  const own: Pick<AddonInstall, "iid" | "version" | "update" | "grant"> = { iid: "subs", version: "1.4.0", grant: grantOf() };

  it("is its last version, unless that one is approved already or may not be installed", () => {
    expect(offeredFor(viewOf("fresh"), own)?.update).toMatchObject({ version: "1.5.0", iid: "subs", from: "catalog" });
    expect(offeredFor(viewOf("fresh"), { ...own, update: { version: "1.5.0", state: "active" } })?.update).toBeUndefined();
    expect(offeredFor(viewOf("stale"), own)?.update).toBeUndefined();
    expect(offeredFor(viewOf("fresh", { against: { by: "catalog", code: "addon_revoked" } }), own)?.update).toBeUndefined();
    expect(offeredFor(viewOf("fresh"), { ...own, iid: "other" })).toBeUndefined();
  });

  it("is the same version again once the developer mode is over", () => {
    expect(offeredFor(viewOf("fresh"), own)?.again).toBeUndefined();
    expect(offeredFor(viewOf("fresh"), { ...own, grant: suspended("dev_mode") })?.again).toMatchObject({ version: "1.4.0", iid: "subs" });
  });
});

describe("a change of an update", () => {
  it("is told by its permission, in the unit of its budget", () => {
    const traffic = scope({ scope: "users:grant", limits: [{ name: "bytes_per_day", unit: "bytes", value: 0 }] });
    expect(changeText({ axis: "scope", scope: "users:grant" }, [traffic])).toBe("users:grant");
    expect(changeText({ axis: "limit", scope: "users:grant", item: "bytes_per_day", old: "0", new: String(1024 ** 3) }, [traffic])).toContain(`${budgetTitle("bytes_per_day")}: `);
    expect(changeText({ axis: "limit", scope: "users:grant", item: "bytes_per_day", old: "0", new: String(1024 ** 3) }, [traffic])).not.toContain(String(1024 ** 3));
    expect(changeText({ axis: "objects", scope: "users:read", old: "own", new: "all" }, [])).toBe(`users:read: ${objectsTitle("own")} → ${objectsTitle("all")}`);
    expect(changeText({ axis: "egress", item: "api.acme.dev:443" }, [])).toBe(`${t("addonInstall.axis.egress")}: api.acme.dev:443`);
    expect(changeText({ axis: "contacts", old: "30", new: "60" }, [])).toBe(`${t("addonInstall.axis.contacts")}: 30 → 60`);
    expect(changeText({ axis: "of_tomorrow", item: "x" }, [])).toBe("of_tomorrow: x");
  });
});
