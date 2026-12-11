import { describe, expect, it } from "vitest";
import { shopLink, typedSubPort } from "./subscription-model";

describe("typedSubPort", () => {
  it("takes nothing typed for no port of its own", () => {
    expect(typedSubPort("")).toEqual({ valid: true, next: 0 });
    expect(typedSubPort("  ")).toEqual({ valid: true, next: 0 });
  });
  it("takes a port from 1 to 65535", () => {
    expect(typedSubPort("1")).toEqual({ valid: true, next: 1 });
    expect(typedSubPort("2053")).toEqual({ valid: true, next: 2053 });
    expect(typedSubPort("08443")).toEqual({ valid: true, next: 8443 });
    expect(typedSubPort(" 443 ")).toEqual({ valid: true, next: 443 });
    expect(typedSubPort("65535")).toEqual({ valid: true, next: 65535 });
  });
  it("refuses any other number, and keeps it as typed for the save it does not allow", () => {
    expect(typedSubPort("0")).toEqual({ valid: false, next: 0 });
    expect(typedSubPort("65536")).toEqual({ valid: false, next: 65536 });
    expect(typedSubPort("1.5")).toEqual({ valid: false, next: 1.5 });
    expect(typedSubPort("x")).toEqual({ valid: false, next: NaN });
  });
});

describe("shopLink", () => {
  const selling = { enabled: true, website: true, allow_new: true };
  const base = "https://sub.example.com/AbCd1234/";
  it("is the shop at the links' address while the panel sells to newcomers on its site", () => {
    expect(shopLink(selling, base)).toBe("https://sub.example.com/AbCd1234/shop");
  });
  it("is none while the sales are off, not on the site, closed to newcomers or not loaded, or the links have no address", () => {
    expect(shopLink(undefined, base)).toBeFalsy();
    expect(shopLink({ ...selling, enabled: false }, base)).toBeFalsy();
    expect(shopLink({ ...selling, website: false }, base)).toBeFalsy();
    expect(shopLink({ ...selling, allow_new: false }, base)).toBeFalsy();
    expect(shopLink(selling, "")).toBeFalsy();
  });
  it("is none for an address that is no http(s) link", () => {
    expect(shopLink(selling, "javascript:alert(1)//")).toBeUndefined();
  });
});
