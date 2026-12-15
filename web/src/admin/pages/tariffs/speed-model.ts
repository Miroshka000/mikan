// Pure draft models and validation for FUP and speed boost forms (tariffs and user overrides).
import type { Schemas } from "../../../api/client";
import { t } from "../../../i18n";
import { GiB } from "../../../lib/format";

export type FUPConfig = Schemas["FUPConfig"];
export type TariffBoostConfig = Schemas["TariffBoostConfig"];
type FUPScope = "all" | "main";

export type FUPTierDraft = { key: number; gb: string; speed: string };

export type FUPDraft = {
  enabled: boolean;
  window: string;
  hysteresis: string;
  cooldown: string;
  scope: FUPScope;
  tiers: FUPTierDraft[];
};

export type BoostDraft = {
  enabled: boolean;
  unlimited: boolean;
  speed: string;
  duration: string;
  volumeGb: string;
  excludeFup: boolean;
  onCreate: boolean;
  onRenew: boolean;
  onSwitch: boolean;
  onReset: boolean;
};

let nextTierKey = 0;

export const newFUPTier = (gb = "10", speed = "20"): FUPTierDraft => ({ key: nextTierKey++, gb, speed });

function roundGb(b: number): string {
  const gb = b / GiB;
  for (const digits of [2, 3, 4, 6]) {
    const v = Number(gb.toFixed(digits));
    if (Math.round(v * GiB) === b) return String(v);
  }
  return String(gb);
}

export function fupDraftOf(cfg: FUPConfig | null | undefined): FUPDraft {
  if (!cfg) {
    return {
      enabled: false,
      window: "60",
      hysteresis: "80",
      cooldown: "5",
      scope: "all",
      tiers: [newFUPTier("10", "20")],
    };
  }
  return {
    enabled: true,
    window: String(cfg.window_minutes || 60),
    hysteresis: String(cfg.hysteresis_percent ?? 80),
    cooldown: String(cfg.cooldown_minutes ?? 0),
    scope: cfg.scope === "main" ? "main" : "all",
    tiers: (cfg.tiers ?? []).map((x) => newFUPTier(roundGb(x.threshold_bytes), String(x.speed_mbps))),
  };
}

export function boostDraftOf(cfg: TariffBoostConfig | null | undefined): BoostDraft {
  if (!cfg) {
    return {
      enabled: false,
      unlimited: true,
      speed: "200",
      duration: "60",
      volumeGb: "",
      excludeFup: true,
      onCreate: true,
      onRenew: true,
      onSwitch: false,
      onReset: false,
    };
  }
  return {
    enabled: true,
    unlimited: !!cfg.unlimited,
    speed: cfg.speed_mbps ? String(cfg.speed_mbps) : "200",
    duration: cfg.duration_minutes ? String(cfg.duration_minutes) : "",
    volumeGb: cfg.volume_bytes ? roundGb(cfg.volume_bytes) : "",
    excludeFup: !!cfg.exclude_fup,
    onCreate: !!cfg.triggers?.on_create,
    onRenew: !!cfg.triggers?.on_renew,
    onSwitch: !!cfg.triggers?.on_switch,
    onReset: !!cfg.triggers?.on_reset,
  };
}

export function validateFUPDraft(d: FUPDraft, baseSpeed: number | null): { config?: FUPConfig; errors: Record<string, string> } {
  if (!d.enabled) return { errors: {} };
  const errors: Record<string, string> = {};
  const win = Number(d.window);
  const hyst = Number(d.hysteresis);
  const cool = Number(d.cooldown || "0");
  if (!Number.isInteger(win) || win < 5 || win > 1440) errors["fup.window_minutes"] = t("errors.api.bad_fup_window");
  if (!Number.isInteger(hyst) || hyst < 50 || hyst > 100) errors["fup.hysteresis_percent"] = t("errors.api.bad_fup_hysteresis");
  if (!Number.isInteger(cool) || cool < 0 || cool > 1440) errors["fup.cooldown_minutes"] = t("errors.api.bad_fup_cooldown");
  const tiers = validateFUPTiers(d.tiers, baseSpeed, errors);
  if (Object.keys(errors).length) return { errors };
  return {
    config: { window_minutes: win, hysteresis_percent: hyst, cooldown_minutes: cool, scope: d.scope, tiers },
    errors: {},
  };
}

