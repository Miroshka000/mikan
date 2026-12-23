// The window of consent of an addon of v3 without its screen. The panel says what the addon asks, how
// dangerous it is and what may be narrowed; here the admin's choices become the body of a request, and
// a refusal finds its place in the window. Nothing of the danger is worked out in the browser.
import { ApiError, codeText, type Schemas } from "../../api/client";
import type { Approval } from "../../api/hooks/addons-v3";
import { t } from "../../i18n";
import { same } from "../../lib/draft";
import { GiB } from "../../lib/format";

export type ConsentWindow = Schemas["ConsentWindow"];
export type ConsentScope = Schemas["ConsentScope"];
/**
 * A scope to choose of. `textsOf`: its text, level and counts_as are of the grant as it stands or as the
 * addon asks it, and do not follow the choice the way those of a window do.
 */
export type OfferedScope = ConsentScope & { textsOf?: "given" | "asked" };
/** What of a window the admin chooses from; the card of an installation offers the same. */
export type ScopeOffer = Pick<ConsentWindow, "contacts"> & { scopes: OfferedScope[] };
export type ConsentLimit = Schemas["ConsentLimit"];
type ConsentChoices = Schemas["ConsentChoices"];
type ScopeChoice = Schemas["ScopeChoice"];
type PriceBounds = Schemas["PriceBounds"];

/** The conditions of a segment. The window has no control for annotations: it keeps the ones there are. */
export type Segment = Schemas["Segment"];
export const SEGMENT_STATES = ["active", "expiring", "limited", "expired", "disabled"] as const;
/** The selector whose objects the conditions of a segment name. */
export const SEGMENT = "segment";

// Numbers.

/** How a number is entered: with so many decimals, or in a unit of so many bytes. */
export type Scale = { decimals: number } | { unit: "b" | "kb" | "mb" | "gb"; bytes: number };

const BYTE_UNITS = [
  { unit: "gb", bytes: GiB },
  { unit: "mb", bytes: 1024 ** 2 },
  { unit: "kb", bytes: 1024 },
] as const;
const BYTE_DECIMALS = 1000;

/** The scale of a budget: bytes in the largest unit its bound fills, a sum in the currency's units and not its hundredths. */
export function scaleOf(l: Pick<ConsentLimit, "unit" | "max">): Scale {
  if (l.unit === "bytes") return BYTE_UNITS.find((u) => l.max >= u.bytes) ?? { unit: "b", bytes: 1 };
  return { decimals: l.unit === "minor_currency" ? 2 : 0 };
}

/** A number as its field holds it, bytes to a thousandth of their unit. */
export function numberText(n: number, scale: Scale): string {
  if ("bytes" in scale) return String(Math.round((n / scale.bytes) * BYTE_DECIMALS) / BYTE_DECIMALS);
  const digits = String(n).padStart(scale.decimals + 1, "0");
  const point = digits.length - scale.decimals;
  const fraction = digits.slice(point).replace(/0+$/, "");
  return digits.slice(0, point) + (fraction ? `.${fraction}` : "");
}

/** A whole number of the scale's smallest units, null for a text that is none. */
export function readNumber(text: string, scale: Scale): number | null {
  const m = /^(\d{1,16})(?:[.,](\d{1,3}))?$/.exec(text.replace(/\s/g, ""));
  if (!m) return null;
  const [, whole = "", fraction = ""] = m;
  if (!("bytes" in scale) && fraction.length > scale.decimals) return null;
  const n = "bytes" in scale ? Math.floor(Number(`${whole}.${fraction}`) * scale.bytes) : Number(whole + fraction.padEnd(scale.decimals, "0"));
  return Number.isSafeInteger(n) ? n : null;
}

// The draft: what the admin has touched, as his controls hold it. The rest is the window's.

export type PriceText = { min: string; max: string };
export type ScopeDraft = {
  objects?: string;
  segment?: Segment;
  fields?: string[];
  limits?: Record<string, string>;
  lists?: Record<string, number[]>;
  ranges?: Record<string, Record<string, PriceText>>;
};
export type ConsentDraft = { denied?: string[]; contacts?: string; scopes: Record<string, ScopeDraft> };

