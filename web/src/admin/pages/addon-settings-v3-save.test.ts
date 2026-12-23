import { describe, expect, it } from "vitest";
import { t } from "../../i18n";
import type { AddonSettings } from "./addon-settings-v3-model";
import { saveOf } from "./addon-settings-v3-save";

const secretTo = (host: string): AddonSettings["secrets"] => ({ token: { title: { en: "Key" }, description: {}, hosts: [host], host_fields: [], addon_reads: false, for_update: false, state: "unset" } });
const opened: AddonSettings = { form: { properties: { days: { type: "integer" } } }, values: {}, secrets: secretTo("api.acme.dev"), rev: 3, builds: "0a", verified: "ok", problems: [] };
const filled = { base: opened, draft: { days: "9" }, entered: { token: "sk-1" } };
const attempt = { hosts: [{ field: "a", host: "crm.acme.dev" }, { field: "b", host: "crm.acme.dev" }], force: true };

describe("a save of the settings", () => {
  it("sends what the admin entered with the builds it is for", () => {
    expect(saveOf(opened, filled, attempt, { password: "pw", totp: "" })).toEqual({
      body: { values: { days: 9 }, rev: 3, builds: "0a", secrets: { token: "sk-1" }, approve_hosts: ["crm.acme.dev"], force: true, password: "pw", totp: undefined },
    });
    // A build whose form says the same is one it was filled in for.
    expect(saveOf({ ...opened, builds: "0b" }, filled, attempt)).toMatchObject({ body: { builds: "0b" } });
  });

  it.each<[string, Partial<AddonSettings>]>([
    ["a secret goes to another host", { secrets: secretTo("other.example") }],
    ["another save was made", { rev: 4 }],
    ["the fields are others", { form: { properties: {} } }],
  ])("is none once %s, forced and approved or not", (_, change) => {
    expect(saveOf({ ...opened, ...change }, filled, attempt)).toBeUndefined();
    expect(saveOf({ ...opened, ...change }, filled, { hosts: [], force: false })).toBeUndefined();
  });

  it("is none of wrong values", () => {
    expect(saveOf(opened, { ...filled, draft: { days: "x" } }, attempt)).toEqual({ errors: { days: t("errors.api.setting_type") } });
  });

  it("leaves out a required field of a partial form alone, not one of an object in it", () => {
    const shop: AddonSettings["form"] = {
      properties: { shop_id: { type: "string" }, receipt: { type: "object", properties: { vat: { type: "string" }, inn: { type: "string" } }, required: ["inn"] } },
      required: ["shop_id"],
    };
    const base = { ...opened, form: shop };
    const keyAlone = { base, draft: { shop_id: "", receipt: { vat: "", inn: "" } }, entered: { token: "sk-1" } };
    const required = t("errors.api.setting_required");
    expect(saveOf(base, { ...keyAlone, partial: true }, attempt)).toMatchObject({ body: { values: {}, secrets: { token: "sk-1" } } });
    expect(saveOf(base, keyAlone, attempt)).toEqual({ errors: { shop_id: required } });
    expect(saveOf(base, { ...keyAlone, draft: { shop_id: "", receipt: { vat: "1", inn: "" } }, partial: true }, attempt)).toEqual({ errors: { "receipt.inn": required } });
  });
});
