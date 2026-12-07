import type { ReactNode } from "react";
import { t } from "../../../i18n";
import { nodeLabel } from "../../../lib/node-label";
import { parseTarget, targetValue, type Target } from "./model";
import { optionGroup, type Choice } from "./parts";
import { targetLabel, type Names } from "./text";

/** A rule's own ways out, from the node it runs on. */
const OWN = ["direct", "warp", "reject"] as const;

/** Why the server would refuse a rule's way out, in a word or two; null when it takes it. */
export type TargetIssue = (to: Target) => string | null;

/**
 * The ways out a rule may name, in a select's groups (its own, the other nodes, the groups
 * of exits, the external proxies): one that is off says so; one issueOf names a refusal for
 * is there but disabled, with why; value, when it is gone, stays shown, disabled. The rule's
 * form and the inspector of the servers' map both offer these. A function, not a component:
 * the select reads its options from its children as they are written.
 */
export function targetChoices(names: Names, value: string, issueOf?: TargetIssue): ReactNode[] {
  const choice = (to: Target, name: string, enabled = true): Choice => {
    const issue = issueOf?.(to);
    if (issue) return { value: targetValue(to), label: `${name} · ${issue}`, disabled: true };
    return { value: targetValue(to), label: enabled ? name : t("serverRouting.target.off", { name }) };
  };
  const nodes = names.nodes.map((n) => choice({ kind: "node", id: n.id }, nodeLabel(n), n.enabled));
  const groups = names.groups.map((g) => choice({ kind: "group", id: g.id }, g.name, g.enabled));
  const outbounds = names.outbounds.map((o) => choice({ kind: "ext", id: o.id }, o.name, o.enabled));
  const current = parseTarget(value);
  const gone = current?.id !== undefined && ![...nodes, ...groups, ...outbounds].some((c) => c.value === value);
  return [
    optionGroup(t("serverRouting.target.own"), OWN.map((w) => choice({ kind: w }, t(`serverRouting.target.${w}`)))),
    optionGroup(t("serverRouting.target.nodes"), nodes),
    optionGroup(t("serverRouting.target.groups"), groups),
    optionGroup(t("serverRouting.target.outbounds"), outbounds),
    current && gone ? (
      <option key="gone" value={value} disabled>
        {targetLabel(current, names)}
      </option>
    ) : null,
  ];
}
