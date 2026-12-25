import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Inbound, Schemas, Tariff } from "../../../api/client";
import { t } from "../../../i18n";
import { bytes, GiB } from "../../../lib/format";
import { packageLine } from "../packages-model";
import type { GroupDraft } from "../pools";
import { formOf, formQuotas, groupLine, monthlyResetDay, newTerm, previewOf, tariffBody, type TariffContext, type TariffForm } from "./model";
import { fupDraftOf, newFUPTier } from "./speed-model";

const ctx: TariffContext = { pools: [], packages: [], draft: { trafficLimited: true, groups: {} }, savedGroup: 0 };

/** A new tariff's form, named and on sale for 199 ₽, with `edit` made. */
const form = (edit: Partial<TariffForm> = {}): TariffForm => ({ ...formOf(null), name: "Month", rub: "199", onSale: true, ...edit });

/** A tariff as the API gives it, with every field set, and `edit` made. */
const saved = (edit: Partial<Tariff> = {}): Tariff =>
  ({
    id: 9,
    name: "Month",
    traffic_limit: 1.5 * GiB,
    duration_days: 90,
    billing_day: null,
    device_limit: 5,
    device_mode: "online",
    speed_limit: 50,
    reset_strategy: "month_start",
    price_label: "$5",
    description: "Fast",
    on_sale: true,
    servers: { all: false, nodes: [1], inbounds: [2] },
    pools: [{ pool_id: 7, mode: "own", traffic_limit: 2 * GiB }],
    gifts: [3],
    group_id: 4,
    price_stars: 150,
    price_rub: 19900,
    extra_devices: { max: 2, price_stars: 40, price_rub: 4950, by_days: true },
    carry_over: "on",
    starts_on_connect: true,
    terms: [
      { days: 90, price_stars: 150, price_rub: 19900 },
      { days: 180, price_stars: null, price_rub: 34900 },
    ],
    ...edit,
  }) as Tariff;

// The fields the rules read; the rest of a view does not matter to them.
const inbound = (id: number, node: number, pool: number | undefined, enabled = true) => ({ id, node_id: node, pool_id: pool, enabled }) as Inbound;

const defaultFup = {
  enabled: false,
  window: "60",
  hysteresis: "80",
  cooldown: "5",
  scope: "all" as const,
  tiers: [{ key: expect.any(Number), gb: "10", speed: "20" }],
};

const defaultBoost = {
  enabled: false,
  unlimited: true,
  speed: "200",
  duration: "60",
  volumeGb: "",
  excludeFup: true,
  onCreate: true,
  onRenew: true,
  onSwitch: false,
  onReset: false,
};

