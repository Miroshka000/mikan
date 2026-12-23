// The admin's own fields on users and nodes: the settings card that names them, the inputs a
// card fills them with, and the user's section. A value only describes: nothing a user may do
// or a node carries depends on it.
import { ArrowDown, ArrowUp, Pencil, Plus, Tags, Trash2 } from "lucide-react";
import { useState, type FormEvent } from "react";
import { ApiError, errorText, type Schemas, type User } from "../../api/client";
import { customFieldActions, qk, useCustomFieldMutation, useCustomFields, useOrderMutation, userActions, useUserMutation } from "../../api/hooks";
import { CardHead } from "../../components/layout";
import { NameDialog, useConfirmAction } from "../../components/overlay";
import { QueryBoundary } from "../../components/query";
import { Select } from "../../components/select";
import { SwitchRow } from "../../components/switch";
import { useToast } from "../../components/toast";
import { Button, Field, Skeleton } from "../../components/ui";
import { t } from "../../i18n";
import { fieldErrors } from "../../lib/fields";
import { focusMoved, moved } from "../../lib/reorder";
import { Section } from "./user/section";

export type CustomField = Schemas["CustomFieldView"];
type Scope = CustomField["scope"];
type Kind = CustomField["kind"];
type FieldClass = CustomField["class"];
const KINDS: Kind[] = ["text", "number", "bool", "date", "url"];
const SCOPES: Scope[] = ["user", "node"];
const CLASSES: FieldClass[] = ["admin", "pii", "public"];

const upId = (id: number) => `field-up-${id}`;
const downId = (id: number) => `field-down-${id}`;

/** A key from a label: Latin letters, digits and _, from a letter; empty when nothing Latin is left. */
function keyFrom(label: string): string {
  const k = label
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "_")
    .replace(/^[^a-z]+/, "")
    .replace(/_+$/, "")
    .slice(0, 32);
  return k;
}

/** One field's input, in its kind; "" is no value. */
function FieldInput({ field, id, value, onChange, onBlur, error }: { field: CustomField; id: string; value: string; onChange: (v: string) => void; onBlur?: () => void; error?: string }) {
  if (field.kind === "bool") {
    return <SwitchRow label={field.label} checked={value === "true"} onChange={(v) => onChange(v ? "true" : "")} />;
  }
  const type = field.kind === "number" ? "number" : field.kind === "date" ? "date" : field.kind === "url" ? "url" : "text";
  return (
    <Field label={field.label} htmlFor={id} error={error}>
      <input
        id={id}
        className={field.kind === "url" || field.kind === "number" ? "input mono" : "input"}
        type={type}
        inputMode={field.kind === "number" ? "decimal" : undefined}
        step={field.kind === "number" ? "any" : undefined}
        placeholder={field.kind === "url" ? "https://" : undefined}
        maxLength={500}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        onBlur={onBlur}
        autoComplete="off"
        aria-invalid={!!error}
      />
    </Field>
  );
}

/**
 * The edited values that differ from what the server has, a cleared one as "". Only the keys
 * the admin touched: a value another admin saved meanwhile is not sent back over.
 */
export function changedFields(edits: Record<string, string>, saved: Record<string, string>): Record<string, string> | undefined {
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(edits)) {
    const d = v.trim();
    if (d !== (saved[k] ?? "")) out[k] = d;
  }
  return Object.keys(out).length ? out : undefined;
}

/** A failed list of fields, with a retry: the editors do not just lose their inputs. */
function FieldsFailed({ retry }: { retry: () => void }) {
  return (
    <p className="text-xs text-[var(--ink-500)]">
      {t("customFields.loadFailed")}{" "}
      <button type="button" className="underline" onClick={retry}>
        {t("common.retry")}
      </button>
    </p>
  );
}

/** The errors of custom_fields.<key> by key. */
function customFieldErrors(error: unknown): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(fieldErrors(error))) {
    if (k.startsWith("custom_fields.")) out[k.slice("custom_fields.".length)] = v;
  }
  return out;
}

/** The fields of a node's form, filled from the form's state; nothing without fields of nodes. */
export function NodeFieldsInputs({ values, onChange, errors }: { values: Record<string, string>; onChange: (key: string, v: string) => void; errors: Record<string, string> }) {
  const fields = useCustomFields();
  const list = (fields.data ?? []).filter((f) => f.scope === "node");
  if (fields.isError && !fields.data)
    return (
      <fieldset className="mt-2 border-t border-[var(--hairline)] pt-4">
        <legend className="mb-2 text-[13px] font-medium">{t("customFields.nodeTitle")}</legend>
        <FieldsFailed retry={() => void fields.refetch()} />
      </fieldset>
    );
  if (list.length === 0) return null;
  return (
    <fieldset className="mt-2 border-t border-[var(--hairline)] pt-4">
      <legend className="mb-2 text-[13px] font-medium">{t("customFields.nodeTitle")}</legend>
      {list.map((f) => (
        <FieldInput key={f.id} field={f} id={`node-cf-${f.key}`} value={values[f.key] ?? ""} onChange={(v) => onChange(f.key, v)} error={errors[f.key]} />
      ))}
    </fieldset>
  );
}

