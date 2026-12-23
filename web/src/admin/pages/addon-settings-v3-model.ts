// The settings form of an addon of protocol v3 apart from its look: the subset of JSON Schema its
// manifest writes it in (docs addons-v3/manifest), what the controls hold, the values a save sends
// and where the panel's refusal stands. The panel checks every value again and has the last word.
import { ApiError, type Schemas } from "../../api/client";
import { t } from "../../i18n";
import { under } from "../../lib/fields";
import { localized } from "../../lib/localized";
import { plainLine } from "../../lib/plain-text";

export type AddonSettings = Schemas["AddonSettingsView"];
type AddonProblem = Schemas["AddonProblemView"];

/** A field of the form as the manifest writes it, a field of an object in it, or the items of an array. */
export type SettingField = {
  /** None: the value is one of enum. */
  type?: "string" | "integer" | "number" | "boolean" | "array" | "object";
  enum?: (string | number)[];
  title?: Record<string, string>;
  description?: Record<string, string>;
  default?: unknown;
  minimum?: number;
  maximum?: number;
  minLength?: number;
  maxLength?: number;
  minItems?: number;
  maxItems?: number;
  /** RE2, searched for in the value. Shown and never run here: see hintsOf. */
  pattern?: string;
  format?: "url" | "email" | "host";
  items?: SettingField;
  properties?: Record<string, SettingField>;
  required?: string[];
  "x-mikan-ref"?: string;
  "x-mikan-egress"?: boolean;
  "x-mikan-egress-ports"?: number[];
  "x-mikan-links"?: boolean;
};

/** The fields of a form or of an object in it, in the author's order. */
export type SettingFields = Pick<SettingField, "properties" | "required">;

/** The form of the answer, null for an addon with secrets alone. The panel has checked it against its schema. */
export function formOf(view: AddonSettings): SettingFields | null {
  return typeof view.form === "object" ? (view.form as SettingFields | null) : null;
}

/** The objects of the panel a field picks from. */
export type RefKind = "tariff" | "group" | "folder" | "node" | "inbound";
/** The kinds the panel has nothing to pick from yet: segments as objects and chats come later. */
const UNAVAILABLE_REFS = ["segment", "chat"];

/** The kind of a field's control. */
type Kind = "unavailable" | "list" | "group" | "choice" | "flag" | "pick" | "number" | "text";

export function kindOf(f: SettingField): Kind {
  const ref = f["x-mikan-ref"];
  if (ref && UNAVAILABLE_REFS.includes(ref)) return "unavailable";
  if (f.type === "array") return kindOf(itemOf(f)) === "unavailable" ? "unavailable" : "list";
  if (f.type === "object") return "group";
  if (f.enum) return "choice";
  if (f.type === "boolean") return "flag";
  if (ref) return "pick";
  return f.type === "integer" || f.type === "number" ? "number" : "text";
}

const HTTPS_PORT = 443;
const portsOf = (f: SettingField): number[] => (f["x-mikan-egress"] ? (f["x-mikan-egress-ports"] ?? [HTTPS_PORT]) : []);

/** The items of an array as fields of their own: what the array says of each (an object of the panel, a host to open) holds for them. */
export function itemOf(list: SettingField): SettingField {
  const item = list.items ?? {};
  return {
    ...item,
    "x-mikan-ref": item["x-mikan-ref"] ?? list["x-mikan-ref"],
    "x-mikan-egress": item["x-mikan-egress"] || list["x-mikan-egress"],
    "x-mikan-egress-ports": [...new Set([...portsOf(list), ...portsOf(item)])],
    "x-mikan-links": item["x-mikan-links"] || list["x-mikan-links"],
  };
}

/** A member the object has of its own. A field may be named "constructor", which any object has. */
function own<T>(object: Readonly<Record<string, T>> | undefined, name: string): T | undefined {
  return object && Object.hasOwn(object, name) ? object[name] : undefined;
}

