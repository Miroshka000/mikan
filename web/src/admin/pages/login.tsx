import { Fingerprint, LogIn, ShieldCheck } from "lucide-react";
import { motion } from "motion/react";
import { Logo } from "../../components/atmosphere";
import { LangSwitch } from "../../components/lang";
import { Button, Field } from "../../components/ui";
import { t } from "../../i18n";
import { passkeysSupported } from "../../lib/passkey";
import { useSignIn, type LoginForm, type SignIn } from "./login-state";

export function LoginPage() {
  const signIn = useSignIn();
  const { form, login, submit } = signIn;
  const { step, setStep, username, password, code, setCode, error, setError, wait, external, setExternal } = form;

  return (
    <div className="grid min-h-screen place-items-center px-4 py-12">
      <LangSwitch className="fixed top-4 right-4" />
      <motion.form
        onSubmit={submit}
        className="glass-strong w-full max-w-[400px] rounded-[28px] p-8"
        initial={{ opacity: 0, y: 12 }}
        animate={{ opacity: 1, y: 0 }}
        transition={{ type: "spring", stiffness: 300, damping: 30 }}
        noValidate
      >
        <LoginBrand />

        <StepFields form={form} />

        <LoginAlerts error={error} wait={wait} />

        <Button type="submit" variant="primary" block loading={login.isPending} disabled={wait > 0 || (!external && (!username || !password)) || (step === "totp" && code.length < 6)}>
          {step === "password" ? t("login.submit") : t("login.confirm")}
        </Button>
        {step === "totp" ? (
          <button
            type="button"
            className="link-btn mt-4 block w-full text-center text-[13px]"
            onClick={() => {
              setStep("password");
              setCode("");
              setError("");
              setExternal(null);
            }}
          >
            {t("login.back")}
          </button>
        ) : (
          <OtherWays signIn={signIn} />
        )}
      </motion.form>
    </div>
  );
}

/** The panel's mark and name over the form. */
function LoginBrand() {
  return (
    <div className="mb-8 flex items-center gap-3">
      <Logo size={40} />
      <div>
        <div className="font-display text-[22px] leading-7 font-semibold tracking-tight">mikan</div>
        <div className="text-[13px] text-[var(--ink-500)]">{t("login.subtitle")}</div>
      </div>
    </div>
  );
}

/** Why the last try did not sign in, and the wait after too many tries. */
function LoginAlerts({ error, wait }: { error: string; wait: number }) {
  return (
    <>
      {error ? (
        <p className="mb-4 text-[13px] text-[var(--berry-600)]" role="alert">
          {error}
        </p>
      ) : null}
      {/* Announced once: the seconds count down in a timer of their own, which a screen reader does not read out as it ticks. */}
      {wait > 0 ? (
        <p className="mb-4 text-[13px] text-[var(--honey-600)]">
          <span role="alert">{t("login.tooMany")}</span> <span role="timer">{t("login.tooManyWait", { s: wait })}</span>
        </p>
      ) : null}
    </>
  );
}

/** The step's fields: the name and the password, then the code if the admin has one. */
function StepFields({ form }: { form: LoginForm }) {
  const { step, username, setUsername, password, setPassword, code, setCode, codeRef } = form;
  return step === "password" ? (
    <>
      <Field label={t("login.username")} htmlFor="login-user">
        <input id="login-user" className="input" autoComplete="username" autoCapitalize="none" spellCheck={false} value={username} onChange={(e) => setUsername(e.target.value)} required autoFocus />
      </Field>
      <Field label={t("login.password")} htmlFor="login-pass">
        <input id="login-pass" className="input" type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required />
      </Field>
    </>
  ) : (
    <>
      <div className="panel-soft mb-4 flex gap-3 p-3 text-[13px] text-[var(--ink-600)]">
        <ShieldCheck size={18} className="mt-0.5 shrink-0 text-[var(--leaf-500)]" aria-hidden />
        {t("login.totpHint")}
      </div>
      <Field label={t("login.code")} htmlFor="login-code">
        <input
          id="login-code"
          ref={codeRef}
          className="input mono text-center text-lg tracking-[0.3em]"
          inputMode="numeric"
          autoComplete="one-time-code"
          maxLength={16}
          value={code}
          onChange={(e) => setCode(e.target.value.trim())}
        />
      </Field>
    </>
  );
}

/** The ways in besides the password: a passkey, GitHub or Telegram where the panel has them; and what to do about a forgotten password. */
function OtherWays({ signIn }: { signIn: SignIn }) {
  const { form, login, passkey, methods, begin } = signIn;
  const { wait } = form;
  return (
    <>
      {/* A passkey is offered while the panel has one: once the last is deleted, the button goes. */}
      {passkeysSupported() && methods.data?.passkey ? (
        <>
          <div className="my-4 flex items-center gap-3 text-xs text-[var(--ink-500)]">
            <span className="h-px flex-1 bg-[var(--hairline)]" aria-hidden />
            {t("login.or")}
            <span className="h-px flex-1 bg-[var(--hairline)]" aria-hidden />
          </div>
          <Button type="button" variant="glass" block loading={passkey.isPending} disabled={wait > 0 || login.isPending} onClick={() => passkey.mutate()}>
            <Fingerprint size={16} aria-hidden /> {t("login.passkey")}
          </Button>
        </>
      ) : null}
      {methods.data?.github || methods.data?.telegram ? (
        <div className="mt-3 flex flex-col gap-2">
          {(["github", "telegram"] as const)
            .filter((via) => methods.data?.[via])
            .map((via) => (
              <Button
                key={via}
                type="button"
                variant="glass"
                block
                loading={begin.isPending && begin.variables === via}
                disabled={wait > 0 || login.isPending || begin.isPending}
                onClick={() => begin.mutate(via)}
              >
                <LogIn size={16} aria-hidden /> {t(`login.via.${via}`)}
              </Button>
            ))}
        </div>
      ) : null}
      <p className="mt-6 text-center text-xs text-[var(--ink-500)]">
        {t("login.forgot")} <span className="mono">mikan reset-password</span>
      </p>
    </>
  );
}
