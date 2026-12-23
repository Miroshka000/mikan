import { expect, it } from "vitest";
import { ApiError } from "../../api/client";
import { t } from "../../i18n";
import { afterHolder, haltText, holderName, nowText, offerRefusal, takeRefusalOf, takeText, type HolderOffer } from "./addon-holder-model";

const old = { iid: "helper", ref: "acme/helper", name: { ru: "Помощник", en: "Помощник" } };

it("the question names who loses the bot; an addon of protocol v2 by its id", () => {
  expect(takeText("Бот", old)).toBe(t("botHolder.takeFrom", { name: "Бот", holder: "Помощник (acme/helper)" }));
  expect(takeText("Бот", undefined)).toBe(t("botHolder.takeFree", { name: "Бот" }));
  expect(holderName({ iid: "telegram", name: {} })).toBe("telegram");
});

it("a holder that does not run keeps the bot, and nobody answers", () => {
  expect(nowText(undefined)).toBe(t("botHolder.nobody"));
  expect(nowText({ ...old, state: "running" })).toBe(t("botHolder.now", { holder: "Помощник (acme/helper)" }));
  expect(nowText({ ...old, state: "suspended" })).toBe(t("botHolder.nowSilent", { holder: "Помощник (acme/helper)" }));
});

const official: HolderOffer = { iid: "telegram", ref: "getmikan/telegram", name: {}, gives: [] };

it("the official addon takes the bot from any other if it can, and nobody takes it from the official one", () => {
  expect(afterHolder(old, { official_returns: true, offers: [official] })).toBe(t("botHolder.officialReturns"));
  expect(afterHolder(old, { official_returns: false, offers: [] })).toBe(t("botHolder.officialGone"));
  expect(afterHolder(old, { official_returns: false, offers: [{ ...official, refused: "addon_state" }] })).toBe(t("botHolder.officialStopped"));
  expect(afterHolder(old, { official_returns: false, offers: [official] })).toBe(t("botHolder.officialWaits"));
  expect(afterHolder(official, { official_returns: true, offers: [] })).toBe(t("botHolder.nobodyAfter"));
  expect(afterHolder({ iid: "telegram", name: {} }, { official_returns: true, offers: [] })).toBe(t("botHolder.nobodyAfter"));
});

it("a stop of the holder tells of its permissions unless the official addon surely does not return", () => {
  expect(haltText("stop", true)).toBe(t("botHolder.halt.stop.official"));
  expect(haltText("stop", undefined)).toBe(t("botHolder.halt.stop.official"));
  expect(haltText("remove", false)).toBe(t("botHolder.halt.remove.nobody"));
});

it("a refused offer has words of its own, the panel's or its code", () => {
  expect(offerRefusal("addon_state")).toBe(t("botHolder.refused.addon_state"));
  expect(offerRefusal("update_waiting")).toBe(t("errors.api.update_waiting"));
  expect(offerRefusal("of_tomorrow")).toBe("of_tomorrow");
});

it("a wrong password leaves the question, a stale one ends it", () => {
  const wrong = takeRefusalOf(new ApiError(422, { detail: "validation", errors: [{ location: "body.password", message: "wrong_password" }] }));
  expect(wrong).toMatchObject({ changed: false, reauth: { password: expect.any(String) as string } });
  expect(wrong.text).toBeUndefined();
  expect(takeRefusalOf(new ApiError(409, { detail: "permissions_changed" }))).toMatchObject({ changed: true, text: t("errors.api.permissions_changed") });
});
