import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useBlocker } from "@tanstack/react-router";
import { ChevronDown, ChevronUp, Plus, Trash2 } from "lucide-react";
import { useState } from "react";
import { api, unwrap, type Schemas } from "../../../api/client";
import { qk, useGroups, useSubRules, useSubTemplates, useTariffs } from "../../../api/hooks";
import { Card, SaveBar } from "../../../components/layout";
import { Confirm } from "../../../components/overlay";
import { QueryBoundary } from "../../../components/query";
import { Select } from "../../../components/select";
import { Switch, SwitchRow } from "../../../components/switch";
import { useToast } from "../../../components/toast";
import { Button, Field, Pill, Skeleton } from "../../../components/ui";
import { t, tMaybe } from "../../../i18n";
import { commit, useDraft } from "../../../lib/draft";
import { fieldErrors, onFormError } from "../../../lib/fields";
import { focusMoved, moved } from "../../../lib/reorder";
import { cleanRule } from "../../../lib/sub-rules";
import { ResponseHeaders } from "./response-headers";
import { RuleTester } from "./sub-rules-test";
import { choiceName, CORES, coreName } from "./sub-templates/model";
import { HeaderNames, WhenEditor, blankCond } from "./sub-rules-when";

type Rule = Schemas["Rule"];
type Cond = Schemas["Cond"];
type Action = Schemas["Action"];
type Group = Schemas["Group"];
type Limits = Schemas["SubRuleLimits"];
type Tariff = Schemas["TariffView"];
type ClientGroup = Schemas["GroupView"];
type Draft = { rules: Rule[]; builtin: boolean };

const RESPONDS = ["serve", "stub", "403", "404", "html", "drop"] as const;

// A rule's card is the place's (the rules have no ids): its buttons are named by the place.
const cardId = (i: number) => `sub-rule-${i}`;

/**
 * What the subscription answers a request by its headers, before anything is made for it:
 * rules in order, the first that matches decides, then the built-in protection and the list
 * of blocked apps. The whole list is one draft, saved at once; the tester runs the draft.
 */
export function SubResponses() {
  const q = useSubRules();
  return (
    <QueryBoundary query={q} pending={<Skeleton style={{ height: 320, borderRadius: 20 }} />} wrap={(state) => <section className="card glass">{state}</section>}>
      {(v) => <ResponsesForm v={v} />}
    </QueryBoundary>
  );
}

const example = (name: string, when: Group, action: Action): Rule => ({ name, enabled: true, when, do: action });

// Rules to start from, one tap each: the admin changes the words and the values.
const EXAMPLES: { key: "scrapers" | "browsers" | "tv" | "ios"; rule: () => Rule }[] = [
  {
    key: "scrapers",
    rule: () => example(t("settings.subRules.ex.scrapers"), { op: "or", conds: [{ header: "User-Agent", op: "regex", value: "(?i)curl|wget|python-requests|go-http-client", not: false }], groups: [] }, { respond: "403" }),
  },
  {
    key: "browsers",
    rule: () => example(t("settings.subRules.ex.browsers"), { op: "and", conds: [{ header: "User-Agent", op: "contains", value: "mozilla", not: false }], groups: [] }, { respond: "html", html: t("settings.subRules.ex.browsersHtml") }),
  },
  {
    key: "tv",
    rule: () => example(t("settings.subRules.ex.tv"), { op: "and", conds: [{ header: "User-Agent", op: "contains", value: "tv", not: false }], groups: [] }, { respond: "serve", skip_hwid: true }),
  },
  {
    key: "ios",
    rule: () =>
      example(
        t("settings.subRules.ex.ios"),
        {
          op: "and",
          conds: [{ header: "X-Device-Os", op: "equals", value: "ios", not: false }],
          groups: [
            {
              op: "or",
              conds: [
                { header: "User-Agent", op: "contains", value: "happ", not: false },
                { header: "User-Agent", op: "contains", value: "incy", not: false },
              ],
            },
          ],
        },
        { respond: "serve", format: "xray" },
      ),
  },
];