describe("the form of a tariff", () => {
  // A tariff without a billing day offers the day the form is opened on.
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2026, 4, 17));
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("starts a new tariff at 150 GB for 30 days on 3 bound devices, with no speed limit and not on sale", () => {
    expect(formOf(null)).toStrictEqual({
      name: "",
      unlimited: false,
      gb: "150",
      duration: "30",
      term: "days",
      monthsN: "1",
      billingDay: "17",
      devicesUnlimited: false,
      devices: "3",
      deviceMode: "bound",
      ipLimitUnlimited: true,
      ipLimit: "5",
      speedUnlimited: true,
      speed: "100",
      fup: defaultFup,
      boost: defaultBoost,
      reset: "period",
      price: "",
      description: "",
      onSale: false,
      servers: { all: true, nodes: new Set(), inbounds: new Set() },
      groups: {},
      gifts: new Set(),
      clientGroup: 0,
      stars: "",
      rub: "",
      devMax: "0",
      devStars: "",
      devRub: "",
      devByDays: false,
      carry: "inherit",
      waits: false,
      more: [],
    });
  });

  it("holds a saved tariff's fields as the inputs show them", () => {
    expect(formOf(saved())).toStrictEqual({
      name: "Month",
      unlimited: false,
      gb: "1.5",
      duration: "90",
      term: "days",
      monthsN: "3",
      billingDay: "17",
      devicesUnlimited: false,
      devices: "5",
      deviceMode: "online",
      ipLimitUnlimited: true,
      ipLimit: "7",
      speedUnlimited: false,
      speed: "50",
      fup: defaultFup,
      boost: defaultBoost,
      reset: "month_start",
      price: "$5",
      description: "Fast",
      onSale: true,
      servers: { all: false, nodes: new Set([1]), inbounds: new Set([2]) },
      groups: { 7: { mode: "own", gb: "2" } },
      gifts: new Set([3]),
      clientGroup: 4,
      stars: "150",
      rub: "199",
      devMax: "2",
      devStars: "40",
      devRub: "49.5",
      devByDays: true,
      carry: "on",
      waits: true,
      more: [{ key: expect.any(Number), days: "180", stars: "", rub: "349" }],
    });
  });

  it("keeps a new tariff's numbers in the inputs of a limit the tariff has not", () => {
    const f = formOf(saved({ traffic_limit: null, device_limit: null, speed_limit: null }));
    expect([f.unlimited, f.gb, f.devicesUnlimited, f.devices, f.speedUnlimited, f.speed]).toEqual([true, "150", true, "3", true, "100"]);
  });

  it("keeps the parts of a gigabyte to two decimals", () => {
    expect(formOf(saved({ traffic_limit: Math.round(1.234 * GiB) })).gb).toBe("1.23");
    expect(formOf(saved({ traffic_limit: 100 * GiB })).gb).toBe("100");
  });

  it("counts a term up to the billing day in months, and an explicit 0 as no expiry", () => {
    const f = formOf(saved({ billing_day: 15, duration_days: 90 }));
    expect([f.term, f.monthsN, f.billingDay, f.duration]).toEqual(["day", "3", "15", "90"]);
    expect(formOf(saved({ billing_day: 15, duration_days: 0 })).monthsN).toBe("0");
    const days = formOf(saved({ duration_days: 0 }));
    expect([days.term, days.duration, days.monthsN]).toEqual(["days", "0", "1"]);
  });

  it("reads the terms after the first in months with a billing day, in days without, each with its prices", () => {
    const terms = [
      { days: 30, price_stars: 100, price_rub: null },
      { days: 60, price_stars: 300, price_rub: null },
      { days: 0, price_stars: null, price_rub: 90000 },
    ];
    const toDay = formOf(saved({ billing_day: 1, terms })).more;
    expect(toDay.map((m) => [m.days, m.stars, m.rub])).toEqual([
      ["2", "300", ""],
      ["0", "", "900"],
    ]);
    expect(formOf(saved({ terms })).more.map((m) => m.days)).toEqual(["60", "0"]);
  });

  it("gives every term after the first a key of its own", () => {
    const terms = [30, 60, 90].map((days) => ({ days, price_stars: 100, price_rub: null }));
    const keys = [...formOf(saved({ terms })).more, ...formOf(saved({ terms })).more, newTerm()].map((m) => m.key);
    expect(new Set(keys).size).toBe(5);
  });

  it("leaves empty a price there is none of, a 0 kept", () => {
    const none = formOf(saved({ price_stars: null, price_rub: null, extra_devices: { max: 0, price_stars: null, price_rub: null } }));
    expect([none.stars, none.rub, none.devMax, none.devStars, none.devRub]).toEqual(["", "", "0", "", ""]);
    const zero = formOf(saved({ price_stars: 0, price_rub: 0, extra_devices: { max: 1, price_stars: 0, price_rub: 0 } }));
    expect([zero.stars, zero.rub, zero.devMax, zero.devStars, zero.devRub]).toEqual(["0", "0", "1", "0", "0"]);
  });

  it("puts a tariff without a clients' group in none", () => {
    expect(formOf(saved({ group_id: null })).clientGroup).toBe(0);
  });

  it("offers every 30 days for a reset of none on a tariff with nothing to renew", () => {
    expect(formOf(saved({ reset_strategy: "none", traffic_limit: null, pools: [] })).reset).toBe("period");
    expect(formOf(saved({ reset_strategy: "none" })).reset).toBe("none");
  });
});

