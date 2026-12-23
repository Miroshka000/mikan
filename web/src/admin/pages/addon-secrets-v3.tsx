// The fields for the secrets of an addon of protocol v3 in its settings form. A value is typed in and
// sent; what is saved is never here, so a field starts empty and an empty one changes nothing.
import { useId, type ClipboardEvent } from "react";
import { Button, Field, Pill } from "../../components/ui";
import { t } from "../../i18n";
import { localized } from "../../lib/localized";
import { enteredOf, isOfLines, pastedLines, secretHints, secretsOf, stateOf, type EnteredSecrets, type SecretField } from "./addon-secrets-v3-model";
import { errorOf, secretPath, type AddonSettings, type FormErrors } from "./addon-settings-v3-model";

/** What the fields share. */
type SecretsPart = {
  /** Starts the ids of the controls. */
  id: string;
  view: AddonSettings;
  entered: Readonly<EnteredSecrets>;
  errors: Readonly<FormErrors>;
  disabled: boolean;
  /** An empty text takes back what was entered, null clears what is saved. */
  change: (name: string, value: string | null) => void;
};

export function SecretsFields({ form }: { form: SecretsPart }) {
  const secrets = secretsOf(form.view);
  const note = useId();
  if (secrets.length === 0) return null;
  return (
    <fieldset className="mb-4 min-w-0 rounded-2xl border border-[var(--hairline)] p-4" aria-describedby={note}>
      <legend className="px-1 text-[13px] font-medium text-[var(--ink-700)]">{t("addonSettings.secrets.title")}</legend>
      <p id={note} className="mb-3 text-xs text-[var(--ink-500)]">
        {t("addonSettings.secrets.sub")}
      </p>
      {secrets.map(([name, secret]) => (
        <SecretControl key={name} form={form} name={name} secret={secret} />
      ))}
    </fieldset>
  );
}

function SecretControl({ form, name, secret }: { form: SecretsPart; name: string; secret: SecretField }) {
  const id = `${form.id}-${secretPath(name)}`;
  const entered = enteredOf(form.entered, name);
  const ofLines = isOfLines(entered);
  const error = errorOf(form.errors, secretPath(name));
  const label = localized(secret.title, name);
  const state = stateOf(secret, entered);
  const paste = (e: ClipboardEvent) => {
    const lines = pastedLines(e.clipboardData.getData("text"));
    if (lines === undefined) return;
    e.preventDefault();
    form.change(name, lines);
  };
  return (
    <div className="mb-4">
      <Field label={label} htmlFor={id} hint={<SecretHints hints={secretHints(form.view, secret)} />} error={error}>
        <input
          id={id}
          type="password"
          className="input mono"
          value={ofLines ? "" : (entered ?? "")}
          placeholder={ofLines ? t("addonSettings.secrets.lines", { n: entered.split("\n").length }) : undefined}
          disabled={form.disabled}
          readOnly={ofLines || entered === null}
          aria-invalid={!!error}
          aria-describedby={`${id}-state`}
          // Neither the browser nor a password manager fills it in: a password of the panel's would go to the addon.
          autoComplete="new-password"
          data-1p-ignore
          data-lpignore="true"
          data-bwignore
          onPaste={paste}
          onChange={(e) => form.change(name, e.target.value)}
        />
      </Field>
      <div className="-mt-2 flex flex-wrap items-center gap-2">
        <span id={`${id}-state`}>
          <Pill tone={state.tone}>{state.text}</Pill>
        </span>
        <SecretButton form={form} name={name} label={label} secret={secret} touched={entered !== undefined} />
      </div>
    </div>
  );
}

/** Clears a secret that is saved, or takes back what was entered. */
function SecretButton({ form, name, label, secret, touched }: { form: SecretsPart; name: string; label: string; secret: SecretField; touched: boolean }) {
  if (!touched && secret.state === "unset") return null;
  const text = touched ? t("common.discard") : t("addonSettings.secrets.clear");
  return (
    <Button variant="ghost" size="sm" disabled={form.disabled} aria-label={`${text}: ${label}`} onClick={() => form.change(name, touched ? "" : null)}>
      {text}
    </Button>
  );
}

const SecretHints = ({ hints }: { hints: string[] }) =>
  hints.map((hint, i) => (
    <span key={i} dir="auto" className="block break-words">
      {hint}
    </span>
  ));