/**
 * A user's own fields on the card, saved with a button. Only the values the admin edits are
 * kept apart from the card: the polls refresh the rest, and an edit being typed stays.
 */
export function UserFieldsSection({ u }: { u: User }) {
  const fields = useCustomFields();
  const toast = useToast();
  const update = useUserMutation(userActions.update);
  const [edits, setEdits] = useState<Record<string, string>>({});
  const list = (fields.data ?? []).filter((f) => f.scope === "user");
  if (fields.isError && !fields.data)
    return (
      <Section title={t("customFields.userTitle")}>
        <FieldsFailed retry={() => void fields.refetch()} />
      </Section>
    );
  if (list.length === 0) return null;
  const errors = customFieldErrors(update.error);
  const dirty = !!changedFields(edits, u.custom_fields);
  const save = () => {
    const custom_fields = changedFields(edits, u.custom_fields);
    if (!custom_fields) return;
    update.mutate(
      { id: u.id, body: { custom_fields } },
      {
        onSuccess: () => {
          // What was saved is the card's now; an edit typed after the click stays an edit.
          setEdits((cur) => Object.fromEntries(Object.entries(cur).filter(([k, v]) => v.trim() !== custom_fields[k])));
          toast.ok(t("customFields.saved"));
        },
        onError: (e) => !(e instanceof ApiError && Object.keys(customFieldErrors(e)).length) && toast.error(errorText(e)),
      },
    );
  };
  return (
    <Section title={t("customFields.userTitle")}>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          save();
        }}
        noValidate
      >
        {list.map((f) => (
          <FieldInput key={f.id} field={f} id={`user-cf-${f.key}`} value={edits[f.key] ?? u.custom_fields[f.key] ?? ""} onChange={(v) => setEdits((cur) => ({ ...cur, [f.key]: v }))} error={errors[f.key]} />
        ))}
        {dirty ? (
          <div className="mt-2 flex gap-2">
            <Button type="submit" size="sm" variant="primary" loading={update.isPending}>
              {t("common.save")}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="ghost"
              onClick={() => {
                setEdits({});
                update.reset();
              }}
            >
              {t("common.discard")}
            </Button>
          </div>
        ) : null}
      </form>
    </Section>
  );
}

/** The settings card where the admin names the fields of users and of nodes. */
export function CustomFieldsCard() {
  const fields = useCustomFields();
  const toast = useToast();
  const [renaming, setRenaming] = useState<CustomField | null>(null);
  const deleting = useConfirmAction({
    mutationFn: (f: CustomField) => customFieldActions.remove(f.id),
    // The field's values go off the users and the nodes with it.
    invalidate: [qk.customFields, qk.users, qk.nodes],
    okText: () => t("customFields.deleted"),
    title: (f) => t("customFields.deleteTitle", { label: f.label }),
    text: (f) => (f.values > 0 ? t("customFields.deleteText", { n: f.values }) : t("customFields.deleteEmpty")),
    confirm: t("common.delete"),
    danger: true,
  });
  const order = useOrderMutation({ keys: [qk.customFields], save: customFieldActions.order, ids: (body: Schemas["OrderCustomFieldsInputBody"]) => body.ids, onError: (e) => toast.error(errorText(e)) });
  const [said, setSaid] = useState("");
  const move = (list: CustomField[], i: number, step: -1 | 1) => {
    const f = list[i]!;
    order.mutate({ scope: f.scope, ids: moved(list, i, step).map((x) => x.id) });
    setSaid(t("reorder.moved", { name: f.label, n: i + step + 1, total: list.length }));
    focusMoved(step, upId(f.id), downId(f.id));
  };
  return (
    <section className="card glass">
      <CardHead title={t("customFields.title")} sub={t("customFields.sub")} aside={<Tags size={20} className="text-[var(--ink-300)]" aria-hidden />} />
      <QueryBoundary query={fields} pending={<Skeleton style={{ height: 64 }} />}>
        {(all) => <FieldsByScope all={all} onMove={move} onRename={setRenaming} onDelete={deleting.ask} />}
      </QueryBoundary>
      <p className="sr-only" role="status" aria-live="polite">
        {said}
      </p>

      <NewFieldForm />

      <RenameFieldDialog renaming={renaming} onClose={() => setRenaming(null)} />
      {deleting.dialog}
    </section>
  );
}

