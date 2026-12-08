import { describe, expect, it } from "vitest";
import { t } from "../../../i18n";
import { presetErrorText } from "./preset-errors";

describe("why a change of a preset failed, in words", () => {
  it("is the API's text of the code, with what the code names", () => {
    expect(presetErrorText("bad_front_page")).toBe(t("errors.api.bad_front_page"));
    expect(presetErrorText("port_in_use: VLESS Reality")).toBe(t("errors.api.port_in_use", { value: "VLESS Reality" }));
    expect(presetErrorText("bad_dest (dest): no port")).toBe(t("errors.api.bad_dest"));
  });

  it("names what of mikan's holds the port, and never shows a placeholder", () => {
    expect(presetErrorText("port_in_use: sni_router")).toBe(t("errors.api.port_sni_router"));
    expect(presetErrorText("port_in_use")).not.toContain("{value}");
  });

  it("is the preset's own text of a code the API has none for, and the code itself past that", () => {
    expect(presetErrorText("port_443_busy")).toBe(t("settings.presets.change.port_443_busy"));
    expect(presetErrorText("something new")).toBe("something new");
  });
});
