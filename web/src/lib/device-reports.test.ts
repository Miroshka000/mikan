import { describe, expect, it } from "vitest";
import type { Schemas } from "../api/client";
import { t } from "../i18n";
import { compareNetworks, failureItems, failures, OUTCOMES, operatorLabel, operatorParts, percent, placeLabel, whyLines } from "./device-reports";

const counts = (c: Partial<Schemas["ReportCounts"]> = {}): Schemas["ReportCounts"] => ({
  ok: 0,
  failed: 0,
  blocked: 0,
  timeout: 0,
  reset: 0,
  refused: 0,
  tls: 0,
  dns: 0,
  other: 0,
  ...c,
});

const network = (operator: string, c: Partial<Schemas["ReportCounts"]>, place: { country?: string; region?: string } = {}): Schemas["NetworkReports"] => ({
  operator,
  ...place,
  counts: counts(c),
});

describe("failures", () => {
  it("lists the ways the checks failed in the panel's order, those with none left out", () => {
    expect(failures(counts({ ok: 9, failed: 6, other: 1, tls: 2, timeout: 3 }))).toEqual([
      { outcome: "timeout", n: 3 },
      { outcome: "tls", n: 2 },
      { outcome: "other", n: 1 },
    ]);
    expect(failures(counts({ ok: 4 }))).toEqual([]);
  });
  it("follows the outcomes the panel keeps", () => {
    expect(OUTCOMES).toEqual(["ok", "timeout", "reset", "refused", "tls", "dns", "other"]);
  });
});

describe("failureItems", () => {
  it("names each failure with its count", () => {
    expect(failureItems(counts({ failed: 3, reset: 2, dns: 1 }))).toEqual([`${t("nodeReports.outcome.reset")} 2`, `${t("nodeReports.outcome.dns")} 1`]);
  });
});

describe("operatorParts", () => {
  it("keeps a code apart from the name", () => {
    expect(operatorParts({ operator: "250-01", name: "MTS RUS" })).toEqual({ name: "MTS RUS", code: "250-01" });
    expect(operatorParts({ operator: "AS8359" })).toEqual({ name: "AS8359", code: "" });
    expect(operatorParts({ operator: "mts rus", name: "MTS RUS" })).toEqual({ name: "MTS RUS", code: "" });
    expect(operatorParts({ operator: "", name: "" })).toEqual({ name: "", code: "" });
  });
});

describe("operatorLabel", () => {
  it("puts the code beside the name", () => {
    expect(operatorLabel({ operator: "250-01", name: "MTS RUS" })).toBe("MTS RUS (250-01)");
    expect(operatorLabel({ operator: "AS8359", name: " MTS " })).toBe("MTS (AS8359)");
  });
  it("says the code alone when the app gave no name", () => {
    expect(operatorLabel({ operator: "250-99" })).toBe("250-99");
  });
  it("does not repeat a key made of the name", () => {
    expect(operatorLabel({ operator: "mts rus", name: "MTS RUS" })).toBe("MTS RUS");
    expect(operatorLabel({ operator: "mts rus" })).toBe("mts rus");
  });
  it("is empty for an operator nobody named", () => {
    expect(operatorLabel({ operator: "" })).toBe("");
  });
});

describe("placeLabel", () => {
  it("names the region when there is one, else the country", () => {
    expect(placeLabel({ country: "RU", region: "RU-MOW" })).toBe("RU-MOW");
    expect(placeLabel({ country: "RU" })).toBe("RU");
    expect(placeLabel({})).toBe("");
  });
});

describe("compareNetworks", () => {
  it("puts the most cut off first, then the most failing, then the most working, then by name and place", () => {
    const list = [
      network("250-99", { ok: 9 }),
      network("250-01", { failed: 3, blocked: 1 }, { country: "RU", region: "RU-SPE" }),
      network("250-01", { failed: 3, blocked: 1 }, { country: "RU", region: "RU-MOW" }),
      network("AS8359", { failed: 5 }),
      network("250-02", { failed: 3, blocked: 2 }),
      network("", { ok: 9 }),
    ].sort(compareNetworks);
    expect(list.map((n) => `${n.operator}|${n.region ?? ""}`)).toEqual(["250-02|", "250-01|RU-MOW", "250-01|RU-SPE", "AS8359|", "|", "250-99|"]);
  });
});

describe("percent", () => {
  it("rounds to a whole percent and takes nothing of nothing", () => {
    expect(percent(5, 6)).toBe(83);
    expect(percent(0, 0)).toBe(0);
  });
});

describe("whyLines", () => {
  it("says nothing for a change the detector did not make", () => {
    expect(whyLines(undefined)).toEqual([]);
    expect(whyLines({})).toEqual([]);
  });
  it("tells the activity, the reports with their handshakes, and the networks", () => {
    const lines = whyLines({
      activity: { blocked: 4, reached: 10, networks: 2 },
      reports: {
        ok: 20,
        blocked: 6,
        networks: 3,
        handshake: 5,
        top: [
          { operator: "250-01", name: "MTS RUS", country: "RU", region: "RU-MOW", blocked: 4 },
          { operator: "AS8359", blocked: 2 },
        ],
      },
    });
    expect(lines).toEqual([
      t("inbounds.why.activity", { n: 4, total: 14, networks: 2 }),
      `${t("inbounds.why.reports", { n: 6, total: 26, networks: 3 })} · ${t("inbounds.why.handshake", { pct: 83 })}`,
      t("inbounds.why.top", { list: "MTS RUS (250-01) · RU-MOW: 4; AS8359: 2" }),
    ]);
    // The plurals take the Russian forms by the number.
    expect(lines[0]).toContain("2 сети");
    expect(lines[1]).toContain("3 сети");
  });
  it("leaves out the handshakes and the networks it has none of", () => {
    expect(whyLines({ reports: { ok: 1, blocked: 2, networks: 2, handshake: 0, top: [] } })).toEqual([t("inbounds.why.reports", { n: 2, total: 3, networks: 2 })]);
  });
});
