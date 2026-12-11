import type { ProtocolSchema, SchemaField } from "../../../api/client";

export type FieldValues = Record<string, unknown>;

/** Builds initial field values from a protocol schema's defaults. */
export function defaultFieldsForSchema(schema: ProtocolSchema): FieldValues {
  const out: FieldValues = {};
  for (const f of schema.fields) {
    if (f.kind === "object" && f.fields) {
      const nested = defaultObjectValues(f.fields);
      if (Object.keys(nested).length > 0 && (!f.when || matchesWhen(f.when, out))) {
        out[f.key] = nested;
      }
      continue;
    }
    if (f.default !== undefined && f.default !== null) {
      out[f.key] = Array.isArray(f.default) ? [...f.default] : f.default;
    }
  }
  return out;
}

function defaultObjectValues(fields: SchemaField[]): FieldValues {
  const out: FieldValues = {};
  for (const f of fields) {
    if (f.kind === "object" && f.fields) {
      const nested = defaultObjectValues(f.fields);
      if (Object.keys(nested).length > 0) out[f.key] = nested;
    } else if (f.default !== undefined && f.default !== null) {
      out[f.key] = Array.isArray(f.default) ? [...f.default] : f.default;
    }
  }
  return out;
}

function matchesWhen(when: NonNullable<SchemaField["when"]>, values: FieldValues): boolean {
  const raw = values[when.field];
  const val = typeof raw === "string" ? raw : "";
  if (when.not_empty) return val !== "";
  return val === (when.equals ?? "");
}

export function isFieldVisible(field: SchemaField, values: FieldValues, omitKeys?: ReadonlySet<string>): boolean {
  if (omitKeys?.has(field.key)) return false;
  if (!field.when) return true;
  return matchesWhen(field.when, values);
}

/**
 * The keys of the refusals the schema's form shows under its fields: each field it draws, by its
 * path and by the API's fields.<path> (SchemaForm reads both). A refusal of a field it hides is
 * not among them: the form says it over its fields.
 */
export function schemaErrorPaths(schema: ProtocolSchema, values: FieldValues, omitKeys?: ReadonlySet<string>): string[] {
  const paths = (f: SchemaField, path: string): string[] =>
    f.kind === "object" && f.fields ? f.fields.filter((sub) => !omitKeys?.has(`${path}.${sub.key}`)).flatMap((sub) => paths(sub, `${path}.${sub.key}`)) : [path, `fields.${path}`];
  return schema.fields.filter((f) => isFieldVisible(f, values, omitKeys)).flatMap((f) => paths(f, f.key));
}

/** Formats a string_list value (array or string) for a comma-separated input. */
export function formatStringList(v: unknown): string {
  if (Array.isArray(v)) return v.map((x) => String(x)).join(", ");
  if (typeof v === "string") return v;
  return "";
}

/** Parses a comma-separated input into a trimmed, deduplicated string list. */
export function parseStringList(raw: string): string[] {
  const out: string[] = [];
  for (const part of raw.split(",")) {
    const s = part.trim();
    if (s && !out.includes(s)) out.push(s);
  }
  return out;
}

/** The options a select field offers: WebSocket cannot carry REALITY, so security drops it while the transport is ws. */
export function selectFieldOptions(field: SchemaField, values: FieldValues): string[] {
  return field.key === "security" && values.transport === "ws"
    ? (field.options ?? []).filter((o) => o !== "reality")
    : (field.options ?? []);
}

/** The option a select field shows: its value, else the schema's default, else the first option offered. */
export function selectFieldValue(field: SchemaField, value: unknown, options: string[]): string {
  return typeof value === "string" ? value : typeof field.default === "string" ? field.default : (options[0] ?? "");
}

/** Whether a bool field's switch is on: one on by default stays on until it is turned off. */
export function boolFieldChecked(field: SchemaField, value: unknown): boolean {
  return field.default === true ? value !== false : Boolean(value);
}

/** Normalizes form values into a clean payload matching the backend schema. */
export function normalizeFieldsForSubmit(schema: ProtocolSchema, values: FieldValues, omitKeys?: ReadonlySet<string>): FieldValues {
  const out: FieldValues = {};
  for (const f of schema.fields) {
    if (!isFieldVisible(f, values, omitKeys)) continue;
    // WebSocket cannot carry REALITY; enforce TLS if transport is ws.
    if (f.key === "security" && values.transport === "ws") {
      out[f.key] = "tls";
      continue;
    }
    const cleaned = normalizeOne(f, values[f.key], omitKeys);
    if (cleaned !== undefined) out[f.key] = cleaned;
  }
  return out;
}

/**
 * Normalizes schema field edits for PATCH requests: in addition to active non-default values,
 * emits explicit zero/empty sentinels for any field that existed in initialValues and was cleared
 * or reset to its default so backend ApplySchemaFields removes it instead of leaving it intact.
 */
export function normalizeFieldsForPatch(
  schema: ProtocolSchema,
  values: FieldValues,
  initialValues: FieldValues,
  omitKeys?: ReadonlySet<string>,
): FieldValues {
  const out: FieldValues = {};
  for (const f of schema.fields) {
    if (!isFieldVisible(f, values, omitKeys)) continue;
    if (f.key === "security" && values.transport === "ws") {
      out[f.key] = "tls";
      continue;
    }
    const patched = normalizeOneForPatch(f, values[f.key], initialValues[f.key], omitKeys);
    if (patched !== undefined) out[f.key] = patched;
  }
  return out;
}

