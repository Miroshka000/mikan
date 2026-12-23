import { MutationObserver, QueryClient } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { api, ApiError, type Schemas } from "../../api/client";
import { qk, savingAddonSettings, switchingPaymentMethod, type PaymentMethod } from "../../api/hooks";
import { t } from "../../i18n";
import { secretsToSend, withSecret } from "./addon-secrets-v3-model";
import type { AddonSettings } from "./addon-settings-v3-model";
import type { CatalogV3 } from "./addons-catalog-v3-model";
import { adapterProviders, canSwitch, failureText, hasRemoved, missingOf, providerName, standingOf, switchRefusalOf } from "./payment-method-v3-model";

const IID = "yookassa";
const words = (text: string) => ({ ru: text, en: text });
const methodOf = (edit: Partial<PaymentMethod> = {}): PaymentMethod => ({
  iid: IID,
  name: words("YooKassa"),
  help: {},
  version: "3.0.0",
  state: "running",
  enabled: false,
  available: false,
  reason: "off",
  missing: [],
  webhook_url: "",
  currencies: ["RUB"],
  capabilities: [],
  checkout_hosts: ["yoomoney.ru"],
  ...edit,
});
const SETTINGS: AddonSettings = {
  form: { properties: { shop_id: { type: "string", title: words("Shop ID") } }, required: ["shop_id"] },
  values: {},
  secrets: { secret_key: { title: words("Secret key"), description: {}, hosts: [], host_fields: [], addon_reads: false, for_update: false, state: "set" } },
  rev: 4,
  builds: "current",
  verified: "ok",
  problems: [],
};
const refusal = (status: number, detail: string, errors: { location: string; message: string; value?: unknown }[] = []) => new ApiError(status, { detail, errors });

afterEach(() => vi.restoreAllMocks());

describe("whether a buyer sees the method", () => {
  it.each<[NonNullable<PaymentMethod["reason"]>, boolean, "warn" | "off", boolean]>([
    ["off", false, "off", true],
    ["not_polling", true, "warn", true], // on and silent: hidden, not working
    ["incomplete", false, "off", false],
    ["secrets_reenter", true, "warn", true], // one that is on may always be switched off
    ["suspended", false, "off", false],
    ["stopped", true, "warn", true],
    ["no_rubles", false, "off", false],
  ])("%s", (reason, enabled, tone, movable) => {
    const m = methodOf({ reason, enabled });
    expect(standingOf(m)).toEqual({ tone, text: t(enabled ? "paymentMethod.state.hidden" : "paymentMethod.state.off"), why: t(`paymentMethod.reason.${reason}`) });
    expect(canSwitch(m)).toBe(movable);
  });

  it("does when nothing is in the way", () => {
    expect(standingOf(methodOf({ enabled: true, available: true, reason: undefined })).tone).toBe("ok");
  });

  it("names what is not filled in as the form does", () => {
    const m = methodOf({ missing: ["shop_id", "secret_key", "constructor"] });
    expect(missingOf(m, SETTINGS)).toEqual(["Shop ID", "Secret key", "constructor"]);
    expect(missingOf(m, undefined)).toEqual(["shop_id", "secret_key", "constructor"]);
  });

  it("tells the last failure, by the host a buyer was not sent to, or by the adapter's own code", () => {
    const at = "2026-12-23T10:00:00Z";
    expect(failureText({ code: "checkout_host_denied", host: "evil.example", at })).toContain("evil.example");
    expect(failureText({ code: "yookassa_odd", at })).toBe("yookassa_odd");
  });
});

