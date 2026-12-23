import { expect, it } from "vitest";
import { ApiError } from "../../api/client";
import { t } from "../../i18n";
import { afterHolder, holderName, offerRefusal, takeRefusalOf, takeText } from "./addon-holder-model";

const old = { iid: "helper", ref: "acme/helper", name: { ru: "Помощник", en: "Помощник" } };

it("the question names who loses the bot; an addon of protocol v2 by its id", () => {
  expect(takeText("Бот", old)).toBe(t("botHolder.takeFrom", { name: "Бот", holder: "Помощник" }));
  expect(takeText("Бот", undefined)).toBe(t("botHolder.takeFree", { name: "Бот" }));
  expect(holderName({ iid: "telegram", name: {} })).toBe("telegram");
});

it("the official addon takes the bot from any other, and nobody takes it from the official one", () => {
  expect(afterHolder(old, true)).toBe(t("botHolder.officialReturns"));
  expect(afterHolder(old, false)).toBe(t("botHolder.officialGone"));
  expect(afterHolder({ iid: "telegram", ref: "getmikan/telegram", name: {} }, true)).toBe(t("botHolder.nobodyAfter"));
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
