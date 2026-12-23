// The permissions of a window of consent with the controls that narrow them (addon-consent-model.ts
// says what each holds). The texts are the panel's; why the addon needs a permission is its author's.
import { useState, type ReactNode } from "react";
import { useFolders, useGroups, useTariffs } from "../../api/hooks";
import { Select } from "../../components/select";
import { parseTags } from "../../components/tags";
import { Field, Pill } from "../../components/ui";
import { t } from "../../i18n";
import {
  errorPaths,
  fieldsGiven,
  isGiven,
  isRechosen,
  numberText,
  objectsChoice,
  objectsOf,
  pricesOf,
  scaleOf,
  SEGMENT,
  SEGMENT_STATES,
  segmentOf,
  withGiven,
  withScope,
  type ConsentDraft,
  type ConsentLimit,
  type ConsentScope,
  type ConsentWindow,
  type OfferedScope,
  type PriceText,
  type ScopeDraft,
  type ScopeOffer,
  type Segment,
} from "./addon-consent-model";

const DANGER_TONE = { low: "off", sens: "warn", crit: "bad" } as const;

export function DangerPill({ danger }: { danger: ConsentWindow["danger"] }) {
  return <Pill tone={DANGER_TONE[danger]}>{t(`addonConsent.danger.${danger}`)}</Pill>;
}

/** What the controls of the window share. */
export type Choosing = {
  /** Starts the ids of the controls. */
  id: string;
  w: ScopeOffer;
  draft: ConsentDraft;
  errors: Readonly<Record<string, string>>;
  disabled: boolean;
  change: (draft: ConsentDraft) => void;
};

export function ScopeList({ choosing }: { choosing: Choosing }) {
  return (
    <ul className="flex flex-col gap-4">
      {choosing.w.scopes.map((s) => (
        <ScopeItem key={s.scope} choosing={choosing} s={s} />
      ))}
    </ul>
  );
}

function ScopeItem({ choosing, s }: { choosing: Choosing; s: OfferedScope }) {
  const { w, draft, errors, disabled, change } = choosing;
  const given = isGiven(s, draft);
  const outdated = given && isRechosen(s, draft.scopes[s.scope] ?? {}) ? s.textsOf : undefined;
  const error = errors[errorPaths.scope(s.scope)];
  const countsAs = s.selectors?.find((x) => x.objects === s.counts_as)?.title ?? s.counts_as;
  return (
    <li className="panel-soft p-4 text-[13px]">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-semibold">{s.title}</span>
        {outdated ? null : <DangerPill danger={s.danger} />}
        <span className="mono text-xs text-[var(--ink-500)]">{s.scope}</span>
        {s.optional ? (
          <label className="ml-auto flex items-center gap-2">
            <input type="checkbox" className="check" checked={given} disabled={disabled} aria-label={t("addonConsent.giveScope", { scope: s.title })} onChange={(e) => change(withGiven(w, draft, s.scope, e.target.checked))} />
            {t("addonConsent.give")}
          </label>
        ) : (
          <span className="ml-auto text-xs text-[var(--ink-500)]">{t("addonConsent.required")}</span>
        )}
      </div>
      {outdated ? <NewChoice s={s} d={draft.scopes[s.scope] ?? {}} textsOf={outdated} /> : <p className="mt-2 break-words">{s.text}</p>}
      {s.why ? (
        <p className="mt-1 text-xs break-words text-[var(--ink-500)]">
          {t("addonConsent.why")} <bdi>{s.why}</bdi>
        </p>
      ) : null}
      {countsAs && !outdated ? <p className="mt-1 text-xs text-[var(--honey-600)]">{t("addonConsent.countsAs", { objects: countsAs })}</p> : null}
      {given && s.note ? <p className="mt-2 text-xs text-[var(--honey-600)]">{s.note}</p> : null}
      {error ? (
        <p role="alert" className="mt-2 text-xs text-[var(--berry-600)]">
          {error}
        </p>
      ) : null}
      {given ? <ScopeControls choosing={choosing} s={s} /> : null}
    </li>
  );
}

