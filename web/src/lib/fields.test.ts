import { describe, expect, it } from "vitest";
import { ApiError } from "../api/client";
import { errorAt, fieldErrors, looseErrors, onFormError, under } from "./fields";

const refusal = (errors: { location?: string; message: string }[]) => new ApiError(422, { detail: "x", errors });

describe("the refusals of a form", () => {
  it("puts an entry and a part of a field under it", () => {
    expect(under("match.domains", "match.domains")).toBe(true);
    expect(under("match.domains[2]", "match.domains")).toBe(true);
    expect(under("billing.pay_date", "billing")).toBe(true);
    expect(under("match.domains_x", "match.domains")).toBe(false);
    expect(errorAt({ "match.domains[2]": "bad" }, "match.domains")).toBe("bad");
    expect(errorAt({ name: "taken" }, "match.domains")).toBeUndefined();
  });

  it("says the refusals no field of the form shows", () => {
    const errors = { port: "busy", "fields.flow": "bad flow", config: "the node did not take it", sni443: "no router" };
    expect(looseErrors(errors, ["port", "fields"])).toEqual(["the node did not take it", "no router"]);
    expect(looseErrors(errors, ["port", "fields", "config", "sni443"])).toEqual([]);
    expect(looseErrors({}, [])).toEqual([]);
  });

  it("shows a refusal with fields under them and any other as a toast", () => {
    const shown: Record<string, string>[] = [];
    const toasts: string[] = [];
    const toast = { error: (s: string) => void toasts.push(s) };
    const e = refusal([{ location: "body.config", message: "config_invalid" }]);
    expect(fieldErrors(e)).toHaveProperty("config");
    expect(onFormError(e, toast, (f) => void shown.push(f))).toBe(true);
    expect(shown).toHaveLength(1);
    expect(onFormError(new ApiError(500, { detail: "boom" }), toast)).toBe(false);
    expect(toasts).toHaveLength(1);
  });
});
