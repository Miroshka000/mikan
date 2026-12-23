import { describe, expect, it } from "vitest";
import { ApiError } from "../../api/client";
import { t } from "../../i18n";
import {
  draftOfSettings,
  errorOf,
  errorsAfter,
  formOf,
  hintsOf,
  hostUse,
  kindOf,
  looseOf,
  readForm,
  refusalOf,
  shownValue,
  withDraft,
  type AddonSettings,
  type Draft,
  type DraftFields,
  type SettingField,
  type SettingFields,
} from "./addon-settings-v3-model";

/** The form of the manifest the panel's own tests read. A glob, not an import: tsc runs in the build of the image too, which has no testdata. */
const { settings: fullForm } = Object.values(import.meta.glob<{ settings: unknown }>("../../../../testdata/addons-v3/manifests/valid/full.json", { eager: true, import: "default" }))[0]!;

const viewOf = (form: unknown, edit: Partial<AddonSettings> = {}): AddonSettings => ({ form, values: {}, secrets: {}, rev: 0, builds: "", verified: "ok", problems: [], ...edit });
const code = (name: "required" | "type" | "too_small" | "too_big" | "too_short" | "too_long" | "too_few" | "too_many" | "email" | "url" | "host" | "https" | "port" | "unavailable") => t(`errors.api.setting_${name}`);

/** What a form of the one field x makes of what its control holds. */
const read = (f: SettingField, draft: Draft, required = false) => {
  const { values, errors } = readForm({ properties: { x: f }, required: required ? ["x"] : [] }, { x: draft });
  return { value: values.x, errors };
};

describe("the manifest with every kind of field", () => {
  const form = formOf(viewOf(fullForm))!;

  it("has a control for each, in the author's order", () => {
    expect(Object.entries(form.properties!).map(([name, f]) => `${name} ${kindOf(f)}`)).toEqual([
      "bonus_days number",
      "share number",
      "welcome text",
      "contact text",
      "notify flag",
      "mode choice",
      "gift_tariff pick",
      "crm_host text",
      "status_url text",
      "menu_hosts list",
      "quiet group",
      "account_sid text",
      "region choice",
      "key_id text",
    ]);
  });

  it("starts from the defaults and sends no empty field", () => {
    const draft = draftOfSettings(viewOf(fullForm));
    expect(readForm(form, { ...draft, welcome: "Hi" })).toEqual({ values: { bonus_days: 7, welcome: "Hi", notify: false }, errors: {} });
  });

  it("gives back what is saved", () => {
    const values = { bonus_days: 3, share: 0.25, welcome: " Hi", notify: true, mode: 3, gift_tariff: 12, menu_hosts: ["a.example", "b.example"], quiet: { from: "22:00" } };
    const view = viewOf(fullForm, { values, rev: 4 });
    expect(readForm(form, draftOfSettings(view))).toEqual({ values, errors: {} });
  });
});

it("a chat is picked by its id, a negative number", () => {
  const f: SettingField = { type: "integer", "x-mikan-ref": "chat" };
  expect(kindOf(f)).toBe("pick");
  expect(read(f, "-1001234567890")).toEqual({ value: -1001234567890, errors: {} });
});

describe("the defaults of a form saved before", () => {
  const form: SettingFields = {
    properties: {
      emptied: { type: "string", default: "a" },
      brought: { type: "string", default: "b" },
      flag: { type: "boolean", default: true },
      left_out: { type: "object", properties: { on: { type: "boolean", default: true }, name: { type: "string" } }, required: ["name"] },
    },
    required: ["brought"],
  };

  it("fill a required field a new version brought and a flag, not a field the admin emptied", () => {
    const draft = draftOfSettings(viewOf(form, { rev: 1 }));
    expect(draft).toEqual({ emptied: "", brought: "b", flag: true, left_out: { on: true, name: "" } });
    expect(readForm(form, draft)).toEqual({ values: { brought: "b", flag: true }, errors: {} });
  });
});

