import { Dices } from "lucide-react";
import { useId } from "react";
import type { ProtocolSchema, SchemaField } from "../../../api/client";
import { Select } from "../../../components/select";
import { SwitchRow } from "../../../components/switch";
import { Button, Field, Segmented } from "../../../components/ui";
import { t, tMaybe } from "../../../i18n";
import {
  formatStringList,
  generateFieldSecret,
  isFieldVisible,
  type FieldValues,
} from "./schema-model";

type SchemaFormProps = {
  schema: ProtocolSchema;
  values: FieldValues;
  onChange: (next: FieldValues) => void;
  errors?: Record<string, string>;
  disabled?: boolean;
  /** Dotted keys (e.g. "reality-config.dest") hidden when already shown by top-level controls. */
  omitKeys?: ReadonlySet<string>;
};

export function SchemaForm({ schema, values, onChange, errors = {}, disabled, omitKeys }: SchemaFormProps) {
  const baseId = useId();
  const update = (key: string, val: unknown) => {
    const next: FieldValues = { ...values, [key]: val };
    // WebSocket cannot run over REALITY: keep security aligned automatically.
    if (key === "transport" && val === "ws" && next.security === "reality") {
      next.security = "tls";
    }
    onChange(next);
  };
  return (
    <div className="space-y-1">
      {schema.fields.map((f) => {
        if (!isFieldVisible(f, values, omitKeys)) return null;
        return (
          <SchemaFieldInput
            key={f.key}
            id={`${baseId}-${f.key}`}
            field={f}
            path={f.key}
            value={values[f.key]}
            allValues={values}
            onChange={(v) => update(f.key, v)}
            errors={errors}
            disabled={disabled}
            omitKeys={omitKeys}
          />
        );
      })}
    </div>
  );
}

function fieldLabel(path: string, key: string): string {
  return tMaybe(`inbounds.schemaFields.${path}.label`) ?? tMaybe(`inbounds.schemaFields.${key}.label`) ?? key;
}

function fieldHint(path: string, key: string): string | undefined {
  return tMaybe(`inbounds.schemaFields.${path}.hint`) ?? tMaybe(`inbounds.schemaFields.${key}.hint`);
}

function optionLabel(path: string, opt: string): string {
  if (opt === "") return t("inbounds.schemaOptionNone");
  return tMaybe(`inbounds.schemaOptions.${path}.${opt}`) ?? tMaybe(`inbounds.schemaOptions.${opt}`) ?? opt;
}

