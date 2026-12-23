// The controls of the settings form of an addon of protocol v3 (addon-settings-v3-model.ts says what
// each holds). Every text of the author's is plain text, in an element of its own direction.
import { Plus, X } from "lucide-react";
import { useId, type ReactNode } from "react";
import { useAddonChats, useFolders, useGroups, useInbounds, useNodes, useTariffs } from "../../api/hooks";
import { Select } from "../../components/select";
import { Button, Field } from "../../components/ui";
import { t } from "../../i18n";
import { nodeLabel } from "../../lib/node-label";
import { openChats } from "./addon-chats-model";
import {
  errorOf,
  fieldsOf,
  hintsOf,
  isLongText,
  isRequired,
  itemOf,
  kindOf,
  newDraft,
  pathOf,
  shownValue,
  titleOf,
  type Draft,
  type DraftFields,
  type FormErrors,
  type RefKind,
  type SettingField,
  type SettingFields,
  type Way,
} from "./addon-settings-v3-model";

/** What every control of the form shares. */
type FormPart = {
  /** The installation: a chat is picked from those granted to it. */
  iid: string;
  /** Starts the ids of the controls. */
  id: string;
  errors: Readonly<FormErrors>;
  disabled: boolean;
  change: (way: Way, value: Draft) => void;
};

type ControlProps = { form: FormPart; f: SettingField; label: string; required: boolean; way: Way; value: Draft };

/** The fields of a form, or of an object in it, in the author's order. */
export function SettingsFields({ form, of, draft, way = [] }: { form: FormPart; of: SettingFields; draft: DraftFields; way?: Way }) {
  return fieldsOf(of).map(([name, f]) => (
    <Control key={name} form={form} f={f} label={titleOf(f, name)} required={isRequired(of, name)} way={[...way, name]} value={draft[name] ?? ""} />
  ));
}

function Control(props: ControlProps) {
  switch (kindOf(props.f)) {
    case "list":
      return <ListControl {...props} />;
    case "group":
      return <GroupControl {...props} />;
    case "flag":
      return <FlagControl {...props} />;
    case "choice":
      return <ChoiceControl {...props} />;
    case "pick":
      return <PickControl {...props} />;
    case "unavailable":
      return <UnavailableControl {...props} />;
  }
  return <TextControl {...props} />;
}

/** The id, the error and the text of a control that holds one. */
function useControl({ form, way, value, required }: ControlProps) {
  const path = pathOf(way);
  const error = errorOf(form.errors, path);
  return {
    error,
    text: typeof value === "string" ? value : "",
    input: { id: `${form.id}-${path}`, disabled: form.disabled, "aria-invalid": !!error, "aria-required": required || undefined },
  };
}

function Hints({ f }: { f: SettingField }): ReactNode {
  const hints = hintsOf(f);
  if (hints.length === 0) return null;
  return hints.map((hint, i) => (
    <span key={i} dir="auto" className="block break-words">
      {hint}
    </span>
  ));
}

const hintOf = (f: SettingField): ReactNode => (hintsOf(f).length > 0 ? <Hints f={f} /> : undefined);

function TextControl(props: ControlProps) {
  const { form, f, label, way } = props;
  const { input, text, error } = useControl(props);
  const number = kindOf(f) === "number";
  const typed = { ...input, value: text, autoComplete: "off", onChange: (e: { target: { value: string } }) => form.change(way, e.target.value) };
  return (
    <Field label={label} htmlFor={input.id} hint={hintOf(f)} error={error}>
      {isLongText(f, text) ? (
        <textarea {...typed} dir="auto" className="input min-h-[96px]" />
      ) : (
        // Not type="number": a browser gives an empty text for one that is no number, and the field would pass for empty.
        <input {...typed} type="text" className={number || f.format ? "input mono" : "input"} inputMode={number ? keysOf(f) : undefined} />
      )}
    </Field>
  );
}

/** The keys a phone shows for a number: those of digits have no minus. */
function keysOf(f: SettingField): "numeric" | "decimal" | undefined {
  if ((f.minimum ?? -1) < 0) return undefined;
  return f.type === "integer" ? "numeric" : "decimal";
}

function ChoiceControl(props: ControlProps) {
  const { form, f, label, way } = props;
  const { input, text, error } = useControl(props);
  return (
    <Field label={label} htmlFor={input.id} hint={hintOf(f)} error={error}>
      <Select {...input} className="input" value={text} onChange={(e) => form.change(way, e.target.value)}>
        <option value="">{t("addons.form.notChosen")}</option>
        {f.enum?.map((value, i) => (
          <option key={i} value={i}>
            <bdi>{shownValue(value)}</bdi>
          </option>
        ))}
      </Select>
    </Field>
  );
}

function FlagControl(props: ControlProps) {
  const { form, f, label, way, value } = props;
  const { input, error } = useControl(props);
  const note = useId();
  const said = error ?? hintOf(f);
  return (
    <div className="mb-4">
      <label className="flex items-center gap-2 text-[13px]">
        <input {...input} type="checkbox" className="check" checked={value === true} aria-describedby={said ? note : undefined} onChange={(e) => form.change(way, e.target.checked)} /> {label}
      </label>
      {said ? (
        <div id={note} role={error ? "alert" : undefined} className={error ? "mt-1 text-xs text-[var(--berry-600)]" : "mt-1 text-xs text-[var(--ink-500)]"}>
          {said}
        </div>
      ) : null}
    </div>
  );
}

