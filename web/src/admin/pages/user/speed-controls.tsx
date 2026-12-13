// Live speed status (normal / FUP / boost), manual boost grant/revoke, and per-client FUP and auto-boost overrides.
import { ChevronRight, Zap } from "lucide-react";
import { useState } from "react";
import { errorText, type User } from "../../../api/client";
import { userActions, useUserMutation } from "../../../api/hooks";
import { SwitchRow } from "../../../components/switch";
import { useToast } from "../../../components/toast";
import { Button, Field, Pill, Segmented } from "../../../components/ui";
import { t } from "../../../i18n";
import { bytes, dateTime, GiB } from "../../../lib/format";
import { BoostConfigFields, FUPConfigFields } from "../tariffs/drawer-speed";
import { boostDraftOf, fupDraftOf, validateBoostDraft, validateFUPDraft, type BoostDraft, type FUPDraft } from "../tariffs/speed-model";

/** Displays effective speed, FUP window usage, active boost controls, and client overrides. */
export function UserSpeedControls({ u }: { u: User }) {
  return (
    <div className="mt-3 flex flex-col gap-3">
      <SpeedStatusCard u={u} />
      <ManualBoostDisclosure u={u} />
      <ClientFUPDisclosure u={u} />
      <ClientBoostDisclosure u={u} />
    </div>
  );
}

function SpeedStatusCard({ u }: { u: User }) {
  const toast = useToast();
  const revoke = useUserMutation(userActions.revokeBoost);
  const st = u.speed_state;
  const speedText = st.effective_mbps != null ? t("tariffs.speedShort", { n: st.effective_mbps }) : t("userDrawer.speedStatus.unlimited");
  const tone = st.mode === "boost" ? "ok" : st.mode === "fup" ? "warn" : "off";
  const modeLabel =
    st.mode === "boost"
      ? t("userDrawer.speedStatus.modeBoost")
      : st.mode === "fup" && st.fup_tier != null
        ? t("userDrawer.speedStatus.modeFup", { n: st.fup_tier + 1 })
        : t("userDrawer.speedStatus.modeNormal");

  return (
    <div className="panel-soft flex flex-col gap-2 p-3 text-xs">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <Pill tone={tone}>{modeLabel}</Pill>
          <span className="font-medium text-[var(--ink-900)]">{t("userDrawer.speedStatus.effective", { speed: speedText })}</span>
        </div>
        {st.boost ? (
          <Button
            size="sm"
            variant="ghost"
            loading={revoke.isPending}
            onClick={() =>
              revoke.mutate(u.id, {
                onSuccess: () => toast.ok(t("userDrawer.speedStatus.boostRevoked")),
                onError: (e) => toast.error(errorText(e)),
              })
            }
          >
            {t("userDrawer.speedStatus.revokeBoost")}
          </Button>
        ) : null}
      </div>
      {st.fup_window_minutes > 0 ? (
        <div className="text-[var(--ink-500)]">{t("userDrawer.speedStatus.fupUsed", { min: st.fup_window_minutes, used: bytes(st.fup_window_used) })}</div>
      ) : null}
      {st.boost ? (
        <div className="flex flex-wrap gap-x-3 gap-y-1 text-[var(--ink-600)]">
          <span>{st.boost.source === "manual" ? t("userDrawer.speedStatus.boostSourceManual") : t("userDrawer.speedStatus.boostSourceTariff")}</span>
          {st.boost.expires_at ? <span>{t("userDrawer.speedStatus.boostUntil", { date: dateTime(st.boost.expires_at) })}</span> : null}
          {st.boost.remaining_bytes != null ? <span>{t("userDrawer.speedStatus.boostLeft", { bytes: bytes(st.boost.remaining_bytes) })}</span> : null}
        </div>
      ) : null}
    </div>
  );
}

