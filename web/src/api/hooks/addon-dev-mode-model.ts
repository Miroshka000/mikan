import type { Schemas } from "../client";

type Me = Pick<Schemas["MeBody"], "addons_v3" | "addon_dev_mode_until">;

/**
 * When the admin's developer mode of addons ends, null while it is off: a term that is over by
 * the server's clock is off before the panel says so, and a panel without the addons v3 has none.
 */
export function devModeUntil(me: Me | undefined, now: number): string | null {
  const until = me?.addons_v3 ? me.addon_dev_mode_until : undefined;
  return until && new Date(until).getTime() > now ? until : null;
}
