import { Plus, X } from "lucide-react";
import type { Schemas } from "../../../api/client";
import { Select } from "../../../components/select";
import { Button } from "../../../components/ui";
import { t } from "../../../i18n";

type Cond = Schemas["Cond"];
type CondKind = NonNullable<Cond["kind"]>;
type Group = Schemas["Group"];
type Inner = Schemas["Inner"];
type Limits = Schemas["SubRuleLimits"];
type Tariff = Schemas["TariffView"];
type ClientGroup = Schemas["GroupView"];

const OPS = ["equals", "contains", "regex"] as const;
const HEADERS = ["User-Agent", "X-Device-Os", "X-Hwid", "X-Device-Model", "X-Ver-Os", "Accept"] as const;

const HEADER_LIST = "sub-rule-headers";

/** The headers a condition is most often about, offered by the header fields (they take any name). */
export function HeaderNames({ id = HEADER_LIST }: { id?: string }) {
  return (
    <datalist id={id}>
      {HEADERS.map((h) => (
        <option key={h} value={h} />
      ))}
    </datalist>
  );
}

export const blankCond = (): Cond => ({ header: "User-Agent", op: "contains", value: "", not: false });

const placeholder = (op: Cond["op"]) => (op === "regex" ? "^Happ/\\d" : op === "equals" ? "ios" : "happ");

const condKind = (c: Cond): CondKind => c.kind ?? "header";

/**
 * When a rule applies: conditions on the headers of the request, the subscriber's tariff or
 * client group, joined by "all" or "any", and groups of conditions inside that join their own
 * the same way: (A or B) and C is the conditions "all of" C and a group "any of" A and B.
 * Without any, the rule applies to every request.
 */
export function WhenEditor({
  when,
  onChange,
  errors,
  at,
  limits,
  tariffs,
  groups,
}: {
  when: Group;
  onChange: (g: Group) => void;
  errors: Record<string, string>;
  at: string;
  limits: Limits;
  tariffs: Tariff[];
  groups: ClientGroup[];
}) {
  const total = when.conds.length + when.groups.reduce((n, g) => n + g.conds.length, 0);
  const full = total >= limits.conds;
  // The panel takes no more groups than limits.groups (resp_groups): the button stops there.
  const groupsFull = when.groups.length >= limits.groups;
  const setGroup = (i: number, g: Inner) => onChange({ ...when, groups: when.groups.map((x, j) => (j === i ? g : x)) });
  const empty = when.conds.length + when.groups.length === 0;
  return (
    <div className="flex flex-col gap-3">
      <GroupBox
        id={`${at}-top`}
        at={at}
        op={when.op}
        conds={when.conds}
        errors={errors}
        limits={limits}
        tariffs={tariffs}
        groups={groups}
        full={full}
        onOp={(op) => onChange({ ...when, op })}
        onConds={(conds) => onChange({ ...when, conds })}
      />
      {when.groups.map((g, i) => (
        <GroupBox
          key={i}
          id={`${at}-g${i}`}
          at={`${at}.groups[${i}]`}
          nested
          op={g.op}
          conds={g.conds}
          errors={errors}
          limits={limits}
          tariffs={tariffs}
          groups={groups}
          full={full}
          onOp={(op) => setGroup(i, { ...g, op })}
          onConds={(conds) => setGroup(i, { ...g, conds })}
          onRemove={() => onChange({ ...when, groups: when.groups.filter((_, j) => j !== i) })}
        />
      ))}
      {errors[`${at}.groups`] ? (
        <p className="text-xs text-[var(--berry-600)]" role="alert">
          {errors[`${at}.groups`]}
        </p>
      ) : null}
      {errors[at] ? (
        <p className="text-xs text-[var(--berry-600)]" role="alert">
          {errors[at]}
        </p>
      ) : null}
      <div className="flex flex-wrap items-center gap-2">
        <Button size="sm" disabled={full || groupsFull} onClick={() => onChange({ ...when, groups: [...when.groups, { op: "or", conds: [blankCond()] }] })} aria-label={t("settings.subRules.addGroup")} title={groupsFull ? undefined : t("settings.subRules.addGroupHint")}>
          <Plus size={16} aria-hidden /> {t("settings.subRules.addGroup")}
        </Button>
        {groupsFull && !full ? <span className="text-xs text-[var(--ink-500)]">{t("settings.subRules.groupsFull", { n: limits.groups })}</span> : null}
        {empty ? <span className="text-xs text-[var(--ink-500)]">{t("settings.subRules.everyRequestNote")}</span> : null}
      </div>
    </div>
  );
}

