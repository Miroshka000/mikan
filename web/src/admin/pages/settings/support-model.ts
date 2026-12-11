// The form that opens support access: what the admin fills in, when it can go and what it sends.
import type { Schemas } from "../../../api/client";
import type { SupportGrant } from "../../../api/support";

export type Level = SupportGrant["level"];
export type Hours = 2 | 6 | 24;

export type GrantForm = {
  hours: Hours;
  level: Level;
  /** The operator sees the subscribers' names, Telegram and links. */
  people: boolean;
  /** The extended mode's switch as it stands: it counts for a level above view alone (accessOf). */
  extendedOn: boolean;
  note: string;
  /** The servers the terminal is let in on: "panel" and "node:<id>". */
  targets: string[];
  password: string;
  /** The code of the admin's 2FA app. */
  code: string;
  /** The code the support bot gave for the ticket. */
  ticketCode: string;
  /** The admin's word that they give full access to the servers ticked. */
  understood: boolean;
};

/** The form as it opens, and as a grant made or a close leaves it. */
export const newGrant = (): GrantForm => ({ hours: 2, level: "view", people: false, extendedOn: false, note: "", targets: [], password: "", code: "", ticketCode: "", understood: false });

/** A code as the support bot gives it: eight letters and digits, typed with or without dashes. */
const normCode = (v: string) => v.replace(/[\s-]/g, "").toUpperCase();
const codeOK = (v: string) => /^[A-Z0-9]{8}$/.test(normCode(v));

/** What the form opens: a root shell, the extended mode, and whether that takes the admin's password. */
export function accessOf(f: Pick<GrantForm, "level" | "extendedOn">): { terminal: boolean; extended: boolean; reauth: boolean } {
  const terminal = f.level === "terminal";
  // The mode adds writes: a view access has none to add.
  const extended = f.extendedOn && f.level !== "view";
  // A root shell, and the admin's own operations, take the password.
  return { terminal, extended, reauth: terminal || extended };
}

/** Whether the form can go: the bot's code, a server and the admin's word for a terminal, the password (with the 2FA code where it is on) where it is taken. */
export function grantReady(f: GrantForm, totp: boolean): boolean {
  const { terminal, reauth } = accessOf(f);
  return codeOK(f.ticketCode) && (!terminal || (f.targets.length > 0 && f.understood)) && (!reauth || (!!f.password && (!totp || f.code.length === 6)));
}

/** What the form sends: the servers with a terminal alone, the password where it is taken, no empty note or 2FA code. */
export function grantBody(f: GrantForm): Schemas["CreateSupportGrantInputBody"] {
  const { terminal, extended, reauth } = accessOf(f);
  return {
    code: normCode(f.ticketCode),
    hours: f.hours,
    level: f.level,
    show_people: f.people,
    extended: extended || undefined,
    note: f.note.trim() || undefined,
    ...(terminal ? { terminal_targets: f.targets } : {}),
    ...(reauth ? { password: f.password, totp: f.code || undefined } : {}),
  };
}
