import { describe, expect, it } from "vitest";
import type { Inbound, Schemas, Tariff } from "../../../api/client";
import { t } from "../../../i18n";
import { bytes, days, GiB, months } from "../../../lib/format";
import { giftNames, groupsText, resetLabel, serversText, tariffSummary, tariffTerm } from "./card-model";

type Node = Schemas["NodeInfo"];
type Package = Schemas["PackageView"];

// The fields the texts read; the rest of a view does not matter to them.
const tariff = (p: Partial<Tariff>) => ({ reset_strategy: "period", billing_day: null, pools: [], servers: { all: false, nodes: [], inbounds: [] }, gifts: [], ...p }) as Tariff;
const node = (id: number, name: string, local = false) => ({ id, name, local }) as Node;
const inbound = (id: number, title: string, sub_name = "") => ({ id, title, sub_name }) as Inbound;
const pkg = (id: number, name: string) => ({ id, name }) as Package;

describe("tariffTerm", () => {
  it("is no expiry for a term of 0 days, with a billing day or without", () => {
    expect(tariffTerm(tariff({ duration_days: 0 }))).toBe(t("time.forever"));
    expect(tariffTerm(tariff({ duration_days: 0, billing_day: 15 }))).toBe(t("time.forever"));
  });
  it("counts months up to the billing day, 30 days a month", () => {
    expect(tariffTerm(tariff({ duration_days: 90, billing_day: 15 }))).toBe(t("tariffs.termToDay", { months: months(3), d: 15 }));
    expect(tariffTerm(tariff({ duration_days: 30, billing_day: 1 }))).toBe(t("tariffs.termToDay", { months: months(1), d: 1 }));
  });
  it("counts days without a billing day", () => {
    expect(tariffTerm(tariff({ duration_days: 45 }))).toBe(days(45));
    expect(tariffTerm(tariff({ duration_days: 30 }))).toContain("30");
  });
});

describe("tariffSummary", () => {
  // A month of 100 GB on 3 bound devices with no speed limit, with `p` made.
  const limits = (p: Partial<Tariff> = {}) => tariff({ traffic_limit: 100 * GiB, duration_days: 30, device_limit: 3, device_mode: "bound", speed_limit: null, ...p });
  it("says the traffic, the term and the bound devices, and no speed while it has no limit", () => {
    expect(tariffSummary(limits())).toBe(`${bytes(100 * GiB)} · ${days(30)} · ${t("userDrawer.devicesShort", { n: 3 })}`);
  });
  it("says what has no limit", () => {
    expect(tariffSummary(limits({ traffic_limit: null, device_limit: null, duration_days: 0 }))).toBe(`${t("users.unlimited")} · ${t("time.forever")} · ${t("tariffs.devicesUnlimitedShort")}`);
  });
  it("counts devices online in the online mode, and adds a speed limit", () => {
    expect(tariffSummary(limits({ device_mode: "online", device_limit: 2, speed_limit: 50 }))).toBe(`${bytes(100 * GiB)} · ${days(30)} · ${t("deviceMode.shortOnline", { n: 2 })} · ${t("tariffs.speedShort", { n: 50 })}`);
  });
  it("keeps a limit of 0 as a limit", () => {
    expect(tariffSummary(limits({ traffic_limit: 0, speed_limit: 0 }))).toBe(`${bytes(0)} · ${days(30)} · ${t("userDrawer.devicesShort", { n: 3 })} · ${t("tariffs.speedShort", { n: 0 })}`);
  });
});

describe("resetLabel", () => {
  it("names the billing day of a reset on the month's start", () => {
    expect(resetLabel(tariff({ reset_strategy: "month_start", billing_day: 15 }))).toBe(t("tariffs.resetOnDay", { d: 15 }));
    expect(resetLabel(tariff({ reset_strategy: "month_start", billing_day: 15 }))).toContain("15");
  });
  it("says the strategy alone without a billing day, or for another strategy", () => {
    expect(resetLabel(tariff({ reset_strategy: "month_start", billing_day: null }))).toBe(t("tariffs.resetLabel.month_start"));
    expect(resetLabel(tariff({ reset_strategy: "period", billing_day: 15 }))).toBe(t("tariffs.resetLabel.period"));
    expect(resetLabel(tariff({ reset_strategy: "none", billing_day: 15 }))).toBe(t("tariffs.resetLabel.none"));
  });
});

describe("groupsText", () => {
  const names = new Map([
    [1, "WL"],
    [2, "Premium"],
    [3, "Free"],
    [4, "Video"],
  ]);
  it("names the groups apart from the main traffic with their modes, in the tariff's order", () => {
    const pools = [
      { pool_id: 1, mode: "own", traffic_limit: 100 * GiB },
      { pool_id: 2, mode: "closed" },
      { pool_id: 3, mode: "main" },
      { pool_id: 4, mode: "unlimited" },
    ] as Tariff["pools"];
    expect(groupsText(tariff({ pools }), names)).toBe(`WL ${bytes(100 * GiB)} · Premium ${t("pools.short.closed")} · Video ${t("pools.short.unlimited")}`);
  });
  it("says a limit of its own without the number when there is none", () => {
    expect(groupsText(tariff({ pools: [{ pool_id: 1, mode: "own" }] }), names)).toBe(`WL ${t("pools.mode.own")}`);
  });
  it("leaves out a group with no name: one gone, or the names not loaded", () => {
    const pools = [{ pool_id: 9, mode: "closed" }] as Tariff["pools"];
    expect(groupsText(tariff({ pools }), names)).toBe("");
    expect(groupsText(tariff({ pools: [{ pool_id: 1, mode: "closed" }] }), new Map())).toBe("");
  });
});

describe("serversText", () => {
  const nodes = [node(1, "NL"), node(2, "", true)];
  const inbounds = [inbound(10, "VLESS", "Fast"), inbound(11, "Trojan")];
  it("is nothing until both lists load", () => {
    const tr = tariff({ servers: { all: false, nodes: [1], inbounds: [] } });
    expect(serversText(tr, undefined, inbounds)).toBeNull();
    expect(serversText(tr, nodes, undefined)).toBeNull();
  });
  it("names the nodes whole, then the single protocols by the name clients see; one gone by its id", () => {
    const tr = tariff({ servers: { all: false, nodes: [1, 2, 9], inbounds: [10, 11, 99] } });
    expect(serversText(tr, nodes, inbounds)).toBe(`NL, ${t("nodes.localName")}, #9, Fast, Trojan, #99`);
  });
  it("says none is chosen only once the lists are here", () => {
    expect(serversText(tariff({}), [], [])).toBe(t("servers.none"));
  });
});

describe("giftNames", () => {
  it("names the gifts in the tariff's order", () => {
    expect(giftNames(tariff({ gifts: [3, 1] }), [pkg(1, "A"), pkg(3, "B")])).toBe("B, A");
  });
  it("leaves out a package not in the list, and one without a name", () => {
    expect(giftNames(tariff({ gifts: [1, 2, 4] }), [pkg(1, "A"), pkg(4, "")])).toBe("A");
    expect(giftNames(tariff({ gifts: [1] }), undefined)).toBe("");
    expect(giftNames(tariff({ gifts: [] }), [pkg(1, "A")])).toBe("");
  });
});
