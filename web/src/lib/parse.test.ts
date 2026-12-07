import { describe, expect, it } from "vitest";
import { cleanCSS } from "../sub/page";
import { same } from "./draft";
import { splitList } from "./list";
import { isKopecks, isStars, parseDecimal, parseHundredths, typedPort } from "./validate";

describe("numbers as typed", () => {
  it("take a comma for the decimal point", () => {
    expect(parseDecimal("12,5")).toBe(12.5);
    expect(parseDecimal("12.5")).toBe(12.5);
    expect(parseHundredths("199,50")).toBe(19950);
    expect(parseHundredths("0.1")).toBe(10);
    expect(parseHundredths(" 1 500,5 ")).toBe(150050);
    expect(Number.isNaN(parseDecimal("abc"))).toBe(true);
  });
  it("are no sum when Number() would take them but a person did not mean one", () => {
    for (const text of ["", " ", "1e3", "0x64", "1,005", "-5", "+5", "12,5,0", "abc", "Infinity"]) expect(parseHundredths(text)).toBeNull();
  });
  it("bound the prices the server accepts", () => {
    expect(isStars(1)).toBe(true);
    expect(isStars(1.5)).toBe(false);
    expect(isStars(0)).toBe(false);
    expect(isKopecks(Number.NaN)).toBe(false);
    expect(isKopecks(null)).toBe(false);
    expect(isKopecks(100)).toBe(true);
  });
});

describe("splitList", () => {
  it("splits by lines and commas, trimmed, the empty left out", () => {
    expect(splitList(" a.com\n\nb.com, c.com ,\n")).toEqual(["a.com", "b.com", "c.com"]);
    expect(splitList("")).toEqual([]);
  });
});

describe("same", () => {
  it("compares by value", () => {
    expect(same({ a: [1, 2] }, { a: [1, 2] })).toBe(true);
    expect(same({ a: 1 }, { a: 2 })).toBe(false);
  });
});

describe("cleanCSS", () => {
  it("drops what the server drops: <, escapes, @import, other sites' urls", () => {
    expect(cleanCSS("a{}</style><script>")).toBe("a{}/style>script>");
    expect(cleanCSS("@im\\port url(x)")).toBe("url(x)");
    expect(cleanCSS("@IMPORT 'x';")).toBe("'x';");
    expect(cleanCSS("b{background:url( 'https://evil.example/a.png')}")).toBe("b{background:none}");
    expect(cleanCSS("b{background:url(//evil.example/a.png)}")).toBe("b{background:none}");
    expect(cleanCSS("b{background:url(/a.png)}")).toBe("b{background:url(/a.png)}");
  });
  it("keeps dropping until nothing is left to drop", () => {
    expect(cleanCSS("@imp@importort x")).toBe("x");
  });
});

describe("typedPort", () => {
  it("is a port of 1–65535 as typed, empty being the form's own", () => {
    expect(typedPort(" 8443 ", 0)).toBe(8443);
    expect(typedPort("", 0)).toBe(0);
    expect(typedPort("", 443)).toBe(443);
  });
  it("is none for what Number() takes but is no port", () => {
    for (const text of ["0", "1e3", "-1", "70000", "443.0", "0x1bb", "abc"]) expect(typedPort(text, 0)).toBeNull();
  });
});
