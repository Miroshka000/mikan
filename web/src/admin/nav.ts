import { Activity, LayoutDashboard, Puzzle, Server, SlidersHorizontal, Tag, Users, Wallet } from "lucide-react";
import type { AddonMenuPage } from "../api/hooks";
import { localized } from "../lib/localized";

/** The sections of the menu: the sidebar, the phone's bar and the command palette list them. */
export const NAV = [
  { to: "/", key: "overview", icon: LayoutDashboard },
  { to: "/users", key: "users", icon: Users },
  { to: "/tariffs", key: "tariffs", icon: Tag },
  // «Серверы»: the nodes with their protocols, once two sections («Ноды» and «Протоколы»).
  { to: "/nodes", key: "nodes", icon: Server },
  { to: "/payments", key: "payments", icon: Wallet },
  { to: "/addons", key: "addons", icon: Puzzle },
  { to: "/diagnostics", key: "diagnostics", icon: Activity },
  { to: "/settings", key: "settings", icon: SlidersHorizontal },
] as const;

/** A page of an addon of protocol v3 in the menu (nav of contributes.ui.pages). */
export type AddonLink = { iid: string; page: string; label: string };

/**
 * The pages of addons as the menu names them: by the addon, and by the page too where it has
 * several there. A page may be called «Настройки» or «Платежи», as a section of the panel's is.
 */
export function addonLinks(menu: readonly AddonMenuPage[]): AddonLink[] {
  return menu.map((p) => {
    const name = localized(p.name, p.iid);
    const several = menu.some((other) => other.iid === p.iid && other.page !== p.page);
    return { iid: p.iid, page: p.page, label: several ? `${name}: ${localized(p.title, p.page)}` : name };
  });
}
