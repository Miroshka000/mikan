import { describe, expect, it } from "vitest";
import { retrying } from "./retry";

/** A load that fails `failures` times, then gives "texts"; `calls` counts the asks. */
function flaky(failures: number) {
  const state = { calls: 0 };
  const load = async () => {
    state.calls++;
    if (state.calls <= failures) throw new Error(`lost ${state.calls}`);
    return "texts";
  };
  return { state, load };
}

describe("a load asked for again", () => {
  it("gives what a later try brings", async () => {
    const { state, load } = flaky(2);
    await expect(retrying(load, 3, 0)).resolves.toBe("texts");
    expect(state.calls).toBe(3);
  });

  it("fails with the last failure once the tries are spent", async () => {
    const { state, load } = flaky(5);
    await expect(retrying(load, 3, 0)).rejects.toThrow("lost 3");
    expect(state.calls).toBe(3);
  });

  it("asks once when the first try succeeds", async () => {
    const { state, load } = flaky(0);
    await expect(retrying(load, 3, 0)).resolves.toBe("texts");
    expect(state.calls).toBe(1);
  });
});
