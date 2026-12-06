import { describe, expect, it } from "vitest";
import { notifyBox, reissueBody, reissueOutcome, reissueToast, telegramErrorKey } from "./reissue-model";

const linked = { telegram: { id: 5_000_001, name: "Anna", username: "anna" } };
const running = { enabled: true, running: true };

describe("notifyBox", () => {
  const read = (data?: { enabled: boolean; running: boolean }) => ({ data, isPending: false, isError: false });

  it("shows the box for a client with a Telegram once the bot is known to be on and running", () => {
    expect(notifyBox(linked, read(running))).toBe("shown");
  });

  it("holds its place while the bot's state is on its way, for a client with a Telegram only", () => {
    expect(notifyBox(linked, { isPending: true, isError: false })).toBe("pending");
    expect(notifyBox({}, { isPending: true, isError: false })).toBe("none");
  });

  it("offers nothing while the bot is off or not running", () => {
    expect(notifyBox(linked, read({ enabled: false, running: false }))).toBe("none");
    expect(notifyBox(linked, read({ enabled: true, running: false }))).toBe("none");
    expect(notifyBox(linked, read({ enabled: false, running: true }))).toBe("none");
  });

  it("offers nothing when the bot's state could not be read", () => {
    expect(notifyBox(linked, { isPending: false, isError: true })).toBe("none");
    expect(notifyBox(linked, read(undefined))).toBe("none");
    // A refetch that failed keeps the old data: it is not trusted either.
    expect(notifyBox(linked, { data: running, isPending: false, isError: true })).toBe("none");
  });

  it("offers nothing to a client without a Telegram", () => {
    expect(notifyBox({}, read(running))).toBe("none");
    expect(notifyBox({ telegram: undefined }, read(running))).toBe("none");
  });
});

describe("reissueBody", () => {
  it("asks to send the link when the box is shown and ticked", () => {
    expect(reissueBody(true, true)).toEqual({ notify_telegram: true });
  });

  it("asks for no message when the box is unticked or not shown", () => {
    expect(reissueBody(true, false)).toEqual({ notify_telegram: false });
    expect(reissueBody(false, true)).toEqual({ notify_telegram: false });
    expect(reissueBody(false, false)).toEqual({ notify_telegram: false });
  });
});

describe("reissueOutcome", () => {
  it("is a plain reissue when no message was asked for", () => {
    expect(reissueOutcome(false, {})).toBe("ok");
  });

  it("says the link was sent when the bot sent it", () => {
    expect(reissueOutcome(true, { telegram_notified: true })).toBe("ok_sent");
  });

  it("warns when the link was asked for and not sent", () => {
    expect(reissueOutcome(true, {})).toBe("warn_failed");
    expect(reissueOutcome(true, { telegram_error: "tg_blocked" })).toBe("warn_failed");
    expect(reissueOutcome(true, { telegram_notified: false, telegram_error: "tg_send_failed" })).toBe("warn_failed");
  });

  it("goes by what the server says it sent", () => {
    expect(reissueOutcome(false, { telegram_notified: true })).toBe("ok_sent");
  });
});

describe("reissueToast", () => {
  it("keeps the old words for a plain reissue", () => {
    expect(reissueToast(false, {})).toEqual({ warn: false, keys: ["userDrawer.reissued"] });
  });

  it("says the link went to Telegram", () => {
    expect(reissueToast(true, { telegram_notified: true })).toEqual({ warn: false, keys: ["userDrawer.reissuedSent"] });
  });

  it("warns that the link is the admin's to send, and says why when it knows", () => {
    expect(reissueToast(true, { telegram_error: "tg_blocked" })).toEqual({ warn: true, keys: ["userDrawer.reissuedNotSent", "userDrawer.telegramError.tg_blocked"] });
    expect(reissueToast(true, { telegram_error: "bot_off" })).toEqual({ warn: true, keys: ["userDrawer.reissuedNotSent", "userDrawer.telegramError.bot_off"] });
  });

  it("warns without a reason for no code or one it does not know", () => {
    expect(reissueToast(true, {})).toEqual({ warn: true, keys: ["userDrawer.reissuedNotSent"] });
    expect(reissueToast(true, { telegram_error: "tg_rate_limited" as never })).toEqual({ warn: true, keys: ["userDrawer.reissuedNotSent"] });
  });

  it("gives no reason when nothing was asked for", () => {
    expect(reissueToast(false, { telegram_error: "bot_off" })).toEqual({ warn: false, keys: ["userDrawer.reissued"] });
  });
});

describe("telegramErrorKey", () => {
  it("has words for every reason the server gives", () => {
    const keys = ["tg_not_linked", "bot_off", "tg_blocked", "tg_send_failed"].map(telegramErrorKey);
    expect(keys).toEqual(["userDrawer.telegramError.tg_not_linked", "userDrawer.telegramError.bot_off", "userDrawer.telegramError.tg_blocked", "userDrawer.telegramError.tg_send_failed"]);
  });

  it("has none for no code or a code it does not know", () => {
    expect(telegramErrorKey(undefined)).toBeUndefined();
    expect(telegramErrorKey("")).toBeUndefined();
    expect(telegramErrorKey("tg_rate_limited")).toBeUndefined();
  });

  it("does not read a code as a name of the object's own", () => {
    for (const code of ["constructor", "toString", "__proto__", "hasOwnProperty"]) expect(telegramErrorKey(code)).toBeUndefined();
  });
});
