// The card of an installation of an addon of v3 without its screen: what its state means, what the admin
// may do about it, and a change of its permissions, which the panel decides by the same choices as the
// window of consent (addon-consent-model.ts). How dangerous a change is the panel says, not the browser.
import { ApiError, codeText, type Schemas } from "../../api/client";
import type { AddonAction, AddonBrief, AddonInstall, ListedAddon } from "../../api/hooks/addons-v3";
import { t, tMaybe } from "../../i18n";
import { bytes, num } from "../../lib/format";
import { localized } from "../../lib/localized";
import { ADDON_INSTALL_TABS } from "../search";
import type { State } from "./addon-row";
import { errorPaths, isEmptySegment, isGiven, looseChoices, numberText, objectsOf, readChoices, scaleOf, SEGMENT, segmentOf, type ConsentDraft, type OfferedScope, type ScopeOffer } from "./addon-consent-model";
import { isOpenPlace, targetOf, type CatalogV3, type CatalogV3Item } from "./addons-catalog-v3-model";

export type GrantView = Schemas["AddonGrantView"];
export type GrantScope = Schemas["AddonScopeView"];
type GrantChange = Schemas["AddonGrantChange"];

/** The words for a code of the panel's; the code itself for one a later panel or server brings. */
const words = (group: string, code: string): string => tMaybe(`addonInstall.${group}.${code}`) ?? code;

// The state.

const TONES: Record<AddonBrief["state"], State["tone"]> = {
  pending_consent: "off",
  installing: "off",
  running: "ok",
  degraded: "warn",
  suspended: "warn",
  stopped: "off",
  crashloop: "bad",
  revoked: "bad",
  outdated: "bad",
};

/** The degraded states in which nothing of the addon runs: the server holds its container stopped, or it is of v1 or v2 and did not go over to v3. */
const STANDS_DEGRADED = ["not_isolated", "adoption_failed"] as const;

/** The stops nobody asked for. */
const FAILED_STOPS = ["start_failed", "host_refused"];

export function stateOf(i: Pick<AddonBrief, "state" | "state_reason"> & Partial<Pick<AddonBrief, "degraded">>): State {
  const stands = i.state === "degraded" ? STANDS_DEGRADED.find((reason) => i.degraded?.includes(reason)) : undefined;
  if (stands) return { tone: "bad", text: t(`addonInstall.state.${stands}`) };
  return { tone: i.state === "stopped" && FAILED_STOPS.includes(i.state_reason ?? "") ? "bad" : TONES[i.state], text: t(`addonInstall.state.${i.state}`) };
}

export const reasonText = (reason: string): string => words("reason", reason);

/** Why an installation does not work, or not as it should, one line a reason. */
export function reasonsOf(i: Pick<AddonBrief, "state" | "state_reason" | "degraded">): string[] {
  if (i.state === "degraded") return i.degraded.map((reason) => words("degraded", reason));
  if (i.state === "crashloop" || i.state === "outdated") return [reasonText(i.state)];
  return i.state_reason ? [reasonText(i.state_reason)] : [];
}

/** What the installation came from: in the panel's words, or a source as one, by the title its own file gives it, which may be any. */
export const sourceOf = (i: Pick<AddonBrief, "source_kind" | "source">): string =>
  i.source ? t("addonInstall.fromNamed", { title: i.source }) : t(`addonInstall.from.${i.source_kind}`);

// The sections of the card.

type Tab = (typeof ADDON_INSTALL_TABS)[number];

/** The scope a section is about: an addon that does not ask for it has nothing there. */
const SCOPE_OF: Partial<Record<Tab, string>> = { chats: "bot:chats", alerts: "alerts:send" };

