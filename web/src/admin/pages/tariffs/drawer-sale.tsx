// How a tariff is sold, in its form: on sale or not, its prices, the terms after the first and
// the devices bought over its limit while selling is on; and its price label in the panel.
import { Plus, X } from "lucide-react";
import { SwitchRow } from "../../../components/switch";
import { Button, Field } from "../../../components/ui";
import { t } from "../../../i18n";
import type { TariffEditor } from "./drawer-state";
import { newTerm, type ExtraTerm } from "./model";

type Props = { ed: TariffEditor };

/** The sale of the tariff, while selling is on, and its price label. */
export function SaleSection({ ed }: Props) {
  const { form, set, selling } = ed;
  const { price } = form;
  return (
    <div className="border-t border-[var(--hairline)] pt-4" role="group" aria-label={t("tariffs.sale")}>
      {selling ? <SaleFields ed={ed} /> : null}
      <Field label={t("tariffs.price")} htmlFor="t-price" hint={t("tariffs.priceHint")}>
        <input id="t-price" className="input" value={price} onChange={(e) => set.price(e.target.value)} maxLength={40} placeholder={t("tariffs.pricePlaceholder")} />
      </Field>
    </div>
  );
}

/** On sale or not, the first term's prices, the terms after it and the devices bought over the limit. */
function SaleFields({ ed }: Props) {
  const { form, set, errors } = ed;
  const { onSale, stars, rub, more, term, devicesUnlimited } = form;
  return (
    <>
      <SwitchRow className="mb-3 py-0" title={t("tariffs.sale")} label={t("tariffs.onSale")} sub={t("tariffs.saleSub")} checked={onSale} onChange={set.onSale} />
      {errors.on_sale ? (
        <p className="mb-3 text-xs text-[var(--berry-600)]" role="alert">
          {errors.on_sale}
        </p>
      ) : null}
      <div className="grid gap-x-3 sm:grid-cols-2">
        <Field label={t("tariffs.priceStars")} htmlFor="t-stars" hint={t("tariffs.priceStarsHint")} error={errors.price_stars}>
          <div className="flex items-center gap-2">
            <input id="t-stars" className="input max-w-[140px]" inputMode="numeric" value={stars} onChange={(e) => set.stars(e.target.value)} placeholder="150" aria-invalid={!!errors.price_stars} />
            <span className="text-[var(--ink-500)]">⭐</span>
          </div>
        </Field>
        <Field label={t("tariffs.priceRub")} htmlFor="t-rub" hint={t("tariffs.priceRubHint")} error={errors.price_rub}>
          <div className="flex items-center gap-2">
            <input id="t-rub" className="input max-w-[140px]" inputMode="decimal" value={rub} onChange={(e) => set.rub(e.target.value)} placeholder="199" aria-invalid={!!errors.price_rub} />
            <span className="text-[var(--ink-500)]">₽</span>
          </div>
        </Field>
      </div>
      <MoreTerms value={more} onChange={set.more} toDay={term === "day"} errors={errors} />
      {devicesUnlimited ? null : <ExtraDevicesFields ed={ed} />}
    </>
  );
}

/** One more device bought in the bot: how many a subscription may buy, the price of one, and whether that is for 30 days and goes by the days of the term. */
function ExtraDevicesFields({ ed }: Props) {
  const { form, set, errors } = ed;
  const { devMax, devStars, devRub, devByDays } = form;
  return (
    <div className="mb-4" role="group" aria-label={t("tariffs.extraDevices.title")}>
      <div className="text-[13px] font-semibold">{t("tariffs.extraDevices.title")}</div>
      <div className="mb-2 text-xs text-[var(--ink-500)]">{t("tariffs.extraDevices.sub")}</div>
      <div className="grid gap-x-3 sm:grid-cols-3">
        <Field label={t("tariffs.extraDevices.max")} htmlFor="t-dev-max" error={errors["extra_devices.max"]}>
          <input id="t-dev-max" className="input max-w-[100px]" inputMode="numeric" value={devMax} onChange={(e) => set.devMax(e.target.value)} aria-invalid={!!errors["extra_devices.max"]} />
        </Field>
        <Field label={t("tariffs.extraDevices.stars")} htmlFor="t-dev-stars" error={errors["extra_devices.price_stars"]}>
          <div className="flex items-center gap-2">
            <input id="t-dev-stars" className="input max-w-[120px]" inputMode="numeric" value={devStars} onChange={(e) => set.devStars(e.target.value)} placeholder="40" aria-invalid={!!errors["extra_devices.price_stars"]} />
            <span className="text-[var(--ink-500)]">⭐</span>
          </div>
        </Field>
        <Field label={t("tariffs.extraDevices.rub")} htmlFor="t-dev-rub" error={errors["extra_devices.price_rub"]}>
          <div className="flex items-center gap-2">
            <input id="t-dev-rub" className="input max-w-[120px]" inputMode="decimal" value={devRub} onChange={(e) => set.devRub(e.target.value)} placeholder="49" aria-invalid={!!errors["extra_devices.price_rub"]} />
            <span className="text-[var(--ink-500)]">₽</span>
          </div>
        </Field>
      </div>
      <SwitchRow className="py-0" label={t("tariffs.extraDevices.byDays")} sub={t("tariffs.extraDevices.byDaysSub")} checked={devByDays} onChange={set.devByDays} />
    </div>
  );
}

