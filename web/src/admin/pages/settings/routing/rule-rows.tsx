import { AlertTriangle, Plus, Trash2, X } from "lucide-react";
import { useState, type ReactNode } from "react";
import { Select } from "../../../../components/select";
import { SortableList } from "../../../../components/sortable";
import { Button, Segmented } from "../../../../components/ui";
import { t } from "../../../../i18n";
import {
  LOGIC_OPS,
  newComment,
  newRule,
  rowOf,
  rowsOf,
  RULE_TYPES,
  serverKind,
  takesNoResolve,
  takesOp,
  textOf,
  withCond,
  withOp,
  withoutCond,
  type Cond,
  type LogicLine,
  type RuleLine,
  type RuleRow,
} from "./rule-model";
import { RuleError, RuleExamples } from "./rules-text";
import { serverOptions, useServerTargets } from "./targets";

// As many rules as the server takes (routing.MaxRules); comments are not counted.
const MAX_RULES = 500;
// As many conditions as the server takes in one logic rule (routing.MaxLogicConditions).
const MAX_CONDS = 16;

/**
 * The admin's own rules as rows put in order by dragging: a rule is "type · value · where"
 * (and no-resolve for the types that resolve), a logic one its conditions under И / ИЛИ / НЕ
 * and one target, a comment stays a row of its own. The text is the draft: an edit here writes
 * it again line for line, and a text changed elsewhere (the text view, a discard) makes the
 * rows again. badLine is the line a refusal names; targets are the policies and groups a rule
 * may send to, the panel's nodes, connections and protocols besides.
 */
export function RuleRows({ value, onChange, error, badLine, targets }: { value: string; onChange: (f: (v: string) => string) => void; error?: string; badLine: number; targets: string[] }) {
  // The rows of the text and the line of each, made again only when the text is not theirs:
  // React renders again with them before anything is shown.
  const [made, setMade] = useState(() => ({ text: value, ...rowsOf(value) }));
  if (made.text !== value) setMade({ text: value, ...rowsOf(value) });
  const servers = useServerTargets();
  const { rows, lines } = made;
  const byKey = new Map(rows.map((r) => [r.key, r]));
  const commit = (next: RuleRow[]) => {
    const text = textOf(next);
    setMade({ text, rows: next, lines: next.map((_, i) => i + 1) });
    onChange(() => text);
  };
  const set = (row: RuleRow) => commit(rows.map((x) => (x.key === row.key ? row : x)));
  const rules = rows.filter((r) => r.kind === "rule" || r.kind === "logic").length;
  const main = targets.includes("PROXY") ? "PROXY" : (targets[0] ?? "DIRECT");
  return (
    <>
      {rows.length ? (
        <SortableList values={rows.map((r) => r.key)} onReorder={(keys) => commit(keys.map((k) => byKey.get(k)!))} label={t("settings.rules")} nameOf={(k) => nameOf(byKey.get(k)!)}>
          {(k, i) => <RowFields row={byKey.get(k)!} bad={lines[i] === badLine} targets={targets} servers={servers} onChange={set} onRemove={() => commit(rows.filter((x) => x.key !== k))} />}
        </SortableList>
      ) : (
        <p className="text-[13px] text-[var(--ink-500)]">{t("settings.rulesRows.empty")}</p>
      )}
      <div className="mt-3 flex flex-wrap gap-2">
        <Button variant="ghost" size="sm" disabled={rules >= MAX_RULES} onClick={() => commit([...rows, newRule(main)])}>
          <Plus size={16} aria-hidden /> {t("settings.rulesRows.addRule")}
        </Button>
        <Button variant="ghost" size="sm" onClick={() => commit([...rows, newComment()])}>
          <Plus size={16} aria-hidden /> {t("settings.rulesRows.addComment")}
        </Button>
      </div>
      <RuleError error={error} />
      <RuleExamples onAdd={(rule) => rules < MAX_RULES && commit([...rows, rowOf(rule)])} />
    </>
  );
}

/** A row's name for screen readers: what tells it from the others. */
function nameOf(row: RuleRow): string {
  switch (row.kind) {
    case "rule":
      return `${row.type} ${row.value || "…"} → ${row.target}`;
    case "logic":
      return `${row.op} (${row.conds.map((c) => `${c.type} ${c.value || "…"}`).join(", ")}) → ${row.target}`;
    default:
      return row.text;
  }
}

// The panel's targets of servers, and whether they are loading still.
type Servers = ReturnType<typeof useServerTargets>;

type RowProps<R extends RuleRow> = { row: R; bad: boolean; targets: string[]; servers: Servers; onChange: (r: RuleRow) => void; onRemove: () => void };

function RowFields(p: RowProps<RuleRow>) {
  const remove = (
    <button type="button" className="icon-btn shrink-0" aria-label={t("settings.rulesRows.remove", { name: nameOf(p.row) })} title={t("common.delete")} onClick={p.onRemove}>
      <Trash2 size={16} aria-hidden />
    </button>
  );
  switch (p.row.kind) {
    case "rule":
      return <PlainFields {...p} row={p.row} remove={remove} />;
    case "logic":
      return <LogicFields {...p} row={p.row} remove={remove} />;
  }
  const row = p.row;
  return (
    <div className="flex min-w-0 items-center gap-2">
      {row.kind === "raw" ? <AlertTriangle size={16} className="shrink-0 text-[var(--honey-600)]" aria-label={t("settings.rulesRows.raw")} /> : null}
      <input
        className="input mono h-9 min-w-0 flex-1 text-[13px]"
        value={row.text}
        aria-invalid={p.bad || undefined}
        aria-label={row.kind === "comment" ? t("settings.rulesRows.comment") : t("settings.rulesRows.raw")}
        title={row.kind === "raw" ? t("settings.rulesRows.raw") : undefined}
        spellCheck={false}
        maxLength={512}
        style={row.kind === "comment" ? { color: "var(--ink-500)" } : undefined}
        onChange={(e) => p.onChange({ ...row, text: e.target.value })}
        // A line typed into a rule becomes the rule's row once the admin leaves it.
        onBlur={() => row.kind === "raw" && p.onChange({ ...rowOf(row.text), key: row.key })}
      />
      {remove}
    </div>
  );
}

