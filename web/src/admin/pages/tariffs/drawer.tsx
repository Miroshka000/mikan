// The form of a tariff: what it gives, its terms and prices, what it includes, and what a
// buyer sees of it in the bot.
import type { Tariff } from "../../../api/client";
import { Drawer, DrawerFooter } from "../../../components/overlay";
import { SwitchRow } from "../../../components/switch";
import { Field, Segmented } from "../../../components/ui";
import { t } from "../../../i18n";
import { days, months } from "../../../lib/format";
import { ResetPicker } from "../reset-picker";
import { renewsTraffic } from "../reset-rules";
import { DeviceModePicker } from "../user/device-mode";
import { ContentsSection } from "./drawer-contents";
import { SaleSection } from "./drawer-sale";
import { TariffBoostSection, TariffFUPSection } from "./drawer-speed";
import { useTariffEditor, type TariffEditor } from "./drawer-state";
import { DESCRIPTION_MAX, monthlyResetDay, termEnds } from "./model";

type Props = { ed: TariffEditor };

/** A new tariff, or one to change: mounted anew at each opening (useRecordDrawer), its form starts from tariff. */
export function TariffDrawer({ tariff, open, onClose, onClosed }: { tariff: Tariff | "new"; open: boolean; onClose: () => void; onClosed: () => void }) {
  const saved = tariff === "new" ? null : tariff;
  const ed = useTariffEditor(saved, onClose);
  return (
    <Drawer
      open={open}
      onOpenChange={(v) => !v && onClose()}
      onClosed={onClosed}
      title={saved ? t("users.colTariff") : t("tariffs.new")}
      meta={t("tariffs.drawerMeta")}
      footer={
        <DrawerFooter form="tariff-form" onCancel={onClose} loading={ed.save.isPending}>
          {t("common.save")}
        </DrawerFooter>
      }
    >
      <form id="tariff-form" onSubmit={ed.submit} className="pt-5" noValidate>
        <NameFields ed={ed} />
        <TrafficField ed={ed} />
        <TermFields ed={ed} />
        <DeviceFields ed={ed} />
        <SpeedField ed={ed} />
        <TariffFUPSection ed={ed} />
        <TariffBoostSection ed={ed} />
        <PeriodFields ed={ed} />
        <ContentsSection ed={ed} />
        <SaleSection ed={ed} />
      </form>
    </Drawer>
  );
}

/** What the tariff is called, and the words the buyer reads of it under its limits. */
function NameFields({ ed }: Props) {
  const { form, set, errors } = ed;
  const { name, description } = form;
  return (
    <>
      <Field label={t("tariffs.name")} htmlFor="t-name" error={errors.name}>
        <input id="t-name" className="input" value={name} onChange={(e) => set.name(e.target.value)} maxLength={60} placeholder={t("tariffs.namePlaceholder")} autoFocus />
      </Field>
      <Field
        label={t("tariffs.description")}
        htmlFor="t-description"
        hint={
          <>
            {t("tariffs.descriptionHint")} <span className="num">{[...description.trim()].length}/{DESCRIPTION_MAX}</span>
          </>
        }
        error={errors.description}
      >
        <textarea id="t-description" className="input min-h-[96px]" rows={3} value={description} onChange={(e) => set.description(e.target.value)} placeholder={t("tariffs.descriptionPlaceholder")} aria-invalid={!!errors.description} />
      </Field>
    </>
  );
}

/** The traffic a period gives, or no limit. */
function TrafficField({ ed }: Props) {
  const { form, set, errors } = ed;
  const { gb, unlimited } = form;
  return (
    <Field label={t("tariffs.trafficPerPeriod")} htmlFor="t-gb" error={errors.traffic_limit}>
      <div className="flex items-center gap-2">
        <input id="t-gb" className="input max-w-[140px]" inputMode="decimal" value={unlimited ? "" : gb} disabled={unlimited} onChange={(e) => set.gb(e.target.value)} aria-invalid={!!errors.traffic_limit} />
        <span className="text-[var(--ink-500)]">{t("units.gb")}</span>
        <label className="ml-auto flex items-center gap-2 text-[13px]">
          <input type="checkbox" className="check" checked={unlimited} onChange={(e) => set.unlimited(e.target.checked)} /> {t("users.unlimited")}
        </label>
      </div>
    </Field>
  );
}

