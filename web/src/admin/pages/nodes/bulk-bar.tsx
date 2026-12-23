// Floating bulk action bar for selected nodes on the Servers page.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Power, RotateCw, X } from "lucide-react";
import { useState } from "react";
import { api, errorText, unwrap, type Schemas } from "../../../api/client";
import { qk } from "../../../api/hooks";
import { FloatingBar } from "../../../components/layout";
import { Confirm } from "../../../components/overlay";
import { useToast } from "../../../components/toast";
import { Button } from "../../../components/ui";
import { t } from "../../../i18n";
import type { Node } from "../nodes";
import { MAX_BULK_NODES, nodeBulkSummary } from "./bulk-model";

type BulkAction = Schemas["BulkNodesInputBody"]["action"];

export function NodesBulkBar({
  chosen,
  allCount,
  onSelectAll,
  clear,
  clearIds,
}: {
  chosen: Node[];
  allCount: number;
  onSelectAll: () => void;
  clear: () => void;
  clearIds: (ids: readonly number[]) => void;
}) {
  const qc = useQueryClient();
  const toast = useToast();
  const [confirm, setConfirm] = useState<"disable" | "restart" | null>(null);
  const summary = nodeBulkSummary(chosen);

  const run = useMutation({
    mutationFn: ({ action, ids }: { action: BulkAction; ids: number[] }) =>
      unwrap(
        api.POST("/api/v1/nodes/bulk", {
          body: { ids, action },
        }),
      ),
    onSuccess: (res, vars) => {
      setConfirm(null);
      clearIds(vars.ids);
      const label = t(`nodes.bulk.done.${vars.action}`, { ok: res.affected, failed: res.failed });
      if (res.failed > 0 && res.affected === 0) toast.error(label);
      else toast.ok(label);
    },
    onError: (e) => {
      setConfirm(null);
      toast.error(errorText(e));
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: qk.nodes });
      void qc.invalidateQueries({ queryKey: qk.inbounds });
    },
  });

  const submit = (action: BulkAction) => {
    run.mutate({ action, ids: chosen.slice(0, MAX_BULK_NODES).map((n) => n.id) });
  };

  return (
    <>
      <FloatingBar open={summary.count > 0} className="bulk-bar flex-wrap justify-center" label={t("nodes.bulk.label")}>
        <span className="num mr-1 font-semibold whitespace-nowrap">{t("nodes.bulk.selected", { n: summary.count })}</span>
        {summary.count < Math.min(allCount, MAX_BULK_NODES) ? (
          <Button size="sm" variant="ghost" disabled={run.isPending} onClick={onSelectAll}>
            {t("nodes.bulk.selectAll")}
          </Button>
        ) : null}
        {summary.hasEnabled ? (
          <Button size="sm" loading={run.isPending && run.variables?.action === "disable"} disabled={run.isPending} onClick={() => setConfirm("disable")}>
            <Power size={16} aria-hidden />
            <span>{t("nodes.bulk.disable")}</span>
          </Button>
        ) : null}
        {summary.hasDisabled ? (
          <Button size="sm" loading={run.isPending && run.variables?.action === "enable"} disabled={run.isPending} onClick={() => submit("enable")}>
            <Power size={16} aria-hidden />
            <span>{t("nodes.bulk.enable")}</span>
          </Button>
        ) : null}
        <Button size="sm" disabled={run.isPending || !summary.canRestart} loading={run.isPending && run.variables?.action === "restart"} onClick={() => setConfirm("restart")} title={!summary.canRestart ? t("nodes.bulk.restartLocalOnly") : undefined}>
          <RotateCw size={16} aria-hidden />
          <span>{t("nodes.bulk.restart")}</span>
        </Button>
        <button type="button" className="icon-btn" aria-label={t("nodes.bulk.clear")} disabled={run.isPending} onClick={clear}>
          <X size={16} />
        </button>
      </FloatingBar>

      <Confirm
        open={confirm === "disable"}
        onOpenChange={(v) => !v && setConfirm(null)}
        title={t("nodes.bulk.disableTitle", { n: summary.count })}
        text={t("nodes.bulk.disableText")}
        confirm={t("nodes.bulk.disable")}
        danger
        loading={run.isPending}
        onConfirm={() => submit("disable")}
      />

      <Confirm
        open={confirm === "restart"}
        onOpenChange={(v) => !v && setConfirm(null)}
        title={t("nodes.bulk.restartTitle", { n: summary.remoteCount })}
        text={summary.hasLocal ? t("nodes.bulk.restartTextSkipLocal") : t("nodes.bulk.restartText")}
        confirm={t("nodes.bulk.restart")}
        loading={run.isPending}
        onConfirm={() => submit("restart")}
      />
    </>
  );
}