function ResponsesForm({ v }: { v: Schemas["SubRulesView"] }) {
  const qc = useQueryClient();
  const toast = useToast();
  const tariffs = useTariffs().data ?? [];
  const groups = useGroups().data ?? [];
  const { draft, setDraft, dirty, reset } = useDraft<Draft>({ rules: v.rules, builtin: v.builtin });
  const [open, setOpen] = useState<number | null>(null);
  // The place (from 1) of the rule the tester found; any edit makes it stale.
  const [fired, setFired] = useState(0);
  const [said, setSaid] = useState("");
  const save = useMutation({
    mutationFn: (d: Draft) => unwrap(api.PUT("/api/v1/sub-rules", { body: { rules: d.rules.map(cleanRule), builtin: d.builtin } })),
    onSuccess: (next, sent) => {
      qc.setQueryData(qk.subRules, next);
      setDraft(commit({ rules: next.rules, builtin: next.builtin }, sent));
      toast.ok(t("settings.subRules.saved"));
    },
    // The rule a refusal is about opens, so that the message is in sight.
    onError: (e) =>
      onFormError(e, toast, (fields) => {
        const at = Object.keys(fields)
          .map((k) => /^rules\[(\d+)\]/.exec(k)?.[1])
          .find((i) => i !== undefined);
        if (at !== undefined) setOpen(Number(at));
      }),
  });
  const errors = fieldErrors(save.error);
  const leave = useBlocker({
    shouldBlockFn: ({ current, next }) => {
      const s = next.search as { tab?: string; part?: string };
      return dirty && (current.pathname !== next.pathname || s.tab !== "subscription" || s.part !== "responses");
    },
    enableBeforeUnload: () => dirty,
    withResolver: true,
  });
  const edit = (f: (d: Draft) => Draft) => {
    setDraft(f);
    setFired(0);
  };
  const setRule = (i: number, rule: Rule) => edit((d) => ({ ...d, rules: d.rules.map((r, j) => (j === i ? rule : r)) }));
  // A refusal names a rule by its place in the rules sent (rules[2].name): a move or a removal
  // puts other rules in those places, so it goes; an edit in place keeps it.
  const move = (i: number, step: -1 | 1) => {
    const rule = draft.rules[i]!;
    const to = i + step;
    edit((d) => ({ ...d, rules: moved(d.rules, i, step) }));
    setOpen((o) => (o === i ? to : o === to ? i : o));
    save.reset();
    setSaid(t("reorder.moved", { name: rule.name || t("settings.subRules.unnamed"), n: to + 1, total: draft.rules.length }));
    focusMoved(step, `${cardId(to)}-up`, `${cardId(to)}-down`);
  };
  const remove = (i: number) => {
    edit((d) => ({ ...d, rules: d.rules.filter((_, j) => j !== i) }));
    setOpen(null);
    save.reset();
  };
  const add = (rule: Rule) => {
    edit((d) => ({ ...d, rules: [...d.rules, rule] }));
    setOpen(draft.rules.length);
  };
  const full = draft.rules.length >= v.limits.rules;
  const blank = () => example(t("settings.subRules.newName", { n: draft.rules.length + 1 }), { op: "and", conds: [blankCond()], groups: [] }, { respond: "serve" });
  return (
    <div className="flex flex-col gap-4">
      <HeaderNames />
      <Card
        title={t("settings.subRules.title")}
        sub={t("settings.subRules.sub")}
        aside={
          <Button size="sm" disabled={full} onClick={() => add(blank())}>
            <Plus size={16} aria-hidden /> {t("settings.subRules.add")}
          </Button>
        }
      >
        {draft.rules.length === 0 ? (
          <div className="panel-soft p-4">
            <p className="text-[13px] text-[var(--ink-600)]">{t("settings.subRules.empty")}</p>
            <div className="mt-3 flex flex-wrap gap-2" role="group" aria-label={t("settings.subRules.examples")}>
              {EXAMPLES.map((x) => (
                <button key={x.key} type="button" className="chip-btn" onClick={() => add(x.rule())}>
                  + {t(`settings.subRules.ex.${x.key}`)}
                </button>
              ))}
            </div>
          </div>
        ) : (
          <ol className="flex flex-col gap-3">
            {draft.rules.map((r, i) => (
              <RuleCard
                key={i}
                i={i}
                n={draft.rules.length}
                rule={r}
                open={open === i}
                fires={fired === i + 1}
                errors={errors}
                limits={v.limits}
                formats={v.formats}
                tariffs={tariffs}
                groups={groups}
                onToggle={() => setOpen(open === i ? null : i)}
                onChange={(rule) => setRule(i, rule)}
                onMove={(by) => move(i, by)}
                onRemove={() => remove(i)}
              />
            ))}
          </ol>
        )}
        <p className="sr-only" role="status" aria-live="polite">
          {said}
        </p>
        {full ? <p className="mt-3 text-xs text-[var(--ink-500)]">{t("settings.subRules.full", { n: v.limits.rules })}</p> : null}
        <p className="mt-3 text-xs text-[var(--ink-500)]">{t("settings.subRules.order")}</p>
      </Card>
      <Card title={t("settings.subRules.builtinTitle")} sub={t("settings.subRules.builtinSub")} i={2}>
        <SwitchRow label={t("settings.subRules.builtinOn")} sub={draft.builtin ? t("settings.subRules.builtinOnSub") : t("settings.subRules.builtinOffSub")} checked={draft.builtin} onChange={(builtin) => edit((d) => ({ ...d, builtin }))} />
      </Card>
      <RuleTester rules={draft.rules} builtin={draft.builtin} tariffs={tariffs} groups={groups} onResult={setFired} />
      <SaveBar
        dirty={dirty}
        saving={save.isPending}
        onSave={() => save.mutate(draft)}
        onReset={() => {
          reset();
          setOpen(null);
          setFired(0);
        }}
      />
      <Confirm open={leave.status === "blocked"} onOpenChange={(o) => !o && leave.reset?.()} title={t("settings.page.leaveTitle")} text={t("settings.subRules.leaveText")} confirm={t("settings.page.leaveConfirm")} danger onConfirm={() => leave.proceed?.()} />
    </div>
  );
}