function ManualBoostDisclosure({ u }: { u: User }) {
  const toast = useToast();
  const grant = useUserMutation(userActions.grantBoost);
  const [unlimited, setUnlimited] = useState(true);
  const [speed, setSpeed] = useState(String((u.speed_limit ?? 100) * 2));
  const [duration, setDuration] = useState("60");
  const [volumeGb, setVolumeGb] = useState("");
  const [excludeFup, setExcludeFup] = useState(true);

  const submit = () => {
    let speedMbps = 0;
    if (!unlimited) {
      speedMbps = Number(speed.trim());
      if (!Number.isInteger(speedMbps) || speedMbps < 1 || speedMbps > 100000) {
        toast.error(t("errors.api.bad_boost_speed"));
        return;
      }
    }
    const durText = duration.trim();
    let dur: number | undefined;
    if (durText !== "") {
      dur = Number(durText);
      if (!Number.isInteger(dur) || dur < 1 || dur > 525600) {
        toast.error(t("errors.api.bad_boost_duration"));
        return;
      }
    }
    const volText = volumeGb.trim();
    let vol: number | undefined;
    if (volText !== "") {
      const volNum = Number(volText.replace(",", "."));
      vol = Math.round(volNum * GiB);
      if (!Number.isFinite(volNum) || volNum <= 0 || vol < 1) {
        toast.error(t("errors.api.bad_boost_volume"));
        return;
      }
    }
    if (dur === undefined && vol === undefined) {
      toast.error(t("errors.api.boost_needs_bound"));
      return;
    }
    grant.mutate(
      {
        id: u.id,
        body: {
          unlimited,
          speed_mbps: speedMbps,
          duration_minutes: dur,
          volume_bytes: vol,
          exclude_fup: excludeFup,
        },
      },
      {
        onSuccess: () => toast.ok(t("userDrawer.speedStatus.boostGranted")),
        onError: (e) => toast.error(errorText(e)),
      },
    );
  };

  return (
    <details className="disclosure">
      <summary>
        <ChevronRight size={16} aria-hidden />
        <Zap size={14} aria-hidden />
        <span className="disclosure-title">{t("userDrawer.speedStatus.grantBoostTitle")}</span>
      </summary>
      <div className="disclosure-body flex flex-col gap-3">
        <SwitchRow label={t("tariffs.boost.unlimited")} checked={unlimited} onChange={setUnlimited} />
        {!unlimited ? (
          <Field label={t("tariffs.boost.speed")} htmlFor={`u-boost-speed-${u.id}`}>
            <label className="input-unit max-w-[180px]">
              <input id={`u-boost-speed-${u.id}`} className="input" inputMode="numeric" value={speed} onChange={(e) => setSpeed(e.target.value)} />
              <span>{t("tariffs.mbps")}</span>
            </label>
          </Field>
        ) : null}
        <div className="grid grid-cols-1 gap-x-3 sm:grid-cols-2">
          <Field label={t("tariffs.boost.duration")} htmlFor={`u-boost-dur-${u.id}`}>
            <input id={`u-boost-dur-${u.id}`} className="input" inputMode="numeric" value={duration} onChange={(e) => setDuration(e.target.value)} />
          </Field>
          <Field label={t("tariffs.boost.volume")} htmlFor={`u-boost-vol-${u.id}`}>
            <label className="input-unit">
              <input id={`u-boost-vol-${u.id}`} className="input" inputMode="decimal" value={volumeGb} onChange={(e) => setVolumeGb(e.target.value)} />
              <span>{t("units.gb")}</span>
            </label>
          </Field>
        </div>
        <SwitchRow label={t("tariffs.boost.excludeFup")} checked={excludeFup} onChange={setExcludeFup} />
        <div>
          <Button size="sm" variant="primary" loading={grant.isPending} onClick={submit}>
            {t("userDrawer.speedStatus.grantBoostAction")}
          </Button>
        </div>
      </div>
    </details>
  );
}

function ClientFUPDisclosure({ u }: { u: User }) {
  const fupKey = JSON.stringify(u.fup);
  const summary =
    u.fup.mode === "inherit"
      ? t("userDrawer.speedStatus.fupInherit")
      : u.fup.mode === "off"
        ? t("userDrawer.speedStatus.fupOff")
        : t("userDrawer.speedStatus.fupCustom");

  return (
    <details className="disclosure">
      <summary>
        <ChevronRight size={16} aria-hidden />
        <span className="disclosure-title">{t("userDrawer.speedStatus.fupTitle")}</span>
        <span className="disclosure-sub truncate">{summary}</span>
      </summary>
      <ClientFUPBody key={fupKey} u={u} />
    </details>
  );
}

