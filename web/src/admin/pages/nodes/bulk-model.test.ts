import { describe, expect, it } from "vitest";
import { nodeBulkSummary, toggleNodeSelection } from "./bulk-model";

describe("node bulk selection", () => {
  it("toggles node ids without mutating the original set", () => {
    const start = new Set([1]);
    const added = toggleNodeSelection(start, 2);
    expect([...start]).toEqual([1]);
    expect([...added]).toEqual([1, 2]);
    expect([...toggleNodeSelection(added, 1)]).toEqual([2]);
  });

  it("summarizes enabled, disabled, and local/remote nodes", () => {
    expect(nodeBulkSummary([{ id: 1, local: true, enabled: true }])).toEqual({
      count: 1,
      hasEnabled: true,
      hasDisabled: false,
      remoteCount: 0,
      hasLocal: true,
      canRestart: false,
    });
    expect(
      nodeBulkSummary([
        { id: 1, local: true, enabled: true },
        { id: 2, local: false, enabled: false },
      ]),
    ).toEqual({
      count: 2,
      hasEnabled: true,
      hasDisabled: true,
      remoteCount: 1,
      hasLocal: true,
      canRestart: true,
    });
  });
});