/** A choice the panel has not told the text and the level of: what is chosen, beside what the text it gave is of. */
function NewChoice({ s, d, textsOf }: { s: ConsentScope; d: ScopeDraft; textsOf: "given" | "asked" }) {
  const objects = objectsOf(s, d);
  const fields = fieldsGiven(s, d);
  const chosen = [s.selectors?.find((x) => x.objects === objects)?.title, ...(s.fields ?? []).filter((f) => fields.includes(f.class)).map((f) => f.title)].filter(Boolean);
  return (
    <>
      {s.text ? <p className="mt-2 break-words text-[var(--ink-500)]">{t(`addonInstall.edit.textOf.${textsOf}`, { text: s.text })}</p> : null}
      {chosen.length > 0 ? <p className="mt-1 break-words">{t("addonInstall.edit.chosen", { what: chosen.join(", ") })}</p> : null}
      <p className="mt-1 text-xs text-[var(--honey-600)]">{t("addonInstall.edit.unassessed")}</p>
    </>
  );
}

/** What of a given scope the admin may make smaller, nothing where there is no choice. */
function ScopeControls({ choosing, s }: { choosing: Choosing; s: ConsentScope }) {
  const { draft, disabled } = choosing;
  const d = draft.scopes[s.scope] ?? {};
  const set = (change: ScopeDraft) => choosing.change(withScope(draft, s.scope, change));
  const id = `${choosing.id}-${s.scope}`;
  const objects = objectsOf(s, d);
  const limits = (s.limits ?? []).filter((l) => l.max > 0);
  const fields = fieldsGiven(s, d);
  return (
    <div className="mt-3 empty:hidden">
      {s.selectors ? (
        <Field label={t("addonConsent.objects")} htmlFor={`${id}-objects`}>
          <Select id={`${id}-objects`} className="input" value={objects} disabled={disabled} onChange={(e) => set(objectsChoice(e.target.value))}>
            {s.selectors.map((x) => (
              <option key={x.objects} value={x.objects}>
                {x.title}
              </option>
            ))}
          </Select>
        </Field>
      ) : null}
      {objects === SEGMENT ? <SegmentFields id={id} segment={segmentOf(s, d)} error={choosing.errors[errorPaths.segment(s.scope)]} disabled={disabled} set={(segment) => set({ segment })} /> : null}
      {s.fields?.length ? (
        <Checks
          label={t("addonConsent.fields")}
          options={s.fields.map((f) => ({ id: f.class, name: f.title }))}
          chosen={fields}
          disabled={disabled}
          onChange={(next) => set({ fields: next })}
        />
      ) : null}
      {limits.map((l) => (
        <LimitField key={l.name} id={`${id}-${l.name}`} l={l} text={d.limits?.[l.name]} error={choosing.errors[errorPaths.limit(s.scope, l.name)]} disabled={disabled} set={(text) => set({ limits: { ...d.limits, [l.name]: text } })} />
      ))}
      {s.lists?.map((l) => (
        <Checks key={l.name} label={l.title} options={l.options} chosen={d.lists?.[l.name] ?? l.chosen} disabled={disabled} empty={t("addonConsent.noTariffs")} onChange={(next) => set({ lists: { ...d.lists, [l.name]: next } })} />
      ))}
      {s.ranges?.map((r) => {
        const prices = pricesOf(r, d);
        return r.currencies.map(({ code }) => (
          <PriceField
            key={`${r.name} ${code}`}
            label={`${r.title}, ${code}`}
            price={prices[code]}
            error={choosing.errors[errorPaths.range(s.scope, r.name, code)]}
            disabled={disabled}
            set={(price) => set({ ranges: { ...d.ranges, [r.name]: { ...prices, [code]: price } } })}
          />
        ));
      })}
    </div>
  );
}

function LimitField({ id, l, text, error, disabled, set }: { id: string; l: ConsentLimit; text: string | undefined; error: string | undefined; disabled: boolean; set: (text: string) => void }) {
  const scale = scaleOf(l);
  const label = "bytes" in scale ? `${l.title}, ${t(`units.${scale.unit}`)}` : l.title;
  return (
    <Field label={label} htmlFor={id} hint={t("addonConsent.most", { max: numberText(l.max, scale) })} error={error}>
      <input id={id} className="input mono max-w-[200px]" inputMode="decimal" autoComplete="off" value={text ?? numberText(l.value, scale)} disabled={disabled} aria-invalid={!!error} onChange={(e) => set(e.target.value)} />
    </Field>
  );
}

const NO_PRICE: PriceText = { min: "", max: "" };

