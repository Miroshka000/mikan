import { useQuery } from "@tanstack/react-query";
import { meQuery } from "../api/hooks";
import { Field } from "../components/ui";
import { t } from "../i18n";

/** The admin's password with the code of his 2FA, asked again for what is critical. */
export type Reauth = { password: string; totp: string };

export const NO_REAUTH: Reauth = { password: "", totp: "" };

/** The password, and the code where the account has 2FA. `id` starts the ids of the fields. */
export function ReauthFields({ id, reauth, errors, disabled, set }: { id: string; reauth: Reauth; errors: Partial<Reauth>; disabled: boolean; set: (next: Reauth) => void }) {
  const me = useQuery(meQuery);
  return (
    <>
      <Field label={t("login.password")} htmlFor={`${id}-password`} error={errors.password}>
        <input id={`${id}-password`} type="password" className="input" value={reauth.password} disabled={disabled} autoComplete="current-password" aria-invalid={!!errors.password} onChange={(e) => set({ ...reauth, password: e.target.value })} />
      </Field>
      {me.data?.admin.totp_enabled ? (
        <Field label={t("settings.totpCode")} htmlFor={`${id}-totp`} error={errors.totp}>
          <input id={`${id}-totp`} className="input mono max-w-[160px] tracking-[0.2em]" inputMode="numeric" maxLength={6} value={reauth.totp} disabled={disabled} autoComplete="one-time-code" aria-invalid={!!errors.totp} onChange={(e) => set({ ...reauth, totp: e.target.value.trim() })} />
        </Field>
      ) : null}
    </>
  );
}
