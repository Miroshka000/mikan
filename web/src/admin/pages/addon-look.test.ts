import { describe, expect, it } from "vitest";
import { BRIDGE_THEME_TOKENS } from "../../gen/bridge";
import css from "../../styles/themes.css?raw";
import { lookOf, TOKEN_VARS } from "./addon-look";

describe("the look an addon's page gets", () => {
  it("is a colour of the panel's theme for every token of the bridge", () => {
    const light = css.slice(css.indexOf(":root, [data-tone=\"light\"] {"), css.indexOf("[data-tone=\"dark\"] {"));
    for (const token of BRIDGE_THEME_TOKENS) expect(light, token).toMatch(new RegExp(`\\s${TOKEN_VARS[token]}:`));
    expect(Object.keys(TOKEN_VARS).sort()).toEqual([...BRIDGE_THEME_TOKENS].sort());
  });

  it("is the scheme, the values as the browser has them, and the language", () => {
    const { lang, theme } = lookOf("dark", (name) => ` ${name}-value `);
    expect(lang).toBe("ru");
    expect(theme.scheme).toBe("dark");
    expect(theme.tokens.bg).toBe("--bg-value");
    expect(Object.keys(theme.tokens)).toEqual([...BRIDGE_THEME_TOKENS]);
    expect(lookOf(undefined, () => "").theme.scheme).toBe("light");
  });
});
