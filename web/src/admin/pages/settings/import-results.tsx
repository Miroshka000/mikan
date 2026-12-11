import type { UseMutationResult } from "@tanstack/react-query";
import type { Schemas, Tariff } from "../../../api/client";
import { Select } from "../../../components/select";
import { Button, Field } from "../../../components/ui";
import { t, type Key } from "../../../i18n";
import { fieldErrors } from "../../../lib/fields";
import { money } from "../../../lib/format";

type Run = UseMutationResult<unknown, Error, void>;

/** A finished check of the panel's users: who comes over and who does not, and the plan they come onto. */
export function PreviewResult({
  preview,
  tariffs,
  tariff,
  setTariff,
  stale,
  run,
}: {
  preview: Schemas["Preview"];
  tariffs: Tariff[] | undefined;
  tariff: number | "";
  setTariff: (tariff: number | "") => void;
  stale: boolean;
  run: Run;
}) {
  const errors = fieldErrors(run.error);
  return (
    <div className="panel-soft mt-3 p-3 text-[13px]">
      <div className="font-medium">{t("settings.import.found", { total: preview.total, n: preview.new })}</div>
      <Names label="settings.import.taken" list={preview.taken} />
      {preview.on_hold ? <div className="mt-1 text-xs text-[var(--ink-500)]">{t("settings.import.onHold", { n: preview.on_hold })}</div> : null}
      <Names label="settings.import.noLink" list={preview.no_link} />
      <Names label="settings.import.invalid" list={preview.invalid} bad />
      <div className="banner warn my-2">{t("settings.import.notCarried")}</div>
      <Field label={t("settings.import.tariff")} htmlFor="imp-tariff" hint={t("settings.import.tariffHint")} error={errors.tariff_id}>
        <Select id="imp-tariff" className="input" value={tariff} onChange={(e) => setTariff(e.target.value ? Number(e.target.value) : "")}>
          <option value="">—</option>
          {(tariffs ?? []).map((tr) => (
            <option key={tr.id} value={tr.id}>
              {tr.name}
            </option>
          ))}
        </Select>
      </Field>
      {stale ? <div className="mb-2 text-xs text-[var(--berry-600)]">{t("settings.import.checkAgain")}</div> : null}
      <Button type="button" variant="primary" loading={run.isPending} disabled={stale || tariff === "" || preview.new === 0} onClick={() => run.mutate()}>
        {t("settings.import.run", { n: preview.new })}
      </Button>
    </div>
  );
}

/** A finished check of the bot: the accounts, balances and payments that come over. */
export function BotPreviewResult({ botPreview, stale, runBot }: { botPreview: Schemas["BotPreview"]; stale: boolean; runBot: Run }) {
  return (
    <div className="panel-soft mt-3 p-3 text-[13px]">
      <div className="font-medium">{t("settings.import.botFound", { total: botPreview.accounts, matched: botPreview.matched, links: botPreview.links })}</div>
      <Names label="settings.import.botOwned" list={botPreview.owned} />
      <Names label="settings.import.botUnmatched" list={botPreview.unmatched} bad />
      {botPreview.currency ? (
        <div className="mt-1 text-xs text-[var(--ink-500)]">{t("settings.import.botBalances", { n: botPreview.balances, amount: money(botPreview.balance_total, botPreview.currency) })}</div>
      ) : (
        <div className="banner warn my-2">{t("settings.import.botNoCurrency")}</div>
      )}
      {botPreview.carried ? <div className="mt-1 text-xs text-[var(--ink-500)]">{t("settings.import.botCarried", { n: botPreview.carried })}</div> : null}
      <div className="mt-1 mb-2 text-xs text-[var(--ink-500)]">{t("settings.import.botPayments", { n: botPreview.payments })}</div>
      {stale ? <div className="mb-2 text-xs text-[var(--berry-600)]">{t("settings.import.checkAgain")}</div> : null}
      <Button type="button" variant="primary" loading={runBot.isPending} disabled={stale || botPreview.accounts === 0} onClick={() => runBot.mutate()}>
        {t("settings.import.botRun")}
      </Button>
    </div>
  );
}

/** What an import of the bot brought over. */
export function BotReportResult({ botReport }: { botReport: Schemas["BotReport"] }) {
  return (
    <div className="panel-soft mt-3 p-3 text-[13px]">
      <div className="font-medium">
        {t("settings.import.botReport", { accounts: botReport.accounts, links: botReport.links, balances: botReport.balances, amount: money(botReport.balance_total, botReport.currency), payments: botReport.payments })}
      </div>
      <Names label="settings.import.botOwned" list={botReport.owned} />
      <Names label="settings.import.botFailed" list={botReport.failed} bad />
    </div>
  );
}

/** What an import of the panel's users brought over, and a warning while their old links do not open yet (linksOff). */
export function ReportResult({ report, linksOff }: { report: Schemas["Report"]; linksOff: boolean }) {
  return (
    <div className="panel-soft mt-3 p-3 text-[13px]">
      <div className="font-medium">{t("settings.import.report", { created: report.created, links: report.links })}</div>
      {linksOff ? <div className="banner warn mt-2">{t("settings.import.reportNext")}</div> : null}
      {report.skipped.count ? <div className="mt-1 text-xs text-[var(--ink-500)]">{t("settings.import.skipped", { n: report.skipped.count })}</div> : null}
      <Names label="settings.import.noLink" list={report.no_link} />
      <Names label="settings.import.failedUsers" list={report.failed} bad />
    </div>
  );
}

/** A long list of names: the first ones, and how many there are in all. */
function Names({ label, list, bad }: { label: Key; list: { names: string[]; count: number }; bad?: boolean }) {
  if (!list.count) return null;
  return (
    <div className={`mt-1 text-xs ${bad ? "text-[var(--berry-600)]" : "text-[var(--ink-500)]"}`}>
      {t(label, { n: list.count })}
      <ul className="mt-0.5">
        {list.names.slice(0, 10).map((x) => (
          <li key={x}>{x}</li>
        ))}
        {list.count > 10 ? <li>{t("settings.import.more", { n: list.count - 10 })}</li> : null}
      </ul>
    </div>
  );
}
