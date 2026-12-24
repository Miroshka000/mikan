import { describe, expect, it } from "vitest";
import { ApiError } from "../../api/client";
import { ADDON_ERRORS } from "../../gen/addons";
import { t } from "../../i18n";
import { localized } from "../../lib/localized";
import { chatFacts, chatRefusalOf, lostText, mayGrant, openChats, readRef, readsOf, type Chat } from "./addon-chats-model";

const chat = (c: Partial<Chat> = {}): Chat => ({ id: -1001, type: "supergroup", title: "News", granted_at: "2026-12-01T00:00:00Z", ...c });
const refusal = (status: number, detail: string, location?: string, value?: unknown) => new ApiError(status, { detail, errors: location ? [{ location, message: detail, value }] : [] });

describe("a granted chat", () => {
  it("tells why the panel took it back, a reason of a later panel too", () => {
    expect(lostText(chat())).toBeUndefined();
    for (const reason of ["migrated", "bot_not_member", "bot_cannot_post", "closed_chat"] as const) expect(lostText(chat({ reason }))).toBe(t(`addonChats.reason.${reason}`));
    expect(lostText(chat({ reason: "of_tomorrow" as Chat["reason"] }))).toBe(t("addonChats.reason.other"));
    expect(lostText(chat({ revoked_at: "2026-12-02T00:00:00Z" }))).toBe(t("addonChats.reason.other"));
  });

  it("is shown by what Telegram says of it, no members among them where it did not", () => {
    expect(chatFacts(chat({ username: "news", thread_id: 5, members: 0 }))).toBe([t("addonChats.type.supergroup"), "@news", t("addonChats.topic", { n: 5 }), t("addonChats.members", { n: 0 })].join(" · "));
    expect(chatFacts(chat({ type: "channel" }))).toBe(t("addonChats.type.channel"));
  });

  it("may be picked in the settings while it is in force, once for all its topics", () => {
    expect(openChats([chat({ id: -1, title: "VPN", type: "channel", username: "vpn" }), chat({ id: -2, title: "VPN", type: "supergroup", username: undefined })]).map((c) => c.name)).toEqual([
      `VPN · ${t("addonChats.type.channel")} · @vpn · -1`,
      `VPN · ${t("addonChats.type.supergroup")} · -2`,
    ]);
    expect(openChats([chat({ thread_id: 5 }), chat({ thread_id: 7 }), chat({ id: -1002, title: "Gone", reason: "bot_not_member" }), chat({ id: -1003, title: "" })])).toEqual([
      { id: -1001, name: "News" },
      { id: -1003, name: "-1003" },
    ]);
  });
});

describe("the chat the admin names", () => {
  it.each([
    [" @news ", "", { ref: { chat: "@news" } }],
    ["-1001", " 12 ", { ref: { chat: "-1001", thread_id: 12 } }],
    ["-1001", "0", { error: t("addonChats.threadWrong") }],
    ["-1001", "1.5", { error: t("addonChats.threadWrong") }],
  ])("%s with the topic %j", (typed, topic, want) => {
    expect(readRef(typed, topic)).toEqual(want);
  });
});

describe("what the addon could send to the chat", () => {
  it("is the panel's lines as they are", () => {
    const line = { ru: "Клиенты", en: "Clients" };
    expect(readsOf({ reads: [line], danger: "crit" })).toEqual({ lines: [localized(line, "")] });
  });

  it("is nothing, or unknown where the panel calls such permissions critical", () => {
    expect(readsOf({ reads: [], danger: "low" }).none).toBe(t("addonChats.readsNothing"));
    expect(readsOf({ reads: [], danger: "crit" }).none).toBe(t("addonChats.readsUnknown"));
  });
});

describe("a refusal", () => {
  it("of a chat that is not the admin's names the reason at its field", () => {
    const { not_admin: reason } = ADDON_ERRORS.chat_not_owned.values;
    expect(chatRefusalOf(refusal(400, "chat_not_owned", "reason", "not_admin"))).toEqual({ reauth: {}, chat: localized(reason, "") });
    expect(chatRefusalOf(refusal(400, "chat_not_owned", "reason", "of_tomorrow")).chat).toBe(t("errors.api.chat_not_owned"));
  });

  it("stands at the field it is of", () => {
    expect(chatRefusalOf(refusal(422, "chat_no_topics", "body.thread_id"))).toMatchObject({ thread: t("errors.api.chat_no_topics"), text: undefined });
    expect(chatRefusalOf(refusal(422, "wrong_password", "body.password")).reauth.password).toBeTruthy();
  });

  it("of the grant as a whole is told in words, and a stale check apart", () => {
    expect(chatRefusalOf(refusal(409, "bot_off"))).toMatchObject({ text: t("errors.api.bot_off"), changed: false });
    expect(chatRefusalOf(refusal(409, "permissions_changed"))).toMatchObject({ changed: true });
  });
});

it("a chat with critical permissions is granted with the password alone", () => {
  expect(mayGrant({ requires_reauth: true }, { password: "", totp: "" })).toBe(false);
  expect(mayGrant({ requires_reauth: true }, { password: "x", totp: "" })).toBe(true);
  expect(mayGrant({ requires_reauth: false }, { password: "", totp: "" })).toBe(true);
});
