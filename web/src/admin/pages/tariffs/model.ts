// A tariff's form without its screen: the fields as the inputs hold them, what they give and how
// the buyer reads them, and the body the form sends of them, or the errors of its fields. Pure,
// so the tests run in node.
import type { Inbound, Schemas, Tariff } from "../../../api/client";
import { t } from "../../../i18n";
import { bytes, GiB, termMonths } from "../../../lib/format";
import { isKopecks, isStars, parseDecimal, parseHundredths, priceInputs } from "../../../lib/validate";
import { packageLine } from "../packages-model";
import { draftOf, settingsOf, type GroupDraft } from "../pools";
import { resetToSave, startReset } from "../reset-rules";
import { fitsTariff, quotasOf, servedGroups, serversHas, type TariffQuotas } from "../sale-rules";
import { serversBody, serversDraftOf, type ServersDraft } from "../servers-tree-model";
import { modeOf, type DeviceMode } from "../user/device-mode";
import { boostDraftOf, fupDraftOf, validateBoostDraft, validateFUPDraft, type BoostDraft, type FUPDraft } from "./speed-model";

type Body = Schemas["TariffBody"];
/** The refusals of the form's fields, under the names of the body's fields. */
export type Errors = Record<string, string>;

/** What the server accepts of a description for buyers (domain.CleanDescription). */
export const DESCRIPTION_MAX = 300;
const DESCRIPTION_LINES = 5;
/** The longest term in days and in months (catalog.go). */
const MAX_DAYS = 3650;
const MAX_MONTHS = 120;

/**
 * A number of a term as typed; NaN for a field left empty, which Number() would read as 0: 0 days
 * is no expiry, and only a 0 typed says so.
 */
const termNumber = (s: string): number => (s.trim() === "" ? NaN : Number(s));

/** A term after the first: its days (or months up to the billing day) and prices as typed; the key keeps its row. */
export type ExtraTerm = { key: number; days: string; stars: string; rub: string };

let nextKey = 0;

/** A new row of a term, empty. */
export const newTerm = (): ExtraTerm => ({ key: nextKey++, days: "", stars: "", rub: "" });

/** The tariff form's fields as its inputs hold them. */
export type TariffForm = {
  name: string;
  gb: string;
  unlimited: boolean;
  duration: string;
  term: "days" | "day";
  monthsN: string;
  billingDay: string;
  devices: string;
  devicesUnlimited: boolean;
  deviceMode: DeviceMode;
  ipLimit: string;
  ipLimitUnlimited: boolean;
  speed: string;
  speedUnlimited: boolean;
  fup: FUPDraft;
  boost: BoostDraft;
  reset: Tariff["reset_strategy"];
  price: string;
  description: string;
  onSale: boolean;
  // The servers the tariff includes, how it has each server group, and the packages it
  // gives with every payment.
  servers: ServersDraft;
  groups: Record<number, GroupDraft>;
  gifts: Set<number>;
  // The group of the tariff's clients without one of their own (0: none).
  clientGroup: number;
  stars: string;
  rub: string;
  // The terms after the first: days, or months with a billing day, and their prices.
  more: ExtraTerm[];
  // One more device bought in the bot: its price, whether that is for 30 days and goes by the
  // days of the term, and how many a subscription may buy.
  devMax: string;
  devStars: string;
  devRub: string;
  devByDays: boolean;
  // The tariff's own part of the lifecycle: the carry-over over the panel's rule, and a term
  // that starts at the first connection.
  carry: Tariff["carry_over"];
  waits: boolean;
};

/** The limits of tariff tr as the form holds them; a new one's 150 GB on 3 bound devices and no speed limit. */
function limitFields(tr: Tariff | null): Pick<TariffForm, "unlimited" | "gb" | "devicesUnlimited" | "devices" | "deviceMode" | "ipLimitUnlimited" | "ipLimit" | "speedUnlimited" | "speed" | "fup" | "boost"> {
  const defaultIp = tr?.device_limit != null ? tr.device_limit + 2 : 5;
  return {
    unlimited: tr ? tr.traffic_limit == null : false,
    // Parts of a gigabyte as they are: a round number would save 1.5 GB as 2.
    gb: tr?.traffic_limit != null ? String(Math.round((tr.traffic_limit / GiB) * 100) / 100) : "150",
    devicesUnlimited: tr ? tr.device_limit == null : false,
    devices: String(tr?.device_limit ?? 3),
    deviceMode: tr ? modeOf(tr) : "bound",
    ipLimitUnlimited: tr ? tr.ip_limit == null : true,
    ipLimit: String(tr?.ip_limit ?? defaultIp),
    speedUnlimited: tr?.speed_limit == null,
    speed: String(tr?.speed_limit ?? 100),
    fup: fupDraftOf(tr?.fup),
    boost: boostDraftOf(tr?.boost),
  };
}

