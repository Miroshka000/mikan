// A profile's rules in their order: dragged by the handle or moved a place with the buttons,
// each move shown at once and sent to the server (PUT …/rules/order). A list that changed
// meanwhile on the server (routing_rule_order_mismatch) is read again and said so. A row is
// what the rule takes, where it sends it and its switch.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ArrowDown, ArrowUp, Copy, Pencil, Trash2 } from "lucide-react";
import { useMemo, useRef, useState } from "react";
import { ApiError, errorText } from "../../../api/client";
import { qk, routingActions, useRoutingMutation } from "../../../api/hooks";
import { SortableList } from "../../../components/sortable";
import { Switch } from "../../../components/switch";
import { useToast } from "../../../components/toast";
import { t } from "../../../i18n";
import { focusMoved } from "../../../lib/reorder";
import { draftOrder, moveId, orderIds } from "../tariffs/reorder";
import { ruleInput, ruleTarget, withRule, withRuleOrder, type Profile, type Rule } from "./model";
import { RemoveConfirm, RuleChips } from "./parts";
import { ruleName, targetLabel, type Names } from "./text";

const upId = (id: number) => `rule-up-${id}`;
const downId = (id: number) => `rule-down-${id}`;

/**
 * The order of a profile's rules: the cache takes a move at once, the server after it. A
 * refusal puts the cache back as it was and reads the list again.
 */
function useRuleOrder(profile: Profile) {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: (ids: number[]) => routingActions.orderRules({ profile: profile.id, ids }),
    onMutate: async (ids) => {
      await qc.cancelQueries({ queryKey: qk.routingProfiles });
      const before = qc.getQueryData<Profile[]>(qk.routingProfiles);
      qc.setQueryData<Profile[]>(qk.routingProfiles, before?.map((p) => (p.id === profile.id ? withRuleOrder(p, ids) : p)));
      return { before };
    },
    onError: (e, _ids, ctx) => {
      if (ctx?.before) qc.setQueryData(qk.routingProfiles, ctx.before);
      toast.error(e instanceof ApiError && e.codes.ids === "routing_rule_order_mismatch" ? t("serverRouting.rules.orderChanged") : errorText(e));
    },
    onSettled: () => void qc.invalidateQueries({ queryKey: qk.routing }),
  });
}

/** A rule switched on or off: the whole rule goes, as the API takes it; the answer replaces it in the cache. */
function useRuleSwitch() {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: ({ rule, enabled }: { rule: Rule; enabled: boolean }) => routingActions.updateRule({ profile: rule.profile_id, rule: rule.id, body: { ...ruleInput(rule), enabled } }),
    onSuccess: (r) => qc.setQueryData<Profile[]>(qk.routingProfiles, (old) => (old ? withRule(old, r) : old)),
    onError: (e) => toast.error(errorText(e)),
    onSettled: () => void qc.invalidateQueries({ queryKey: qk.routing }),
  });
}

/**
 * The order on screen: a drag's until the rule is let go, then the cache's; a move (a drop or
 * an arrow) stays shown until the server answers, by then the cache has it, or the server's
 * own order after a refusal. A move with the arrows is read out.
 */
function useRuleMoves(profile: Profile, byId: ReadonlyMap<number, Rule>) {
  const order = useRuleOrder(profile);
  const [draft, setDraft] = useState<number[] | null>(null);
  const [said, setSaid] = useState("");
  const saved = useMemo(() => profile.rules.map((r) => r.id), [profile.rules]);
  const ids = orderIds(draft, saved);
  // The drag's last order, kept as it comes: the drop may come before a render shows it.
  const dragged = useRef<number[] | null>(null);
  // An order back where it was saved is no draft (Escape puts the rule back with no drop):
  // the list follows the server again, and neither a later drop nor an arrow sends it.
  const reorder = (next: number[]) => {
    dragged.current = draftOrder(next, saved);
    setDraft(dragged.current);
  };
  const drop = () => {
    const next = dragged.current;
    dragged.current = null;
    if (next) commit(next);
  };
  const commit = (next: number[]) => {
    const changed = draftOrder(next, saved);
    setDraft(changed);
    if (changed) order.mutate(changed, { onSettled: () => setDraft(null) });
  };
  const move = (i: number, step: -1 | 1) => {
    const id = ids[i]!;
    const next = moveId(ids, i, step);
    commit(next);
    setSaid(t("reorder.moved", { name: ruleName(byId.get(id)!, i + 1), n: next.indexOf(id) + 1, total: next.length }));
    focusMoved(step, upId(id), downId(id));
  };
  return { ids, saved, said, pending: order.isPending, reorder, drop, move };
}

