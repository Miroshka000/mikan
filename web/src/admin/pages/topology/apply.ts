// Applying a draft: the calls planApply orders, one after another, each answer put into the
// cache at once, then the rules of the server's routing with their new ways out, and what
// failed kept with its error. A step that goes through a transit whose own change failed
// waits; everything else still goes. The run ends even if the view closes meanwhile: half of
// a draft applied is worse than all of it.
import { useMutation, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { api, ApiError, errorText, unwrap, type Inbound } from "../../../api/client";
import { qk, routingActions } from "../../../api/hooks";
import { routeFields } from "../inbound/exit-state";
import { cascadeIPPatch } from "../nodes/ipv6-fields";
import { ruleInput, withRule, type Profile } from "../server-routing/model";
import { draftSize, pickDraft, planApply, touchedNodes, type ChangeKey, type Draft, type Graph, type Step } from "./model";
import { pickRules, planRules, ruleOf, ruleTouchedNodes, type Layer, type RuleDraft, type RuleKey, type RuleStep } from "./routing";

/** A call that has not answered by then counts as failed: the button must not spin forever. */
const CALL_TIMEOUT_MS = 30_000;

/** An entry of the draft: a route or an IP version of the cascade, or a rule's way out. */
export type DraftKey = ChangeKey | RuleKey;

/** What an apply sends: the cascade's draft over its graph, and the rules' over the routing (none while it is not read). */
export type Sent = { graph: Graph; draft: Draft; layer: Layer | null; rules: RuleDraft };

export type Applied = {
  /** The part of the cascade's draft the server took. */
  applied: Draft;
  /** The rules the server took with their new ways out. */
  rules: RuleDraft;
  /** What the server refused, with its words. */
  failures: ReadonlyMap<DraftKey, string>;
  /** What was not sent: it goes through a change that failed. */
  waiting: ReadonlySet<DraftKey>;
  total: number;
};

/** What the last apply left on the draft's entries. */
export type Outcome = Pick<Applied, "failures" | "waiting">;

export const NO_OUTCOME: Outcome = { failures: new Map(), waiting: new Set() };

/** The outcome without an entry the admin changed again: its old error is no longer about it. */
export function forget(o: Outcome, key: DraftKey): Outcome {
  if (!o.failures.has(key) && !o.waiting.has(key)) return o;
  const failures = new Map(o.failures);
  const waiting = new Set(o.waiting);
  failures.delete(key);
  waiting.delete(key);
  return { failures, waiting };
}

async function send(qc: QueryClient, g: Graph, step: Step): Promise<void> {
  const signal = AbortSignal.timeout(CALL_TIMEOUT_MS);
  if (step.kind === "inbounds") {
    const rows = await unwrap(api.POST("/api/v1/inbounds/exit", { body: { ids: step.ids, ...routeFields(step.route) }, signal }));
    const fresh = new Map(rows.map((r) => [r.id, r]));
    qc.setQueryData<Inbound[]>(qk.inbounds, (old) => old?.map((i) => fresh.get(i.id) ?? i));
    return;
  }
  // The transit goes as it is drafted, with the IP version of every link of the node that changes.
  const ip = step.ip ? cascadeIPPatch(g.cascades.get(step.node), step.ip) : {};
  const view = await unwrap(api.PATCH("/api/v1/nodes/{id}/cascade", { params: { path: { id: step.node } }, body: { ...routeFields(step.route), ...ip }, signal }));
  qc.setQueryData(qk.cascade(step.node), view);
}

/** A rule goes whole, as the API takes it, with its new way out; the answer replaces it in the cache. */
async function sendRule(qc: QueryClient, step: RuleStep): Promise<void> {
  const signal = AbortSignal.timeout(CALL_TIMEOUT_MS);
  const rule = await routingActions.updateRule({ profile: step.rule.profile_id, rule: step.rule.id, body: ruleInput(step.rule, step.target), signal });
  qc.setQueryData<Profile[]>(qk.routingProfiles, (old) => (old ? withRule(old, rule) : old));
}

function stepError(e: unknown): string {
  // A call of several protocols names the one that stopped it.
  const name = e instanceof ApiError ? e.values.exit_node_id : undefined;
  if (e instanceof ApiError && typeof name === "string" && name) return `${name}: ${e.fields.exit_node_id ?? errorText(e)}`;
  return errorText(e);
}

/** The steps one after another: one that goes through a change that failed or waits, waits too. */
async function runSteps<S extends { keys: readonly DraftKey[]; after: readonly DraftKey[] }>(steps: readonly S[], go: (s: S) => Promise<void>, failures: Map<DraftKey, string>, waiting: Set<DraftKey>): Promise<DraftKey[]> {
  const done: DraftKey[] = [];
  // One call after another: the server checks each against what the calls before it left.
  for (const step of steps) {
    if (step.after.some((k) => failures.has(k) || waiting.has(k))) {
      step.keys.forEach((k) => waiting.add(k));
      continue;
    }
    try {
      await go(step);
      done.push(...step.keys);
    } catch (e) {
      const why = stepError(e);
      step.keys.forEach((k) => failures.set(k, why));
    }
  }
  return done;
}

async function run(qc: QueryClient, { graph: g, draft: d, layer, rules }: Sent): Promise<Applied> {
  const failures = new Map<DraftKey, string>();
  const waiting = new Set<DraftKey>();
  const done = await runSteps(planApply(g, d), (s) => send(qc, g, s), failures, waiting);
  // The rules go last: the server checks a node's chain as the cascade left it.
  const ruleSteps = layer ? planRules(g, d, layer, rules).map((s) => ({ ...s, keys: [s.key] })) : [];
  const ruled = await runSteps(ruleSteps, (s) => sendRule(qc, s), failures, waiting);
  const rulesDone = ruled.map(ruleOf).filter((id): id is number => id !== null);
  return { applied: pickDraft(d, done as ChangeKey[]), rules: pickRules(rules, rulesDone), failures, waiting, total: draftSize(d) + (layer ? rules.size : 0) };
}

/** What a change moved, read anew: the protocols, the nodes, the cascades it went through, and the routing. */
function refresh(qc: QueryClient, { graph, draft, layer, rules }: Sent) {
  void qc.invalidateQueries({ queryKey: qk.inbounds });
  void qc.invalidateQueries({ queryKey: qk.nodes });
  const nodes = new Set([...touchedNodes(graph, draft), ...(layer ? ruleTouchedNodes(layer, rules) : [])]);
  for (const id of nodes) void qc.invalidateQueries({ queryKey: qk.cascade(id) });
  if (rules.size) void qc.invalidateQueries({ queryKey: qk.routing });
}

export function useApplyDraft(onDone: (r: Applied) => void, onFail: (e: unknown) => void) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (sent: Sent) => run(qc, sent),
    onSuccess: onDone,
    onError: onFail,
    onSettled: (_r, _e, sent) => refresh(qc, sent),
  });
}
