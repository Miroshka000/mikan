// The certificate of a node's protocols on TLS in a line: its own, the public one the panel got
// for it, the panel's, or a pinned self-signed one. The node's card and its Certificate tab say it alike.
import type { Schemas } from "../../../api/client";
import { caName } from "../../../components/acme";
import { certUntil } from "../../../components/cert-drawer";
import { t, tMaybe } from "../../../i18n";

type Node = Schemas["NodeInfo"];

/** null: the node has no protocol on TLS and no certificate of its own. error: its own one is refused. */
export function nodeCertSummary(n: Node): { text: string; error: boolean } | null {
  const own = n.certificate;
  const tls = n.tls;
  if (!tls && !own) return null;
  if (own?.error) return { text: tMaybe(`errors.acme.${own.error}`) ?? own.error, error: true };
  const until = certUntil(tls?.not_after ?? undefined);
  if (tls?.kind === "custom" || (!tls && own)) return { text: t("nodes.certOwn", { until: certUntil(own?.not_after ?? tls?.not_after ?? undefined) }), error: false };
  if (tls?.kind === "acme") return { text: t("certs.kindAcme", { ca: caName(tls.ca), until }), error: false };
  if (tls?.kind === "panel") return { text: t("certs.kindPanel", { until }), error: false };
  return { text: t("certs.kindSelf"), error: false };
}