export const NO_CHOICES: ConsentDraft = { scopes: {} };

/** The draft with some of one scope's choices changed. */
export function withScope(draft: ConsentDraft, scope: string, change: ScopeDraft): ConsentDraft {
  return { ...draft, scopes: { ...draft.scopes, [scope]: { ...draft.scopes[scope], ...change } } };
}

/** The choice of whose objects a scope opens. The conditions of a segment are of that selector alone, and start empty. */
export const objectsChoice = (objects: string): ScopeDraft => ({ objects, segment: objects === SEGMENT ? {} : undefined });

const deniedOf = (w: ScopeOffer, draft: ConsentDraft): string[] => draft.denied ?? w.scopes.filter((s) => s.optional && !s.given).map((s) => s.scope);

export const isGiven = (s: ConsentScope, draft: ConsentDraft): boolean => (draft.denied && s.optional ? !draft.denied.includes(s.scope) : s.given);

/** The draft with an optional scope given or not; the request names all of those not given. */
export function withGiven(w: ScopeOffer, draft: ConsentDraft, scope: string, given: boolean): ConsentDraft {
  const others = deniedOf(w, draft).filter((name) => name !== scope);
  return { ...draft, denied: given ? others : [...others, scope] };
}

/** What a control of a scope shows: the admin's choice, else the window's. */
export const objectsOf = (s: ConsentScope, d: ScopeDraft): string | undefined => d.objects ?? s.objects;
export const segmentOf = (s: ConsentScope, d: ScopeDraft): Segment => d.segment ?? s.segment ?? {};
export const fieldsGiven = (s: ConsentScope, d: ScopeDraft): string[] => d.fields ?? (s.fields ?? []).filter((f) => f.given).map((f) => f.class);
export const pricesOf = (r: Schemas["ConsentRange"], d: ScopeDraft): Record<string, PriceText> =>
  d.ranges?.[r.name] ??
  Object.fromEntries(
    r.currencies.flatMap((c) => {
      const bounds = r.chosen[c.code];
      return bounds ? [[c.code, { min: numberText(bounds.min, { decimals: c.exp }), max: numberText(bounds.max, { decimals: c.exp }) }]] : [];
    }),
  );

/** Whether the draft of a scope chooses other than what the scope came with. */
export function isRechosen(s: ConsentScope, d: ScopeDraft): boolean {
  return (
    objectsOf(s, d) !== s.objects ||
    (objectsOf(s, d) === SEGMENT && !same(segmentOf(s, d), segmentOf(s, {}))) ||
    !same(fieldsGiven(s, d), fieldsGiven(s, {})) ||
    (s.limits ?? []).some((l) => {
      const was = numberText(l.value, scaleOf(l));
      return (d.limits?.[l.name] ?? was) !== was;
    }) ||
    (s.lists ?? []).some((l) => !same(d.lists?.[l.name] ?? l.chosen, l.chosen)) ||
    (s.ranges ?? []).some((r) => !same(pricesOf(r, d), pricesOf(r, {})))
  );
}

export const isEmptySegment = (s: Segment): boolean => ![s.tariffs, s.groups, s.folders, s.tags, s.states, Object.keys(s.annotations ?? {})].some((list) => list?.length);

/** The choices of a draft as the API takes them, and what is wrong with it by its place in them. */
export type ReadChoices = { choices: ConsentChoices; errors: Record<string, string> };

const atScope = (scope: string, ...rest: string[]): string => ["scopes", scope, ...rest].join(".");
export const errorPaths = {
  denied: "denied",
  contacts: "contacts_window_days",
  scope: (scope: string) => atScope(scope),
  segment: (scope: string) => atScope(scope, "segment"),
  limit: (scope: string, name: string) => atScope(scope, "limits", name),
  range: (scope: string, name: string, currency: string) => atScope(scope, "ranges", name, currency),
};

