import { describe, expect, it } from "vitest";
import { ApiError } from "../../../api/client";
import { checkNotice } from "./target";

describe("a failed check of the REALITY site", () => {
  it("says the node could not be asked as a notice, not as a refusal of the site", () => {
    expect(checkNotice(new ApiError(502, { detail: "node_no_answer" }))).toMatch(/Нода не ответила/);
    expect(checkNotice(new ApiError(409, { detail: "node_too_old" }))).toMatch(/обновите ноду/);
  });
  it("leaves a refusal of the site itself to the error", () => {
    expect(checkNotice(new ApiError(422, { detail: "bad_dest", errors: [{ location: "body.dest", message: "reality_dest_private" }] }))).toBeNull();
    expect(checkNotice(new ApiError(0, { detail: "network" }))).toBeNull();
    expect(checkNotice(new Error("x"))).toBeNull();
  });
});
