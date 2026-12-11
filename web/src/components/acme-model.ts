// The status of a certificate of the panel's without its screen: which errors are the own
// certificate's, the own certificate its drawer shows, and whether the last order of a public one failed.
import type { Schemas } from "../api/client";
import type { CertInfo } from "./cert-drawer";

type CertStatus = Schemas["Status"];

/** The error is the own certificate's (custom_*: expired, not loading, for another address), not an order's. */
export function isOwnCertError(code?: string): boolean {
  return !!code?.startsWith("custom_");
}

/** The own certificate as the drawer shows it; a broken one is shown by its error. */
export function ownCertInfo(c: CertStatus): CertInfo | null {
  if (c.kind === "custom") return { names: c.names, issuer: c.issuer, not_after: c.not_after, trusted: c.trusted };
  return isOwnCertError(c.error) ? { error: c.error } : null;
}

/**
 * The last order of a public certificate failed, so "Get now" says "Retry". An error of the own
 * certificate is not an order's, and without a public address there is none to order.
 */
export function orderFailed(c: CertStatus): boolean {
  return !!c.error && !isOwnCertError(c.error) && c.error !== "no_public_host";
}
