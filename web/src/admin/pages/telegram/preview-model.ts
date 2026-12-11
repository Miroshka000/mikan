// The main menu as the preview shows it: its text with the sample values in it, and its buttons
// in rows the way the bot lays them out.
import { t } from "../../../i18n";
import type { Config, MenuButton } from "./shared";

/** The most buttons the bot puts in a row (tgbot/screens.go). */
const ROW_MAX = 3;

/** A text with each {variable} replaced by its sample; one without a sample stays as it is. */
export function withSamples(text: string, sample: Record<string, string>): string {
  return text.replace(/\{(\w+)\}/g, (m, k: string) => sample[k] ?? m);
}

/** Whether the bot leaves a button out: it is off, or what it opens is not there. */
function hidden(b: MenuButton, support: boolean, app: boolean): boolean {
  return !b.on || (b.action === "support" && !support) || (b.action === "app" && !app);
}

/**
 * The menu's buttons in their rows, as the bot sends them: support needs the support link, the
 * Mini App's button the Mini App on with its address, and a button marked to share a row goes
 * beside the one before while that row has room.
 */
export function menuRows(draft: Config, miniAppUrl: string, support: boolean): MenuButton[][] {
  const app = !!(draft.mini_app && miniAppUrl);
  const rows: MenuButton[][] = [];
  for (const b of draft.buttons) {
    if (hidden(b, support, app)) continue;
    const last = rows[rows.length - 1];
    if (b.row && last && last.length < ROW_MAX) last.push(b);
    else rows.push([b]);
  }
  // The bot adds «Промокоды» under the buttons itself while the Mini App is on.
  if (draft.promo_button && app) {
    rows.push([{ id: "promo", action: "app", label: t("telegram.promoLabel"), on: true, row: false }]);
  }
  return rows;
}
