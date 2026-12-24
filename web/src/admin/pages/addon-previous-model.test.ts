import { describe, expect, it } from "vitest";
import { awaitsData, dataAnswer, dataChoices, dataChosen, erasedBy, type DataChoice, type Previous } from "./addon-previous-model";

const of = (iid: string, rest: Partial<Previous> = {}): Previous => ({ iid, ref: `acme/${iid}`, protocol: 2, kv_bytes: 1, grant_keys: 0, proof: "registry", decide: false, rights: [], ...rest });

/** An unsigned addon of the admin's own over the stopped one of the same name. */
const unsigned = of("notes", { ref: "local/notes", proof: "admin", decide: true });
/** The removed installation of the pair of a signed version: its data go back without a word. */
const removed = of("subs", { protocol: 3, removed: true, proof: "publisher_key" });
/** An official adapter of v1 that the admin has removed: the version of the catalog comes back under its id. */
const official = of("cardlink", { ref: "getmikan/cardlink", protocol: 1, removed: true, proof: "catalog" });
const stranger = of("subs", { proof: "none", reason: "repo_other" });

describe("what becomes of the data of before", () => {
  it.each<[string, Previous[], DataChoice[], DataChoice | undefined]>([
    ["nothing was before", [], [], undefined],
    ["nothing shows whose they are", [stranger], [], undefined],
    ["the author is the same", [of("subs"), of("helper")], [{ from: "subs" }, { from: "helper" }, "apart"], "apart"],
    ["one of two is the author's", [of("subs"), stranger], [{ from: "subs" }, "apart"], "apart"],
    ["an unsigned addon has the name", [unsigned], [{ from: "notes" }, "discard"], undefined],
    ["the addon comes back", [removed], [{ from: "subs" }, "discard"], { from: "subs" }],
    ["an official addon comes back", [official], [{ from: "cardlink" }, "discard"], { from: "cardlink" }],
  ])("where %s", (_, previous, choices, chosen) => {
    expect(dataChoices(previous)).toEqual(choices);
    expect(dataChosen(previous, undefined)).toEqual(chosen);
  });

  it("goes with the approval by the admin's word alone", () => {
    expect(dataAnswer([of("subs")], undefined)).toEqual({});
    expect(dataAnswer([of("subs")], { from: "subs" })).toEqual({ transfer_data: "subs" });
    expect(dataAnswer([unsigned], "discard")).toEqual({ discard_data: true });
  });

  it("is never a transfer the window does not offer, or no longer does", () => {
    expect(dataAnswer([stranger], { from: "subs" })).toEqual({});
    expect(dataAnswer([], { from: "subs" })).toEqual({});
    expect(dataAnswer([of("subs")], "discard")).toEqual({});
  });

  it("has to be said for an unsigned addon that takes the place of one of its name", () => {
    expect(awaitsData([unsigned], undefined)).toBe(true);
    expect(awaitsData([unsigned], "apart")).toBe(true);
    expect(awaitsData([unsigned], { from: "notes" })).toBe(false);
    expect(awaitsData([unsigned], "discard")).toBe(false);
    expect(awaitsData([of("subs")], undefined)).toBe(false);
  });

  it("is the end of those the addon itself had, where it takes another's", () => {
    expect(erasedBy([removed, of("helper")], { from: "helper" })).toBe("subs");
    expect(erasedBy([removed, of("helper")], { from: "subs" })).toBeUndefined();
    expect(erasedBy([of("helper")], { from: "helper" })).toBeUndefined();
  });
});
