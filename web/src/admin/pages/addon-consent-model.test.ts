import { describe, expect, it } from "vitest";
import { ApiError } from "../../api/client";
import { t } from "../../i18n";
import {
  answersFor,
  approvalOf,
  consentRefusalOf,
  errorPaths,
  isAnswered,
  looseChoices,
  NO_ANSWERS,
  NO_CHOICES,
  numberText,
  objectsChoice,
  pricesOf,
  readChoices,
  readNumber,
  scaleOf,
  withGiven,
  withScope,
  type Answers,
  type ConsentDraft,
  type ConsentScope,
  type ConsentWindow,
  type ScopeDraft,
} from "./addon-consent-model";

/** The window the panel gives for the example of the specification. A glob, not an import: tsc runs in the build of the image too, which has none of the panel's testdata. */
const REFERRALS = Object.values(import.meta.glob<ConsentWindow>("../../../../internal/panel/addons/v3consent/testdata/referrals.ru.json", { eager: true, import: "default" }))[0]!;
const GRANT = "users:grant";
const PAYMENTS = "billing.payments:read";

const windowOf = (scope: Partial<ConsentScope>, rest: Partial<ConsentWindow> = {}): ConsentWindow => ({
  ...REFERRALS,
  scopes: [{ scope: "s", title: "S", text: "", danger: "sens", optional: false, given: true, objects: "all", ...scope }],
  ...rest,
});
const draftOf = (s: ScopeDraft): ConsentDraft => withScope(NO_CHOICES, "s", s);

describe("the choices of a draft", () => {
  const LIMIT = { name: "bytes_per_day", title: "", unit: "bytes", value: 1024 ** 3, max: 2 * 1024 ** 3 };
  const PRICES = { name: "p", title: "", chosen: { RUB: { min: 100, max: 5050 } }, currencies: [{ code: "RUB", exp: 2 }, { code: "XTR", exp: 0 }] };

  it("are none while nothing is touched", () => {
    expect(readChoices(REFERRALS, NO_CHOICES)).toEqual({ choices: {}, errors: {} });
  });

  it.each<[string, Partial<ConsentScope>, ScopeDraft, object]>([
    ["another selector", {}, objectsChoice("contacts"), { objects: "contacts" }],
    ["a segment with a condition", {}, { objects: "segment", segment: { tariffs: [3] } }, { objects: "segment", segment: { tariffs: [3] } }],
    ["the conditions of the segment there is", { objects: "segment" }, { segment: { tags: ["vip"] } }, { segment: { tags: ["vip"] } }],
    ["annotations, which the window has no field for", { objects: "segment" }, { segment: { tags: [], annotations: { "x.acme.vip": "1" } } }, { segment: { tags: [], annotations: { "x.acme.vip": "1" } } }],
    ["no conditions once the segment is left", { objects: "segment" }, { segment: { tags: ["vip"] }, ...objectsChoice("contacts") }, { objects: "contacts" }],
    ["no class of fields", {}, { fields: [] }, { fields: [] }],
    ["a number in the unit of its bound", { limits: [LIMIT] }, { limits: { bytes_per_day: "0,5" } }, { limits: { bytes_per_day: 512 * 1024 ** 2 } }],
    ["a list", {}, { lists: { tariffs: [1, 2] } }, { lists: { tariffs: [1, 2] } }],
    ["prices in minor units, a currency left empty out", { ranges: [PRICES] }, { ranges: { p: { RUB: { min: "1", max: "99,5" }, XTR: { min: "", max: " " } } } }, { ranges: { p: { RUB: { min: 100, max: 9950 } } } }],
  ])("carry %s", (_, scope, draft, choice) => {
    expect(readChoices(windowOf(scope), draftOf(draft))).toEqual({ choices: { scopes: { s: choice } }, errors: {} });
  });

  it.each<[string, Partial<ConsentScope>, ScopeDraft, string]>([
    ["a segment without conditions", {}, objectsChoice("segment"), errorPaths.segment("s")],
    ["a segment whose lists are emptied", { objects: "segment", segment: { tariffs: [1] } }, { segment: { tariffs: [], tags: [] } }, errorPaths.segment("s")],
    ["more than the addon asks", { limits: [LIMIT] }, { limits: { bytes_per_day: "2.1" } }, errorPaths.limit("s", "bytes_per_day")],
    ["no number", { limits: [LIMIT] }, { limits: { bytes_per_day: "" } }, errorPaths.limit("s", "bytes_per_day")],
    ["one bound of a price", { ranges: [PRICES] }, { ranges: { p: { XTR: { min: "5", max: "" } } } }, errorPaths.range("s", "p", "XTR")],
    ["bounds the wrong way round", { ranges: [PRICES] }, { ranges: { p: { RUB: { min: "5", max: "4.99" } } } }, errorPaths.range("s", "p", "RUB")],
  ])("refuse %s", (_, scope, draft, path) => {
    expect(Object.keys(readChoices(windowOf(scope), draftOf(draft)).errors)).toEqual([path]);
  });

  it("name every optional scope that is not given, and leave the choices of those out", () => {
    const limited = withScope(NO_CHOICES, PAYMENTS, objectsChoice("segment"));
    const denied = withGiven(REFERRALS, limited, PAYMENTS, false);
    expect(readChoices(REFERRALS, denied)).toEqual({ choices: { denied: [PAYMENTS] }, errors: {} });
    expect(readChoices(REFERRALS, withGiven(REFERRALS, NO_CHOICES, PAYMENTS, true)).choices).toEqual({ denied: [] });
    // One the window came without stays so when another is taken away.
    const w: ConsentWindow = { ...REFERRALS, scopes: REFERRALS.scopes.map((s) => (s.scope === GRANT ? { ...s, optional: true, given: false } : s)) };
    expect(withGiven(w, NO_CHOICES, PAYMENTS, false).denied).toEqual([GRANT, PAYMENTS]);
  });

  it("hold the window of contacts to what the addon asks", () => {
    const of = (contacts: string) => readChoices(REFERRALS, { ...NO_CHOICES, contacts });
    expect(of("30").choices).toEqual({ contacts_window_days: 30 });
    for (const text of ["0", "366", "", "1.5"]) expect(Object.keys(of(text).errors)).toEqual([errorPaths.contacts]);
  });

  it("show the prices there are as they are entered", () => {
    expect(pricesOf(PRICES, {})).toEqual({ RUB: { min: "1", max: "50.5" } });
  });
});

