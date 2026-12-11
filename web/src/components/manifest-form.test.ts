import { describe, expect, it } from "vitest";
import type { Schemas } from "../api/client";
import { t } from "../i18n";
import { textProps } from "./manifest-form";

type ManifestField = Schemas["AddonField"];

const field = (edit: Partial<ManifestField> = {}): ManifestField => ({ key: "token", type: "string", label: { ru: "Токен" }, required: false, secret: false, set: false, ...edit });
const propsOf = (f: ManifestField, edit: { error?: string; disabled?: boolean } = {}) => textProps({ id: "addon-1-token", f, text: "abc", ...edit });

describe("the props of a typed text's control", () => {
  it("carry the id, the typed text and whether the form is busy", () => {
    expect(propsOf(field(), { disabled: true })).toEqual({ id: "addon-1-token", value: "abc", disabled: true, "aria-invalid": false, "aria-required": undefined, placeholder: "" });
    expect(propsOf(field()).disabled).toBeUndefined();
  });

  it("mark the field wrong for an error, not for an empty one", () => {
    expect(propsOf(field(), { error: "Плохо" })["aria-invalid"]).toBe(true);
    expect(propsOf(field(), { error: "" })["aria-invalid"]).toBe(false);
  });

  it("mark a required field only", () => {
    expect(propsOf(field({ required: true }))["aria-required"]).toBe(true);
    expect(propsOf(field({ required: false }))["aria-required"]).toBeUndefined();
  });

  it("show the addon's default as the placeholder", () => {
    expect(propsOf(field({ default: "https://pay.test" })).placeholder).toBe("https://pay.test");
    expect(propsOf(field({ default: 0 })).placeholder).toBe("0");
    expect(propsOf(field({ default: null })).placeholder).toBe("");
    expect(propsOf(field()).placeholder).toBe("");
  });

  it("note a saved secret instead, and never show a secret's default", () => {
    expect(propsOf(field({ secret: true, set: true, default: "x" })).placeholder).toBe(t("payments.keySaved"));
    expect(propsOf(field({ secret: true, set: false, default: "x" })).placeholder).toBe("");
  });
});
