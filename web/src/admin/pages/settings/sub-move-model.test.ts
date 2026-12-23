import { describe, expect, it } from "vitest";
import { linksHost, movedLinks, typedMoveHost } from "./sub-move-model";

describe("typedMoveHost", () => {
  it("keeps the address as the panel saves it", () => {
    expect(typedMoveHost("  New.Example.NET ")).toBe("new.example.net");
    expect(typedMoveHost("https://new.example.net/")).toBe("new.example.net");
    expect(typedMoveHost("HTTPS://new.example.net:8443")).toBe("new.example.net:8443");
    expect(typedMoveHost("")).toBe("");
  });
  it("leaves a path for the panel to refuse", () => {
    expect(typedMoveHost("https://new.example.net/s3cr3t")).toBe("new.example.net/s3cr3t");
  });
});

describe("linksHost", () => {
  it("is the host of the links, with their port unless it is 443", () => {
    expect(linksHost("https://sub.example.com/s3cr3t/")).toBe("sub.example.com");
    expect(linksHost("https://sub.example.com:8443/s3cr3t/")).toBe("sub.example.com:8443");
    expect(linksHost("https://203.0.113.10:2053/s3cr3t/")).toBe("203.0.113.10:2053");
  });
  it("is none without an address", () => {
    expect(linksHost("")).toBe("");
    expect(linksHost("not a link")).toBe("");
  });
});

describe("movedLinks", () => {
  const base = "https://sub.example.com:8443/s3cr3t/";
  it("takes the links' port unless the address names one", () => {
    expect(movedLinks(base, "new.example.net")).toBe("https://new.example.net:8443/…");
    expect(movedLinks(base, "new.example.net:2053")).toBe("https://new.example.net:2053/…");
    expect(movedLinks(base, "new.example.net:443")).toBe("https://new.example.net/…");
    expect(movedLinks("https://sub.example.com/s3cr3t/", "https://New.example.net/")).toBe("https://new.example.net/…");
  });
  it("puts an IPv6 address in brackets", () => {
    expect(movedLinks(base, "2606:4700::6810:84e5")).toBe("https://[2606:4700::6810:84e5]:8443/…");
    expect(movedLinks(base, "[2606:4700::6810:84e5]:443")).toBe("https://[2606:4700::6810:84e5]/…");
  });
  it("is none with nothing typed or without the links' address", () => {
    expect(movedLinks(base, " ")).toBe("");
    expect(movedLinks("", "new.example.net")).toBe("");
  });
});
