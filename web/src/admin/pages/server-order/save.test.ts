import { MutationObserver, QueryClient } from "@tanstack/react-query";
import { describe, expect, it, vi } from "vitest";
import { ApiError, errorText } from "../../../api/client";
import { qk } from "../../../api/hooks";
import type { OrderSave } from "./model";
import { orderSaveOptions } from "./save";

/** A refusal of the panel's, field by field: the API's location and code of each. */
const refusal = (codes: Record<string, string>) => new ApiError(422, { errors: Object.entries(codes).map(([field, code]) => ({ location: `body.${field}`, message: code })) });

/** A save of the order, the panel answering each request as told: refuse, a refusal of the one named. */
function setup(refuse: { sections?: ApiError; servers?: ApiError } = {}) {
  const qc = new QueryClient();
  const read = vi.spyOn(qc, "invalidateQueries");
  const toast = { ok: vi.fn(), error: vi.fn() };
  const sent: string[] = [];
  const onSaved = vi.fn();
  const onStale = vi.fn();
  const save = new MutationObserver(
    qc,
    orderSaveOptions(qc, toast, {
      orderSections: async () => {
        sent.push("sections");
        if (refuse.sections) throw refuse.sections;
      },
      orderServers: async () => {
        sent.push("servers");
        if (refuse.servers) throw refuse.servers;
      },
      onSaved,
      onStale,
    }),
  );
  return {
    sent,
    toast,
    onSaved,
    onStale,
    keys: () => read.mock.calls.map(([f]) => f?.queryKey),
    // A refusal is told by the toast; the promise mutate gives is not the page's to catch.
    run: (plan: OrderSave) => save.mutate(plan).catch(() => undefined),
  };
}

const servers = { host_ids: [2, 1] };
const regrouped = { host_ids: [2, 1], section_ids: [0, 7] };

describe("the save of the server order", () => {
  it("sends the sections' order first, then the servers', and says it is saved", async () => {
    const s = setup();
    await s.run({ sections: [8, 7], servers });
    expect(s.sent).toEqual(["sections", "servers"]);
    expect(s.onSaved).toHaveBeenCalledTimes(1);
    expect(s.toast.ok).toHaveBeenCalledTimes(1);
  });

  it("leaves the servers as they were when the sections' order is refused as stale", async () => {
    const s = setup({ sections: refusal({ ids: "section_order_mismatch" }) });
    await s.run({ sections: [8, 7], servers });
    expect(s.sent).toEqual(["sections"]);
    expect(s.onStale).toHaveBeenCalledTimes(1);
    expect(s.onSaved).not.toHaveBeenCalled();
  });

  it("reads the sections again after a refusal over a section deleted elsewhere", async () => {
    const s = setup({ servers: refusal({ section_ids: "section_not_found" }) });
    await s.run({ servers: regrouped });
    expect(s.onStale).toHaveBeenCalledTimes(1);
    expect(s.keys()).toContainEqual(qk.sections);
  });

  it("says why a save that is not stale was refused, and keeps the draft", async () => {
    const failure = new ApiError(500, { detail: "boom" });
    const s = setup({ servers: failure });
    await s.run({ servers });
    expect(s.onStale).not.toHaveBeenCalled();
    expect(s.onSaved).not.toHaveBeenCalled();
    expect(s.toast.error).toHaveBeenCalledWith(errorText(failure));
  });

  it("reads the protocols' addresses again when the servers changed sections, the order alone otherwise", async () => {
    const moved = setup();
    await moved.run({ servers: regrouped });
    expect(moved.keys()).toEqual([qk.sections, qk.inbounds, qk.nodes]);
    const ordered = setup();
    await ordered.run({ servers });
    expect(ordered.keys()).toEqual([qk.sections, qk.serverOrder, qk.nodes]);
  });
});