describe("formQuotas", () => {
  // Protocols 11, 22 and 33 of the groups 10, 20 and 30, one on each of the nodes 1, 2 and 3:
  // an id of a node is never one of a protocol, so the one is not taken for the other.
  const ins = [inbound(11, 1, 10), inbound(22, 2, 20), inbound(33, 3, 30)];
  const nodeOne = { all: false, nodes: new Set([1]), inbounds: new Set<number>() };
  // A clients' group whose servers are node 2 and protocol 33, its own or as the tariff's.
  const clientGroup = (id: number, asTariff: boolean) => ({ id, servers: { as_tariff: asTariff, nodes: [2], inbounds: [33] } }) as unknown as Schemas["GroupView"];

  it("gives the main traffic's limit and the groups as the form holds them", () => {
    const f = form({ unlimited: true, groups: { 10: { mode: "own", gb: "5" } } });
    const q = formQuotas(f, undefined, undefined);
    expect(q.trafficLimited).toBe(false);
    expect(q.groups).toBe(f.groups);
    expect(formQuotas(form({ unlimited: false }), undefined, undefined).trafficLimited).toBe(true);
  });

  it("serves the groups of the tariff's servers, none looked at while the protocols load", () => {
    expect(formQuotas(form({ servers: nodeOne }), [], ins).served).toEqual(new Set([10]));
    expect(formQuotas(form({ servers: nodeOne }), [], undefined).served).toBeUndefined();
  });

  it("stands a client of the tariff on the servers of its clients' group when the group has its own", () => {
    const f = form({ servers: nodeOne, clientGroup: 5 });
    expect(formQuotas(f, [clientGroup(5, false)], ins).served).toEqual(new Set([20, 30]));
    expect(formQuotas(f, [clientGroup(5, true)], ins).served).toEqual(new Set([10]));
    expect(formQuotas(f, [clientGroup(6, false)], ins).served).toEqual(new Set([10]));
    expect(formQuotas({ ...f, clientGroup: 0 }, [clientGroup(5, false)], ins).served).toEqual(new Set([10]));
    expect(formQuotas(f, undefined, ins).served).toEqual(new Set([10]));
  });
});

describe("monthlyResetDay", () => {
  it("is the billing day typed while the term goes up to one", () => {
    expect(monthlyResetDay({ term: "day", billingDay: "15" })).toBe(15);
    expect(monthlyResetDay({ term: "day", billingDay: "1" })).toBe(1);
    expect(monthlyResetDay({ term: "day", billingDay: "31" })).toBe(31);
  });

  it("is none for a term in days, or a day that is no day of a month", () => {
    expect(monthlyResetDay({ term: "days", billingDay: "15" })).toBeNull();
    for (const billingDay of ["", "0", "32", "x"]) expect(monthlyResetDay({ term: "day", billingDay })).toBeNull();
  });
});

describe("previewOf", () => {
  const none = { pools: undefined, inbounds: undefined, packages: undefined, giftable: [] };
  const pool = (id: number, name: string, inboundIds: number[]) => ({ id, name, inbound_ids: inboundIds }) as Schemas["PoolView"];

  it("names the tariff as typed, the placeholder while it has no name", () => {
    expect(previewOf(form({ name: "  Month  " }), none).name).toBe("Month");
    expect(previewOf(form({ name: "  " }), none).name).toBe(t("tariffs.namePlaceholder"));
  });

  it("says no limit for a limit turned off, a 0 or what is no number", () => {
    const limits = (edit: Partial<TariffForm>) => {
      const p = previewOf(form(edit), none);
      return [p.traffic, p.devices, p.speed];
    };
    expect(limits({ gb: "1,5", devices: "3", speed: "50", speedUnlimited: false })).toEqual([Math.round(1.5 * GiB), 3, 50]);
    expect(limits({ unlimited: true, devicesUnlimited: true, speedUnlimited: true, speed: "50" })).toEqual([null, null, null]);
    expect(limits({ gb: "0", devices: "0", speed: "0", speedUnlimited: false })).toEqual([null, null, null]);
    expect(limits({ gb: "x", devices: "", speed: "x", speedUnlimited: false })).toEqual([null, null, null]);
  });

  it("counts the devices online in the online mode", () => {
    expect(previewOf(form({ deviceMode: "online" }), none).online).toBe(true);
    expect(previewOf(form({ deviceMode: "bound" }), none).online).toBe(false);
  });

  it("shows each server group in its mode, serving while a protocol of it that is on is among the servers", () => {
    const pools = [pool(1, "A", [10]), pool(2, "B", [20]), pool(3, "C", [30]), pool(4, "D", [])];
    const ins = [inbound(10, 1, 1), inbound(20, 2, 2), inbound(30, 1, 3, false)];
    const f = form({ servers: { all: false, nodes: new Set([1]), inbounds: new Set() }, groups: { 1: { mode: "own", gb: "5" } } });
    expect(previewOf(f, { ...none, pools, inbounds: ins }).groups).toEqual([
      { name: "A", draft: { mode: "own", gb: "5" }, serving: true },
      { name: "B", draft: { mode: "main", gb: "" }, serving: false },
      { name: "C", draft: { mode: "main", gb: "" }, serving: false },
      { name: "D", draft: { mode: "main", gb: "" }, serving: false },
    ]);
    expect(previewOf(f, { ...none, pools }).groups.map((g) => g.serving)).toEqual([false, false, false, false]);
    expect(previewOf(f, { ...none, inbounds: ins }).groups).toEqual([]);
  });

  it("shows the gifts ticked that fit what the tariff gives, each as the packages' list says it", () => {
    const pkg = (id: number, poolId: number | null) => ({ id, name: `P${id}`, bytes: 10 * GiB, pool_id: poolId, lifetime: "period", days: 0 }) as Schemas["PackageView"];
    const pools = [pool(1, "A", [])];
    const [one, two, three] = [pkg(1, 1), pkg(2, null), pkg(3, null)];
    const f = form({ gifts: new Set([1, 2]) });
    expect(previewOf(f, { ...none, pools, packages: [one, two, three], giftable: [one, three] }).gifts).toEqual([packageLine(one, pools)]);
    expect(previewOf(f, { ...none, giftable: [one] }).gifts).toEqual([]);
  });

  it("shows the description trimmed", () => {
    expect(previewOf(form({ description: "  Fast\nand safe \n" }), none).description).toBe("Fast\nand safe");
  });
});