function GroupBox({
  id,
  at,
  nested,
  op,
  conds,
  errors,
  limits,
  tariffs,
  groups,
  full,
  onOp,
  onConds,
  onRemove,
}: {
  id: string;
  at: string;
  nested?: boolean;
  op: Group["op"];
  conds: Cond[];
  errors: Record<string, string>;
  limits: Limits;
  tariffs: Tariff[];
  groups: ClientGroup[];
  full: boolean;
  onOp: (op: Group["op"]) => void;
  onConds: (c: Cond[]) => void;
  onRemove?: () => void;
}) {
  const setCond = (i: number, patch: Partial<Cond>) => onConds(conds.map((c, j) => (j === i ? { ...c, ...patch } : c)));
  const switchKind = (i: number, kind: CondKind) => {
    const prev = conds[i]!;
    if (kind === "tariff" || kind === "group") {
      onConds(conds.map((c, j) => (j === i ? { kind, op: "equals", value: "", not: !!prev.not } : c)));
    } else {
      onConds(conds.map((c, j) => (j === i ? { header: "User-Agent", op: "contains", value: "", not: !!prev.not } : c)));
    }
  };
  const body = (
    <>
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <label htmlFor={`${id}-op`} className="basis-full text-[13px] font-medium text-[var(--ink-600)] sm:basis-auto">
          {nested ? t("settings.subRules.groupOf") : t("settings.subRules.conditions")}
        </label>
        <Select id={`${id}-op`} className="input min-w-[160px] flex-1 sm:max-w-[280px]" value={op} onChange={(e) => onOp(e.target.value as Group["op"])}>
          <option value="and">{t("settings.subRules.opAnd")}</option>
          <option value="or">{t("settings.subRules.opOr")}</option>
        </Select>
        {onRemove ? (
          <Button size="sm" variant="ghost" className="ml-auto shrink-0" aria-label={t("settings.subRules.removeGroup")} title={t("settings.subRules.removeGroup")} onClick={onRemove}>
            <X size={16} aria-hidden />
          </Button>
        ) : null}
      </div>
      <ul className="flex flex-col gap-2">
        {conds.map((c, i) => {
          const where = `${at}.conds[${i}]`;
          const kind = condKind(c);
          const error = errors[`${where}.value`] ?? errors[`${where}.kind`] ?? errors[`${where}.header`] ?? errors[`${where}.op`] ?? errors[where];
          return (
            <li key={i} className="grid grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-2 sm:grid-cols-[auto_124px_minmax(0,1fr)_auto]">
              <button type="button" className="chip-btn" aria-pressed={!!c.not} title={t("settings.subRules.notHint")} onClick={() => setCond(i, { not: !c.not })}>
                {t("settings.subRules.not")}
              </button>
              <Select className="input min-w-0" value={kind} aria-label={t("settings.subRules.kind")} onChange={(e) => switchKind(i, e.target.value as CondKind)}>
                <option value="header">{t("settings.subRules.kinds.header")}</option>
                <option value="tariff">{t("settings.subRules.kinds.tariff")}</option>
                <option value="group">{t("settings.subRules.kinds.group")}</option>
              </Select>
              {kind === "header" ? (
                <div className="col-span-3 grid grid-cols-1 gap-2 sm:col-span-1 sm:col-start-3 sm:row-start-1 sm:grid-cols-2 2xl:grid-cols-[148px_136px_minmax(0,1fr)]">
                  <input className="input mono min-w-0" list={HEADER_LIST} value={c.header ?? ""} maxLength={64} spellCheck={false} autoCapitalize="off" aria-label={t("settings.subRules.header")} aria-invalid={!!errors[`${where}.header`]} onChange={(e) => setCond(i, { header: e.target.value })} />
                  <Select className="input min-w-0" value={c.op ?? "contains"} aria-label={t("settings.subRules.compare")} onChange={(e) => setCond(i, { op: e.target.value as Cond["op"] })}>
                    {OPS.map((o) => (
                      <option key={o} value={o}>
                        {t(`settings.subRules.op.${o}`)}
                      </option>
                    ))}
                  </Select>
                  <input
                    className="input mono min-w-0 sm:col-span-2 2xl:col-span-1"
                    value={c.value}
                    maxLength={limits.value}
                    spellCheck={false}
                    autoCapitalize="off"
                    autoComplete="off"
                    placeholder={placeholder(c.op)}
                    aria-label={t("settings.subRules.value")}
                    aria-invalid={!!errors[`${where}.value`]}
                    onChange={(e) => setCond(i, { value: e.target.value })}
                  />
                </div>
              ) : kind === "tariff" ? (
                <Select className="input col-span-3 min-w-0 sm:col-span-1 sm:col-start-3 sm:row-start-1" value={c.value} aria-label={t("settings.subRules.kinds.tariff")} aria-invalid={!!errors[`${where}.value`]} onChange={(e) => setCond(i, { value: e.target.value })}>
                  <option value="">{t("settings.subRules.noTariff")}</option>
                  {c.value && !tariffs.some((tr) => String(tr.id) === c.value) ? (
                    <option value={c.value}>{t("settings.subRules.tariffMissing", { id: c.value })}</option>
                  ) : null}
                  {tariffs.map((tr) => (
                    <option key={tr.id} value={String(tr.id)}>
                      {tr.name}
                    </option>
                  ))}
                </Select>
              ) : (
                <Select className="input col-span-3 min-w-0 sm:col-span-1 sm:col-start-3 sm:row-start-1" value={c.value} aria-label={t("settings.subRules.kinds.group")} aria-invalid={!!errors[`${where}.value`]} onChange={(e) => setCond(i, { value: e.target.value })}>
                  <option value="">{t("settings.subRules.noGroup")}</option>
                  {c.value && !groups.some((gr) => String(gr.id) === c.value) ? (
                    <option value={c.value}>{t("settings.subRules.groupMissing", { id: c.value })}</option>
                  ) : null}
                  {groups.map((gr) => (
                    <option key={gr.id} value={String(gr.id)}>
                      {gr.emoji ? `${gr.emoji} ${gr.name}` : gr.name}
                    </option>
                  ))}
                </Select>
              )}
              <Button size="sm" variant="ghost" className="col-start-3 row-start-1 sm:col-start-4" aria-label={t("settings.subRules.removeCond")} title={t("settings.subRules.removeCond")} disabled={nested && conds.length === 1} onClick={() => onConds(conds.filter((_, j) => j !== i))}>
                <X size={16} aria-hidden />
              </Button>
              {error ? (
                <p className="col-span-full text-xs text-[var(--berry-600)]" role="alert">
                  {error}
                </p>
              ) : null}
            </li>
          );
        })}
      </ul>
      <div>
        <Button size="sm" disabled={full} onClick={() => onConds([...conds, blankCond()])}>
          <Plus size={16} aria-hidden /> {t("settings.subRules.addCond")}
        </Button>
        {full ? <span className="ml-2 text-xs text-[var(--ink-500)]">{t("settings.subRules.condsFull", { n: limits.conds })}</span> : null}
      </div>
    </>
  );
  return nested ? <div className="panel-soft flex flex-col gap-3 p-3">{body}</div> : <div className="flex flex-col gap-3">{body}</div>;
}