describe("a number of a budget", () => {
  it.each([
    [0, "days", 30, "0"],
    [10050, "minor_currency", 20000, "100.5"],
    [5, "minor_currency", 20000, "0.05"],
    [3 * 1024 ** 3, "bytes", 5 * 1024 ** 3, "3"],
    [512, "bytes", 1000, "512"],
  ])("%d %s of %d is entered as %s and read back", (n, unit, max, text) => {
    const scale = scaleOf({ unit, max });
    expect(numberText(n, scale)).toBe(text);
    expect(readNumber(text, scale)).toBe(n);
  });

  it("takes its bound as it is shown, rounded as it is", () => {
    const max = 1_000_500_000; // 0.9318 GiB, shown in MiB
    const l = { name: "b", title: "", unit: "bytes", value: 0, max };
    const text = numberText(max, scaleOf(l));
    expect(readChoices(windowOf({ limits: [l] }), draftOf({ limits: { b: text } }))).toEqual({ choices: { scopes: { s: { limits: { b: max } } } }, errors: {} });
  });

  it("is none for what a person did not mean as one", () => {
    for (const text of ["", "-1", "1e3", "0x10", "1.234", "9999999999999999"]) expect(readNumber(text, { decimals: 2 })).toBeNull();
  });
});

describe("the approval", () => {
  const said: Answers = { ack: true, password: "pw", totp: "" };

  it("goes with the hash and the choices of the window that was shown", () => {
    expect(JSON.parse(JSON.stringify(approvalOf(REFERRALS, { denied: [PAYMENTS] }, said)))).toEqual({ consent_sha256: REFERRALS.consent_sha256, choices: { denied: [PAYMENTS] }, ack: true, password: "pw" });
  });

  it("decides on the data left only once the panel has asked", () => {
    expect(approvalOf(REFERRALS, {}, { ...said, kept: "discard" }).discard_data).toBeUndefined();
    expect(approvalOf(REFERRALS, {}, { ...said, left: "acme", kept: "discard" })).toMatchObject({ discard_data: true, transfer_data: undefined });
    expect(approvalOf(REFERRALS, {}, { ...said, left: "acme", kept: "transfer" })).toMatchObject({ discard_data: undefined, transfer_data: "acme" });
  });

  it("takes the bot from its holder only by the admin's word, once the panel has asked", () => {
    expect(approvalOf(REFERRALS, {}, { ...said, takeHolder: true }).take_holder).toBeUndefined();
    expect(approvalOf(REFERRALS, {}, { ...said, holder: "helper" }).take_holder).toBeUndefined();
    expect(approvalOf(REFERRALS, {}, { ...said, holder: "helper", takeHolder: true }).take_holder).toBe(true);
  });

  it("asks nothing of the holder once the admin does not give the addon the bot", () => {
    const w = windowOf({ scope: "bot:holder", optional: true });
    const asked: Answers = { ...said, holder: "helper", takeHolder: false };
    expect(isAnswered(w, answersFor(w, NO_CHOICES, asked), true)).toBe(false);
    const kept = answersFor(w, withGiven(w, NO_CHOICES, "bot:holder", false), { ...asked, takeHolder: true });
    expect(isAnswered(w, kept, true)).toBe(true);
    expect(approvalOf(w, {}, kept).take_holder).toBeUndefined();
  });

  it.each<[string, Partial<ConsentWindow>, Partial<Answers>, boolean, boolean]>([
    ["all is said", {}, {}, true, true],
    ["a segment waits for conditions", { ready: false }, {}, true, false],
    ["the code is not acknowledged", {}, { ack: false }, true, false],
    ["nobody asks for the word on the code", { requires_ack: false }, { ack: false }, true, true],
    ["the password is asked for", {}, { password: "" }, true, false],
    ["no password is asked for", {}, { password: "" }, false, true],
    ["the data left wait for a decision", {}, { left: "acme" }, true, false],
    ["the bot waits to be taken", {}, { holder: "helper", takeHolder: false }, true, false],
  ])("where %s", (_, w, a, withPassword, want) => {
    expect(isAnswered({ ...REFERRALS, ...w }, { ...NO_ANSWERS, ...said, ...a }, withPassword)).toBe(want);
  });
});