function ClientFUPBody({ u }: { u: User }) {
  const toast = useToast();
  const update = useUserMutation(userActions.update);
  const [mode, setMode] = useState<"inherit" | "off" | "custom">(u.fup.mode);
  const [draft, setDraft] = useState<FUPDraft>(() => ({ ...fupDraftOf(u.fup.fup), enabled: true }));
  const [errors, setErrors] = useState<Record<string, string>>({});

  const save = () => {
    if (mode === "custom") {
      const res = validateFUPDraft({ ...draft, enabled: true }, u.speed_limit ?? null);
      if (Object.keys(res.errors).length) {
        setErrors(res.errors);
        return;
      }
      setErrors({});
      update.mutate(
        { id: u.id, body: { fup: { mode: "custom", fup: res.config } } },
        { onSuccess: () => toast.ok(t("userDrawer.speedStatus.fupSaved")), onError: (e) => toast.error(errorText(e)) },
      );
      return;
    }
    setErrors({});
    update.mutate(
      { id: u.id, body: { fup: { mode } } },
      { onSuccess: () => toast.ok(t("userDrawer.speedStatus.fupSaved")), onError: (e) => toast.error(errorText(e)) },
    );
  };

  return (
    <div className="disclosure-body flex flex-col gap-3">
      <Segmented
        label={t("userDrawer.speedStatus.fupTitle")}
        value={mode}
        onChange={setMode}
        options={[
          { value: "inherit", label: t("userDrawer.speedStatus.fupInherit") },
          { value: "off", label: t("userDrawer.speedStatus.fupOff") },
          { value: "custom", label: t("userDrawer.speedStatus.fupCustom") },
        ]}
      />
      {mode === "custom" ? <FUPConfigFields value={draft} onChange={setDraft} errors={errors} idPrefix={`user-${u.id}`} /> : null}
      <div>
        <Button size="sm" variant="primary" loading={update.isPending} onClick={save}>
          {t("common.save")}
        </Button>
      </div>
    </div>
  );
}

function ClientBoostDisclosure({ u }: { u: User }) {
  const boostKey = JSON.stringify(u.boost);
  const summary =
    u.boost.mode === "inherit"
      ? t("userDrawer.speedStatus.fupInherit")
      : u.boost.mode === "off"
        ? t("userDrawer.speedStatus.fupOff")
        : t("userDrawer.speedStatus.fupCustom");

  return (
    <details className="disclosure">
      <summary>
        <ChevronRight size={16} aria-hidden />
        <span className="disclosure-title">{t("userDrawer.speedStatus.boostTitle")}</span>
        <span className="disclosure-sub truncate">{summary}</span>
      </summary>
      <ClientBoostBody key={boostKey} u={u} />
    </details>
  );
}

function ClientBoostBody({ u }: { u: User }) {
  const toast = useToast();
  const update = useUserMutation(userActions.update);
  const [mode, setMode] = useState<"inherit" | "off" | "custom">(u.boost.mode);
  const [draft, setDraft] = useState<BoostDraft>(() => ({ ...boostDraftOf(u.boost.boost), enabled: true }));
  const [errors, setErrors] = useState<Record<string, string>>({});

  const save = () => {
    if (mode === "custom") {
      const res = validateBoostDraft({ ...draft, enabled: true }, u.speed_limit ?? null);
      if (Object.keys(res.errors).length) {
        setErrors(res.errors);
        return;
      }
      setErrors({});
      update.mutate(
        { id: u.id, body: { boost: { mode: "custom", boost: res.config } } },
        { onSuccess: () => toast.ok(t("userDrawer.speedStatus.boostSaved")), onError: (e) => toast.error(errorText(e)) },
      );
      return;
    }
    setErrors({});
    update.mutate(
      { id: u.id, body: { boost: { mode } } },
      { onSuccess: () => toast.ok(t("userDrawer.speedStatus.boostSaved")), onError: (e) => toast.error(errorText(e)) },
    );
  };

  return (
    <div className="disclosure-body flex flex-col gap-3">
      <Segmented
        label={t("userDrawer.speedStatus.boostTitle")}
        value={mode}
        onChange={setMode}
        options={[
          { value: "inherit", label: t("userDrawer.speedStatus.fupInherit") },
          { value: "off", label: t("userDrawer.speedStatus.fupOff") },
          { value: "custom", label: t("userDrawer.speedStatus.fupCustom") },
        ]}
      />
      {mode === "custom" ? <BoostConfigFields value={draft} onChange={setDraft} errors={errors} idPrefix={`user-${u.id}`} /> : null}
      <div>
        <Button size="sm" variant="primary" loading={update.isPending} onClick={save}>
          {t("common.save")}
        </Button>
      </div>
    </div>
  );
}
