// Drawer to customize Dashboard cards (visibility + order), clock, timezone, and date format.
import { RotateCcw } from "lucide-react";
import { useMemo, useState } from "react";
import { Drawer } from "../../components/overlay";
import { Select } from "../../components/select";
import { SortableList } from "../../components/sortable";
import { Switch, SwitchRow } from "../../components/switch";
import { Button, Field, Segmented } from "../../components/ui";
import { t } from "../../i18n";
import { availableTimeZones, CLOCK_FORMATS, DATE_FORMATS, resetDisplayPrefs, setDisplayPrefs, useDisplayPrefs, type ClockFormat, type DateFormat } from "../../lib/display-prefs";
import { dateTime, formatClock, formatToday } from "../../lib/format";
import { resetDashboardLayout, setDashboardLayout, useDashboardLayout, type DashboardCardId } from "./dashboard-layout";

export function DashboardCustomizeDrawer({ open, onOpenChange }: { open: boolean; onOpenChange: (v: boolean) => void }) {
  const layout = useDashboardLayout();
  const prefs = useDisplayPrefs();
  const [now] = useState(() => new Date());
  const zones = useMemo(() => availableTimeZones(), []);

  const toggleCard = (id: DashboardCardId, shown: boolean) => {
    const hidden = shown ? layout.hidden.filter((x) => x !== id) : [...layout.hidden.filter((x) => x !== id), id];
    setDashboardLayout({ ...layout, hidden });
  };

  const resetAll = () => {
    resetDashboardLayout();
    resetDisplayPrefs();
  };

  const previewIso = now.toISOString();
  const clockPreview = formatClock(now);

  return (
    <Drawer
      open={open}
      onOpenChange={onOpenChange}
      layoutScroll
      title={t("dashboard.customize.title")}
      meta={t("dashboard.customize.sub")}
      footer={
        <div className="flex w-full items-center justify-between gap-2">
          <Button variant="ghost" onClick={resetAll}>
            <RotateCcw size={16} aria-hidden />
            {t("dashboard.customize.reset")}
          </Button>
          <Button variant="primary" onClick={() => onOpenChange(false)}>
            {t("common.close")}
          </Button>
        </div>
      }
    >
      <div className="flex flex-col gap-6 pt-5">
        <section>
          <h3 className="mb-1 text-[13px] font-semibold text-[var(--ink-900)]">{t("dashboard.customize.cards")}</h3>
          <p className="mb-3 text-xs text-[var(--ink-500)]">{t("dashboard.customize.cardsHint")}</p>
          <SortableList
            values={layout.order}
            onReorder={(order) => setDashboardLayout({ ...layout, order: order as DashboardCardId[] })}
            label={t("dashboard.customize.cards")}
            nameOf={(id) => t(`dashboard.customize.card.${id}`)}
          >
            {(id) => {
              const shown = !layout.hidden.includes(id);
              const label = t(`dashboard.customize.card.${id}`);
              return (
                <div className="flex items-center justify-between gap-3">
                  <span className={shown ? "text-[14px] font-medium text-[var(--ink-900)]" : "text-[14px] text-[var(--ink-400)]"}>{label}</span>
                  <Switch checked={shown} label={label} onChange={(v) => toggleCard(id, v)} />
                </div>
              );
            }}
          </SortableList>
        </section>

        <section className="flex flex-col gap-4 border-t border-[var(--hairline)] pt-5">
          <div>
            <h3 className="text-[13px] font-semibold text-[var(--ink-900)]">{t("dashboard.customize.time")}</h3>
            <p className="mt-0.5 text-xs text-[var(--ink-500)]">{t("dashboard.customize.timeHint")}</p>
          </div>

          <SwitchRow label={t("dashboard.customize.showClock")} sub={t("dashboard.customize.showClockSub")} checked={prefs.showClock} onChange={(showClock) => setDisplayPrefs({ showClock })} />

          <Field label={t("dashboard.customize.timeZone")} htmlFor="dash-tz">
            <Select id="dash-tz" className="input" value={prefs.timeZone} onChange={(e) => setDisplayPrefs({ timeZone: e.target.value })}>
              <option value="">{t("dashboard.customize.timeZoneBrowser")}</option>
              {zones.map((z) => (
                <option key={z} value={z}>
                  {z}
                </option>
              ))}
            </Select>
          </Field>

          <Field label={t("dashboard.customize.clockFormat")}>
            <Segmented
              label={t("dashboard.customize.clockFormat")}
              value={prefs.clockFormat}
              onChange={(clockFormat: ClockFormat) => setDisplayPrefs({ clockFormat })}
              block
              options={CLOCK_FORMATS.map((f) => ({ value: f, label: t(`dashboard.customize.clockFormats.${f}`) }))}
            />
          </Field>

          <Field label={t("dashboard.customize.dateFormat")}>
            <Select className="input" value={prefs.dateFormat} onChange={(e) => setDisplayPrefs({ dateFormat: e.target.value as DateFormat })} aria-label={t("dashboard.customize.dateFormat")}>
              {DATE_FORMATS.map((f) => (
                <option key={f} value={f}>
                  {t(`dashboard.customize.dateFormats.${f}`)}
                </option>
              ))}
            </Select>
          </Field>

          <div className="panel-soft rounded-2xl p-3 text-xs text-[var(--ink-600)]">
            <div className="font-medium text-[var(--ink-900)]">{t("dashboard.customize.preview")}</div>
            <div className="mt-1">
              {formatToday(now)} · {clockPreview} · {dateTime(previewIso)}
            </div>
          </div>
        </section>
      </div>
    </Drawer>
  );
}