describe("a refusal", () => {
  const refused = (status: number, detail: string, errors: object[] = []) => consentRefusalOf(new ApiError(status, { detail, errors }));

  it("stands at the choice it is of, or over the form where that has no control", () => {
    const { choices, text } = refused(422, "validation", [{ location: "body.choices.scopes.users:grant.segment", message: "segment_required" }]);
    expect(choices).toEqual({ [errorPaths.segment(GRANT)]: t("errors.api.segment_required") });
    expect(text).toBeUndefined();
    expect(looseChoices(choices, REFERRALS)).toEqual([]);
    expect(looseChoices({ denied: "no", "scopes.gone:read": "gone" }, REFERRALS)).toEqual(["no", "gone"]);
  });

  it("asks about the data of a removed addon by its id", () => {
    expect(refused(422, "validation", [{ location: "body.transfer_data", message: "addon_not_confirmed", value: "acme-1" }])).toMatchObject({ left: "acme-1" });
    expect(refused(422, "validation", [{ location: "body.transfer_data", message: "choice_invalid" }])).toMatchObject({ text: t("errors.api.choice_invalid") });
  });

  it("asks about the bot another addon holds", () => {
    const { holder, text } = refused(409, "holder_taken", [{ location: "iid", message: "holder_taken", value: "helper" }]);
    expect({ holder, text }).toEqual({ holder: "helper", text: undefined });
  });

  it("tells what to do with a stopped addon, which takes the bot from nobody", () => {
    expect(refused(409, "addon_state", [{ location: "iid", message: "addon_state", value: "stopped" }]).text).toBe(t("addonConsent.stopped"));
  });

  it("tells a window that is no longer the one shown", () => {
    const { changed, text } = refused(409, "permissions_changed");
    expect({ changed, text }).toEqual({ changed: true, text: undefined });
  });

  it("names what of the manifest it is about, and says a code's own words for a 503", () => {
    expect(refused(422, "manifest_invalid", [{ location: "pointer", message: "manifest_invalid", value: "/version" }])).toMatchObject({ about: "/version", text: t("errors.api.manifest_invalid") });
    expect(refused(503, "catalog_stale").text).toBe(t("errors.api.catalog_stale"));
  });

  it("of the password stands at its field", () => {
    expect(refused(422, "validation", [{ location: "body.password", message: "wrong_password" }]).reauth.password).toBeDefined();
  });
});