/** A field of a term after the first that its row edits. */
type TermField = "days" | "stars" | "rub";

/** The terms a tariff is sold for after its first: each its own days (or months up to the
 * billing day) and prices. The bot and the Mini App let the buyer pick one. */
function MoreTerms({ value, onChange, toDay, errors }: { value: ExtraTerm[]; onChange: (v: ExtraTerm[]) => void; toDay: boolean; errors: Record<string, string> }) {
  const set = (i: number, k: TermField, v: string) => onChange(value.map((m, j) => (j === i ? { ...m, [k]: v } : m)));
  return (
    <div className="mb-4" role="group" aria-label={t("tariffs.moreTerms")}>
      <div className="text-[13px] font-semibold">{t("tariffs.moreTerms")}</div>
      <div className="mb-2 text-xs text-[var(--ink-500)]">{t("tariffs.moreTermsSub")}</div>
      {value.map((m, i) => (
        <TermRow key={m.key} term={m} i={i} toDay={toDay} errors={errors} onEdit={(k, v) => set(i, k, v)} onRemove={() => onChange(value.filter((_, j) => j !== i))} />
      ))}
      {value.length < 11 ? (
        <Button type="button" size="sm" variant="ghost" onClick={() => onChange([...value, newTerm()])}>
          <Plus size={16} aria-hidden /> {t("tariffs.addTerm")}
        </Button>
      ) : null}
    </div>
  );
}

/** The term after the first at i, in its row: its days (or months), its prices, its removal and the first refusal of its fields. */
function TermRow({ term, i, toDay, errors, onEdit, onRemove }: { term: ExtraTerm; i: number; toDay: boolean; errors: Record<string, string>; onEdit: (k: TermField, v: string) => void; onRemove: () => void }) {
  const at = `terms[${i + 1}]`;
  const err = errors[`${at}.days`] ?? errors[`${at}.price_stars`] ?? errors[`${at}.price_rub`];
  return (
    <div className="mb-2">
      <div className="grid grid-cols-[1fr_1fr_1fr_auto] items-center gap-2">
        <label className="input-unit min-w-0">
          <input
            className="input num"
            inputMode="numeric"
            value={term.days}
            onChange={(e) => onEdit("days", e.target.value)}
            aria-label={t(toDay ? "tariffs.termMonthsLabel" : "tariffs.termDaysLabel", { n: i + 2 })}
            aria-invalid={!!errors[`${at}.days`]}
          />
          <span>{t(toDay ? "tariffs.monthsShort" : "tariffs.daysShort")}</span>
        </label>
        <label className="input-unit min-w-0">
          <input className="input num" inputMode="numeric" value={term.stars} onChange={(e) => onEdit("stars", e.target.value)} aria-label={t("tariffs.priceStars")} aria-invalid={!!errors[`${at}.price_stars`]} />
          <span>⭐</span>
        </label>
        <label className="input-unit min-w-0">
          <input className="input num" inputMode="decimal" value={term.rub} onChange={(e) => onEdit("rub", e.target.value)} aria-label={t("tariffs.priceRub")} aria-invalid={!!errors[`${at}.price_rub`]} />
          <span>₽</span>
        </label>
        <button type="button" className="icon-btn" aria-label={t("tariffs.removeTerm")} onClick={onRemove}>
          <X size={16} />
        </button>
      </div>
      {err ? (
        <p className="mt-1 text-xs text-[var(--berry-600)]" role="alert">
          {err}
        </p>
      ) : null}
    </div>
  );
}