/** The first term of tariff tr as the form holds it: days, or months up to the billing day; a new one's 30 days. */
function termFields(tr: Tariff | null): Pick<TariffForm, "duration" | "term" | "monthsN" | "billingDay"> {
  return {
    duration: String(tr?.duration_days ?? 30),
    term: tr?.billing_day != null ? "day" : "days",
    monthsN: tr?.billing_day != null && !tr.duration_days ? "0" : String(termMonths(tr?.duration_days ?? 30)),
    billingDay: String(tr?.billing_day ?? new Date().getDate()),
  };
}

/** What tariff tr includes as the form holds it: the servers, the mode of each server group, the gifts and the clients' group. */
function contentsFields(tr: Tariff | null): Pick<TariffForm, "servers" | "groups" | "gifts" | "clientGroup"> {
  return {
    servers: serversDraftOf(tr?.servers),
    // The view lists every group with the tariff's mode; a new tariff has them all on the main traffic.
    groups: Object.fromEntries((tr?.pools ?? []).map((p) => [p.pool_id, draftOf(p)])),
    gifts: new Set(tr?.gifts ?? []),
    clientGroup: tr?.group_id ?? 0,
  };
}

/** How tariff tr is sold as the form holds it: on sale or not, its prices, the devices bought over its limit and the terms after the first. */
function saleFields(tr: Tariff | null): Pick<TariffForm, "onSale" | "stars" | "rub" | "devMax" | "devStars" | "devRub" | "devByDays" | "more"> {
  const devicePrice = priceInputs(tr?.extra_devices);
  return {
    onSale: tr?.on_sale ?? false,
    ...priceInputs(tr),
    devMax: String(tr?.extra_devices.max ?? 0),
    devStars: devicePrice.stars,
    devRub: devicePrice.rub,
    devByDays: tr?.extra_devices.by_days ?? false,
    more: (tr?.terms ?? []).slice(1).map((x) => ({
      key: nextKey++,
      days: tr?.billing_day != null ? (x.days ? String(termMonths(x.days)) : "0") : String(x.days),
      ...priceInputs(x),
    })),
  };
}

/** The form of tariff tr; a new one's without. The one place that maps a tariff to the form. */
export function formOf(tr: Tariff | null): TariffForm {
  return {
    name: tr?.name ?? "",
    ...limitFields(tr),
    ...termFields(tr),
    reset: tr ? startReset(quotasOf(tr), tr.reset_strategy) : "period",
    price: tr?.price_label ?? "",
    description: tr?.description ?? "",
    ...contentsFields(tr),
    ...saleFields(tr),
    carry: tr?.carry_over ?? "inherit",
    waits: tr?.starts_on_connect ?? false,
  };
}

/** The first term has an end: a subscription can wait for its first connection to start it. */
export const termEnds = (f: Pick<TariffForm, "term" | "monthsN" | "duration">): boolean => (f.term === "day" ? Number(f.monthsN) > 0 : Number(f.duration) > 0);

/** What the form gives now (sale-rules), of the clients' groups and the protocols as far as they have loaded. */
export function formQuotas(f: Pick<TariffForm, "unlimited" | "groups" | "servers" | "clientGroup">, clientGroups: Schemas["GroupView"][] | undefined, inbounds: Inbound[] | undefined): TariffQuotas {
  // The clients' group stands in for the tariff's servers once it chose its own: what a
  // client of the tariff stands on, which the gifts are held to (as the server holds them).
  const byGroup = clientGroups?.find((g) => g.id === f.clientGroup && !g.servers.as_tariff);
  const stands = byGroup ? { all: false, nodes: byGroup.servers.nodes, inbounds: byGroup.servers.inbounds } : f.servers;
  return { trafficLimited: !f.unlimited, groups: f.groups, served: inbounds ? servedGroups(stands, inbounds) : undefined };
}

