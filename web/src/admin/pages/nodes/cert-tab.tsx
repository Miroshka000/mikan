// The «Сертификат» tab of a node's settings: its domain, the certificate of its protocols on TLS
// with the public one the panel gets for it, and an own certificate in its place, in one place.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { LoaderCircle } from "lucide-react";
import type { Dispatch, SetStateAction } from "react";
import { api, errorText, unwrap, type Schemas } from "../../../api/client";
import { qk } from "../../../api/hooks";
import { AcmeAttempts, AcmeProblem, RenewButton } from "../../../components/acme";
import { OwnCertForm, type PemPair } from "../../../components/cert-drawer";
import { Disclosure } from "../../../components/layout";
import { useToast } from "../../../components/toast";
import { Field } from "../../../components/ui";
import { t } from "../../../i18n";
import { nodeCertSummary } from "./cert-summary";
import { canGetNow } from "./cert-tab-model";
import type { TabProps } from "./edit-model";

type Node = Schemas["NodeInfo"];
type Order = Schemas["NodeStatus"];

/** pem: the own certificate being put in, kept by the drawer so a tab switched away keeps it. */
export function CertTab({ form, edit, errors, node, pem, onPem }: TabProps & { pem: PemPair; onPem: Dispatch<SetStateAction<PemPair>> }) {
  const qc = useQueryClient();
  const refresh = () => qc.invalidateQueries({ queryKey: qk.nodes });
  return (
    <>
      {node.local ? (
        // The panel's own node is at the panel's address, on the panel's certificate.
        <div className="mb-4">
          <p className="text-[13px] text-[var(--ink-500)]">{t("nodes.localAddress")}</p>
          <Link to="/settings" search={{ tab: "security" }} className="link-btn mt-2 inline-block text-[13px]">
            {t("nodes.edit.panelCert")}
          </Link>
        </div>
      ) : (
        <Field label={t("nodes.domain")} htmlFor="e-domain" hint={t("nodes.edit.domainHint")} error={errors.domain}>
          <input id="e-domain" className="input mono" value={form.domain} onChange={(e) => edit({ domain: e.target.value }, "domain")} placeholder="us.example.com" autoComplete="off" spellCheck={false} aria-invalid={!!errors.domain} />
        </Field>
      )}
      <TLSCert node={node} />
      {/* Folded while the node has no own certificate and none is being put in: most nodes take the public one. */}
      <Disclosure title={t("cert.nodeTitle")} sub={t("cert.nodeLead")} open={!!node.certificate || pem.cert !== "" || pem.key !== ""}>
        <OwnCertForm
          id="node-cert"
          current={node.certificate ?? null}
          pair={pem}
          onPair={onPem}
          save={(cert, key) => unwrap(api.PUT("/api/v1/nodes/{id}/certificate", { params: { path: { id: node.id } }, body: { cert, key } })).then(refresh)}
          clear={() => unwrap(api.DELETE("/api/v1/nodes/{id}/certificate", { params: { path: { id: node.id } } })).then(refresh)}
          clearLabel={t("cert.nodeClear")}
          clearText={t("cert.nodeClearText")}
        />
      </Disclosure>
    </>
  );
}

/**
 * The certificate the node's protocols on TLS use now: its own, the public one the panel got for
 * it, the panel's, or a pinned self-signed one; how the public one's order goes or why it failed,
 * and a button to get it now where the panel orders for the node.
 */
function TLSCert({ node }: { node: Node }) {
  const renew = useRenew();
  const summary = nodeCertSummary(node);
  if (!summary) return null;
  const tls = node.tls;
  const order = tls?.acme;
  const ordering = renew.isPending || !!order?.ordering;
  return (
    <div className="dr-sec">
      <div className="text-xs text-[var(--ink-500)]">{t("cert.now")}</div>
      <p className={summary.error ? "mt-1 text-[13px] text-[var(--berry-600)]" : "mt-1 text-[13px] text-[var(--ink-900)]"}>
        {summary.text}
        {tls?.kind === "acme" && tls.pinned ? <span className="text-xs text-[var(--ink-500)]"> · {t("certs.applying")}</span> : null}
      </p>
      <OrderState ordering={ordering} order={order} />
      <AcmeAttempts attempts={order?.attempts} className="mt-2" />
      {tls?.pinned && tls.kind !== "acme" ? <p className="mt-2 text-xs text-[var(--ink-500)]">{t("certs.pinnedNoteNode")}</p> : null}
      <GetNowButton node={node} renew={renew} ordering={ordering} />
    </div>
  );
}

/** How the order of the node's public certificate goes, or why it failed. */
function OrderState({ ordering, order }: { ordering: boolean; order: Order | undefined }) {
  if (ordering) {
    return (
      <p className="mt-2 flex items-center gap-2 text-xs text-[var(--ink-500)]" role="status">
        <LoaderCircle size={16} className="spin" aria-hidden /> {t("certs.nodeOrdering")}
      </p>
    );
  }
  if (!order?.error) return null;
  return <AcmeProblem code={order.error} detail={order.error_detail} holder={order.holder} retryAt={order.retry_at} host={order.identifier} node className="mt-2" />;
}

/** «Получить сейчас», or «Повторить» after a failed order, where the panel orders for the node; off while an order runs. */
function GetNowButton({ node, renew, ordering }: { node: Node; renew: Renew; ordering: boolean }) {
  if (!canGetNow(node)) return null;
  return (
    <div className="mt-3">
      <RenewButton loading={renew.isPending} disabled={ordering} retry={!!node.tls?.acme?.error} onClick={() => renew.mutate(node.id)} />
    </div>
  );
}

type Renew = ReturnType<typeof useRenew>;

/** «Получить сейчас»: the answer goes into the node's line at once, the list is fetched again after. */
function useRenew() {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: (id: number) => unwrap(api.POST("/api/v1/nodes/{id}/certificate/renew", { params: { path: { id } } })),
    onSuccess: (tls, id) => {
      qc.setQueryData<Node[]>(qk.nodes, (list) => list?.map((n) => (n.id === id ? { ...n, tls } : n)));
      // A refusal shows in the tab by its reason; the toast is for an order that went through or still runs.
      if (!tls.acme?.error) toast.ok(tls.acme?.ordering ? t("certs.stillRunning") : t("certs.got"));
    },
    onSettled: () => void qc.invalidateQueries({ queryKey: qk.nodes }),
    onError: (e) => toast.error(errorText(e)),
  });
}
