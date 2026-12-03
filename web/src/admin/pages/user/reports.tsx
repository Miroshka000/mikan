import { useState } from "react";
import { useUserAppReports, type AppReportItem } from "../../../api/app-reports";
import { errorText, type User } from "../../../api/client";
import { useSupportMode } from "../../../api/support";
import { Button, Pill, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import { ago, dateTime } from "../../../lib/format";
import { ReportDialog } from "./report-dialog";
import { reportApp, reportDevice, reportExcerpt, reportLogs } from "./reports-model";
import { Section } from "./section";

/**
 * What the client sent from mikan's own apps when something did not work: their words and the
 * app's logs, without the link and the keys. The newest come first; a row opens the report
 * whole, which marks it seen. They are kept as long as Settings → Subscription → Main says.
 */
export function ReportsSection({ u }: { u: User }) {
  const reports = useUserAppReports(u.id);
  // The report of the dialog stays picked while the dialog closes: it shows through the exit.
  const [picked, setPicked] = useState<number | null>(null);
  const [open, setOpen] = useState(false);
  // Support access without the clients' data gets the reports without the words and the logs.
  const hidden = useSupportMode()?.show_people === false;
  const days = reports.data?.days;
  return (
    <Section title={t("userDrawer.reports.title")} aside={days === undefined ? undefined : days === 0 ? t("userDrawer.reports.off") : t("userDrawer.reports.kept", { n: days })}>
      <ReportList
        reports={reports}
        hidden={hidden}
        onOpen={(id) => {
          setPicked(id);
          setOpen(true);
        }}
      />
      <p className="mt-3 text-xs text-[var(--ink-500)]">{t("userDrawer.reports.hint")}</p>
      <ReportDialog id={picked} open={open} hidden={hidden} onOpenChange={setOpen} />
    </Section>
  );
}

/** The list in each of its states: loading, failed, empty (or off), and the reports. */
function ReportList({ reports, hidden, onOpen }: { reports: ReturnType<typeof useUserAppReports>; hidden: boolean; onOpen: (id: number) => void }) {
  const v = reports.data;
  if (v === undefined && reports.isError) {
    return (
      <div className="banner err" role="alert">
        <span className="min-w-0 flex-1">{errorText(reports.error)}</span>
        <Button size="sm" variant="ghost" loading={reports.isFetching} onClick={() => void reports.refetch()}>
          {t("common.retry")}
        </Button>
      </div>
    );
  }
  if (v === undefined) {
    return (
      <div className="flex flex-col gap-2" role="status" aria-label={t("common.loading")}>
        {[0, 1].map((i) => (
          <Skeleton key={i} style={{ height: 76, borderRadius: 10 }} />
        ))}
      </div>
    );
  }
  if (v.items.length === 0) {
    return <p className="text-xs text-[var(--ink-500)]">{v.days === 0 ? t("userDrawer.reports.offText") : t("userDrawer.reports.none")}</p>;
  }
  return (
    <>
      <ul className="row-list">
        {v.items.map((r) => (
          <li key={r.id}>
            <ReportRow r={r} hidden={hidden} onOpen={() => onOpen(r.id)} />
          </li>
        ))}
      </ul>
      {/* Turned off, the kept reports go at the next sweep. */}
      {v.days === 0 ? <p className="mt-2 text-xs text-[var(--honey-600)]">{t("userDrawer.reports.offNote")}</p> : null}
    </>
  );
}

/** A report in the list: new or seen, the app, when, the device, the first lines of the words and the logs' size. */
function ReportRow({ r, hidden, onOpen }: { r: AppReportItem; hidden: boolean; onOpen: () => void }) {
  const device = reportDevice(r);
  const excerpt = reportExcerpt(r.text);
  return (
    <button
      type="button"
      aria-haspopup="dialog"
      className="-mx-2 flex w-[calc(100%+16px)] flex-col gap-1 rounded-[10px] px-2 py-2 text-left transition-colors hover:bg-[var(--hover)]"
      onClick={onOpen}
    >
      <span className="flex w-full items-center justify-between gap-2">
        <span className="flex min-w-0 items-center gap-2">
          {r.seen ? null : <Pill tone="warn">{t("userDrawer.reports.new")}</Pill>}
          <span className="truncate text-[13px] font-medium" title={r.agent}>
            {reportApp(r.app)}
          </span>
        </span>
        <time dateTime={r.at} title={dateTime(r.at)} className="num shrink-0 text-xs text-[var(--ink-500)]">
          {ago(r.at)}
        </time>
      </span>
      {device ? <span className="truncate text-xs text-[var(--ink-500)]">{device}</span> : null}
      {excerpt ? (
        <span className="line-clamp-2 text-[13px] whitespace-pre-line text-[var(--ink-700)] [overflow-wrap:anywhere]">{excerpt}</span>
      ) : (
        <span className="text-xs text-[var(--ink-500)]">{hidden ? t("userDrawer.reports.hiddenText") : t("userDrawer.reports.noText")}</span>
      )}
      <span className="num text-xs text-[var(--ink-500)]">{reportLogs(r.logs_size, r.logs_cut)}</span>
    </button>
  );
}