function SchemaFieldInput({
  id,
  field,
  path,
  value,
  allValues,
  onChange,
  errors,
  disabled,
  omitKeys,
}: {
  id: string;
  field: SchemaField;
  path: string;
  value: unknown;
  allValues: FieldValues;
  onChange: (v: unknown) => void;
  errors: Record<string, string>;
  disabled?: boolean;
  omitKeys?: ReadonlySet<string>;
}) {
  const label = fieldLabel(path, field.key);
  const hint = fieldHint(path, field.key);
  const error = errors[path] ?? errors[`fields.${path}`];

  if (field.kind === "object" && field.fields) {
    const visibleSubs = field.fields.filter((sub) => !omitKeys?.has(`${path}.${sub.key}`));
    if (visibleSubs.length === 0) return null;
    const obj = value && typeof value === "object" ? (value as FieldValues) : {};
    return (
      <div className="panel-soft mb-4 rounded-2xl p-3">
        <div className="mb-2 text-[13px] font-semibold text-[var(--ink-700)]">{label}</div>
        {hint ? <p className="mb-3 text-xs text-[var(--ink-500)]">{hint}</p> : null}
        {visibleSubs.map((sub) => (
          <SchemaFieldInput
            key={sub.key}
            id={`${id}-${sub.key}`}
            field={sub}
            path={`${path}.${sub.key}`}
            value={obj[sub.key]}
            allValues={allValues}
            onChange={(v) => onChange({ ...obj, [sub.key]: v })}
            errors={errors}
            disabled={disabled}
            omitKeys={omitKeys}
          />
        ))}
      </div>
    );
  }

  if (field.kind === "bool") {
    const checked = field.default === true ? value !== false : Boolean(value);
    return (
      <SwitchRow
        label={label}
        sub={hint}
        checked={checked}
        disabled={disabled}
        onChange={(v) => onChange(v)}
      />
    );
  }

  if (field.kind === "select") {
    const opts =
      field.key === "security" && allValues.transport === "ws"
        ? (field.options ?? []).filter((o) => o !== "reality")
        : (field.options ?? []);
    const cur = typeof value === "string" ? value : typeof field.default === "string" ? field.default : (opts[0] ?? "");
    if (opts.length > 0 && opts.length <= 4) {
      return (
        <Field label={label} hint={hint} error={error}>
          <Segmented
            label={label}
            value={cur}
            disabled={disabled}
            onChange={(v) => onChange(v)}
            options={opts.map((o) => ({ value: o, label: optionLabel(path, o) }))}
          />
        </Field>
      );
    }
    return (
      <Field label={label} htmlFor={id} hint={hint} error={error}>
        <Select id={id} className="input max-w-[320px]" value={cur} disabled={disabled} onChange={(e) => onChange(e.target.value)}>
          {opts.map((o) => (
            <option key={o} value={o}>
              {optionLabel(path, o)}
            </option>
          ))}
        </Select>
      </Field>
    );
  }

  if (field.kind === "int") {
    const str = value === undefined || value === null ? "" : String(value);
    return (
      <Field label={label} htmlFor={id} hint={hint} error={error}>
        <input
          id={id}
          className="input max-w-[200px]"
          inputMode="numeric"
          value={str}
          placeholder={field.placeholder ?? (field.default !== undefined ? String(field.default) : undefined)}
          disabled={disabled}
          aria-invalid={!!error}
          onChange={(e) => onChange(e.target.value)}
        />
      </Field>
    );
  }

  if (field.kind === "text") {
    const str = typeof value === "string" ? value : "";
    return (
      <Field label={label} htmlFor={id} hint={hint} error={error}>
        <textarea
          id={id}
          className="input mono min-h-[96px]"
          value={str}
          placeholder={field.placeholder}
          disabled={disabled}
          spellCheck={false}
          aria-invalid={!!error}
          onChange={(e) => onChange(e.target.value)}
        />
      </Field>
    );
  }

  if (field.kind === "string_list") {
    const str = formatStringList(value);
    return (
      <Field label={label} htmlFor={id} hint={hint ?? t("inbounds.schemaListHint")} error={error}>
        <input
          id={id}
          className="input mono"
          value={str}
          placeholder={field.placeholder}
          disabled={disabled}
          spellCheck={false}
          autoComplete="off"
          aria-invalid={!!error}
          // The text as typed: parsed into a list it would drop the comma before the next value.
          // normalizeFieldsForSubmit parses it on save.
          onChange={(e) => onChange(e.target.value)}
        />
      </Field>
    );
  }

  if (field.kind === "secret") {
    const str = typeof value === "string" ? value : "";
    // Do not offer client-side generation for X25519 keys (backend generates real X25519 keys when left blank).
    const canGen = field.key === "obfs-password" || field.key === "password" || field.key === "key" || field.key === "psk";
    return (
      <Field label={label} htmlFor={id} hint={hint ?? t("inbounds.schemaSecretHint")} error={error}>
        <div className="flex flex-wrap items-center gap-2">
          <input
            id={id}
            className="input mono min-w-0 flex-1"
            value={str}
            placeholder={field.placeholder ?? t("inbounds.schemaSecretPlaceholder")}
            disabled={disabled}
            spellCheck={false}
            autoComplete="off"
            aria-invalid={!!error}
            onChange={(e) => onChange(e.target.value)}
          />
          {canGen ? (
            <Button size="sm" variant="ghost" disabled={disabled} onClick={() => onChange(generateFieldSecret(field.key, allValues))}>
              <Dices size={15} aria-hidden /> {t("inbounds.schemaGenerate")}
            </Button>
          ) : null}
        </div>
      </Field>
    );
  }

  const str = typeof value === "string" ? value : "";
  return (
    <Field label={label} htmlFor={id} hint={hint} error={error}>
      <input
        id={id}
        className="input mono"
        value={str}
        placeholder={field.placeholder}
        disabled={disabled}
        spellCheck={false}
        autoComplete="off"
        aria-invalid={!!error}
        onChange={(e) => onChange(e.target.value)}
      />
    </Field>
  );
}
