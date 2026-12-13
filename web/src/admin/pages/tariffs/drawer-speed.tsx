// Collapsible FUP and speed boost editors for tariffs (and reusable FUP tier editor for client cards).
import { ChevronRight, Plus, Trash2 } from "lucide-react";
import { SwitchRow } from "../../../components/switch";
import { Button, Field, Segmented } from "../../../components/ui";
import { t } from "../../../i18n";
import type { TariffEditor } from "./drawer-state";
import { newFUPTier, type FUPDraft } from "./speed-model";

/** Reusable FUP configuration fields (window, hysteresis, cooldown, scope, and tier rows). */
export function FUPConfigFields({
  value,
  onChange,
  errors,
  idPrefix,
}: {
  value: FUPDraft;
  onChange: (next: FUPDraft) => void;
  errors: Record<string, string>;
  idPrefix: string;
}) {
  const updateTier = (idx: number, patch: Partial<{ gb: string; speed: string }>) => {
    const tiers = value.tiers.map((row, i) => (i === idx ? { ...row, ...patch } : row));
    onChange({ ...value, tiers });
  };
  const removeTier = (idx: number) => onChange({ ...value, tiers: value.tiers.filter((_, i) => i !== idx) });
  const addTier = () => {
    const last = value.tiers[value.tiers.length - 1];
    const nextGb = last ? String(Math.max(1, Math.round((Number(last.gb.replace(",", ".")) || 10) * 2))) : "10";
    const nextSp = last ? String(Math.max(1, Math.round((Number(last.speed) || 20) / 2))) : "20";
    onChange({ ...value, tiers: [...value.tiers, newFUPTier(nextGb, nextSp)] });
  };

  return (
    <div className="flex flex-col gap-3">
      <div className="grid grid-cols-1 gap-x-3 sm:grid-cols-3">
        <Field label={t("tariffs.fup.window")} htmlFor={`${idPrefix}-fup-win`} error={errors["fup.window_minutes"]}>
          <input id={`${idPrefix}-fup-win`} className="input" inputMode="numeric" value={value.window} onChange={(e) => onChange({ ...value, window: e.target.value })} />
        </Field>
        <Field label={t("tariffs.fup.hysteresis")} htmlFor={`${idPrefix}-fup-hyst`} error={errors["fup.hysteresis_percent"]}>
          <input id={`${idPrefix}-fup-hyst`} className="input" inputMode="numeric" value={value.hysteresis} onChange={(e) => onChange({ ...value, hysteresis: e.target.value })} />
        </Field>
        <Field label={t("tariffs.fup.cooldown")} htmlFor={`${idPrefix}-fup-cool`} error={errors["fup.cooldown_minutes"]}>
          <input id={`${idPrefix}-fup-cool`} className="input" inputMode="numeric" value={value.cooldown} onChange={(e) => onChange({ ...value, cooldown: e.target.value })} />
        </Field>
      </div>
      <Field label={t("tariffs.fup.scope")}>
        <Segmented
          label={t("tariffs.fup.scope")}
          value={value.scope}
          onChange={(scope) => onChange({ ...value, scope })}
          options={[
            { value: "all", label: t("tariffs.fup.scopeAll") },
            { value: "main", label: t("tariffs.fup.scopeMain") },
          ]}
        />
      </Field>
      <Field label={t("tariffs.fup.tiers")} error={errors["fup.tiers"]}>
        <div className="flex flex-col gap-2">
          {value.tiers.map((row, idx) => (
            <div key={row.key} className="flex items-center gap-2">
              <label className="input-unit flex-1">
                <input
                  className="input"
                  inputMode="decimal"
                  aria-label={t("tariffs.fup.tierThreshold")}
                  value={row.gb}
                  onChange={(e) => updateTier(idx, { gb: e.target.value })}
                />
                <span>{t("units.gb")}</span>
              </label>
              <label className="input-unit flex-1">
                <input
                  className="input"
                  inputMode="numeric"
                  aria-label={t("tariffs.fup.tierSpeed")}
                  value={row.speed}
                  onChange={(e) => updateTier(idx, { speed: e.target.value })}
                />
                <span>{t("tariffs.mbps")}</span>
              </label>
              <button
                type="button"
                className="icon-btn"
                aria-label={t("tariffs.fup.removeTier")}
                disabled={value.tiers.length <= 1}
                onClick={() => removeTier(idx)}
              >
                <Trash2 size={15} />
              </button>
            </div>
          ))}
          {value.tiers.length < 10 ? (
            <div>
              <Button type="button" size="sm" variant="ghost" onClick={addTier}>
                <Plus size={14} aria-hidden /> {t("tariffs.fup.addTier")}
              </Button>
            </div>
          ) : null}
        </div>
      </Field>
    </div>
  );
}

