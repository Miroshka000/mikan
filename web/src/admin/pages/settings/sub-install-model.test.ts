import { describe, expect, it } from "vitest";
import { installCheck } from "./sub-install-model";

const settings = { sub_base_url: "https://panel.example.com/AbCd1234/", sub_install_command: "sudo bash install.sh --sub" };
// A subscription's token: 24 letters and digits.
const token = "A1b2C3d4E5f6G7h8I9j0K1l2";
const sample = `https://panel.example.com/AbCd1234/${token}`;

describe("the domain typed", () => {
  it("is kept as the panel keeps it: lowercase, without the spaces around it", () => {
    expect(installCheck(settings, "  Sub.Example.COM ", "")).toMatchObject({ domain: "sub.example.com", validDomain: true });
  });
  it("is a DNS name with a letter in its last label", () => {
    for (const name of ["sub.example.com", "1.example.com", "sub-1.example.com", "a.b.example.xn--p1ai"]) expect(installCheck(settings, name, "").validDomain).toBe(true);
    for (const name of ["", "example", "sub.example.123", "203.0.113.5", "-sub.example.com", "sub-.example.com", "sub..example.com", "sub.example.com.", "sub_1.example.com", `${"a".repeat(64)}.com`]) {
      expect(installCheck(settings, name, "").validDomain).toBe(false);
    }
  });
  it("is of 253 characters at most", () => {
    const labels = `${"a".repeat(63)}.`.repeat(3);
    expect(installCheck(settings, `${labels}${"a".repeat(57)}.com`, "").validDomain).toBe(true);
    expect(installCheck(settings, `${labels}${"a".repeat(58)}.com`, "").validDomain).toBe(false);
  });
});

describe("the command for the domain's server", () => {
  it("is the panel's with the domain, once the domain is a DNS name", () => {
    expect(installCheck(settings, "Sub.Example.com", "").command).toBe("sudo bash install.sh --sub --domain sub.example.com");
    expect(installCheck(settings, "sub", "").command).toBe("");
  });
  it("is none while the panel gives none, or its links have no path", () => {
    expect(installCheck({ ...settings, sub_install_command: undefined }, "sub.example.com", "").command).toBe("");
    expect(installCheck({ ...settings, sub_install_command: "" }, "sub.example.com", "").command).toBe("");
    expect(installCheck({ ...settings, sub_base_url: "https://panel.example.com/" }, "sub.example.com", "")).toMatchObject({ path: undefined, command: "" });
  });
  it("takes the links' path only from an https address without a login", () => {
    const path = (base: string) => installCheck({ ...settings, sub_base_url: base }, "", "").path;
    expect(path("https://panel.example.com/AbCd1234/")).toBe("AbCd1234");
    expect(path("https://panel.example.com:8443/Ab_Cd-1234/")).toBe("Ab_Cd-1234");
    expect(path(`https://panel.example.com/${"a".repeat(64)}/`)).toBe("a".repeat(64));
    expect(path("http://panel.example.com/AbCd1234/")).toBeUndefined();
    expect(path("https://user:secret@panel.example.com/AbCd1234/")).toBeUndefined();
    expect(path("https://user@panel.example.com/AbCd1234/")).toBeUndefined();
    expect(path("https://:secret@panel.example.com/AbCd1234/")).toBeUndefined();
    expect(path("https://panel.example.com/AbCd123/")).toBeUndefined();
    expect(path(`https://panel.example.com/${"a".repeat(65)}/`)).toBeUndefined();
    expect(path("https://panel.example.com/AbCd1234")).toBeUndefined();
    expect(path("https://panel.example.com/sub/AbCd1234/")).toBeUndefined();
    expect(path("")).toBeUndefined();
  });
});

describe("the link to try the domain with", () => {
  it("is the subscription link pasted on the domain: its path alone, the spaces around it gone", () => {
    expect(installCheck(settings, "Sub.Example.com", `  ${sample}  `).test).toBe(`https://sub.example.com/AbCd1234/${token}`);
    expect(installCheck(settings, "sub.example.com", `https://other.example.net:8443/AbCd1234/${token}?x=1#y`).test).toBe(`https://sub.example.com/AbCd1234/${token}`);
  });
  it("is none for another link, or before there is a command", () => {
    const test = (link: string, s: Parameters<typeof installCheck>[0] = settings, domain = "sub.example.com") => installCheck(s, domain, link).test;
    expect(test(sample)).not.toBe("");
    for (const link of [
      "",
      "not a link",
      `http://panel.example.com/AbCd1234/${token}`,
      `https://user:secret@panel.example.com/AbCd1234/${token}`,
      `https://panel.example.com/Other123/${token}`,
      `https://panel.example.com/AbCd1234/${token.slice(1)}`,
      `https://panel.example.com/AbCd1234/${token}a`,
      `https://panel.example.com/AbCd1234/${token.slice(1)}-`,
      `https://panel.example.com/AbCd1234/${token}/`,
      `https://panel.example.com/AbCd1234/${token}/x`,
    ]) {
      expect(test(link)).toBe("");
    }
    expect(test(sample, settings, "sub")).toBe("");
    expect(test(sample, { ...settings, sub_install_command: undefined })).toBe("");
  });
});