/**
 * Reads a draft. A choice only narrows what the window offers: more than that, and conditions that
 * open every subscription, are an error here before the panel refuses them. The choices of a scope
 * that is not given are left out: nothing of them is asked.
 */
export function readChoices(w: ScopeOffer, draft: ConsentDraft): ReadChoices {
  const choices: ConsentChoices = {};
  const errors: Record<string, string> = {};
  if (draft.denied) choices.denied = draft.denied;
  if (draft.contacts !== undefined && w.contacts) {
    const days = readNumber(draft.contacts, { decimals: 0 });
    if (days === null || days < 1 || days > w.contacts.max_days) errors[errorPaths.contacts] = t("addonConsent.wantNumber", { min: 1, max: w.contacts.max_days });
    else choices.contacts_window_days = days;
  }
  const scopes: Record<string, ScopeChoice> = {};
  for (const s of w.scopes) {
    const d = draft.scopes[s.scope];
    if (!d || !isGiven(s, draft)) continue;
    const choice = readScope(s, d, errors);
    if (Object.keys(choice).length > 0) scopes[s.scope] = choice;
  }
  if (Object.keys(scopes).length > 0) choices.scopes = scopes;
  return { choices, errors };
}

function readScope(s: ConsentScope, d: ScopeDraft, errors: Record<string, string>): ScopeChoice {
  const choice: ScopeChoice = {};
  if (d.objects !== undefined) choice.objects = d.objects;
  if (d.segment && objectsOf(s, d) === SEGMENT) {
    if (isEmptySegment(d.segment)) errors[errorPaths.segment(s.scope)] = t("addonConsent.segmentEmpty");
    else choice.segment = d.segment;
  }
  if (d.fields) choice.fields = d.fields;
  if (d.lists) choice.lists = d.lists;
  if (d.limits) choice.limits = readLimits(s, d.limits, errors);
  if (d.ranges) choice.ranges = readRanges(s, d.ranges, errors);
  return choice;
}

function readLimits(s: ConsentScope, texts: Record<string, string>, errors: Record<string, string>): Record<string, number> {
  const out: Record<string, number> = {};
  for (const l of s.limits ?? []) {
    const text = texts[l.name];
    if (text === undefined) continue;
    const scale = scaleOf(l);
    const most = numberText(l.max, scale);
    // The bound as it is shown is the bound, not what its rounded text comes to.
    const n = text.trim() === most ? l.max : readNumber(text, scale);
    if (n === null || n > l.max) errors[errorPaths.limit(s.scope, l.name)] = t("addonConsent.wantNumber", { min: 0, max: most });
    else out[l.name] = n;
  }
  return out;
}

function readRanges(s: ConsentScope, texts: Record<string, Record<string, PriceText>>, errors: Record<string, string>): Record<string, Record<string, PriceBounds>> {
  const out: Record<string, Record<string, PriceBounds>> = {};
  for (const r of s.ranges ?? []) {
    const typed = texts[r.name];
    if (!typed) continue;
    const bounds: Record<string, PriceBounds> = {};
    for (const c of r.currencies) {
      const { min = "", max = "" } = typed[c.code] ?? {};
      if (!min.trim() && !max.trim()) continue; // no prices in the currency
      const from = readNumber(min, { decimals: c.exp });
      const to = readNumber(max, { decimals: c.exp });
      if (from === null || to === null || from > to) errors[errorPaths.range(s.scope, r.name, c.code)] = t("addonConsent.wantPrices");
      else bounds[c.code] = { min: from, max: to };
    }
    out[r.name] = bounds;
  }
  return out;
}

// The approval.

/** What becomes of the data a removed addon of the same name left. */
export type KeptChoice = "transfer" | "discard";

/** What the admin says besides his choices. `left` is the removed installation whose data are kept, `holder` the addon that has the bot. */
export type Answers = { ack: boolean; password: string; totp: string; left?: string; kept?: KeptChoice; holder?: string; takeHolder?: boolean };