describe("a group of flags", () => {
  const form: SettingFields = {
    properties: { notify: { type: "object", properties: { sales: { type: "boolean", default: true }, errors: { type: "boolean", default: true }, digest: { type: "boolean" } } } },
  };

  it.each<[string, Record<string, boolean> | undefined, DraftFields, unknown]>([
    ["left as the addon has it is left out", undefined, {}, undefined],
    ["switched off is sent", undefined, { sales: false, errors: false }, { sales: false, errors: false, digest: false }],
    ["saved as switched off stays so", { sales: false, errors: false, digest: false }, {}, { sales: false, errors: false, digest: false }],
    ["with one switched on is sent", undefined, { digest: true }, { sales: true, errors: true, digest: true }],
  ])("%s", (_, saved, edits, notify) => {
    const { notify: draft } = draftOfSettings(viewOf(form, { rev: 1, values: saved ? { notify: saved } : {} }));
    expect(readForm(form, { notify: { ...(draft as DraftFields), ...edits } })).toEqual({ values: notify ? { notify } : {}, errors: {} });
  });
});

describe("a value", () => {
  it.each<[string, SettingField, Draft, unknown]>([
    ["a decimal comma", { type: "number" }, " 12,5 ", 12.5],
    ["a decimal comma that parts no thousands", { type: "number" }, "0,125", 0.125],
    ["a number as the form itself writes it", { type: "number" }, "1.125", 1.125],
    ["an integer with its sign", { type: "integer" }, "-10000", -10000],
    ["an address without the spaces around", { type: "string", format: "email" }, " a@b.example ", "a@b.example"],
    ["a text as typed", { type: "string" }, " a ", " a "],
    ["the option, not its place", { enum: ["3", 3] }, "1", 3],
    ["an id of an object as the field's type has it", { type: "string", "x-mikan-ref": "node" }, "5", "5"],
    ["an id that is a number", { type: "integer", "x-mikan-ref": "node" }, "5", 5],
    ["characters counted whole", { type: "string", maxLength: 1 }, "😀", "😀"],
    ["an open address on a port of the field", { type: "string", format: "url", "x-mikan-egress": true, "x-mikan-egress-ports": [8443] }, "https://a.example:8443/x", "https://a.example:8443/x"],
    ["http where nothing opens", { type: "string", format: "url" }, "http://a.example", "http://a.example"],
  ])("is taken: %s", (_, f, draft, value) => {
    expect(read(f, draft)).toEqual({ value, errors: {} });
  });

  it.each<[string, SettingField, Draft, Record<string, string>]>([
    ["nothing in a required field", { type: "string" }, "", { x: code("required") }],
    ["no number", { type: "number" }, "0x10", { x: code("type") }],
    ["a fraction for an integer", { type: "integer" }, "1.5", { x: code("type") }],
    ["thousands parted by a comma", { type: "integer" }, "10,000", { x: t("addonSettings.grouped") }],
    ["thousands parted by a point", { type: "integer" }, "10.000", { x: code("type") }],
    ["a comma that may part thousands", { type: "number" }, "10,000", { x: t("addonSettings.grouped") }],
    ["an integer JavaScript would change", { type: "integer" }, "9007199254740993", { x: code("type") }],
    ["a number below its bound", { type: "integer", minimum: 1 }, "0", { x: code("too_small") }],
    ["a number above its bound", { type: "number", maximum: 0.5 }, "0.6", { x: code("too_big") }],
    ["a short text", { type: "string", minLength: 2 }, "a", { x: code("too_short") }],
    ["a long text", { type: "string", maxLength: 2 }, "abc", { x: code("too_long") }],
    ["no email", { type: "string", format: "email" }, "a", { x: code("email") }],
    ["no address", { type: "string", format: "url" }, "javascript:alert(1)", { x: code("url") }],
    ["an address for a host", { type: "string", format: "host" }, "https://a.example", { x: code("host") }],
    ["http where the host opens", { type: "string", format: "url", "x-mikan-links": true }, "http://a.example", { x: code("https") }],
    ["a port that is not open", { type: "string", format: "url", "x-mikan-egress": true }, "https://a.example:8443", { x: code("port") }],
    ["an object the panel has no picker for", { type: "integer", "x-mikan-ref": "segment" }, "", { x: code("unavailable") }],
    ["too few rows", { type: "array", minItems: 1, items: { type: "string" } }, [], { x: code("too_few") }],
    ["too many rows, one of them empty", { type: "array", maxItems: 1, items: { type: "string" } }, ["a", ""], { x: code("too_many"), "x[1]": code("required") }],
    ["a field of an object in a list", { type: "array", items: { type: "object", properties: { n: { type: "integer" } } } }, [{ n: "a" }], { "x[0].n": code("type") }],
  ])("is refused at its place: %s", (_, f, draft, errors) => {
    expect(read(f, draft, true).errors).toEqual(errors);
  });

  it("is not asked for in an object left out, and is in one begun", () => {
    const f: SettingField = { type: "object", properties: { from: { type: "string" }, to: { type: "string" } }, required: ["from"] };
    expect(read(f, { from: "", to: "" })).toEqual({ value: undefined, errors: {} });
    expect(read(f, { from: "", to: "8:00" }).errors).toEqual({ "x.from": code("required") });
  });
});

