import { describe, expect, it } from "vitest";
import { commit } from "./draft";

describe("a draft after its save", () => {
  const sent = { name: " Mikan ", accent: "#ff8a00" };
  const saved = { name: "Mikan", accent: "#FF8A00" };

  it("takes the value the server keeps while it is what was sent", () => {
    expect(commit(saved, sent)(sent)).toBe(saved);
    expect(commit(saved, sent)({ ...sent })).toBe(saved);
  });

  it("keeps an edit typed while the save was under way", () => {
    const typed = { ...sent, name: " Mikan VPN" };
    expect(commit(saved, sent)(typed)).toBe(typed);
  });
});
