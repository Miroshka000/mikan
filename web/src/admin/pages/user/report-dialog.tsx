import * as Dialog from "@radix-ui/react-dialog";
import { Copy, Download, Trash2, X } from "lucide-react";
import { AnimatePresence, motion } from "motion/react";
import { useState } from "react";
import { useAppReport, useDeleteAppReport, type AppReportView } from "../../../api/app-reports";
import { errorText } from "../../../api/client";
import { Confirm } from "../../../components/overlay";
import { useToast } from "../../../components/toast";
import { Button, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import { useCopy } from "../../../lib/copy";
import { saveText } from "../../../lib/download";
import { bytes, dateTime } from "../../../lib/format";
import { reportApp, reportDevice, reportHidden } from "./reports-model";

/**
 * One problem report whole, over the client's card: when and from what it came, the
 * subscriber's words and the app's logs to read, copy or save, and deleting it. The panel marks
 * it seen as it answers. id stays while the dialog closes, so the report shows through the exit;
 * hidden: the session may not see the words and the logs (support access without client data).
 */
export function ReportDialog({ id, open, hidden, onOpenChange }: { id: number | null; open: boolean; hidden: boolean; onOpenChange: (v: boolean) => void }) {
  const report = useAppReport(id);
  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <AnimatePresence>
        {open ? (
          <Dialog.Portal forceMount>
            <Dialog.Overlay asChild forceMount>
              <motion.div className="scrim" style={{ zIndex: 55 }} initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} />
            </Dialog.Overlay>
            <Dialog.Content asChild forceMount aria-describedby={undefined}>
              <motion.div
                className="dialog glass-strong w-[min(720px,calc(100vw-32px))]"
                initial={{ opacity: 0, scale: 0.96 }}
                animate={{ opacity: 1, scale: 1 }}
                exit={{ opacity: 0, scale: 0.98 }}
                transition={{ duration: 0.18 }}
              >
                <div className="flex items-start justify-between gap-3">
                  <Dialog.Title asChild>
                    <h2 className="min-w-0">{t("userDrawer.reports.dialogTitle")}</h2>
                  </Dialog.Title>
                  <Dialog.Close className="icon-btn -mt-2 -mr-2 shrink-0" aria-label={t("common.close")}>
                    <X size={18} aria-hidden />
                  </Dialog.Close>
                </div>
                <ReportState report={report} hidden={hidden} onDeleted={() => onOpenChange(false)} />
              </motion.div>
            </Dialog.Content>
          </Dialog.Portal>
        ) : null}
      </AnimatePresence>
    </Dialog.Root>
  );
}

/** The report once it came; a failed read with a retry; the shape of it while it comes. */
function ReportState({ report, hidden, onDeleted }: { report: ReturnType<typeof useAppReport>; hidden: boolean; onDeleted: () => void }) {
  if (report.data) return <ReportBody r={report.data} hidden={hidden || reportHidden(report.data)} onDeleted={onDeleted} />;
  if (report.isError) {
    return (
      <div className="banner err mt-4" role="alert">
        <span className="min-w-0 flex-1">{errorText(report.error)}</span>
        <Button size="sm" variant="ghost" loading={report.isFetching} onClick={() => void report.refetch()}>
          {t("common.retry")}
        </Button>
      </div>
    );
  }
  return (
    <div className="mt-4 flex flex-col gap-3" role="status" aria-label={t("common.loading")}>
      <Skeleton style={{ height: 16, width: "45%" }} />
      <Skeleton style={{ height: 72, borderRadius: 12 }} />
      <Skeleton style={{ height: 160, borderRadius: 16 }} />
    </div>
  );
}

