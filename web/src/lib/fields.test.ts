import { describe, expect, it } from "vitest";
import { ApiError } from "../api/client";
import { errorAt, fieldErrors, formErrors, looseErrors, onFormError, under, withoutErrors } from "./fields";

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

  it("keys an entry's refusal by its list, the first of a field kept", () => {
    expect(formErrors({ "own_ports[1]": "bad", "own_ports[3]": "worse", name: "taken", "fields.server-names[0]": "name" })).toEqual({ own_ports: "bad", name: "taken", "fields.server-names": "name" });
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

describe("the refusals left once fields change", () => {
  it("are all but those of the fields named, as a setter takes them", () => {
    const errors = { dest: "bad_dest", server_name: "required", port: "taken" };
    expect(withoutErrors("dest", "server_name")(errors)).toEqual({ port: "taken" });
    expect(withoutErrors("sni443")(errors)).toEqual(errors);
  });
});