describe("groupLine", () => {
  const line = (mode: GroupDraft["mode"], gb: string) => groupLine({ name: "WL", draft: { mode, gb } });

  it("gives a group with a limit of its own the traffic typed, a dash while that is no amount", () => {
    expect(line("own", " 1,5 ")).toBe(t("tariffs.groupOwn", { name: "WL", gb: bytes(Math.round(1.5 * GiB)) }));
    for (const gb of ["", "0", "-2", "x"]) expect(line("own", gb)).toBe(t("tariffs.groupOwn", { name: "WL", gb: "—" }));
  });

  it("says how the tariff has a group of any other mode, whatever traffic is typed", () => {
    expect(line("unlimited", "5")).toBe(t("tariffs.groupUnlimited", { name: "WL" }));
    expect(line("closed", "5")).toBe(t("tariffs.groupClosed", { name: "WL" }));
    expect(line("main", "5")).toBe(t("tariffs.groupIn", { name: "WL" }));
  });
});

const bodyOf = (f: TariffForm) => {
  const made = tariffBody(f, ctx);
  if ("errors" in made) throw new Error(`errors: ${JSON.stringify(made.errors)}`);
  return made.body;
};
const errorsOf = (f: TariffForm) => {
  const made = tariffBody(f, ctx);
  return "errors" in made ? made.errors : {};
};