describe("a refused switch", () => {
  it.each<[string, ApiError, ReturnType<typeof switchRefusalOf>]>([
    [
      "422 at the places of the form",
      refusal(422, "", [
        { location: "body.values.shop_id", message: "setting_required" },
        { location: "body.secrets.secret_key", message: "addon_problem", value: { message: words("Wrong key") } },
        { location: "body.enabled", message: "payment_no_rubles" },
      ]),
      { lines: [`Shop ID: ${t("errors.api.setting_required")}`, "Secret key: Wrong key", t("errors.api.payment_no_rubles")], said: "" },
    ],
    ["409", refusal(409, "settings_changed"), { lines: [], said: t("paymentMethod.changed") }],
    ["503", refusal(503, "addon_unavailable"), { lines: [], said: t("errors.api.addon_unavailable") }],
  ])("says why: %s", (_, e, said) => expect(switchRefusalOf(e, SETTINGS)).toEqual(said));

  const cached = () => {
    const qc = new QueryClient();
    qc.setQueryData(qk.paymentMethods, { items: [methodOf(), methodOf({ iid: "tribute" })] });
    const states = () => qc.getQueryData<Schemas["PaymentMethodsOutputBody"]>(qk.paymentMethods)?.items.map((m) => m.enabled);
    return { qc, states };
  };

  it("leaves the method as it was, and asks for it anew", async () => {
    const { qc, states } = cached();
    vi.spyOn(api, "PATCH").mockRejectedValue(refusal(503, "addon_unavailable"));
    await expect(new MutationObserver(qc, switchingPaymentMethod(qc, IID)).mutate({ enabled: true, rev: 4 })).rejects.toThrow();
    expect(states()).toEqual([false, false]);
    expect(qc.getQueryState(qk.paymentMethods)?.isInvalidated).toBe(true);
  });

  it("is not one the panel took: that method alone is on", async () => {
    const { qc, states } = cached();
    vi.spyOn(api, "PATCH").mockResolvedValue({ data: methodOf({ enabled: true, available: true, reason: undefined }), response: new Response() });
    await new MutationObserver(qc, switchingPaymentMethod(qc, IID)).mutate({ enabled: true, rev: 4 });
    expect(states()).toEqual([true, false]);
  });
});

describe("a save of the keys", () => {
  it("sends no untouched secret, and leaves the value of one nowhere among the methods", async () => {
    const qc = new QueryClient();
    qc.setQueryData(qk.paymentMethods, { items: [methodOf()] });
    const put = vi.spyOn(api, "PUT").mockResolvedValue({ data: { rev: 5, verified: "ok", problems: [], saved_at: "2026-12-23T10:00:00Z" }, response: new Response() });
    const save = (secrets: ReturnType<typeof secretsToSend>) => new MutationObserver(qc, savingAddonSettings(qc, IID)).mutate({ values: { shop_id: "1" }, rev: 4, secrets, approve_hosts: [], force: false });
    await save(secretsToSend({}));
    expect(JSON.stringify(put.mock.calls[0])).not.toContain("secret_key");
    await save(secretsToSend(withSecret({}, "secret_key", "live_x")));
    expect(JSON.stringify(qc.getQueryData(qk.paymentMethods))).not.toContain("live_x");
    expect(qc.getQueryState(qk.paymentMethods)?.isInvalidated).toBe(true);
  });
});

describe("the methods in the history", () => {
  const v1 = { installed: [{ id: "cryptobot", name: words("CryptoBot v1") }, { id: IID, name: words("YooKassa v1") }], catalog: [{ id: "platega", name: words("Platega") }] } as unknown as Schemas["AddonsView"];
  const catalog = { addons: [{ kind: "registry", ref: "getmikan/tribute", name: words("Not it") }, { kind: "catalog", ref: "getmikan/tribute", name: words("Tribute") }] } as unknown as CatalogV3;
  const names = { methods: [methodOf()], v1, catalog };

  it.each([
    ["stars", t("payments.providers.stars")],
    ["addon:yookassa", "YooKassa"], // of v3, though v1 has one too
    ["addon:cryptobot", "CryptoBot v1"],
    ["addon:platega", "Platega"], // removed from v1
    ["addon:tribute", "Tribute"], // removed from v3
    ["addon:gone", "gone"],
  ])("%s is %s", (provider, name) => expect(providerName(provider, names)).toBe(name));

  it("are of both lists, each once", () => {
    expect(adapterProviders(names)).toEqual(["addon:yookassa", "addon:cryptobot"]);
    expect(hasRemoved(["stars", "addon:yookassa"], names)).toBe(false);
    expect(hasRemoved(["addon:tribute"], names)).toBe(true);
  });
});
