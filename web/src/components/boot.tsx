import { createRoot } from "react-dom/client";
import { getLocale, initI18n, type Dict, type Loaders, type Locale } from "../i18n";
import { retrying } from "../lib/retry";
import { CrashScreen, type CrashWords } from "./error-boundary";

/** How many times the dictionary is asked for, and the pause after an ask that failed. */
const DICT_TRIES = 3;
const DICT_PAUSE_MS = 1_500;

// The screen of a page whose texts did not come has no dictionary to take its words from.
const NO_TEXTS: Record<Locale, CrashWords> = {
  ru: { title: "Страница не загрузилась", text: "Не пришли её тексты: проверьте связь и обновите страницу.", reload: "Обновить страницу" },
  en: { title: "The page did not load", text: "Its texts did not arrive: check the connection and reload the page.", reload: "Reload the page" },
};

/**
 * Draws the page with `render` once the dictionary of its language is here, so t() stays
 * synchronous everywhere. On a bad network the page's main file may come and its texts not:
 * they are asked for again a few times, then the page says so with a button that loads it
 * anew, in the language it was to be shown in, instead of staying blank.
 */
export function startWithTexts(loaders: Loaders<Partial<Dict>>, render: (root: HTMLElement) => void) {
  const root = document.getElementById("root")!;
  retrying(() => initI18n(loaders), DICT_TRIES, DICT_PAUSE_MS).then(
    () => render(root),
    (e: unknown) => {
      console.error("mikan: the page's texts did not load:", e);
      createRoot(root).render(<CrashScreen words={NO_TEXTS[getLocale()]} />);
    },
  );
}
