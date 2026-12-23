// The theme and the language of the panel, read from its messages and put on the page.
import { isObject } from "./bridge.js";
import { BRIDGE_THEME_TOKENS, type BridgeEvents, type BridgeThemeToken } from "./gen/bridge.js";

export type Lang = BridgeEvents["init"]["lang"];

/** The theme of the panel now: a colour a panel does not send is not there. */
export type Theme = {
  readonly scheme: "light" | "dark";
  /** Each a CSS colour; the page has them as --mikan-<name>, with dashes. */
  readonly tokens: Readonly<Partial<Record<BridgeThemeToken, string>>>;
};

export type Look = { lang: Lang; theme: Theme };

/** What init and update say of the look. A colour this version does not know is left out. */
export function readLook({ lang, theme }: Record<string, unknown>): Look {
  const { scheme, tokens } = isObject(theme) ? theme : {};
  const sent = isObject(tokens) ? tokens : {};
  const known = BRIDGE_THEME_TOKENS.filter((token) => typeof sent[token] === "string").map((token) => [token, sent[token]]);
  return { lang: lang === "ru" ? "ru" : "en", theme: { scheme: scheme === "dark" ? "dark" : "light", tokens: Object.fromEntries(known) } };
}

/** The CSS variable of a colour. */
function cssVariable(token: BridgeThemeToken): string {
  return `--mikan-${token.replaceAll("_", "-")}`;
}

/** Puts the look on root, the page's <html>. The frame is see-through only while its color-scheme is the panel's. */
export function applyLook({ lang, theme }: Look, root: HTMLElement): void {
  root.lang = lang;
  root.style.colorScheme = theme.scheme;
  for (const token of BRIDGE_THEME_TOKENS) {
    const colour = theme.tokens[token];
    if (colour === undefined) root.style.removeProperty(cssVariable(token));
    else root.style.setProperty(cssVariable(token), colour);
  }
}