export const fieldsOf = (of: SettingFields): [string, SettingField][] => Object.entries(of.properties ?? {});
export const isRequired = (of: SettingFields, name: string): boolean => of.required?.includes(name) ?? false;

/**
 * What a control holds: a flag, the typed text (of a choice, the place of the value in enum; of an
 * object of the panel, its id), the rows of a list, the fields of an object.
 */
export type Draft = string | boolean | Draft[] | { [name: string]: Draft };
export type DraftFields = Record<string, Draft>;

/** The way to a value of the form: names of fields and places in lists. */
export type Way = readonly (string | number)[];

/** The way as the panel's refusals write it: menu_hosts[2]. */
export function pathOf(way: Way): string {
  return way.reduce<string>((path, step) => (typeof step === "number" ? `${path}[${step}]` : path ? `${path}.${step}` : step), "");
}

export function withDraft(draft: Draft, way: Way, value: Draft): Draft {
  const [step, ...rest] = way;
  if (step === undefined) return value;
  if (Array.isArray(draft)) return draft.map((row, i) => (i === step ? withDraft(row, rest, value) : row));
  const fields = draft as DraftFields;
  return { ...fields, [step]: withDraft(own(fields, String(step)) ?? "", rest, value) };
}

/**
 * Which defaults of the author fill a field without a value. all: nothing was saved yet. flags: a
 * field the admin emptied stays empty. none: an object the admin left out stays out. A flag has no
 * empty state, so in any case it shows what the addon goes by.
 */
type Defaults = "all" | "flags" | "none";

/** What a new row of a list or a new form starts with. */
export const newDraft = (f: SettingField): Draft => draftOf(f, undefined, "all");

function draftOf(f: SettingField, saved: unknown, defaults: Defaults): Draft {
  const kind = kindOf(f);
  const byDefault = defaults === "all" || kind === "flag";
  const value = saved ?? (byDefault ? f.default : undefined);
  switch (kind) {
    case "unavailable":
      return "";
    case "flag":
      return value === true;
    case "list":
      return Array.isArray(value) ? value.map((item) => draftOf(itemOf(f), item, "flags")) : [];
    case "group":
      return draftFields(f, value as Record<string, unknown> | undefined, value == null && defaults !== "all" ? "none" : defaults);
    case "choice": {
      const at = f.enum?.findIndex((option) => option === value) ?? -1;
      return at < 0 ? "" : String(at);
    }
  }
  return typeof value === "string" || typeof value === "number" ? String(value) : "";
}

function draftFields(of: SettingFields, saved: Record<string, unknown> | undefined, defaults: Defaults): DraftFields {
  return Object.fromEntries(
    fieldsOf(of).map(([name, f]) => {
      // A required field without a value is one a new version of the addon brought.
      const how = defaults !== "none" && isRequired(of, name) ? "all" : defaults;
      return [name, draftOf(f, own(saved, name), how)];
    }),
  );
}

/** The form as what is saved fills it in. */
export function draftOfSettings(view: AddonSettings): DraftFields {
  return draftFields(formOf(view) ?? {}, view.values, view.rev === 0 ? "all" : "flags");
}

/** The problems the form finds before the panel does, by the panel's codes (setting_…); grouped is the form's own. */
type ProblemCode = "grouped" | "required" | "type" | "too_small" | "too_big" | "too_short" | "too_long" | "too_few" | "too_many" | "email" | "url" | "host" | "https" | "port" | "unavailable";

/** What is wrong with values, by their paths, in words. */
export type FormErrors = Record<string, string>;

/** Where the error of a secret stands among those of the form: a path no field of the form has. */
export const secretPath = (name: string): string => `secret:${name}`;

/** The error at a path. */
export const errorOf = (errors: Readonly<FormErrors>, path: string): string | undefined => own(errors, path);

type Reading = { values: Record<string, unknown>; errors: FormErrors };