/** The first term: days, or months up to a billing day; and whether a term with an end waits for the first connection. */
function TermFields({ ed }: Props) {
  const { form, set, errors } = ed;
  const { duration, term, monthsN, billingDay, waits } = form;
  // A term with an end is one a subscription can wait to start.
  const ends = termEnds(form);
  return (
    <>
      <Field label={t("users.colExpiry")} htmlFor={term === "day" ? "t-months" : "t-days"} hint={term === "day" ? t("tariffs.monthsHint") : t("tariffs.durationHint")} error={errors.duration_days}>
        <Segmented
          label={t("tariffs.termKind")}
          value={term}
          onChange={set.term}
          options={[
            { value: "days", label: t("tariffs.termDays") },
            { value: "day", label: t("tariffs.termToDate") },
          ]}
        />
        {term === "day" ? (
          <div className="mt-2 flex flex-wrap items-center gap-2">
            <input id="t-months" className="input max-w-[80px]" inputMode="numeric" value={monthsN} onChange={(e) => set.monthsN(e.target.value)} aria-invalid={!!errors.duration_days} />
            {[1, 3, 6, 12].map((n) => (
              <button key={n} type="button" className="chip-btn" onClick={() => set.monthsN(String(n))}>
                {n === 12 ? t("userDrawer.year") : months(n)}
              </button>
            ))}
          </div>
        ) : (
          <div className="mt-2 flex flex-wrap items-center gap-2">
            <input id="t-days" className="input max-w-[100px]" inputMode="numeric" value={duration} onChange={(e) => set.duration(e.target.value)} aria-invalid={!!errors.duration_days} />
            {[3, 7, 30, 90, 365].map((n) => (
              <button key={n} type="button" className="chip-btn" onClick={() => set.duration(String(n))}>
                {n === 365 ? t("userDrawer.year") : days(n)}
              </button>
            ))}
          </div>
        )}
      </Field>
      {ends ? <SwitchRow className="mb-4 py-0" label={t("tariffs.waits")} sub={t("tariffs.waitsSub")} checked={waits} onChange={set.waits} /> : null}
      {term === "day" ? (
        <Field label={t("tariffs.billingDay")} htmlFor="t-bday" hint={t("tariffs.billingDayHint")} error={errors.billing_day}>
          <div className="flex items-center gap-2">
            <input id="t-bday" className="input max-w-[100px]" inputMode="numeric" value={billingDay} onChange={(e) => set.billingDay(e.target.value)} aria-invalid={!!errors.billing_day} />
            <span className="text-[var(--ink-500)]">{t("tariffs.dayOfEveryMonth")}</span>
          </div>
        </Field>
      ) : null}
    </>
  );
}

/** How many devices a subscription has at once, how they are counted, and optional concurrent IP cap. */
function DeviceFields({ ed }: Props) {
  const { form, set, errors } = ed;
  const { devices, devicesUnlimited, deviceMode, ipLimit, ipLimitUnlimited } = form;
  return (
    <>
      <Field label={t("tariffs.devicesAtOnce")} htmlFor="t-dev" error={errors.device_limit}>
        <div className="flex items-center gap-2">
          <input id="t-dev" className="input max-w-[100px]" inputMode="numeric" value={devicesUnlimited ? "" : devices} disabled={devicesUnlimited} onChange={(e) => set.devices(e.target.value)} />
          <label className="ml-auto flex items-center gap-2 text-[13px]">
            <input type="checkbox" className="check" checked={devicesUnlimited} onChange={(e) => set.devicesUnlimited(e.target.checked)} /> {t("users.unlimited")}
          </label>
        </div>
      </Field>
      {devicesUnlimited ? null : (
        <Field label={t("deviceMode.label")}>
          <DeviceModePicker value={deviceMode} onChange={set.deviceMode} />
        </Field>
      )}
      {deviceMode === "bound" ? (
        <Field label={t("tariffs.ipLimit")} htmlFor="t-ip-limit" hint={t("tariffs.ipLimitHint")} error={errors.ip_limit}>
          <div className="flex items-center gap-2">
            <input
              id="t-ip-limit"
              className="input max-w-[100px]"
              inputMode="numeric"
              value={ipLimitUnlimited ? "" : ipLimit}
              disabled={ipLimitUnlimited}
              onChange={(e) => set.ipLimit(e.target.value)}
              aria-invalid={!!errors.ip_limit}
            />
            <label className="ml-auto flex items-center gap-2 text-[13px]">
              <input type="checkbox" className="check" checked={ipLimitUnlimited} onChange={(e) => set.ipLimitUnlimited(e.target.checked)} /> {t("users.unlimited")}
            </label>
          </div>
        </Field>
      ) : null}
    </>
  );
}

/** The speed in each direction, or no limit. */
function SpeedField({ ed }: Props) {
  const { form, set, errors } = ed;
  const { speed, speedUnlimited } = form;
  return (
    <Field label={t("tariffs.speed")} htmlFor="t-speed" hint={t("tariffs.speedHint")} error={errors.speed_limit}>
      <div className="flex items-center gap-2">
        <label className="input-unit max-w-[160px] flex-1">
          <input id="t-speed" className="input" inputMode="numeric" value={speedUnlimited ? "" : speed} disabled={speedUnlimited} onChange={(e) => set.speed(e.target.value)} aria-invalid={!!errors.speed_limit} />
          <span>{t("tariffs.mbps")}</span>
        </label>
        <label className="ml-auto flex items-center gap-2 text-[13px]">
          <input type="checkbox" className="check" checked={speedUnlimited} onChange={(e) => set.speedUnlimited(e.target.checked)} /> {t("users.unlimited")}
        </label>
      </div>
    </Field>
  );
}

/** What a new period does with the traffic: when it is reset, and whether what is left carries over. */
function PeriodFields({ ed }: Props) {
  const { form, set, draft } = ed;
  const { unlimited, reset, carry } = form;
  // When to reset is asked while a period has traffic to give anew: the main traffic with a
  // limit, or a group with a limit of its own (with the main traffic unlimited, only these).
  const renews = renewsTraffic(draft);
  return (
    <>
      {renews ? (
        <Field label={t("tariffs.whenReset")} hint={unlimited ? t("tariffs.whenResetGroupsHint") : t("tariffs.whenResetHint")}>
          <ResetPicker value={reset} onChange={set.reset} billingDay={monthlyResetDay(form)} />
        </Field>
      ) : null}
      {!unlimited ? (
        <Field label={t("tariffs.carry")} hint={t("tariffs.carryHint")}>
          <Segmented
            label={t("tariffs.carry")}
            value={carry}
            onChange={set.carry}
            options={[
              { value: "inherit", label: t("tariffs.carryInherit") },
              { value: "on", label: t("tariffs.carryOn") },
              { value: "off", label: t("tariffs.carryOff") },
            ]}
          />
        </Field>
      ) : null}
    </>
  );
}