/** The day the monthly reset falls on, as its choice names it: the billing day typed while the term goes up to one and it is a day of a month; none (the 1st) otherwise. */
export const monthlyResetDay = (f: Pick<TariffForm, "term" | "billingDay">): number | null =>
  f.term === "day" && Number(f.billingDay) >= 1 && Number(f.billingDay) <= 31 ? Number(f.billingDay) : null;

/** The tariff as the buyer reads it in the bot and the Mini App, as its preview in the form shows it. */
export type Preview = {
  name: string;
  traffic: number | null;
  devices: number | null;
  online: boolean;
  speed: number | null;
  groups: { name: string; draft: GroupDraft; serving: boolean }[];
  gifts: string[];
  description: string;
};

/** The preview of the form as typed, of the lists as far as they have loaded; giftable: the packages of the list that fit what it gives now. */
export function previewOf(
  f: TariffForm,
  lists: { pools: Schemas["PoolView"][] | undefined; inbounds: Inbound[] | undefined; packages: Schemas["PackageView"][] | undefined; giftable: Schemas["PackageView"][] },
): Preview {
  return {
    name: f.name.trim() || t("tariffs.namePlaceholder"),
    traffic: f.unlimited ? null : Math.round(Number(f.gb.replace(",", ".")) * GiB) || null,
    devices: f.devicesUnlimited ? null : Number(f.devices) || null,
    online: f.deviceMode === "online",
    speed: f.speedUnlimited ? null : Number(f.speed) || null,
    groups: (lists.pools ?? []).map((g) => ({
      name: g.name,
      draft: f.groups[g.id] ?? draftOf(undefined),
      // A group shows when the tariff includes a server of it.
      // As the bot shows it (billing.contents): a group with a protocol that is on.
      serving: (lists.inbounds ?? []).some((i) => i.enabled && g.inbound_ids.includes(i.id) && serversHas(f.servers, i)),
    })),
    gifts: (lists.packages ?? []).filter((p) => f.gifts.has(p.id) && lists.giftable.includes(p)).map((p) => packageLine(p, lists.pools)),
    description: f.description.trim(),
  };
}

/** A server group's line in the preview: its name and how the tariff has it, a limit of its own with the traffic typed ("—" while that is no amount). */
export function groupLine(g: { name: string; draft: GroupDraft }): string {
  switch (g.draft.mode) {
    case "own": {
      const gb = parseDecimal(g.draft.gb.trim());
      return t("tariffs.groupOwn", { name: g.name, gb: gb > 0 ? bytes(Math.round(gb * GiB)) : "—" });
    }
    case "unlimited":
      return t("tariffs.groupUnlimited", { name: g.name });
    case "closed":
      return t("tariffs.groupClosed", { name: g.name });
    default:
      return t("tariffs.groupIn", { name: g.name });
  }
}

/** What the body takes from beyond the form: the lists it was made against, and the tariff as saved. */
export type TariffContext = {
  /** The server groups; undefined until they load: a missing field keeps the tariff's own. */
  pools: Schemas["PoolView"][] | undefined;
  /** The packages; undefined until they load: a missing field keeps the tariff's gifts. */
  packages: Schemas["PackageView"][] | undefined;
  /** What the form gives now (sale-rules): which packages fit, whether traffic renews. */
  draft: TariffQuotas;
  /** The clients' group the tariff has saved (0: none, or a new tariff). */
  savedGroup: number;
};

/** Checks name, description and servers selection. */
function metaErrors(f: TariffForm): Errors {
  const errs: Errors = {};
  if (!f.servers.all && f.servers.nodes.size === 0 && f.servers.inbounds.size === 0) errs.servers = t("errors.api.servers_empty");
  if (!f.name.trim()) errs.name = t("tariffs.errName");
  const desc = f.description.trim();
  if ([...desc].length > DESCRIPTION_MAX) errs.description = t("errors.api.description_too_long");
  else if (desc.split("\n").length > DESCRIPTION_LINES) errs.description = t("errors.api.description_too_many_lines");
  return errs;
}