/** The values of a filled-in form as a save sends them, a field left empty not among them, and what is wrong with them. */
export function readForm(of: SettingFields, draft: DraftFields): Reading {
  const errors: FormErrors = {};
  const values = readFields(of, draft, [], (way, code) => {
    errors[pathOf(way)] = t(code === "grouped" ? "addonSettings.grouped" : `errors.api.setting_${code}`);
  });
  return { values, errors };
}

type Report = (way: Way, code: ProblemCode) => void;

function readFields(of: SettingFields, draft: DraftFields, way: Way, report: Report): Record<string, unknown> {
  const values: Record<string, unknown> = {};
  for (const [name, f] of fieldsOf(of)) {
    const value = readValue(f, own(draft, name) ?? "", isRequired(of, name), [...way, name], report);
    if (value !== undefined) values[name] = value;
  }
  return values;
}

/** The value of a control, undefined for one left empty. */
function readValue(f: SettingField, draft: Draft, required: boolean, way: Way, report: Report): unknown {
  const kind = kindOf(f);
  if (kind === "flag") return draft === true;
  if (isBlank(f, draft) && !(required && (kind === "list" || kind === "group"))) {
    if (required) report(way, kind === "unavailable" ? "unavailable" : "required");
    return undefined;
  }
  if (kind === "list") return readList(f, draft as Draft[], way, report);
  if (kind === "group") return readFields(f, draft as DraftFields, way, report);
  const text = textOf(f, draft);
  if (kind === "choice") return f.enum?.[Number(text)];
  if (kind === "pick") return f.type === "string" ? text : Number(text);
  const [value, problem] = kind === "number" ? readNumber(f, text) : [text, textProblem(f, text)];
  if (problem) report(way, problem);
  return value;
}

/**
 * Nothing is filled in. So is an object whose flags all stand as the addon has them without it: one
 * switched the other way is the admin's word, and is sent.
 */
function isBlank(f: SettingField, draft: Draft): boolean {
  if (Array.isArray(draft)) return draft.length === 0;
  if (typeof draft === "object") return fieldsOf(f).every(([name, field]) => isBlank(field, own(draft, name) ?? ""));
  return typeof draft === "boolean" ? draft === (f.default === true) : textOf(f, draft) === "";
}

/** The typed text: spaces around an address, a host or a number are no part of it. */
function textOf(f: SettingField, draft: Draft): string {
  const text = typeof draft === "string" ? draft : "";
  return f.format || kindOf(f) === "number" ? text.trim() : text;
}

function readList(f: SettingField, rows: Draft[], way: Way, report: Report): unknown[] {
  const count = boundsProblem(rows.length, f.minItems, f.maxItems, "too_few", "too_many");
  if (count) report(way, count);
  const item = itemOf(f);
  // An empty row is said to be one, not dropped: the panel names a wrong row by its place.
  return rows.map((row, i) => readValue(item, row, true, [...way, i], report));
}

function boundsProblem<Low extends ProblemCode, High extends ProblemCode>(n: number, min: number | undefined, max: number | undefined, low: Low, high: High): Low | High | undefined {
  if (min !== undefined && n < min) return low;
  return max !== undefined && n > max ? high : undefined;
}

const INTEGER = /^[-+]?\d+$/;
const NUMBER = /^[-+]?(\d+[.,]?\d*|[.,]\d+)(e[-+]?\d+)?$/i;
/** Thousands set apart: "10,000" is ten thousand to one admin and ten to another. */
const GROUPED = /^[-+]?[1-9]\d{0,2}([,\s]\d{3})+$/;

/** A number as people type it, "12,5" too. An integer JavaScript does not hold exactly is no value: the panel would get another. */
function readNumber(f: SettingField, text: string): [number | undefined, ProblemCode | undefined] {
  if (GROUPED.test(text)) return [undefined, "grouped"];
  const isInteger = f.type === "integer";
  const n = Number(text.replace(",", "."));
  if (!(isInteger ? INTEGER : NUMBER).test(text) || !Number.isFinite(n) || (isInteger && !Number.isSafeInteger(n))) return [undefined, "type"];
  return [n, boundsProblem(n, f.minimum, f.maximum, "too_small", "too_big")];
}

