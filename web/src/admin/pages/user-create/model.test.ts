import { describe, expect, it } from "vitest";
import type { Tariff } from "../../../api/client";
import { MAX_TAGS } from "../../../components/tags";
import { t } from "../../../i18n";
import { GiB } from "../../../lib/format";
import { batchName, batchRange, createErrors, csvOf, draftDiffers, draftOf, emptyDraft, hasNumber, linksText, specOf, templateBody, type CreateCheck, type Template } from "./model";

const template = (over: Partial<Template> = {}): Template => ({
  id: 7,
  name: "Class 7",
  tariff_id: 2,
  traffic_limit: 50 * GiB,
  device_limit: 0,
  device_mode: null,
  ip_limit: null,
  speed_limit: null,
  reset_strategy: "period",
  term_days: 30,
  starts_on_connect: true,
  folder_id: 3,
  group_id: null,
  tags: ["school", "7a"],
  note: "class 7",
  name_pattern: "pupil-{nn}",
  updated_at: "2026-11-24T00:00:00Z",
  ...over,
});

describe("batch names", () => {
  it("puts the number in place of every mark, with zeros up to the mark's length", () => {
    expect(batchName("client-{n}", 7)).toBe("client-7");
    expect(batchName("school-{nnn}", 9)).toBe("school-009");
    expect(batchName("{nn} · {n}", 5)).toBe("05 · 5");
    expect(batchName("{nn}", 100)).toBe("100");
  });
  it("knows a pattern without a mark", () => {
    expect(hasNumber("client")).toBe(false);
    expect(hasNumber("client-{x}")).toBe(false);
    expect(hasNumber("client-{n}")).toBe(true);
  });
  it("names the first and the last client of a batch", () => {
    expect(batchRange("pupil-{nn}", 9, 3)).toEqual({ first: "pupil-09", last: "pupil-11" });
    expect(batchRange("pupil-{nn}", 9, 1)).toEqual({ first: "pupil-09", last: "pupil-09" });
  });
});

describe("the form and a template", () => {
  it("reads a template's limits: null is the tariff's, 0 is none", () => {
    const d = draftOf(template());
    expect(d.traffic).toBe(50 * GiB);
    expect(d.devices).toBeNull();
    expect(d.speed).toBeUndefined();
    expect(d.term).toBe(30);
    expect(d.wait).toBe(true);
    expect(d.folderId).toBe(3);
    expect(d.groupId).toBeNull();
    expect(d.tags).toBe("school, 7a");
    expect(d.pattern).toBe("pupil-{nn}");
  });
  it("sends what goes over the tariff and leaves the rest out", () => {
    expect(specOf(draftOf(template()))).toEqual({
      tariff_id: 2,
      traffic_limit: 50 * GiB,
      device_limit: 0,
      reset_strategy: "period",
      term_days: 30,
      starts_on_connect: true,
      folder_id: 3,
      tags: ["school", "7a"],
      note: "class 7",
    });
    expect(specOf(emptyDraft(4))).toEqual({ tariff_id: 4, tags: [] });
    expect(specOf(emptyDraft(null))).toEqual({ tags: [] });
  });
  it("sends expires_at instead of term_days when an exact datetime is chosen, and omits it from templates", () => {
    const draft = { ...emptyDraft(null), term: 30, expiresAt: "2026-12-31T15:30", resetStrategy: "month_start" as const };
    const out = specOf(draft);
    expect(out.term_days).toBeUndefined();
    expect(out.tariff_id).toBeUndefined();
    expect(out.reset_strategy).toBe("month_start");
    expect(out.expires_at).toMatch(/Z$/);
    const tpl = templateBody(draft, "Custom");
    expect("expires_at" in tpl).toBe(false);
    expect(tpl.reset_strategy).toBe("month_start");
  });
  it("drops reset_strategy when traffic is unlimited", () => {
    const out = specOf({ ...emptyDraft(null), traffic: null, resetStrategy: "period" });
    expect(out.traffic_limit).toBe(0);
    expect(out.reset_strategy).toBeUndefined();
  });
  it("round-trips a template through the form", () => {
    const t = template();
    expect(templateBody(draftOf(t), t.name)).toEqual({ name: "Class 7", name_pattern: "pupil-{nn}", ...specOf(draftOf(t)) });
    expect(draftDiffers(draftOf(t), t)).toBe(false);
    expect(draftDiffers({ ...draftOf(t), devices: 2 }, t)).toBe(true);
    expect(draftDiffers({ ...draftOf(t), tags: "7a, school" }, t)).toBe(true);
  });
});

