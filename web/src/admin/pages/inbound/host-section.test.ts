import { QueryClient } from "@tanstack/react-query";
import { describe, expect, it, vi } from "vitest";
import { ApiError } from "../../../api/client";
import { qk } from "../../../api/hooks";
import { sectionGone, unpicked } from "./host-section";

describe("the section picked in a form of an address", () => {
  // A form of an address: its other fields, and the section picked (undefined: none).
  const form = (section?: number): { name: string; section?: number } => ({ name: "a", section });

  it("goes once the save is answered, and a pick made since stays", () => {
    expect(unpicked(7)(form(7))).toEqual(form());
    expect(unpicked(7)(form(8))).toEqual(form(8));
    // A save that sent no section leaves the form as it is.
    expect(unpicked(undefined)(form(8))).toEqual(form(8));
  });

  it("is told deleted elsewhere by its refusal, and the sections are read again", () => {
    const qc = new QueryClient();
    const read = vi.spyOn(qc, "invalidateQueries");
    const gone = new ApiError(422, { errors: [{ location: "body.section_id", message: "section_not_found" }] });
    expect(sectionGone(qc, gone)).toBe(true);
    expect(read.mock.calls.map(([f]) => f?.queryKey)).toEqual([qk.sections]);
    expect(sectionGone(qc, new ApiError(422, { errors: [{ location: "body.name", message: "name_bad_char" }] }))).toBe(false);
    expect(sectionGone(qc, new Error("network"))).toBe(false);
    expect(read).toHaveBeenCalledTimes(1);
  });
});