function textProblem(f: SettingField, text: string): ProblemCode | undefined {
  // The panel counts characters, not the halves of JavaScript's strings.
  const length = boundsProblem([...text].length, f.minLength, f.maxLength, "too_short", "too_long");
  if (length) return length;
  if (f.format === "email") return /^[^\s@]+@[^\s@]+$/.test(text) ? undefined : "email";
  if (f.format === "host") return /^[^\s:/@]+$/.test(text) ? undefined : "host";
  return f.format === "url" ? urlProblem(f, text) : undefined;
}

function urlProblem(f: SettingField, text: string): ProblemCode | undefined {
  const url = addressOf(text);
  if (!url) return "url";
  if (!f["x-mikan-egress"] && !f["x-mikan-links"]) return undefined;
  if (url.protocol !== "https:") return "https";
  return f["x-mikan-egress"] && !portsOf(f).includes(url.port ? Number(url.port) : HTTPS_PORT) ? "port" : undefined;
}

/** An http or https address written whole, which new URL() alone does not ask for. */
function addressOf(text: string): URL | undefined {
  if (!/^https?:\/\/[^\s/?#]/i.test(text)) return undefined;
  try {
    return new URL(text);
  } catch {
    return undefined; // no address
  }
}

/** The errors without those a change at a path answers: its own, of what is in it, and of what it is in. */
export function errorsAfter(errors: Readonly<FormErrors>, path: string): FormErrors {
  return Object.fromEntries(Object.entries(errors).filter(([at]) => at !== "" && !under(at, path) && !under(path, at)));
}

/** The errors no control of the form shows: of the form as a whole, or of a field or a secret (their names) it has not. */
export function looseOf(of: SettingFields, secrets: readonly string[], draft: DraftFields, errors: Readonly<FormErrors>): string[] {
  const shown = new Set<string>(secrets.map(secretPath));
  const visit = (f: SettingField, at: Draft, way: Way) => {
    shown.add(pathOf(way));
    const kind = kindOf(f);
    if (kind === "list") (at as Draft[]).forEach((row, i) => visit(itemOf(f), row, [...way, i]));
    if (kind === "group") for (const [name, field] of fieldsOf(f)) visit(field, own(at as DraftFields, name) ?? "", [...way, name]);
  };
  for (const [name, f] of fieldsOf(of)) visit(f, own(draft, name) ?? "", [name]);
  return Object.entries(errors).flatMap(([at, text]) => (shown.has(at) ? [] : [text]));
}

/** A host that waits for the admin's word, by the field of the form he entered it in. */
export type WaitingHost = { field: string; host: string };

/** What a refused save says: at the fields, of the hosts to approve, of the password that approves them. */
export type Refusal = {
  errors: FormErrors;
  hosts: WaitingHost[];
  /** The addon itself does not take the values: they can be saved all the same. */
  byAddon: boolean;
  reauth: { password?: string; totp?: string };
  /** What was saved, or the addon's version, is not what the form was opened with. */
  changed: boolean;
};

const VALUES = "values";
const SECRETS = "secrets";

/** The place in the form of a field of the save's body, undefined for one that is neither a value nor a secret. */
function placeOf(field: string): string | undefined {
  if (under(field, VALUES)) return field.slice(VALUES.length).replace(/^\./, "");
  return under(field, SECRETS) ? secretPath(field.slice(SECRETS.length + 1)) : undefined;
}

export function refusalOf(e: unknown): Refusal {
  const refusal: Refusal = { errors: {}, hosts: [], byAddon: false, reauth: {}, changed: false };
  if (!(e instanceof ApiError)) return refusal;
  refusal.changed = e.detail === "settings_changed";
  for (const { field, code, value, text } of e.refusals) {
    if (field === "password" || field === "totp") refusal.reauth[field] = text;
    const path = placeOf(field);
    if (path === undefined) continue;
    if (code === "host_not_approved" && typeof value === "string") refusal.hosts.push({ field: path, host: value });
    if (code === "addon_problem") refusal.byAddon = true;
    const said = code === "addon_problem" ? problemText(value as AddonProblem | undefined) : text;
    const before = own(refusal.errors, path);
    refusal.errors[path] = before ? `${before} ${said}` : said;
  }
  return refusal;
}

/** An addon's words of a problem, cleaned by the panel; one that said nothing has the panel's. */
export function problemText(problem: Pick<AddonProblem, "message"> | undefined): string {
  return localized(problem?.message, t("errors.api.addon_problem"));
}

/** What the host of a field opens to: the addon, on its ports, and the links of the bot's messages. */
export type HostUse = { ports: number[]; links: boolean };

export function hostUse(f: SettingField | undefined): HostUse {
  if (!f) return { ports: [], links: false };
  if (f.type === "array") return hostUse(itemOf(f));
  const inside = fieldsOf(f).map(([, field]) => hostUse(field));
  return { ports: [...new Set([...portsOf(f), ...inside.flatMap((use) => use.ports)])], links: !!f["x-mikan-links"] || inside.some((use) => use.links) };
}

export const fieldOf = (of: SettingFields | null, name: string): SettingField | undefined => own(of?.properties, name);
export const titleOf = (f: SettingField | undefined, name: string): string => localized(f?.title, name);

/** The author's own value is shown as one line of at most this many characters. */
const SHOWN_MAX = 120;

/** A value the author wrote (an option, a default), which the panel gives as it is: fit to be shown. */
export function shownValue(value: string | number): string {
  const line = plainLine(String(value).slice(0, SHOWN_MAX * 4));
  const letters = [...line];
  return letters.length > SHOWN_MAX ? `${letters.slice(0, SHOWN_MAX).join("")}…` : line || t("addonSettings.emptyValue");
}

/**
 * What stands under a field: the author's help, its bounds, its pattern and its default. The pattern
 * is only shown: it is a stranger's, in RE2, and a browser's engine, which backtracks, could hang the
 * tab on it. The panel matches it at a save.
 */
export function hintsOf(f: SettingField): string[] {
  const kind = kindOf(f);
  if (kind === "unavailable") return [t("errors.api.setting_unavailable")];
  const { ports, links } = kind === "group" ? { ports: [], links: false } : hostUse(f);
  return [
    localized(f.description, ""),
    kind === "number" ? numberHint(f) : "",
    kind === "text" ? boundsHint("length", f.minLength, f.maxLength) : "",
    kind === "list" ? boundsHint("count", f.minItems, f.maxItems) : "",
    kind === "text" && f.pattern ? t("addonSettings.pattern", { pattern: shownValue(f.pattern) }) : "",
    ports.length > 0 ? t("addonSettings.opensEgress", { ports: ports.join(", ") }) : "",
    links ? t("addonSettings.opensLinks") : "",
    defaultHint(f, kind),
  ].filter(Boolean);
}

function numberHint(f: SettingField): string {
  return [f.type === "integer" ? t("addonSettings.integer") : "", boundsHint("range", f.minimum, f.maximum)].filter(Boolean).join(". ");
}

function boundsHint(of: "range" | "length" | "count", min: number | undefined, max: number | undefined): string {
  if (min !== undefined && max !== undefined) return t(`addonSettings.${of}.both`, { min, max });
  if (min !== undefined) return t(`addonSettings.${of}.least`, { min });
  return max !== undefined ? t(`addonSettings.${of}.most`, { max }) : "";
}

function defaultHint(f: SettingField, kind: Kind): string {
  const written = kind === "number" || kind === "text" || kind === "choice";
  return written && (typeof f.default === "string" || typeof f.default === "number") ? t("addons.form.byDefault", { value: shownValue(f.default) }) : "";
}

const LINE_MAX = 200;

/** A text of several lines: the author lets it be long, or it has lines already. */
export function isLongText(f: SettingField, text: string): boolean {
  return !f.format && ((f.maxLength ?? 0) > LINE_MAX || text.includes("\n"));
}