/** The limits the tariff gives and what it is called: the errors of their fields. */
function limitErrors(f: TariffForm): Errors {
  const errs = metaErrors(f);
  const gbN = Number(f.gb.replace(",", "."));
  const devN = Number(f.devices);
  const ipN = Number(f.ipLimit);
  const speedN = Number(f.speed);
  if (!f.unlimited && (!Number.isFinite(gbN) || gbN <= 0)) errs.traffic_limit = t("tariffs.errTraffic");
  if (!f.devicesUnlimited && (!Number.isInteger(devN) || devN < 1 || devN > 100)) errs.device_limit = t("tariffs.errDevices");
  if (f.deviceMode === "bound" && !f.ipLimitUnlimited && (!Number.isInteger(ipN) || ipN < 1 || ipN > 1000)) errs.ip_limit = t("tariffs.errIpLimit");
  if (!f.speedUnlimited && (!Number.isInteger(speedN) || speedN < 1 || speedN > 100000)) errs.speed_limit = t("tariffs.errSpeed");
  return errs;
}

/** The first term in days (months up to the billing day count as 30 each), or the errors of its fields. */
function firstTerm(f: TariffForm): { days: number; errors: Errors } {
  const errors: Errors = {};
  if (f.term === "day") {
    const months = termNumber(f.monthsN);
    const day = termNumber(f.billingDay);
    if (!Number.isInteger(months) || months < 0 || months > MAX_MONTHS) errors.duration_days = t("tariffs.errMonths");
    if (!Number.isInteger(day) || day < 1 || day > 31) errors.billing_day = t("tariffs.errBillingDay");
    return { days: months * 30, errors };
  }
  const days = termNumber(f.duration);
  if (!Number.isInteger(days) || days < 0 || days > MAX_DAYS) errors.duration_days = t("tariffs.errDuration");
  return { days, errors };
}

/** A price in Stars and in rubles as typed: undefined where it is empty, or no sum (priceErrors says so). */
function pricesOf(stars: string, rub: string): { price_stars?: number; price_rub?: number } {
  return { price_stars: stars.trim() ? Number(stars) : undefined, price_rub: parseHundredths(rub) ?? undefined };
}

/** The errors of a price in Stars and in rubles, under the keys at (the first term's: price_stars, price_rub). */
function priceErrors(stars: string, rub: string, at: string): Errors {
  const errs: Errors = {};
  if (stars.trim() && !isStars(Number(stars))) errs[`${at}price_stars`] = t("tariffs.errStars");
  if (rub.trim() && !isKopecks(parseHundredths(rub))) errs[`${at}price_rub`] = t("tariffs.errRub");
  return errs;
}

/** The terms the tariff is sold for, the first one first, and the errors of their fields. */
function termsOf(f: TariffForm, firstDays: number): { terms: Schemas["TermBody"][]; errors: Errors } {
  const toDay = f.term === "day";
  const errors: Errors = { ...priceErrors(f.stars, f.rub, "") };
  if (f.onSale && !f.stars.trim() && !f.rub.trim()) errors.on_sale = t("errors.api.on_sale_no_price");
  if (f.more.length && !f.stars.trim() && !f.rub.trim()) errors.price_rub = t("errors.api.term_no_price");
  const seen = new Set([firstDays]);
  const terms: Schemas["TermBody"][] = [{ days: firstDays, ...pricesOf(f.stars, f.rub) }];
  f.more.forEach((m, i) => {
    const at = `terms[${i + 1}]`;
    const n = termNumber(m.days);
    const d = toDay ? n * 30 : n;
    if (!Number.isInteger(n) || n < 0 || n > (toDay ? MAX_MONTHS : MAX_DAYS)) errors[`${at}.days`] = t(toDay ? "tariffs.errMonths" : "tariffs.errDuration");
    else if (seen.has(d)) errors[`${at}.days`] = t("errors.api.term_days_repeat");
    seen.add(d);
    Object.assign(errors, priceErrors(m.stars, m.rub, `${at}.`));
    if (!m.stars.trim() && !m.rub.trim()) errors[`${at}.price_rub`] = t("errors.api.term_no_price");
    terms.push({ days: d, ...pricesOf(m.stars, m.rub) });
  });
  return { terms, errors };
}