function ReportBody({ r, hidden, onDeleted }: { r: AppReportView; hidden: boolean; onDeleted: () => void }) {
  return (
    <>
      <p className="muted mt-1 text-[13px]">
        <time dateTime={r.at}>{dateTime(r.at)}</time> · {reportApp(r.app)}
      </p>
      <dl className="mt-4 grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2 text-[13px]">
        <dt className="text-[var(--ink-500)]">{t("userDrawer.reports.device")}</dt>
        <dd className="min-w-0 [overflow-wrap:anywhere]">{reportDevice(r) || t("userDrawer.reports.deviceUnknown")}</dd>
        <dt className="text-[var(--ink-500)]">User-Agent</dt>
        <dd className="mono min-w-0 break-all">{r.agent || "—"}</dd>
        <dt className="text-[var(--ink-500)]">{t("userDrawer.reports.ip")}</dt>
        <dd className="mono min-w-0 break-all">{r.ip || "—"}</dd>
      </dl>
      {hidden ? (
        <div className="banner info mt-5">{t("userDrawer.reports.hidden")}</div>
      ) : (
        <>
          <h3 className="mt-5 mb-2 text-[13px] font-semibold">{t("userDrawer.reports.text")}</h3>
          {r.text ? (
            <p className="text-[13px] leading-5 whitespace-pre-wrap [overflow-wrap:anywhere]">{r.text}</p>
          ) : (
            <p className="text-[13px] text-[var(--ink-500)]">{t("userDrawer.reports.noTextFull")}</p>
          )}
          <ReportLogs r={r} />
        </>
      )}
      <ReportActions r={r} onDeleted={onDeleted} />
    </>
  );
}

/** The app's logs: their size, whether only the end was kept, the text itself to read, copy or save. */
function ReportLogs({ r }: { r: AppReportView }) {
  const copy = useCopy();
  return (
    <>
      <div className="mt-5 mb-2 flex flex-wrap items-center justify-between gap-2">
        <h3 className="text-[13px] font-semibold">
          {t("userDrawer.reports.logsTitle")}
          {r.logs_size > 0 ? <span className="num ml-2 font-normal text-[var(--ink-500)]">{bytes(r.logs_size)}</span> : null}
        </h3>
        {r.logs ? (
          <div className="flex flex-wrap gap-2">
            <Button size="sm" onClick={() => void copy(r.logs, t("userDrawer.reports.copied"))}>
              <Copy size={14} aria-hidden /> {t("userDrawer.reports.copy")}
            </Button>
            <Button size="sm" onClick={() => saveText(`report-${r.id}.txt`, r.logs, "text/plain")}>
              <Download size={14} aria-hidden /> {t("userDrawer.reports.download")}
            </Button>
          </div>
        ) : null}
      </div>
      {r.logs_cut ? <p className="mb-2 text-xs text-[var(--honey-600)]">{t("userDrawer.reports.logsCutNote")}</p> : null}
      {r.logs ? (
        <pre
          className="panel-soft mono max-h-[min(420px,45dvh)] overflow-auto p-3 text-[12px] leading-[1.45] whitespace-pre-wrap [overflow-wrap:anywhere]"
          tabIndex={0}
          aria-label={t("userDrawer.reports.logsTitle")}
        >
          {r.logs}
        </pre>
      ) : (
        <p className="text-[13px] text-[var(--ink-500)]">{t("userDrawer.reports.noLogsFull")}</p>
      )}
    </>
  );
}

/** Delete, after a confirmation, and close. */
function ReportActions({ r, onDeleted }: { r: AppReportView; onDeleted: () => void }) {
  const toast = useToast();
  const remove = useDeleteAppReport();
  const [asking, setAsking] = useState(false);
  return (
    <>
      <div className="mt-6 flex flex-wrap justify-between gap-2">
        <Button variant="danger" onClick={() => setAsking(true)}>
          <Trash2 size={16} aria-hidden /> {t("common.delete")}
        </Button>
        <Dialog.Close asChild>
          <Button>{t("common.close")}</Button>
        </Dialog.Close>
      </div>
      <Confirm
        open={asking}
        onOpenChange={setAsking}
        title={t("userDrawer.reports.deleteTitle")}
        text={t("userDrawer.reports.deleteText")}
        confirm={t("common.delete")}
        danger
        loading={remove.isPending}
        onConfirm={() =>
          remove.mutate(r.id, {
            onSuccess: () => {
              setAsking(false);
              toast.ok(t("userDrawer.reports.deleted"));
              onDeleted();
            },
            onError: (e) => toast.error(errorText(e)),
          })
        }
      />
    </>
  );
}
