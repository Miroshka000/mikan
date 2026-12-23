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
});