function condSummary(c: Cond, tariffs: Tariff[], groups: ClientGroup[]): string {
  const neg = c.not ? `${t("settings.subRules.not")} ` : "";
  if (c.kind === "tariff") {
    if (!c.value) return `${neg}${t("settings.subRules.noTariff")}`;
    const name = tariffs.find((x) => String(x.id) === c.value)?.name ?? t("settings.subRules.tariffMissing", { id: c.value });
    return `${neg}${t("settings.subRules.kinds.tariff")} «${name}»`;
  }
  if (c.kind === "group") {
    if (!c.value) return `${neg}${t("settings.subRules.noGroup")}`;
    const g = groups.find((x) => String(x.id) === c.value);
    const name = g ? (g.emoji ? `${g.emoji} ${g.name}` : g.name) : t("settings.subRules.groupMissing", { id: c.value });
    return `${neg}${t("settings.subRules.kinds.group")} «${name}»`;
  }
  return `${neg}${c.header ?? ""} ${t(`settings.subRules.op.${c.op ?? "contains"}`)} «${c.value}»`;
}

/** What a rule says in one line: the first condition, how many more, and the answer. */
function summary(rule: Rule, tariffs: Tariff[], groups: ClientGroup[]): string {
  const conds = [...rule.when.conds, ...rule.when.groups.flatMap((g) => g.conds)];
  let when = t("settings.subRules.everyRequest");
  if (conds[0]) {
    when = `${condSummary(conds[0], tariffs, groups)}${conds.length > 1 ? ` +${conds.length - 1}` : ""}`;
  }
  const format = rule.do.format ? ` · ${formatName(rule.do.format)}` : "";
  return `${when} → ${t(`settings.subRules.do.${rule.do.respond}`)}${format}`;
}

const formatName = (f: string) => tMaybe(`settings.subRules.format.${f}`) ?? f;