/** The sections of the card. `alerts`: there are alerts to read, whatever the addon asks for now. */
export function tabsOf({ grant, next_grant: next }: Pick<AddonInstall, "grant" | "next_grant">, alerts: boolean): Tab[] {
  const asked = [grant, next].flatMap((g) => g?.scopes.map((s) => s.scope) ?? []);
  return ADDON_INSTALL_TABS.filter((tab) => {
    const scope = SCOPE_OF[tab];
    return !scope || asked.includes(scope) || (tab === "alerts" && alerts);
  });
}

// What the admin may do.

const RUNS: readonly AddonBrief["state"][] = ["pending_consent", "installing", "running", "degraded", "crashloop"];
const STANDS: readonly AddonBrief["state"][] = ["stopped", "crashloop"];

/** Whether only the admin's start makes the addon run: an approval of another version does not. */
const isStanding = ({ state }: Pick<AddonBrief, "state">): boolean => STANDS.includes(state);

/** The states in which the version in force does not work while the update to it starts. */
const NO_VERSION_WORKS: readonly AddonBrief["state"][] = ["suspended", "revoked", "outdated"];

/** What the card says of an approved update that has not taken over yet, by `addonInstall.update`. */
export function updateState({ state, update }: Pick<AddonInstall, "state" | "update">): "suspended" | "stopped" | "starting" | "waiting" {
  if (update?.state === "suspended") return "suspended";
  if (isStanding({ state })) return "stopped";
  return NO_VERSION_WORKS.includes(state) ? "starting" : "waiting";
}

/** The version the server is moving the addon to. */
export const updatesTo = (i: Pick<AddonBrief, "state" | "update">): string | undefined => (i.update?.state === "active" && !isStanding(i) ? i.update.version : undefined);

/** What came of an approval, by the installation the panel answered with. */
export const approvedText = (i: Pick<AddonBrief, "state">, name: string, version: string): string =>
  t(isStanding(i) ? "addonConsent.approvedStands" : "addonConsent.approved", { name, version });

type Held = Pick<AddonInstall, "state" | "grant" | "next_grant">;

/** Whether the installation is of an addon of v1 or v2, of which only the data are left: it does not run. */
export const isFormer = ({ protocol }: Pick<AddonBrief, "protocol">): boolean => protocol !== 3;

const isResumable = (g: GrantView | undefined): g is GrantView => g?.state === "suspended" && (g.reason === "admin" || g.reason === "emergency_stop");

/**
 * The actions the panel takes in the state the installation is in. The emergency stop stays there for one
 * that is stopped already: pressed again it asks the server again. A start runs the approved update where
 * its permissions are in force, else the build before it, as the panel does (v3store, grantSlots.toRun).
 * An addon of v1 or v2 can only be removed.
 */
export function actionsOf({ protocol, state, grant, next_grant: next }: Held & Pick<AddonInstall, "protocol">): AddonAction[] {
  if (isFormer({ protocol })) return ["remove"];
  const actions: AddonAction[] = [];
  if (isResumable(grant)) actions.push("resume");
  if (isStanding({ state }) && (next?.state === "active" || grant?.state === "active")) actions.push("start");
  if (RUNS.includes(state)) actions.push("stop");
  if (grant?.state === "active") actions.push("suspend");
  if (grant) actions.push("emergency_stop");
  return [...actions, "remove"];
}

/** Whether the panel asks the password to bring the permissions back: for the update's as well, which come back with them. */
export const asksPassword = ({ grant, next_grant: next }: Held): boolean => [grant, next].some((g) => isResumable(g) && g.requires_reauth);

/** What the catalog has for an installation: its addon there, the version to move to, and the same version to approve again. */
export type Offered = { item: CatalogV3Item; update?: ListedAddon; again?: ListedAddon };

/**
 * What of the catalog is for the installation. Permissions of a developer mode that is over come back
 * only with a new approval, of the same version too.
 */
