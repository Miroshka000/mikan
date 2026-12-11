import { describe, expect, it } from "vitest";
import { accessOf, grantBody, grantReady, newGrant, type GrantForm } from "./support-model";

/** A new form with the bot's code typed in, and `edit` made. */
const form = (edit: Partial<GrantForm> = {}): GrantForm => ({ ...newGrant(), ticketCode: "AB12CD34", ...edit });

/** A terminal on the panel's server, understood, with the password typed. */
const terminal = (edit: Partial<GrantForm> = {}) => form({ level: "terminal", targets: ["panel"], understood: true, password: "secret", ...edit });

describe("a new access form", () => {
  it("opens a view access for 2 hours with nothing typed or ticked", () => {
    expect(newGrant()).toStrictEqual({ hours: 2, level: "view", people: false, extendedOn: false, note: "", targets: [], password: "", code: "", ticketCode: "", understood: false });
  });
});

describe("what the form opens", () => {
  it("is a plain view access, its extended switch aside", () => {
    expect(accessOf({ level: "view", extendedOn: false })).toEqual({ terminal: false, extended: false, reauth: false });
    expect(accessOf({ level: "view", extendedOn: true })).toEqual({ terminal: false, extended: false, reauth: false });
  });

  it("is the extended mode above view while its switch is on, and that takes the password", () => {
    expect(accessOf({ level: "change", extendedOn: false })).toEqual({ terminal: false, extended: false, reauth: false });
    expect(accessOf({ level: "change", extendedOn: true })).toEqual({ terminal: false, extended: true, reauth: true });
  });

  it("is a root shell that takes the password, in the extended mode or not", () => {
    expect(accessOf({ level: "terminal", extendedOn: false })).toEqual({ terminal: true, extended: false, reauth: true });
    expect(accessOf({ level: "terminal", extendedOn: true })).toEqual({ terminal: true, extended: true, reauth: true });
  });
});

describe("whether the form can go", () => {
  it("takes the bot's code of eight letters and digits, with spaces and dashes, in either case", () => {
    expect(grantReady(form(), false)).toBe(true);
    expect(grantReady(form({ ticketCode: "ab12-cd34" }), false)).toBe(true);
    expect(grantReady(form({ ticketCode: " AB12 CD34 " }), false)).toBe(true);
    expect(grantReady(form({ ticketCode: "AB-12-CD-34" }), false)).toBe(true);
  });

  it("refuses any other code", () => {
    for (const ticketCode of ["", "AB12CD3", "AB12CD345", "AB1_CD34", "AB1.CD34", "АБ12CD34"]) expect(grantReady(form({ ticketCode }), false)).toBe(false);
  });

  it("takes a server and the admin's word for a terminal", () => {
    expect(grantReady(terminal(), false)).toBe(true);
    expect(grantReady(terminal({ targets: [] }), false)).toBe(false);
    expect(grantReady(terminal({ understood: false }), false)).toBe(false);
    expect(grantReady(terminal({ ticketCode: "AB12" }), false)).toBe(false);
  });

  it("takes the password for a terminal and for the extended mode, and the 2FA code of 6 where 2FA is on", () => {
    expect(grantReady(terminal({ password: "" }), false)).toBe(false);
    expect(grantReady(terminal({ code: "" }), true)).toBe(false);
    expect(grantReady(terminal({ code: "12345" }), true)).toBe(false);
    expect(grantReady(terminal({ code: "1234567" }), true)).toBe(false);
    expect(grantReady(terminal({ code: "123456" }), true)).toBe(true);
    expect(grantReady(form({ level: "change", extendedOn: true }), false)).toBe(false);
    expect(grantReady(form({ level: "change", extendedOn: true, password: "secret" }), false)).toBe(true);
    expect(grantReady(form({ level: "change", extendedOn: true, password: "secret" }), true)).toBe(false);
    expect(grantReady(form({ level: "change", extendedOn: true, password: "secret", code: "123456" }), true)).toBe(true);
  });

  it("takes no password where none is asked, 2FA or not", () => {
    expect(grantReady(form({ level: "change" }), true)).toBe(true);
    expect(grantReady(form({ level: "view", extendedOn: true }), true)).toBe(true);
  });
});

describe("what the form sends", () => {
  it("sends a view access with the code as the bot gave it, and no empty note", () => {
    expect(grantBody(form({ ticketCode: "ab12-cd 34", hours: 6, note: "  " }))).toStrictEqual({
      code: "AB12CD34",
      hours: 6,
      level: "view",
      show_people: false,
      extended: undefined,
      note: undefined,
    });
  });

  it("sends the note trimmed and the people shown", () => {
    expect(grantBody(form({ note: " ticket 42 ", people: true }))).toMatchObject({ note: "ticket 42", show_people: true });
  });

  it("sends the extended mode above view alone, with the password and the 2FA code", () => {
    expect(grantBody(form({ extendedOn: true, password: "secret" }))).toStrictEqual(grantBody(form()));
    expect(grantBody(form({ level: "change", extendedOn: true, password: "secret", code: "123456" }))).toStrictEqual({
      code: "AB12CD34",
      hours: 2,
      level: "change",
      show_people: false,
      extended: true,
      note: undefined,
      password: "secret",
      totp: "123456",
    });
  });

  it("sends a terminal's servers and the password, with no empty 2FA code", () => {
    const f = terminal({ targets: ["panel", "node:3"], hours: 24 });
    const body = grantBody(f);
    expect(body).toStrictEqual({
      code: "AB12CD34",
      hours: 24,
      level: "terminal",
      show_people: false,
      extended: undefined,
      note: undefined,
      terminal_targets: ["panel", "node:3"],
      password: "secret",
      totp: undefined,
    });
    expect(Object.keys(body)).toEqual(["code", "hours", "level", "show_people", "extended", "note", "terminal_targets", "password", "totp"]);
    expect(grantBody(terminal({ extendedOn: true })).extended).toBe(true);
  });

  it("sends no servers or password the level does not take", () => {
    const body = grantBody(form({ level: "change", targets: ["panel"], password: "secret", code: "123456", understood: true }));
    expect(body).not.toHaveProperty("terminal_targets");
    expect(body).not.toHaveProperty("password");
    expect(body).not.toHaveProperty("totp");
  });
});
