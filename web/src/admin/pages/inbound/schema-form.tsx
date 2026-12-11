import { Dices } from "lucide-react";
import { useId } from "react";
import type { ProtocolSchema, SchemaField } from "../../../api/client";
import { Select } from "../../../components/select";
import { SwitchRow } from "../../../components/switch";
import { Button, Field, Segmented } from "../../../components/ui";
import { t, tMaybe } from "../../../i18n";
import {
  boolFieldChecked,
  canGenerateFieldSecret,
  formatStringList,
  generateFieldSecret,
  isFieldVisible,
  selectFieldOptions,
  selectFieldValue,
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

type SchemaFieldInputProps = {
  id: string;
  field: SchemaField;
  path: string;
  value: unknown;
  allValues: FieldValues;
  onChange: (v: unknown) => void;
  errors: Record<string, string>;
  disabled?: boolean;
  omitKeys?: ReadonlySet<string>;
};

/** What a field's control is drawn from: the input's props and the field's label, hint and refusal. */
type FieldControl = SchemaFieldInputProps & { label: string; hint: string | undefined; error: string | undefined };

// Plain functions draw the controls, not components: when a field's kind changes, React keeps
// what the old control and the new one share (the Field with its ids, the input) instead of
// making it anew.
function SchemaFieldInput(props: SchemaFieldInputProps) {
  const { field, path, errors } = props;
  const control: FieldControl = {
    ...props,
    label: fieldLabel(path, field.key),
    hint: fieldHint(path, field.key),
    error: errors[path] ?? errors[`fields.${path}`],
  };
  if (field.kind === "object" && field.fields) return objectControl(control, field.fields);
  if (field.kind === "bool") return switchControl(control);
  if (field.kind === "select") return selectControl(control);
  if (field.kind === "int") return intControl(control);
  if (field.kind === "text") return textAreaControl(control);
  if (field.kind === "string_list") return listControl(control);
  if (field.kind === "secret") return secretControl(control);
  return lineControl(control);
}

function objectControl({ id, path, value, allValues, onChange, errors, disabled, omitKeys, label, hint }: FieldControl, fields: SchemaField[]) {
  const visibleSubs = fields.filter((sub) => !omitKeys?.has(`${path}.${sub.key}`));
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

function switchControl({ field, value, onChange, disabled, label, hint }: FieldControl) {
  const checked = boolFieldChecked(field, value);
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

const MAX_SEGMENTED_OPTIONS = 4;

function selectControl({ id, field, path, value, allValues, onChange, disabled, label, hint, error }: FieldControl) {
  const opts = selectFieldOptions(field, allValues);
  const cur = selectFieldValue(field, value, opts);
  if (opts.length > 0 && opts.length <= MAX_SEGMENTED_OPTIONS) {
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

function intControl({ id, field, value, onChange, disabled, label, hint, error }: FieldControl) {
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

function textAreaControl({ id, field, value, onChange, disabled, label, hint, error }: FieldControl) {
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

function listControl(control: FieldControl) {
  // The input hands on the text as typed: parsed into a list it would drop the comma before the
  // next value. normalizeFieldsForSubmit parses it on save.
  return lineInput(control, formatStringList(control.value), control.hint ?? t("inbounds.schemaListHint"));
}

function secretControl({ id, field, value, allValues, onChange, disabled, label, hint, error }: FieldControl) {
  const str = typeof value === "string" ? value : "";
  const canGen = canGenerateFieldSecret(field.key);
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

function lineControl(control: FieldControl) {
  return lineInput(control, typeof control.value === "string" ? control.value : "", control.hint);
}

function lineInput({ id, field, onChange, disabled, label, error }: FieldControl, text: string, hint: string | undefined) {
  return (
    <Field label={label} htmlFor={id} hint={hint} error={error}>
      <input
        id={id}
        className="input mono"
        value={text}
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
