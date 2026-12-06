// The bar of the draft at the bottom: how many changes and which ones («РФ-1 / vless-xhttp:
// Напрямую → Нидерланды-1», «Стриминг / YouTube: Напрямую → EU-auto»), what keeps them from
// going, and the two ways out of it: «Отменить» and «Применить». A line picks its change on
// the canvas.
import clsx from "clsx";
import { useState } from "react";
import { FloatingBar } from "../../../components/layout";
import { Button } from "../../../components/ui";
import { t } from "../../../i18n";
import { ruleName, targetLabel, type Names } from "../server-routing/text";
import type { DraftKey, Outcome } from "./apply";
import { blocked, changesOf, type Change, type Draft, type Graph } from "./model";
import type { RuleChange } from "./routing";
import { ruleNote, type RuleVerdicts } from "./routing-view";
import { changeText, type Verdicts } from "./view";

/** The lines the bar shows before «Ещё N»: it must not cover the canvas. */
const FOLDED = 3;

type Why = { text: string; bad: boolean };

/** An entry of the bar: its words, what keeps it from going or what came of the last apply, and the pick of it. */
type Entry = { key: DraftKey; text: string; why: Why; pick: () => void };

/** What the server would refuse first, then the last apply's word on the entry. */
function whyOf(key: DraftKey, refused: Why | null, outcome: Outcome): Why {
  if (refused) return refused;
  const failure = outcome.failures.get(key);
  if (failure) return { text: t("topology.inspector.failed", { error: failure }), bad: true };
  return { text: outcome.waiting.has(key) ? t("topology.inspector.waiting") : "", bad: false };
}

function DiffLine({ e }: { e: Entry }) {
  return (
    <li>
      <button type="button" className="topo-diff-line" onClick={e.pick}>
        <span className="topo-diff-text" title={e.text}>
          {e.text}
        </span>
        {e.why.text ? <span className={clsx("topo-diff-why", e.why.bad && "is-bad")}>{e.why.text}</span> : null}
      </button>
    </li>
  );
}

type DraftBarProps = {
  graph: Graph;
  draft: Draft;
  verdicts: Verdicts;
  /** The rules' new ways out, what the server would say to each, and the names they are read by. */
  ruleChanges: readonly RuleChange[];
  ruleVerdicts: RuleVerdicts;
  names: Names;
  outcome: Outcome;
  applying: boolean;
  onApply: () => void;
  onDiscard: () => void;
  /** Picks the change's link (or node) on the canvas. */
  onPick: (c: Change) => void;
  onPickRule: (rule: number) => void;
};

function entriesOf(p: DraftBarProps): Entry[] {
  const routes = changesOf(p.graph, p.draft).map((c): Entry => {
    const v = c.kind === "route" ? p.verdicts.get(c.key) : undefined;
    const refused = v?.blocking && v.issue ? { text: t(`errors.api.${v.issue}`), bad: true } : null;
    return { key: c.key, text: changeText(p.graph, c), why: whyOf(c.key, refused, p.outcome), pick: () => p.onPick(c) };
  });
  const rules = p.ruleChanges.map((c): Entry => {
    const v = p.ruleVerdicts.get(c.rule.id);
    const to = targetLabel(c.to, p.names);
    const refused = v?.blocking ? ruleNote(v, to) : null;
    const text = t("topology.draft.line", { node: c.profile.name, name: ruleName(c.rule, c.place), from: targetLabel(c.from, p.names), to });
    return { key: c.key, text, why: whyOf(c.key, refused, p.outcome), pick: () => p.onPickRule(c.rule.id) };
  });
  return [...routes, ...rules];
}

export function DraftBar(p: DraftBarProps) {
  const [open, setOpen] = useState(false);
  const entries = entriesOf(p);
  const n = entries.length;
  const stuck = blocked(p.verdicts) || [...p.ruleVerdicts.values()].some((v) => v.blocking);
  return (
    <FloatingBar open={n > 0} className="savebar topo-bar" label={t("topology.draft.label")}>
      <div className="topo-bar-body">
        <p className="savebar-text" aria-live="polite">
          {t("topology.draft.count", { n })}
        </p>
        <ul className="topo-diff">
          {(open ? entries : entries.slice(0, FOLDED)).map((e) => (
            <DiffLine key={e.key} e={e} />
          ))}
        </ul>
        {n > FOLDED ? (
          <button type="button" className="link-btn topo-more" aria-expanded={open} onClick={() => setOpen((v) => !v)}>
            {open ? t("topology.draft.less") : t("topology.draft.more", { n: n - FOLDED })}
          </button>
        ) : null}
        {stuck ? (
          <p className="topo-diff-why is-bad" role="alert">
            {t("topology.draft.blocked")}
          </p>
        ) : null}
      </div>
      <div className="topo-bar-actions">
        <Button variant="ghost" size="sm" disabled={p.applying} onClick={p.onDiscard}>
          {t("common.discard")}
        </Button>
        <Button variant="primary" size="sm" loading={p.applying} disabled={stuck} onClick={p.onApply}>
          {t("topology.draft.apply")}
        </Button>
      </div>
    </FloatingBar>
  );
}