export function RuleList({ profile, names, onEdit, onCopy }: { profile: Profile; names: Names; onEdit: (r: Rule) => void; onCopy: (r: Rule) => void }) {
  const byId = useMemo(() => new Map(profile.rules.map((r) => [r.id, r])), [profile.rules]);
  const moves = useRuleMoves(profile, byId);
  const { ids, pending } = moves;
  const switching = useRuleSwitch();
  const remove = useRoutingMutation((r: Rule) => routingActions.removeRule({ profile: r.profile_id, rule: r.id }));
  const [removing, setRemoving] = useState<Rule | null>(null);
  if (ids.length === 0) return <p className="text-[13px] text-[var(--ink-500)]">{t("serverRouting.rules.none")}</p>;
  return (
    <>
      <SortableList values={ids} onReorder={moves.reorder} onDrop={moves.drop} label={t("serverRouting.rules.list")} nameOf={(id) => ruleName(byId.get(id)!, ids.indexOf(id) + 1)} disabled={pending}>
        {(id, i) => {
          const r = byId.get(id);
          return r ? (
            <RuleRow
              rule={r}
              place={i + 1}
              names={names}
              canUp={i > 0 && !pending}
              canDown={i < ids.length - 1 && !pending}
              switching={switching.isPending && switching.variables?.rule.id === id}
              onMove={(step) => moves.move(i, step)}
              onSwitch={(enabled) => switching.mutate({ rule: r, enabled })}
              onEdit={() => onEdit(r)}
              onCopy={() => onCopy(r)}
              onRemove={() => setRemoving(r)}
            />
          ) : null;
        }}
      </SortableList>
      <p className="sr-only" role="status" aria-live="polite">
        {moves.said}
      </p>
      <RemoveConfirm item={removing} title={(r) => t("serverRouting.rules.deleteTitle", { name: ruleName(r, moves.saved.indexOf(r.id) + 1) })} text={t("serverRouting.rules.deleteText")} remove={remove} onClose={() => setRemoving(null)} />
    </>
  );
}

type RowProps = {
  rule: Rule;
  place: number;
  names: Names;
  canUp: boolean;
  canDown: boolean;
  switching: boolean;
  onMove: (step: -1 | 1) => void;
  onSwitch: (enabled: boolean) => void;
  onEdit: () => void;
  onCopy: () => void;
  onRemove: () => void;
};

function RuleRow({ rule, place, names, canUp, canDown, switching, onMove, onSwitch, onEdit, onCopy, onRemove }: RowProps) {
  const name = ruleName(rule, place);
  return (
    <div className="rt-rule" data-off={!rule.enabled || undefined}>
      <span className="rt-rule-place num" aria-hidden>
        {place}
      </span>
      <button type="button" className="rt-rule-body" onClick={onEdit} aria-label={t("serverRouting.rules.edit", { name })}>
        {rule.name ? <span className="rt-rule-name">{rule.name}</span> : null}
        <RuleChips match={rule.match} names={names} />
        <span className="rt-rule-target">→ {targetLabel(ruleTarget(rule), names)}</span>
      </button>
      <div className="rt-rule-tools">
        <Switch checked={rule.enabled} onChange={onSwitch} disabled={switching} label={t("serverRouting.rules.enabled", { name })} />
        <button type="button" id={upId(rule.id)} className="icon-btn" disabled={!canUp} aria-label={t("serverRouting.rules.up", { name })} title={t("serverRouting.rules.up", { name })} onClick={() => onMove(-1)}>
          <ArrowUp size={16} aria-hidden />
        </button>
        <button type="button" id={downId(rule.id)} className="icon-btn" disabled={!canDown} aria-label={t("serverRouting.rules.down", { name })} title={t("serverRouting.rules.down", { name })} onClick={() => onMove(1)}>
          <ArrowDown size={16} aria-hidden />
        </button>
        <button type="button" className="icon-btn" aria-label={t("serverRouting.rules.edit", { name })} title={t("serverRouting.rules.edit", { name })} onClick={onEdit}>
          <Pencil size={16} aria-hidden />
        </button>
        <button type="button" className="icon-btn" aria-label={t("serverRouting.rules.copy", { name })} title={t("serverRouting.rules.copy", { name })} onClick={onCopy}>
          <Copy size={16} aria-hidden />
        </button>
        <button type="button" className="icon-btn" aria-label={t("serverRouting.rules.delete", { name })} title={t("serverRouting.rules.delete", { name })} onClick={onRemove}>
          <Trash2 size={16} aria-hidden />
        </button>
      </div>
    </div>
  );
}