/** The fields of users and of nodes, each in its order, with the buttons that move, rename and delete one. */
function FieldsByScope({
  all,
  onMove,
  onRename,
  onDelete,
}: {
  all: CustomField[];
  onMove: (list: CustomField[], i: number, step: -1 | 1) => void;
  onRename: (f: CustomField) => void;
  onDelete: (f: CustomField) => void;
}) {
  return (
    <div className="space-y-4">
      {SCOPES.map((s) => {
        const list = all.filter((f) => f.scope === s);
        return (
          <div key={s}>
            <div className="mb-1 text-[13px] font-medium">{t(`customFields.scope.${s}`)}</div>
            {list.length === 0 ? (
              <p className="text-xs text-[var(--ink-500)]">{t("customFields.none")}</p>
            ) : (
              <ul className="row-list">
                {list.map((f, i) => (
                  <FieldRow key={f.id} f={f} i={i} list={list} onMove={onMove} onRename={onRename} onDelete={onDelete} />
                ))}
              </ul>
            )}
          </div>
        );
      })}
    </div>
  );
}

/** What addons may do with a client's field, as options. */
function ClassSelect({ id, label, value, disabled, onChange }: { id: string; label?: string; value: FieldClass; disabled?: boolean; onChange: (v: FieldClass) => void }) {
  return (
    <Select id={id} className="input" aria-label={label} value={value} disabled={disabled} onChange={(e) => onChange(e.target.value as FieldClass)}>
      {CLASSES.map((c) => (
        <option key={c} value={c}>
          {t(`customFields.class.${c}`)}
        </option>
      ))}
    </Select>
  );
}

/** The class of a client's field, stored as it is chosen. */
function FieldClassPicker({ f }: { f: CustomField }) {
  const toast = useToast();
  const update = useCustomFieldMutation(customFieldActions.update, { values: false });
  const id = `field-class-${f.id}`;
  return (
    <div className="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-[var(--ink-500)]">
      <span aria-hidden>{t("customFields.classLabel")}</span>
      <div className="w-52 max-w-full">
        <ClassSelect
          id={id}
          label={t("customFields.classOf", { name: f.label })}
          value={update.isPending ? (update.variables.body.class ?? f.class) : f.class}
          disabled={update.isPending}
          onChange={(next) => update.mutate({ id: f.id, body: { label: f.label, class: next } }, { onSuccess: () => toast.ok(t("customFields.classSaved")), onError: (e) => toast.error(errorText(e)) })}
        />
      </div>
    </div>
  );
}

/** A field at place i of its scope's list: its name, key, kind and how many have a value of it, with its buttons. */
function FieldRow({ f, i, list, onMove, onRename, onDelete }: { f: CustomField; i: number; list: CustomField[]; onMove: (list: CustomField[], i: number, step: -1 | 1) => void; onRename: (f: CustomField) => void; onDelete: (f: CustomField) => void }) {
  return (
    <li className="flex items-center justify-between gap-3 py-2">
      <div className="min-w-0">
        <div className="truncate text-[13px] font-medium">{f.label}</div>
        <div className="text-xs text-[var(--ink-500)]">
          <span className="mono">{f.key}</span> · {t(`customFields.kind.${f.kind}`)} · {t("customFields.values", { n: f.values })}
        </div>
        {f.scope === "user" ? <FieldClassPicker f={f} /> : null}
      </div>
      <div className="flex shrink-0 gap-1">
        <button type="button" id={upId(f.id)} className="icon-btn" aria-label={t("customFields.up", { name: f.label })} disabled={i === 0} onClick={() => onMove(list, i, -1)}>
          <ArrowUp size={16} aria-hidden />
        </button>
        <button type="button" id={downId(f.id)} className="icon-btn" aria-label={t("customFields.down", { name: f.label })} disabled={i === list.length - 1} onClick={() => onMove(list, i, 1)}>
          <ArrowDown size={16} aria-hidden />
        </button>
        <button type="button" className="icon-btn" aria-label={t("customFields.rename")} onClick={() => onRename(f)}>
          <Pencil size={16} aria-hidden />
        </button>
        <button type="button" className="icon-btn" aria-label={t("common.delete")} onClick={() => onDelete(f)}>
          <Trash2 size={16} aria-hidden />
        </button>
      </div>
    </li>
  );
}