function RuleCard({
  i,
  n,
  rule,
  open,
  fires,
  errors,
  limits,
  formats,
  tariffs,
  groups,
  onToggle,
  onChange,
  onMove,
  onRemove,
}: {
  i: number;
  n: number;
  rule: Rule;
  open: boolean;
  fires: boolean;
  errors: Record<string, string>;
  limits: Limits;
  formats: string[];
  tariffs: Tariff[];
  groups: ClientGroup[];
  onToggle: () => void;
  onChange: (r: Rule) => void;
  onMove: (by: -1 | 1) => void;
  onRemove: () => void;
}) {
  const id = cardId(i);
  const at = `rules[${i}]`;
  const wrong = Object.keys(errors).some((k) => k === at || k.startsWith(`${at}.`));
  return (
    <li className="panel-soft" style={wrong ? { borderColor: "var(--berry-600)" } : undefined}>
      <div className="flex flex-wrap items-center gap-3 p-3">
        <Switch checked={rule.enabled} label={t("settings.subRules.enabled", { name: rule.name })} onChange={(enabled) => onChange({ ...rule, enabled })} />
        <button type="button" className={`min-w-0 flex-1 basis-40 text-left ${rule.enabled ? "" : "opacity-60"}`} aria-expanded={open} aria-controls={id} onClick={onToggle}>
          <span className="block truncate text-[14px] font-medium">{rule.name || t("settings.subRules.unnamed")}</span>
          <span className="line-clamp-2 text-xs break-words text-[var(--ink-500)]">{summary(rule, tariffs, groups)}</span>
        </button>
        {fires ? <Pill tone="ok">{t("settings.subRules.fires")}</Pill> : null}
        {wrong && !open ? <Pill tone="bad">{t("settings.subRules.hasError")}</Pill> : null}
        <div className="flex items-center">
          <Button id={`${id}-up`} size="sm" variant="ghost" aria-label={t("settings.subRules.up", { name: rule.name })} title={t("settings.subRules.up", { name: rule.name })} disabled={i === 0} onClick={() => onMove(-1)}>
            <ChevronUp size={16} aria-hidden />
          </Button>
          <Button id={`${id}-down`} size="sm" variant="ghost" aria-label={t("settings.subRules.down", { name: rule.name })} title={t("settings.subRules.down", { name: rule.name })} disabled={i === n - 1} onClick={() => onMove(1)}>
            <ChevronDown size={16} aria-hidden />
          </Button>
          <Button size="sm" variant="danger" aria-label={t("settings.subRules.remove", { name: rule.name })} title={t("settings.subRules.remove", { name: rule.name })} onClick={onRemove}>
            <Trash2 size={16} aria-hidden />
          </Button>
        </div>
      </div>
      {open ? (
        <div id={id} className="flex flex-col gap-4 border-t border-[var(--hairline)] p-4">
          <Field label={t("settings.subRules.name")} htmlFor={`${id}-name`} error={errors[`${at}.name`]}>
            <input id={`${id}-name`} className="input" value={rule.name} maxLength={limits.name} aria-invalid={!!errors[`${at}.name`]} onChange={(e) => onChange({ ...rule, name: e.target.value })} />
          </Field>
          <section aria-labelledby={`${id}-when`}>
            <h4 id={`${id}-when`} className="mb-2 text-[13px] font-semibold">
              {t("settings.subRules.when")}
            </h4>
            <WhenEditor when={rule.when} onChange={(when) => onChange({ ...rule, when })} errors={errors} at={`${at}.when`} limits={limits} tariffs={tariffs} groups={groups} />
          </section>
          <section aria-labelledby={`${id}-do`}>
            <h4 id={`${id}-do`} className="mb-2 text-[13px] font-semibold">
              {t("settings.subRules.then")}
            </h4>
            <ActionEditor id={id} at={`${at}.do`} a={rule.do} onChange={(a) => onChange({ ...rule, do: a })} errors={errors} limits={limits} formats={formats} />
          </section>
        </div>
      ) : null}
    </li>
  );
}

