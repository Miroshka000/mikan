// How the panel looks now, for an addon's page to look the same (theme of spec/addons/bridge.yaml).
// The page gets each colour by what it is for; which variable of styles/themes.css that is stays
// the panel's own business, so a theme may be redrawn without breaking a page.
import { BRIDGE_THEME_TOKENS, type BridgeEvents, type BridgeThemeToken } from "../../gen/bridge";
import { getLocale } from "../../i18n";

export const TOKEN_VARS: Readonly<Record<BridgeThemeToken, `--${string}`>> = {
  bg: "--bg",
  surface: "--surface-solid",
  surface_soft: "--ink-50",
  hover: "--hover",
  border: "--hairline",
  text: "--ink-900",
  text_soft: "--ink-700",
  text_muted: "--ink-500",
  accent: "--mikan-500",
  accent_soft: "--mikan-50",
  accent_text: "--mikan-700",
  fill: "--fill",
  on_fill: "--on-fill",
  ok: "--leaf-700",
  ok_soft: "--leaf-50",
  warn: "--honey-600",
  warn_soft: "--honey-50",
  danger: "--berry-600",
  danger_soft: "--berry-50",
  on_danger: "--on-danger",
  info: "--lagoon-600",
  info_soft: "--lagoon-50",
  code_bg: "--code-bg",
  code_text: "--code-fg",
};

export function lookOf(tone: string | undefined, valueOf: (name: string) => string): BridgeEvents["update"] {
  const tokens = Object.fromEntries(BRIDGE_THEME_TOKENS.map((token) => [token, valueOf(TOKEN_VARS[token]).trim()])) as Record<BridgeThemeToken, string>;
  return { lang: getLocale(), theme: { scheme: tone === "dark" ? "dark" : "light", tokens } };
}

/** The look of this page: the theme's attributes and variables are on <html> (components/theme.tsx). */
export function panelLook(): BridgeEvents["update"] {
  const root = document.documentElement;
  const style = getComputedStyle(root);
  return lookOf(root.dataset.tone, (name) => style.getPropertyValue(name));
}

/** Calls changed after each change of the theme, whoever made it, until the function it gives is called. */
export function watchTheme(changed: () => void): () => void {
  const observer = new MutationObserver(changed);
  observer.observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });
  return () => observer.disconnect();
}