export const NO_ANSWERS: Answers = { ack: false, password: "", totp: "" };

const HOLDER = "bot:holder";

/** What of the answers counts by the draft: whose bot it is matters only while the admin gives this addon the bot. */
export const answersFor = (w: ScopeOffer, draft: ConsentDraft, a: Answers): Answers =>
  w.scopes.some((s) => s.scope === HOLDER && isGiven(s, draft)) ? a : { ...a, holder: undefined, takeHolder: undefined };

/** The body that approves the window as it was shown, with the choices it was shown for. */
export function approvalOf(w: ConsentWindow, choices: ConsentChoices, a: Answers): Approval {
  return {
    consent_sha256: w.consent_sha256,
    choices,
    ack: w.requires_ack ? a.ack : undefined,
    password: a.password || undefined,
    totp: a.totp || undefined,
    transfer_data: a.left && a.kept === "transfer" ? a.left : undefined,
    discard_data: a.left && a.kept === "discard" ? true : undefined,
    take_holder: a.holder && a.takeHolder ? true : undefined,
  };
}

/** Whether the admin has said all the panel asks him for. The password is asked too where a refusal wanted it. */
export function isAnswered(w: ConsentWindow, a: Answers, withPassword: boolean): boolean {
  return w.ready && (!w.requires_ack || a.ack) && (!withPassword || a.password !== "") && (!a.left || a.kept !== undefined) && (!a.holder || a.takeHolder === true);
}

/** What a refusal of a window or of its approval says. */
export type ConsentRefusal = {
  /** By the place in the choices. */
  choices: Record<string, string>;
  reauth: { password?: string; totp?: string };
  ack?: string;
  /** The removed installation whose data wait for a decision. */
  left?: string;
  /** The addon that holds the bot, which this one asks for. */
  holder?: string;
  /** The version, the grant in force or the settings are no longer those of the window. */
  changed: boolean;
  /** What stands over the button: a refusal of none of the above. */
  text?: string;
  /** What of the manifest, or of the server, it is about. */
  about?: string;
  /** The code of the refusal as a whole. */
  code: string;
};

const CHOICES = "choices.";
/** The refusal of an approval of an addon that is stopped. */
export const STOPPED = "addon_state";
/** The refusals that name in their value what they are about (errors.yaml). */
const ABOUT = ["pointer", "scope", "feature"];

export function consentRefusalOf(e: unknown): ConsentRefusal {
  const out: ConsentRefusal = { choices: {}, reauth: {}, changed: false, code: "" };
  if (!(e instanceof ApiError)) return { ...out, text: codeText(e) };
  out.code = e.detail;
  out.changed = e.detail === "permissions_changed";
  const loose: string[] = [];
  for (const { field, code, value, text } of e.refusals) {
    if (field.startsWith(CHOICES)) out.choices[field.slice(CHOICES.length)] = text;
    else if (field === "password" || field === "totp") out.reauth[field] = text;
    else if (field === "ack") out.ack = text;
    else if (field === "transfer_data" && code === "addon_not_confirmed" && typeof value === "string") out.left = value;
    else if (code === "holder_taken" && typeof value === "string") out.holder = value;
    // The panel refuses this where another addon has the bot, and a stopped one cannot take it.
    else loose.push(code === STOPPED ? t("addonConsent.stopped") : text);
    if (ABOUT.includes(field) && typeof value === "string") out.about = value;
  }
  const isPlaced = e.refusals.length > loose.length;
  if (loose.length > 0) out.text = loose.join(" ");
  else if (!isPlaced && !out.changed) out.text = codeText(e);
  return out;
}

/** The refusals of the choices with no control to stand under. */
export function looseChoices(errors: Readonly<Record<string, string>>, w: ScopeOffer): string[] {
  const shown = [errorPaths.contacts, ...w.scopes.map((s) => errorPaths.scope(s.scope))];
  return Object.entries(errors).flatMap(([path, text]) => (shown.some((at) => path === at || path.startsWith(`${at}.`)) ? [] : [text]));
}