describe("the body of a tariff's form", () => {
  it("sends the first term in days and its prices", () => {
    const body = bodyOf(form({ duration: "30", stars: "150" }));
    expect(body.duration_days).toBe(30);
    expect(body.terms).toEqual([{ days: 30, price_stars: 150, price_rub: 19900 }]);
    expect(body.price_rub).toBe(19900);
    expect(body.billing_day).toBeUndefined();
  });

  it("counts months up to the billing day as 30 days each", () => {
    const body = bodyOf(form({ term: "day", monthsN: "3", billingDay: "15" }));
    expect(body.duration_days).toBe(90);
    expect(body.billing_day).toBe(15);
  });

  it("sends no expiry for an explicit 0", () => {
    expect(bodyOf(form({ duration: "0" })).duration_days).toBe(0);
    expect(bodyOf(form({ term: "day", monthsN: "0", billingDay: "1" })).duration_days).toBe(0);
  });

  it("takes an empty term for a mistake, never for no expiry", () => {
    // A term left empty went as 0, no expiry: the bot sold it forever at the price of a short one.
    expect(Object.keys(errorsOf(form({ more: [{ ...newTerm(), rub: "499" }] })))).toEqual(["terms[1].days"]);
    expect(Object.keys(errorsOf(form({ more: [{ ...newTerm(), days: " ", rub: "499" }] })))).toEqual(["terms[1].days"]);
    expect(Object.keys(errorsOf(form({ duration: "" })))).toEqual(["duration_days"]);
    expect(Object.keys(errorsOf(form({ term: "day", monthsN: "", billingDay: "1" })))).toEqual(["duration_days"]);
    expect(Object.keys(errorsOf(form({ term: "day", monthsN: "1", billingDay: "" })))).toEqual(["billing_day"]);
  });

  it("sends the terms after the first with their prices", () => {
    const body = bodyOf(form({ duration: "30", more: [{ ...newTerm(), days: "90", rub: "499" }] }));
    expect(body.terms).toEqual([
      { days: 30, price_rub: 19900 },
      { days: 90, price_rub: 49900 },
    ]);
  });

  it("names the fields that are wrong", () => {
    expect(Object.keys(errorsOf(form({ name: " ", duration: "4000", gb: "0" }))).sort()).toEqual(["duration_days", "name", "traffic_limit"]);
    expect(Object.keys(errorsOf(form({ more: [{ ...newTerm(), days: "30", rub: "1" }] })))).toEqual(["terms[1].days"]);
    expect(Object.keys(errorsOf(form({ more: [{ ...newTerm(), days: "60" }] })))).toEqual(["terms[1].price_rub"]);
    expect(Object.keys(errorsOf(form({ rub: "", onSale: true })))).toEqual(["on_sale"]);
  });

  it("takes a price in rubles only as a sum: no exponent, hex or third decimal", () => {
    for (const rub of ["1e3", "0x64", "199,505"]) expect(Object.keys(errorsOf(form({ rub })))).toEqual(["price_rub"]);
    expect(bodyOf(form({ rub: "1 500,5" })).price_rub).toBe(150050);
  });

  it("keeps what has not loaded out of the body", () => {
    const made = tariffBody(form(), { ...ctx, pools: undefined, packages: undefined });
    expect("body" in made && made.body.pools).toBeUndefined();
    expect("body" in made && made.body.gifts).toBeUndefined();
  });

  it("serializes and validates separate concurrent ip_limit in bound mode", () => {
    const finite = bodyOf(form({ deviceMode: "bound", devices: "3", ipLimitUnlimited: false, ipLimit: "5" }));
    expect(finite.ip_limit).toBe(5);
    expect(finite.clear_ip_limit).toBeUndefined();
    const unlim = bodyOf(form({ deviceMode: "bound", ipLimitUnlimited: true, ipLimit: "5" }));
    expect(unlim.ip_limit).toBeUndefined();
    expect(unlim.clear_ip_limit).toBe(true);
    const online = bodyOf(form({ deviceMode: "online", ipLimitUnlimited: false, ipLimit: "5" }));
    expect(online.ip_limit).toBeUndefined();
    expect(online.clear_ip_limit).toBeUndefined();
    expect(Object.keys(errorsOf(form({ deviceMode: "bound", ipLimitUnlimited: false, ipLimit: "0" })))).toEqual(["ip_limit"]);
    expect(Object.keys(errorsOf(form({ deviceMode: "bound", ipLimitUnlimited: false, ipLimit: "1001" })))).toEqual(["ip_limit"]);
  });

  it("validates and serializes FUP tiers and boost config", () => {
    const base = form({
      speedUnlimited: false,
      speed: "100",
      fup: {
        enabled: true,
        window: "60",
        hysteresis: "80",
        cooldown: "10",
        scope: "main",
        tiers: [newFUPTier("5", "50"), newFUPTier("15", "10")],
      },
      boost: {
        enabled: true,
        unlimited: false,
        speed: "250",
        duration: "120",
        volumeGb: "10",
        excludeFup: true,
        onCreate: true,
        onRenew: false,
        onSwitch: true,
        onReset: false,
      },
    });
    const body = bodyOf(base);
    expect(body.fup).toEqual({
      window_minutes: 60,
      hysteresis_percent: 80,
      cooldown_minutes: 10,
      scope: "main",
      tiers: [
        { threshold_bytes: 5 * GiB, speed_mbps: 50 },
        { threshold_bytes: 15 * GiB, speed_mbps: 10 },
      ],
    });
    expect(body.clear_fup).toBeUndefined();
    expect(body.boost).toEqual({
      speed_mbps: 250,
      unlimited: false,
      duration_minutes: 120,
      volume_bytes: 10 * GiB,
      exclude_fup: true,
      triggers: { on_create: true, on_renew: false, on_switch: true, on_reset: false },
    });
    expect(body.clear_boost).toBeUndefined();

    // Invalid FUP: speed >= base speed, non-ascending thresholds, non-descending speeds.
    expect(Object.keys(errorsOf({ ...base, fup: { ...base.fup, tiers: [newFUPTier("5", "100")] } }))).toEqual(["fup.tiers"]);
    expect(Object.keys(errorsOf({ ...base, fup: { ...base.fup, tiers: [newFUPTier("10", "50"), newFUPTier("10", "20")] } }))).toEqual(["fup.tiers"]);
    expect(Object.keys(errorsOf({ ...base, fup: { ...base.fup, tiers: [newFUPTier("5", "20"), newFUPTier("10", "30")] } }))).toEqual(["fup.tiers"]);

    // Invalid boost: speed <= base speed, no bound, no triggers.
    expect(Object.keys(errorsOf({ ...base, boost: { ...base.boost, speed: "100" } }))).toEqual(["boost.speed_mbps"]);
    expect(Object.keys(errorsOf({ ...base, boost: { ...base.boost, duration: "", volumeGb: "" } }))).toEqual(["boost"]);
    expect(Object.keys(errorsOf({ ...base, boost: { ...base.boost, onCreate: false, onSwitch: false } }))).toEqual(["boost.triggers"]);
  });

  it("preserves zero cooldown and fractional GiB byte thresholds on round-trip", () => {
    const smallBytes = Math.round(0.001 * GiB);
    const t1 = Math.round(1.001 * GiB);
    const t2 = Math.round(1.002 * GiB);
    const draft = fupDraftOf({
      window_minutes: 30,
      hysteresis_percent: 80,
      cooldown_minutes: 0,
      scope: "all",
      tiers: [
        { threshold_bytes: smallBytes, speed_mbps: 50 },
        { threshold_bytes: t1, speed_mbps: 30 },
        { threshold_bytes: t2, speed_mbps: 10 },
      ],
    });
    expect(draft.cooldown).toBe("0");
    const body = bodyOf(form({ speedUnlimited: false, speed: "100", fup: draft }));
    expect(body.fup?.cooldown_minutes).toBe(0);
    expect(body.fup?.tiers.map((x) => x.threshold_bytes)).toEqual([smallBytes, t1, t2]);
    // Adjacent 1-byte thresholds must stay distinct and ascending after reload.
    const adj1 = 10_737_418_241;
    const adj2 = 10_737_418_242;
    const adjDraft = fupDraftOf({
      window_minutes: 60,
      cooldown_minutes: 0,
      tiers: [
        { threshold_bytes: adj1, speed_mbps: 50 },
        { threshold_bytes: adj2, speed_mbps: 10 },
      ],
    });
    const adjBody = bodyOf(form({ speedUnlimited: false, speed: "100", fup: adjDraft }));
    expect(adjBody.fup?.tiers.map((x) => x.threshold_bytes)).toEqual([adj1, adj2]);
    // Omitted cooldown on an existing config also loads as 0 instead of silently adding 5m.
    expect(fupDraftOf({ window_minutes: 30, tiers: [{ threshold_bytes: GiB, speed_mbps: 20 }] }).cooldown).toBe("0");
  });
});

describe("the price of a device by the day", () => {
  it("is sent with the prices, and with devices unlimited too", () => {
    expect(bodyOf(form({ devMax: "2", devRub: "49", devByDays: true })).extra_devices).toEqual({ max: 2, price_stars: null, price_rub: 4900, by_days: true });
    expect(bodyOf(form({ devMax: "2", devRub: "49" })).extra_devices).toEqual({ max: 2, price_stars: null, price_rub: 4900, by_days: false });
    expect(bodyOf(form({ devicesUnlimited: true, devByDays: true })).extra_devices).toEqual({ max: 0, price_stars: null, price_rub: null, by_days: true });
  });

  it("is off for a tariff saved by a panel that did not know it", () => {
    expect(formOf(saved({ extra_devices: { max: 1, price_stars: 40, price_rub: null } })).devByDays).toBe(false);
  });
});
