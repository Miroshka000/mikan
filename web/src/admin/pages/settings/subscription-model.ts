import type { Schemas } from "../../../api/client";
import { safeHref } from "../../../lib/url";

/** The subscription port typed: valid when empty (none of its own) or a port; next is what a save sends, 0 for none. */
export function typedSubPort(port: string): { valid: boolean; next: number } {
  const value = Number(port);
  return {
    valid: port.trim() === "" || (Number.isInteger(value) && value >= 1 && value <= 65535),
    next: port.trim() === "" ? 0 : value,
  };
}

/** The shop at the subscription links' address, while the panel sells to newcomers on its site; falsy otherwise. */
export const shopLink = (payments: Pick<Schemas["PaymentSettingsView"], "enabled" | "website" | "allow_new"> | undefined, base: string) =>
  payments?.enabled && payments.website && payments.allow_new && base && safeHref(base + "shop");