/** A plain rule: its condition, its target, and "+ condition", which makes it an AND. */
function PlainFields({ row, bad, targets, servers, onChange, remove }: RowProps<RuleLine> & { remove: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-2">
      <CondFields cond={row} bad={bad} onChange={(c) => onChange({ ...row, ...c })} />
      <TargetField value={row.target} targets={targets} servers={servers} onChange={(target) => onChange({ ...row, target })} />
      <button type="button" className="icon-btn shrink-0" title={t("settings.rulesRows.addCondHint")} aria-label={t("settings.rulesRows.addCondNamed", { name: nameOf(row) })} onClick={() => onChange(withCond(row))}>
        <Plus size={16} aria-hidden />
      </button>
      {remove}
    </div>
  );
}

/** A logic rule of one level: И / ИЛИ / НЕ over its conditions, each removable but the last, and its target. */
function LogicFields({ row, bad, targets, servers, onChange, remove }: RowProps<LogicLine> & { remove: ReactNode }) {
  const setCond = (i: number, c: Cond) => onChange({ ...row, conds: row.conds.map((x, j) => (j === i ? c : x)) });
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <div className="flex min-w-0 flex-wrap items-center gap-2">
        <Segmented
          label={t("settings.rulesRows.op")}
          value={row.op}
          onChange={(op) => onChange(withOp(row, op))}
          options={LOGIC_OPS.map((op) => ({ value: op, label: t(`settings.rulesRows.ops.${op}`), disabled: !takesOp(row, op), title: takesOp(row, op) ? undefined : t("settings.rulesRows.notOne") }))}
        />
        <span className="text-xs text-[var(--ink-500)]">{t(`settings.rulesRows.opHint.${row.op}`)}</span>
        <span className="flex-1" />
        <TargetField value={row.target} targets={targets} servers={servers} onChange={(target) => onChange({ ...row, target })} />
        {remove}
      </div>
      <ul className="flex min-w-0 flex-col gap-2 border-l-2 border-[var(--ink-100)] pl-3">
        {row.conds.map((c, i) => (
          <li key={i} className="flex min-w-0 flex-wrap items-center gap-2">
            <CondFields cond={c} bad={bad} onChange={(next) => setCond(i, next)} />
            {row.conds.length > 1 ? (
              <button type="button" className="icon-btn shrink-0" aria-label={t("settings.rulesRows.removeCond", { n: i + 1 })} title={t("settings.rulesRows.removeCond", { n: i + 1 })} onClick={() => onChange(withoutCond(row, i))}>
                <X size={16} aria-hidden />
              </button>
            ) : null}
          </li>
        ))}
      </ul>
      {row.op !== "NOT" ? (
        <div>
          <Button variant="ghost" size="sm" disabled={row.conds.length >= MAX_CONDS} onClick={() => onChange(withCond(row))}>
            <Plus size={16} aria-hidden /> {t("settings.rulesRows.addCond")}
          </Button>
        </div>
      ) : null}
    </div>
  );
}

/** A condition: its type, its value, and no-resolve for the types that resolve. */
function CondFields({ cond, bad, onChange }: { cond: Cond; bad: boolean; onChange: (c: Cond) => void }) {
  return (
    <>
      <Select className="input h-9 w-[160px] text-[13px]" value={cond.type} onChange={(e) => onChange({ ...cond, type: e.target.value })} aria-label={t("settings.rulesRows.type")}>
        {RULE_TYPES.map((x) => (
          <option key={x} value={x}>
            {x}
          </option>
        ))}
      </Select>
      <input
        className="input mono h-9 min-w-[140px] flex-1 text-[13px]"
        value={cond.value}
        aria-invalid={bad || undefined}
        aria-label={t("settings.rulesRows.value")}
        placeholder="example.com"
        spellCheck={false}
        autoCapitalize="off"
        maxLength={480}
        onChange={(e) => onChange({ ...cond, value: e.target.value })}
      />
      {takesNoResolve(cond.type) ? (
        <label className="flex items-center gap-2 text-xs text-[var(--ink-700)]" title={t("settings.rulesRows.noResolveHint")}>
          <input type="checkbox" className="check" checked={cond.noResolve} onChange={(e) => onChange({ ...cond, noResolve: e.target.checked })} />
          no-resolve
        </label>
      ) : null}
    </>
  );
}

/**
 * Where a rule sends: the policies and groups (a target saved before that is none now, a group
 * renamed, is still shown as it is), then the nodes, the connections and the protocols, one
 * that is gone shown apart.
 */
function TargetField({ value, targets, servers, onChange }: { value: string; targets: string[]; servers: Servers; onChange: (v: string) => void }) {
  const policies = targets.includes(value) || serverKind(value) ? targets : [...targets, value];
  return (
    <Select className="input h-9 w-[190px] text-[13px]" value={value} onChange={(e) => onChange(e.target.value)} aria-label={t("settings.rulesRows.target")}>
      <optgroup label={t("settings.routesTargetGroups.policies")}>
        {policies.map((x) => (
          <option key={x} value={x}>
            {x}
          </option>
        ))}
      </optgroup>
      {serverOptions(servers, value, servers.loading)}
    </Select>
  );
}