/** The bounds of the prices in one currency; both left empty, the addon sets none in it. */
function PriceField({ label, price = NO_PRICE, error, disabled, set }: { label: string; price?: PriceText; error: string | undefined; disabled: boolean; set: (price: PriceText) => void }) {
  return (
    <Field label={label} hint={t("addonConsent.noPrices")} error={error}>
      <div className="flex items-center gap-2">
        {(["min", "max"] as const).map((end) => (
          <input
            key={end}
            className="input mono max-w-[140px]"
            inputMode="decimal"
            autoComplete="off"
            placeholder={t(`addonConsent.price.${end}`)}
            aria-label={`${label}, ${t(`addonConsent.price.${end}`)}`}
            aria-invalid={!!error}
            value={price[end]}
            disabled={disabled}
            onChange={(e) => set({ ...price, [end]: e.target.value })}
          />
        ))}
      </div>
    </Field>
  );
}

/** Some of the panel's things to pick, by boxes. What was picked and is gone since stays in sight. */
function Checks<T extends string | number>({ label, options, chosen, disabled, empty, onChange }: { label: string; options: { id: T; name: ReactNode }[] | undefined; chosen: T[]; disabled: boolean; empty?: string; onChange: (next: T[]) => void }) {
  const gone = options ? chosen.filter((id) => !options.some((o) => o.id === id)) : [];
  const all = [...gone.map((id) => ({ id, name: t("addonSettings.gone", { id }) as ReactNode })), ...(options ?? [])];
  return (
    <Field label={label} hint={options && all.length === 0 ? empty : undefined}>
      <div className="flex max-h-48 flex-wrap gap-x-4 gap-y-2 overflow-y-auto py-1">
        {all.map((o) => (
          <label key={o.id} className="flex min-w-0 items-center gap-2 text-[13px]">
            <input type="checkbox" className="check shrink-0" checked={chosen.includes(o.id)} disabled={disabled} onChange={(e) => onChange(e.target.checked ? [...chosen, o.id] : chosen.filter((id) => id !== o.id))} />
            <span className="min-w-0 break-words">{o.name}</span>
          </label>
        ))}
      </div>
    </Field>
  );
}

/** The conditions of a segment: a subscription is in it when it has one of the values of every list that has any. */
function SegmentFields({ id, segment, error, disabled, set }: { id: string; segment: Segment; error: string | undefined; disabled: boolean; set: (segment: Segment) => void }) {
  const tariffs = useTariffs();
  const groups = useGroups();
  const folders = useFolders();
  // As typed: the comma just put after a tag is no tag yet.
  const [tags, setTags] = useState(() => segment.tags?.join(", ") ?? "");
  const failed = [tariffs, groups, folders].some((q) => q.isError && !q.data);
  const lists = [
    { key: "tariffs", label: t("addonConsent.segment.tariffs"), options: tariffs.data },
    { key: "groups", label: t("addonConsent.segment.groups"), options: groups.data },
    { key: "folders", label: t("addonConsent.segment.folders"), options: folders.data },
  ] as const;
  return (
    <fieldset className="mb-4 min-w-0 rounded-2xl border border-[var(--hairline)] p-4">
      <legend className="px-1 font-medium">{t("addonConsent.segment.title")}</legend>
      <p role={error ? "alert" : undefined} className={error ? "mb-3 text-xs text-[var(--berry-600)]" : "mb-3 text-xs text-[var(--ink-500)]"}>
        {error ?? t("addonConsent.segment.hint")}
      </p>
      {failed ? <p className="mb-3 text-xs text-[var(--berry-600)]">{t("common.loadFailed")}</p> : null}
      {lists.map(({ key, label, options }) =>
        options?.length || segment[key]?.length ? <Checks key={key} label={label} options={options?.map(({ id: at, name }) => ({ id: at, name }))} chosen={segment[key] ?? []} disabled={disabled} onChange={(next) => set({ ...segment, [key]: next })} /> : null,
      )}
      <Checks label={t("addonConsent.segment.states")} options={SEGMENT_STATES.map((state) => ({ id: state as string, name: t(`states.${state}`) }))} chosen={segment.states ?? []} disabled={disabled} onChange={(states) => set({ ...segment, states })} />
      <Field label={t("addonConsent.segment.tags")} htmlFor={`${id}-tags`} hint={t("addonConsent.segment.tagsHint")}>
        <input
          id={`${id}-tags`}
          className="input"
          autoComplete="off"
          value={tags}
          disabled={disabled}
          onChange={(e) => {
            setTags(e.target.value);
            set({ ...segment, tags: parseTags(e.target.value) });
          }}
        />
      </Field>
    </fieldset>
  );
}