/** Collapsible FUP section in the tariff drawer. */
export function TariffFUPSection({ ed }: { ed: TariffEditor }) {
  const { form, set, errors } = ed;
  const fup = form.fup;
  const hasErr = Object.keys(errors).some((k) => k.startsWith("fup"));
  const summary = fup.enabled ? t("tariffs.fup.summary", { min: fup.window || "60", n: fup.tiers.length }) : t("tariffs.fup.off");
  return (
    <details className="disclosure mb-4" open={fup.enabled || hasErr || undefined}>
      <summary>
        <ChevronRight size={16} aria-hidden />
        <span className="disclosure-title">{t("tariffs.fup.title")}</span>
        <span className="disclosure-sub truncate">{summary}</span>
      </summary>
      <div className="disclosure-body flex flex-col gap-3">
        <SwitchRow label={t("tariffs.fup.enable")} sub={t("tariffs.fup.enableSub")} checked={fup.enabled} onChange={(enabled) => set.fup({ ...fup, enabled })} />
        {fup.enabled ? <FUPConfigFields value={fup} onChange={set.fup} errors={errors} idPrefix="tariff" /> : null}
      </div>
    </details>
  );
}

/** Editable auto-boost fields (speed, duration/volume, FUP exclusion, triggers), shared by tariff and client editors. */
export function BoostConfigFields({
  value: b,
  onChange,
  errors,
  idPrefix,
}: {
  value: TariffEditor["form"]["boost"];
  onChange: (next: TariffEditor["form"]["boost"]) => void;
  errors: Record<string, string>;
  idPrefix: string;
}) {
  const patch = (p: Partial<typeof b>) => onChange({ ...b, ...p });
  return (
    <>
      <SwitchRow label={t("tariffs.boost.unlimited")} checked={b.unlimited} onChange={(unlimited) => patch({ unlimited })} />
      {!b.unlimited ? (
        <Field label={t("tariffs.boost.speed")} htmlFor={`${idPrefix}-boost-speed`} error={errors["boost.speed_mbps"]}>
          <label className="input-unit max-w-[180px]">
            <input id={`${idPrefix}-boost-speed`} className="input" inputMode="numeric" value={b.speed} onChange={(e) => patch({ speed: e.target.value })} />
            <span>{t("tariffs.mbps")}</span>
          </label>
        </Field>
      ) : null}
      <div className="grid grid-cols-1 gap-x-3 sm:grid-cols-2">
        <Field label={t("tariffs.boost.duration")} htmlFor={`${idPrefix}-boost-dur`} error={errors["boost.duration_minutes"] ?? errors.boost}>
          <input id={`${idPrefix}-boost-dur`} className="input" inputMode="numeric" value={b.duration} onChange={(e) => patch({ duration: e.target.value })} />
        </Field>
        <Field label={t("tariffs.boost.volume")} htmlFor={`${idPrefix}-boost-vol`} error={errors["boost.volume_bytes"]}>
          <label className="input-unit">
            <input id={`${idPrefix}-boost-vol`} className="input" inputMode="decimal" value={b.volumeGb} onChange={(e) => patch({ volumeGb: e.target.value })} />
            <span>{t("units.gb")}</span>
          </label>
        </Field>
      </div>
      <SwitchRow label={t("tariffs.boost.excludeFup")} checked={b.excludeFup} onChange={(excludeFup) => patch({ excludeFup })} />
      <Field label={t("tariffs.boost.triggers")} error={errors["boost.triggers"]}>
        <div className="grid grid-cols-2 gap-2 text-[13px]">
          <label className="flex items-center gap-2"><input type="checkbox" className="check" checked={b.onCreate} onChange={(e) => patch({ onCreate: e.target.checked })} /> {t("tariffs.boost.onCreate")}</label>
          <label className="flex items-center gap-2"><input type="checkbox" className="check" checked={b.onRenew} onChange={(e) => patch({ onRenew: e.target.checked })} /> {t("tariffs.boost.onRenew")}</label>
          <label className="flex items-center gap-2"><input type="checkbox" className="check" checked={b.onSwitch} onChange={(e) => patch({ onSwitch: e.target.checked })} /> {t("tariffs.boost.onSwitch")}</label>
          <label className="flex items-center gap-2"><input type="checkbox" className="check" checked={b.onReset} onChange={(e) => patch({ onReset: e.target.checked })} /> {t("tariffs.boost.onReset")}</label>
        </div>
      </Field>
    </>
  );
}

/** Collapsible tariff auto-boost section in the tariff drawer. */
export function TariffBoostSection({ ed }: { ed: TariffEditor }) {
  const { form, set, errors } = ed;
  const b = form.boost;
  const hasErr = Object.keys(errors).some((k) => k === "boost" || k.startsWith("boost."));
  const summary = b.enabled ? (b.unlimited ? t("tariffs.boost.summaryUnlimited") : t("tariffs.boost.summarySpeed", { n: b.speed || "—" })) : t("tariffs.boost.off");
  return (
    <details className="disclosure mb-4" open={b.enabled || hasErr || undefined}>
      <summary>
        <ChevronRight size={16} aria-hidden />
        <span className="disclosure-title">{t("tariffs.boost.title")}</span>
        <span className="disclosure-sub truncate">{summary}</span>
      </summary>
      <div className="disclosure-body flex flex-col gap-3">
        <SwitchRow label={t("tariffs.boost.enable")} sub={t("tariffs.boost.enableSub")} checked={b.enabled} onChange={(enabled) => set.boost({ ...b, enabled })} />
        {b.enabled ? <BoostConfigFields value={b} onChange={set.boost} errors={errors} idPrefix="t" /> : null}
      </div>
    </details>
  );
}