export function offeredFor(view: CatalogV3 | undefined, i: Pick<AddonInstall, "iid" | "version" | "update" | "grant">): Offered | undefined {
  const item = view?.addons.find((a) => a.installed.some((own) => own.iid === i.iid));
  if (!view || !item) return undefined;
  if (!isOpenPlace(view, item) || item.against) return { item };
  const isNew = item.version !== i.version && item.version !== i.update?.version;
  return {
    item,
    update: isNew ? targetOf(item, item.version, i.iid) : undefined,
    again: i.grant?.reason === "dev_mode" ? targetOf(item, i.version, i.iid) : undefined,
  };
}

// A change of the permissions.

/** What prices the panel has: roubles in kopecks and Telegram Stars (v3auth, priceCurrencies). */
const CURRENCIES = [
  { code: "RUB", exp: 2 },
  { code: "XTR", exp: 0 },
];

export const objectsTitle = (objects: string): string => words("objects", objects);
export const budgetTitle = (budget: string): string => words("budgets", budget);
const fieldTitle = (fields: string): string => words("fields", fields);

/**
 * Why the permissions can only be made smaller now; undefined when the admin may give more too. An update
 * that only a new approval brings back, as a revoked one, holds nothing up (v3auth, GrantRecord.Waits).
 */
export function narrowOnly({ grant, next_grant: next }: Held): "update" | "refused" | "suspended" | undefined {
  if (next?.state === "active" || isResumable(next)) return "update";
  if (grant?.refused) return "refused";
  return grant?.state === "active" ? undefined : "suspended";
}

type Tariffs = readonly { id: number; name: string }[];

/**
 * The permissions as the controls of the window of consent take them. Each of the scopes may be taken
 * away, one the addon calls required too. With `narrow` nothing is offered over what is given.
 */
export function offerOf(grant: GrantView, narrow: boolean, tariffs: Tariffs): ScopeOffer {
  const { window_days, max_days } = grant.contacts;
  return {
    scopes: grant.scopes.filter((s) => s.given || (!narrow && (!s.refused || s.refused === "segment_required"))).map((s) => scopeOffer(s, narrow, tariffs)),
    contacts: window_days > 0 ? { window_days, max_days: narrow ? window_days : Math.max(max_days ?? 0, window_days) } : undefined,
  };
}

function scopeOffer(s: GrantScope, narrow: boolean, tariffs: Tariffs): OfferedScope {
  const selectors = s.objects && s.selectors && !s.selectors.includes(s.objects) ? [s.objects, ...s.selectors] : s.selectors;
  return {
    scope: s.scope,
    title: localized(s.title, s.scope),
    text: localized(s.text, ""),
    why: localized(s.why, ""),
    danger: s.danger ?? "crit",
    textsOf: s.given ? "given" : "asked",
    given: s.given,
    optional: true,
    note: s.given && !s.optional ? t("addonInstall.edit.required") : undefined,
    objects: s.objects,
    counts_as: s.counts_as,
    segment: s.segment,
    selectors: selectors && selectors.length > 1 ? selectors.map((objects) => ({ objects, title: objectsTitle(objects) })) : undefined,
    fields: s.fields?.filter((f) => f.given || !narrow).map((f) => ({ ...f, title: fieldTitle(f.class) })),
    limits: s.limits?.map((l) => ({ ...l, title: budgetTitle(l.name), max: narrow ? l.value : Math.max(l.max ?? 0, l.value) })),
    lists: s.lists?.map((l) => ({
      ...l,
      title: budgetTitle(l.name),
      options: tariffs.filter((x) => l.chosen.includes(x.id) || !narrow).map(({ id, name }) => ({ id, name })),
    })),
    ranges: s.ranges?.map((r) => ({ ...r, title: budgetTitle(r.name), currencies: CURRENCIES.filter((c) => !narrow || r.chosen[c.code]) })),
  };
}

export type GrantEdit = Omit<Schemas["AddonGrantEditInputBody"], "$schema" | "rev" | "password" | "totp">;

