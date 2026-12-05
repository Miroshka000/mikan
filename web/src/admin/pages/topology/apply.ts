// Applying a draft: the calls planApply orders, one after another, each answer put into the
// cache at once, and what failed kept with its error. A step that goes through a transit whose
// own change failed waits; everything else still goes. The run ends even if the view closes
// meanwhile: half of a draft applied is worse than all of it.
import { useMutation, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { api, ApiError, errorText, unwrap, type Inbound } from "../../../api/client";
import { qk } from "../../../api/hooks";
import { routeFields } from "../inbound/exit-state";
import { cascadeIPPatch } from "../nodes/ipv6-fields";
import { draftSize, pickDraft, planApply, touchedNodes, type ChangeKey, type Draft, type Graph, type Step } from "./model";

/** A call that has not answered by then counts as failed: the button must not spin forever. */
const CALL_TIMEOUT_MS = 30_000;

export type Applied = {
  /** The part of the draft the server took. */
  applied: Draft;
  /** What the server refused, with its words. */
  failures: ReadonlyMap<ChangeKey, string>;
  /** What was not sent: it goes through a change that failed. */
  waiting: ReadonlySet<ChangeKey>;
  total: number;
};

/** What the last apply left on the draft's entries. */
export type Outcome = Pick<Applied, "failures" | "waiting">;

export const NO_OUTCOME: Outcome = { failures: new Map(), waiting: new Set() };

/** The outcome without an entry the admin changed again: its old error is no longer about it. */
export function forget(o: Outcome, key: ChangeKey): Outcome {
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

function stepError(e: unknown): string {
  // A call of several protocols names the one that stopped it.
  const name = e instanceof ApiError ? e.values.exit_node_id : undefined;
  if (e instanceof ApiError && typeof name === "string" && name) return `${name}: ${e.fields.exit_node_id ?? errorText(e)}`;
  return errorText(e);
}

async function run(qc: QueryClient, g: Graph, d: Draft): Promise<Applied> {
  const failures = new Map<ChangeKey, string>();
  const waiting = new Set<ChangeKey>();
  const done: ChangeKey[] = [];
  // One call after another: the server checks each against what the calls before it left.
  for (const step of planApply(g, d)) {
    if (step.after.some((k) => failures.has(k) || waiting.has(k))) {
      step.keys.forEach((k) => waiting.add(k));
      continue;
    }
    try {
      await send(qc, g, step);
      done.push(...step.keys);
    } catch (e) {
      const why = stepError(e);
      step.keys.forEach((k) => failures.set(k, why));
    }
  }
  return { applied: pickDraft(d, done), failures, waiting, total: draftSize(d) };
}

/** What a change moved, read anew: the protocols, the nodes and the cascades it went through. */
function refresh(qc: QueryClient, g: Graph, d: Draft) {
  void qc.invalidateQueries({ queryKey: qk.inbounds });
  void qc.invalidateQueries({ queryKey: qk.nodes });
  for (const id of touchedNodes(g, d)) void qc.invalidateQueries({ queryKey: qk.cascade(id) });
}

export function useApplyDraft(onDone: (r: Applied) => void, onFail: (e: unknown) => void) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ graph, draft }: { graph: Graph; draft: Draft }) => run(qc, graph, draft),
    onSuccess: onDone,
    onError: onFail,
    onSettled: (_r, _e, { graph, draft }) => refresh(qc, graph, draft),
  });
}
