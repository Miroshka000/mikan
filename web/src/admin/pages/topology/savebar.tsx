// The bar of the draft at the bottom: how many changes and which ones («РФ-1 / vless-xhttp:
// Напрямую → Нидерланды-1»), what keeps them from going, and the two ways out of it:
// «Отменить» and «Применить». A line picks its change on the canvas.
import clsx from "clsx";
import { useState } from "react";
import { FloatingBar } from "../../../components/layout";
import { Button } from "../../../components/ui";
import { t } from "../../../i18n";
import type { Outcome } from "./apply";
import { blocked, changesOf, type Change, type Draft, type Graph } from "./model";
import { changeText, type Verdicts } from "./view";

/** The lines the bar shows before «Ещё N»: it must not cover the canvas. */
const FOLDED = 3;

function whyOf(c: Change, verdicts: Verdicts, outcome: Outcome): { text: string; bad: boolean } {
  const v = c.kind === "route" ? verdicts.get(c.key) : undefined;
  if (v?.blocking && v.issue) return { text: t(`errors.api.${v.issue}`), bad: true };
  const failure = outcome.failures.get(c.key);
  if (failure) return { text: t("topology.inspector.failed", { error: failure }), bad: true };
  return { text: outcome.waiting.has(c.key) ? t("topology.inspector.waiting") : "", bad: false };
}

function DiffLine({ c, graph, verdicts, outcome, onPick }: { c: Change; graph: Graph; verdicts: Verdicts; outcome: Outcome; onPick: (c: Change) => void }) {
  const why = whyOf(c, verdicts, outcome);
  const text = changeText(graph, c);
  return (
    <li>
      <button type="button" className="topo-diff-line" onClick={() => onPick(c)}>
        <span className="topo-diff-text" title={text}>
          {text}
        </span>
        {why.text ? <span className={clsx("topo-diff-why", why.bad && "is-bad")}>{why.text}</span> : null}
      </button>
    </li>
  );
}

type DraftBarProps = {
  graph: Graph;
  draft: Draft;
  verdicts: Verdicts;
  outcome: Outcome;
  applying: boolean;
  onApply: () => void;
  onDiscard: () => void;
  /** Picks the change's link (or node) on the canvas. */
  onPick: (c: Change) => void;
};

export function DraftBar({ graph, draft, verdicts, outcome, applying, onApply, onDiscard, onPick }: DraftBarProps) {
  const [open, setOpen] = useState(false);
  const changes = changesOf(graph, draft);
  const n = changes.length;
  const stuck = blocked(verdicts);
  return (
    <FloatingBar open={n > 0} className="savebar topo-bar" label={t("topology.draft.label")}>
      <div className="topo-bar-body">
        <p className="savebar-text" aria-live="polite">
          {t("topology.draft.count", { n })}
        </p>
        <ul className="topo-diff">
          {(open ? changes : changes.slice(0, FOLDED)).map((c) => (
            <DiffLine key={c.key} c={c} graph={graph} verdicts={verdicts} outcome={outcome} onPick={onPick} />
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
        <Button variant="ghost" size="sm" disabled={applying} onClick={onDiscard}>
          {t("common.discard")}
        </Button>
        <Button variant="primary" size="sm" loading={applying} disabled={stuck} onClick={onApply}>
          {t("topology.draft.apply")}
        </Button>
      </div>
    </FloatingBar>
  );
}
