import { useAppReportSettings, useSaveAppReportSettings, type AppReportSettings } from "../../../api/app-reports";
import { errorText } from "../../../api/client";
import { CardHead } from "../../../components/layout";
import { SwitchRow } from "../../../components/switch";
import { useToast } from "../../../components/toast";
import { Button, Field, Pill, Segmented, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import { reportDayChoices } from "../user/reports-model";

const daysLabel = (n: number) => (n === 0 ? t("settings.appReports.off") : t("settings.appReports.days", { n }));

/**
 * The problem reports of mikan's own apps: how long they are kept (0: the apps send none, and
 * the kept ones go at the next sweep) and whether the admin is told of each. They have an
 * endpoint of their own, apart from the general settings.
 */
export function AppReportsCard() {
  const settings = useAppReportSettings();
  const save = useSaveAppReportSettings();
  const toast = useToast();
  const saved = settings.data;
  // The choice just made shows while it is saved; a refusal brings the saved one back.
  const shown = save.isPending ? save.variables : saved;
  const put = (next: AppReportSettings) =>
    save.mutate(next, {
      onSuccess: () => toast.ok(t("settings.saved")),
      onError: (e) => toast.error(errorText(e)),
    });
  return (
    <section className="card glass reveal" style={{ "--i": 3 } as React.CSSProperties} aria-labelledby="app-reports-title">
      <CardHead id="app-reports-title" title={t("settings.appReports.title")} sub={t("settings.appReports.sub")} aside={shown ? <Pill tone={shown.days ? "ok" : "off"}>{daysLabel(shown.days)}</Pill> : undefined} />
      {saved && shown ? (
        <ReportSettingsForm saved={saved} shown={shown} busy={save.isPending} onSave={put} />
      ) : settings.isError ? (
        <div className="banner err" role="alert">
          <span className="min-w-0 flex-1">{errorText(settings.error)}</span>
          <Button size="sm" variant="ghost" loading={settings.isFetching} onClick={() => void settings.refetch()}>
            {t("common.retry")}
          </Button>
        </div>
      ) : (
        <div className="flex flex-col gap-3" role="status" aria-label={t("common.loading")}>
          <Skeleton style={{ height: 72, borderRadius: 12 }} />
          <Skeleton style={{ height: 56, borderRadius: 12 }} />
        </div>
      )}
    </section>
  );
}

/** The two settings; each change saves both. saved gives the choices, shown what is picked. */
function ReportSettingsForm({ saved, shown, busy, onSave }: { saved: AppReportSettings; shown: AppReportSettings; busy: boolean; onSave: (next: AppReportSettings) => void }) {
  return (
    <>
      <Field label={t("settings.appReports.keep")} hint={shown.days === 0 ? t("settings.appReports.offHint") : t("settings.appReports.hint")}>
        <Segmented
          label={t("settings.appReports.keep")}
          value={String(shown.days)}
          options={reportDayChoices(saved.days).map((n) => ({ value: String(n), label: daysLabel(n) }))}
          disabled={busy}
          onChange={(v) => {
            if (Number(v) !== shown.days) onSave({ days: Number(v), notify: shown.notify });
          }}
        />
      </Field>
      <SwitchRow
        className="border-t border-[var(--hairline)]"
        label={t("settings.appReports.notify")}
        sub={shown.days === 0 ? t("settings.appReports.notifyOffSub") : t("settings.appReports.notifySub")}
        checked={shown.notify}
        disabled={busy || shown.days === 0}
        onChange={(v) => onSave({ days: shown.days, notify: v })}
      />
    </>
  );
}
