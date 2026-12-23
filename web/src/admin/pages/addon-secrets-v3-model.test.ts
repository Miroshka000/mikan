import { MutationObserver, QueryClient } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { api, ApiError, type Schemas } from "../../api/client";
import { qk, savingAddonSettings } from "../../api/hooks";
import { t } from "../../i18n";
import { declaredSecrets, enteredOf, pastedLines, secretHints, secretsToSend, stateOf, withSecret, type SecretField } from "./addon-secrets-v3-model";
import { errorOf, errorsAfter, looseOf, refusalOf, secretPath, type AddonSettings } from "./addon-settings-v3-model";

const IID = "0b7c1a52";
const SET_AT = "2026-12-20T10:00:00Z";
const secret = (edit: Partial<SecretField> = {}): SecretField => ({ title: { en: "Key" }, description: {}, hosts: [], host_fields: [], addon_reads: false, for_update: false, state: "unset", ...edit });
const viewOf = (secrets: Record<string, SecretField>, edit: Partial<AddonSettings> = {}): AddonSettings => ({ form: null, values: {}, secrets, rev: 1, builds: "", verified: "ok", problems: [], ...edit });

afterEach(() => vi.restoreAllMocks());

describe("what a save sends of the secrets", () => {
  it("is what the admin touched: a new value, or null for one he cleared", () => {
    expect(secretsToSend({})).toBeUndefined();
    const entered = withSecret(withSecret({}, "token", "sk-1"), "hook", null);
    expect(secretsToSend(entered)).toEqual({ token: "sk-1", hook: null });
    expect(secretsToSend(withSecret(entered, "token", ""))).toEqual({ hook: null }); // emptied again: untouched
  });

  it("takes a name every object has", () => {
    expect(enteredOf({}, "constructor")).toBeUndefined();
    expect(enteredOf(withSecret({}, "constructor", "x"), "constructor")).toBe("x");
  });

  it("keeps the lines of a pasted key", () => {
    expect(pastedLines("-----BEGIN-----\r\nabc\r\n-----END-----\r\n")).toBe("-----BEGIN-----\nabc\n-----END-----");
    expect(pastedLines("one-line-token\n")).toBeUndefined();
  });
});

describe("a secret in the form", () => {
  it.each<[string, SecretField, string | null | undefined, ReturnType<typeof stateOf>["tone"], string]>([
    ["not set", secret(), undefined, "off", t("addonSettings.secrets.unset")],
    ["set, when is not known", secret({ state: "set" }), undefined, "ok", t("addonSettings.secrets.set")],
    ["not to be decrypted", secret({ state: "reenter", set_at: SET_AT }), undefined, "warn", t("addonSettings.secrets.reenter")],
    ["entered", secret({ state: "set" }), "x", "warn", t("addonSettings.secrets.willSet")],
    ["cleared", secret({ state: "set" }), null, "warn", t("addonSettings.secrets.willClear")],
  ])("%s", (_, field, entered, tone, text) => expect(stateOf(field, entered)).toEqual({ tone, text }));

  it("says where it goes, who reads it and what it is for", () => {
    const form = { properties: { crm: { type: "string", title: { en: "CRM", ru: "CRM" } } } };
    const field = secret({ hosts: ["api.acme.dev"], host_fields: ["crm", "gone"], addon_reads: true, for_update: true });
    expect(secretHints(viewOf({ token: field }, { form }), field)).toEqual([
      t("addonSettings.secrets.hosts", { hosts: "api.acme.dev" }),
      t("addonSettings.secrets.hostFields", { fields: "CRM, gone" }),
      t("addonSettings.secrets.addonReads"),
      t("addonSettings.secrets.forUpdate"),
    ]);
  });

  it("is another one once it goes to another host, not once it is set", () => {
    const of = (edit: Partial<SecretField>) => declaredSecrets(viewOf({ token: secret(edit) }));
    expect(of({ state: "set", set_at: SET_AT })).toEqual(of({}));
    expect(of({ hosts: ["evil.example"] })).not.toEqual(of({}));
  });
});

describe("a refusal of a secret", () => {
  const refused = (location: string) => refusalOf(new ApiError(422, { errors: [{ location, message: "setting_too_short" }] })).errors;
  const text = t("errors.api.setting_too_short");

  it("stands at its field and not at a field of the form of the same name", () => {
    const errors = refused("body.secrets.token");
    expect(errorOf(errors, secretPath("token"))).toBe(text);
    expect(errorOf(errors, "token")).toBeUndefined();
    expect(looseOf({}, ["token"], {}, errors)).toEqual([]);
    expect(errorsAfter(errors, secretPath("token"))).toEqual({});
  });

  it("is said over the form when it is of none of its secrets", () => {
    expect(looseOf({}, ["token"], {}, refused("body.secrets.gone"))).toEqual([text]);
    expect(looseOf({}, ["token"], {}, refused("body.secrets"))).toEqual([text]);
  });
});

describe("a save with a secret", () => {
  const body: Schemas["AddonSettingsSaveInputBody"] = { values: {}, rev: 1, secrets: { token: "sk-entered", hook: null } };
  const saved: Schemas["AddonSavedSettings"] = { rev: 2, verified: "ok", problems: [], saved_at: SET_AT };

  /** The form's save: its answer, and what the caches of the page hold after it. */
  async function save(answer: object, status: number) {
    const qc = new QueryClient();
    qc.setQueryData(qk.addonSettings(IID), viewOf({ token: secret(), hook: secret({ state: "set", set_at: SET_AT }), other: secret() }));
    const response = new Response(null, { status });
    const put = vi.spyOn(api, "PUT").mockResolvedValue((status === 200 ? { data: answer, response } : { error: answer, response }) as never);
    const observer = new MutationObserver(qc, savingAddonSettings(qc, IID));
    const stop = observer.subscribe(() => undefined);
    await observer.mutate(body, { onSettled: observer.reset }).catch(() => undefined);
    await new Promise((resolve) => setTimeout(resolve, 5));
    stop();
    return { put, qc, kept: qc.getMutationCache().getAll() };
  }

  it("goes once and leaves the page with its state alone", async () => {
    const { put, qc, kept } = await save(saved, 200);
    expect(put).toHaveBeenCalledTimes(1);
    expect(kept).toEqual([]);
    const view = qc.getQueryData<AddonSettings>(qk.addonSettings(IID));
    expect(view?.secrets).toEqual({ token: secret({ state: "set", set_at: SET_AT }), hook: secret({ set_at: undefined }), other: secret() });
    expect(JSON.stringify(view)).not.toContain("sk-entered");
  });

  it("is forgotten by the cache when it is refused too", async () => {
    expect((await save({ detail: "secrets_unavailable" }, 503)).kept).toEqual([]);
  });
});
