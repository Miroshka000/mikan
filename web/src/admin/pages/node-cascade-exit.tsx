// The way out of a protocol or of a node's relay as «Выход и каскад» and the protocol forms
// pick it, warn about it and report it alike, and the refetch after it changed.
import { useMutation, useQueryClient, type QueryClient } from "@tanstack/react-query";
import clsx from "clsx";
import { TriangleAlert } from "lucide-react";
import { api, ApiError, errorText, unwrap, type Inbound, type Schemas } from "../../api/client";
import { qk } from "../../api/hooks";
import { Select } from "../../components/select";
import { useToast } from "../../components/toast";
import { Pill, Segmented, Skeleton } from "../../components/ui";
import { t, tMaybe } from "../../i18n";
import { ago } from "../../lib/format";
import { nodeLabel } from "../../lib/node-label";
import { exitChangeNodes, exitProblem, exitTone, inboundRoute, routeFields, type ExitRoute, type Outbound, type WarpState } from "./inbound/exit-state";
import { exitLabel, exitProblemText } from "./inbound/exit-text";

type Node = Schemas["NodeInfo"];
type CascadeExit = Schemas["CascadeExit"];

/**
 * Refetches what a change of exits moves: the nodes (their cascade counts), the cascades of
 * `nodeIds` and the protocols. Resolves once the protocols are back, so a control showing their
 * way out can wait for them; the cascades are not waited for, their refetch runs the probes.
 */
export function refreshExits(qc: QueryClient, nodeIds: readonly number[]): Promise<void> {
  void qc.invalidateQueries({ queryKey: qk.nodes });
  for (const id of nodeIds) void qc.invalidateQueries({ queryKey: qk.cascade(id) });
  return qc.invalidateQueries({ queryKey: qk.inbounds });
}

/** A change of the way out of `inbounds`: the route they all get. */
export type InboundsExit = { route: ExitRoute; inbounds: readonly Inbound[] };

/**
 * POST /inbounds/exit for the protocols of an `InboundsExit` (a caller may carry more in it, such
 * as which control sent it), with the toast and the refetch of what moves. The refetch is
 * returned, so a control showing the pick waits for the protocols to be back with it; the
 * callers add their own side effects through the options of `mutate`.
 */
export function useSetExits<V extends InboundsExit = InboundsExit>(nodes: readonly Node[] | undefined) {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: ({ route, inbounds }: V) => unwrap(api.POST("/api/v1/inbounds/exit", { body: { ids: inbounds.map((i) => i.id), ...routeFields(route) } })),
    onSuccess: (rows, { route, inbounds }) => {
      toast.ok(exitDoneText(rows.length, route, nodes));
      return refreshExits(qc, exitChangeNodes(inbounds.map((i) => ({ node_id: i.node_id, before: inboundRoute(i), after: route }))));
    },
  });
}

const EXIT_HINTS = { direct: "inbounds.outboundDirectHint", warp: "inbounds.outboundWarpHint", node: "inbounds.outboundNodeHint" } as const;

/** What a way out means for the sites the clients open, under the picker of a protocol's form. */
export const exitHint = (o: Outbound): string => t(EXIT_HINTS[o]);

/** What a change of the way out of n protocols did, for its toast. */
export function exitDoneText(n: number, route: ExitRoute, nodes: readonly Node[] | undefined): string {
  if (route.outbound !== "node") return t(`inbounds.exitBulk.done.${route.outbound}`, { n });
  return t("inbounds.exitBulk.doneNode", { n, node: exitLabel(route, nodes) });
}

/** The API's refusal of a way out; of a change of several protocols it names the one that stopped it. */
export function exitErrorText(e: unknown): string {
  if (!(e instanceof ApiError)) return errorText(e);
  const name = e.values.exit_node_id;
  return typeof name === "string" && name ? `${name}: ${e.fields.exit_node_id}` : errorText(e);
}

/** The word that marks a node offered as an exit when traffic would not get out through it: off, or not answering. */
export function exitNodeMark(n: Node, nodes: readonly Node[] | undefined): string {
  const problem = exitProblem({ outbound: "node", exit_node_id: n.id }, nodes);
  return problem === "node_disabled" ? t("nodes.disabled") : problem === "node_offline" ? t("nodes.offline") : "";
}

/**
 * Напрямую | WARP | Через ноду, and the exit node under the last. `value` null: what it stands
 * for leaves different ways, none is pressed. Choosing «Через ноду» gives a route with no exit
 * node (0) until one is picked.
 */