function ActionEditor({ id, at, a, onChange, errors, limits, formats }: { id: string; at: string; a: Action; onChange: (a: Action) => void; errors: Record<string, string>; limits: Limits; formats: string[] }) {
  const set = (patch: Partial<Action>) => onChange({ ...a, ...patch });
  const has = (...responds: Action["respond"][]) => responds.includes(a.respond);
  const headers = a.headers ?? [];
  return (
    <div className="flex flex-col gap-3">
      <Field label={t("settings.subRules.respond")} htmlFor={`${id}-respond`} hint={t(`settings.subRules.respondHint.${a.respond}`)} error={errors[`${at}.respond`]}>
        <Select id={`${id}-respond`} className="input max-w-[320px]" value={a.respond} onChange={(e) => set({ respond: e.target.value as Action["respond"] })}>
          {RESPONDS.map((r) => (
            <option key={r} value={r}>
              {t(`settings.subRules.do.${r}`)}
            </option>
          ))}
        </Select>
      </Field>
      {has("serve", "stub") ? (
        <Field label={t("settings.subRules.formatLabel")} htmlFor={`${id}-format`} hint={t("settings.subRules.formatHint")} error={errors[`${at}.format`]}>
          <Select id={`${id}-format`} className="input max-w-[320px]" value={a.format ?? ""} onChange={(e) => set({ format: e.target.value })}>
            <option value="">{t("settings.subRules.formatAuto")}</option>
            {formats.map((f) => (
              <option key={f} value={f}>
                {formatName(f)}
              </option>
            ))}
          </Select>
        </Field>
      ) : null}
      {has("serve") ? <TemplateSelect id={id} at={at} a={a} set={set} errors={errors} /> : null}
      {has("serve") ? <SwitchRow label={t("settings.subRules.skipHwid")} sub={t("settings.subRules.skipHwidSub")} checked={!!a.skip_hwid} onChange={(skip_hwid) => set({ skip_hwid })} /> : null}
      {has("stub") ? (
        <Field label={t("settings.subRules.stubText")} htmlFor={`${id}-text`} hint={t("settings.subRules.stubTextHint")} error={errors[`${at}.text`]}>
          <textarea id={`${id}-text`} className="input min-h-[72px]" rows={3} value={a.text ?? ""} maxLength={limits.text} aria-invalid={!!errors[`${at}.text`]} onChange={(e) => set({ text: e.target.value })} />
        </Field>
      ) : null}
      {has("html") ? (
        <Field label={t("settings.subRules.page")} htmlFor={`${id}-html`} hint={t("settings.subRules.pageHint", { used: (a.html ?? "").length, max: limits.html })} error={errors[`${at}.html`]}>
          <textarea id={`${id}-html`} className="input mono min-h-[160px]" value={a.html ?? ""} maxLength={limits.html} spellCheck={false} aria-invalid={!!errors[`${at}.html`]} onChange={(e) => set({ html: e.target.value })} />
        </Field>
      ) : null}
      {has("drop") ? <p className="text-xs text-[var(--ink-500)]">{t("settings.subRules.dropNote")}</p> : null}
      {has("serve", "stub", "403", "404", "html") ? (
        <div>
          <div className="mb-2 text-[13px] font-medium text-[var(--ink-600)]">{t("settings.subRules.extraHeaders")}</div>
          <ResponseHeaders
            headers={headers}
            onChange={(hs) => set({ headers: hs })}
            errorOf={(j, part) => errors[`${at}.headers[${j}].${part}`]}
            listError={errors[`${at}.headers`]}
            max={limits.headers}
          />
        </div>
      ) : null}
    </div>
  );
}

// The cores whose templates a profile of the format is made of: its own, and Clash's, which
// sing-box and Xray read when they have none of their own. The links have no template.
const FORMAT_CORES: Record<string, Schemas["SubTemplateHead"]["core"][]> = { clash: ["mihomo"], singbox: ["singbox", "mihomo"], xray: ["xray", "mihomo"], uri: [] };

/** The template the profile is made of, by the cores the rule's format reads; none: the core's default. */
function TemplateSelect({ id, at, a, set, errors }: { id: string; at: string; a: Action; set: (patch: Partial<Action>) => void; errors: Record<string, string> }) {
  const templates = useSubTemplates();
  const all = templates.data?.templates ?? [];
  const cores = a.format ? (FORMAT_CORES[a.format] ?? CORES) : CORES;
  // A template a change of the format left out stays listed, so that the select shows what is saved.
  const listed = all.filter((x) => cores.includes(x.core) || x.id === a.template);
  if (cores.length === 0 && !a.template) return null;
  return (
    <Field label={t("settings.subRules.template")} htmlFor={`${id}-template`} hint={t("settings.subRules.templateHint")} error={errors[`${at}.template`]}>
      {templates.isError ? (
        <span className="flex flex-wrap items-center gap-2 text-[13px]">
          {t("common.loadFailed")}
          <Button size="sm" variant="ghost" loading={templates.isFetching} onClick={() => templates.refetch()}>
            {t("common.retry")}
          </Button>
        </span>
      ) : (
      <Select
        id={`${id}-template`}
        className="input max-w-[320px]"
        value={String(a.template ?? 0)}
        disabled={templates.isPending}
        aria-busy={templates.isPending}
        onChange={(e) => set({ template: Number(e.target.value) || undefined })}
      >
        <option value="0">{t("settings.subRules.templateDefault")}</option>
        {/* The saved template stays shown while the list loads, or if it is gone from it. */}
        {a.template && !listed.some((x) => x.id === a.template) ? <option value={String(a.template)}>{t("settings.subRules.templateMissing", { id: a.template })}</option> : null}
        {CORES.filter((c) => listed.some((x) => x.core === c)).map((c) => (
          <optgroup key={c} label={coreName(c)}>
            {listed
              .filter((x) => x.core === c)
              .map((x) => (
                <option key={x.id} value={String(x.id)}>
                  {x.default ? `${choiceName(x)} · ${t("settings.subTemplates.default")}` : choiceName(x)}
                </option>
              ))}
          </optgroup>
        ))}
      </Select>
      )}
    </Field>
  );
}