function validateFUPTiers(list: FUPTierDraft[], baseSpeed: number | null, errors: Record<string, string>): FUPConfig["tiers"] {
  if (list.length === 0 || list.length > 10) {
    errors["fup.tiers"] = t("errors.api.bad_fup_tiers");
    return [];
  }
  const out: FUPConfig["tiers"] = [];
  for (let i = 0; i < list.length; i++) {
    const row = list[i]!;
    const gb = Number(row.gb.replace(",", "."));
    const sp = Number(row.speed);
    const bytesVal = Math.round(gb * GiB);
    if (!Number.isFinite(gb) || bytesVal < 1) {
      errors["fup.tiers"] = t("errors.api.bad_fup_threshold");
      break;
    }
    if (!Number.isInteger(sp) || sp < 1 || sp > 100000) {
      errors["fup.tiers"] = t("errors.api.bad_fup_speed");
      break;
    }
    if (baseSpeed != null && sp >= baseSpeed) {
      errors["fup.tiers"] = t("errors.api.fup_speed_not_below_base");
      break;
    }
    if (i > 0 && bytesVal <= out[i - 1]!.threshold_bytes) {
      errors["fup.tiers"] = t("errors.api.fup_thresholds_not_ascending");
      break;
    }
    if (i > 0 && sp >= out[i - 1]!.speed_mbps) {
      errors["fup.tiers"] = t("errors.api.fup_speeds_not_descending");
      break;
    }
    out.push({ threshold_bytes: bytesVal, speed_mbps: sp });
  }
  return out;
}

function checkBoostSpeed(d: BoostDraft, baseSpeed: number | null, errors: Record<string, string>): number {
  if (d.unlimited) return 0;
  const sp = Number(d.speed);
  if (!Number.isInteger(sp) || sp < 1 || sp > 100000) errors["boost.speed_mbps"] = t("errors.api.bad_boost_speed");
  else if (baseSpeed == null || sp <= baseSpeed) errors["boost.speed_mbps"] = t("errors.api.boost_speed_not_above_base");
  return sp;
}

function checkBoostBounds(d: BoostDraft, errors: Record<string, string>): { dur: number; volBytes: number } {
  const dur = d.duration.trim() === "" ? 0 : Number(d.duration);
  if (!Number.isInteger(dur) || dur < 0 || dur > 525600) errors["boost.duration_minutes"] = t("errors.api.bad_boost_duration");
  const volText = d.volumeGb.trim();
  const volGb = volText === "" ? 0 : Number(volText.replace(",", "."));
  const volBytes = volGb > 0 ? Math.round(volGb * GiB) : 0;
  if (volText !== "" && (!Number.isFinite(volGb) || volBytes < 1)) errors["boost.volume_bytes"] = t("errors.api.bad_boost_volume");
  if (dur === 0 && volBytes === 0) errors.boost = t("errors.api.boost_needs_bound");
  return { dur, volBytes };
}

export function validateBoostDraft(d: BoostDraft, baseSpeed: number | null): { config?: TariffBoostConfig; errors: Record<string, string> } {
  if (!d.enabled) return { errors: {} };
  const errors: Record<string, string> = {};
  const sp = checkBoostSpeed(d, baseSpeed, errors);
  const { dur, volBytes } = checkBoostBounds(d, errors);
  const hasTrigger = d.onCreate || d.onRenew || d.onSwitch || d.onReset;
  if (!hasTrigger) errors["boost.triggers"] = t("errors.api.boost_needs_trigger");
  if (Object.keys(errors).length) return { errors };
  return {
    config: {
      speed_mbps: sp,
      unlimited: d.unlimited,
      duration_minutes: dur || undefined,
      volume_bytes: volBytes || undefined,
      exclude_fup: d.excludeFup,
      triggers: { on_create: d.onCreate, on_renew: d.onRenew, on_switch: d.onSwitch, on_reset: d.onReset },
    },
    errors: {},
  };
}
