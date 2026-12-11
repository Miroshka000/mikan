// The small pieces the cards, the inspector and the draft's bar share.
import clsx from "clsx";
import { TriangleAlert } from "lucide-react";
import type { ReactNode } from "react";
import type { Schemas } from "../../../api/client";
import { t } from "../../../i18n";
import type { Target } from "../server-routing/model";
import type { Names } from "../server-routing/text";
import type { DraftKey, Outcome } from "./apply";
import type { Selection } from "./canvas";
import type { TopologyViewProps } from "./index";
import type { Draft, Graph, Route, SourceKey, TransitRules } from "./model";
import type { CascadeIPVersion } from "../nodes/ipv6-fields";
import type { Layer, RuleDraft } from "./routing";
import type { RuleVerdicts } from "./routing-view";
import type { Verdicts } from "./view";

/** All the inspector works with: the model, the last apply's outcome, and what it may do. */
export type InspectorCtx = {
  graph: Graph;
  draft: Draft;
  /** Where the relays that take their node's rules send traffic on by them, under the rules' draft. */
  transit: TransitRules;
  verdicts: Verdicts;
  /** The server's routing, null while it is not read; its rules' draft and what the server would say to them. */
  layer: Layer | null;
  rules: RuleDraft;
  ruleVerdicts: RuleVerdicts;
  names: Names;
  warps: ReadonlyMap<number, Schemas["WarpView"]>;
  outcome: Outcome;
  busy: boolean;
  /** The nodes whose cascade could not be read. */
  failedCascades: readonly number[];
  select: (s: Selection) => void;
  onRoute: (key: SourceKey, r: Route) => void;
  onRuleTarget: (rule: number, t: Target) => void;
  onIPVersion: (node: number, v: CascadeIPVersion) => void;
  /** Reads the cascades again. */
  onRetry: () => void;
  actions: TopologyViewProps;
};

/** A warning as an icon: its words show to the pointer and go to a screen reader. */
export function NoteIcon({ text, bad }: { text: string; bad?: boolean }) {
  if (!text) return null;
  return (
    <span className={clsx("topo-note-icon", bad && "is-bad")} title={text}>
      <TriangleAlert size={14} aria-hidden />
      <span className="sr-only">{text}</span>
    </span>
  );
}

export function PanelHead({ id, title, sub, aside }: { id: string; title: string; sub?: string; aside?: ReactNode }) {
  return (
    <div className="topo-panel-head">
      <div className="min-w-0">
        {/* Focusable from code: a pick in the inspector moves the focus here. */}
        <h2 id={id} className="topo-panel-title" tabIndex={-1}>
          {title}
        </h2>
        {sub ? <p className="topo-panel-sub">{sub}</p> : null}
      </div>
      {aside}
    </div>
  );
}

export function Fact({ term, children }: { term: string; children: ReactNode }) {
  return (
    <div>
      <dt>{term}</dt>
      <dd>{children}</dd>
    </div>
  );
}

/** A changed entry's last apply: refused with the server's words, or held back behind a refused one. */
export function OutcomeNote({ outcome, change }: { outcome: Outcome; change: DraftKey }) {
  const failure = outcome.failures.get(change);
  if (failure)
    return (
      <p className="topo-note is-bad" role="alert">
        {t("topology.inspector.failed", { error: failure })}
      </p>
    );
  if (!outcome.waiting.has(change)) return null;
  return (
    <p className="topo-note is-warn" role="status">
      {t("topology.inspector.waiting")}
    </p>
  );
}