/** Reads the admin's choices as a change of the grant: what he took away, gave and changed. Untouched, it is empty. */
export function readEdit(offer: ScopeOffer, draft: ConsentDraft): { edit: GrantEdit; errors: Record<string, string> } {
  const { choices, errors } = readChoices(offer, draft);
  const scopes: NonNullable<GrantEdit["scopes"]> = { ...choices.scopes };
  const take: string[] = [];
  for (const s of offer.scopes) {
    const given = isGiven(s, draft);
    if (s.given && !given) take.push(s.scope);
    if (s.given || !given) continue;
    const d = draft.scopes[s.scope] ?? {};
    if (objectsOf(s, d) === SEGMENT && isEmptySegment(segmentOf(s, d))) errors[errorPaths.segment(s.scope)] = t("addonConsent.segmentEmpty");
    scopes[s.scope] ??= {};
  }
  const edit: GrantEdit = {};
  if (take.length > 0) edit.take = take;
  if (Object.keys(scopes).length > 0) edit.scopes = scopes;
  if (choices.contacts_window_days) edit.contacts_window_days = choices.contacts_window_days;
  return { edit, errors };
}

export type EditRefusal = {
  /** By the place in the choices, as readEdit gives its errors. */
  choices: Record<string, string>;
  reauth: { password?: string; totp?: string };
  /** The permissions are no longer those the admin changes. */
  changed: boolean;
  /** What stands over the form. */
  loose: string[];
};

export function editRefusalOf(e: unknown, offer: ScopeOffer): EditRefusal {
  const out: EditRefusal = { choices: {}, reauth: {}, changed: false, loose: [] };
  if (!(e instanceof ApiError)) return { ...out, loose: [codeText(e)] };
  out.changed = e.detail === "permissions_changed";
  for (const { field, text } of e.refusals) {
    if (field === "password" || field === "totp") out.reauth[field] = text;
    else out.choices[field] = text;
  }
  out.loose = looseChoices(out.choices, offer);
  if (e.refusals.length === 0 && !out.changed) out.loose.push(codeText(e));
  return out;
}

// What an approved update changes.

function arrow(what: string, { old, new: now }: Pick<GrantChange, "old" | "new">): string {
  if (old && now) return `${what}: ${old} → ${now}`;
  return old || now ? `${what}: ${old || now}` : what;
}

/** A number of a budget in its unit, as the scopes of either grant give it. */
export function amountText(text: string | undefined, unit: string | undefined): string | undefined {
  const n = Number(text);
  if (!text || !unit || !Number.isSafeInteger(n)) return text;
  if (unit === "bytes") return bytes(n);
  return unit === "minor_currency" ? numberText(n, scaleOf({ unit, max: n })) : num(n);
}

/** One change in words: of which permission, and from what to what. `scopes` are those of both grants. */
export function changeText(c: GrantChange, scopes: readonly GrantScope[]): string {
  const { axis, scope, item = "" } = c;
  if (!scope) {
    const what = words("axis", axis.replaceAll(".", "_"));
    return arrow(item ? `${what}: ${item}` : what, c);
  }
  const of = scopes.filter((s) => s.scope === scope);
  const title = localized(of[0]?.title, scope);
  switch (axis) {
    case "scope":
      return title;
    case "objects":
      return arrow(title, { old: c.old && objectsTitle(c.old), new: c.new && objectsTitle(c.new) });
    case "fields":
      return `${title}: ${fieldTitle(c.old || c.new || item)}`;
    case "limit": {
      const unit = of.flatMap((s) => s.limits ?? []).find((l) => l.name === item)?.unit;
      return arrow(`${title}. ${budgetTitle(item)}`, { old: amountText(c.old, unit), new: amountText(c.new, unit) });
    }
    case "list":
    case "range":
      return arrow(`${title}. ${budgetTitle(item)}`, c);
    default:
      return `${title}: ${words("axis", axis)}`;
  }
}