describe("what a batch hands out", () => {
  const users = [
    { id: 1, name: "pupil-01", sub_url: "https://vpn.example.com/sub/a" },
    { id: 2, name: 'Иван "Ваня", 7a', sub_url: "https://vpn.example.com/sub/b" },
  ];
  it("lists every client with the link", () => {
    expect(linksText(users)).toBe("pupil-01 — https://vpn.example.com/sub/a\nИван \"Ваня\", 7a — https://vpn.example.com/sub/b");
  });
  it("writes a CSV with the names quoted where they need it", () => {
    expect(csvOf(users)).toBe('name,link\r\npupil-01,https://vpn.example.com/sub/a\r\n"Иван ""Ваня"", 7a",https://vpn.example.com/sub/b\r\n');
  });
  it("keeps a name a spreadsheet would run as a formula as text", () => {
    expect(csvOf([{ id: 3, name: "=HYPERLINK(1)", sub_url: "https://vpn.example.com/sub/c" }])).toBe("name,link\r\n'=HYPERLINK(1),https://vpn.example.com/sub/c\r\n");
    expect(csvOf([{ id: 4, name: "-1,2", sub_url: "" }])).toBe("name,link\r\n\"'-1,2\",\r\n");
  });
});

const standard = { id: 2, name: "Standard" } as Tariff;

/** One client named Anna on the tariff Standard, which may be sent, with `over` made. */
const check = (over: Partial<CreateCheck> = {}): CreateCheck => ({
  mode: "one",
  form: emptyDraft(2),
  tariff: standard,
  tariffs: [standard],
  name: "Anna",
  countOk: true,
  startOk: true,
  ...over,
});

const words = (n: number) => Array.from({ length: n }, (_, i) => `tag${i}`).join(", ");

describe("createErrors", () => {
  it("passes a form that may be sent, one client or a batch", () => {
    expect(createErrors(check())).toEqual({});
    expect(createErrors(check({ mode: "many", name: "" }))).toEqual({});
    expect(createErrors(check({ form: emptyDraft(null), tariff: undefined }))).toEqual({});
  });

  it("asks for a tariff while none is picked", () => {
    expect(createErrors(check({ form: emptyDraft(), tariff: undefined }))).toEqual({ tariff_id: t("userCreate.tariffRequired") });
    // The tariffs are not known yet: the form's one cannot be told gone.
    expect(createErrors(check({ tariff: undefined, tariffs: undefined }))).toEqual({ tariff_id: t("userCreate.tariffRequired") });
  });

  it("says the form's tariff is gone once the tariffs are known without it", () => {
    expect(createErrors(check({ tariff: undefined }))).toEqual({ tariff_id: t("userCreate.tariffGone") });
    expect(createErrors(check({ tariff: undefined, tariffs: [] }))).toEqual({ tariff_id: t("userCreate.tariffGone") });
  });

  it("asks one client for a name, spaces not counted", () => {
    expect(createErrors(check({ name: "" }))).toEqual({ name: t("userCreate.nameRequired") });
    expect(createErrors(check({ name: "  " }))).toEqual({ name: t("userCreate.nameRequired") });
  });

  it("checks a batch's count, first number and pattern, and no name", () => {
    const form = { ...emptyDraft(2), pattern: "client" };
    expect(createErrors(check({ mode: "many", name: "", countOk: false, startOk: false, form }))).toEqual({
      count: t("errors.api.batch_count"),
      start: t("userCreate.startBad"),
      name_pattern: t("errors.api.name_pattern_number"),
    });
    expect(createErrors(check({ mode: "many", countOk: false }))).toEqual({ count: t("errors.api.batch_count") });
    expect(createErrors(check({ mode: "many", startOk: false }))).toEqual({ start: t("userCreate.startBad") });
  });

  it("leaves a batch's fields alone when one client is made", () => {
    expect(createErrors(check({ countOk: false, startOk: false, form: { ...emptyDraft(2), pattern: "client" } }))).toEqual({});
  });

  it("refuses more labels than a client may have, a repeat counted once", () => {
    expect(createErrors(check({ form: { ...emptyDraft(2), tags: words(MAX_TAGS + 1) } }))).toEqual({ tags: t("tags.many", { n: MAX_TAGS }) });
    expect(createErrors(check({ form: { ...emptyDraft(2), tags: words(MAX_TAGS) } }))).toEqual({});
    expect(createErrors(check({ form: { ...emptyDraft(2), tags: `${words(MAX_TAGS)}, TAG0` } }))).toEqual({});
  });

  it("names every field that is wrong at once", () => {
    const form = { ...emptyDraft(), tags: words(MAX_TAGS + 1) };
    expect(Object.keys(createErrors(check({ form, tariff: undefined, name: "" }))).sort()).toEqual(["name", "tags", "tariff_id"]);
  });
});
