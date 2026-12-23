// Settings → Subscription: where an outdated TLS fingerprint is set, the panel's shared one,
// protocols and external proxies of the servers' routing, each with its way to the place it is
// set, and one button that replaces them all. Nothing changes by itself.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { api, errorText, knownCodeText, unwrap, type Inbound, type Schemas } from "../../../api/client";
import { qk, useInbounds, useNodes, useOutdatedFingerprints } from "../../../api/hooks";
import { CardHead } from "../../../components/layout";
import { Confirm } from "../../../components/overlay";
import { useToast } from "../../../components/toast";
import { Button, Pill } from "../../../components/ui";
import { t } from "../../../i18n";
import { fingerprintLabel } from "../../../lib/fingerprints";
import { nodeLabel } from "../../../lib/node-label";
import { EditDrawer } from "../inbound/edit";

type Summary = Schemas["FingerprintsView"];

/** Whether the summary names any place at all. */
export const anyOutdated = (v: Summary) => v.default_outdated || v.inbounds.length > 0 || v.outbounds.length > 0;

/** What a failed replacement says: the place and why, one after another. */
export function failedText(failed: Schemas["FingerprintFailure"][]): string {
  return failed.map((f) => `${f.name} (${knownCodeText(f.code) ?? f.code})`).join(", ");
}

export function OutdatedFingerprintsCard() {
  const summary = useOutdatedFingerprints();
  const inbounds = useInbounds();
  const nodes = useNodes();
  const qc = useQueryClient();
  const toast = useToast();
  const [asking, setAsking] = useState(false);
  // A protocol's settings open over this page: the summary is read again when they close.
  const [editing, setEditing] = useState<Inbound | null>(null);
  const replace = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/settings/fingerprints/replace")),
    onSuccess: (r) => {
      setAsking(false);
      qc.setQueryData(qk.fingerprints, r.left);
      if (r.failed.length > 0) toast.error(t("fingerprints.card.failed", { list: failedText(r.failed) }));
      else toast.ok(t("fingerprints.card.replaced", { n: r.replaced }));
    },
    // The shared one, the protocols and the external proxies may all have moved.
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: qk.settings });
      void qc.invalidateQueries({ queryKey: qk.inbounds });
      void qc.invalidateQueries({ queryKey: qk.routing });
    },
    onError: (e) => toast.error(errorText(e)),
  });
  const v = summary.data;
  const inboundOf = (id: number) => inbounds.data?.find((i) => i.id === id);
  const nodeOf = (id: number) => nodes.data?.find((n) => n.id === id);
  return (
    <>
      {v && anyOutdated(v) ? (
        <List v={v} inboundOf={inboundOf} nodeOf={nodeOf} onEdit={setEditing} onReplace={() => setAsking(true)} />
      ) : null}
      {v ? (
        <Confirm
          open={asking}
          onOpenChange={setAsking}
          title={t("fingerprints.card.confirmTitle")}
          text={t("fingerprints.card.confirmText", { fp: fingerprintLabel(v.replacement) })}
          confirm={t("fingerprints.card.replace")}
          loading={replace.isPending}
          onConfirm={() => replace.mutate()}
        />
      ) : null}
      <EditDrawer
        inbound={editing}
        onClose={() => {
          setEditing(null);
          void qc.invalidateQueries({ queryKey: qk.fingerprints });
        }}
      />
    </>
  );
}

/** The card itself: the places, each with its way there, and the button. */
function List({
  v,
  inboundOf,
  nodeOf,
  onEdit,
  onReplace,
}: {
  v: Summary;
  inboundOf: (id: number) => Inbound | undefined;
  nodeOf: (id: number) => Schemas["NodeInfo"] | undefined;
  onEdit: (i: Inbound) => void;
  onReplace: () => void;
}) {
  return (
    <section className="card glass reveal" style={{ "--i": 1 } as React.CSSProperties} aria-labelledby="fp-outdated-title">
      <CardHead id="fp-outdated-title" title={t("fingerprints.card.title")} sub={t("fingerprints.card.sub")} aside={<Pill tone="warn">{t("fingerprints.card.count", { n: v.inbounds.length + v.outbounds.length + (v.default_outdated ? 1 : 0) })}</Pill>} />
      <div className="space-y-4 text-[13px]">
        {v.default_outdated ? (
          <div>
            <p className="font-medium">{t("fingerprints.card.shared", { fp: fingerprintLabel(v.default) })}</p>
            <p className="text-xs text-[var(--ink-500)]">{t("fingerprints.card.sharedWhere")}</p>
          </div>
        ) : null}
        {v.inbounds.length > 0 ? (
          <div>
            <h3 className="mb-1 text-xs font-semibold text-[var(--ink-500)]">{t("fingerprints.card.protocols")}</h3>
            <ul className="divide-y divide-[var(--hairline)]">
              {v.inbounds.map((o) => {
                const inbound = inboundOf(o.id);
                const node = nodeOf(o.node_id);
                return (
                  <li key={o.id} className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 py-1.5">
                    <span className="min-w-0">
                      <span className="font-medium">{inbound?.sub_name || o.name}</span>
                      <span className="text-[var(--ink-500)]"> · {node ? nodeLabel(node) : o.node_name || `#${o.node_id}`} · </span>
                      <span>{fingerprintLabel(o.fingerprint)}</span>
                    </span>
                    {inbound ? (
                      <button type="button" className="link-btn text-xs" onClick={() => onEdit(inbound)}>
                        {t("fingerprints.card.open")}
                      </button>
                    ) : null}
                  </li>
                );
              })}
            </ul>
          </div>
        ) : null}
        {v.outbounds.length > 0 ? (
          <div>
            <h3 className="mb-1 text-xs font-semibold text-[var(--ink-500)]">{t("fingerprints.card.outbounds")}</h3>
            <ul className="divide-y divide-[var(--hairline)]">
              {v.outbounds.map((o) => (
                <li key={o.id} className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 py-1.5">
                  <span className="min-w-0">
                    <span className="font-medium">{o.name}</span>
                    <span className="text-[var(--ink-500)]"> · </span>
                    <span>{fingerprintLabel(o.fingerprint)}</span>
                  </span>
                  <Link to="/nodes" search={{ view: "routing", rtab: "outbounds" }} className="link-btn text-xs">
                    {t("fingerprints.card.open")}
                  </Link>
                </li>
              ))}
            </ul>
          </div>
        ) : null}
        <Button type="button" size="sm" variant="primary" onClick={onReplace}>
          {t("fingerprints.card.replace")}
        </Button>
      </div>
    </section>
  );
}