/** More devices bought in the bot: how many, their prices and whether those go by the day, or the errors of their fields; none with no device limit. */
function extraDevicesOf(f: TariffForm): { body: Body["extra_devices"]; errors: Errors } {
  const max = Number(f.devMax || "0");
  const errors: Errors = {};
  if (!Number.isInteger(max) || max < 0 || max > 50) errors["extra_devices.max"] = t("tariffs.extraDevices.errMax");
  Object.assign(errors, priceErrors(f.devStars, f.devRub, "extra_devices."));
  if (max > 0 && !f.devStars.trim() && !f.devRub.trim()) errors["extra_devices.price_rub"] = t("errors.api.extra_devices_price");
  if (f.devicesUnlimited) return { body: { max: 0, price_stars: null, price_rub: null, by_days: f.devByDays }, errors };
  const p = pricesOf(f.devStars, f.devRub);
  return { body: { max, price_stars: p.price_stars ?? null, price_rub: p.price_rub ?? null, by_days: f.devByDays }, errors };
}

function ipLimitFields(f: TariffForm): Pick<Body, "ip_limit" | "clear_ip_limit"> {
  if (f.deviceMode !== "bound") return { ip_limit: undefined, clear_ip_limit: undefined };
  return f.ipLimitUnlimited ? { ip_limit: undefined, clear_ip_limit: true } : { ip_limit: Number(f.ipLimit), clear_ip_limit: undefined };
}

/**
 * The body the form saves, or the errors of its fields. What has not loaded is not sent: a
 * missing field keeps the tariff's own, an empty list would wipe its groups and gifts (and open
 * its closed groups to everyone).
 */
export function tariffBody(f: TariffForm, ctx: TariffContext): { body: Body } | { errors: Errors } {
  const groups = settingsOf(ctx.pools ?? [], f.groups);
  const first = firstTerm(f);
  const sale = termsOf(f, first.days);
  const extra = extraDevicesOf(f);
  const baseSpeed = f.speedUnlimited ? null : Number(f.speed) || null;
  const fupRes = validateFUPDraft(f.fup, baseSpeed);
  const boostRes = validateBoostDraft(f.boost, baseSpeed);
  const errors = { ...(groups.error ? { pools: groups.error } : {}), ...limitErrors(f), ...first.errors, ...sale.errors, ...extra.errors, ...fupRes.errors, ...boostRes.errors };
  if (Object.keys(errors).length) return { errors };
  const toDay = f.term === "day";
  return {
    body: {
      name: f.name.trim(),
      traffic_limit: f.unlimited ? undefined : Math.round(Number(f.gb.replace(",", ".")) * GiB),
      // The server turns 30 days into one month up to the billing day.
      duration_days: first.days,
      billing_day: toDay ? Number(f.billingDay) : undefined,
      device_limit: f.devicesUnlimited ? undefined : Number(f.devices),
      device_mode: f.deviceMode,
      ...ipLimitFields(f),
      speed_limit: f.speedUnlimited ? undefined : Number(f.speed),
      fup: fupRes.config,
      clear_fup: !f.fup.enabled || undefined,
      boost: boostRes.config,
      clear_boost: !f.boost.enabled || undefined,
      reset_strategy: resetToSave(ctx.draft, f.reset),
      price_label: f.price.trim() || undefined,
      description: f.description.trim() || undefined,
      ...pricesOf(f.stars, f.rub),
      terms: sale.terms,
      on_sale: f.onSale,
      servers: serversBody(f.servers),
      // Sent when it changes: the nodes are told of every group a tariff is given.
      group_id: f.clientGroup !== ctx.savedGroup ? f.clientGroup : undefined,
      pools: ctx.pools ? groups.settings : undefined,
      // A gift that no longer fits what the form gives (a limit taken off) is not sent.
      gifts: ctx.packages ? [...f.gifts].filter((id) => ctx.packages?.some((p) => p.id === id && fitsTariff(p, ctx.draft))) : undefined,
      extra_devices: extra.body,
      // No sort: the server keeps the tariff's place (an order saved meanwhile included) and puts a new one last.
      carry_over: f.carry,
      starts_on_connect: f.waits && termEnds(f),
    },
  };
}
