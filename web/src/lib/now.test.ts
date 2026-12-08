import { afterEach, describe, expect, it } from "vitest";
import { isLive, type SupportGrant } from "../api/support";
import { noteServerDate, serverNow } from "./now";

const HOUR = 3_600_000;
/** The Date header of an answer the server sent at `ms` (whole seconds, as HTTP has them). */
const header = (ms: number) => new Date(ms).toUTCString();
/** This device's clock `by` ms ahead of the server's: the answer comes at server time + by. */
function deviceAhead(by: number) {
  const server = Math.floor(Date.now() / 1000) * 1000;
  noteServerDate(header(server), server + by);
}

// The clock is the module's: each test starts from a device in time with the server.
afterEach(() => deviceAhead(0));

describe("the server's clock", () => {
  it("is this device's own while nothing said otherwise", () => {
    expect(Math.abs(serverNow() - Date.now())).toBeLessThan(2_000);
  });

  it("takes the Date of an answer when the device's clock is off", () => {
    deviceAhead(3 * HOUR);
    expect(Math.round((Date.now() - serverNow()) / HOUR)).toBe(3);
  });

  it("leaves the noise of whole seconds and a late answer alone", () => {
    deviceAhead(3 * HOUR);
    const before = serverNow() - Date.now();
    deviceAhead(3 * HOUR + 1_500);
    expect(Math.abs(serverNow() - Date.now() - before)).toBeLessThan(100);
  });

  it("does not move on an answer without a Date", () => {
    deviceAhead(3 * HOUR);
    const before = serverNow() - Date.now();
    noteServerDate(null);
    noteServerDate("not a date");
    expect(Math.abs(serverNow() - Date.now() - before)).toBeLessThan(100);
  });
});

describe("a support access", () => {
  const grant = (endsIn: number): SupportGrant => ({
    id: 1,
    level: "view",
    show_people: false,
    extended: false,
    terminal_targets: [],
    note: "",
    status: "active",
    created_at: new Date(serverNow()).toISOString(),
    expires_at: new Date(serverNow() + endsIn).toISOString(),
    entered_at: null,
    last_used_at: null,
    last_ip: "",
    revoked_at: null,
  });

  it("is live for its time on the server's clock, the device's three hours ahead", () => {
    deviceAhead(3 * HOUR);
    expect(isLive(grant(2 * HOUR))).toBe(true);
    expect(isLive(grant(-60_000))).toBe(false);
  });

  it("is not live once the server ended it", () => {
    expect(isLive({ ...grant(2 * HOUR), status: "revoked" })).toBe(false);
    expect(isLive({ ...grant(2 * HOUR), status: "expired" })).toBe(false);
  });
});