function normalizeOneForPatch(
  f: SchemaField,
  raw: unknown,
  initRaw: unknown,
  omitKeys?: ReadonlySet<string>,
  prefix = "",
): unknown {
  if (f.kind === "object") {
    if (!f.fields) return undefined;
    const src = raw && typeof raw === "object" ? (raw as FieldValues) : {};
    const initSrc = initRaw && typeof initRaw === "object" ? (initRaw as FieldValues) : {};
    const obj: FieldValues = {};
    const nextPrefix = prefix ? `${prefix}.${f.key}` : f.key;
    for (const sub of f.fields) {
      if (omitKeys?.has(`${nextPrefix}.${sub.key}`)) continue;
      const val = normalizeOneForPatch(sub, src[sub.key], initSrc[sub.key], omitKeys, nextPrefix);
      if (val !== undefined) obj[sub.key] = val;
    }
    if (Object.keys(obj).length > 0) return obj;
    return normalizeOne(f, initRaw, omitKeys, prefix) !== undefined ? {} : undefined;
  }
  const cleaned = normalizeOne(f, raw, omitKeys, prefix);
  if (cleaned !== undefined) return cleaned;
  if (normalizeOne(f, initRaw, omitKeys, prefix) === undefined) return undefined;
  return clearedSentinel(f);
}

function clearedSentinel(f: SchemaField): unknown {
  switch (f.kind) {
    case "string":
    case "text":
    case "select":
    case "secret":
      return "";
    case "int":
      return "";
    case "bool":
      return f.default === true;
    case "string_list":
      return [];
    case "object":
      return {};
  }
}

function normalizeOne(f: SchemaField, raw: unknown, omitKeys?: ReadonlySet<string>, prefix = ""): unknown {
  if (raw === undefined || raw === null) return undefined;
  switch (f.kind) {
    case "string":
    case "text":
    case "select":
    case "secret":
      return normalizeString(raw);
    case "int":
      return normalizeInt(f, raw);
    case "bool":
      return normalizeBool(f, raw);
    case "string_list":
      return normalizeStringList(raw);
    case "object":
      return normalizeObject(f, raw, omitKeys, prefix);
  }
}

function normalizeString(raw: unknown): string | undefined {
  const s = typeof raw === "string" ? raw.trim() : "";
  return s === "" ? undefined : s;
}

function normalizeInt(f: SchemaField, raw: unknown): number | undefined {
  if (raw === "") return undefined;
  const n = typeof raw === "number" ? raw : Number(raw);
  if (!Number.isInteger(n)) return undefined;
  if (n === 0) return f.min === 0 ? 0 : undefined;
  return n;
}

function normalizeBool(f: SchemaField, raw: unknown): boolean | undefined {
  const b = Boolean(raw);
  if (f.default === true) return b ? undefined : false;
  return b ? true : undefined;
}

function normalizeStringList(raw: unknown): string[] | undefined {
  const list = Array.isArray(raw) ? raw.map((x) => String(x).trim()).filter(Boolean) : parseStringList(String(raw));
  return list.length > 0 ? list : undefined;
}

function normalizeObject(f: SchemaField, raw: NonNullable<unknown>, omitKeys: ReadonlySet<string> | undefined, prefix: string): FieldValues | undefined {
  if (!f.fields || typeof raw !== "object") return undefined;
  const src = raw as FieldValues;
  const obj: FieldValues = {};
  const nextPrefix = prefix ? `${prefix}.${f.key}` : f.key;
  for (const sub of f.fields) {
    if (omitKeys?.has(`${nextPrefix}.${sub.key}`)) continue;
    const val = normalizeOne(sub, src[sub.key], omitKeys, nextPrefix);
    if (val !== undefined) obj[sub.key] = val;
  }
  return Object.keys(obj).length > 0 ? obj : undefined;
}

/** Deterministic deep equality for comparing initial vs edited schema values. */
export function fieldsEqual(a: FieldValues, b: FieldValues): boolean {
  return JSON.stringify(sortKeys(a)) === JSON.stringify(sortKeys(b));
}

function sortKeys(v: unknown): unknown {
  if (Array.isArray(v)) return v.map(sortKeys);
  if (v && typeof v === "object") {
    const out: Record<string, unknown> = {};
    for (const k of Object.keys(v as Record<string, unknown>).sort()) {
      const val = (v as Record<string, unknown>)[k];
      if (val !== undefined) out[k] = sortKeys(val);
    }
    return out;
  }
  return v;
}

/** Whether the form offers to generate the secret of the field with this key. */
export function canGenerateFieldSecret(key: string): boolean {
  // Do not offer client-side generation for X25519 keys (backend generates real X25519 keys when left blank).
  return key === "obfs-password" || key === "password" || key === "key" || key === "psk";
}

/** Generates a random secret suitable for the field (hex token or base64 SS2022 key). */
export function generateFieldSecret(key: string, values: FieldValues): string {
  if (key === "password") {
    const cipher = typeof values.cipher === "string" ? values.cipher : "";
    const len = cipher.includes("128") ? 16 : 32;
    const bytes = new Uint8Array(len);
    crypto.getRandomValues(bytes);
    let bin = "";
    for (const b of bytes) bin += String.fromCharCode(b);
    return btoa(bin);
  }
  const bytes = new Uint8Array(key === "obfs-password" ? 12 : 16);
  crypto.getRandomValues(bytes);
  return Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
}
