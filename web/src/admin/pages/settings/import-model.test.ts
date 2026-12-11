import { describe, expect, it } from "vitest";
import type { Schemas } from "../../../api/client";
import { jobOutcome } from "./import-model";

type Job = Schemas["JobState"];

const names = (...list: string[]) => ({ names: list, count: list.length });
const preview: Schemas["Preview"] = { total: 3, new: 2, on_hold: 0, statuses: {}, taken: names("bob"), no_link: names(), invalid: names() };
const botPreview: Schemas["BotPreview"] = { accounts: 4, matched: 3, links: 3, balances: 2, balance_total: 15000, currency: "RUB", carried: 0, payments: 9, owned: names(), unmatched: names("@eve") };
const report: Schemas["Report"] = { created: 2, links: 2, skipped: names("bob"), no_link: names(), failed: names() };
const botReport: Schemas["BotReport"] = { accounts: 3, links: 3, balances: 2, balance_total: 15000, currency: "RUB", payments: 9, owned: names(), failed: names() };

/** A job of `mode` in `state` that carries every result a job can, with `edit` made: which of them show is jobOutcome's call. */
const job = (mode: Job["mode"], state: Job["state"], edit: Partial<Job> = {}): Job => ({ mode, state, done: 2, total: 3, preview, bot_preview: botPreview, report, bot_report: botReport, ...edit });

const nothing = { failure: undefined, preview: undefined, botPreview: undefined, report: undefined, botReport: undefined };

describe("what the import card shows of its job", () => {
  it("is nothing before the panel has had a job, and nothing of a job without a mode", () => {
    expect(jobOutcome(undefined)).toStrictEqual(nothing);
    expect(jobOutcome({ state: "idle", done: 0, total: 0 })).toStrictEqual(nothing);
    expect(jobOutcome(job(undefined, "done"))).toStrictEqual(nothing);
  });

  it("is a check's previews once it is done, and never its reports", () => {
    expect(jobOutcome(job("preview", "done"))).toStrictEqual({ ...nothing, preview, botPreview });
  });

  it("is no preview while a check is on its way", () => {
    for (const state of ["fetching", "checking"] as const) expect(jobOutcome(job("preview", state))).toStrictEqual(nothing);
  });

  it("is an import's reports in every state, and never its previews", () => {
    for (const state of ["fetching", "importing", "done"] as const) expect(jobOutcome(job("import", state))).toStrictEqual({ ...nothing, report, botReport });
  });

  it("is the error of a failed job, an empty one when it gave none, beside what an import did before it", () => {
    expect(jobOutcome(job("preview", "failed", { error: "import_unreachable" }))).toStrictEqual({ ...nothing, failure: "import_unreachable" });
    expect(jobOutcome(job("import", "failed"))).toStrictEqual({ ...nothing, failure: "", report, botReport });
    expect(jobOutcome({ state: "failed", error: "import_busy", done: 0, total: 0 })).toStrictEqual({ ...nothing, failure: "import_busy" });
  });

  it("is no error of a job that did not fail", () => {
    expect(jobOutcome(job("import", "done", { error: "import_failed" })).failure).toBeUndefined();
    expect(jobOutcome(job("preview", "checking", { error: "import_failed" })).failure).toBeUndefined();
  });
});