function UnavailableControl(props: ControlProps) {
  const { input, error } = useControl(props);
  return (
    <Field label={props.label} htmlFor={input.id} hint={hintOf(props.f)} error={error}>
      <input {...input} className="input" value="" readOnly disabled />
    </Field>
  );
}

function GroupControl(props: ControlProps) {
  const { form, f, label, way, value } = props;
  return (
    <Fieldset {...props} legend={label}>
      <SettingsFields form={form} of={f} draft={value as DraftFields} way={way} />
    </Fieldset>
  );
}

function ListControl(props: ControlProps) {
  const { form, f, label, way, value } = props;
  const rows = value as Draft[];
  const item = itemOf(f);
  return (
    <Fieldset {...props} legend={label}>
      {rows.map((row, i) => (
        <div key={i} className="flex items-start gap-2">
          <div className="min-w-0 flex-1">
            {/* The list says once what its hosts open to. */}
            <Control form={form} f={{ ...item, "x-mikan-egress": false, "x-mikan-links": false }} label={titleOf(item, t("addonSettings.item", { n: i + 1 }))} required way={[...way, i]} value={row} />
          </div>
          <Button variant="ghost" size="sm" disabled={form.disabled} aria-label={t("addonSettings.removeItem", { name: label, n: i + 1 })} onClick={() => form.change(way, rows.filter((_, at) => at !== i))}>
            <X size={16} aria-hidden />
          </Button>
        </div>
      ))}
      <Button size="sm" disabled={form.disabled || (f.maxItems !== undefined && rows.length >= f.maxItems)} aria-label={`${t("common.add")}: ${label}`} onClick={() => form.change(way, [...rows, newDraft(item)])}>
        <Plus size={16} aria-hidden /> {t("common.add")}
      </Button>
    </Fieldset>
  );
}

/** The frame of a field of several controls, with its help and what is wrong with it as a whole. */
function Fieldset({ form, f, way, legend, children }: ControlProps & { legend: string; children: ReactNode }) {
  const note = useId();
  const error = errorOf(form.errors, pathOf(way));
  const said = error ?? hintOf(f);
  return (
    <fieldset className="mb-4 min-w-0 rounded-2xl border border-[var(--hairline)] p-4" aria-describedby={said ? note : undefined}>
      <legend className="px-1 text-[13px] font-medium text-[var(--ink-700)]">{legend}</legend>
      {said ? (
        <div id={note} role={error ? "alert" : undefined} className={error ? "mb-3 text-xs text-[var(--berry-600)]" : "mb-3 text-xs text-[var(--ink-500)]"}>
          {said}
        </div>
      ) : null}
      {children}
    </fieldset>
  );
}

/** The panel's own picker of each kind: a component of its own, as each reads a list of its own. */
const PICKERS: Record<RefKind, (props: ControlProps) => ReactNode> = {
  tariff: function TariffPicker(props) {
    const tariffs = useTariffs();
    return <ObjectSelect {...props} objects={tariffs.data} failed={tariffs.isError} />;
  },
  group: function GroupPicker(props) {
    const groups = useGroups();
    return <ObjectSelect {...props} objects={groups.data} failed={groups.isError} />;
  },
  folder: function FolderPicker(props) {
    const folders = useFolders();
    return <ObjectSelect {...props} objects={folders.data} failed={folders.isError} />;
  },
  node: function NodePicker(props) {
    const nodes = useNodes();
    return <ObjectSelect {...props} objects={nodes.data?.map((n) => ({ id: n.id, name: nodeLabel(n) }))} failed={nodes.isError} />;
  },
  inbound: function InboundPicker(props) {
    const inbounds = useInbounds();
    return <ObjectSelect {...props} objects={inbounds.data?.map((i) => ({ id: i.id, name: i.display_name || i.name }))} failed={inbounds.isError} />;
  },
  chat: function ChatPicker(props) {
    const chats = useAddonChats(props.form.iid);
    return <ObjectSelect {...props} objects={chats.data && openChats(chats.data)} failed={chats.isError} gone={(id) => t("addonChats.gone", { id })} none={t("addonChats.noChats")} />;
  },
};

function PickControl(props: ControlProps) {
  const Picker = PICKERS[props.f["x-mikan-ref"] as RefKind];
  return <Picker {...props} />;
}

/** One of the panel's objects by its name; one that is gone since it was picked stays in sight by its id. */
function ObjectSelect({
  objects,
  failed,
  gone = (id) => t("addonSettings.gone", { id }),
  none,
  ...props
}: ControlProps & {
  objects: { id: number; name: string }[] | undefined;
  failed: boolean;
  /** What is said of a picked one that is gone. */
  gone?: (id: string) => string;
  /** What to do when there is nothing to pick from. */
  none?: string;
}) {
  const { form, f, label, way } = props;
  const { input, text, error } = useControl(props);
  const isGone = text !== "" && objects !== undefined && !objects.some((o) => String(o.id) === text);
  const hint = none && objects?.length === 0 ? (
    <>
      <span className="block">{none}</span>
      <Hints f={f} />
    </>
  ) : (
    hintOf(f)
  );
  return (
    <Field label={label} htmlFor={input.id} hint={hint} error={error ?? (failed && !objects ? t("common.loadFailed") : undefined)}>
      <Select {...input} disabled={form.disabled || !objects} className="input" value={text} onChange={(e) => form.change(way, e.target.value)}>
        <option value="">{t("addons.form.notChosen")}</option>
        {isGone ? <option value={text}>{gone(text)}</option> : null}
        {objects?.map((o) => (
          <option key={o.id} value={o.id}>
            {o.name}
          </option>
        ))}
      </Select>
    </Field>
  );
}
