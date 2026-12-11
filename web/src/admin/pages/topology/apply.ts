// Applying a draft: the rules of the server's routing whose new way out names no node, the calls
// planApply orders, then the other rules, the relays the apply makes made first with their rules
// off and turned on last where they may be (pinnedRelays), one after another, each answer put into the cache at
// once, and what failed kept with its error. The server judges each call against what the calls
// before it left: one refused for a loop or too long a chain goes again after the others. A step
// that goes through a transit whose own change failed waits; everything else still goes. The run
// ends even if the view closes meanwhile: half of a draft applied is worse than all of it.
import { useMutation, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { api, ApiError, errorText, unwrap, type Inbound } from "../../../api/client";
import { qk, routingActions } from "../../../api/hooks";
import { routeFields } from "../inbound/exit-state";
import { cascadeIPPatch } from "../nodes/ipv6-fields";
import { ruleInput, withRule, type Profile } from "../server-routing/model";
import { draftSize, noRelay, pickDraft, planApply, touchedNodes, transitChecker, type ChangeKey, type Draft, type Graph, type Step } from "./model";
import { pickRules, planRules, ruleOf, ruleTouchedNodes, ruleWays, targetNodes, transitEdges, type Layer, type RuleDraft, type RuleKey, type RuleStep } from "./routing";

/** A call that has not answered by then counts as failed: the button must not spin forever. */
const CALL_TIMEOUT_MS = 30_000;

/** The codes the server refuses a way with for a loop or too long a chain (errors.api.*): a later call may undo either. */
const CHAIN_CODES: ReadonlySet<string> = new Set(["exit_cycle", "exit_too_long", "routing_exit_cycle", "routing_exit_long"]);

/** An entry of the draft: a route or an IP version of the cascade, or a rule's way out. */
export type DraftKey = ChangeKey | RuleKey;

/** What an apply sends: the cascade's draft over its graph, and the rules' over the routing (none while it is not read). */
export type Sent = { graph: Graph; draft: Draft; layer: Layer | null; rules: RuleDraft };

/** How an apply sends its calls: a step of the cascade's draft, a rule with its new way out, and whether a node's relay takes its rules. */
export type Senders = { route: (s: Step) => Promise<void>; rule: (s: RuleStep) => Promise<void>; relayRules: (node: number, on: boolean) => Promise<void> };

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

/** Whether node's relay takes its rules (pinnedRelays); the PATCH makes the relay when it has none, and answers its cascade. */
async function sendRelayRules(qc: QueryClient, node: number, rules: boolean): Promise<void> {
  const signal = AbortSignal.timeout(CALL_TIMEOUT_MS);
  const view = await unwrap(api.PATCH("/api/v1/nodes/{id}/cascade", { params: { path: { id: node } }, body: { rules }, signal }));
  qc.setQueryData(qk.cascade(node), view);
}

function stepError(e: unknown): string {
  // A call of several protocols names the one that stopped it.
  const name = e instanceof ApiError ? e.values.exit_node_id : undefined;
  if (e instanceof ApiError && typeof name === "string" && name) return `${name}: ${e.fields.exit_node_id ?? errorText(e)}`;
  return errorText(e);
}

/** The server refused the call for a loop or too long a chain, on whichever field. */
const chainRefused = (e: unknown) => e instanceof ApiError && Object.values(e.codes).some((c) => CHAIN_CODES.has(c));

/** One call of an apply: the entries it takes, the ones it waits for, and its sending. */
type Call = { keys: readonly DraftKey[]; after: readonly DraftKey[]; send: () => Promise<void> };

/**
 * The calls of an apply in order: the rules whose new way out names no node, which only take
 * ways away; the cascade's calls (planApply); the other rules, judged on the chains the
 * cascade's calls left (planRules).
 */
function planCalls(sent: Sent, senders: Senders): Call[] {
  const { graph: g, draft: d, layer, rules } = sent;
  const steps = planApply(g, d);
  const routes = steps.map((s): Call => ({ keys: s.keys, after: s.after, send: () => senders.route(s) }));
  if (!layer) return routes;
  const rule = (s: RuleStep): Call => ({ keys: [s.key], after: s.after, send: () => senders.rule(s) });
  const { first, last } = planRules(g, d, layer, rules);
  const pins = pinnedRelays(sent, layer, steps, [...first, ...last]);
  const pin = (on: boolean) => (node: number): Call => ({ keys: [], after: [], send: () => senders.relayRules(node, on) });
  return [...pins.off.map(pin(false)), ...first.map(rule), ...routes, ...last.map(rule), ...pins.on.map(pin(true))];
}

/**
 * The relays the apply makes whose node's transit rules lead somewhere. Made by the calls
 * themselves, a relay would take its rules on the graph of that moment (takeRules), before every
 * drafted way into it is there, and refuse a call the page judged fine. So each is made with its
 * rules off before any call names it, and they are turned on after the others when they bring no
 * loop and no chain too long on the drafted graph, as takeRules judges, node by node by id.
 */
function pinnedRelays({ graph: g, draft: d, rules }: Sent, layer: Layer, steps: readonly Step[], ruleSteps: readonly RuleStep[]): { off: number[]; on: number[] } {
  const named = new Set<number>();
  for (const s of steps) {
    if (s.kind === "relay") named.add(s.node);
    if (s.route.outbound === "node" && s.route.exit_node_id !== undefined) named.add(s.route.exit_node_id);
  }
  for (const s of ruleSteps) if (s.rule.enabled) targetNodes(layer, s.target).forEach((n) => named.add(n));
  const ways = ruleWays(layer, rules, (n) => named.has(n) && noRelay(g, n));
  const off = [...ways.keys()].sort((a, b) => a - b);
  const taken = new Map(transitEdges(g, layer, rules));
  const on = off.filter((n) => {
    const withRules = new Map(taken).set(n, ways.get(n)!);
    if (transitChecker(g, d, withRules)(n)) return false;
    taken.set(n, ways.get(n)!);
    return true;
  });
  return { off, on };
}

/** A call a pass held back: refused for a chain, with the server's words, or (null) waiting for one that was. */
type Held = { call: Call; why: string | null };

/**
 * One pass over the calls in order. One that goes through a change that failed waits; one that
 * goes through a call held back is held too. The calls held back, and whether a call went
 * through after the first of them: what it changed may let them go.
 */
async function runPass(calls: readonly Call[], failures: Map<DraftKey, string>, waiting: Set<DraftKey>, done: DraftKey[]): Promise<{ held: Held[]; moved: boolean }> {
  const held: Held[] = [];
  const heldKeys = new Set<DraftKey>();
  const hold = (call: Call, why: string | null) => {
    held.push({ call, why });
    call.keys.forEach((k) => heldKeys.add(k));
  };
  let moved = false;
  for (const call of calls) {
    if (call.after.some((k) => failures.has(k) || waiting.has(k))) {
      call.keys.forEach((k) => waiting.add(k));
      continue;
    }
    if (call.after.some((k) => heldKeys.has(k))) {
      hold(call, null);
      continue;
    }
    try {
      await call.send();
      done.push(...call.keys);
      moved ||= held.length > 0;
    } catch (e) {
      if (chainRefused(e)) hold(call, stepError(e));
      else call.keys.forEach((k) => failures.set(k, stepError(e)));
    }
  }
  return { held, moved };
}

/**
 * The calls one after another, pass after pass: a call refused for a chain goes again after the
 * others while a pass gets one through after it, and what waits for it goes once it is through.
 * What never got through keeps the server's last words, and what waited for it waits. The keys
 * of the calls the server took.
 */
async function runCalls(calls: readonly Call[], failures: Map<DraftKey, string>, waiting: Set<DraftKey>): Promise<DraftKey[]> {
  const done: DraftKey[] = [];
  let pass = await runPass(calls, failures, waiting, done);
  while (pass.moved) pass = await runPass(pass.held.map((h) => h.call), failures, waiting, done);
  for (const { call, why } of pass.held) call.keys.forEach((k) => (why === null ? waiting.add(k) : failures.set(k, why)));
  return done;
}

/** The apply of a draft, its calls sent by `senders`: what the server took, what it refused, what waited. */
export async function applyDraft(sent: Sent, senders: Senders): Promise<Applied> {
  const failures = new Map<DraftKey, string>();
  const waiting = new Set<DraftKey>();
  const done = await runCalls(planCalls(sent, senders), failures, waiting);
  const changes = done.filter((k): k is ChangeKey => ruleOf(k) === null);
  const rulesDone = done.map(ruleOf).filter((id): id is number => id !== null);
  const { draft: d, layer, rules } = sent;
  return { applied: pickDraft(d, changes), rules: pickRules(rules, rulesDone), failures, waiting, total: draftSize(d) + (layer ? rules.size : 0) };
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
    mutationFn: (sent: Sent) => applyDraft(sent, { route: (s) => send(qc, sent.graph, s), rule: (s) => sendRule(qc, s), relayRules: (n, on) => sendRelayRules(qc, n, on) }),
    onSuccess: onDone,
    onError: onFail,
    onSettled: (_r, _e, sent) => refresh(qc, sent),
  });
}
