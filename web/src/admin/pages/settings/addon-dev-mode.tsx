import { useQuery } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";
import { meQuery, useDevMode, useTurnOnDevMode } from "../../../api/hooks";
import { CardHead, FormActions } from "../../../components/layout";
import { useToast } from "../../../components/toast";
import { Field, Pill } from "../../../components/ui";
import { t } from "../../../i18n";
import { fieldErrors, onFormError } from "../../../lib/fields";
import { dateTime, timeLeft } from "../../../lib/format";
import { TurnOffDevMode } from "../../dev-mode-bar";

const TOTP_DIGITS = 6;

/**
 * The developer mode of addons: what it opens, until when it is on, and the password and code it
 * is turned on or extended with. An account without 2FA cannot have it.
 */
export function AddonDevModeCard() {
  const me = useQuery(meQuery);
  const { until, now } = useDevMode();
  return (
    <section id="addon-dev-mode" className="card glass reveal">
      <CardHead title={t("settings.devMode.title")} sub={t("settings.devMode.sub")} aside={until ? <Pill tone="bad">{t("settings.devMode.until", { until: dateTime(until) })}</Pill> : null} />
      <p className="mb-4 text-[13px] text-[var(--ink-600)]">{until ? t("settings.devMode.onText", { left: timeLeft(until, now) }) : t("settings.devMode.offInfo")}</p>
      {me.data?.admin.totp_enabled ? <DevModeForm on={!!until} /> : <p className="text-[13px] text-[var(--ink-500)]">{t("settings.devMode.needsTotp")}</p>}
    </section>
  );
}

function DevModeForm({ on }: { on: boolean }) {
  const toast = useToast();
  const [password, setPassword] = useState("");
  const [totp, setTotp] = useState("");
  const turnOn = useTurnOnDevMode();
  const errors = fieldErrors(turnOn.error);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    turnOn.mutate(
      { password, totp },
      {
        onSuccess: (r) => {
          setPassword("");
          setTotp("");
          toast.ok(t("settings.devMode.onDone", { until: dateTime(r.until) }));
        },
        onError: (err) => onFormError(err, toast),
      },
    );
  };
  return (
    <form onSubmit={submit} noValidate>
      <Field label={t("login.password")} htmlFor="dev-mode-pw" error={errors.password}>
        <input id="dev-mode-pw" type="password" className="input max-w-[320px]" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} aria-invalid={!!errors.password} />
      </Field>
      <Field label={t("settings.totpCode")} htmlFor="dev-mode-code" error={errors.totp}>
        <input
          id="dev-mode-code"
          className="input mono max-w-[160px] tracking-[0.2em]"
          inputMode="numeric"
          maxLength={TOTP_DIGITS}
          autoComplete="one-time-code"
          value={totp}
          onChange={(e) => setTotp(e.target.value.trim())}
          aria-invalid={!!errors.totp}
        />
      </Field>
      <FormActions saving={turnOn.isPending} disabled={!password || totp.length !== TOTP_DIGITS} label={on ? t("settings.devMode.extend") : t("settings.devMode.turnOn")}>
        {on ? <TurnOffDevMode /> : null}
      </FormActions>
    </form>
  );
}