export function ExitPicker({
  value,
  onChange,
  nodes,
  from,
  label,
  selectLabel,
  disabled,
  invalid,
}: {
  value: ExitRoute | null;
  onChange: (route: ExitRoute) => void;
  nodes: readonly Node[] | undefined;
  /** The node the traffic starts on: it is not its own exit. */
  from: number;
  label: string;
  selectLabel?: string;
  disabled?: boolean;
  invalid?: boolean;
}) {
  const pick = (o: Outbound | "") => {
    if (o === "node") onChange({ outbound: o, exit_node_id: value?.outbound === "node" ? value.exit_node_id : 0 });
    else if (o) onChange({ outbound: o });
  };
  return (
    <>
      <Segmented<Outbound | "">
        label={label}
        value={value?.outbound ?? ""}
        disabled={disabled}
        onChange={pick}
        options={[
          { value: "direct", label: t("inbounds.outboundDirect") },
          { value: "warp", label: "WARP" },
          { value: "node", label: t("inbounds.outboundNode") },
        ]}
      />
      {value?.outbound === "node" ? (
        <Select
          className="input mt-2 max-w-[320px]"
          value={value.exit_node_id ?? 0}
          disabled={disabled}
          onChange={(e) => onChange({ outbound: "node", exit_node_id: Number(e.target.value) })}
          aria-label={selectLabel ?? t("inbounds.exitNode")}
          aria-invalid={invalid}
        >
          <option value={0} disabled>
            {t("inbounds.exitPick")}
          </option>
          {(nodes ?? [])
            .filter((n) => n.id !== from)
            .map((n) => {
              const mark = exitNodeMark(n, nodes);
              return (
                <option key={n.id} value={n.id} disabled={!n.enabled}>
                  {mark ? `${nodeLabel(n)} · ${mark}` : nodeLabel(n)}
                </option>
              );
            })}
        </Select>
      ) : null}
    </>
  );
}

/**
 * What keeps traffic sent this way from getting out, where the way is shown. `compact`: a line
 * under a protocol of a list, which is read with the list; otherwise a banner of a form that
 * speaks up as soon as the admin picks the way.
 */
export function ExitWarning({ route, nodes, warp, compact }: { route: ExitRoute; nodes: readonly Node[] | undefined; warp?: WarpState; compact?: boolean }) {
  // A way through a node that is not picked yet: the form asks for the node, there is no problem to tell.
  if (route.outbound === "node" && !route.exit_node_id) return null;
  const problem = exitProblem(route, nodes, warp);
  if (!problem) return null;
  const bad = exitTone(problem) === "bad";
  const text = exitProblemText(problem, route, nodes);
  if (compact) {
    return (
      <p className={clsx("mt-2 flex items-start gap-2 text-xs", bad ? "text-[var(--berry-600)]" : "text-[var(--honey-600)]")}>
        <TriangleAlert size={16} className="shrink-0" aria-hidden />
        <span>{text}</span>
      </p>
    );
  }
  return (
    <p className={clsx("banner mb-4", bad ? "err" : "warn")} role={bad ? "alert" : "status"}>
      <TriangleAlert size={16} className="shrink-0" aria-hidden />
      <span>{text}</span>
    </p>
  );
}

/** Why the check through an exit node got nothing out, in words; a code with no text as it is. */
export const probeReason = (code: string | undefined): string => (code ? (tMaybe(`cascade.probeErr.${code}`) ?? code) : t("cascade.probeErr.failed"));

/** What this node's check through an exit node found: the address sites see, or why nothing gets out. */
export function ProbeLine({ exit, loading }: { exit: CascadeExit | undefined; loading: boolean }) {
  if (loading) return <Skeleton className="mt-2" style={{ height: 24, width: 160, borderRadius: 999 }} />;
  const p = exit?.probe;
  if (!p) {
    return (
      <div className="mt-2">
        <Pill tone="off">{t("cascade.unknown")}</Pill>
      </div>
    );
  }
  const detail = p.ok ? (p.colo ? t("cascade.colo", { colo: p.colo }) : "") : probeReason(p.error);
  return (
    <div className="mt-2 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-[var(--ink-500)]">
      <Pill tone={p.ok ? "ok" : "bad"}>{p.ok ? t("cascade.exitIP", { ip: p.ip ?? "" }) : t("cascade.down")}</Pill>
      {detail ? <span>{detail}</span> : null}
      <span>· {ago(p.checked_at)}</span>
    </div>
  );
}