it("a field named as a member of any object is a field like others", () => {
  const form: SettingFields = { properties: { constructor: { type: "string" } as SettingField }, required: [] };
  const draft = draftOfSettings(viewOf(form));
  expect(draft.constructor).toBe("");
  expect(readForm(form, draft)).toEqual({ values: {}, errors: {} });
  expect(errorOf({}, "constructor")).toBeUndefined();
});

it("a change goes to its place alone and takes the errors it answers", () => {
  const draft: DraftFields = { a: [{ b: "1" }, { b: "2" }], c: "3" };
  expect(withDraft(draft, ["a", 1, "b"], "4")).toEqual({ a: [{ b: "1" }, { b: "4" }], c: "3" });
  const errors = { "": "form", a: "list", "a[0].b": "first", "a[1].b": "second", c: "other" };
  expect(errorsAfter(errors, "a[1].b")).toEqual({ "a[0].b": "first", c: "other" });
});

describe("a refusal of the panel", () => {
  const refusal = (status: number, detail: string, ...errors: { location: string; message: string; value?: unknown }[]) => refusalOf(new ApiError(status, { detail, errors }));

  it("stands at its fields, and each host of a list waits for approval", () => {
    const got = refusal(422, "validation", { location: "body.values.menu_hosts", message: "host_not_approved", value: "a.example" }, { location: "body.values.menu_hosts", message: "host_not_approved", value: "b.example" });
    expect(got.hosts).toEqual([
      { field: "menu_hosts", host: "a.example" },
      { field: "menu_hosts", host: "b.example" },
    ]);
    expect(got.errors.menu_hosts).toContain("b.example");
    expect(got.byAddon).toBe(false);
  });

  it("of the addon has the addon's words, and the panel's where it has none", () => {
    const got = refusal(422, "validation", { location: "body.values.crm_host", message: "addon_problem", value: { code: "x", message: { en: "No answer", ru: "Нет ответа" } } }, { location: "body.values", message: "addon_problem" });
    expect(got.byAddon).toBe(true);
    expect(got.errors).toEqual({ crm_host: "Нет ответа", "": t("errors.api.addon_problem") });
  });

  it("of the password is the approval's, not the form's", () => {
    expect(refusal(422, "validation", { location: "body.password", message: "wrong_password" })).toMatchObject({ errors: {}, reauth: { password: t("errors.api.wrong_password") } });
  });

  it("tells settings saved meanwhile from a failure of another kind", () => {
    expect(refusal(409, "settings_changed").changed).toBe(true);
    expect(refusalOf(new Error("x"))).toEqual({ errors: {}, hosts: [], byAddon: false, reauth: {}, changed: false });
  });

  it("with no field to stand at is said over the form", () => {
    const of: SettingFields = { properties: { a: { type: "array", items: { type: "string" } } } };
    expect(looseOf(of, [], { a: ["x"] }, { "": "form", "a[0]": "row", "a[1]": "no row", b: "no field" })).toEqual(["form", "no row", "no field"]);
  });
});

it("a host opens to what the list and its items say together", () => {
  const list: SettingField = { type: "array", "x-mikan-egress": true, items: { type: "string", format: "host", "x-mikan-egress": true, "x-mikan-egress-ports": [8443], "x-mikan-links": true } };
  expect(hostUse(list)).toEqual({ ports: [443, 8443], links: true });
  expect(hostUse({ type: "string", format: "host" })).toEqual({ ports: [], links: false });
});

it("the author's values are shown as one short plain line", () => {
  expect(shownValue("a\u202Eb\nc")).toBe("ab c");
  expect(shownValue("")).toBe(t("addonSettings.emptyValue"));
  expect([...shownValue("я".repeat(5000))]).toHaveLength(121);
  expect(hintsOf({ type: "string", default: "\u202Ea" })).toEqual([t("addons.form.byDefault", { value: "a" })]);
});