/** The form that adds a field: whose it is, its kind, its name, and its key in the API, made of the name until the admin types one. */
function NewFieldForm() {
  const { create, scope, setScope, label, setLabel, setKey, kind, setKind, fieldClass, setFieldClass, shownKey, errors, submit } = useNewField();
  return (
    <form className="mt-4 border-t border-[var(--hairline)] pt-4" onSubmit={submit} noValidate>
      <div className="grid gap-x-3 sm:grid-cols-2">
        <Field label={t("customFields.scopeLabel")} htmlFor="cf-scope">
          <Select id="cf-scope" className="input" value={scope} onChange={(e) => setScope(e.target.value as Scope)}>
            {SCOPES.map((s) => (
              <option key={s} value={s}>
                {t(`customFields.scope.${s}`)}
              </option>
            ))}
          </Select>
        </Field>
        <Field label={t("customFields.kindLabel")} htmlFor="cf-kind" hint={t("customFields.kindHint")}>
          <Select id="cf-kind" className="input" value={kind} onChange={(e) => setKind(e.target.value as Kind)}>
            {KINDS.map((k) => (
              <option key={k} value={k}>
                {t(`customFields.kind.${k}`)}
              </option>
            ))}
          </Select>
        </Field>
        <Field label={t("customFields.label")} htmlFor="cf-label" error={errors.label}>
          <input id="cf-label" className="input" maxLength={64} value={label} onChange={(e) => setLabel(e.target.value)} placeholder={t("customFields.labelPlaceholder")} autoComplete="off" aria-invalid={!!errors.label} />
        </Field>
        <Field label={t("customFields.key")} htmlFor="cf-key" hint={t("customFields.keyHint")} error={errors.key}>
          <input id="cf-key" className="input mono" maxLength={32} value={shownKey} onChange={(e) => setKey(e.target.value.toLowerCase())} placeholder="order_no" autoComplete="off" aria-invalid={!!errors.key} />
        </Field>
        {scope === "user" ? (
          <Field label={t("customFields.classLabel")} htmlFor="cf-class" hint={t("customFields.classHint")} error={errors.class}>
            <ClassSelect id="cf-class" value={fieldClass} onChange={setFieldClass} />
          </Field>
        ) : null}
      </div>
      <Button type="submit" variant="glass" loading={create.isPending} disabled={!label.trim() || !/^[a-z][a-z0-9_]{0,31}$/.test(shownKey)}>
        <Plus size={16} aria-hidden /> {t("customFields.add")}
      </Button>
    </form>
  );
}

/** The new field as typed, and its creation, which empties the name and the key for the next one. */
function useNewField() {
  const toast = useToast();
  const create = useCustomFieldMutation(customFieldActions.create, { values: false });
  const [scope, setScope] = useState<Scope>("user");
  const [label, setLabel] = useState("");
  const [key, setKey] = useState<string | null>(null); // null: from the label
  const [kind, setKind] = useState<Kind>("text");
  const [fieldClass, setFieldClass] = useState<FieldClass>("admin");
  const shownKey = key ?? keyFrom(label);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    create.mutate(
      { scope, key: shownKey, label: label.trim(), kind, class: scope === "user" ? fieldClass : "admin" },
      {
        onSuccess: (f) => {
          toast.ok(t("customFields.created", { label: f.label }));
          setLabel("");
          setKey(null);
          setFieldClass("admin");
          create.reset();
        },
        onError: (e) => !(e instanceof ApiError && Object.keys(e.fields).length) && toast.error(errorText(e)),
      },
    );
  };
  return { create, scope, setScope, label, setLabel, setKey, kind, setKind, fieldClass, setFieldClass, shownKey, errors: fieldErrors(create.error), submit };
}

/** The dialog that renames the field `renaming`, shut while there is none. */
function RenameFieldDialog({ renaming, onClose }: { renaming: CustomField | null; onClose: () => void }) {
  const toast = useToast();
  const rename = useCustomFieldMutation(customFieldActions.update, { values: false });
  return (
    <NameDialog
      open={!!renaming}
      onOpenChange={(v) => {
        if (!v) {
          onClose();
          rename.reset();
        }
      }}
      title={t("customFields.renameTitle")}
      label={t("customFields.label")}
      initial={renaming?.label ?? ""}
      maxLength={64}
      error={fieldErrors(rename.error).label}
      loading={rename.isPending}
      onSubmit={(next) =>
        renaming &&
        rename.mutate(
          { id: renaming.id, body: { label: next } },
          {
            onSuccess: () => {
              onClose();
              rename.reset();
            },
            onError: (e) => !(e instanceof ApiError && e.fields.label) && toast.error(errorText(e)),
          },
        )
      }
    />
  );
}
