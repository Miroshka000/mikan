// What a bulk action on the users page does and says: the buttons that turn with the users chosen,
// and the confirmation of an action as the server's preview worked it out.
import type { Schemas, User } from "../../../api/client";
import { t } from "../../../i18n";

export type BulkAction = "extend" | "reset" | "disable" | "enable" | "delete" | "hide" | "unhide" | "move" | "group";

/** What the bulk preview found for an action the admin is asked to confirm, and the body the
 * confirmation sends: the ids or the filter previewed, by filter with the preview's digest as
 * expect, so the action reaches the very users counted or nobody. */
export type Asked = { action: BulkAction; body: Schemas["BulkInputBody"]; byFilter: boolean; plan: Schemas["BulkPreviewOutputBody"] };

/** Everyone the list's filter matches, as the list counted them. */
export type Matching = { filter: Schemas["BulkFilter"]; total: number };

/** What the button for hiding and the one for access do to the users chosen: the rows ticked, or everyone `matching`. */
export function bulkToggles(chosen: readonly Pick<User, "hidden" | "state">[], matching?: Matching): { hide: "hide" | "unhide"; power: "enable" | "disable" } {
  // Hiding is one button that does what the chosen need: bring them back when all of them
  // are hidden (by filter: the list shows only the hidden), hide them otherwise.
  const unhide = matching ? matching.filter.hidden === "only" : chosen.length > 0 && chosen.every((u) => u.hidden);
  // Access is one button the same way: turn the chosen back on when all of them are off (by
  // filter: the list shows only the disabled), turn them off otherwise.
  const enable = matching ? matching.filter.state === "disabled" : chosen.length > 0 && chosen.every((u) => u.state === "disabled");
  return { hide: unhide ? "unhide" : "hide", power: enable ? "enable" : "disable" };
}

/** The notes under the confirmation's text: how many the filter matches, how many the action leaves as they are, how many are gone. */
export function confirmNotes({ action, plan, byFilter }: Pick<Asked, "action" | "plan" | "byFilter">): string[] {
  return [
    byFilter ? t("users.bulkConfirm.matching", { n: plan.found }) : "",
    plan.unchanged > 0 ? t(action === "disable" ? "users.bulkConfirm.alreadyOff" : action === "enable" ? "users.bulkConfirm.alreadyOn" : "users.bulkConfirm.unchanged", { n: plan.unchanged }) : "",
    plan.missing > 0 ? t("users.bulkConfirm.missing", { n: plan.missing }) : "",
  ].filter(Boolean);
}

/** Before a deletion, what goes with the users: subscriptions still working, money on a balance, payments under way, traffic packages. */
export function stakeWarnings(stake: Schemas["BulkAtStake"] | undefined): string[] {
  return stake
    ? [
        stake.active > 0 ? t("users.bulkConfirm.active", { n: stake.active }) : "",
        stake.with_balance > 0 ? t("users.bulkConfirm.withBalance", { n: stake.with_balance }) : "",
        stake.paying > 0 ? t("users.bulkConfirm.paying", { n: stake.paying }) : "",
        stake.granted > 0 ? t("users.bulkConfirm.granted", { n: stake.granted }) : "",
      ].filter(Boolean)
    : [];
}

/** The confirmation's title, text and button for an action that changes `changed` users: a deletion's own, or the action's. */
export function confirmTexts(action: BulkAction, changed: number): { title: string; text: string; confirm: string } {
  return {
    title: action === "delete" ? t("users.deleteTitle", { n: changed }) : t(`users.bulkConfirm.title.${action}`, { n: changed }),
    text: changed === 0 ? t("users.bulkConfirm.nothing") : action === "delete" ? t("users.deleteText") : t(`users.bulkConfirm.text.${action}`),
    confirm: action === "delete" ? t("common.delete") : t(`users.bulkConfirm.confirm.${action}`),
  };
}
